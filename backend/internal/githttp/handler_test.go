package githttp

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"gitly/internal/auth"
	"gitly/internal/git"
	"gitly/internal/protect"
)

type testRepo struct {
	id        int64
	isPrivate bool
	readers   map[int64]bool
	writers   map[int64]bool
	pushLimit int64 // returned as RepoAccess.PushLimit
	// pushRules and hooksDir are returned to writers as
	// RepoAccess.PushRules and RepoAccess.HooksDir.
	pushRules []protect.Rule
	hooksDir  string
}

type fakeCredential struct {
	secret string
	user   AuthUser
}

type mockBackend struct {
	mu          sync.Mutex
	creds       map[string][]fakeCredential // username -> credentials
	repos       map[string]*testRepo        // "owner/repo" -> repo
	pushedRepos []int64
	pushers     []int64
	clientIPs   []string // client IP passed to each AuthenticateBasic call
	limited     map[string]bool
}

func newMockBackend() *mockBackend {
	return &mockBackend{
		creds: make(map[string][]fakeCredential),
		repos: make(map[string]*testRepo),
	}
}

func (m *mockBackend) addCred(username, secret string, user AuthUser) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.creds[username] = append(m.creds[username], fakeCredential{
		secret: secret,
		user:   user,
	})
}

func (m *mockBackend) addRepo(owner, repo string, r *testRepo) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.repos[owner+"/"+repo] = r
}

func (m *mockBackend) AuthenticateBasic(_ context.Context, username, secret, clientIP string) (*AuthUser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.clientIPs = append(m.clientIPs, clientIP)
	if m.limited[username] {
		return nil, ErrTooManyAttempts
	}
	for _, c := range m.creds[username] {
		if c.secret == secret {
			u := c.user
			return &u, nil
		}
	}
	return nil, errors.New("invalid credentials")
}

func (m *mockBackend) ResolveRepoAccess(_ context.Context, owner, repo string, user *AuthUser) (*RepoAccess, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.repos[owner+"/"+repo]
	if !ok {
		return nil, nil
	}
	access := &RepoAccess{
		RepoID:    r.id,
		IsPrivate: r.isPrivate,
		CanRead:   !r.isPrivate,
		CanWrite:  false,
		PushLimit: r.pushLimit,
	}
	if user != nil {
		if r.readers[user.UserID] || r.writers[user.UserID] {
			access.CanRead = true
		}
		if r.writers[user.UserID] {
			access.CanWrite = true
			access.PushRules = r.pushRules
			access.HooksDir = r.hooksDir
		}
	}
	return access, nil
}

func (m *mockBackend) OnPush(_ context.Context, repoID, pusherID int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pushedRepos = append(m.pushedRepos, repoID)
	m.pushers = append(m.pushers, pusherID)
}

func (m *mockBackend) pusherIDs() []int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]int64(nil), m.pushers...)
}

func (m *mockBackend) pushes() []int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]int64, len(m.pushedRepos))
	copy(out, m.pushedRepos)
	return out
}

