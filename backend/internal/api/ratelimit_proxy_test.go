package api_test

import (
	"net/http"
	"testing"

	"gitly/internal/auth"
	"gitly/internal/config"
)

// Two clients behind one trusted proxy share its RemoteAddr but have their
// own login buckets, so one client's failures do not lock out the other.
func TestLoginLimitIsPerClientBehindTrustedProxy(t *testing.T) {
	env := newTestEnvCfg(t, false, func(c *config.Config) {
		c.TrustedProxies = auth.DefaultTrustedProxies()
	})
	env.createAdmin("boss", "boss@example.com", "correct-horse")
	c := env.newClient()

	login := func(xff string, identifier string) int {
		resp, _ := c.do(http.MethodPost, "/api/v1/auth/login", map[string]string{
			"identifier": identifier,
			"password":   "wrong",
		}, map[string]string{"X-Forwarded-For": xff})
		return resp.StatusCode
	}

	// Client A uses up the per-IP login limit (30 per 5 minutes). Each try
	// uses a different unknown login, so the per-account limit is not hit.
	for i := 0; i < 30; i++ {
		if got := login("203.0.113.10", "nobody"+string(rune('a'+i%26))+string(rune('a'+i/26))); got != http.StatusUnauthorized {
			t.Fatalf("client A attempt %d: status %d, want 401", i, got)
		}
	}
	if got := login("203.0.113.10", "someone-else"); got != http.StatusTooManyRequests {
		t.Fatalf("client A over limit: status %d, want 429", got)
	}

	// Client B, behind the same proxy, is not blocked.
	if got := login("203.0.113.20", "another"); got != http.StatusUnauthorized {
		t.Fatalf("client B: status %d, want 401 (not 429)", got)
	}
	resp, data := c.do(http.MethodPost, "/api/v1/auth/login", map[string]string{
		"identifier": "boss", "password": "correct-horse",
	}, map[string]string{"X-Forwarded-For": "203.0.113.20"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("client B login: %d %s", resp.StatusCode, data)
	}

	// Hostile: client A cannot escape its bucket by prepending a fake
	// address, because the proxy appends the real one on the right.
	if got := login("198.51.100.99, 203.0.113.10", "x"); got != http.StatusTooManyRequests {
		t.Fatalf("client A with spoofed prefix: status %d, want 429", got)
	}
}

// Without trusted proxies, X-Forwarded-For is ignored, so a direct client
// cannot pick a new bucket per request.
func TestLoginLimitIgnoresForwardedForFromUntrustedPeer(t *testing.T) {
	env := newTestEnvCfg(t, false, func(c *config.Config) {
		c.TrustedProxies = auth.TrustedProxies{}
	})
	c := env.newClient()
	for i := 0; i < 30; i++ {
		resp, _ := c.do(http.MethodPost, "/api/v1/auth/login", map[string]string{
			"identifier": "ghost" + string(rune('a'+i%26)) + string(rune('a'+i/26)), "password": "wrong",
		}, map[string]string{"X-Forwarded-For": "203.0.113." + string(rune('0'+i%10))})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status %d, want 401", i, resp.StatusCode)
		}
	}
	resp, _ := c.do(http.MethodPost, "/api/v1/auth/login", map[string]string{
		"identifier": "ghost", "password": "wrong",
	}, map[string]string{"X-Forwarded-For": "198.51.100.1"})
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("spoofed XFF from untrusted peer: status %d, want 429", resp.StatusCode)
	}
}
