package gitssh

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"gitly/internal/protect"
)

// waitDeadline bounds every wait in these tests. It is far below
// defaultPushGrace, so a push that only ends with the grace fails the test.
const waitDeadline = 15 * time.Second

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitDeadline)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// blockingHook is a hook script that creates a marker file and then waits
// for a release file.
type blockingHook struct {
	dir     string
	marker  string
	release string
}

// newBlockingHook writes the hook called name to a new hooks dir. guard is
// shell code that runs first. The hook also stops when the test cleanup
// releases it or removes the marker, and after about a minute.
func newBlockingHook(t *testing.T, name, guard string) *blockingHook {
	t.Helper()
	files := t.TempDir()
	b := &blockingHook{dir: t.TempDir(), marker: filepath.Join(files, "marker"), release: filepath.Join(files, "release")}
	// The two messages after the release are writes to a client that is
	// already gone. They must not stop the push.
	script := fmt.Sprintf(`#!/bin/sh
%s
cat >/dev/null
: >'%s'
i=0
while [ -e '%s' ] && [ ! -e '%s' ] && [ $i -lt 1200 ]; do sleep 0.05; i=$((i+1)); done
echo one >&2
sleep 0.1
echo two >&2
`, guard, b.marker, b.marker, b.release)
	if err := os.WriteFile(filepath.Join(b.dir, name), []byte(script), 0o700); err != nil {
		t.Fatalf("write hook: %v", err)
	}
	t.Cleanup(func() { _ = os.WriteFile(b.release, nil, 0o600) })
	return b
}

func (b *blockingHook) waitBlocked(t *testing.T) {
	t.Helper()
	waitFor(t, "the hook to start", func() bool {
		_, err := os.Stat(b.marker)
		return err == nil
	})
}

func (b *blockingHook) unblock(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(b.release, nil, 0o600); err != nil {
		t.Fatalf("release hook: %v", err)
	}
}

// ctxBackend remembers the context of the last command, which ends when the
// server notices that the connection is gone.
type ctxBackend struct {
	*mockSSHBackend
	ctxMu sync.Mutex
	last  context.Context
}

func (b *ctxBackend) ResolveRepoAccess(ctx context.Context, owner, repo string, userID int64) (*RepoAccess, error) {
	b.ctxMu.Lock()
	b.last = ctx
	b.ctxMu.Unlock()
	return b.mockSSHBackend.ResolveRepoAccess(ctx, owner, repo, userID)
}

func (b *ctxBackend) lastCtx() context.Context {
	b.ctxMu.Lock()
	defer b.ctxMu.Unlock()
	return b.last
}

// blockRules makes the server use the hooks dir of a test's own hook. The
// rule itself does not matter.
var blockRules = []protect.Rule{{Branch: "main", BlockForcePushes: true}}

// disconnectEnv is a push env that can also look at the server itself.
type disconnectEnv struct {
	*sshPushEnv
	srv *Server
	ctx *ctxBackend
}

func newDisconnectEnv(t *testing.T, hooksDir string, tweak func(*Server)) *disconnectEnv {
	t.Helper()
	d := &disconnectEnv{}
	var rules []protect.Rule
	if hooksDir != "" {
		rules = blockRules
	}
	d.sshPushEnv = newSSHPushEnv(t, rules, hooksDir, func(s *Server) {
		d.srv = s
		d.ctx = &ctxBackend{mockSSHBackend: s.backend.(*mockSSHBackend)}
		s.backend = d.ctx
		if tweak != nil {
			tweak(s)
		}
	})
	return d
}

func (d *disconnectEnv) repoPath() string { return d.srv.engine.RepoPath(7) }

