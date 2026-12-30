package api_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"
)

// adminPATToken creates a personal access token for the session client with
// the given scopes and returns its plaintext.
func adminPATToken(t *testing.T, sess *apiClient, name string, scopes ...string) string {
	t.Helper()
	resp, data := sess.do(http.MethodPost, "/api/v1/user/tokens", map[string]any{
		"name": name, "scopes": scopes,
	}, nil)
	expectCode(t, "create PAT "+name, resp, data, http.StatusCreated)
	return decodeMap(t, data)["plaintext_token"].(string)
}

// TestAdminRoutesRefusePAT checks that admin routes need a cookie session. A
// leaked admin token, even with repo:write, must not list users, create
// admins, change roles, reset accounts, or reset two-factor sign-in.
func TestAdminRoutesRefusePAT(t *testing.T) {
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	sess := env.newClient()
	sess.loginAdmin("boss", "AdminPass123!")
	victimID := createUserViaAdmin(t, sess, "vic", "vic@example.com", "Password123!", "user")
	ctx := context.Background()

	writePAT := env.newClient()
	writePAT.bearer = adminPATToken(t, sess, "rw", "repo:read", "repo:write")
	readPAT := env.newClient()
	readPAT.bearer = adminPATToken(t, sess, "ro", "repo:read")

	// The named cases from the finding.
	resp, data := writePAT.do(http.MethodPost, "/api/v1/admin/users", map[string]any{
		"username": "evil", "email": "evil@example.com", "role": "admin",
	}, nil)
	expectStatus(t, "repo:write PAT create admin", resp, data, http.StatusForbidden, "this action needs a browser session")
	if _, err := env.store.GetUserByUsername(ctx, "evil", false); err == nil {
		t.Fatal("repo:write PAT created a user")
	}
	resp, data = readPAT.do(http.MethodGet, "/api/v1/admin/users", nil, nil)
	expectStatus(t, "repo:read PAT list users", resp, data, http.StatusForbidden, "this action needs a browser session")

	routes := []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/v1/admin/users", nil},
		{http.MethodPost, "/api/v1/admin/users", map[string]any{"username": "evil2", "email": "evil2@example.com", "role": "admin"}},
		{http.MethodPatch, fmt.Sprintf("/api/v1/admin/users/%d", victimID), map[string]any{"role": "admin"}},
		{http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/reset", victimID), nil},
		{http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/2fa/reset", victimID), nil},
	}
	for _, rt := range routes {
		for _, c := range []struct {
			name   string
			client *apiClient
		}{{"repo:write PAT", writePAT}, {"repo:read PAT", readPAT}} {
			resp, data := c.client.do(rt.method, rt.path, rt.body, nil)
			expectCode(t, fmt.Sprintf("%s %s %s", c.name, rt.method, rt.path), resp, data, http.StatusForbidden)
		}
	}
	if u, err := env.store.GetUserByID(ctx, victimID, false); err != nil || u.Role != "user" {
		t.Fatalf("PAT changed the victim: %+v %v", u, err)
	}

	// A PAT also gets no admin-only private fields on a public profile.
	resp, data = writePAT.do(http.MethodGet, "/api/v1/users/vic", nil, nil)
	expectCode(t, "PAT get profile", resp, data, http.StatusOK)
	if email, ok := decodeMap(t, data)["user"].(map[string]any)["email"]; ok && email != "" {
		t.Fatalf("admin PAT sees another user's email on the profile: %v", email)
	}

	// The cookie session still works on every admin route.
	resp, data = sess.do(http.MethodGet, "/api/v1/users/vic", nil, nil)
	expectCode(t, "session get profile", resp, data, http.StatusOK)
	if email := decodeMap(t, data)["user"].(map[string]any)["email"]; email != "vic@example.com" {
		t.Fatalf("admin session profile email = %v, want vic@example.com", email)
	}
	resp, data = sess.do(http.MethodGet, "/api/v1/admin/users", nil, nil)
	expectCode(t, "session list users", resp, data, http.StatusOK)
	resp, data = sess.do(http.MethodPost, "/api/v1/admin/users", map[string]any{
		"username": "newbie", "email": "newbie@example.com",
	}, nil)
	expectCode(t, "session create user", resp, data, http.StatusCreated)
	resp, data = sess.do(http.MethodPatch, fmt.Sprintf("/api/v1/admin/users/%d", victimID), map[string]any{"display_name": "Victor"}, nil)
	expectCode(t, "session update user", resp, data, http.StatusOK)
	resp, data = sess.do(http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/reset", victimID), nil, nil)
	expectCode(t, "session reset user", resp, data, http.StatusOK)
	resp, data = sess.do(http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/2fa/reset", victimID), nil, nil)
	expectCode(t, "session reset 2fa", resp, data, http.StatusOK)
}
