package api_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"

	"gitly/internal/api"
	"gitly/internal/auth"
	"gitly/internal/config"
	"gitly/internal/store"
)

const testSecretKey = "test-secret-key-0123456789abcdef-xyz"

// newTwoFactorEnv builds a test server with mail on and, with withKey, a
// secret key so authenticator apps are available.
func newTwoFactorEnv(t *testing.T, withKey bool) *testEnv {
	t.Helper()
	return newTestEnvCfg(t, true, func(c *config.Config) {
		if withKey {
			c.SecretKey = testSecretKey
		}
	})
}

// createUser adds an active user with a password straight in the store.
func (e *testEnv) createUser(username, email, password string) *store.User {
	e.t.Helper()
	hash, err := auth.HashPassword(password)
	if err != nil {
		e.t.Fatalf("HashPassword: %v", err)
	}
	u, err := e.store.CreateUser(context.Background(), username, email, username, &hash, "user", false)
	if err != nil {
		e.t.Fatalf("CreateUser %s: %v", username, err)
	}
	return u
}

// waitForFreshStep waits out the end of a TOTP step, so codes made for steps
// -1, 0 and +1 stay inside the accepted window while a test runs.
func waitForFreshStep(t *testing.T) {
	t.Helper()
	if into := time.Now().Unix() % 30; into >= 24 {
		time.Sleep(time.Duration(31-into) * time.Second)
	}
}

// totpCode returns the code for the step offset steps from now.
func totpCode(t *testing.T, secret string, offset int) string {
	t.Helper()
	code, err := totp.GenerateCode(secret, time.Now().Add(time.Duration(offset)*30*time.Second))
	if err != nil {
		t.Fatalf("GenerateCode: %v", err)
	}
	return code
}

// wrongTOTPCode returns a six-digit code that is not valid for secret now.
func wrongTOTPCode(t *testing.T, secret string) string {
	t.Helper()
	for i := 0; i < 1000; i++ {
		c := fmt.Sprintf("%06d", (123456+i*7919)%1000000)
		if _, ok := auth.VerifyTOTP(secret, c, time.Now()); !ok {
			return c
		}
	}
	t.Fatal("no wrong code found")
	return ""
}

func hasSessionCookie(resp *http.Response) bool {
	for _, c := range resp.Cookies() {
		if c.Name == "gitly_session" && c.Value != "" && c.MaxAge >= 0 {
			return true
		}
	}
	return false
}

// enableTOTP turns on TOTP for the signed-in client. The confirming code is
// for step -1, so steps 0 and +1 are still free for sign-in.
func enableTOTP(t *testing.T, c *apiClient, password string) (secret string, recovery []string) {
	t.Helper()
	resp, data := c.do(http.MethodPost, "/api/v1/user/2fa/totp/setup", map[string]string{"password": password}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("totp setup: %d %s", resp.StatusCode, data)
	}
	m := decodeMap(t, data)
	secret, _ = m["secret"].(string)
	if secret == "" || !strings.HasPrefix(m["uri"].(string), "otpauth://totp/") || !strings.HasPrefix(m["qr_code"].(string), "data:image/png;base64,") {
		t.Fatalf("bad setup reply: %s", data)
	}
	resp, data = c.do(http.MethodPost, "/api/v1/user/2fa/totp/enable", map[string]string{"code": totpCode(t, secret, -1)}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("totp enable: %d %s", resp.StatusCode, data)
	}
	for _, v := range decodeMap(t, data)["recovery_codes"].([]any) {
		recovery = append(recovery, v.(string))
	}
	return secret, recovery
}

// startLogin posts a password and expects a two-factor challenge.
func startLogin(t *testing.T, c *apiClient, identifier, password string) map[string]any {
	t.Helper()
	resp, data := c.do(http.MethodPost, "/api/v1/auth/login", map[string]string{"identifier": identifier, "password": password}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login %s: %d %s", identifier, resp.StatusCode, data)
	}
	if hasSessionCookie(resp) {
		t.Fatalf("login with two-factor on must not set a session cookie")
	}
	m := decodeMap(t, data)
	if m["two_factor_required"] != true || !strings.HasPrefix(fmt.Sprint(m["challenge"]), "glc_") || m["user"] != nil {
		t.Fatalf("expected a challenge, got %s", data)
	}
	return m
}

func verify(c *apiClient, challenge any, method, code string) (*http.Response, []byte) {
	return c.do(http.MethodPost, "/api/v1/auth/2fa/verify", map[string]any{"challenge": challenge, "method": method, "code": code}, nil)
}

func expectCode(t *testing.T, step string, resp *http.Response, data []byte, want int) {
	t.Helper()
	if resp.StatusCode != want {
		t.Fatalf("%s: got %d, want %d: %s", step, resp.StatusCode, want, data)
	}
}

func methodsOf(m map[string]any) string {
	var out []string
	for _, v := range m["methods"].([]any) {
		out = append(out, v.(string))
	}
	return strings.Join(out, ",")
}

var emailCodeRe = regexp.MustCompile(`(?m)^\s*(\d{6})\s*$`)

// lastEmailCode returns the code in the newest two-factor email to addr.
func (e *testEnv) lastEmailCode(addr string) string {
	e.t.Helper()
	msgs := e.mailbox.to(addr)
	for i := len(msgs) - 1; i >= 0; i-- {
		if m := emailCodeRe.FindStringSubmatch(msgs[i].Text); m != nil {
			return m[1]
		}
	}
	e.t.Fatalf("no code emailed to %s", addr)
	return ""
}

