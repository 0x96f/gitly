package git

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

type procCtxKey struct{}

// procWaitFor polls cond until it holds, and fails the test after 5 seconds.
func procWaitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func procFileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// procLowerKillDelay lowers the delay between SIGTERM and SIGKILL for one
// test.
func procLowerKillDelay(t *testing.T, d time.Duration) {
	t.Helper()
	old := gracefulKillDelay
	gracefulKillDelay = d
	t.Cleanup(func() { gracefulKillDelay = old })
}

func TestGraceContextOutlivesCanceledParent(t *testing.T) {
	const grace = 150 * time.Millisecond
	parent, cancelParent := context.WithCancel(context.WithValue(context.Background(), procCtxKey{}, "kept"))
	defer cancelParent()
	ctx, cancel := GraceContext(parent, grace)
	defer cancel()

	if got := ctx.Value(procCtxKey{}); got != "kept" {
		t.Fatalf("value = %v, want kept", got)
	}
	start := time.Now()
	cancelParent()
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("context did not end after the grace")
	}
	if took := time.Since(start); took < grace {
		t.Fatalf("context ended after %v, want at least %v", took, grace)
	}
}

func TestGraceContextParentDeadlineStartsGrace(t *testing.T) {
	const timeout, grace = 50 * time.Millisecond, 100 * time.Millisecond
	start := time.Now()
	parent, cancelParent := context.WithTimeout(context.Background(), timeout)
	defer cancelParent()
	ctx, cancel := GraceContext(parent, grace)
	defer cancel()

	if _, ok := ctx.Deadline(); ok {
		t.Fatal("context kept the parent's deadline")
	}
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("context did not end after the parent's deadline and the grace")
	}
	if took := time.Since(start); took < timeout+grace {
		t.Fatalf("context ended after %v, want at least %v", took, timeout+grace)
	}
}

func TestGraceContextCancelEndsAtOnce(t *testing.T) {
	for _, parentDone := range []bool{false, true} {
		parent, cancelParent := context.WithCancel(context.Background())
		ctx, cancel := GraceContext(parent, time.Hour)
		if parentDone {
			cancelParent()
		}
		if err := ctx.Err(); err != nil {
			t.Fatalf("parentDone=%v: context ended early: %v", parentDone, err)
		}
		cancel()
		if ctx.Err() == nil {
			t.Fatalf("parentDone=%v: context still alive after cancel", parentDone)
		}
		cancelParent()
	}
}

// The parent may end while the CancelFunc runs. The race detector checks
// this one.
func TestGraceContextCancelRacesParent(t *testing.T) {
	for range 200 {
		parent, cancelParent := context.WithCancel(context.Background())
		ctx, cancel := GraceContext(parent, time.Microsecond)
		go cancelParent()
		cancel()
		if ctx.Err() == nil {
			t.Fatal("context still alive after cancel")
		}
	}
}

// procStartSh starts a sh script under StopGracefully in a fresh dir and
// waits until the script has created the file "ready" there. finish cancels
// the script and returns Wait's error.
func procStartSh(t *testing.T, script string) (dir string, finish func() error) {
	t.Helper()
	dir = t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, "sh", "-c", script)
	cmd.Dir = dir
	release := StopGracefully(cmd)
	if err := cmd.Start(); err != nil {
		cancel()
		release()
		t.Fatalf("start sh: %v", err)
	}
	finished := false
	finish = func() error {
		finished = true
		cancel()
		err := cmd.Wait()
		release()
		return err
	}
	t.Cleanup(func() {
		if !finished {
			_ = finish()
		}
	})
	procWaitFor(t, "the script to start", func() bool { return procFileExists(filepath.Join(dir, "ready")) })
	return dir, finish
}

func TestStopGracefullySendsTerm(t *testing.T) {
	dir, finish := procStartSh(t, `trap 'echo term > got; exit 3' TERM; : > ready; while :; do sleep 0.05; done`)
	err := finish()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 3 {
		t.Fatalf("Wait err = %v, want exit code 3 from the TERM trap", err)
	}
	if !procFileExists(filepath.Join(dir, "got")) {
		t.Fatal("the TERM trap did not run")
	}
}

func TestStopGracefullyKillsAfterDelay(t *testing.T) {
	const delay = 200 * time.Millisecond
	procLowerKillDelay(t, delay)
	_, finish := procStartSh(t, `trap '' TERM; : > ready; while :; do sleep 0.05; done`)
	start := time.Now()
	err := finish()
	took := time.Since(start)
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("Wait err = %v, want death by SIGKILL", err)
	}
	if took < delay || took > 5*time.Second {
		t.Fatalf("killed after %v, want shortly after %v", took, delay)
	}
}