func runGitCmd(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + t.TempDir(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=Alice",
		"GIT_AUTHOR_EMAIL=alice@example.com",
		"GIT_COMMITTER_NAME=Alice",
		"GIT_COMMITTER_EMAIL=alice@example.com",
		"LC_ALL=C",
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func authURL(t *testing.T, baseURL, username, secret, path string) string {
	t.Helper()
	u, err := url.Parse(baseURL)
	if err != nil {
		t.Fatalf("parse baseURL: %v", err)
	}
	if username != "" || secret != "" {
		u.User = url.UserPassword(username, secret)
	}
	u.Path = path
	return u.String()
}

func commitFile(t *testing.T, workdir, name, content, message string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(workdir, name), []byte(content), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if out, err := runGitCmd(t, workdir, "add", name); err != nil {
		t.Fatalf("git add failed: %v\n%s", err, out)
	}
	if out, err := runGitCmd(t, workdir, "commit", "-m", message); err != nil {
		t.Fatalf("git commit failed: %v\n%s", err, out)
	}
}

func TestSmartHTTP(t *testing.T) {
	ctx := context.Background()
	reposDir := t.TempDir()
	engine := git.NewEngine(reposDir)

	const (
		pubRepoID  int64 = 1
		privRepoID int64 = 2
	)
	if err := engine.InitWithReadme(ctx, pubRepoID, "main", "public-repo", "Public test repo", "Alice", "alice@example.com"); err != nil {
		t.Fatalf("init public repo: %v", err)
	}
	if err := engine.InitWithReadme(ctx, privRepoID, "main", "private-repo", "Private test repo", "Alice", "alice@example.com"); err != nil {
		t.Fatalf("init private repo: %v", err)
	}

	backend := newMockBackend()
	backend.addCred("alice", "alice-pass", AuthUser{UserID: 10})
	backend.addCred("alice", "pat-readonly", AuthUser{UserID: 10, Scopes: []string{"repo:read"}})
	backend.addCred("alice", "pat-readwrite", AuthUser{UserID: 10, Scopes: []string{"repo:write"}})
	backend.addCred("alice", "pat-noscope", AuthUser{UserID: 10, Scopes: []string{"user:read"}})
	backend.addCred("bob", "bob-pass", AuthUser{UserID: 20})

	backend.addRepo("alice", "public-repo", &testRepo{
		id:        pubRepoID,
		isPrivate: false,
		writers:   map[int64]bool{10: true},
	})
	backend.addRepo("alice", "private-repo", &testRepo{
		id:        privRepoID,
		isPrivate: true,
		readers:   map[int64]bool{10: true},
		writers:   map[int64]bool{10: true},
	})

	srv := httptest.NewServer(NewHandler(engine, backend))
	defer srv.Close()

	t.Run("public anonymous clone succeeds", func(t *testing.T) {
		dst := filepath.Join(t.TempDir(), "pub-clone")
		out, err := runGitCmd(t, "", "clone", srv.URL+"/alice/public-repo.git", dst)
		if err != nil {
			t.Fatalf("anonymous public clone failed: %v\n%s", err, out)
		}
		readme, err := os.ReadFile(filepath.Join(dst, "README.md"))
		if err != nil {
			t.Fatalf("read README.md: %v", err)
		}
		if !strings.Contains(string(readme), "# public-repo") {
			t.Fatalf("unexpected README content: %q", string(readme))
		}

		// Also works without .git suffix.
		dstNoSuffix := filepath.Join(t.TempDir(), "pub-clone-nosuffix")
		if out, err := runGitCmd(t, "", "clone", srv.URL+"/alice/public-repo", dstNoSuffix); err != nil {
			t.Fatalf("anonymous public clone without .git failed: %v\n%s", err, out)
		}
	})

	t.Run("public anonymous push fails with 401", func(t *testing.T) {
		resp, err := http.Get(srv.URL + "/alice/public-repo.git/info/refs?service=git-receive-pack")
		if err != nil {
			t.Fatalf("GET info/refs: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", resp.StatusCode)
		}
		if got := resp.Header.Get("WWW-Authenticate"); got != authRealmHeader {
			t.Fatalf("expected WWW-Authenticate %q, got %q", authRealmHeader, got)
		}

		dst := filepath.Join(t.TempDir(), "anon-push")
		if out, err := runGitCmd(t, "", "clone", srv.URL+"/alice/public-repo.git", dst); err != nil {
			t.Fatalf("clone failed: %v\n%s", err, out)
		}
		commitFile(t, dst, "anon.txt", "nope\n", "anon commit")
		if out, err := runGitCmd(t, dst, "push", "origin", "main"); err == nil {
			t.Fatalf("expected anonymous push to fail, but succeeded:\n%s", out)
		}
	})

	t.Run("private anonymous clone fails with 401", func(t *testing.T) {
		resp, err := http.Get(srv.URL + "/alice/private-repo.git/info/refs?service=git-upload-pack")
		if err != nil {
			t.Fatalf("GET info/refs: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", resp.StatusCode)
		}
		if got := resp.Header.Get("WWW-Authenticate"); got != authRealmHeader {
			t.Fatalf("expected WWW-Authenticate %q, got %q", authRealmHeader, got)
		}

		// Nonexistent repo without auth must also return 401 (no repo enumeration).
		respMissing, err := http.Get(srv.URL + "/alice/does-not-exist.git/info/refs?service=git-upload-pack")
		if err != nil {
			t.Fatalf("GET nonexistent info/refs: %v", err)
		}
		defer respMissing.Body.Close()
		if respMissing.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 for nonexistent anonymous clone, got %d", respMissing.StatusCode)
		}

		dst := filepath.Join(t.TempDir(), "priv-anon-clone")
		if out, err := runGitCmd(t, "", "clone", srv.URL+"/alice/private-repo.git", dst); err == nil {
			t.Fatalf("expected private anonymous clone to fail, but succeeded:\n%s", out)
		}
	})

	t.Run("private unauthorized authenticated user gets 404", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodGet, srv.URL+"/alice/private-repo.git/info/refs?service=git-upload-pack", nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.SetBasicAuth("bob", "bob-pass")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("do request: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("expected 404, got %d", resp.StatusCode)
		}
	})

	t.Run("private authenticated clone and push succeeds and fires OnPush", func(t *testing.T) {
		beforePushes := len(backend.pushes())

		dst := filepath.Join(t.TempDir(), "priv-auth")
		cloneURL := authURL(t, srv.URL, "alice", "alice-pass", "/alice/private-repo.git")
		if out, err := runGitCmd(t, "", "clone", cloneURL, dst); err != nil {
			t.Fatalf("authenticated private clone failed: %v\n%s", err, out)
		}

		commitFile(t, dst, "secret.txt", "classified\n", "add secret")
		if out, err := runGitCmd(t, dst, "push", "origin", "main"); err != nil {
			t.Fatalf("authenticated private push failed: %v\n%s", err, out)
		}

		pushes := backend.pushes()
		if len(pushes) != beforePushes+1 || pushes[len(pushes)-1] != privRepoID {
			t.Fatalf("expected OnPush for repo %d, got pushes=%v", privRepoID, pushes)
		}
		if pushers := backend.pusherIDs(); pushers[len(pushers)-1] != 10 {
			t.Fatalf("expected OnPush pusher 10 (alice), got %v", pushers)
		}

		// Verify pushed file is present in a fresh clone using write PAT.
		verifyDst := filepath.Join(t.TempDir(), "priv-verify")
		patURL := authURL(t, srv.URL, "alice", "pat-readwrite", "/alice/private-repo.git")
		if out, err := runGitCmd(t, "", "clone", patURL, verifyDst); err != nil {
			t.Fatalf("PAT clone failed: %v\n%s", err, out)
		}
		got, err := os.ReadFile(filepath.Join(verifyDst, "secret.txt"))
		if err != nil {
			t.Fatalf("read secret.txt: %v", err)
		}
		if string(got) != "classified\n" {
			t.Fatalf("expected 'classified\\n', got %q", string(got))
		}
	})

	t.Run("read-only PAT can clone private repo but cannot push (403)", func(t *testing.T) {
		dst := filepath.Join(t.TempDir(), "ro-pat")
		roURL := authURL(t, srv.URL, "alice", "pat-readonly", "/alice/private-repo.git")
		if out, err := runGitCmd(t, "", "clone", roURL, dst); err != nil {
			t.Fatalf("read-only PAT clone failed: %v\n%s", err, out)
		}

		// Direct HTTP check confirms 403 Forbidden.
		req, err := http.NewRequest(http.MethodGet, srv.URL+"/alice/private-repo.git/info/refs?service=git-receive-pack", nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.SetBasicAuth("alice", "pat-readonly")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("do request: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for read-only PAT push, got %d", resp.StatusCode)
		}

		// Real git push fails and does not fire OnPush.
		beforePushes := len(backend.pushes())
		commitFile(t, dst, "blocked.txt", "blocked\n", "should fail")
		if out, err := runGitCmd(t, dst, "push", "origin", "main"); err == nil {
			t.Fatalf("expected read-only PAT push to fail, but succeeded:\n%s", out)
		}
		if len(backend.pushes()) != beforePushes {
			t.Fatalf("OnPush should not fire on rejected push")
		}

		// PAT without repo:read/repo:write cannot clone private repo (403).
		noScopeReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/alice/private-repo.git/info/refs?service=git-upload-pack", nil)
		noScopeReq.SetBasicAuth("alice", "pat-noscope")
		noScopeResp, err := http.DefaultClient.Do(noScopeReq)
		if err != nil {
			t.Fatalf("do request: %v", err)
		}
		defer noScopeResp.Body.Close()
		if noScopeResp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for PAT without repo:read on private repo, got %d", noScopeResp.StatusCode)
		}
	})

	t.Run("unknown service rejected with 403", func(t *testing.T) {
		for _, rawURL := range []string{
			srv.URL + "/alice/public-repo.git/info/refs",
			srv.URL + "/alice/public-repo.git/info/refs?service=git-upload-archive",
			srv.URL + "/alice/public-repo.git/info/refs?service=evil",
		} {
			resp, err := http.Get(rawURL)
			if err != nil {
				t.Fatalf("GET %s: %v", rawURL, err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("GET %s: expected 403, got %d", rawURL, resp.StatusCode)
			}
		}

		postResp, err := http.Post(srv.URL+"/alice/public-repo.git/git-upload-archive", "application/octet-stream", nil)
		if err != nil {
			t.Fatalf("POST unknown service: %v", err)
		}
		_ = postResp.Body.Close()
		if postResp.StatusCode != http.StatusForbidden {
			t.Fatalf("POST unknown service: expected 403, got %d", postResp.StatusCode)
		}
	})

	t.Run("invalid basic credentials rejected with 401", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/alice/public-repo.git/info/refs?service=git-upload-pack", nil)
		req.SetBasicAuth("alice", "wrong-password")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("do request: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", resp.StatusCode)
		}
	})

	t.Run("gzip encoded POST upload-pack supported", func(t *testing.T) {
		// Send a minimal flush packet ("0000") gzipped to git-upload-pack.
		var gzBuf bytes.Buffer
		gz := gzip.NewWriter(&gzBuf)
		if _, err := gz.Write([]byte("0000")); err != nil {
			t.Fatalf("gzip write: %v", err)
		}
		if err := gz.Close(); err != nil {
			t.Fatalf("gzip close: %v", err)
		}

		req, err := http.NewRequest(http.MethodPost, srv.URL+"/alice/public-repo.git/git-upload-pack", &gzBuf)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("Content-Encoding", "gzip")
		req.Header.Set("Content-Type", "application/x-git-upload-pack-request")

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("do request: %v", err)
		}
		defer resp.Body.Close()
		_, _ = io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 for gzipped upload-pack, got %d", resp.StatusCode)
		}
		if got := resp.Header.Get("Content-Type"); got != "application/x-git-upload-pack-result" {
			t.Fatalf("unexpected Content-Type: %q", got)
		}
	})

	t.Run("info/refs returns valid pkt-line header", func(t *testing.T) {
		resp, err := http.Get(srv.URL + "/alice/public-repo.git/info/refs?service=git-upload-pack")
		if err != nil {
			t.Fatalf("GET info/refs: %v", err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200, got %d", resp.StatusCode)
		}
		if got := resp.Header.Get("Content-Type"); got != "application/x-git-upload-pack-advertisement" {
			t.Fatalf("unexpected Content-Type: %q", got)
		}
		expectedPrefix := fmt.Sprintf("001e# service=git-upload-pack\n0000")
		if !strings.HasPrefix(string(body), expectedPrefix) {
			t.Fatalf("expected prefix %q, got %q", expectedPrefix, string(body[:min(len(body), 64)]))
		}
	})
}

