package githttp

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gitly/internal/auth"
	"gitly/internal/git"
	"gitly/internal/limit"
)

// newLimitsTestServer starts a handler over one public repo, alice/demo,
// that user 10 (alice, password "pw") can write. tweak can change the
// handler's limits before it serves.
func newLimitsTestServer(t *testing.T, tweak func(*Handler)) (*httptest.Server, *Handler, *git.Engine, *mockBackend) {
	t.Helper()
	engine := git.NewEngine(t.TempDir())
	if err := engine.InitWithReadme(context.Background(), 1, "main", "demo", "", "Alice", "alice@example.com"); err != nil {
		t.Fatalf("init repo: %v", err)
	}
	backend := newMockBackend()
	backend.addCred("alice", "pw", AuthUser{UserID: 10})
	backend.addRepo("alice", "demo", &testRepo{id: 1, writers: map[int64]bool{10: true}})
	h := NewHandler(engine, backend)
	if tweak != nil {
		tweak(h)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv, h, engine, backend
}

func refExists(t *testing.T, engine *git.Engine, ref string) bool {
	t.Helper()
	_, err := runGitCmd(t, "", "--git-dir", engine.RepoPath(1), "rev-parse", "--verify", "--quiet", ref)
	return err == nil
}

func writeRandomFile(t *testing.T, path string, size int) {
	t.Helper()
	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("random bytes: %v", err)
	}
	if err := os.WriteFile(path, buf, 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
}

func TestPushSizeLimit(t *testing.T) {
	srv, _, engine, _ := newLimitsTestServer(t, func(h *Handler) {
		WithMaxPushSize(64 << 10)(h)
	})
	remote := authURL(t, srv.URL, "alice", "pw", "/alice/demo.git")
	work := filepath.Join(t.TempDir(), "work")
	if out, err := runGitCmd(t, "", "clone", remote, work); err != nil {
		t.Fatalf("clone: %v\n%s", err, out)
	}

	t.Run("push under the limit works", func(t *testing.T) {
		if out, err := runGitCmd(t, work, "checkout", "-q", "-b", "small", "main"); err != nil {
			t.Fatalf("checkout: %v\n%s", err, out)
		}
		commitFile(t, work, "small.txt", "small\n", "small change")
		if out, err := runGitCmd(t, work, "push", "origin", "small"); err != nil {
			t.Fatalf("push under the limit failed: %v\n%s", err, out)
		}
		if !refExists(t, engine, "refs/heads/small") {
			t.Fatal("refs/heads/small was not created")
		}
	})

	t.Run("push over the limit is rejected and creates no ref", func(t *testing.T) {
		if out, err := runGitCmd(t, work, "checkout", "-q", "-b", "big", "main"); err != nil {
			t.Fatalf("checkout: %v\n%s", err, out)
		}
		// Random bytes do not compress, so the pack is about 512 KiB.
		writeRandomFile(t, filepath.Join(work, "big.bin"), 512<<10)
		if out, err := runGitCmd(t, work, "add", "big.bin"); err != nil {
			t.Fatalf("add: %v\n%s", err, out)
		}
		if out, err := runGitCmd(t, work, "commit", "-m", "big"); err != nil {
			t.Fatalf("commit: %v\n%s", err, out)
		}
		out, err := runGitCmd(t, work, "push", "origin", "big")
		if err == nil {
			t.Fatalf("push over the limit succeeded:\n%s", out)
		}
		if refExists(t, engine, "refs/heads/big") {
			t.Fatalf("refs/heads/big was created by a rejected push:\n%s", out)
		}
		t.Logf("client output:\n%s", out)
	})
}

// TestPushContentLengthOverLimit checks that a receive-pack body whose
// declared size is over the limit is refused before git runs.
func TestPushContentLengthOverLimit(t *testing.T) {
	srv, h, _, backend := newLimitsTestServer(t, nil)
	h.maxPushSize = 1 << 10
	body := bytes.Repeat([]byte("x"), int(receivePackBodyLimit(h.maxPushSize))+1)
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/alice/demo.git/git-receive-pack", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth("alice", "pw")
	req.Header.Set("Content-Type", "application/x-git-receive-pack-request")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", resp.StatusCode)
	}
	if len(backend.pushes()) != 0 {
		t.Fatal("OnPush ran for a refused push")
	}
}