func TestTwoFactorLoginWithoutTwoFactorUnchanged(t *testing.T) {
	env := newTwoFactorEnv(t, true)
	env.createUser("plain", "plain@example.com", "Password123!")
	c := env.newClient()
	resp, data := c.do(http.MethodPost, "/api/v1/auth/login", map[string]string{"identifier": "plain", "password": "Password123!"}, nil)
	expectCode(t, "login", resp, data, http.StatusOK)
	m := decodeMap(t, data)
	if m["two_factor_required"] != nil || m["user"] == nil || !hasSessionCookie(resp) {
		t.Fatalf("login without two-factor changed: %s", data)
	}
	resp, data = c.do(http.MethodGet, "/api/v1/user/2fa", nil, nil)
	expectCode(t, "status", resp, data, http.StatusOK)
	st := decodeMap(t, data)
	if st["totp_enabled"] != false || st["email_enabled"] != false || st["totp_available"] != true || st["email_available"] != true {
		t.Fatalf("unexpected status: %s", data)
	}
}

func TestTwoFactorTOTPEnrollAndLogin(t *testing.T) {
	waitForFreshStep(t)
	env := newTwoFactorEnv(t, true)
	env.createUser("alice", "alice@example.com", "Password123!")
	env.createUser("bob", "bob@example.com", "Password123!")

	alice := env.newClient()
	alice.login("alice", "Password123!")
	other := env.newClient()
	other.login("alice", "Password123!")

	// Setup with a wrong password fails.
	resp, data := alice.do(http.MethodPost, "/api/v1/user/2fa/totp/setup", map[string]string{"password": "nope"}, nil)
	expectCode(t, "setup wrong password", resp, data, http.StatusUnauthorized)

	// Enable with a wrong code fails and leaves TOTP off.
	resp, data = alice.do(http.MethodPost, "/api/v1/user/2fa/totp/setup", map[string]string{"password": "Password123!"}, nil)
	expectCode(t, "setup", resp, data, http.StatusOK)
	pending := decodeMap(t, data)["secret"].(string)
	resp, data = alice.do(http.MethodPost, "/api/v1/user/2fa/totp/enable", map[string]string{"code": wrongTOTPCode(t, pending)}, nil)
	expectCode(t, "enable wrong code", resp, data, http.StatusBadRequest)

	secret, recovery := enableTOTP(t, alice, "Password123!")
	if len(recovery) != 10 {
		t.Fatalf("want 10 recovery codes, got %d", len(recovery))
	}
	// Setting up again is refused.
	resp, data = alice.do(http.MethodPost, "/api/v1/user/2fa/totp/setup", map[string]string{"password": "Password123!"}, nil)
	expectCode(t, "setup twice", resp, data, http.StatusConflict)

	// The other session was signed out; this one got a fresh cookie.
	resp, data = other.do(http.MethodGet, "/api/v1/user/dashboard", nil, nil)
	expectCode(t, "other session", resp, data, http.StatusUnauthorized)
	resp, data = alice.do(http.MethodGet, "/api/v1/user/2fa", nil, nil)
	expectCode(t, "own session", resp, data, http.StatusOK)
	if st := decodeMap(t, data); st["totp_enabled"] != true || st["recovery_codes_left"] != float64(10) {
		t.Fatalf("status after enable: %s", data)
	}

	// Login now needs a second step.
	c := env.newClient()
	ch := startLogin(t, c, "alice", "Password123!")
	if methodsOf(ch) != "totp,recovery" {
		t.Fatalf("methods = %s", methodsOf(ch))
	}
	resp, data = c.do(http.MethodGet, "/api/v1/user/dashboard", nil, nil)
	expectCode(t, "dashboard before verify", resp, data, http.StatusUnauthorized)

	code := totpCode(t, secret, 0)
	resp, data = verify(c, ch["challenge"], "totp", code)
	expectCode(t, "verify", resp, data, http.StatusOK)
	if !hasSessionCookie(resp) || decodeMap(t, data)["user"] == nil {
		t.Fatalf("verify should sign in: %s", data)
	}
	resp, data = c.do(http.MethodGet, "/api/v1/user/dashboard", nil, nil)
	expectCode(t, "dashboard after verify", resp, data, http.StatusOK)

	// A consumed challenge is dead.
	resp, data = verify(env.newClient(), ch["challenge"], "totp", totpCode(t, secret, 1))
	expectCode(t, "reuse challenge", resp, data, http.StatusGone)

	// Hostile: the same code on a new challenge is a replay.
	c2 := env.newClient()
	ch2 := startLogin(t, c2, "alice", "Password123!")
	resp, data = verify(c2, ch2["challenge"], "totp", code)
	expectCode(t, "replayed code", resp, data, http.StatusUnauthorized)

	// Hostile: Bob's code does not unlock Alice's challenge.
	bob := env.newClient()
	bob.login("bob", "Password123!")
	bobSecret, _ := enableTOTP(t, bob, "Password123!")
	resp, data = verify(c2, ch2["challenge"], "totp", totpCode(t, bobSecret, 0))
	if code := totpCode(t, bobSecret, 0); code != totpCode(t, secret, 0) && code != totpCode(t, secret, 1) {
		expectCode(t, "other user's code", resp, data, http.StatusUnauthorized)
	}

	// Unknown or empty challenges are dead.
	resp, data = verify(c2, "glc_unknown", "totp", "123456")
	expectCode(t, "unknown challenge", resp, data, http.StatusGone)
	// A method the challenge does not offer is refused.
	resp, data = verify(c2, ch2["challenge"], "email", "123456")
	expectCode(t, "email not offered", resp, data, http.StatusBadRequest)
	resp, data = c2.do(http.MethodPost, "/api/v1/auth/2fa/email", map[string]any{"challenge": ch2["challenge"]}, nil)
	expectCode(t, "email resend not offered", resp, data, http.StatusBadRequest)
}

