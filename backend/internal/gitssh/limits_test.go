package gitssh

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"gitly/internal/git"
	"gitly/internal/limit"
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

// dialRaw opens a TCP connection and never signs in. It reports whether the
// server took the connection: it then sends its SSH version line at once.
func dialRaw(t *testing.T, addr string) (conn net.Conn, admitted bool) {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 4)
	_, err = io.ReadFull(conn, buf)
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		t.Fatal("the server neither served nor closed the connection")
	}
	return conn, err == nil && string(buf) == "SSH-"
}

// TestSSHConnectionLimits is a hostile test: clients that never sign in may
// not hold more connections than the caps.
func TestSSHConnectionLimits(t *testing.T) {
	for _, tt := range []struct {
		name          string
		total, perKey int
	}{
		{"per IP", 10, 2},
		{"total", 2, 10},
	} {
		t.Run(tt.name, func(t *testing.T) {
			addr := startRevocationTestServer(t, newMockSSHBackend(), func(s *Server) {
				s.connLimit = limit.New(tt.total, tt.perKey)
			})
			first, ok := dialRaw(t, addr)
			if !ok {
				t.Fatal("first connection refused")
			}
			if _, ok := dialRaw(t, addr); !ok {
				t.Fatal("second connection refused")
			}
			if _, ok := dialRaw(t, addr); ok {
				t.Fatal("third connection served past a cap of 2")
			}

			// Closing one frees its slot.
			_ = first.Close()
			waitFor(t, "a free connection slot", func() bool {
				_, ok := dialRaw(t, addr)
				return ok
			})
		})
	}
}

// TestSSHConnectionLimitIsPerIP checks that an address at its cap does not
// lock out other addresses.
func TestSSHConnectionLimitIsPerIP(t *testing.T) {
	connLimit := limit.New(10, 1)
	if _, err := connLimit.Acquire(limit.IPKey("192.0.2.1:5000")); err != nil {
		t.Fatal(err)
	}
	addr := startRevocationTestServer(t, newMockSSHBackend(), func(s *Server) {
		s.connLimit = connLimit
	})
	if _, ok := dialRaw(t, addr); !ok {
		t.Fatal("connection refused because of another address")
	}
}

// holdUploadPack starts git-upload-pack on client and leaves it waiting for
// input. The returned func ends the command and waits for it.
func holdUploadPack(t *testing.T, client *ssh.Client) (finish func()) {
	t.Helper()
	sess, err := client.NewSession()
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	stdin, err := sess.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := sess.Start("git-upload-pack 'alice/demo.git'"); err != nil {
		t.Fatal(err)
	}
	readAdvertisement(t, stdout) // git is running now
	return func() {
		t.Helper()
		_, _ = io.WriteString(stdin, "0000")
		_ = stdin.Close()
		if err := sess.Wait(); err != nil {
			t.Fatalf("held upload-pack: %v", err)
		}
	}
}

const tooManyCommands = "too many git commands running"

// TestSSHUserCommandLimit is a hostile test: a user may not get past the
// command cap by opening more connections.
func TestSSHUserCommandLimit(t *testing.T) {
	_, alice, aliceFP := generateTestClientKey(t)
	_, bob, bobFP := generateTestClientKey(t)
	backend := newMockSSHBackend()
	backend.addKey(aliceFP, 1)
	backend.addKey(bobFP, 2)
	addr := startRevocationTestServer(t, backend, func(s *Server) {
		s.userCommands = limit.New(0, 2)
	})
	backend.addRepo("alice", "demo", &sshRepo{id: 7, isPrivate: true, readers: map[int64]bool{1: true, 2: true}})

	first, second := dialAs(t, addr, alice), dialAs(t, addr, alice)
	finish := holdUploadPack(t, first)
	holdUploadPack(t, second)

	resolves := backend.resolveCount()
	for i, client := range []*ssh.Client{first, second, dialAs(t, addr, alice)} {
		_, stderr, err := runUploadPack(t, client)
		if err == nil || !strings.Contains(stderr, tooManyCommands) {
			t.Fatalf("connection %d: third command: err = %v, stderr = %q, want a refusal", i+1, err, stderr)
		}
	}
	if got := backend.resolveCount(); got != resolves {
		t.Fatalf("refused commands looked up the repo %d times", got-resolves)
	}

	if _, stderr, err := runUploadPack(t, dialAs(t, addr, bob)); err != nil {
		t.Fatalf("another user was refused: %v\n%s", err, stderr)
	}

	finish()
	if _, stderr, err := runUploadPack(t, second); err != nil {
		t.Fatalf("command after a slot was freed: %v\n%s", err, stderr)
	}
}