// diskRef reads refs/heads/main from the server's repo, without the server.
func (d *disconnectEnv) diskRef(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("git", "--git-dir", d.repoPath(), "rev-parse", "--verify", "--quiet", "refs/heads/main").Output()
	if err != nil {
		t.Fatalf("read main: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// lockFiles lists every *.lock file in the server's repo.
func (d *disconnectEnv) lockFiles(t *testing.T) []string {
	t.Helper()
	var locks []string
	err := filepath.WalkDir(d.repoPath(), func(path string, _ fs.DirEntry, err error) error {
		if os.IsNotExist(err) {
			return nil // git removed it while we walked
		}
		if err == nil && strings.HasSuffix(path, ".lock") {
			locks = append(locks, path)
		}
		return err
	})
	if err != nil {
		t.Fatalf("walk repo: %v", err)
	}
	return locks
}

// quarantineDirs lists the dirs in which receive-pack keeps the objects of
// pushes that are not accepted yet.
func (d *disconnectEnv) quarantineDirs(t *testing.T) []string {
	t.Helper()
	dirs, err := filepath.Glob(filepath.Join(d.repoPath(), "objects", "tmp_objdir-*"))
	if err != nil {
		t.Fatal(err)
	}
	return dirs
}

// waitHandlersDone waits until no connection is left on the server, so no
// push or OnPush call is still running.
func (d *disconnectEnv) waitHandlersDone(t *testing.T) {
	t.Helper()
	waitFor(t, "the connection handlers to end", func() bool {
		d.srv.mu.Lock()
		defer d.srv.mu.Unlock()
		return len(d.srv.conns) == 0
	})
}

func (d *disconnectEnv) wantOnePush(t *testing.T) {
	t.Helper()
	if p := d.backend.pushes(); len(p) != 1 || p[0] != 7 {
		t.Fatalf("OnPush calls = %v, want one for repo 7", p)
	}
}

// buildPush returns a receive-pack request that moves main to the HEAD of
// the work dir, split into the ref update commands and the pack. caps are
// the capabilities the client asks for.
func (d *disconnectEnv) buildPush(t *testing.T, caps string) (oldID, newID string, commands, pack []byte) {
	t.Helper()
	oldID = d.diskRef(t)
	out, err := d.git(t, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v\n%s", err, out)
	}
	newID = strings.TrimSpace(out)
	cmd := exec.Command("git", "pack-objects", "--stdout", "--revs", "-q")
	cmd.Dir = d.work
	cmd.Stdin = strings.NewReader(newID + "\n^" + oldID + "\n")
	pack, err = cmd.Output()
	if err != nil {
		t.Fatalf("pack-objects: %v", err)
	}
	commands = []byte(pktLine(oldID+" "+newID+" refs/heads/main\x00"+caps+"\n") + "0000")
	return oldID, newID, commands, pack
}

// startPush opens a TCP connection and sends body to receive-pack on it. It
// returns the connection, so the test can drop it.
func (d *disconnectEnv) startPush(t *testing.T, body []byte) net.Conn {
	t.Helper()
	_, signer, fp := generateTestClientKey(t)
	d.backend.addKey(fp, 1)
	conn, err := net.Dial("tcp", d.addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	sshConn, chans, reqs, err := ssh.NewClientConn(conn, d.addr, &ssh.ClientConfig{
		User:            "git",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		t.Fatalf("ssh handshake: %v", err)
	}
	sess, err := ssh.NewClient(sshConn, chans, reqs).NewSession()
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		t.Fatalf("stdin: %v", err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout: %v", err)
	}
	if err := sess.Start("git-receive-pack 'alice/demo.git'"); err != nil {
		t.Fatalf("start: %v", err)
	}
	readAdvertisement(t, stdout)
	go func() { _, _ = io.Copy(io.Discard, stdout) }()
	if _, err := stdin.Write(body); err != nil {
		t.Fatalf("send push: %v", err)
	}
	return conn
}

// disconnect drops the connection and waits until the server noticed.
func (d *disconnectEnv) disconnect(t *testing.T, conn net.Conn) {
	t.Helper()
	ctx := d.ctx.lastCtx()
	_ = conn.Close()
	select {
	case <-ctx.Done():
	case <-time.After(waitDeadline):
		t.Fatal("timed out waiting for the server to notice the disconnect")
	}
}

func (d *disconnectEnv) commit(t *testing.T, msg string) {
	t.Helper()
	if out, err := d.git(t, "commit", "--allow-empty", "-m", msg); err != nil {
		t.Fatalf("commit: %v\n%s", err, out)
	}
}

// sideBand are the capabilities a normal git client asks for.
const sideBand = "report-status side-band-64k"

// guardPrepared makes a reference-transaction hook block only while git
// holds the ref locks.
const guardPrepared = `[ "$1" = prepared ] || exit 0`

// TestSSHPushFinishesAfterDisconnect: the client sent its whole push and
// drops the connection while the pre-receive hook runs. The push must still
// finish, and OnPush must run once. Without side-band, the hook writes to
// git's stderr itself, so it would die if the server stopped reading that.
func TestSSHPushFinishesAfterDisconnect(t *testing.T) {
	for _, caps := range []string{sideBand, "report-status"} {
		t.Run(caps, func(t *testing.T) {
			hook := newBlockingHook(t, "pre-receive", "")
			d := newDisconnectEnv(t, hook.dir, nil)
			d.commit(t, "push then disconnect")
			_, newID, commands, pack := d.buildPush(t, caps)

			conn := d.startPush(t, append(commands, pack...))
			hook.waitBlocked(t)
			d.disconnect(t, conn)
			hook.unblock(t)
			d.waitHandlersDone(t)

			if got := d.diskRef(t); got != newID {
				t.Fatalf("main = %q after the push, want %s", got, newID)
			}
			d.wantOnePush(t)
		})
	}
}

// TestSSHPushGraceExpiryLeavesNoLock: a push that is still in its ref
// update when the grace ends is stopped, and git removes its ref locks, so
// the next push works.
func TestSSHPushGraceExpiryLeavesNoLock(t *testing.T) {
	hook := newBlockingHook(t, "reference-transaction", guardPrepared)
	d := newDisconnectEnv(t, hook.dir, func(s *Server) { s.pushGrace = 300 * time.Millisecond })
	d.commit(t, "stopped push")
	oldID, newID, commands, pack := d.buildPush(t, sideBand)

	conn := d.startPush(t, append(commands, pack...))
	hook.waitBlocked(t)
	if len(d.lockFiles(t)) == 0 {
		t.Fatal("git holds no lock while the hook blocks, so this test checks nothing")
	}
	d.disconnect(t, conn)
	d.waitHandlersDone(t)

	if locks := d.lockFiles(t); len(locks) != 0 {
		t.Fatalf("lock files left behind: %v", locks)
	}
	if got := d.diskRef(t); got != oldID {
		t.Fatalf("main = %q after a stopped push, want %s", got, oldID)
	}
	d.wantOnePush(t)

	hook.unblock(t)
	if out, err := d.git(t, "push", "origin", "main"); err != nil {
		t.Fatalf("push after a stopped push: %v\n%s", err, out)
	}
	if got := d.diskRef(t); got != newID {
		t.Fatalf("main = %q after the second push, want %s", got, newID)
	}
}

// TestSSHDisconnectMidPack is a hostile test: the client drops the
// connection in the middle of the pack. No ref may change, and git must end
// at once instead of using the grace.
func TestSSHDisconnectMidPack(t *testing.T) {
	d := newDisconnectEnv(t, "", nil)
	writeRandom(t, filepath.Join(d.work, "big.bin"), 256<<10)
	if out, err := d.git(t, "add", "big.bin"); err != nil {
		t.Fatalf("add: %v\n%s", err, out)
	}
	d.commit(t, "big")
	oldID, _, commands, pack := d.buildPush(t, sideBand)

	conn := d.startPush(t, append(commands, pack[:len(pack)/2]...))
	// The quarantine dir shows that git is reading the pack.
	waitFor(t, "git to read the pack", func() bool { return len(d.quarantineDirs(t)) > 0 })
	if p := d.backend.pushes(); len(p) != 0 {
		t.Fatal("the push ended before the disconnect")
	}
	d.disconnect(t, conn)
	d.waitHandlersDone(t)

	if got := d.diskRef(t); got != oldID {
		t.Fatalf("main = %q after a cut-off push, want %s", got, oldID)
	}
	if left := append(d.lockFiles(t), d.quarantineDirs(t)...); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
	d.wantOnePush(t)
}

// TestSSHCloseStopsBlockedPush: Close does not wait for the push grace. It
// stops a blocked push after the shutdown grace, and git removes its locks.
func TestSSHCloseStopsBlockedPush(t *testing.T) {
	for _, tc := range []struct {
		name string
		gone bool // the client disconnects before Close
	}{
		{"client connected", false},
		{"client gone", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hook := newBlockingHook(t, "reference-transaction", guardPrepared)
			d := newDisconnectEnv(t, hook.dir, func(s *Server) { s.shutdownGrace = 200 * time.Millisecond })
			d.commit(t, "push during shutdown")
			oldID, _, commands, pack := d.buildPush(t, sideBand)

			conn := d.startPush(t, append(commands, pack...))
			hook.waitBlocked(t)
			if len(d.lockFiles(t)) == 0 {
				t.Fatal("git holds no lock while the hook blocks, so this test checks nothing")
			}
			if tc.gone {
				d.disconnect(t, conn)
			}

			closed := make(chan struct{})
			go func() {
				_ = d.srv.Close()
				close(closed)
			}()
			select {
			case <-closed:
			case <-time.After(4 * time.Second):
				t.Fatal("Close still waits for the blocked push")
			}

			if locks := d.lockFiles(t); len(locks) != 0 {
				t.Fatalf("lock files left behind: %v", locks)
			}
			if got := d.diskRef(t); got != oldID {
				t.Fatalf("main = %q after a stopped push, want %s", got, oldID)
			}
			d.wantOnePush(t)
		})
	}
}

// slowOnPushBackend is a backend whose OnPush blocks until release is closed.
type slowOnPushBackend struct {
	Backend
	started chan struct{} // closed when OnPush starts
	release chan struct{}
}

func (b *slowOnPushBackend) OnPush(ctx context.Context, repoID, pusherID int64) {
	close(b.started)
	<-b.release
	b.Backend.OnPush(ctx, repoID, pusherID)
}

// TestSSHShutdownDeadline: Shutdown does not wait longer than its context
// for a handler that is stuck in OnPush, and returns nil when the handler
// finishes in time.
func TestSSHShutdownDeadline(t *testing.T) {
	for _, tc := range []struct {
		name    string
		stuck   bool // OnPush does not return before the deadline
		timeout time.Duration
		want    error
	}{
		{"stuck handler", true, 200 * time.Millisecond, context.DeadlineExceeded},
		{"handler finishes", false, waitDeadline, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			slow := &slowOnPushBackend{started: make(chan struct{}), release: make(chan struct{})}
			d := newDisconnectEnv(t, "", func(s *Server) {
				slow.Backend = s.backend
				s.backend = slow
			})
			release := sync.OnceFunc(func() { close(slow.release) })
			t.Cleanup(func() {
				release()
				d.waitHandlersDone(t)
			})
			d.commit(t, "push with slow work after it")
			_, _, commands, pack := d.buildPush(t, sideBand)
			d.startPush(t, append(commands, pack...))
			select {
			case <-slow.started:
			case <-time.After(waitDeadline):
				t.Fatal("OnPush did not start")
			}

			ctx, cancel := context.WithTimeout(context.Background(), tc.timeout)
			defer cancel()
			result := make(chan error, 1)
			go func() { result <- d.srv.Shutdown(ctx) }()
			if !tc.stuck {
				select {
				case err := <-result:
					t.Fatalf("Shutdown returned %v while OnPush still ran", err)
				case <-time.After(100 * time.Millisecond):
				}
				release()
			}
			select {
			case err := <-result:
				if !errors.Is(err, tc.want) {
					t.Fatalf("Shutdown = %v, want %v", err, tc.want)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Shutdown still waits for the handler")
			}
			if err := d.srv.Shutdown(context.Background()); err != nil {
				t.Fatalf("second Shutdown = %v, want nil", err)
			}
		})
	}
}