func TestTwoFactorChallengeAttemptsAndExpiry(t *testing.T) {
	waitForFreshStep(t)
	env := newTwoFactorEnv(t, true)
	env.createUser("carol", "carol@example.com", "Password123!")
	carol := env.newClient()
	carol.login("carol", "Password123!")
	secret, _ := enableTOTP(t, carol, "Password123!")

	// Five wrong codes burn the challenge; the right code then fails.
	c := env.newClient()
	ch := startLogin(t, c, "carol", "Password123!")
	wrong := wrongTOTPCode(t, secret)
	for i := 0; i < 5; i++ {
		resp, data := verify(c, ch["challenge"], "totp", wrong)
		expectCode(t, fmt.Sprintf("wrong code %d", i+1), resp, data, http.StatusUnauthorized)
	}
	resp, data := verify(c, ch["challenge"], "totp", totpCode(t, secret, 0))
	expectCode(t, "right code after 5 wrong", resp, data, http.StatusGone)

	// An expired challenge is dead even with the right code.
	ch = startLogin(t, c, "carol", "Password123!")
	if _, err := env.store.DB().Exec(`UPDATE two_factor_challenges SET expires_at = ? WHERE token_hash = ?`,
		time.Now().UTC().Add(-time.Minute).Format(time.RFC3339), auth.HashToken(ch["challenge"].(string))); err != nil {
		t.Fatalf("expire challenge: %v", err)
	}
	resp, data = verify(c, ch["challenge"], "totp", totpCode(t, secret, 0))
	expectCode(t, "expired challenge", resp, data, http.StatusGone)

	// The code was not used up, so a fresh challenge still works with it.
	ch = startLogin(t, c, "carol", "Password123!")
	resp, data = verify(c, ch["challenge"], "totp", totpCode(t, secret, 0))
	expectCode(t, "fresh challenge", resp, data, http.StatusOK)
}

func TestTwoFactorRecoveryCodes(t *testing.T) {
	waitForFreshStep(t)
	env := newTwoFactorEnv(t, true)
	env.createUser("dave", "dave@example.com", "Password123!")
	env.createUser("erin", "erin@example.com", "Password123!")
	dave := env.newClient()
	dave.login("dave", "Password123!")
	_, daveCodes := enableTOTP(t, dave, "Password123!")
	erin := env.newClient()
	erin.login("erin", "Password123!")
	_, erinCodes := enableTOTP(t, erin, "Password123!")

	c := env.newClient()
	ch := startLogin(t, c, "dave", "Password123!")
	// Hostile: another account's recovery code fails.
	resp, data := verify(c, ch["challenge"], "recovery", erinCodes[0])
	expectCode(t, "other account's code", resp, data, http.StatusUnauthorized)
	// Codes are accepted in upper case too.
	resp, data = verify(c, ch["challenge"], "recovery", strings.ToUpper(daveCodes[0]))
	expectCode(t, "recovery code", resp, data, http.StatusOK)

	// The same code works only once.
	c2 := env.newClient()
	ch = startLogin(t, c2, "dave", "Password123!")
	resp, data = verify(c2, ch["challenge"], "recovery", daveCodes[0])
	expectCode(t, "recovery code reuse", resp, data, http.StatusUnauthorized)

	resp, data = c.do(http.MethodGet, "/api/v1/user/2fa", nil, nil)
	expectCode(t, "status", resp, data, http.StatusOK)
	if decodeMap(t, data)["recovery_codes_left"] != float64(9) {
		t.Fatalf("want 9 codes left: %s", data)
	}

	// Regenerating needs the password and a code, and replaces all codes.
	resp, data = c.do(http.MethodPost, "/api/v1/user/2fa/recovery-codes", map[string]string{"password": "Password123!", "code": "nope-nope-nope-nope"}, nil)
	expectCode(t, "regenerate wrong code", resp, data, http.StatusBadRequest)
	resp, data = c.do(http.MethodPost, "/api/v1/user/2fa/recovery-codes", map[string]string{"password": "Password123!", "code": daveCodes[1]}, nil)
	expectCode(t, "regenerate", resp, data, http.StatusOK)
	if n := len(decodeMap(t, data)["recovery_codes"].([]any)); n != 10 {
		t.Fatalf("want 10 new codes, got %d", n)
	}
	ch = startLogin(t, c2, "dave", "Password123!")
	resp, data = verify(c2, ch["challenge"], "recovery", daveCodes[2])
	expectCode(t, "old code after regenerate", resp, data, http.StatusUnauthorized)
}

