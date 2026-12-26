package api_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"
)

// TestCredentialManagementNeedsSession checks that a personal access token
// cannot create or delete tokens or SSH keys, even with repo:write. A leaked
// or expiring token must not be able to mint a token with no expiry, add an
// SSH key, or remove the user's other credentials. A cookie session still can.
func TestCredentialManagementNeedsSession(t *testing.T) {
	env := newTestEnv(t)
	kim := env.createUser("kim", "kim@example.com", "Password123!")
	sess := env.newClient()
	sess.login("kim", "Password123!")
	ctx := context.Background()

	createToken := func(c *apiClient, name string) (*http.Response, []byte) {
		return c.do(http.MethodPost, "/api/v1/user/tokens", map[string]any{
			"name": name, "scopes": []string{"repo:read", "repo:write"},
		}, nil)
	}
	createKey := func(c *apiClient, title string) (*http.Response, []byte) {
		pub, _ := generateSSHKeyPair(t)
		return c.do(http.MethodPost, "/api/v1/user/ssh-keys", map[string]any{
			"title": title, "public_key": pub,
		}, nil)
	}
	countTokens := func() int {
		toks, err := env.store.ListPATs(ctx, kim.ID)
		if err != nil {
			t.Fatalf("ListPATs: %v", err)
		}
		return len(toks)
	}
	countKeys := func() int {
		keys, err := env.store.ListSSHKeys(ctx, kim.ID)
		if err != nil {
			t.Fatalf("ListSSHKeys: %v", err)
		}
		return len(keys)
	}
	idOf := func(data []byte, field string) int64 {
		obj, ok := decodeMap(t, data)[field].(map[string]any)
		if !ok {
			t.Fatalf("response has no %q object: %s", field, data)
		}
		return int64(obj["id"].(float64))
	}

	// Set up with the session: a write-scoped PAT, a second token, and a key.
	resp, data := createToken(sess, "ci")
	expectCode(t, "session create PAT", resp, data, http.StatusCreated)
	pat := decodeMap(t, data)["plaintext_token"].(string)
	resp, data = createToken(sess, "other")
	expectCode(t, "session create other token", resp, data, http.StatusCreated)
	otherTokenID := idOf(data, "token")
	resp, data = createKey(sess, "laptop")
	expectCode(t, "session create key", resp, data, http.StatusCreated)
	keyID := idOf(data, "key")

	patC := env.newClient()
	patC.bearer = pat
	// A bad cookie next to the Bearer header must not turn the PAT into a
	// session.
	bogus := env.newClient()
	bogus.bearer = pat
	bogusCookie := map[string]string{"Cookie": "gitly_session=gls_bogus"}

	// The PAT itself still works for reads.
	resp, data = patC.do(http.MethodGet, "/api/v1/user/tokens", nil, nil)
	expectCode(t, "PAT list tokens", resp, data, http.StatusOK)

	tokensBefore, keysBefore := countTokens(), countKeys()
	for _, c := range []struct {
		name    string
		client  *apiClient
		headers map[string]string
		strict  bool
	}{
		{"PAT", patC, nil, true},
		{"PAT with bogus cookie", bogus, bogusCookie, false},
	} {
		expectRefused := func(step string, resp *http.Response, data []byte) {
			t.Helper()
			if resp.StatusCode == http.StatusForbidden {
				return
			}
			if !c.strict && resp.StatusCode == http.StatusUnauthorized {
				return
			}
			t.Fatalf("%s: got %d, want 403: %s", step, resp.StatusCode, data)
		}
		resp, data = c.client.do(http.MethodPost, "/api/v1/user/tokens", map[string]any{
			"name": "forever", "scopes": []string{"repo:write"},
		}, c.headers)
		expectRefused(c.name+" create token", resp, data)
		pub, _ := generateSSHKeyPair(t)
		resp, data = c.client.do(http.MethodPost, "/api/v1/user/ssh-keys", map[string]any{
			"title": "backdoor", "public_key": pub,
		}, c.headers)
		expectRefused(c.name+" create key", resp, data)
		resp, data = c.client.do(http.MethodDelete, fmt.Sprintf("/api/v1/user/tokens/%d", otherTokenID), nil, c.headers)
		expectRefused(c.name+" delete token", resp, data)
		resp, data = c.client.do(http.MethodDelete, fmt.Sprintf("/api/v1/user/ssh-keys/%d", keyID), nil, c.headers)
		expectRefused(c.name+" delete key", resp, data)
	}
	if got := countTokens(); got != tokensBefore {
		t.Fatalf("PAT changed token count: %d -> %d", tokensBefore, got)
	}
	if got := countKeys(); got != keysBefore {
		t.Fatalf("PAT changed SSH key count: %d -> %d", keysBefore, got)
	}

	// The session can still do all four.
	resp, data = createToken(sess, "another")
	expectCode(t, "session create token", resp, data, http.StatusCreated)
	resp, data = createKey(sess, "desktop")
	expectCode(t, "session create second key", resp, data, http.StatusCreated)
	resp, data = sess.do(http.MethodDelete, fmt.Sprintf("/api/v1/user/tokens/%d", otherTokenID), nil, nil)
	expectCode(t, "session delete token", resp, data, http.StatusOK)
	resp, data = sess.do(http.MethodDelete, fmt.Sprintf("/api/v1/user/ssh-keys/%d", keyID), nil, nil)
	expectCode(t, "session delete key", resp, data, http.StatusOK)
	if got := countTokens(); got != tokensBefore {
		t.Fatalf("session token count: got %d, want %d", got, tokensBefore)
	}
	if got := countKeys(); got != keysBefore {
		t.Fatalf("session SSH key count: got %d, want %d", got, keysBefore)
	}
}