func TestAuthenticatePassesClientIPAndLimits(t *testing.T) {
	newBackend := func() *mockBackend {
		b := newMockBackend()
		b.addCred("alice", "pw", AuthUser{UserID: 10})
		b.limited = map[string]bool{"locked": true}
		return b
	}
	request := func(h *Handler, user, remote string, xff string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/alice/missing.git/info/refs?service=git-upload-pack", nil)
		r.RemoteAddr = remote
		if xff != "" {
			r.Header.Set("X-Forwarded-For", xff)
		}
		if user != "" {
			r.SetBasicAuth(user, "pw")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	t.Run("trusted proxy forwards the client IP", func(t *testing.T) {
		b := newBackend()
		h := NewHandler(nil, b, WithTrustedProxies(auth.DefaultTrustedProxies()))
		// Hostile: the client prepended a fake entry; the proxy appended
		// the real address.
		request(h, "alice", "127.0.0.1:5000", "6.6.6.6, 203.0.113.9")
		if len(b.clientIPs) != 1 || b.clientIPs[0] != "203.0.113.9" {
			t.Fatalf("client IPs = %v, want [203.0.113.9]", b.clientIPs)
		}
	})

	t.Run("untrusted peer cannot spoof", func(t *testing.T) {
		b := newBackend()
		h := NewHandler(nil, b, WithTrustedProxies(auth.DefaultTrustedProxies()))
		request(h, "alice", "198.51.100.7:5000", "203.0.113.9")
		if len(b.clientIPs) != 1 || b.clientIPs[0] != "198.51.100.7" {
			t.Fatalf("client IPs = %v, want [198.51.100.7]", b.clientIPs)
		}
	})

	t.Run("no trusted proxies by default", func(t *testing.T) {
		b := newBackend()
		h := NewHandler(nil, b)
		request(h, "alice", "127.0.0.1:5000", "203.0.113.9")
		if len(b.clientIPs) != 1 || b.clientIPs[0] != "127.0.0.1" {
			t.Fatalf("client IPs = %v, want [127.0.0.1]", b.clientIPs)
		}
	})

	t.Run("too many attempts is 429 without a challenge", func(t *testing.T) {
		b := newBackend()
		h := NewHandler(nil, b)
		w := request(h, "locked", "198.51.100.7:5000", "")
		if w.Code != http.StatusTooManyRequests {
			t.Fatalf("status = %d, want 429", w.Code)
		}
		// No WWW-Authenticate, so git does not treat the stored
		// credentials as wrong and erase them.
		if got := w.Header().Get("WWW-Authenticate"); got != "" {
			t.Fatalf("WWW-Authenticate = %q, want none", got)
		}
	})

	t.Run("anonymous request still gets 401", func(t *testing.T) {
		b := newBackend()
		b.addRepo("alice", "private", &testRepo{id: 1, isPrivate: true})
		h := NewHandler(nil, b)
		r := httptest.NewRequest(http.MethodGet, "/alice/private.git/info/refs?service=git-upload-pack", nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") == "" {
			t.Fatalf("status = %d, want 401 with a challenge", w.Code)
		}
		if len(b.clientIPs) != 0 {
			t.Fatalf("anonymous request called AuthenticateBasic")
		}
	})
}