func TestTwoFactorEmailFlow(t *testing.T) {
	env := newTwoFactorEnv(t, true)
	env.createUser("fay", "fay@example.com", "Password123!")
	fay := env.newClient()
	fay.login("fay", "Password123!")

	// Enroll: a code goes to the inbox and must be entered back.
	resp, data := fay.do(http.MethodPost, "/api/v1/user/2fa/email/setup", map[string]string{"password": "wrong"}, nil)
	expectCode(t, "email setup wrong password", resp, data, http.StatusUnauthorized)
	resp, data = fay.do(http.MethodPost, "/api/v1/user/2fa/email/setup", map[string]string{"password": "Password123!"}, nil)
	expectCode(t, "email setup", resp, data, http.StatusOK)
	enroll := decodeMap(t, data)["challenge"]
	code := env.lastEmailCode("fay@example.com")
	// Hostile: an enroll challenge cannot sign anyone in.
	resp, data = verify(env.newClient(), enroll, "email", code)
	expectCode(t, "enroll challenge at verify", resp, data, http.StatusBadRequest)
	resp, data = fay.do(http.MethodPost, "/api/v1/user/2fa/email/enable", map[string]any{"challenge": enroll, "code": "000000x"}, nil)
	expectCode(t, "email enable wrong code", resp, data, http.StatusUnauthorized)
	resp, data = fay.do(http.MethodPost, "/api/v1/user/2fa/email/enable", map[string]any{"challenge": enroll, "code": code}, nil)
	expectCode(t, "email enable", resp, data, http.StatusOK)
	resp, data = fay.do(http.MethodPost, "/api/v1/user/2fa/email/setup", map[string]string{"password": "Password123!"}, nil)
	expectCode(t, "email setup twice", resp, data, http.StatusConflict)

	// Login sends a code right away when email is the only method.
	env.mailbox.clear()
	c1 := env.newClient()
	ch1 := startLogin(t, c1, "fay", "Password123!")
	if methodsOf(ch1) != "email" || ch1["email_sent"] != true {
		t.Fatalf("email-only challenge: %v", ch1)
	}
	code1 := env.lastEmailCode("fay@example.com")

	// Resend inside the cooldown is refused.
	resp, data = c1.do(http.MethodPost, "/api/v1/auth/2fa/email", map[string]any{"challenge": ch1["challenge"]}, nil)
	expectCode(t, "resend in cooldown", resp, data, http.StatusTooManyRequests)

	// Hostile: a code from one challenge does not work on another.
	c2 := env.newClient()
	ch2 := startLogin(t, c2, "fay", "Password123!")
	code2 := env.lastEmailCode("fay@example.com")
	if code1 != code2 {
		resp, data = verify(c2, ch2["challenge"], "email", code1)
		expectCode(t, "code from other challenge", resp, data, http.StatusUnauthorized)
	}
	resp, data = verify(c1, ch1["challenge"], "email", code1)
	expectCode(t, "verify email", resp, data, http.StatusOK)
	if !hasSessionCookie(resp) {
		t.Fatal("verify email should set a cookie")
	}

	// After the cooldown a resend works.
	if _, err := env.store.DB().Exec(`UPDATE two_factor_challenges SET email_sent_at = ? WHERE token_hash = ?`,
		time.Now().UTC().Add(-2*time.Minute).Format(time.RFC3339), auth.HashToken(ch2["challenge"].(string))); err != nil {
		t.Fatalf("age email: %v", err)
	}
	resp, data = c2.do(http.MethodPost, "/api/v1/auth/2fa/email", map[string]any{"challenge": ch2["challenge"]}, nil)
	expectCode(t, "resend after cooldown", resp, data, http.StatusOK)
	resp, data = verify(c2, ch2["challenge"], "email", env.lastEmailCode("fay@example.com"))
	expectCode(t, "verify resent code", resp, data, http.StatusOK)

	// Disable needs the password and an emailed code.
	resp, data = c2.do(http.MethodPost, "/api/v1/user/2fa/email/disable", map[string]string{"password": "wrong"}, nil)
	expectCode(t, "email disable wrong password", resp, data, http.StatusUnauthorized)
	resp, data = c2.do(http.MethodPost, "/api/v1/user/2fa/email/disable", map[string]string{"password": "Password123!"}, nil)
	expectCode(t, "email disable without a code", resp, data, http.StatusGone)
	resp, data = c2.do(http.MethodPost, "/api/v1/user/2fa/email/disable", c2.stepUpProof("Password123!"), nil)
	expectCode(t, "email disable", resp, data, http.StatusOK)
	env.newClient().login("fay", "Password123!")
}

func TestTwoFactorEmailEnrollChallengeBelongsToUser(t *testing.T) {
	env := newTwoFactorEnv(t, true)
	env.createUser("gus", "gus@example.com", "Password123!")
	env.createUser("hal", "hal@example.com", "Password123!")
	gus := env.newClient()
	gus.login("gus", "Password123!")
	hal := env.newClient()
	hal.login("hal", "Password123!")
	resp, data := gus.do(http.MethodPost, "/api/v1/user/2fa/email/setup", map[string]string{"password": "Password123!"}, nil)
	expectCode(t, "email setup", resp, data, http.StatusOK)
	enroll := decodeMap(t, data)["challenge"]
	// Hostile: Hal cannot finish Gus's enrollment.
	resp, data = hal.do(http.MethodPost, "/api/v1/user/2fa/email/enable", map[string]any{"challenge": enroll, "code": env.lastEmailCode("gus@example.com")}, nil)
	expectCode(t, "other user's enroll", resp, data, http.StatusGone)
}