func TestStopGracefullyStopsGrandchild(t *testing.T) {
	dir, finish := procStartSh(t, `sleep 60 & echo $! > pid; : > ready; wait`)
	raw, err := os.ReadFile(filepath.Join(dir, "pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 1 {
		t.Fatalf("bad grandchild pid %q: %v", raw, err)
	}
	if err := finish(); err == nil {
		t.Fatal("Wait err = nil, want an error after cancel")
	}
	procWaitFor(t, "the grandchild to exit", func() bool {
		return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
	})
}

// A cancel that comes after the process exited, but before Wait, must not
// turn success into an error.
func TestStopGracefullyCancelAfterExit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", "exit 0")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	release := StopGracefully(cmd)
	defer release()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// EOF only means that the process is exiting, so give it a moment to
	// finish. It then waits to be reaped, which macOS reports as EPERM.
	_, _ = io.Copy(io.Discard, out)
	time.Sleep(50 * time.Millisecond)
	if err := cmd.Cancel(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("Cancel on an exited process: %v", err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
}

func TestStopGracefullyReleaseIsSafe(t *testing.T) {
	// Start fails.
	cmd := exec.CommandContext(context.Background(), filepath.Join(t.TempDir(), "missing"))
	release := StopGracefully(cmd)
	if err := cmd.Start(); err == nil {
		t.Fatal("Start of a missing binary succeeded")
	}
	release()
	release()

	// Never canceled. A Cancel after release must not signal anything.
	cmd = exec.CommandContext(context.Background(), "sh", "-c", "exit 0")
	release = StopGracefully(cmd)
	if err := cmd.Run(); err != nil {
		t.Fatalf("Run: %v", err)
	}
	release()
	if err := cmd.Cancel(); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("Cancel after release = %v, want os.ErrProcessDone", err)
	}

	// release and Cancel at the same time. The race detector checks this.
	cmd = exec.CommandContext(context.Background(), "sleep", "60")
	release = StopGracefully(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = cmd.Cancel()
	}()
	release()
	<-done
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
}

// procLockFiles lists the *.lock files under dir.
func procLockFiles(t *testing.T, dir string) []string {
	t.Helper()
	var locks []string
	err := filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err == nil && strings.HasSuffix(path, ".lock") {
			locks = append(locks, path)
		}
		return err
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}
	return locks
}

// A canceled streamGit must not leave a ref lock behind. The hook holds
// update-ref in the prepared state, where git has locked the ref.
func TestStreamGitCancelLeavesNoRefLock(t *testing.T) {
	e := NewEngine(t.TempDir())
	if err := e.InitWithReadme(context.Background(), 1, "main", "msg", "", "Alice", "alice@example.com"); err != nil {
		t.Fatalf("InitWithReadme: %v", err)
	}
	dir := e.RepoPath(1)
	parent := mustResolve(t, e, "main")
	next := bombGit(t, dir, "next\n", "commit-tree", parent+"^{tree}", "-p", parent)

	// The hook blocks while the file "block" exists, for at most 3 seconds,
	// so a failing run still ends.
	marks := t.TempDir()
	block, prepared := filepath.Join(marks, "block"), filepath.Join(marks, "prepared")
	if err := os.WriteFile(block, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	hook := `#!/bin/sh
[ "$1" = prepared ] || exit 0
: > '` + prepared + `'
i=0
while [ -e '` + block + `' ] && [ $i -lt 60 ]; do sleep 0.05; i=$((i+1)); done
exit 0
`
	if err := os.MkdirAll(filepath.Join(dir, "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hooks", "reference-transaction"), []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}

	update := func(ctx context.Context) error {
		return streamGit(ctx, "", nil, nil, 1<<20, func(r io.Reader) error {
			_, err := io.Copy(io.Discard, r)
			return err
		}, "--git-dir="+dir, "update-ref", "refs/heads/main", next, parent)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- update(ctx) }()
	procWaitFor(t, "the hook to block", func() bool { return procFileExists(prepared) })
	if len(procLockFiles(t, dir)) == 0 {
		t.Fatal("git holds no ref lock in the prepared state, so this test proves nothing")
	}
	cancel()
	var gerr *gitError
	if err := <-result; !errors.As(err, &gerr) {
		t.Fatalf("canceled update-ref: err = %v, want a *gitError", err)
	}
	if locks := procLockFiles(t, dir); len(locks) != 0 {
		t.Errorf("lock files left behind: %v", locks)
	}
	if got := mustResolve(t, e, "main"); got != parent {
		t.Errorf("main = %s after the canceled update, want %s", got, parent)
	}

	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	if err := update(context.Background()); err != nil {
		t.Fatalf("retry after the canceled update: %v", err)
	}
	if got := mustResolve(t, e, "main"); got != next {
		t.Fatalf("main = %s after the retry, want %s", got, next)
	}
}

// A git that is blocked on writing to a full pipe must end as soon as the
// reader stops, not when the SIGKILL comes.
func TestStreamGitStopsBlockedWriterPromptly(t *testing.T) {
	procLowerKillDelay(t, time.Minute)
	e, _ := bombMessageRepo(t, 16, 4<<20)
	start := time.Now()
	err := streamGit(context.Background(), "", nil, nil, 64<<20, func(r io.Reader) error {
		if _, err := io.ReadFull(r, make([]byte, 1)); err != nil {
			return err
		}
		return errStopReading
	}, "--git-dir="+e.RepoPath(1), "cat-file", "commit", "main")
	if err != nil {
		t.Fatalf("streamGit: %v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("git took %v to stop", took)
	}
}

func TestSetMaxDiffFiles(t *testing.T) {
	e := NewEngine(t.TempDir())
	for _, step := range []struct{ set, want int }{
		{0, DefaultMaxDiffFiles},
		{-1, DefaultMaxDiffFiles},
		{7, 7},
		{0, 7},
		{MaxDiffFilesCeiling, MaxDiffFilesCeiling},
		{MaxDiffFilesCeiling + 1, MaxDiffFilesCeiling},
	} {
		e.SetMaxDiffFiles(step.set)
		if e.maxDiffFiles != step.want {
			t.Fatalf("SetMaxDiffFiles(%d): limit = %d, want %d", step.set, e.maxDiffFiles, step.want)
		}
	}
}