type countingReader struct {
	r io.Reader
	n atomic.Int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

func (c *countingReader) Close() error { return nil }

// TestGzipBombCutOff is a hostile test: a small gzip body that inflates to
// far more than the upload-pack limit. upload-pack keeps reading "have"
// lines until a flush, so only the handler's cap stops the read.
func TestGzipBombCutOff(t *testing.T) {
	_, h, engine, _ := newLimitsTestServer(t, nil)
	h.uploadPackLimit = 256 << 10

	head, err := runGitCmd(t, "", "--git-dir", engine.RepoPath(1), "rev-parse", "refs/heads/main")
	if err != nil {
		t.Fatalf("rev-parse: %v\n%s", err, head)
	}
	sha := strings.TrimSpace(head)
	have := pktLine("have " + sha + "\n")

	// 16 MiB of "have" lines, 64 times the limit.
	var compressed bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&compressed, gzip.BestCompression)
	_, _ = io.WriteString(gz, pktLine("want "+sha+"\n")+"0000")
	line := []byte(strings.Repeat(have, 1024))
	for written := 0; written < 16<<20; written += len(line) {
		_, _ = gz.Write(line)
	}
	_ = gz.Close()
	total := int64(compressed.Len())

	body := &countingReader{r: bytes.NewReader(compressed.Bytes())}
	req := httptest.NewRequest(http.MethodPost, "/alice/demo.git/git-upload-pack", nil)
	req.Body = body
	req.ContentLength = -1
	req.Header.Set("Content-Encoding", "gzip")
	w := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		h.ServeHTTP(w, req)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("handler did not return")
	}
	if got := body.n.Load(); got >= total/2 {
		t.Fatalf("handler read %d of %d compressed bytes; the inflated body was not cut off", got, total)
	}
}

// TestGitHTTPIdleTimeout checks that a client that stops sending its
// request body is cut off after the idle timeout.
func TestGitHTTPIdleTimeout(t *testing.T) {
	srv, _, _, _ := newLimitsTestServer(t, func(h *Handler) {
		h.idleTimeout = 200 * time.Millisecond
	})
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "POST /alice/demo.git/git-upload-pack HTTP/1.1\r\nHost: x\r\nContent-Length: 1000\r\n\r\n0032want ")
	// Send nothing more. The server must give up well before this.
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	start := time.Now()
	_, err = io.Copy(io.Discard, bufio.NewReader(conn))
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatalf("server kept a stalled request open for %v", time.Since(start))
	}
}

// gitCaller is who sends a request: a user with password "pw", or an
// anonymous client when user is empty.
type gitCaller struct {
	user      string
	remote    string // RemoteAddr
	forwarded string // X-Forwarded-For
}

func (c gitCaller) request(method, target string, body io.Reader) *http.Request {
	r := httptest.NewRequest(method, target, body)
	r.RemoteAddr = c.remote
	if c.forwarded != "" {
		r.Header.Set("X-Forwarded-For", c.forwarded)
	}
	if c.user != "" {
		r.SetBasicAuth(c.user, "pw")
	}
	return r
}

// discover runs one info/refs request and returns the response.
func (c gitCaller) discover(h *Handler) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, c.request(http.MethodGet, "/alice/demo.git/info/refs?service=git-upload-pack", nil))
	return w
}

// stalledBody is a request body that sends nothing until it is closed.
type stalledBody struct {
	readOnce, closeOnce sync.Once
	reading, closed     chan struct{}
}

func (b *stalledBody) Read([]byte) (int, error) {
	b.readOnce.Do(func() { close(b.reading) })
	<-b.closed
	return 0, io.EOF
}

func (b *stalledBody) Close() error {
	b.closeOnce.Do(func() { close(b.closed) })
	return nil
}

// hold starts a fetch that waits for its request body, so its git process
// keeps running. The returned func ends it and waits for the handler.
func (c gitCaller) hold(t *testing.T, h *Handler) (finish func()) {
	t.Helper()
	body := &stalledBody{reading: make(chan struct{}), closed: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(httptest.NewRecorder(), c.request(http.MethodPost, "/alice/demo.git/git-upload-pack", body))
	}()
	finish = func() {
		t.Helper()
		_ = body.Close()
		waitClosed(t, "the held fetch to end", done)
	}
	t.Cleanup(finish)
	waitClosed(t, "git to read the held fetch", body.reading)
	return finish
}

func wantStatus(t *testing.T, what string, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("%s: status = %d, want %d: %s", what, w.Code, want, w.Body)
	}
	if want == http.StatusOK {
		return
	}
	if w.Header().Get("Retry-After") == "" {
		t.Fatalf("%s: no Retry-After header", what)
	}
	if got := w.Header().Get("WWW-Authenticate"); got != "" {
		t.Fatalf("%s: WWW-Authenticate = %q, want none", what, got)
	}
}