func TestTwoFactorPasswordResetWithTOTP(t *testing.T) {
	waitForFreshStep(t)
	env := newTwoFactorEnv(t, true)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	ivy := env.createUser("ivy", "ivy@example.com", "Password123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")
	ivyC := env.newClient()
	ivyC.login("ivy", "Password123!")
	secret, recovery := enableTOTP(t, ivyC, "Password123!")
	// Email codes on too: the reset step must still not offer them.
	enableEmailTwoFactor(t, env, ivyC, "ivy@example.com", "Password123!", recovery[0])

	resp, data := boss.do(http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/reset", ivy.ID), nil, nil)
	expectCode(t, "admin reset link", resp, data, http.StatusOK)
	c := env.newClient()
	ticket := c.claimLink(env.linkToken("ivy@example.com"))
	resp, data = c.completeSetup(ticket, "NewPassword123!")
	expectCode(t, "complete setup", resp, data, http.StatusOK)
	if hasSessionCookie(resp) {
		t.Fatal("reset with TOTP on must not set a cookie")
	}
	ch := decodeMap(t, data)
	if ch["two_factor_required"] != true || methodsOf(ch) != "totp,recovery" {
		t.Fatalf("expected a reset challenge without email: %s", data)
	}
	resp, data = c.do(http.MethodPost, "/api/v1/auth/2fa/email", map[string]any{"challenge": ch["challenge"]}, nil)
	expectCode(t, "email on reset challenge", resp, data, http.StatusBadRequest)
	resp, data = verify(c, ch["challenge"], "email", "123456")
	expectCode(t, "email method on reset challenge", resp, data, http.StatusBadRequest)

	resp, data = verify(c, ch["challenge"], "totp", totpCode(t, secret, 0))
	expectCode(t, "verify reset", resp, data, http.StatusOK)
	if !hasSessionCookie(resp) {
		t.Fatal("verify should set a cookie")
	}
	// The new password is in place.
	startLogin(t, env.newClient(), "ivy", "NewPassword123!")
}

func TestTwoFactorPasswordResetEmailOnlySignsIn(t *testing.T) {
	env := newTwoFactorEnv(t, true)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	jo := env.createUser("jo", "jo@example.com", "Password123!")
	if err := env.store.SetEmailTwoFactor(context.Background(), jo.ID, true); err != nil {
		t.Fatal(err)
	}
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")
	resp, data := boss.do(http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/reset", jo.ID), nil, nil)
	expectCode(t, "admin reset link", resp, data, http.StatusOK)
	c := env.newClient()
	resp, data = c.completeSetup(c.claimLink(env.linkToken("jo@example.com")), "NewPassword123!")
	expectCode(t, "complete setup", resp, data, http.StatusOK)
	if !hasSessionCookie(resp) || decodeMap(t, data)["user"] == nil {
		t.Fatalf("email-only user should be signed in after reset: %s", data)
	}
}

func TestTwoFactorGitHTTPAndPATs(t *testing.T) {
	waitForFreshStep(t)
	env := newTwoFactorEnv(t, true)
	env.createUser("kim", "kim@example.com", "Password123!")
	kim := env.newClient()
	kim.login("kim", "Password123!")
	resp, data := kim.do(http.MethodPost, "/api/v1/repos", map[string]any{"name": "secret", "is_private": true, "init_readme": true}, nil)
	expectCode(t, "create repo", resp, data, http.StatusCreated)
	resp, data = kim.do(http.MethodPost, "/api/v1/user/tokens", map[string]any{"name": "ci", "scopes": []string{"repo:read", "repo:write"}}, nil)
	expectCode(t, "create PAT", resp, data, http.StatusCreated)
	pat := decodeMap(t, data)["plaintext_token"].(string)

	gitStatus := func(secret string) int {
		req, _ := http.NewRequest(http.MethodGet, env.srv.URL+"/kim/secret.git/info/refs?service=git-upload-pack", nil)
		req.SetBasicAuth("kim", secret)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("git request: %v", err)
		}
		_ = r.Body.Close()
		return r.StatusCode
	}
	if got := gitStatus("Password123!"); got != http.StatusOK {
		t.Fatalf("password before 2FA: %d", got)
	}
	enableTOTP(t, kim, "Password123!")
	if got := gitStatus("Password123!"); got != http.StatusUnauthorized {
		t.Fatalf("password with 2FA on: got %d, want 401", got)
	}
	if got := gitStatus(pat); got != http.StatusOK {
		t.Fatalf("PAT with 2FA on: got %d, want 200", got)
	}

	// Two-factor settings refuse PATs, even with write scope.
	patC := env.newClient()
	patC.bearer = pat
	resp, data = patC.do(http.MethodGet, "/api/v1/user/2fa", nil, nil)
	expectCode(t, "PAT status", resp, data, http.StatusForbidden)
	resp, data = patC.do(http.MethodPost, "/api/v1/user/2fa/totp/disable", map[string]string{"password": "Password123!", "code": "123456"}, nil)
	expectCode(t, "PAT disable", resp, data, http.StatusForbidden)
	resp, data = env.newClient().do(http.MethodGet, "/api/v1/user/2fa", nil, nil)
	expectCode(t, "anonymous status", resp, data, http.StatusUnauthorized)
}

func TestTwoFactorTOTPWithoutSecretKey(t *testing.T) {
	waitForFreshStep(t)
	env := newTwoFactorEnv(t, true)
	env.createUser("lou", "lou@example.com", "Password123!")
	lou := env.newClient()
	lou.login("lou", "Password123!")
	secret, recovery := enableTOTP(t, lou, "Password123!")

	// The same database served without the key.
	cfg := env.cfg
	cfg.SecretKey = ""
	noKey := api.NewServer(cfg, env.store, env.engine)
	ts := httptest.NewServer(noKey.Handler())
	t.Cleanup(ts.Close)
	c := env.newClient()
	c.base = ts.URL

	resp, data := c.do(http.MethodPost, "/api/v1/user/2fa/totp/setup", map[string]string{"password": "Password123!"}, nil)
	expectCode(t, "anonymous setup", resp, data, http.StatusUnauthorized)

	// Hostile: losing the key never skips the second step.
	ch := startLogin(t, c, "lou", "Password123!")
	resp, data = verify(c, ch["challenge"], "totp", totpCode(t, secret, 0))
	expectCode(t, "totp without key", resp, data, http.StatusServiceUnavailable)
	// Recovery codes need no key.
	resp, data = verify(c, ch["challenge"], "recovery", recovery[0])
	expectCode(t, "recovery without key", resp, data, http.StatusOK)

	resp, data = c.do(http.MethodGet, "/api/v1/user/2fa", nil, nil)
	expectCode(t, "status", resp, data, http.StatusOK)
	if decodeMap(t, data)["totp_available"] != false {
		t.Fatalf("totp_available should be false: %s", data)
	}
	resp, data = c.do(http.MethodPost, "/api/v1/user/2fa/totp/enable", map[string]string{"code": "123456"}, nil)
	expectCode(t, "enable without key", resp, data, http.StatusServiceUnavailable)

	// A fresh user cannot start setup.
	env.createUser("max", "max@example.com", "Password123!")
	m := env.newClient()
	m.base = ts.URL
	m.login("max", "Password123!")
	resp, data = m.do(http.MethodPost, "/api/v1/user/2fa/totp/setup", map[string]string{"password": "Password123!"}, nil)
	expectCode(t, "setup without key", resp, data, http.StatusServiceUnavailable)
}

func TestTwoFactorShortSecretKeyPanics(t *testing.T) {
	env := newTwoFactorEnv(t, false)
	cfg := env.cfg
	cfg.SecretKey = "too-short"
	defer func() {
		if recover() == nil {
			t.Fatal("NewServer should refuse a short secret key")
		}
	}()
	api.NewServer(cfg, env.store, env.engine)
}

func TestTwoFactorTOTPDisable(t *testing.T) {
	waitForFreshStep(t)
	env := newTwoFactorEnv(t, true)
	env.createUser("ned", "ned@example.com", "Password123!")
	ned := env.newClient()
	ned.login("ned", "Password123!")
	secret, _ := enableTOTP(t, ned, "Password123!")

	resp, data := ned.do(http.MethodPost, "/api/v1/user/2fa/totp/disable", map[string]string{"password": "wrong", "code": totpCode(t, secret, 0)}, nil)
	expectCode(t, "disable wrong password", resp, data, http.StatusUnauthorized)
	resp, data = ned.do(http.MethodPost, "/api/v1/user/2fa/totp/disable", map[string]string{"password": "Password123!", "code": wrongTOTPCode(t, secret)}, nil)
	expectCode(t, "disable wrong code", resp, data, http.StatusBadRequest)
	resp, data = ned.do(http.MethodPost, "/api/v1/user/2fa/totp/disable", map[string]string{"password": "Password123!"}, nil)
	expectCode(t, "disable no code", resp, data, http.StatusBadRequest)
	resp, data = ned.do(http.MethodPost, "/api/v1/user/2fa/totp/disable", map[string]string{"password": "Password123!", "code": totpCode(t, secret, 0)}, nil)
	expectCode(t, "disable", resp, data, http.StatusOK)
	env.newClient().login("ned", "Password123!")
	resp, data = ned.do(http.MethodPost, "/api/v1/user/2fa/totp/disable", map[string]string{"password": "Password123!", "code": totpCode(t, secret, 1)}, nil)
	expectCode(t, "disable twice", resp, data, http.StatusConflict)
}

func TestTwoFactorAdminReset(t *testing.T) {
	waitForFreshStep(t)
	env := newTwoFactorEnv(t, true)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	ola := env.createUser("ola", "ola@example.com", "Password123!")
	env.createUser("pat", "pat@example.com", "Password123!")
	olaC := env.newClient()
	olaC.login("ola", "Password123!")
	enableTOTP(t, olaC, "Password123!")
	path := fmt.Sprintf("/api/v1/admin/users/%d/2fa/reset", ola.ID)

	patC := env.newClient()
	patC.login("pat", "Password123!")
	resp, data := patC.do(http.MethodPost, path, nil, nil)
	expectCode(t, "non-admin reset", resp, data, http.StatusForbidden)
	resp, data = env.newClient().do(http.MethodPost, path, nil, nil)
	expectCode(t, "anonymous reset", resp, data, http.StatusUnauthorized)

	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")
	resp, data = boss.do(http.MethodPost, "/api/v1/admin/users/999999/2fa/reset", nil, nil)
	expectCode(t, "unknown user", resp, data, http.StatusNotFound)
	resp, data = boss.do(http.MethodPost, path, nil, nil)
	expectCode(t, "admin reset", resp, data, http.StatusOK)

	// Ola is signed out and can sign in with the password alone.
	resp, data = olaC.do(http.MethodGet, "/api/v1/user/dashboard", nil, nil)
	expectCode(t, "old session", resp, data, http.StatusUnauthorized)
	env.newClient().login("ola", "Password123!")
}

// enableEmailTwoFactor turns on email codes for the signed-in client. code is
// a TOTP or recovery code when TOTP is on, else empty.
func enableEmailTwoFactor(t *testing.T, env *testEnv, c *apiClient, addr, password, code string) {
	t.Helper()
	resp, data := c.do(http.MethodPost, "/api/v1/user/2fa/email/setup", map[string]string{"password": password, "code": code}, nil)
	expectCode(t, "email setup", resp, data, http.StatusOK)
	enroll := decodeMap(t, data)["challenge"]
	resp, data = c.do(http.MethodPost, "/api/v1/user/2fa/email/enable", map[string]any{"challenge": enroll, "code": env.lastEmailCode(addr)}, nil)
	expectCode(t, "email enable", resp, data, http.StatusOK)
}

// forgotAndSetup asks for a reset link for login and sends the reset form
// with newPassword and displayName from a fresh client.
func forgotAndSetup(t *testing.T, env *testEnv, login, addr, newPassword, displayName string) (*apiClient, *http.Response, []byte) {
	t.Helper()
	resp, data := env.newClient().do(http.MethodPost, "/api/v1/auth/forgot-password", map[string]string{"login": login}, nil)
	expectCode(t, "forgot password", resp, data, http.StatusOK)
	// The reset link is made by a background job after the reply.
	waitBackground(t, env)
	env.mailer.Wait()
	c := env.newClient()
	ticket := c.claimLink(env.linkToken(addr))
	body := map[string]any{"ticket": ticket, "password": newPassword}
	if displayName != "" {
		body["display_name"] = displayName
	}
	resp, data = c.do(http.MethodPost, "/api/v1/auth/setup", body, nil)
	return c, resp, data
}

// signedIn reports whether c has a working session.
func signedIn(t *testing.T, c *apiClient) bool {
	t.Helper()
	resp, data := c.do(http.MethodGet, "/api/v1/auth/me", nil, nil)
	expectCode(t, "me", resp, data, http.StatusOK)
	return decodeMap(t, data)["user"] != nil
}

func expectLoginRefused(t *testing.T, env *testEnv, login, password string) {
	t.Helper()
	resp, data := env.newClient().do(http.MethodPost, "/api/v1/auth/login", map[string]string{"identifier": login, "password": password}, nil)
	expectCode(t, "login with "+password, resp, data, http.StatusUnauthorized)
}

// Hostile: someone who controls the inbox of a TOTP user resets the
// password, ignores the challenge, and tries the new password at login,
// where email codes would be offered. The reset link alone must change
// nothing.
func TestTwoFactorResetLinkAloneChangesNothing(t *testing.T) {
	env := newTwoFactorEnv(t, true)
	env.createUser("ivy", "ivy@example.com", "Password123!")
	ivyC := env.newClient()
	ivyC.login("ivy", "Password123!")
	_, recovery := enableTOTP(t, ivyC, "Password123!")
	enableEmailTwoFactor(t, env, ivyC, "ivy@example.com", "Password123!", recovery[0])

	attacker, resp, data := forgotAndSetup(t, env, "ivy", "ivy@example.com", "AttackerPass123!", "Owned")
	expectCode(t, "complete setup", resp, data, http.StatusOK)
	if hasSessionCookie(resp) {
		t.Fatal("reset with TOTP on must not set a cookie")
	}
	ch := decodeMap(t, data)
	if ch["two_factor_required"] != true || methodsOf(ch) != "totp,recovery" {
		t.Fatalf("expected a reset challenge without email: %s", data)
	}

	// The new password does not work yet, so the email method at login is
	// out of reach. The old password still works.
	expectLoginRefused(t, env, "ivy", "AttackerPass123!")
	login := startLogin(t, env.newClient(), "ivy", "Password123!")
	if methodsOf(login) != "totp,recovery,email" {
		t.Fatalf("old password login methods: %s", methodsOf(login))
	}
	// Email cannot finish the reset challenge either.
	resp, data = attacker.do(http.MethodPost, "/api/v1/auth/2fa/email", map[string]any{"challenge": ch["challenge"]}, nil)
	expectCode(t, "email on reset challenge", resp, data, http.StatusBadRequest)
	resp, data = verify(attacker, ch["challenge"], "email", "123456")
	expectCode(t, "email method on reset challenge", resp, data, http.StatusBadRequest)

	// Ivy's session and display name are untouched.
	resp, data = ivyC.do(http.MethodGet, "/api/v1/auth/me", nil, nil)
	expectCode(t, "existing session", resp, data, http.StatusOK)
	if decodeMap(t, data)["user"] == nil {
		t.Fatal("existing session signed out before the second factor")
	}
	if strings.Contains(string(data), "Owned") {
		t.Fatalf("display name changed before the second factor: %s", data)
	}
	// The pending password is never sent back.
	if strings.Contains(string(data), "argon2") {
		t.Fatalf("hash leaked: %s", data)
	}
}

func TestTwoFactorResetChallengeAppliesPassword(t *testing.T) {
	waitForFreshStep(t)
	env := newTwoFactorEnv(t, true)
	env.createUser("kim", "kim@example.com", "Password123!")
	kimC := env.newClient()
	kimC.login("kim", "Password123!")
	secret, _ := enableTOTP(t, kimC, "Password123!")

	c, resp, data := forgotAndSetup(t, env, "kim", "kim@example.com", "NewPassword123!", "Kim New")
	expectCode(t, "complete setup", resp, data, http.StatusOK)
	ch := decodeMap(t, data)
	if !signedIn(t, kimC) {
		t.Fatal("other session signed out before the second factor")
	}

	resp, data = verify(c, ch["challenge"], "totp", totpCode(t, secret, 0))
	expectCode(t, "verify reset", resp, data, http.StatusOK)
	if !hasSessionCookie(resp) {
		t.Fatal("verify should set a cookie")
	}
	user, _ := decodeMap(t, data)["user"].(map[string]any)
	if user["display_name"] != "Kim New" || strings.Contains(string(data), "argon2") {
		t.Fatalf("unexpected user: %s", data)
	}

	// Other sessions are signed out, the new password is in place, and the
	// old one no longer works.
	if signedIn(t, kimC) {
		t.Fatal("other session kept after reset")
	}
	if !signedIn(t, c) {
		t.Fatal("no session after reset")
	}
	expectLoginRefused(t, env, "kim", "Password123!")
	startLogin(t, env.newClient(), "kim", "NewPassword123!")
	// The challenge cannot be used again.
	resp, data = verify(c, ch["challenge"], "totp", totpCode(t, secret, 1))
	expectCode(t, "reuse reset challenge", resp, data, http.StatusGone)
}

func TestTwoFactorDeadResetChallengeKeepsOldPassword(t *testing.T) {
	waitForFreshStep(t)
	env := newTwoFactorEnv(t, true)
	env.createUser("lee", "lee@example.com", "Password123!")
	leeC := env.newClient()
	leeC.login("lee", "Password123!")
	secret, recovery := enableTOTP(t, leeC, "Password123!")

	// Burned: five wrong codes, then the right one is refused.
	c, resp, data := forgotAndSetup(t, env, "lee", "lee@example.com", "NewPassword123!", "")
	expectCode(t, "complete setup", resp, data, http.StatusOK)
	ch := decodeMap(t, data)
	wrong := wrongTOTPCode(t, secret)
	for i := 0; i < 5; i++ {
		resp, data = verify(c, ch["challenge"], "totp", wrong)
		expectCode(t, fmt.Sprintf("wrong code %d", i+1), resp, data, http.StatusUnauthorized)
	}
	resp, data = verify(c, ch["challenge"], "recovery", recovery[0])
	expectCode(t, "right code on burned challenge", resp, data, http.StatusGone)
	expectLoginRefused(t, env, "lee", "NewPassword123!")
	startLogin(t, env.newClient(), "lee", "Password123!")

	// Expired: the right code is refused.
	// Allow a new reset email inside the cooldown.
	if _, err := env.store.DB().Exec(`DELETE FROM invite_tokens`); err != nil {
		t.Fatal(err)
	}
	c, resp, data = forgotAndSetup(t, env, "lee", "lee@example.com", "OtherPassword123!", "")
	expectCode(t, "complete setup again", resp, data, http.StatusOK)
	ch = decodeMap(t, data)
	if _, err := env.store.DB().Exec(`UPDATE two_factor_challenges SET expires_at = ? WHERE token_hash = ?`,
		time.Now().UTC().Add(-time.Minute).Format(time.RFC3339), auth.HashToken(ch["challenge"].(string))); err != nil {
		t.Fatal(err)
	}
	resp, data = verify(c, ch["challenge"], "recovery", recovery[0])
	expectCode(t, "expired reset challenge", resp, data, http.StatusGone)
	expectLoginRefused(t, env, "lee", "OtherPassword123!")
	startLogin(t, env.newClient(), "lee", "Password123!")
	if !signedIn(t, leeC) {
		t.Fatal("existing session signed out by a dead reset challenge")
	}
}

// Hostile: an attacker who knows the password starts many challenges, each
// with its own attempts. The per-account limit stops guessing across them.
func TestTwoFactorPerAccountAttemptLimit(t *testing.T) {
	env := newTwoFactorEnv(t, true)
	env.createUser("dave", "dave@example.com", "Password123!")
	env.createUser("erin", "erin@example.com", "Password123!")
	dave := env.newClient()
	dave.login("dave", "Password123!")
	_, daveCodes := enableTOTP(t, dave, "Password123!")
	erin := env.newClient()
	erin.login("erin", "Password123!")
	_, erinCodes := enableTOTP(t, erin, "Password123!")

	// Dave starts an email enrollment before the failures.
	resp, data := dave.do(http.MethodPost, "/api/v1/user/2fa/email/setup", map[string]string{"password": "Password123!", "code": daveCodes[9]}, nil)
	expectCode(t, "email setup", resp, data, http.StatusOK)
	enroll := decodeMap(t, data)["challenge"]

	c := env.newClient()
	var first any
	for i := 0; i < 2; i++ {
		ch := startLogin(t, c, "dave", "Password123!")
		if first == nil {
			first = ch["challenge"]
		}
		for j := 0; j < 5; j++ {
			resp, data := verify(c, ch["challenge"], "recovery", "nope-nope-nope-nope")
			expectCode(t, fmt.Sprintf("wrong code %d.%d", i, j), resp, data, http.StatusUnauthorized)
		}
	}
	// A fresh challenge with the right code is refused with 429.
	ch := startLogin(t, c, "dave", "Password123!")
	resp, data = verify(c, ch["challenge"], "recovery", daveCodes[0])
	expectCode(t, "right code over the limit", resp, data, http.StatusTooManyRequests)
	if !strings.Contains(string(data), "too many attempts, try again later") {
		t.Fatalf("unexpected body: %s", data)
	}
	// A dead challenge is still 410.
	resp, data = verify(c, first, "recovery", daveCodes[0])
	expectCode(t, "burned challenge", resp, data, http.StatusGone)
	// The refused code was not used up.
	resp, data = dave.do(http.MethodGet, "/api/v1/user/2fa", nil, nil)
	expectCode(t, "status", resp, data, http.StatusOK)
	if decodeMap(t, data)["recovery_codes_left"] != float64(9) {
		t.Fatalf("recovery code used while over the limit: %s", data)
	}
	// Email enrollment counts against the same limit.
	resp, data = dave.do(http.MethodPost, "/api/v1/user/2fa/email/enable", map[string]any{"challenge": enroll, "code": env.lastEmailCode("dave@example.com")}, nil)
	expectCode(t, "email enable over the limit", resp, data, http.StatusTooManyRequests)

	// Another account is not affected.
	other := env.newClient()
	ech := startLogin(t, other, "erin", "Password123!")
	resp, data = verify(other, ech["challenge"], "recovery", erinCodes[0])
	expectCode(t, "other account", resp, data, http.StatusOK)

	// Once the failures are older than the window, the right code works.
	old := time.Now().UTC().Add(-store.FailedCodesWindow - time.Minute).Format(time.RFC3339)
	if _, err := env.store.DB().Exec(`
		UPDATE two_factor_challenges SET created_at = ?, expires_at = ?
		WHERE attempts > 0`, old, old); err != nil {
		t.Fatal(err)
	}
	resp, data = verify(c, ch["challenge"], "recovery", daveCodes[0])
	expectCode(t, "after the window", resp, data, http.StatusOK)
}

func TestTOTPIssuerUsesInstanceName(t *testing.T) {
	env := newTestEnvCfg(t, false, func(c *config.Config) {
		c.SecretKey = testSecretKey
		c.InstanceName = "Acme: The Forge"
	})
	env.createUser("alice", "alice@example.com", "Password123!")
	c := env.newClient()
	c.login("alice", "Password123!")
	resp, data := c.do(http.MethodPost, "/api/v1/user/2fa/totp/setup", map[string]string{"password": "Password123!"}, nil)
	expectCode(t, "setup", resp, data, http.StatusOK)
	uri, err := url.Parse(decodeMap(t, data)["uri"].(string))
	if err != nil {
		t.Fatal(err)
	}
	// The colon is replaced, so the label still splits into issuer and account.
	if got := uri.Query().Get("issuer"); got != "Acme The Forge" {
		t.Fatalf("issuer = %q", got)
	}
	if !strings.HasPrefix(uri.Path, "/Acme The Forge:alice") {
		t.Fatalf("label = %q", uri.Path)
	}
}
