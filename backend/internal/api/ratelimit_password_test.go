package api_test

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"gitly/internal/api"
	"gitly/internal/auth"
	"gitly/internal/config"
)

// passwordEnv is a server that trusts loopback proxies, so each test request
// can pick its client IP with X-Forwarded-For, and counts Argon2id checks.
type passwordEnv struct {
	*testEnv
	checks *atomic.Int64
}

func newPasswordEnv(t *testing.T) *passwordEnv {
	t.Helper()
	checks := &atomic.Int64{}
	env := newTestEnvCfg(t, false, func(c *config.Config) {
		c.TrustedProxies = auth.DefaultTrustedProxies()
	}, api.WithPasswordCheckCounter(checks))
	return &passwordEnv{testEnv: env, checks: checks}
}

func (e *passwordEnv) createUser(username, password string) {
	e.t.Helper()
	hash, err := auth.HashPassword(password)
	if err != nil {
		e.t.Fatalf("HashPassword: %v", err)
	}
	if _, err := e.store.CreateUser(context.Background(), username, username+"@example.com", username, &hash, "user", false); err != nil {
		e.t.Fatalf("CreateUser: %v", err)
	}
}

// clientAt returns an API client whose requests come from ip behind the
// trusted proxy.
func (e *passwordEnv) clientAt(ip string) *apiClient {
	c := e.newClient()
	c.client.Transport = xffTransport{ip: ip}
	return c
}

type xffTransport struct{ ip string }

func (x xffTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("X-Forwarded-For", x.ip)
	return http.DefaultTransport.RoundTrip(r)
}

