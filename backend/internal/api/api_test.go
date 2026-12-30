package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"gitly/internal/api"
	"gitly/internal/auth"
	"gitly/internal/config"
	"gitly/internal/db"
	"gitly/internal/git"
	"gitly/internal/mail"
	"gitly/internal/store"
)

type testEnv struct {
	t       *testing.T
	cfg     config.Config
	store   *store.Store
	engine  *git.Engine
	apiSrv  *api.Server
	srv     *httptest.Server
	mailer  *mail.Mailer
	mailbox *mailRecorder
	// recovery holds unused recovery codes by user ID, for enrollTOTPInStore.
	recovery map[int64][]string
}

// mailRecorder is a mail.Sender that keeps every message in memory.
type mailRecorder struct {
	mu   sync.Mutex
	msgs []mail.Message
	// err, when set, makes every send fail.
	err error
}

func (m *mailRecorder) Send(_ context.Context, msg mail.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.msgs = append(m.msgs, msg)
	return nil
}

// to returns the messages sent to addr, oldest first.
func (m *mailRecorder) to(addr string) []mail.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []mail.Message
	for _, msg := range m.msgs {
		if msg.To == addr {
			out = append(out, msg)
		}
	}
	return out
}

func (m *mailRecorder) all() []mail.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]mail.Message(nil), m.msgs...)
}

func (m *mailRecorder) clear() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.msgs = nil
}

var setupLinkRe = regexp.MustCompile(`/setup/(gl[ir]_[A-Za-z0-9_-]+)`)

// linkToken returns the setup token from the newest invite or reset email to addr.
func (e *testEnv) linkToken(addr string) string {
	e.t.Helper()
	msgs := e.mailbox.to(addr)
	for i := len(msgs) - 1; i >= 0; i-- {
		if m := setupLinkRe.FindStringSubmatch(msgs[i].Text); m != nil {
			return m[1]
		}
	}
	e.t.Fatalf("no setup link emailed to %s", addr)
	return ""
}

// claimLink opens a setup link the way the web page does and returns the ticket.
func (c *apiClient) claimLink(token string) string {
	c.t.Helper()
	resp, data := c.do(http.MethodPost, "/api/v1/auth/setup/"+token+"/claim", nil, nil)
	if resp.StatusCode != http.StatusOK {
		c.t.Fatalf("claim link: %d %s", resp.StatusCode, data)
	}
	ticket, _ := decodeMap(c.t, data)["ticket"].(string)
	if ticket == "" {
		c.t.Fatalf("claim returned no ticket: %s", data)
	}
	return ticket
}

// completeSetup sets the password with a ticket from claimLink.
func (c *apiClient) completeSetup(ticket, password string) (*http.Response, []byte) {
	c.t.Helper()
	return c.do(http.MethodPost, "/api/v1/auth/setup", map[string]any{"ticket": ticket, "password": password}, nil)
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	return newTestEnvWithMail(t, true)
}

// newTestEnvWithMail builds a test server. With mailOn, email goes to an
// in-memory recorder; without it, email is off as on a server with no
// Cloudflare settings.
func newTestEnvWithMail(t *testing.T, mailOn bool) *testEnv {
	t.Helper()
	return newTestEnvOpts(t, mailOn)
}

// newTestEnvOpts is newTestEnvWithMail with extra server options, such as
// api.WithStorage.
func newTestEnvOpts(t *testing.T, mailOn bool, extra ...api.Option) *testEnv {
	t.Helper()
	return newTestEnvCfg(t, mailOn, nil, extra...)
}

// newTestEnvCfg is newTestEnvOpts with a hook that can change the config
// before the server is built, for example to set SecretKey.
func newTestEnvCfg(t *testing.T, mailOn bool, tweak func(*config.Config), extra ...api.Option) *testEnv {
	t.Helper()
	tmp := t.TempDir()
	cfg := config.Config{
		HTTPAddr:       "127.0.0.1:0",
		SSHAddr:        "127.0.0.1:0",
		PublicBaseURL:  "http://localhost:3000",
		GitHTTPBaseURL: "http://localhost:8080",
		SSHHost:        "localhost",
		SSHPort:        2222,
		DataDir:        tmp,
		SecureCookies:  false,
	}
	if tweak != nil {
		tweak(&cfg)
	}
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}
	conn, err := db.Open(cfg.DBPath())
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	st := store.New(conn)
	engine := git.NewEngine(cfg.ReposDir())
	mailbox := &mailRecorder{}
	mailer := mail.Disabled()
	if mailOn {
		mailer = mail.New(mailbox, mail.Options{})
	}
	t.Cleanup(func() { _ = mailer.Close(context.Background()) })
	apiSrv := api.NewServer(cfg, st, engine, append([]api.Option{api.WithMailer(mailer)}, extra...)...)
	ts := httptest.NewServer(apiSrv.Handler())
	t.Cleanup(ts.Close)

	return &testEnv{
		t:       t,
		cfg:     cfg,
		store:   st,
		engine:  engine,
		apiSrv:  apiSrv,
		srv:     ts,
		mailer:  mailer,
		mailbox: mailbox,
	}
}

func (e *testEnv) createAdmin(username, email, password string) *store.User {
	e.t.Helper()
	hash, err := auth.HashPassword(password)
	if err != nil {
		e.t.Fatalf("HashPassword: %v", err)
	}
	u, err := e.store.CreateUser(context.Background(), username, email, "Admin User", &hash, "admin", false)
	if err != nil {
		e.t.Fatalf("CreateUser admin: %v", err)
	}
	return u
}

type apiClient struct {
	t      *testing.T
	env    *testEnv
	base   string
	client *http.Client
	bearer string
}

func (e *testEnv) newClient() *apiClient {
	e.t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		e.t.Fatalf("cookiejar: %v", err)
	}
	return &apiClient{
		t:      e.t,
		env:    e,
		base:   e.srv.URL,
		client: &http.Client{Jar: jar},
	}
}

func (c *apiClient) do(method, path string, body any, headers map[string]string) (*http.Response, []byte) {
	c.t.Helper()
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			c.t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, reader)
	if err != nil {
		c.t.Fatalf("NewRequest: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions {
		req.Header.Set("X-Gitly-CSRF", "1")
	}
	if c.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+c.bearer)
	}
	for k, v := range headers {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	resp, err := c.client.Do(req)
	if err != nil {
		c.t.Fatalf("%s %s failed: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatalf("read body: %v", err)
	}
	return resp, data
}

func (c *apiClient) login(identifier, password string) {
	c.t.Helper()
	resp, data := c.do(http.MethodPost, "/api/v1/auth/login", map[string]string{
		"identifier": identifier,
		"password":   password,
	}, nil)
	if resp.StatusCode != http.StatusOK {
		c.t.Fatalf("login %s failed (%d): %s", identifier, resp.StatusCode, string(data))
	}
}

func decodeMap(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal json %q: %v", string(data), err)
	}
	return m
}

func runGitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.TempDir(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=Test User",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test User",
		"GIT_COMMITTER_EMAIL=test@example.com",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestAuthAdminCSRFAndInviteFlow(t *testing.T) {
	env := newTestEnv(t)
	admin := env.createAdmin("boss", "boss@example.com", "AdminPass123!")

	guest := env.newClient()

	// Guest /auth/me returns 200 {"user": null}
	resp, data := guest.do(http.MethodGet, "/api/v1/auth/me", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, data)
	}
	if decodeMap(t, data)["user"] != nil {
		t.Fatalf("expected null user for guest, got %s", data)
	}

	// Guest cannot search users or access admin endpoints
	resp, _ = guest.do(http.MethodGet, "/api/v1/users/search?q=a", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on guest user search, got %d", resp.StatusCode)
	}
	resp, _ = guest.do(http.MethodGet, "/api/v1/admin/users", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on guest admin users, got %d", resp.StatusCode)
	}

	// CSRF enforcement: missing X-Gitly-CSRF header blocked
	resp, _ = guest.do(http.MethodPost, "/api/v1/auth/login", map[string]string{
		"identifier": "boss",
		"password":   "AdminPass123!",
	}, map[string]string{"X-Gitly-CSRF": ""})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when CSRF header missing, got %d", resp.StatusCode)
	}

	// CSRF enforcement: cross-site Origin blocked
	resp, _ = guest.do(http.MethodPost, "/api/v1/auth/login", map[string]string{
		"identifier": "boss",
		"password":   "AdminPass123!",
	}, map[string]string{"Origin": "https://evil.example.com"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-site Origin, got %d", resp.StatusCode)
	}

	// Admin login succeeds
	adminClient := env.newClient()
	adminClient.loginAdmin("boss", "AdminPass123!")

	// Admin cannot demote or deactivate themselves as the last active admin
	resp, _ = adminClient.do(http.MethodPatch, fmt.Sprintf("/api/v1/admin/users/%d", admin.ID), map[string]any{
		"role": "user",
	}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 when demoting last admin, got %d", resp.StatusCode)
	}

	// Admin creates Alice with only a username and email; Alice gets an invite email.
	resp, data = adminClient.do(http.MethodPost, "/api/v1/admin/users", map[string]any{
		"username":     "alice",
		"email":        "alice@example.com",
		"display_name": "Alice",
		"role":         "user",
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 creating invited user, got %d: %s", resp.StatusCode, data)
	}
	inviteResp := decodeMap(t, data)
	if inviteResp["email_sent"] != true {
		t.Fatalf("expected email_sent=true: %s", data)
	}
	// The link went to Alice only. The admin must not see it, since opening it spends it.
	if _, ok := inviteResp["setup_url"]; ok {
		t.Fatalf("setup_url must not be returned when the email was sent: %s", data)
	}
	if _, ok := inviteResp["invite_token"]; ok {
		t.Fatalf("invite_token must not be returned: %s", data)
	}
	invites := env.mailbox.to("alice@example.com")
	if len(invites) != 1 || !strings.Contains(invites[0].Text, "alice") || !strings.Contains(invites[0].Text, "/forgot-password") {
		t.Fatalf("unexpected invite email: %+v", invites)
	}
	inviteToken := env.linkToken("alice@example.com")

	// Alice opens the link: the token is spent and she gets a setup ticket.
	aliceClient := env.newClient()
	resp, data = aliceClient.do(http.MethodPost, "/api/v1/auth/setup/"+inviteToken+"/claim", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on claim, got %d: %s", resp.StatusCode, data)
	}
	setupInfo := decodeMap(t, data)
	if setupInfo["kind"] != "invite" || setupInfo["username"] != "alice" || setupInfo["ticket"] == "" {
		t.Fatalf("unexpected claim info: %s", data)
	}
	ticket := setupInfo["ticket"].(string)

	// Opening the link again (say, after closing the tab) fails.
	resp, _ = aliceClient.do(http.MethodPost, "/api/v1/auth/setup/"+inviteToken+"/claim", nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 claiming invite twice, got %d", resp.StatusCode)
	}

	// Alice completes setup and receives session cookie
	resp, data = aliceClient.do(http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"ticket":       ticket,
		"password":     "AliceSecret99!",
		"display_name": "Alice Smith",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on setup POST, got %d: %s", resp.StatusCode, data)
	}

	// The ticket cannot be reused
	resp, _ = aliceClient.completeSetup(ticket, "OtherSecret99!")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 reusing setup ticket, got %d", resp.StatusCode)
	}

	// Alice is logged in and cannot access admin routes
	resp, data = aliceClient.do(http.MethodGet, "/api/v1/auth/me", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on alice /auth/me, got %d", resp.StatusCode)
	}
	if decodeMap(t, data)["user"].(map[string]any)["display_name"] != "Alice Smith" {
		t.Fatalf("expected updated display_name, got %s", data)
	}
	resp, _ = aliceClient.do(http.MethodGet, "/api/v1/admin/users", nil, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin on /admin/users, got %d", resp.StatusCode)
	}

	// Alice changes her password
	resp, _ = aliceClient.do(http.MethodPost, "/api/v1/auth/password", map[string]string{
		"current_password": "AliceSecret99!",
		"new_password":     "AliceNewPass2026!",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on password change, got %d", resp.StatusCode)
	}

	// Logout clears session
	resp, _ = aliceClient.do(http.MethodPost, "/api/v1/auth/logout", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on logout, got %d", resp.StatusCode)
	}
	resp, data = aliceClient.do(http.MethodGet, "/api/v1/auth/me", nil, nil)
	if decodeMap(t, data)["user"] != nil {
		t.Fatalf("expected null user after logout, got %s", data)
	}

	// Login works with new password
	aliceClient.login("alice", "AliceNewPass2026!")
}

func TestPrivateRepoIsolationCollaboratorsAndAttachments(t *testing.T) {
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")

	adminClient := env.newClient()
	adminClient.loginAdmin("boss", "AdminPass123!")

	// Create Alice and Bob
	createUser := func(username, email, pass string) {
		createUserViaAdmin(t, adminClient, username, email, pass, "user")
	}
	createUser("alice", "alice@example.com", "AlicePass123!")
	createUser("bob", "bob@example.com", "BobPass123!")

	alice := env.newClient()
	alice.login("alice", "AlicePass123!")
	bob := env.newClient()
	bob.login("bob", "BobPass123!")
	guest := env.newClient()

	// Alice creates a private repo with README
	resp, data := alice.do(http.MethodPost, "/api/v1/repos", map[string]any{
		"name":        "secret-repo",
		"description": "Top secret",
		"is_private":  true,
		"init_readme": true,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create private repo: %d %s", resp.StatusCode, data)
	}

	// Alice uploads a PNG attachment to the private repo
	pngBytes := []byte{
		0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n',
		0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R',
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53, 0xde,
	}
	attID := uploadTestAttachment(t, alice, "/api/v1/repos/alice/secret-repo/attachments", "shot.png", pngBytes, http.StatusCreated)

	// Reject disallowed SVG upload
	uploadTestAttachment(t, alice, "/api/v1/repos/alice/secret-repo/attachments", "xss.svg", []byte("<svg><script>alert(1)</script></svg>"), http.StatusBadRequest)

	// CRITICAL: Guest, Bob, AND non-collaborator Admin MUST get 404 on private repo REST, Git, and Attachment endpoints!
	for _, tc := range []struct {
		name   string
		client *apiClient
	}{
		{"guest", guest},
		{"bob", bob},
		{"non-collaborator-admin", adminClient},
	} {
		for _, ep := range []string{
			"/api/v1/repos/alice/secret-repo",
			"/api/v1/repos/alice/secret-repo/overview",
			"/api/v1/repos/alice/secret-repo/issues",
			"/api/v1/repos/alice/secret-repo/pulls",
			"/api/v1/attachments/" + attID,
		} {
			resp, _ := tc.client.do(http.MethodGet, ep, nil, nil)
			if resp.StatusCode != http.StatusNotFound {
				t.Fatalf("%s GET %s: expected 404, got %d", tc.name, ep, resp.StatusCode)
			}
		}

		// User profile hides private repos and email from non-self
		resp, pdata := tc.client.do(http.MethodGet, "/api/v1/users/alice", nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s profile GET: %d", tc.name, resp.StatusCode)
		}
		pmap := decodeMap(t, pdata)
		reposList := pmap["repos"].([]any)
		if len(reposList) != 0 {
			t.Fatalf("%s saw private repos on alice profile: %s", tc.name, pdata)
		}
		if tc.name != "non-collaborator-admin" {
			if _, hasEmail := pmap["user"].(map[string]any)["email"]; hasEmail {
				t.Fatalf("%s leaked alice email on profile: %s", tc.name, pdata)
			}
		}
	}

	// Non-collaborator admin gets 404 on Git Smart HTTP for private repo
	req, _ := http.NewRequest(http.MethodGet, env.srv.URL+"/alice/secret-repo.git/info/refs?service=git-upload-pack", nil)
	req.SetBasicAuth("boss", adminClient.gitToken())
	gitResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("git info/refs: %v", err)
	}
	gitResp.Body.Close()
	if gitResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for non-collaborator admin on private git http, got %d", gitResp.StatusCode)
	}

	// Alice grants Bob read collaborator access
	resp, data = alice.do(http.MethodPost, "/api/v1/repos/alice/secret-repo/collaborators", map[string]string{
		"username":   "bob",
		"permission": "read",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("add collaborator: %d %s", resp.StatusCode, data)
	}

	// Now Bob CAN read private repo and download attachment
	resp, data = bob.do(http.MethodGet, "/api/v1/repos/alice/secret-repo", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob read private repo: %d %s", resp.StatusCode, data)
	}
	if decodeMap(t, data)["repo"].(map[string]any)["viewer_can_write"] != false {
		t.Fatalf("expected viewer_can_write=false for read collab")
	}
	resp, body := bob.do(http.MethodGet, "/api/v1/attachments/"+attID, nil, nil)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, pngBytes) {
		t.Fatalf("bob download attachment failed: status=%d", resp.StatusCode)
	}
	if resp.Header.Get("Content-Security-Policy") != "sandbox" {
		t.Fatalf("expected CSP sandbox on attachment, got %q", resp.Header.Get("Content-Security-Policy"))
	}

	// Read collaborator Bob CANNOT create labels (write-only)
	resp, _ = bob.do(http.MethodPost, "/api/v1/repos/alice/secret-repo/labels", map[string]string{
		"name": "bug", "color": "d73a4a",
	}, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for read collab creating label, got %d", resp.StatusCode)
	}

	// Upgrade Bob to write collaborator -> now Bob can create labels and push via Git Smart HTTP using a PAT
	resp, _ = alice.do(http.MethodPost, "/api/v1/repos/alice/secret-repo/collaborators", map[string]string{
		"username":   "bob",
		"permission": "write",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upgrade collab: %d", resp.StatusCode)
	}

	resp, data = bob.do(http.MethodPost, "/api/v1/user/tokens", map[string]any{
		"name":   "git-push-pat",
		"scopes": []string{"repo:read", "repo:write"},
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create PAT: %d %s", resp.StatusCode, data)
	}
	bobPAT := decodeMap(t, data)["plaintext_token"].(string)

	// Clone & push over Git Smart HTTP using Bob's PAT
	workDir := t.TempDir()
	remoteURL := strings.Replace(env.srv.URL, "http://", fmt.Sprintf("http://bob:%s@", bobPAT), 1) + "/alice/secret-repo.git"
	runGitCmd(t, workDir, "clone", remoteURL, "clone")
	cloneDir := filepath.Join(workDir, "clone")
	if err := os.WriteFile(filepath.Join(cloneDir, "hello.go"), []byte("package main\n\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, cloneDir, "add", "hello.go")
	runGitCmd(t, cloneDir, "commit", "-m", "Add hello.go")
	runGitCmd(t, cloneDir, "push", "origin", "main")

	// Verify git browsing reflects pushed file & Go language stat
	resp, data = bob.do(http.MethodGet, "/api/v1/repos/alice/secret-repo/overview", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview: %d %s", resp.StatusCode, data)
	}
	ov := decodeMap(t, data)
	if ov["is_empty"] != false {
		t.Fatalf("expected non-empty repo overview")
	}
	resp, rawData := bob.do(http.MethodGet, "/api/v1/repos/alice/secret-repo/raw?path=hello.go", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(rawData), "package main") {
		t.Fatalf("raw blob failed: %d %s", resp.StatusCode, rawData)
	}
}

func TestIssuesStarForkAndCrossForkPRWorkflow(t *testing.T) {
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	adminClient := env.newClient()
	adminClient.loginAdmin("boss", "AdminPass123!")

	for _, u := range [][3]string{
		{"alice", "alice@example.com", "AlicePass123!"},
		{"bob", "bob@example.com", "BobPass123!"},
	} {
		createUserViaAdmin(t, adminClient, u[0], u[1], u[2], "user")
	}

	alice := env.newClient()
	alice.login("alice", "AlicePass123!")
	bob := env.newClient()
	bob.login("bob", "BobPass123!")

	// Alice creates a public repo with README
	resp, data := alice.do(http.MethodPost, "/api/v1/repos", map[string]any{
		"name":        "gitly-demo",
		"description": "Demo repo",
		"is_private":  false,
		"init_readme": true,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create repo: %d %s", resp.StatusCode, data)
	}

	// Bob stars the repo
	resp, data = bob.do(http.MethodPut, "/api/v1/repos/alice/gitly-demo/star", nil, nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["stars_count"].(float64) != 1 {
		t.Fatalf("star repo failed: %d %s", resp.StatusCode, data)
	}

	// Alice creates labels and Bob opens an issue with label & comment
	resp, data = alice.do(http.MethodPost, "/api/v1/repos/alice/gitly-demo/labels", map[string]string{
		"name": "bug", "color": "d73a4a", "description": "Something broken",
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create label: %d %s", resp.StatusCode, data)
	}
	labelID := int64(decodeMap(t, data)["label"].(map[string]any)["id"].(float64))

	resp, data = bob.do(http.MethodPost, "/api/v1/repos/alice/gitly-demo/issues", map[string]any{
		"title":     "Fix login redirect",
		"body":      "Steps to reproduce...",
		"label_ids": []int64{labelID},
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create issue: %d %s", resp.StatusCode, data)
	}
	issueNum := int(decodeMap(t, data)["issue"].(map[string]any)["number"].(float64))

	// Filter issues by label and text
	resp, data = bob.do(http.MethodGet, "/api/v1/repos/alice/gitly-demo/issues?q=is:open+label:bug+redirect", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list issues: %d %s", resp.StatusCode, data)
	}
	if decodeMap(t, data)["total"].(float64) != 1 {
		t.Fatalf("expected 1 filtered issue, got %s", data)
	}

	// Bob comments on the issue
	resp, data = bob.do(http.MethodPost, fmt.Sprintf("/api/v1/repos/alice/gitly-demo/issues/%d/comments", issueNum), map[string]string{
		"body": "Working on a fix!",
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create issue comment: %d %s", resp.StatusCode, data)
	}

	// Bob forks Alice's repo
	resp, data = bob.do(http.MethodPost, "/api/v1/repos/alice/gitly-demo/fork", nil, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("fork repo: %d %s", resp.StatusCode, data)
	}
	forkRepo := decodeMap(t, data)["repo"].(map[string]any)
	if forkRepo["name"] != "gitly-demo" {
		t.Fatalf("expected fork name gitly-demo, got %v", forkRepo["name"])
	}

	// Bob pushes a feature branch to his fork via Git Smart HTTP
	workDir := t.TempDir()
	forkRemote := strings.Replace(env.srv.URL, "http://", "http://bob:BobPass123!@", 1) + "/bob/gitly-demo.git"
	runGitCmd(t, workDir, "clone", forkRemote, "fork")
	forkDir := filepath.Join(workDir, "fork")
	runGitCmd(t, forkDir, "checkout", "-b", "feat/redirect-fix")
	if err := os.WriteFile(filepath.Join(forkDir, "fix.txt"), []byte("line 1\nline 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, forkDir, "add", "fix.txt")
	runGitCmd(t, forkDir, "commit", "-m", "Fix redirect")
	runGitCmd(t, forkDir, "push", "origin", "feat/redirect-fix")

	// Cross-fork compare works
	resp, data = bob.do(http.MethodGet, "/api/v1/repos/alice/gitly-demo/compare?base=main&head=feat/redirect-fix&head_repo=bob/gitly-demo", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("compare cross-fork: %d %s", resp.StatusCode, data)
	}
	if decodeMap(t, data)["mergeable"] != true {
		t.Fatalf("expected mergeable cross-fork compare: %s", data)
	}

	// Bob opens a cross-fork PR into alice/gitly-demo
	resp, data = bob.do(http.MethodPost, "/api/v1/repos/alice/gitly-demo/pulls", map[string]any{
		"title":       "Fix login redirect PR",
		"body":        "Fixes #1",
		"base_branch": "main",
		"head_branch": "feat/redirect-fix",
		"head_repo":   "bob/gitly-demo",
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create cross-fork PR: %d %s", resp.StatusCode, data)
	}
	prNum := int(decodeMap(t, data)["pull"].(map[string]any)["number"].(float64))
	if prNum != 2 {
		t.Fatalf("expected shared issue/PR sequence number 2, got %d", prNum)
	}

	// Bob pushes a second commit to his fork -> OnPush auto-syncs refs/pull/2/head!
	if err := os.WriteFile(filepath.Join(forkDir, "fix.txt"), []byte("line 1\nline 2\nline 3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, forkDir, "add", "fix.txt")
	runGitCmd(t, forkDir, "commit", "-m", "Add line 3")
	runGitCmd(t, forkDir, "push", "origin", "feat/redirect-fix")

	// Check PR diff reflects both commits & line 3
	resp, data = alice.do(http.MethodGet, fmt.Sprintf("/api/v1/repos/alice/gitly-demo/pulls/%d/diff", prNum), nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get PR diff: %d %s", resp.StatusCode, data)
	}
	diffMap := decodeMap(t, data)
	if !strings.Contains(diffMap["patch"].(string), "+line 3") {
		t.Fatalf("expected PR diff to include synced commit (+line 3), got: %s", diffMap["patch"])
	}

	// Alice submits an approving review with an inline comment
	resp, data = alice.do(http.MethodPost, fmt.Sprintf("/api/v1/repos/alice/gitly-demo/pulls/%d/reviews", prNum), map[string]any{
		"state": "approved",
		"body":  "Looks great!",
		"inline_comments": []map[string]any{
			{"path": "fix.txt", "side": "right", "line": 3, "body": "Nice addition"},
		},
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create review: %d %s", resp.StatusCode, data)
	}
	icList := decodeMap(t, data)["inline_comments"].([]any)
	icID := int64(icList[0].(map[string]any)["id"].(float64))

	// Bob (PR author) resolves the inline comment
	resp, data = bob.do(http.MethodPatch, fmt.Sprintf("/api/v1/repos/alice/gitly-demo/pulls/%d/inline-comments/%d", prNum, icID), map[string]any{
		"resolved": true,
	}, nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["inline_comment"].(map[string]any)["resolved"] != true {
		t.Fatalf("resolve inline comment failed: %d %s", resp.StatusCode, data)
	}

	// Bob (non-writer on alice's repo) CANNOT merge the PR
	resp, _ = bob.do(http.MethodPost, fmt.Sprintf("/api/v1/repos/alice/gitly-demo/pulls/%d/merge", prNum), map[string]any{
		"strategy": "squash",
	}, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when non-writer tries to merge, got %d", resp.StatusCode)
	}

	// Alice merges the cross-fork PR via squash
	resp, data = alice.do(http.MethodPost, fmt.Sprintf("/api/v1/repos/alice/gitly-demo/pulls/%d/merge", prNum), map[string]any{
		"strategy": "squash",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("merge PR: %d %s", resp.StatusCode, data)
	}
	mergedPull := decodeMap(t, data)["pull"].(map[string]any)
	if mergedPull["state"] != "merged" || mergedPull["merge_strategy"] != "squash" {
		t.Fatalf("unexpected merged pull: %s", data)
	}

	// Verify fix.txt is now on alice/gitly-demo main branch
	resp, blobData := alice.do(http.MethodGet, "/api/v1/repos/alice/gitly-demo/blob?ref=main&path=fix.txt", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(blobData), "line 3") {
		t.Fatalf("merged file not found on main: %d %s", resp.StatusCode, blobData)
	}

	// Test archive download (zip)
	resp, zipBytes := alice.do(http.MethodGet, "/api/v1/repos/alice/gitly-demo/archive/main?format=zip", nil, nil)
	if resp.StatusCode != http.StatusOK || len(zipBytes) < 4 || string(zipBytes[:2]) != "PK" {
		t.Fatalf("zip archive failed: status=%d len=%d", resp.StatusCode, len(zipBytes))
	}

	// Test dashboard returns repos, starred, recent_issues, recent_prs
	resp, dashData := bob.do(http.MethodGet, "/api/v1/user/dashboard", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dashboard: %d %s", resp.StatusCode, dashData)
	}
	dash := decodeMap(t, dashData)
	if len(dash["starred"].([]any)) != 1 || len(dash["repos"].([]any)) != 1 {
		t.Fatalf("unexpected dashboard payload: %s", dashData)
	}
}

func TestPRMergeAndRebaseStrategiesAndSSHKeys(t *testing.T) {
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")

	// SSH key add/list/delete
	ed25519Key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl test@gitly"
	resp, data := boss.do(http.MethodPost, "/api/v1/user/ssh-keys", map[string]string{
		"title":      "laptop",
		"public_key": ed25519Key,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("add ssh key: %d %s", resp.StatusCode, data)
	}
	keyID := int64(decodeMap(t, data)["key"].(map[string]any)["id"].(float64))

	resp, data = boss.do(http.MethodGet, "/api/v1/user/ssh-keys", nil, nil)
	if resp.StatusCode != http.StatusOK || len(decodeMap(t, data)["keys"].([]any)) != 1 {
		t.Fatalf("list ssh keys: %d %s", resp.StatusCode, data)
	}
	resp, _ = boss.do(http.MethodDelete, fmt.Sprintf("/api/v1/user/ssh-keys/%d", keyID), nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete ssh key: %d", resp.StatusCode)
	}

	// Create repo and test both merge and rebase PR strategies
	resp, data = boss.do(http.MethodPost, "/api/v1/repos", map[string]any{
		"name":        "strategies",
		"init_readme": true,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create repo: %d %s", resp.StatusCode, data)
	}

	workDir := t.TempDir()
	remote := strings.Replace(env.srv.URL, "http://", "http://boss:"+boss.gitToken()+"@", 1) + "/boss/strategies.git"
	runGitCmd(t, workDir, "clone", remote, "repo")
	repoDir := filepath.Join(workDir, "repo")

	// Branch 1 for "merge" strategy
	runGitCmd(t, repoDir, "checkout", "-b", "feat-merge")
	_ = os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte("a\n"), 0o600)
	runGitCmd(t, repoDir, "add", "a.txt")
	runGitCmd(t, repoDir, "commit", "-m", "Add a.txt")
	runGitCmd(t, repoDir, "push", "origin", "feat-merge")

	// Branch 2 for "rebase" strategy
	runGitCmd(t, repoDir, "checkout", "main")
	runGitCmd(t, repoDir, "checkout", "-b", "feat-rebase")
	_ = os.WriteFile(filepath.Join(repoDir, "b.txt"), []byte("b\n"), 0o600)
	runGitCmd(t, repoDir, "add", "b.txt")
	runGitCmd(t, repoDir, "commit", "-m", "Add b.txt")
	runGitCmd(t, repoDir, "push", "origin", "feat-rebase")

	// Create & merge PR #1 with merge strategy + delete_branch
	resp, data = boss.do(http.MethodPost, "/api/v1/repos/boss/strategies/pulls", map[string]any{
		"title": "Merge A", "base_branch": "main", "head_branch": "feat-merge",
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create PR 1: %d %s", resp.StatusCode, data)
	}
	resp, data = boss.do(http.MethodPost, "/api/v1/repos/boss/strategies/pulls/1/merge", map[string]any{
		"strategy":      "merge",
		"delete_branch": true,
	}, nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["pull"].(map[string]any)["merge_strategy"] != "merge" {
		t.Fatalf("merge PR 1: %d %s", resp.StatusCode, data)
	}

	// Create & merge PR #2 with rebase strategy (diverged base -> tests the real merge-tree replay rebase)
	resp, data = boss.do(http.MethodPost, "/api/v1/repos/boss/strategies/pulls", map[string]any{
		"title": "Rebase B", "base_branch": "main", "head_branch": "feat-rebase",
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create PR 2: %d %s", resp.StatusCode, data)
	}
	resp, data = boss.do(http.MethodPost, "/api/v1/repos/boss/strategies/pulls/2/merge", map[string]any{
		"strategy":      "rebase",
		"delete_branch": true,
	}, nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["pull"].(map[string]any)["merge_strategy"] != "rebase" {
		t.Fatalf("rebase PR 2: %d %s", resp.StatusCode, data)
	}

	// Both a.txt and b.txt exist on main, and deleted branches are gone
	resp, data = boss.do(http.MethodGet, "/api/v1/repos/boss/strategies/branches", nil, nil)
	if resp.StatusCode != http.StatusOK || len(decodeMap(t, data)["branches"].([]any)) != 1 {
		t.Fatalf("expected only main branch remaining, got %d %s", resp.StatusCode, data)
	}
}

func uploadTestAttachment(t *testing.T, c *apiClient, path, filename string, content []byte, wantStatus int) string {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := fw.Write(content); err != nil {
		t.Fatalf("write form file: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}

	req, err := http.NewRequest(http.MethodPost, c.base+path, &buf)
	if err != nil {
		t.Fatalf("NewRequest upload: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Gitly-CSRF", "1")
	resp, err := c.client.Do(req)
	if err != nil {
		t.Fatalf("upload request: %v", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != wantStatus {
		t.Fatalf("upload %s: expected %d, got %d: %s", filename, wantStatus, resp.StatusCode, data)
	}
	if wantStatus == http.StatusCreated {
		return decodeMap(t, data)["id"].(string)
	}
	return ""
}

// approvalFixture is a repo "olivia/proj" with branches feat1..featN pushed by
// the owner. wanda and wes are write collaborators, rita and alice are read
// collaborators, and eve has no access. boss is a site admin.
type approvalFixture struct {
	env     *testEnv
	clients map[string]*apiClient
	ids     map[string]int64
}

func newApprovalFixture(t *testing.T, private bool, branches int) *approvalFixture {
	t.Helper()
	env := newTestEnv(t)
	bossUser := env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")
	f := &approvalFixture{env: env, clients: map[string]*apiClient{"boss": boss}, ids: map[string]int64{"boss": bossUser.ID}}
	for _, name := range []string{"olivia", "wanda", "wes", "rita", "alice", "eve"} {
		f.ids[name] = createUserViaAdmin(t, boss, name, name+"@example.com", "Password123!", "user")
		f.clients[name] = env.newClient()
		f.clients[name].login(name, "Password123!")
	}
	olivia := f.clients["olivia"]
	resp, data := olivia.do(http.MethodPost, "/api/v1/repos", map[string]any{"name": "proj", "init_readme": true, "is_private": private}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create repo: %d %s", resp.StatusCode, data)
	}
	for name, perm := range map[string]string{"wanda": "write", "wes": "write", "rita": "read", "alice": "read"} {
		resp, data = olivia.do(http.MethodPost, "/api/v1/repos/olivia/proj/collaborators", map[string]string{"username": name, "permission": perm}, nil)
		if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
			t.Fatalf("add collaborator %s: %d %s", name, resp.StatusCode, data)
		}
	}

	workDir := t.TempDir()
	remote := strings.Replace(env.srv.URL, "http://", "http://olivia:Password123!@", 1) + "/olivia/proj.git"
	runGitCmd(t, workDir, "clone", remote, "proj")
	repoDir := filepath.Join(workDir, "proj")
	for i := 1; i <= branches; i++ {
		branch := fmt.Sprintf("feat%d", i)
		runGitCmd(t, repoDir, "checkout", "-B", branch, "origin/main")
		file := branch + ".txt"
		if err := os.WriteFile(filepath.Join(repoDir, file), []byte(branch+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runGitCmd(t, repoDir, "add", file)
		runGitCmd(t, repoDir, "commit", "-m", "Add "+file)
		runGitCmd(t, repoDir, "push", "origin", branch)
	}
	env.mailer.Wait()
	env.mailbox.clear()
	return f
}

// openPR opens a pull request from branch as user and returns its number.
func (f *approvalFixture) openPR(t *testing.T, user, branch, title string) int {
	t.Helper()
	resp, data := f.clients[user].do(http.MethodPost, "/api/v1/repos/olivia/proj/pulls", map[string]any{
		"title": title, "base_branch": "main", "head_branch": branch,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("open PR from %s: %d %s", branch, resp.StatusCode, data)
	}
	return int(decodeMap(t, data)["pull"].(map[string]any)["number"].(float64))
}

func (f *approvalFixture) setReviewers(t *testing.T, user string, number int, names ...string) (*http.Response, []byte) {
	t.Helper()
	ids := []int64{}
	for _, n := range names {
		ids = append(ids, f.ids[n])
	}
	return f.clients[user].do(http.MethodPut, fmt.Sprintf("/api/v1/repos/olivia/proj/pulls/%d/reviewers", number), map[string]any{"user_ids": ids}, nil)
}

func (f *approvalFixture) review(t *testing.T, user string, number int, state string) (*http.Response, []byte) {
	t.Helper()
	return f.clients[user].do(http.MethodPost, fmt.Sprintf("/api/v1/repos/olivia/proj/pulls/%d/reviews", number), map[string]any{"state": state, "body": state}, nil)
}

func (f *approvalFixture) merge(t *testing.T, user string, number int, bypass bool) (*http.Response, []byte) {
	t.Helper()
	return f.clients[user].do(http.MethodPost, fmt.Sprintf("/api/v1/repos/olivia/proj/pulls/%d/merge", number), map[string]any{"strategy": "merge", "bypass_approvals": bypass}, nil)
}

func (f *approvalFixture) patchRepo(t *testing.T, user string, body map[string]any) (*http.Response, []byte) {
	t.Helper()
	return f.clients[user].do(http.MethodPatch, "/api/v1/repos/olivia/proj", body, nil)
}

func (f *approvalFixture) getPull(t *testing.T, number int) map[string]any {
	t.Helper()
	resp, data := f.clients["olivia"].do(http.MethodGet, fmt.Sprintf("/api/v1/repos/olivia/proj/pulls/%d", number), nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get PR %d: %d %s", number, resp.StatusCode, data)
	}
	return decodeMap(t, data)["pull"].(map[string]any)
}

func expectStatus(t *testing.T, step string, resp *http.Response, data []byte, status int, errMsg string) {
	t.Helper()
	if resp.StatusCode != status {
		t.Fatalf("%s: got %d %s, want %d", step, resp.StatusCode, data, status)
	}
	if errMsg != "" {
		var body map[string]any
		if err := json.Unmarshal(data, &body); err != nil || body["error"] != errMsg {
			t.Fatalf("%s: error %s, want %q", step, data, errMsg)
		}
	}
}

func TestPRRequiredApprovalsMergeGateAndBypass(t *testing.T) {
	f := newApprovalFixture(t, false, 5)

	// Repo settings: owner only, pct range checked, values round-trip.
	for _, pct := range []int{0, 101, -5} {
		resp, data := f.patchRepo(t, "olivia", map[string]any{"required_approval_pct": pct})
		expectStatus(t, fmt.Sprintf("pct %d", pct), resp, data, http.StatusBadRequest, "required approval percentage must be between 1 and 100")
	}
	resp, data := f.patchRepo(t, "wanda", map[string]any{"require_approvals": true})
	expectStatus(t, "writer patches approval settings", resp, data, http.StatusForbidden, "")
	resp, data = f.patchRepo(t, "olivia", map[string]any{
		"require_approvals": true, "required_approval_pct": 75, "record_approval_bypass": true,
	})
	expectStatus(t, "enable approvals", resp, data, http.StatusOK, "")
	resp, data = f.clients["eve"].do(http.MethodGet, "/api/v1/repos/olivia/proj", nil, nil)
	expectStatus(t, "get repo", resp, data, http.StatusOK, "")
	repo := decodeMap(t, data)["repo"].(map[string]any)
	if repo["require_approvals"] != true || repo["required_approval_pct"] != float64(75) ||
		repo["allow_author_review"] != false || repo["record_approval_bypass"] != true {
		t.Fatalf("approval settings did not round-trip: %s", data)
	}

	// PR 1: 75% of 2 reviewers needs 2 approvals.
	pr1 := f.openPR(t, "alice", "feat1", "First")
	resp, data = f.merge(t, "olivia", pr1, false)
	expectStatus(t, "merge with no reviewers", resp, data, http.StatusConflict, "no reviewers requested")
	resp, data = f.setReviewers(t, "olivia", pr1, "wanda", "wes")
	expectStatus(t, "owner requests reviewers", resp, data, http.StatusOK, "")
	if got := decodeMap(t, data)["reviewers"].([]any); len(got) != 2 {
		t.Fatalf("expected 2 reviewers, got %s", data)
	}
	resp, data = f.review(t, "wanda", pr1, "approved")
	expectStatus(t, "wanda approves", resp, data, http.StatusCreated, "")
	resp, data = f.merge(t, "olivia", pr1, false)
	expectStatus(t, "merge with 1 of 2 approvals", resp, data, http.StatusConflict, "1 of 2 required approvals")
	pull := f.getPull(t, pr1)
	status := pull["approval_status"].(map[string]any)
	if status["satisfied"] != false || status["approvals"] != float64(1) || status["needed"] != float64(2) || len(pull["reviewers"].([]any)) != 2 {
		t.Fatalf("GET pull approval fields: %v", pull)
	}
	resp, data = f.review(t, "wes", pr1, "approved")
	expectStatus(t, "wes approves", resp, data, http.StatusCreated, "")
	resp, data = f.merge(t, "olivia", pr1, false)
	expectStatus(t, "merge with 2 of 2 approvals", resp, data, http.StatusOK, "")
	if merged := decodeMap(t, data)["pull"].(map[string]any); merged["state"] != "merged" || merged["approvals_bypassed_by"] != nil {
		t.Fatalf("merged PR 1: %s", data)
	}

	// PR 2: at 50% one approval is enough, but changes requested still blocks.
	resp, data = f.patchRepo(t, "olivia", map[string]any{"required_approval_pct": 50})
	expectStatus(t, "set pct 50", resp, data, http.StatusOK, "")
	pr2 := f.openPR(t, "alice", "feat2", "Second")
	resp, data = f.setReviewers(t, "olivia", pr2, "wanda", "wes")
	expectStatus(t, "PR 2 reviewers", resp, data, http.StatusOK, "")
	resp, data = f.review(t, "wanda", pr2, "approved")
	expectStatus(t, "wanda approves PR 2", resp, data, http.StatusCreated, "")
	resp, data = f.review(t, "wes", pr2, "changes_requested")
	expectStatus(t, "wes requests changes", resp, data, http.StatusCreated, "")
	resp, data = f.merge(t, "wanda", pr2, false)
	expectStatus(t, "merge with changes requested", resp, data, http.StatusConflict, "changes requested")
	resp, data = f.review(t, "wes", pr2, "approved")
	expectStatus(t, "wes approves PR 2", resp, data, http.StatusCreated, "")
	// Satisfied: the owner's bypass flag is ignored and nothing is recorded.
	resp, data = f.merge(t, "olivia", pr2, true)
	expectStatus(t, "merge PR 2", resp, data, http.StatusOK, "")
	if merged := decodeMap(t, data)["pull"].(map[string]any); merged["approvals_bypassed_by"] != nil {
		t.Fatalf("satisfied merge must not record a bypass: %s", data)
	}

	// PR 3: review gating and owner bypass with recording on.
	pr3 := f.openPR(t, "alice", "feat3", "Third")
	resp, data = f.review(t, "rita", pr3, "approved")
	expectStatus(t, "read collaborator approves", resp, data, http.StatusForbidden, "you are not an eligible reviewer for this pull request")
	resp, data = f.review(t, "rita", pr3, " Changes_Requested ")
	expectStatus(t, "read collaborator requests changes", resp, data, http.StatusForbidden, "you are not an eligible reviewer for this pull request")
	resp, data = f.review(t, "alice", pr3, "approved")
	expectStatus(t, "author approves own PR", resp, data, http.StatusForbidden, "you are not an eligible reviewer for this pull request")
	resp, data = f.review(t, "rita", pr3, "commented")
	expectStatus(t, "read collaborator comments", resp, data, http.StatusCreated, "")

	resp, data = f.merge(t, "wanda", pr3, true)
	expectStatus(t, "writer bypass", resp, data, http.StatusForbidden, "only the repository owner can bypass required approvals")
	if f.getPull(t, pr3)["state"] != "open" {
		t.Fatal("PR 3 must stay open after a refused bypass")
	}
	resp, data = f.merge(t, "olivia", pr3, false)
	expectStatus(t, "owner merge without bypass", resp, data, http.StatusConflict, "no reviewers requested")
	resp, data = f.merge(t, "olivia", pr3, true)
	expectStatus(t, "owner bypass", resp, data, http.StatusOK, "")
	by, _ := decodeMap(t, data)["pull"].(map[string]any)["approvals_bypassed_by"].(map[string]any)
	if by == nil || by["username"] != "olivia" {
		t.Fatalf("bypass must be recorded: %s", data)
	}
	if by, _ := f.getPull(t, pr3)["approvals_bypassed_by"].(map[string]any); by == nil || by["username"] != "olivia" {
		t.Fatal("GET pull must show approvals_bypassed_by")
	}

	// PR 4: owner bypass with recording off.
	resp, data = f.patchRepo(t, "olivia", map[string]any{"record_approval_bypass": false})
	expectStatus(t, "recording off", resp, data, http.StatusOK, "")
	pr4 := f.openPR(t, "alice", "feat4", "Fourth")
	resp, data = f.merge(t, "olivia", pr4, true)
	expectStatus(t, "owner bypass, not recorded", resp, data, http.StatusOK, "")
	if merged := decodeMap(t, data)["pull"].(map[string]any); merged["state"] != "merged" || merged["approvals_bypassed_by"] != nil {
		t.Fatalf("bypass must not be recorded: %s", data)
	}

	// List pulls carries the same approval fields.
	resp, data = f.clients["eve"].do(http.MethodGet, "/api/v1/repos/olivia/proj/pulls?q=is:merged", nil, nil)
	expectStatus(t, "list pulls", resp, data, http.StatusOK, "")
	listed := decodeMap(t, data)["pulls"].([]any)
	if len(listed) != 4 {
		t.Fatalf("expected 4 merged pulls, got %s", data)
	}
	for _, p := range listed {
		pm := p.(map[string]any)
		if _, ok := pm["reviewers"]; !ok {
			t.Fatalf("list pulls missing reviewers: %v", pm)
		}
		if _, ok := pm["approval_status"]; !ok {
			t.Fatalf("list pulls missing approval_status: %v", pm)
		}
	}

	// PR 5: with required approvals off, anyone who can read may approve.
	resp, data = f.patchRepo(t, "olivia", map[string]any{"require_approvals": false})
	expectStatus(t, "approvals off", resp, data, http.StatusOK, "")
	pr5 := f.openPR(t, "alice", "feat5", "Fifth")
	resp, data = f.review(t, "rita", pr5, "approved")
	expectStatus(t, "read collaborator approves with approvals off", resp, data, http.StatusCreated, "")
	resp, data = f.merge(t, "wanda", pr5, false)
	expectStatus(t, "merge with approvals off", resp, data, http.StatusOK, "")
}

// reviewerNames returns the usernames on a pull's reviewer list.
func reviewerNames(pull map[string]any) map[string]bool {
	names := map[string]bool{}
	for _, r := range pull["reviewers"].([]any) {
		names[r.(map[string]any)["user"].(map[string]any)["username"].(string)] = true
	}
	return names
}

func TestPRReviewersIneligibleKeepRemoveAndSatisfiedBypass(t *testing.T) {
	f := newApprovalFixture(t, false, 2)
	resp, data := f.patchRepo(t, "olivia", map[string]any{
		"require_approvals": true, "required_approval_pct": 50, "record_approval_bypass": true,
	})
	expectStatus(t, "enable approvals", resp, data, http.StatusOK, "")

	// A requested reviewer loses write access. Saves that keep them still
	// work, and they can be removed.
	pr1 := f.openPR(t, "alice", "feat1", "First")
	resp, data = f.setReviewers(t, "olivia", pr1, "wes")
	expectStatus(t, "request wes", resp, data, http.StatusOK, "")
	resp, data = f.clients["olivia"].do(http.MethodPost, "/api/v1/repos/olivia/proj/collaborators", map[string]string{"username": "wes", "permission": "read"}, nil)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("downgrade wes: %d %s", resp.StatusCode, data)
	}
	resp, data = f.setReviewers(t, "olivia", pr1, "wes", "wanda")
	expectStatus(t, "keep ineligible reviewer", resp, data, http.StatusOK, "")
	if names := reviewerNames(f.getPull(t, pr1)); len(names) != 2 || !names["wes"] || !names["wanda"] {
		t.Fatalf("reviewers after keep: %v", names)
	}
	resp, data = f.setReviewers(t, "olivia", pr1, "wanda", "rita")
	expectStatus(t, "new read-only reviewer", resp, data, http.StatusBadRequest, reviewerRuleMsg)
	resp, data = f.setReviewers(t, "olivia", pr1, "wanda")
	expectStatus(t, "remove ineligible reviewer", resp, data, http.StatusOK, "")
	if names := reviewerNames(f.getPull(t, pr1)); len(names) != 1 || !names["wanda"] {
		t.Fatalf("reviewers after removal: %v", names)
	}

	// A writer who sends the bypass flag on a PR that already meets the gate
	// merges normally, and no bypass is recorded.
	pr2 := f.openPR(t, "alice", "feat2", "Second")
	resp, data = f.setReviewers(t, "olivia", pr2, "wanda")
	expectStatus(t, "request wanda", resp, data, http.StatusOK, "")
	resp, data = f.review(t, "wanda", pr2, "approved")
	expectStatus(t, "wanda approves", resp, data, http.StatusCreated, "")
	resp, data = f.merge(t, "wanda", pr2, true)
	expectStatus(t, "writer bypass on satisfied gate", resp, data, http.StatusOK, "")
	if merged := decodeMap(t, data)["pull"].(map[string]any); merged["state"] != "merged" || merged["approvals_bypassed_by"] != nil {
		t.Fatalf("satisfied merge must not record a bypass: %s", data)
	}
}

func TestPinnedRepos(t *testing.T) {
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")

	createUserViaAdmin(t, boss, "alice", "alice@example.com", "AlicePass123!", "user")
	createUserViaAdmin(t, boss, "bob", "bob@example.com", "BobPass123!", "user")
	alice := env.newClient()
	alice.login("alice", "AlicePass123!")
	bob := env.newClient()
	bob.login("bob", "BobPass123!")
	anon := env.newClient()

	createRepo := func(c *apiClient, name string, private bool) int64 {
		t.Helper()
		resp, data := c.do(http.MethodPost, "/api/v1/repos", map[string]any{"name": name, "is_private": private}, nil)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create repo %s: %d %s", name, resp.StatusCode, data)
		}
		return int64(decodeMap(t, data)["repo"].(map[string]any)["id"].(float64))
	}
	aPub := createRepo(alice, "a-public", false)
	aPub2 := createRepo(alice, "a-public-two", false)
	aPriv := createRepo(alice, "a-private", true)
	bPub := createRepo(bob, "b-public", false)
	bPriv := createRepo(bob, "b-private", true)

	pinnedNames := func(data []byte) []string {
		t.Helper()
		raw, ok := decodeMap(t, data)["pinned_repos"].([]any)
		if !ok {
			t.Fatalf("pinned_repos is not a JSON array: %s", data)
		}
		names := make([]string, 0, len(raw))
		for _, item := range raw {
			names = append(names, item.(map[string]any)["name"].(string))
		}
		return names
	}
	profilePins := func(c *apiClient) []string {
		t.Helper()
		resp, data := c.do(http.MethodGet, "/api/v1/users/alice", nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("get profile: %d %s", resp.StatusCode, data)
		}
		return pinnedNames(data)
	}
	put := func(c *apiClient, body any) (*http.Response, []byte) {
		t.Helper()
		return c.do(http.MethodPut, "/api/v1/user/pinned-repos", body, nil)
	}

	// A profile with no pins returns an empty array, not null.
	resp, data := anon.do(http.MethodGet, "/api/v1/users/alice", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(data), `"pinned_repos":[]`) {
		t.Fatalf("profile without pins: %d %s", resp.StatusCode, data)
	}

	if resp, data := put(anon, map[string]any{"repo_ids": []int64{aPub}}); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous PUT: %d %s, want 401", resp.StatusCode, data)
	}

	// Pinning a repo you do not own gets 404, public or private, so private repos stay hidden.
	for _, ids := range [][]int64{{bPub}, {bPriv}, {aPub, bPriv}, {999999}} {
		if resp, data := put(alice, map[string]any{"repo_ids": ids}); resp.StatusCode != http.StatusNotFound {
			t.Fatalf("pin %v: %d %s, want 404", ids, resp.StatusCode, data)
		}
	}

	tooMany := make([]int64, store.MaxPinnedRepos+1)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	if resp, data := put(alice, map[string]any{"repo_ids": tooMany}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("pin %d repos: %d %s, want 400", len(tooMany), resp.StatusCode, data)
	}
	if resp, data := put(alice, map[string]any{"repo_ids": []int64{aPub, aPub}}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("duplicate pin: %d %s, want 400", resp.StatusCode, data)
	}

	// A read-only token cannot change pins.
	resp, data = alice.do(http.MethodPost, "/api/v1/user/tokens", map[string]any{"name": "ro", "scopes": []string{"repo:read"}}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create PAT: %d %s", resp.StatusCode, data)
	}
	ro := env.newClient()
	ro.bearer = decodeMap(t, data)["plaintext_token"].(string)
	if resp, data := put(ro, map[string]any{"repo_ids": []int64{aPub}}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("repo:read PAT PUT: %d %s, want 403", resp.StatusCode, data)
	}

	// None of the rejected requests pinned anything.
	if got := profilePins(alice); len(got) != 0 {
		t.Fatalf("pins after rejected requests: %v", got)
	}

	resp, data = put(alice, map[string]any{"repo_ids": []int64{aPriv, aPub2, aPub}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set pins: %d %s", resp.StatusCode, data)
	}
	if got := strings.Join(pinnedNames(data), ","); got != "a-private,a-public-two,a-public" {
		t.Fatalf("PUT response pins: %s", got)
	}
	first := decodeMap(t, data)["pinned_repos"].([]any)[0].(map[string]any)
	if first["clone_https_url"] == "" || first["clone_https_url"] == nil {
		t.Fatalf("pinned repo has no clone URL: %v", first)
	}

	// The private pin shows only on your own profile, not to guests, other users, or admins.
	if got := strings.Join(profilePins(alice), ","); got != "a-private,a-public-two,a-public" {
		t.Fatalf("own profile pins: %s", got)
	}
	for name, c := range map[string]*apiClient{"anonymous": anon, "bob": bob, "admin": boss} {
		if got := strings.Join(profilePins(c), ","); got != "a-public-two,a-public" {
			t.Fatalf("%s sees pins %s", name, got)
		}
	}

	// An empty list clears the pins.
	resp, data = put(alice, map[string]any{"repo_ids": []int64{}})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(data), `"pinned_repos":[]`) {
		t.Fatalf("clear pins: %d %s", resp.StatusCode, data)
	}
	if got := profilePins(alice); len(got) != 0 {
		t.Fatalf("pins after clear: %v", got)
	}

	// A body without repo_ids clears the pins too.
	if resp, data := put(alice, map[string]any{"repo_ids": []int64{aPub}}); resp.StatusCode != http.StatusOK {
		t.Fatalf("re-pin: %d %s", resp.StatusCode, data)
	}
	resp, data = put(alice, map[string]any{})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(data), `"pinned_repos":[]`) {
		t.Fatalf("clear pins with missing repo_ids: %d %s", resp.StatusCode, data)
	}
}

func TestProfileReadme(t *testing.T) {
	const readmeLimit = 4000 // keep in sync with maxProfileReadmeChars
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")
	createUserViaAdmin(t, boss, "alice", "alice@example.com", "AlicePass123!", "user")
	createUserViaAdmin(t, boss, "bob", "bob@example.com", "BobPass123!", "user")
	alice := env.newClient()
	alice.login("alice", "AlicePass123!")
	anon := env.newClient()

	put := func(c *apiClient, readme string) (*http.Response, []byte) {
		t.Helper()
		return c.do(http.MethodPut, "/api/v1/user/profile-readme", map[string]any{"readme": readme}, nil)
	}
	profile := func() map[string]any {
		t.Helper()
		resp, data := anon.do(http.MethodGet, "/api/v1/users/alice", nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("get profile: %d %s", resp.StatusCode, data)
		}
		return decodeMap(t, data)
	}

	// Empty by default, and mentioned users is [] not null.
	resp, data := anon.do(http.MethodGet, "/api/v1/users/alice", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(data), `"readme":""`) ||
		!strings.Contains(string(data), `"readme_mentioned_users":[]`) {
		t.Fatalf("default profile: %d %s", resp.StatusCode, data)
	}

	if resp, data := put(anon, "x"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous PUT: %d %s, want 401", resp.StatusCode, data)
	}

	// Save, with mentions: bob exists, ghost does not.
	text := "Hello @bob and @ghost\n"
	resp, data = put(alice, text)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT: %d %s", resp.StatusCode, data)
	}
	got := decodeMap(t, data)
	if got["readme"] != text {
		t.Fatalf("PUT readme = %v", got["readme"])
	}
	if m, _ := got["mentioned_users"].([]any); len(m) != 1 || m[0] != "bob" {
		t.Fatalf("PUT mentioned_users = %v, want [bob]", got["mentioned_users"])
	}
	p := profile()
	if p["readme"] != text {
		t.Fatalf("profile readme = %v", p["readme"])
	}
	if m, _ := p["readme_mentioned_users"].([]any); len(m) != 1 || m[0] != "bob" {
		t.Fatalf("profile readme_mentioned_users = %v, want [bob]", p["readme_mentioned_users"])
	}

	// Limit counts characters, not bytes.
	cases := []struct {
		name   string
		readme string
		want   int
	}{
		{"4000 ascii", strings.Repeat("a", readmeLimit), http.StatusOK},
		{"4001 ascii", strings.Repeat("a", readmeLimit+1), http.StatusBadRequest},
		{"4000 multibyte", strings.Repeat("ł", readmeLimit), http.StatusOK},
		{"4001 multibyte", strings.Repeat("ł", readmeLimit+1), http.StatusBadRequest},
		{"NUL byte", "a\x00b", http.StatusBadRequest},
	}
	for _, tc := range cases {
		if resp, data := put(alice, tc.readme); resp.StatusCode != tc.want {
			t.Fatalf("%s: %d %.200s, want %d", tc.name, resp.StatusCode, data, tc.want)
		}
	}
	// A rejected write leaves the last accepted readme in place.
	if p := profile(); p["readme"] != strings.Repeat("ł", readmeLimit) {
		t.Fatalf("readme changed by a rejected write")
	}

	// Invalid UTF-8 never reaches storage as-is. Go's JSON decoder turns bad
	// bytes into U+FFFD, so the request is either rejected or stored as valid text.
	req, err := http.NewRequest(http.MethodPut, alice.base+"/api/v1/user/profile-readme",
		strings.NewReader("{\"readme\":\"a\xff\xfeb\"}"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Gitly-CSRF", "1")
	badResp, err := alice.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest && badResp.StatusCode != http.StatusOK {
		t.Fatalf("invalid UTF-8: %d, want 400 or 200", badResp.StatusCode)
	}
	if s, _ := profile()["readme"].(string); !utf8.ValidString(s) {
		t.Fatalf("stored readme is not valid UTF-8: %q", s)
	}

	// Hostile markup is stored byte for byte; the web renderer sanitizes it.
	evil := "<script>alert(1)</script>\n[x](javascript:alert(1))"
	if resp, data := put(alice, evil); resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT hostile: %d %s", resp.StatusCode, data)
	}
	if p := profile(); p["readme"] != evil {
		t.Fatalf("hostile readme changed: %q", p["readme"])
	}

	// Clearing returns "" and [].
	if resp, data := put(alice, ""); resp.StatusCode != http.StatusOK ||
		!strings.Contains(string(data), `"readme":""`) || !strings.Contains(string(data), `"mentioned_users":[]`) {
		t.Fatalf("clear: %d %s", resp.StatusCode, data)
	}
	if p := profile(); p["readme"] != "" {
		t.Fatalf("cleared readme = %q", p["readme"])
	}
}
