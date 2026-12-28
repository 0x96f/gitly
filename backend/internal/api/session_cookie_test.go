package api_test

import (
	"net/http"
	"testing"

	"gitly/internal/config"
)

// newSecureCookieEnv starts a server with Secure cookies on. The test server
// speaks plain http, so clients here have no cookie jar (a jar would not send
// a Secure cookie over http). Tests pass the Cookie header by hand instead.
func newSecureCookieEnv(t *testing.T) *testEnv {
	t.Helper()
	return newTestEnvCfg(t, false, func(c *config.Config) { c.SecureCookies = true })
}

func (e *testEnv) newJarlessClient() *apiClient {
	e.t.Helper()
	c := e.newClient()
	c.client = &http.Client{}
	return c
}

// findCookie returns the Set-Cookie entry named name, or nil.
func findCookie(resp *http.Response, name string) *http.Cookie {
	for _, c := range resp.Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// secureLogin signs in and returns the session token from the
// __Host-gitly_session cookie. It fails if the response sets any cookie under
// the plain gitly_session name.
func secureLogin(t *testing.T, c *apiClient, identifier, password string) string {
	t.Helper()
	resp, data := c.do(http.MethodPost, "/api/v1/auth/login", map[string]string{
		"identifier": identifier,
		"password":   password,
	}, nil)
	expectCode(t, "secure login", resp, data, http.StatusOK)
	if plain := findCookie(resp, "gitly_session"); plain != nil {
		t.Fatalf("secure login set the plain gitly_session cookie: %+v", plain)
	}
	ck := findCookie(resp, "__Host-gitly_session")
	if ck == nil || ck.Value == "" {
		t.Fatalf("secure login did not set __Host-gitly_session; cookies: %v", resp.Cookies())
	}
	return ck.Value
}

// meUsername returns the username from GET /auth/me, or "" for a guest.
func meUsername(t *testing.T, c *apiClient, headers map[string]string) string {
	t.Helper()
	resp, data := c.do(http.MethodGet, "/api/v1/auth/me", nil, headers)
	expectCode(t, "auth/me", resp, data, http.StatusOK)
	u, ok := decodeMap(t, data)["user"].(map[string]any)
	if !ok {
		return ""
	}
	name, _ := u["username"].(string)
	return name
}

// TestSecureSessionCookieUsesHostPrefix checks that with Secure cookies the
// session cookie is __Host-gitly_session with the attributes browsers require
// for that prefix, and that the cookie authenticates requests.
func TestSecureSessionCookieUsesHostPrefix(t *testing.T) {
	env := newSecureCookieEnv(t)
	env.createUser("kim", "kim@example.com", "Password123!")
	c := env.newJarlessClient()

	resp, data := c.do(http.MethodPost, "/api/v1/auth/login", map[string]string{
		"identifier": "kim",
		"password":   "Password123!",
	}, nil)
	expectCode(t, "login", resp, data, http.StatusOK)
	ck := findCookie(resp, "__Host-gitly_session")
	if ck == nil || ck.Value == "" {
		t.Fatalf("login did not set __Host-gitly_session; cookies: %v", resp.Cookies())
	}
	if !ck.Secure || !ck.HttpOnly || ck.Path != "/" || ck.Domain != "" || ck.MaxAge <= 0 {
		t.Fatalf("bad __Host- cookie attributes: %+v", ck)
	}
	if findCookie(resp, "gitly_session") != nil {
		t.Fatal("login also set the plain gitly_session cookie")
	}

	got := meUsername(t, c, map[string]string{"Cookie": "__Host-gitly_session=" + ck.Value})
	if got != "kim" {
		t.Fatalf("auth/me with __Host- cookie: got user %q, want kim", got)
	}
}

// TestSecureSessionIgnoresPlainCookieName is a hostile test. With Secure
// cookies, a valid session token under the plain gitly_session name must not
// sign the request in. A sibling subdomain can set that name (cookie
// tossing), but it cannot set a __Host- cookie.
func TestSecureSessionIgnoresPlainCookieName(t *testing.T) {
	env := newSecureCookieEnv(t)
	env.createUser("kim", "kim@example.com", "Password123!")
	c := env.newJarlessClient()
	token := secureLogin(t, c, "kim", "Password123!")

	plain := map[string]string{"Cookie": "gitly_session=" + token}
	if got := meUsername(t, c, plain); got != "" {
		t.Fatalf("plain gitly_session cookie signed in as %q in secure mode", got)
	}
	// A mutating request under the plain name must not be authenticated
	// either, even with a valid CSRF header.
	resp, data := c.do(http.MethodPost, "/api/v1/user/tokens", map[string]any{
		"name": "tossed", "scopes": []string{"repo:read"},
	}, plain)
	expectCode(t, "create token with plain cookie", resp, data, http.StatusUnauthorized)
}

// TestSecureSessionCookieDefeatsBearerCSRFBypass is a hostile test. Bearer-only
// requests skip the CSRF check, but a request that also carries the
// __Host-gitly_session cookie must still pass it.
func TestSecureSessionCookieDefeatsBearerCSRFBypass(t *testing.T) {
	env := newSecureCookieEnv(t)
	env.createUser("kim", "kim@example.com", "Password123!")
	c := env.newJarlessClient()
	token := secureLogin(t, c, "kim", "Password123!")
	session := map[string]string{"Cookie": "__Host-gitly_session=" + token}

	resp, data := c.do(http.MethodPost, "/api/v1/user/tokens", map[string]any{
		"name": "ci", "scopes": []string{"repo:read", "repo:write"},
	}, session)
	expectCode(t, "create PAT", resp, data, http.StatusCreated)
	pat, _ := decodeMap(t, data)["plaintext_token"].(string)
	if pat == "" {
		t.Fatalf("no plaintext_token: %s", data)
	}

	b := env.newJarlessClient()
	b.bearer = pat
	body := map[string]any{"display_name": "csrf probe"}

	// Control: Bearer only, no CSRF header, skips the CSRF check.
	resp, data = b.do(http.MethodPatch, "/api/v1/user/profile", body, map[string]string{"X-Gitly-CSRF": ""})
	expectCode(t, "Bearer-only without CSRF", resp, data, http.StatusOK)

	// Bearer plus the session cookie, no CSRF header: refused.
	resp, data = b.do(http.MethodPatch, "/api/v1/user/profile", body, map[string]string{
		"X-Gitly-CSRF": "",
		"Cookie":       "__Host-gitly_session=" + token,
	})
	expectCode(t, "Bearer + __Host- cookie without CSRF", resp, data, http.StatusForbidden)
	if msg := decodeMap(t, data)["error"]; msg != "CSRF validation failed" {
		t.Fatalf("got error %q, want CSRF validation failed", msg)
	}
}

// TestSecureLogoutClearsHostCookie checks that logout in secure mode deletes
// the session and expires the __Host-gitly_session cookie.
func TestSecureLogoutClearsHostCookie(t *testing.T) {
	env := newSecureCookieEnv(t)
	env.createUser("kim", "kim@example.com", "Password123!")
	c := env.newJarlessClient()
	token := secureLogin(t, c, "kim", "Password123!")
	session := map[string]string{"Cookie": "__Host-gitly_session=" + token}

	resp, data := c.do(http.MethodPost, "/api/v1/auth/logout", nil, session)
	expectCode(t, "logout", resp, data, http.StatusOK)
	ck := findCookie(resp, "__Host-gitly_session")
	if ck == nil {
		t.Fatalf("logout did not clear __Host-gitly_session; cookies: %v", resp.Cookies())
	}
	if ck.Value != "" || ck.MaxAge >= 0 || !ck.Secure || ck.Path != "/" || ck.Domain != "" {
		t.Fatalf("bad clearing cookie: %+v", ck)
	}
	if got := meUsername(t, c, session); got != "" {
		t.Fatalf("session still valid after logout: signed in as %q", got)
	}
}
