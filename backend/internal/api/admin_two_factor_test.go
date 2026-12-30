package api_test

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"gitly/internal/config"
)

const adminPass = "AdminPass123!"

func expectErrorCode(t *testing.T, step string, resp *http.Response, data []byte, status int, code string) {
	t.Helper()
	expectCode(t, step, resp, data, status)
	if got := decodeMap(t, data)["code"]; got != code {
		t.Fatalf("%s: error code %v, want %q: %s", step, got, code, data)
	}
}

func (c *apiClient) sessionCookie() string {
	c.t.Helper()
	u, err := url.Parse(c.base)
	if err != nil {
		c.t.Fatal(err)
	}
	for _, ck := range c.client.Jar.Cookies(u) {
		if ck.Name == "gitly_session" {
			return ck.Value
		}
	}
	c.t.Fatal("no session cookie")
	return ""
}

// adminMutations are the four routes that change users.
func adminMutations(victimID int64) []struct {
	method, path string
	body         any
} {
	p := fmt.Sprintf("/api/v1/admin/users/%d", victimID)
	return []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/v1/admin/users", map[string]any{"username": "evil", "email": "evil@example.com", "role": "admin"}},
		{http.MethodPatch, p, map[string]any{"role": "admin", "is_active": false}},
		{http.MethodPost, p + "/reset", nil},
		{http.MethodPost, p + "/2fa/reset", nil},
	}
}