// TestGitHTTPUserCommandLimit is a hostile test: a user may not get past the
// cap by changing address.
func TestGitHTTPUserCommandLimit(t *testing.T) {
	_, h, _, backend := newLimitsTestServer(t, func(h *Handler) {
		h.userCommands = limit.New(0, 2)
	})
	backend.addCred("bob", "pw", AuthUser{UserID: 11})
	finish := gitCaller{user: "alice", remote: "192.0.2.1:5000"}.hold(t, h)
	gitCaller{user: "alice", remote: "192.0.2.2:5000"}.hold(t, h)

	third := gitCaller{user: "alice", remote: "192.0.2.3:5000"}
	wantStatus(t, "third request", third.discover(h), http.StatusTooManyRequests)
	wantStatus(t, "another user", gitCaller{user: "bob", remote: "192.0.2.1:5000"}.discover(h), http.StatusOK)
	wantStatus(t, "anonymous", gitCaller{remote: "192.0.2.1:5000"}.discover(h), http.StatusOK)

	finish()
	wantStatus(t, "after a slot was freed", third.discover(h), http.StatusOK)
}

// TestGitHTTPAnonymousIPLimit is a hostile test: an anonymous client may not
// get past the cap with a new port, another address in its IPv6 /64, or a
// made-up X-Forwarded-For.
func TestGitHTTPAnonymousIPLimit(t *testing.T) {
	_, h, _, _ := newLimitsTestServer(t, func(h *Handler) {
		h.trusted = auth.DefaultTrustedProxies()
		h.anonCommands = limit.New(10, 1)
	})
	finish := gitCaller{remote: "198.51.100.7:5000"}.hold(t, h)
	gitCaller{remote: "[2001:db8:1:2::1]:5000"}.hold(t, h)

	for _, tt := range []struct {
		name   string
		caller gitCaller
		want   int
	}{
		{"new port", gitCaller{remote: "198.51.100.7:5001"}, http.StatusTooManyRequests},
		{"spoofed header", gitCaller{remote: "198.51.100.7:5001", forwarded: "203.0.113.9"}, http.StatusTooManyRequests},
		{"spoofed entry through a proxy", gitCaller{remote: "127.0.0.1:5000", forwarded: "6.6.6.6, 198.51.100.7"}, http.StatusTooManyRequests},
		{"same IPv6 /64", gitCaller{remote: "[2001:db8:1:2:ffff::9]:5000"}, http.StatusTooManyRequests},
		{"another client of the proxy", gitCaller{remote: "127.0.0.1:5000", forwarded: "203.0.113.9"}, http.StatusOK},
		{"another IPv6 /64", gitCaller{remote: "[2001:db8:1:3::1]:5000"}, http.StatusOK},
	} {
		wantStatus(t, tt.name, tt.caller.discover(h), tt.want)
	}

	finish()
	wantStatus(t, "after the slot was freed", gitCaller{remote: "198.51.100.7:5001"}.discover(h), http.StatusOK)
}

// TestGitHTTPAnonymousTotalLimit is a hostile test: anonymous clients on many
// addresses share one cap, and filling it does not lock out users.
func TestGitHTTPAnonymousTotalLimit(t *testing.T) {
	_, h, _, _ := newLimitsTestServer(t, func(h *Handler) {
		h.anonCommands = limit.New(2, 2)
	})
	finish := gitCaller{remote: "192.0.2.1:5000"}.hold(t, h)
	gitCaller{remote: "192.0.2.2:5000"}.hold(t, h)

	third := gitCaller{remote: "192.0.2.3:5000"}
	wantStatus(t, "third address", third.discover(h), http.StatusServiceUnavailable)
	wantStatus(t, "signed-in user", gitCaller{user: "alice", remote: "192.0.2.3:5000"}.discover(h), http.StatusOK)

	finish()
	wantStatus(t, "after a slot was freed", third.discover(h), http.StatusOK)
}

// TestGitHTTPDisconnectedPushKeepsItsSlot is a hostile test: dropping the
// connection does not free the slot of a push that is still running.
func TestGitHTTPDisconnectedPushKeepsItsSlot(t *testing.T) {
	srv, h, engine, backend := newLimitsTestServer(t, func(h *Handler) {
		h.userCommands = limit.New(0, 1)
	})
	work := cloneDemo(t, srv.URL)
	commitFile(t, work, "a.txt", "a\n", "push then disconnect")
	_, _, commands, pack := buildPush(t, engine, work)
	hook := newBlockingHook(t, "pre-receive", "")
	setRepoPushRules(backend, blockRules, hook.dir)

	body := append(commands, pack...)
	p := startPush(t, h, fmt.Sprintf("Content-Length: %d\r\n", len(body)), body)
	hook.waitBlocked(t)
	p.disconnect(t)

	alice := gitCaller{user: "alice", remote: "192.0.2.1:5000"}
	wantStatus(t, "while the push runs", alice.discover(h), http.StatusTooManyRequests)
	hook.unblock(t)
	waitClosed(t, "the handler to return", p.done)
	wantStatus(t, "after the push", alice.discover(h), http.StatusOK)
}
