package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"gitly/internal/auth"
)

func TestAdminUserListPendingSetup(t *testing.T) {
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	hash, err := auth.HashPassword("UserPass123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateUser(context.Background(), "carol", "carol@example.com", "Carol", &hash, "user", false); err != nil {
		t.Fatal(err)
	}

	admin := env.newClient()
	admin.loginAdmin("boss", "AdminPass123!")
	resp, data := admin.do(http.MethodPost, "/api/v1/admin/users", map[string]any{
		"username": "dave", "email": "dave@example.com",
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("invite: %d %s", resp.StatusCode, data)
	}
	if !strings.Contains(string(data), `"pending_setup":true`) {
		t.Fatalf("create response should show pending_setup: %s", data)
	}

	resp, data = admin.do(http.MethodGet, "/api/v1/admin/users", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list: %d %s", resp.StatusCode, data)
	}
	if strings.Contains(string(data), "must_change_password") {
		t.Fatalf("must_change_password must not be in JSON: %s", data)
	}
	if strings.Contains(string(data), "password_hash") || strings.Contains(string(data), "argon2") {
		t.Fatalf("hash leaked: %s", data)
	}
	users, _ := decodeMap(t, data)["users"].([]any)
	got := map[string]any{}
	for _, u := range users {
		m := u.(map[string]any)
		got[m["username"].(string)] = m["pending_setup"]
	}
	if got["dave"] != true {
		t.Fatalf("dave should be pending: %v", got)
	}
	if got["carol"] == true || got["boss"] == true {
		t.Fatalf("users with passwords must not be pending: %v", got)
	}

	// A non-admin never sees the field, on themselves or on others.
	carol := env.newClient()
	carol.login("carol", "UserPass123!")
	for _, p := range []string{"/api/v1/auth/me", "/api/v1/users/dave", "/api/v1/users/boss"} {
		_, data = carol.do(http.MethodGet, p, nil, nil)
		if strings.Contains(string(data), "pending_setup") || strings.Contains(string(data), "must_change_password") {
			t.Fatalf("%s leaked private field: %s", p, data)
		}
	}
}