// Hostile: a stolen admin cookie alone must not change any user.
func TestAdminChangesNeedConfirmation(t *testing.T) {
	env := newTestEnv(t)
	boss := env.createAdmin("boss", "boss@example.com", adminPass)
	vic, vicC := emailUser(t, env, "vic")
	c := env.newClient()
	c.signInAdmin("boss", adminPass)
	second := env.newClient()
	second.signInAdmin("boss", adminPass)
	env.mailbox.clear()

	refused := func(c *apiClient, step string) {
		t.Helper()
		for _, m := range adminMutations(vic.ID) {
			resp, data := c.do(m.method, m.path, m.body, nil)
			expectErrorCode(t, step+" "+m.path, resp, data, http.StatusForbidden, "confirmation_required")
			if msg := decodeMap(t, data)["error"]; msg != "confirm your identity to continue" {
				t.Fatalf("message %q", msg)
			}
		}
		// Refused before anything is read: unknown users look the same.
		resp, data := c.do(http.MethodPost, "/api/v1/admin/users/99999/reset", nil, nil)
		expectErrorCode(t, step+" unknown user", resp, data, http.StatusForbidden, "confirmation_required")
		u, err := env.store.GetUserByID(context.Background(), vic.ID, true)
		if err != nil || u.Role != "user" || !u.IsActive || !env.status(vic.ID).EmailEnabled || !signedIn(t, vicC) {
			t.Fatalf("%s: the victim changed: %+v %v", step, u, err)
		}
		if _, err := env.store.GetUserByUsername(context.Background(), "evil", false); err == nil {
			t.Fatalf("%s: a user was created", step)
		}
		if n := len(env.mailbox.all()); n != 0 {
			t.Fatalf("%s: %d emails sent", step, n)
		}
	}
	refused(c, "new login")
	resp, data := c.do(http.MethodGet, "/api/v1/admin/users", nil, nil)
	expectCode(t, "listing needs no confirmation", resp, data, http.StatusOK)

	oldCookie := c.sessionCookie()
	var expiresBefore string
	if err := env.store.DB().QueryRow(`SELECT MIN(expires_at) FROM sessions WHERE user_id = ?`, boss.ID).Scan(&expiresBefore); err != nil {
		t.Fatal(err)
	}
	resp, data = c.post(confirmPath, c.stepUpProof(adminPass))
	expectCode(t, "confirm", resp, data, http.StatusOK)
	until, err := time.Parse(time.RFC3339, decodeMap(t, data)["confirmed_until"].(string))
	if left := time.Until(until); err != nil || left < 9*time.Minute || left > 10*time.Minute+time.Second {
		t.Fatalf("confirmed_until %v (%v left) %v", until, left, err)
	}
	if !hasSessionCookie(resp) || c.sessionCookie() == oldCookie {
		t.Fatal("confirming did not rotate the cookie")
	}

	// A copy of the old cookie is dead. It is not a confirmed session.
	thief := env.newClient()
	thief.client.Jar = nil
	stolen := map[string]string{"Cookie": "gitly_session=" + oldCookie}
	resp, data = thief.do(http.MethodGet, "/api/v1/admin/users", nil, stolen)
	expectCode(t, "old cookie", resp, data, http.StatusUnauthorized)
	resp, data = thief.do(http.MethodPost, "/api/v1/admin/users", map[string]any{"username": "evil", "email": "evil@example.com"}, stolen)
	expectCode(t, "old cookie change", resp, data, http.StatusUnauthorized)
	// Neither is another session of the same admin.
	env.mailbox.clear()
	refused(second, "other session")

	resp, data = c.do(http.MethodPatch, fmt.Sprintf("/api/v1/admin/users/%d", vic.ID), map[string]any{"display_name": "Vic"}, nil)
	expectCode(t, "confirmed change", resp, data, http.StatusOK)

	if _, err := env.store.DB().Exec(`UPDATE sessions SET confirmed_until = ? WHERE confirmed_until IS NOT NULL`,
		time.Now().UTC().Add(-time.Second).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	refused(c, "after 10 minutes")
	// The session itself lives on, and no longer than before.
	resp, data = c.do(http.MethodGet, "/api/v1/admin/users", nil, nil)
	expectCode(t, "session after the confirmation ran out", resp, data, http.StatusOK)
	var expiresAfter string
	if err := env.store.DB().QueryRow(`SELECT MIN(expires_at) FROM sessions WHERE user_id = ?`, boss.ID).Scan(&expiresAfter); err != nil || expiresAfter != expiresBefore {
		t.Fatalf("expires_at %s, was %s (%v)", expiresAfter, expiresBefore, err)
	}
}

func TestAdminConfirmRefusals(t *testing.T) {
	waitForFreshStep(t)
	env := newTwoFactorEnv(t, true)
	boss := env.createAdmin("boss", "boss@example.com", adminPass)
	_, vicC := emailUser(t, env, "vic")
	c := env.newClient()
	c.signInAdmin("boss", adminPass)
	pat := env.newClient()
	pat.bearer = c.gitToken()

	good := c.stepUpProof(adminPass)
	with := func(key string, val any) map[string]any {
		m := map[string]any{}
		for k, v := range good {
			m[k] = v
		}
		m[key] = val
		return m
	}
	for _, tc := range []struct {
		name   string
		client *apiClient
		body   any
		want   int
	}{
		{"anonymous", env.newClient(), good, http.StatusUnauthorized},
		{"not an admin", vicC, good, http.StatusForbidden},
		{"PAT", pat, good, http.StatusForbidden},
		{"wrong password", c, with("password", "wrong"), http.StatusUnauthorized},
		{"password only", c, map[string]string{"password": adminPass}, http.StatusGone},
		{"no code", c, with("code", ""), http.StatusBadRequest},
		{"wrong code", c, with("code", wrongEmailCode(good["code"].(string))), http.StatusBadRequest},
		{"unknown challenge", c, with("challenge", "glc_nope"), http.StatusGone},
	} {
		resp, data := tc.client.post(confirmPath, tc.body)
		expectCode(t, tc.name, resp, data, tc.want)
		if hasSessionCookie(resp) {
			t.Fatalf("%s: got a new cookie", tc.name)
		}
	}
	var confirmed int
	if err := env.store.DB().QueryRow(`SELECT COUNT(*) FROM sessions WHERE confirmed_until IS NOT NULL`).Scan(&confirmed); err != nil || confirmed != 0 {
		t.Fatalf("%d sessions confirmed by refused requests (%v)", confirmed, err)
	}
	resp, data := c.post(confirmPath, good)
	expectCode(t, "right proof", resp, data, http.StatusOK)
	resp, data = c.post(confirmPath, good)
	expectCode(t, "same proof again", resp, data, http.StatusGone)

	// With TOTP on, the app is the proof.
	resp, data = c.post(totpSetupPath, c.stepUpProof(adminPass))
	expectCode(t, "totp setup", resp, data, http.StatusOK)
	secret := decodeMap(t, data)["secret"].(string)
	resp, data = c.post(totpEnablePath, map[string]string{"code": totpCode(t, secret, -1)})
	expectCode(t, "totp enable", resp, data, http.StatusOK)
	// Changing two-factor starts a new session, which is unconfirmed.
	resp, data = c.do(http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/reset", boss.ID), nil, nil)
	expectErrorCode(t, "after a two-factor change", resp, data, http.StatusForbidden, "confirmation_required")
	resp, data = c.post(confirmPath, map[string]string{"password": adminPass, "code": wrongTOTPCode(t, secret)})
	expectCode(t, "wrong TOTP code", resp, data, http.StatusBadRequest)
	resp, data = c.post(confirmPath, map[string]string{"password": adminPass, "code": totpCode(t, secret, 0)})
	expectCode(t, "TOTP code", resp, data, http.StatusOK)
	resp, data = c.post(confirmPath, map[string]string{"password": adminPass, "code": totpCode(t, secret, 0)})
	expectCode(t, "replayed TOTP code", resp, data, http.StatusBadRequest)
}

// No admin gets a session from the password alone, however the account
// became an admin.
func TestAdminAlwaysNeedsSecondFactor(t *testing.T) {
	env := newTestEnv(t)
	// The CLI and the bootstrap create admins through the same store call.
	env.createAdmin("boss", "boss@example.com", adminPass)
	vic := env.createUser("vic", "vic@example.com", testPassword)
	vicC := env.newClient()
	vicC.login("vic", testPassword)

	thief := env.newClient()
	ch := startLogin(t, thief, "boss", adminPass)
	if methodsOf(ch) != "email" || ch["email_sent"] != true || signedIn(t, thief) {
		t.Fatalf("admin login: %v", ch)
	}
	c := env.newClient()
	c.loginAdmin("boss", adminPass)
	resp, data := c.do(http.MethodGet, "/api/v1/user/2fa", nil, nil)
	expectCode(t, "status", resp, data, http.StatusOK)
	if st := decodeMap(t, data); st["email_enabled"] != true || st["required"] != true || st["setup_required"] != false || st["totp_enabled"] != false {
		t.Fatalf("admin status: %s", data)
	}

	// Promotion ends the sessions vic made with a password alone.
	resp, data = vicC.do(http.MethodGet, "/api/v1/user/2fa", nil, nil)
	expectCode(t, "user status", resp, data, http.StatusOK)
	if st := decodeMap(t, data); st["required"] != false || st["email_enabled"] != false || st["setup_required"] != false {
		t.Fatalf("user status: %s", data)
	}
	resp, data = c.do(http.MethodPatch, fmt.Sprintf("/api/v1/admin/users/%d", vic.ID), map[string]any{"role": "admin"}, nil)
	expectCode(t, "promote", resp, data, http.StatusOK)
	if signedIn(t, vicC) {
		t.Fatal("a promoted user kept a session made without a second factor")
	}
	startLogin(t, env.newClient(), "vic", testPassword)

	// An invited admin chooses a password and still needs the emailed code.
	resp, data = c.do(http.MethodPost, "/api/v1/admin/users", map[string]any{"username": "ada", "email": "ada@example.com", "role": "admin"}, nil)
	expectCode(t, "invite admin", resp, data, http.StatusCreated)
	ada := env.newClient()
	resp, data = ada.completeSetup(ada.claimLink(env.linkToken("ada@example.com")), testPassword)
	expectCode(t, "setup", resp, data, http.StatusOK)
	reply := decodeMap(t, data)
	if hasSessionCookie(resp) || reply["two_factor_required"] != true || methodsOf(reply) != "email" || reply["email_sent"] != true {
		t.Fatalf("invited admin setup: %s", data)
	}
	resp, data = verify(ada, reply["challenge"], "email", env.mailbox.takeCode(t, "ada@example.com"))
	expectCode(t, "verify", resp, data, http.StatusOK)
	if !signedIn(t, ada) {
		t.Fatal("no session after the code")
	}

	// A password reset of an admin works the same way.
	bossC, resp, data := forgotAndSetup(t, env, "boss", "boss@example.com", "NewAdminPass1!", "")
	expectCode(t, "reset", resp, data, http.StatusOK)
	reply = decodeMap(t, data)
	if hasSessionCookie(resp) || reply["two_factor_required"] != true || methodsOf(reply) != "email" {
		t.Fatalf("admin reset: %s", data)
	}
	expectLoginRefused(t, env, "boss", adminPass)
	resp, data = verify(bossC, reply["challenge"], "email", env.mailbox.takeCode(t, "boss@example.com"))
	expectCode(t, "verify reset", resp, data, http.StatusOK)
}

func TestAdminCannotRemoveLastMethod(t *testing.T) {
	waitForFreshStep(t)
	env := newTwoFactorEnv(t, true)
	boss := env.createAdmin("boss", "boss@example.com", adminPass)
	c := env.newClient()
	c.signInAdmin("boss", adminPass)
	const want = "admins need two-factor sign-in, so the last method cannot be turned off"

	resp, data := c.post(emailSetupPath, map[string]string{"password": adminPass})
	expectCode(t, "email codes are already on", resp, data, http.StatusConflict)
	proof := c.stepUpProof(adminPass)
	resp, data = c.post(emailDisablePath, proof)
	expectStatus(t, "email disable without TOTP", resp, data, http.StatusConflict, want)
	// The refusal used up no code.
	resp, data = c.post(totpSetupPath, proof)
	expectCode(t, "totp setup", resp, data, http.StatusOK)
	secret := decodeMap(t, data)["secret"].(string)
	resp, data = c.post(totpEnablePath, map[string]string{"code": totpCode(t, secret, -1)})
	expectCode(t, "totp enable", resp, data, http.StatusOK)

	// With the address unusable, TOTP is the last method.
	setEmail := func(addr string) {
		t.Helper()
		if _, err := env.store.DB().Exec(`UPDATE users SET email = ? WHERE id = ?`, addr, boss.ID); err != nil {
			t.Fatal(err)
		}
	}
	setEmail("boss@gitly.local")
	resp, data = c.post(totpDisablePath, map[string]string{"password": adminPass, "code": totpCode(t, secret, 0)})
	expectStatus(t, "totp disable without email", resp, data, http.StatusConflict, want)
	if !env.status(boss.ID).TOTPEnabled {
		t.Fatal("TOTP was turned off")
	}
	setEmail("boss@example.com")
	resp, data = c.post(totpDisablePath, map[string]string{"password": adminPass, "code": totpCode(t, secret, 0)})
	expectCode(t, "totp disable with email, same code", resp, data, http.StatusOK)
	if ch := startLogin(t, env.newClient(), "boss", adminPass); methodsOf(ch) != "email" {
		t.Fatalf("methods after TOTP is off: %v", ch)
	}
}

// An admin who can use no method yet gets a session that can only set up
// TOTP.
func TestAdminSetupRequiredSessionIsLimited(t *testing.T) {
	waitForFreshStep(t)
	env := newTestEnvCfg(t, false, func(c *config.Config) { c.SecretKey = testSecretKey })
	boss := env.createAdmin("boss", "boss@example.com", adminPass)
	env.createUser("uma", "uma@example.com", testPassword)
	umaC := env.newClient()
	umaC.login("uma", testPassword)
	resp, data := umaC.post("/api/v1/repos", map[string]any{"name": "pub", "init_readme": true})
	expectCode(t, "create repo", resp, data, http.StatusCreated)

	c := env.newClient()
	c.login("boss", adminPass)
	pub, _ := generateSSHKeyPair(t)
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/v1/admin/users", nil},
		{http.MethodPost, "/api/v1/admin/users", map[string]any{"username": "evil", "email": "evil@example.com"}},
		{http.MethodPost, confirmPath, map[string]string{"password": adminPass}},
		{http.MethodPost, "/api/v1/repos", map[string]any{"name": "evil"}},
		{http.MethodGet, "/api/v1/repos/uma/pub", nil},
		{http.MethodPost, "/api/v1/user/tokens", map[string]any{"name": "evil", "scopes": []string{"repo:write"}}},
		{http.MethodGet, "/api/v1/user/tokens", nil},
		{http.MethodPost, "/api/v1/user/ssh-keys", map[string]any{"title": "evil", "public_key": pub}},
		{http.MethodPost, "/api/v1/auth/password", map[string]string{"current_password": adminPass, "new_password": "EvilPass123!"}},
		{http.MethodPatch, "/api/v1/user/profile", map[string]any{"display_name": "evil"}},
		{http.MethodGet, "/api/v1/user/dashboard", nil},
		{http.MethodGet, "/api/v1/users/uma", nil},
		{http.MethodPost, emailSetupPath, map[string]string{"password": adminPass}},
		{http.MethodPost, stepUpPath, map[string]string{"password": adminPass}},
		// Hostile: other spellings of allowed paths, and unknown routes.
		{http.MethodPost, "/api/v1/user/2fa", nil},
		{http.MethodGet, "/api/v1/nope", nil},
		{http.MethodGet, "/api/v1/auth/me/../../admin/users", nil},
		{http.MethodGet, "/api/v1/avatars/x/../../admin/users", nil},
	} {
		resp, data := c.do(tc.method, tc.path, tc.body, nil)
		expectErrorCode(t, tc.method+" "+tc.path, resp, data, http.StatusForbidden, "two_factor_setup_required")
	}
	if toks, err := env.store.ListPATs(context.Background(), boss.ID); err != nil || len(toks) != 0 {
		t.Fatalf("tokens made by a limited session: %v %v", toks, err)
	}

	resp, data = c.do(http.MethodGet, "/api/v1/auth/me", nil, nil)
	expectCode(t, "me", resp, data, http.StatusOK)
	if decodeMap(t, data)["two_factor_setup_required"] != true {
		t.Fatalf("me: %s", data)
	}
	resp, data = c.do(http.MethodGet, "/api/v1/user/2fa", nil, nil)
	expectCode(t, "status", resp, data, http.StatusOK)
	if st := decodeMap(t, data); st["setup_required"] != true || st["required"] != true || st["email_enabled"] != false {
		t.Fatalf("status: %s", data)
	}
	// Others do not see it, on themselves or on the admin.
	for _, path := range []string{"/api/v1/auth/me", "/api/v1/users/boss"} {
		_, data = umaC.do(http.MethodGet, path, nil, nil)
		if strings.Contains(string(data), "two_factor_setup_required") {
			t.Fatalf("%s leaks the setup state: %s", path, data)
		}
	}
	// The session is short-lived, so it cannot outlive the setup.
	var expires string
	if err := env.store.DB().QueryRow(`SELECT expires_at FROM sessions WHERE user_id = ?`, boss.ID).Scan(&expires); err != nil {
		t.Fatal(err)
	}
	if at, err := time.Parse(time.RFC3339, expires); err != nil || time.Until(at) > time.Hour {
		t.Fatalf("limited session expires at %s", expires)
	}

	enableTOTP(t, c, adminPass)
	resp, data = c.do(http.MethodGet, "/api/v1/admin/users", nil, nil)
	expectCode(t, "after TOTP setup", resp, data, http.StatusOK)
	_, data = c.do(http.MethodGet, "/api/v1/auth/me", nil, nil)
	if strings.Contains(string(data), "two_factor_setup_required") {
		t.Fatalf("me after setup: %s", data)
	}
	startLogin(t, env.newClient(), "boss", adminPass)

	// Logging out works from a limited session too.
	env.createAdmin("ada", "ada@example.com", adminPass)
	ada := env.newClient()
	ada.login("ada", adminPass)
	resp, data = ada.post("/api/v1/auth/logout", nil)
	expectCode(t, "logout", resp, data, http.StatusOK)
	if signedIn(t, ada) {
		t.Fatal("still signed in")
	}
}

// Git over HTTP never takes an admin's password. Tokens keep working, also
// for an admin who has not set up a method yet.
func TestGitHTTPRefusesAdminPassword(t *testing.T) {
	for name, mailOn := range map[string]bool{"email codes": true, "setup required": false} {
		t.Run(name, func(t *testing.T) {
			env := newTestEnvWithMail(t, mailOn)
			boss := env.createUser("boss", "boss@example.com", adminPass)
			c := env.newClient()
			c.login("boss", adminPass)
			resp, data := c.post("/api/v1/repos", map[string]any{"name": "app", "is_private": true, "init_readme": true})
			expectCode(t, "create repo", resp, data, http.StatusCreated)
			token := c.gitToken()
			status := func(secret string) int {
				req, _ := http.NewRequest(http.MethodGet, env.srv.URL+"/boss/app.git/info/refs?service=git-upload-pack", nil)
				req.SetBasicAuth("boss", secret)
				r, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				_ = r.Body.Close()
				return r.StatusCode
			}
			if got := status(adminPass); got != http.StatusOK {
				t.Fatalf("password of a normal user: %d, want 200", got)
			}
			role := "admin"
			if _, err := env.store.UpdateUserAdmin(context.Background(), boss.ID, &role, nil, nil); err != nil {
				t.Fatal(err)
			}
			if got := status(adminPass); got != http.StatusUnauthorized {
				t.Fatalf("admin password: %d, want 401", got)
			}
			if got := status(token); got != http.StatusOK {
				t.Fatalf("admin token: %d, want 200", got)
			}
			pat := env.newClient()
			pat.bearer = token
			resp, data = pat.do(http.MethodGet, "/api/v1/repos/boss/app", nil, nil)
			expectCode(t, "admin token on the API", resp, data, http.StatusOK)
		})
	}
}
