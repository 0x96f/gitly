package api_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"
)

// Hostile: a login that matches no usable account must still run one
// Argon2id check, so its reply takes as long as a wrong password and its
// timing does not reveal which accounts exist. This covers an unknown login,
// a deactivated account, and an account still waiting for its first
// password, on both the REST login and Git HTTP Basic auth.
func TestLoginWithoutUsableAccountRunsOnePasswordCheck(t *testing.T) {
	env := newPasswordEnv(t)
	repoPath := "alice/secret"
	env.setupAliceRepo()

	env.createUser("ivan", "ivan-password")
	ivan, err := env.store.GetUserByIdentifier(context.Background(), "ivan")
	if err != nil {
		t.Fatalf("get ivan: %v", err)
	}
	inactive := false
	if _, err := env.store.UpdateUserAdmin(context.Background(), ivan.ID, nil, &inactive, nil); err != nil {
		t.Fatalf("deactivate ivan: %v", err)
	}
	if _, err := env.store.CreateUser(context.Background(), "petra", "petra@example.com", "Petra", nil, "user", false); err != nil {
		t.Fatalf("create pending user: %v", err)
	}

	cases := []struct{ name, login, password string }{
		{"unknown login", "nobody", "some-password"},
		{"deactivated account", "ivan", "ivan-password"},
		{"pending setup", "petra", "some-password"},
	}
	for i, tc := range cases {
		t.Run(tc.name+" REST", func(t *testing.T) {
			before := env.checks.Load()
			c := env.clientAt("198.51.100.1")
			resp, data := c.do(http.MethodPost, "/api/v1/auth/login", map[string]string{"identifier": tc.login, "password": tc.password}, nil)
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("login: expected 401, got %d %s", resp.StatusCode, data)
			}
			if got := env.checks.Load() - before; got != 1 {
				t.Fatalf("password checks: expected 1, got %d", got)
			}
		})
		t.Run(tc.name+" Git HTTP", func(t *testing.T) {
			before := env.checks.Load()
			ip := fmt.Sprintf("203.0.113.%d", i+1)
			if code := env.gitAuth(ip, repoPath, tc.login, tc.password); code != http.StatusUnauthorized {
				t.Fatalf("git auth: expected 401, got %d", code)
			}
			if got := env.checks.Load() - before; got != 1 {
				t.Fatalf("password checks: expected 1, got %d", got)
			}
		})
	}
}
