package gitssh

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSSHPushSizeLimit(t *testing.T) {
	keyPath, _, fp := generateTestClientKey(t)
	backend := newMockSSHBackend()
	backend.addKey(fp, 1)
	addr := startRevocationTestServer(t, backend, func(s *Server) {
		WithMaxPushSize(64 << 10)(s)
	})
	_, portStr, _ := net.SplitHostPort(addr)
	port, _ := strconv.Atoi(portStr)
	remote := "ssh://git@" + addr + "/alice/demo.git"

	work := filepath.Join(t.TempDir(), "work")
	if out, err := runGitWithSSH(t, "", keyPath, port, "clone", remote, work); err != nil {
		t.Fatalf("clone: %v\n%s", err, out)
	}
	git := func(args ...string) (string, error) {
		return runGitWithSSH(t, work, keyPath, port, args...)
	}

	// Push under the limit works.
	if out, err := git("checkout", "-q", "-b", "small", "main"); err != nil {
		t.Fatalf("checkout: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(work, "small.txt"), []byte("small\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := git("add", "small.txt"); err != nil {
		t.Fatalf("add: %v\n%s", err, out)
	}
	if out, err := git("commit", "-m", "small"); err != nil {
		t.Fatalf("commit: %v\n%s", err, out)
	}
	if out, err := git("push", "origin", "small"); err != nil {
		t.Fatalf("push under the limit failed: %v\n%s", err, out)
	}

	// Push over the limit is rejected. Random bytes do not compress, so
	// the pack is about 512 KiB.
	if out, err := git("checkout", "-q", "-b", "big", "main"); err != nil {
		t.Fatalf("checkout: %v\n%s", err, out)
	}
	writeRandom(t, filepath.Join(work, "big.bin"), 512<<10)
	if out, err := git("add", "big.bin"); err != nil {
		t.Fatalf("add: %v\n%s", err, out)
	}
	if out, err := git("commit", "-m", "big"); err != nil {
		t.Fatalf("commit: %v\n%s", err, out)
	}
	out, err := git("push", "origin", "big")
	if err == nil {
		t.Fatalf("push over the limit succeeded:\n%s", out)
	}
	if !strings.Contains(out, "pack exceeds maximum allowed size") {
		t.Fatalf("expected git's size error, got:\n%s", out)
	}

	refs, err := git("ls-remote", "origin")
	if err != nil {
		t.Fatalf("ls-remote: %v\n%s", err, refs)
	}
	if !strings.Contains(refs, "refs/heads/small") {
		t.Fatalf("refs/heads/small missing:\n%s", refs)
	}
	if strings.Contains(refs, "refs/heads/big") {
		t.Fatalf("rejected push created refs/heads/big:\n%s", refs)
	}
}

func writeRandom(t *testing.T, path string, size int) {
	t.Helper()
	f, err := os.Open("/dev/urandom")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	buf := make([]byte, size)
	if _, err := io.ReadFull(f, buf); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestSSHSessionChannelCap is a hostile test: one connection may not open
// more session channels at once than the cap.
func TestSSHSessionChannelCap(t *testing.T) {
	_, signer, fp := generateTestClientKey(t)
	backend := newMockSSHBackend()
	backend.addKey(fp, 1)
	addr := startRevocationTestServer(t, backend, func(s *Server) {
		s.maxSessions = 2
	})
	client := dialAs(t, addr, signer)

	for i := 0; i < 2; i++ {
		sess, err := client.NewSession()
		if err != nil {
			t.Fatalf("session %d under the cap refused: %v", i+1, err)
		}
		defer sess.Close()
	}
	if sess, err := client.NewSession(); err == nil {
		_ = sess.Close()
		t.Fatal("third session opened past a cap of 2")
	}
}

// TestSSHIdleConnectionClosed checks that a connection with no traffic is
// closed after the idle timeout.
func TestSSHIdleConnectionClosed(t *testing.T) {
	_, signer, fp := generateTestClientKey(t)
	backend := newMockSSHBackend()
	backend.addKey(fp, 1)
	addr := startRevocationTestServer(t, backend, func(s *Server) {
		s.idleTimeout = 200 * time.Millisecond
	})
	client := dialAs(t, addr, signer)

	done := make(chan struct{})
	go func() {
		_ = client.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("idle connection was not closed")
	}
}

// TestSSHCommandTimeout checks that a git command that runs past the
// command timeout is stopped, here upload-pack waiting forever for the
// client's wants.
func TestSSHCommandTimeout(t *testing.T) {
	_, signer, fp := generateTestClientKey(t)
	backend := newMockSSHBackend()
	backend.addKey(fp, 1)
	addr := startRevocationTestServer(t, backend, func(s *Server) {
		s.commandTimeout = 300 * time.Millisecond
	})
	client := dialAs(t, addr, signer)
	sess, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	stdin, err := sess.StdinPipe() // never written or closed
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	sess.Stdout = io.Discard
	if err := sess.Start("git-upload-pack 'alice/demo.git'"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- sess.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("stopped command exited 0")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("command ran past the command timeout")
	}
}