// TestSSHDisconnectedPushKeepsItsSlot is a hostile test: dropping the
// connection does not free the slot of a push that is still running.
func TestSSHDisconnectedPushKeepsItsSlot(t *testing.T) {
	hook := newBlockingHook(t, "pre-receive", "")
	d := newDisconnectEnv(t, hook.dir, func(s *Server) {
		s.userCommands = limit.New(0, 1)
	})
	_, signer, fp := generateTestClientKey(t)
	d.backend.addKey(fp, 1)
	d.commit(t, "push then disconnect")
	_, _, commands, pack := d.buildPush(t, sideBand)

	conn := d.startPush(t, append(commands, pack...))
	hook.waitBlocked(t)
	d.disconnect(t, conn)

	client := dialAs(t, d.addr, signer)
	if _, stderr, err := runUploadPack(t, client); err == nil || !strings.Contains(stderr, tooManyCommands) {
		t.Fatalf("command while the push runs: err = %v, stderr = %q, want a refusal", err, stderr)
	}
	hook.unblock(t)
	waitFor(t, "the push to free its slot", func() bool {
		_, _, err := runUploadPack(t, client)
		return err == nil
	})
}

// failingListener returns err from the first failures calls to Accept.
type failingListener struct {
	net.Listener
	err      error
	failures int64
	calls    atomic.Int64
}

func (l *failingListener) Accept() (net.Conn, error) {
	if l.calls.Add(1) <= l.failures {
		return nil, l.err
	}
	return l.Listener.Accept()
}

// serveFailing serves on a listener that fails with err the first failures
// times. The channel gets the result of Serve.
func serveFailing(t *testing.T, err error, failures int64) (*Server, *failingListener, <-chan error) {
	t.Helper()
	srv, newErr := NewServer("127.0.0.1:0", filepath.Join(t.TempDir(), "host_ed25519"), git.NewEngine(t.TempDir()), newMockSSHBackend())
	if newErr != nil {
		t.Fatalf("NewServer: %v", newErr)
	}
	inner, listenErr := net.Listen("tcp", "127.0.0.1:0")
	if listenErr != nil {
		t.Fatalf("listen: %v", listenErr)
	}
	ln := &failingListener{Listener: inner, err: err, failures: failures}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return srv, ln, served
}

func waitServed(t *testing.T, served <-chan error) error {
	t.Helper()
	select {
	case err := <-served:
		return err
	case <-time.After(waitDeadline):
		t.Fatal("Serve did not return")
		return nil
	}
}

// errTooManyFiles is what Accept returns when the process is out of file
// descriptors.
var errTooManyFiles = &net.OpError{Op: "accept", Net: "tcp", Err: os.NewSyscallError("accept", syscall.EMFILE)}

// TestSSHAcceptRetriesTemporaryError checks that running out of file
// descriptors does not end Serve, which would stop the whole process.
func TestSSHAcceptRetriesTemporaryError(t *testing.T) {
	_, ln, served := serveFailing(t, errTooManyFiles, 1)
	if _, ok := dialRaw(t, ln.Addr().String()); !ok {
		select {
		case err := <-served:
			t.Fatalf("Serve returned %v", err)
		default:
			t.Fatal("connection refused after a temporary accept error")
		}
	}
}

// TestSSHCloseDuringAcceptRetry checks that Close ends the retries.
func TestSSHCloseDuringAcceptRetry(t *testing.T) {
	srv, ln, served := serveFailing(t, errTooManyFiles, 1<<40)
	waitFor(t, "some accept retries", func() bool { return ln.calls.Load() >= 3 })
	if err := srv.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := waitServed(t, served); err != nil {
		t.Fatalf("Serve after Close = %v, want nil", err)
	}
}

func TestSSHAcceptPermanentError(t *testing.T) {
	broken := errors.New("listener broken")
	_, _, served := serveFailing(t, broken, 1)
	if err := waitServed(t, served); !errors.Is(err, broken) {
		t.Fatalf("Serve = %v, want %v", err, broken)
	}
}
