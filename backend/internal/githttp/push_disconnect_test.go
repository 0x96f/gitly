package githttp

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitly/internal/git"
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

func waitClosed(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(waitDeadline):
		t.Fatalf("timed out waiting for %s", what)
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
	waitFor(t, "the hook to start", func() bool { return fileExists(b.marker) })
}

func (b *blockingHook) unblock(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(b.release, nil, 0o600); err != nil {
		t.Fatalf("release hook: %v", err)
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// lockFiles lists every *.lock file in the server's repo.
func lockFiles(t *testing.T, engine *git.Engine) []string {
	t.Helper()
	var locks []string
	err := filepath.WalkDir(engine.RepoPath(1), func(path string, _ fs.DirEntry, err error) error {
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

// buildPush returns a receive-pack request that moves main to the HEAD of
// work, split into the ref update commands and the pack.
func buildPush(t *testing.T, engine *git.Engine, work string) (oldID, newID string, commands, pack []byte) {
	t.Helper()
	oldID = serverRef(t, engine, "refs/heads/main")
	out, err := runGitCmd(t, work, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v\n%s", err, out)
	}
	newID = strings.TrimSpace(out)
	cmd := exec.Command("git", "pack-objects", "--stdout", "--revs", "-q")
	cmd.Dir = work
	cmd.Stdin = strings.NewReader(newID + "\n^" + oldID + "\n")
	pack, err = cmd.Output()
	if err != nil {
		t.Fatalf("pack-objects: %v", err)
	}
	commands = []byte(pktLine(oldID+" "+newID+" refs/heads/main\x00report-status side-band-64k\n") + "0000")
	return oldID, newID, commands, pack
}

// watchedPush is a push request on its own TCP connection, together with
// what the server sees of it.
type watchedPush struct {
	conn net.Conn
	// gone is closed when the server noticed the disconnect.
	gone <-chan struct{}
	// done is closed when the handler returned.
	done <-chan struct{}
}

// startPush serves h on a new server and sends it a receive-pack request.
// headers are extra header lines and body is sent as it is.
func startPush(t *testing.T, h *Handler, headers string, body []byte) *watchedPush {
	t.Helper()
	ctxCh := make(chan context.Context, 1)
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		ctxCh <- r.Context()
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	var req bytes.Buffer
	fmt.Fprintf(&req, "POST /alice/demo.git/git-receive-pack HTTP/1.1\r\nHost: x\r\n"+
		"Content-Type: application/x-git-receive-pack-request\r\nAuthorization: Basic %s\r\n%s\r\n",
		base64.StdEncoding.EncodeToString([]byte("alice:pw")), headers)
	req.Write(body)
	if _, err := conn.Write(req.Bytes()); err != nil {
		t.Fatalf("send push: %v", err)
	}
	select {
	case ctx := <-ctxCh:
		return &watchedPush{conn: conn, gone: ctx.Done(), done: done}
	case <-time.After(waitDeadline):
		t.Fatal("the request did not reach the handler")
		return nil
	}
}

// disconnect drops the connection and waits until the server noticed.
func (p *watchedPush) disconnect(t *testing.T) {
	t.Helper()
	_ = p.conn.Close()
	waitClosed(t, "the server to notice the disconnect", p.gone)
}

func gzipped(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// blockRules makes the server use the hooks dir of a test's own hook. The
// rule itself does not matter.
var blockRules = []protect.Rule{{Branch: "main", BlockForcePushes: true}}

// TestHTTPPushFinishesAfterDisconnect: the client sent its whole push and
// drops the connection while the pre-receive hook runs. The push must still
// finish, and OnPush must run once.
func TestHTTPPushFinishesAfterDisconnect(t *testing.T) {
	for _, encoding := range []string{"identity", "gzip"} {
		t.Run(encoding, func(t *testing.T) {
			srv, h, engine, backend := newLimitsTestServer(t, nil)
			work := cloneDemo(t, srv.URL)
			commitFile(t, work, "a.txt", "a\n", "push then disconnect")
			_, newID, commands, pack := buildPush(t, engine, work)
			hook := newBlockingHook(t, "pre-receive", "")
			setRepoPushRules(backend, blockRules, hook.dir)

			body := append(commands, pack...)
			if encoding == "gzip" {
				body = gzipped(t, body)
			}
			p := startPush(t, h, fmt.Sprintf("Content-Encoding: %s\r\nContent-Length: %d\r\n", encoding, len(body)), body)
			hook.waitBlocked(t)
			p.disconnect(t)
			hook.unblock(t)
			waitClosed(t, "the handler to return", p.done)

			if got := serverRef(t, engine, "refs/heads/main"); got != newID {
				t.Fatalf("main = %q after the push, want %s", got, newID)
			}
			if n := backend.pushes(); len(n) != 1 || n[0] != 1 {
				t.Fatalf("OnPush calls = %v, want one for repo 1", n)
			}
		})
	}
}

// TestHTTPPushGraceExpiryLeavesNoLock: a push that is still in its ref
// update when the grace ends is stopped, and git removes its ref locks, so
// the next push works.
func TestHTTPPushGraceExpiryLeavesNoLock(t *testing.T) {
	srv, h, engine, backend := newLimitsTestServer(t, func(h *Handler) {
		h.pushGrace = 300 * time.Millisecond
	})
	work := cloneDemo(t, srv.URL)
	commitFile(t, work, "a.txt", "a\n", "stopped push")
	oldID, newID, commands, pack := buildPush(t, engine, work)
	hook := newBlockingHook(t, "reference-transaction", `[ "$1" = prepared ] || exit 0`)
	setRepoPushRules(backend, blockRules, hook.dir)

	body := append(commands, pack...)
	p := startPush(t, h, fmt.Sprintf("Content-Length: %d\r\n", len(body)), body)
	hook.waitBlocked(t)
	if len(lockFiles(t, engine)) == 0 {
		t.Fatal("git holds no lock while the hook blocks, so this test checks nothing")
	}
	p.disconnect(t)
	waitClosed(t, "the handler to return", p.done)

	if locks := lockFiles(t, engine); len(locks) != 0 {
		t.Fatalf("lock files left behind: %v", locks)
	}
	if got := serverRef(t, engine, "refs/heads/main"); got != oldID {
		t.Fatalf("main = %q after a stopped push, want %s", got, oldID)
	}
	if n := backend.pushes(); len(n) != 1 {
		t.Fatalf("OnPush calls = %v, want one", n)
	}

	hook.unblock(t)
	if out, err := runGitCmd(t, work, "push", "origin", "main"); err != nil {
		t.Fatalf("push after a stopped push: %v\n%s", err, out)
	}
	if got := serverRef(t, engine, "refs/heads/main"); got != newID {
		t.Fatalf("main = %q after the second push, want %s", got, newID)
	}
}

// TestHTTPDisconnectMidPack is a hostile test: the client drops the
// connection in the middle of the pack. No ref may change, and git must end
// at once instead of using the grace.
func TestHTTPDisconnectMidPack(t *testing.T) {
	encode := map[string]func(t *testing.T, half []byte) (headers string, body []byte){
		"content length": func(_ *testing.T, half []byte) (string, []byte) {
			return fmt.Sprintf("Content-Length: %d\r\n", 2*len(half)), half
		},
		"chunked": func(_ *testing.T, half []byte) (string, []byte) {
			return "Transfer-Encoding: chunked\r\n", fmt.Appendf(nil, "%x\r\n%s\r\n", len(half), half)
		},
		"gzip": func(t *testing.T, half []byte) (string, []byte) {
			var buf bytes.Buffer
			gz := gzip.NewWriter(&buf)
			_, _ = gz.Write(half)
			// Flush, so git gets all of the first half before the cut.
			if err := gz.Flush(); err != nil {
				t.Fatal(err)
			}
			return fmt.Sprintf("Content-Encoding: gzip\r\nContent-Length: %d\r\n", 2*buf.Len()), buf.Bytes()
		},
	}
	for name, enc := range encode {
		t.Run(name, func(t *testing.T) {
			srv, h, engine, backend := newLimitsTestServer(t, nil)
			work := cloneDemo(t, srv.URL)
			writeRandomFile(t, filepath.Join(work, "big.bin"), 256<<10)
			commitFile(t, work, "a.txt", "a\n", "small")
			if out, err := runGitCmd(t, work, "add", "big.bin"); err != nil {
				t.Fatalf("add: %v\n%s", err, out)
			}
			if out, err := runGitCmd(t, work, "commit", "-m", "big"); err != nil {
				t.Fatalf("commit: %v\n%s", err, out)
			}
			oldID, _, commands, pack := buildPush(t, engine, work)

			headers, body := enc(t, append(commands, pack[:len(pack)/2]...))
			p := startPush(t, h, headers, body)
			// The quarantine dir shows that git is reading the pack.
			waitFor(t, "git to read the pack", func() bool { return len(quarantineDirs(t, engine)) > 0 })
			select {
			case <-p.done:
				t.Fatal("the push ended before the disconnect")
			default:
			}
			_ = p.conn.Close()
			waitClosed(t, "the handler to return", p.done)

			if got := serverRef(t, engine, "refs/heads/main"); got != oldID {
				t.Fatalf("main = %q after a cut-off push, want %s", got, oldID)
			}
			if left := append(lockFiles(t, engine), quarantineDirs(t, engine)...); len(left) != 0 {
				t.Fatalf("left behind: %v", left)
			}
			if n := backend.pushes(); len(n) != 1 {
				t.Fatalf("OnPush calls = %v, want one", n)
			}
		})
	}
}

// quarantineDirs lists the dirs in which receive-pack keeps the objects of
// pushes that are not accepted yet.
func quarantineDirs(t *testing.T, engine *git.Engine) []string {
	t.Helper()
	dirs, err := filepath.Glob(filepath.Join(engine.RepoPath(1), "objects", "tmp_objdir-*"))
	if err != nil {
		t.Fatal(err)
	}
	return dirs
}

// TestHTTPBeginShutdownStopsPush: after BeginShutdown a push that does not
// finish is stopped after the shutdown grace, whatever its client does. The
// handler returns soon, and git removes its ref locks.
func TestHTTPBeginShutdownStopsPush(t *testing.T) {
	for _, tc := range []struct {
		name      string
		gone      bool // the client disconnects before the shutdown
		midUpload bool // the client sent half of the pack and is silent
		early     bool // the shutdown begins before the push
	}{
		{name: "client connected"},
		{name: "client gone", gone: true},
		{name: "client silent mid-upload", midUpload: true},
		{name: "push starts after the shutdown", early: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, h, engine, backend := newLimitsTestServer(t, func(h *Handler) {
				h.shutdownGrace = 500 * time.Millisecond
			})
			work := cloneDemo(t, srv.URL)
			commitFile(t, work, "a.txt", "a\n", "push during shutdown")
			oldID, _, commands, pack := buildPush(t, engine, work)
			hook := newBlockingHook(t, "reference-transaction", `[ "$1" = prepared ] || exit 0`)
			setRepoPushRules(backend, blockRules, hook.dir)

			body := append(commands, pack...)
			size := len(body)
			if tc.midUpload {
				body = body[:len(commands)+len(pack)/2]
			}
			if tc.early {
				h.BeginShutdown()
			}
			p := startPush(t, h, fmt.Sprintf("Content-Length: %d\r\n", size), body)
			switch {
			case tc.midUpload:
				waitFor(t, "git to read the pack", func() bool { return len(quarantineDirs(t, engine)) > 0 })
			case !tc.early:
				hook.waitBlocked(t)
				if len(lockFiles(t, engine)) == 0 {
					t.Fatal("git holds no lock while the hook blocks, so this test checks nothing")
				}
			}
			if tc.gone {
				p.disconnect(t)
			}

			// More than one call at once must be safe.
			for range 3 {
				go h.BeginShutdown()
			}
			select {
			case <-p.done:
			case <-time.After(5 * time.Second):
				t.Fatal("the handler still runs long after the shutdown grace")
			}

			// A stopped git keeps its quarantine dir, because it does not
			// remove that on a signal. git gc removes it later.
			if locks := lockFiles(t, engine); len(locks) != 0 {
				t.Fatalf("lock files left behind: %v", locks)
			}
			if got := serverRef(t, engine, "refs/heads/main"); got != oldID {
				t.Fatalf("main = %q after a stopped push, want %s", got, oldID)
			}
			if n := backend.pushes(); len(n) != 1 {
				t.Fatalf("OnPush calls = %v, want one", n)
			}
		})
	}
}

// TestHTTPPushFinishesWithinShutdownGrace: a push that ends within the
// shutdown grace succeeds, and its client still gets the reply.
func TestHTTPPushFinishesWithinShutdownGrace(t *testing.T) {
	srv, h, engine, backend := newLimitsTestServer(t, nil)
	work := cloneDemo(t, srv.URL)
	commitFile(t, work, "a.txt", "a\n", "push during shutdown")
	_, newID, commands, pack := buildPush(t, engine, work)
	hook := newBlockingHook(t, "pre-receive", "")
	setRepoPushRules(backend, blockRules, hook.dir)

	body := append(commands, pack...)
	p := startPush(t, h, fmt.Sprintf("Connection: close\r\nContent-Length: %d\r\n", len(body)), body)
	hook.waitBlocked(t)
	h.BeginShutdown()
	hook.unblock(t)

	_ = p.conn.SetReadDeadline(time.Now().Add(waitDeadline))
	reply, err := io.ReadAll(p.conn)
	if err != nil {
		t.Fatalf("read reply: %v", err)
	}
	if !bytes.Contains(reply, []byte("ok refs/heads/main")) {
		t.Fatalf("the reply does not report success:\n%q", reply)
	}
	waitClosed(t, "the handler to return", p.done)
	if got := serverRef(t, engine, "refs/heads/main"); got != newID {
		t.Fatalf("main = %q after the push, want %s", got, newID)
	}
	if n := backend.pushes(); len(n) != 1 {
		t.Fatalf("OnPush calls = %v, want one", n)
	}
}