// gitAuth sends a Git Smart HTTP ref discovery for owner/repo with Basic
// credentials from ip and returns the status code.
func (e *passwordEnv) gitAuth(ip, repoPath, username, secret string) int {
	e.t.Helper()
	req, err := http.NewRequest(http.MethodGet, e.srv.URL+"/"+repoPath+".git/info/refs?service=git-upload-pack", nil)
	if err != nil {
		e.t.Fatalf("NewRequest: %v", err)
	}
	req.SetBasicAuth(username, secret)
	req.Header.Set("X-Forwarded-For", ip)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatalf("git request: %v", err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// setupAliceRepo creates alice with a private repo and returns a repo:read PAT.
func (e *passwordEnv) setupAliceRepo() string {
	e.t.Helper()
	e.createUser("alice", "alice-password")
	alice := e.clientAt("198.51.100.50")
	alice.login("alice", "alice-password")
	resp, data := alice.do(http.MethodPost, "/api/v1/repos", map[string]any{"name": "secret", "is_private": true, "init_readme": true}, nil)
	if resp.StatusCode != http.StatusCreated {
		e.t.Fatalf("create repo: %d %s", resp.StatusCode, data)
	}
	resp, data = alice.do(http.MethodPost, "/api/v1/user/tokens", map[string]any{"name": "ci", "scopes": []string{"repo:read"}}, nil)
	if resp.StatusCode != http.StatusCreated {
		e.t.Fatalf("create PAT: %d %s", resp.StatusCode, data)
	}
	return decodeMap(e.t, data)["plaintext_token"].(string)
}

// Wrong Git HTTP passwords for one account, by username or email, lock that
// account's password sign-in everywhere without running Argon2id, while a
// PAT for the same account keeps working.
func TestGitBasicPasswordAccountLimit(t *testing.T) {
	env := newPasswordEnv(t)
	pat := env.setupAliceRepo()

	before := env.checks.Load()
	for i := 0; i < 20; i++ {
		login := "alice"
		if i%2 == 1 {
			login = "ALICE@example.com" // same account, same key
		}
		ip := fmt.Sprintf("203.0.113.%d", i+1) // spread over many IPs
		if got := env.gitAuth(ip, "alice/secret", login, "wrong-password"); got != http.StatusUnauthorized {
			t.Fatalf("failure %d: status %d, want 401", i, got)
		}
	}
	if got := env.checks.Load() - before; got != 20 {
		t.Fatalf("password checks = %d, want 20", got)
	}

	// Over the limit: refused with 429 before the hash is checked, even
	// with the right password and from a fresh IP.
	before = env.checks.Load()
	if got := env.gitAuth("192.0.2.200", "alice/secret", "alice", "alice-password"); got != http.StatusTooManyRequests {
		t.Fatalf("correct password over limit: status %d, want 429", got)
	}
	resp, data := env.clientAt("192.0.2.201").do(http.MethodPost, "/api/v1/auth/login", map[string]string{
		"identifier": "alice", "password": "alice-password",
	}, nil)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("REST login over account limit: %d %s, want 429", resp.StatusCode, data)
	}
	if got := env.checks.Load() - before; got != 0 {
		t.Fatalf("refused attempts ran %d password checks, want 0", got)
	}

	// A PAT for the same account is never limited.
	if got := env.gitAuth("203.0.113.1", "alice/secret", "alice", pat); got != http.StatusOK {
		t.Fatalf("PAT with username: status %d, want 200", got)
	}
	if got := env.gitAuth("203.0.113.1", "alice/secret", "x-access-token", pat); got != http.StatusOK {
		t.Fatalf("PAT with placeholder username: status %d, want 200", got)
	}

	// Hostile: an unknown account is limited the same way, so 429 does not
	// reveal which accounts exist.
	for i := 0; i < 20; i++ {
		if got := env.gitAuth(fmt.Sprintf("203.0.114.%d", i+1), "alice/secret", "ghost", "x"); got != http.StatusUnauthorized {
			t.Fatalf("unknown account failure %d: status %d, want 401", i, got)
		}
	}
	if got := env.gitAuth("203.0.114.99", "alice/secret", "ghost", "x"); got != http.StatusTooManyRequests {
		t.Fatalf("unknown account over limit: status %d, want 429", got)
	}
}

// Failed Basic passwords are also limited per client IP. One IP's failures
// do not block another IP, and successful password or PAT auth is never
// counted.
func TestGitBasicPasswordIPLimit(t *testing.T) {
	env := newPasswordEnv(t)
	pat := env.setupAliceRepo()
	const attacker, other = "203.0.113.66", "198.51.100.77"

	// Some failures for alice from the attacker IP, below the account
	// limit, do not stop alice from another IP.
	for i := 0; i < 5; i++ {
		if got := env.gitAuth(attacker, "alice/secret", "alice", "wrong"); got != http.StatusUnauthorized {
			t.Fatalf("failure %d: status %d, want 401", i, got)
		}
	}
	if got := env.gitAuth(other, "alice/secret", "alice", "alice-password"); got != http.StatusOK {
		t.Fatalf("alice from other IP: status %d, want 200", got)
	}

	// The attacker IP spreads failures over many accounts to stay under
	// each account's limit. The per-IP limit (30) stops it.
	for i := 0; i < 25; i++ {
		if got := env.gitAuth(attacker, "alice/secret", fmt.Sprintf("victim%d", i), "guess"); got != http.StatusUnauthorized {
			t.Fatalf("spray %d: status %d, want 401", i, got)
		}
	}
	before := env.checks.Load()
	if got := env.gitAuth(attacker, "alice/secret", "alice", "alice-password"); got != http.StatusTooManyRequests {
		t.Fatalf("attacker IP over limit: status %d, want 429", got)
	}
	if got := env.checks.Load() - before; got != 0 {
		t.Fatalf("refused attempt ran %d password checks, want 0", got)
	}

	// Other IPs and PATs from the limited IP are unaffected.
	if got := env.gitAuth(other, "alice/secret", "alice", "alice-password"); got != http.StatusOK {
		t.Fatalf("alice from other IP after spray: status %d, want 200", got)
	}
	if got := env.gitAuth(attacker, "alice/secret", "alice", pat); got != http.StatusOK {
		t.Fatalf("PAT from limited IP: status %d, want 200", got)
	}

	// Successful password auth is never counted, per IP or per account.
	for i := 0; i < 31; i++ {
		if got := env.gitAuth("192.0.2.9", "alice/secret", "alice", "alice-password"); got != http.StatusOK {
			t.Fatalf("success %d: status %d, want 200", i, got)
		}
	}
}

// POST /auth/password is limited per user, and shares the per-account
// failure limit with login and Git HTTP.
func TestChangePasswordLimits(t *testing.T) {
	t.Run("per user", func(t *testing.T) {
		env := newPasswordEnv(t)
		env.createUser("bob", "bob-password")
		bob := env.clientAt("198.51.100.5")
		bob.login("bob", "bob-password")

		change := func(current string) int {
			resp, _ := bob.do(http.MethodPost, "/api/v1/auth/password", map[string]string{
				"current_password": current, "new_password": "new-bob-password",
			}, nil)
			return resp.StatusCode
		}
		for i := 0; i < 10; i++ {
			if got := change("wrong"); got != http.StatusBadRequest {
				t.Fatalf("attempt %d: status %d, want 400", i, got)
			}
		}
		before := env.checks.Load()
		if got := change("bob-password"); got != http.StatusTooManyRequests {
			t.Fatalf("over limit: status %d, want 429", got)
		}
		if got := env.checks.Load() - before; got != 0 {
			t.Fatalf("refused attempt ran %d password checks, want 0", got)
		}
	})

	t.Run("shares the account failure limit", func(t *testing.T) {
		env := newPasswordEnv(t)
		env.createUser("bob", "bob-password")
		bob := env.clientAt("198.51.100.5")
		bob.login("bob", "bob-password")

		attacker := env.clientAt("203.0.113.5")
		for i := 0; i < 20; i++ {
			resp, _ := attacker.do(http.MethodPost, "/api/v1/auth/login", map[string]string{
				"identifier": "bob", "password": "wrong",
			}, nil)
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("login failure %d: status %d, want 401", i, resp.StatusCode)
			}
		}
		before := env.checks.Load()
		resp, data := bob.do(http.MethodPost, "/api/v1/auth/password", map[string]string{
			"current_password": "bob-password", "new_password": "new-bob-password",
		}, nil)
		if resp.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("change password over account limit: %d %s, want 429", resp.StatusCode, data)
		}
		if got := env.checks.Load() - before; got != 0 {
			t.Fatalf("refused attempt ran %d password checks, want 0", got)
		}
	})
}
