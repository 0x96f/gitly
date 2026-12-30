package api_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gitly/internal/api"
	"gitly/internal/auth"
	"gitly/internal/config"
	"gitly/internal/store"
)

const (
	stepUpPath       = "/api/v1/user/2fa/email/step-up"
	totpSetupPath    = "/api/v1/user/2fa/totp/setup"
	totpEnablePath   = "/api/v1/user/2fa/totp/enable"
	totpDisablePath  = "/api/v1/user/2fa/totp/disable"
	recoveryPath     = "/api/v1/user/2fa/recovery-codes"
	emailSetupPath   = "/api/v1/user/2fa/email/setup"
	emailDisablePath = "/api/v1/user/2fa/email/disable"
	confirmPath      = "/api/v1/admin/confirm"
	testPassword     = "Password123!"
)

func (c *apiClient) post(path string, body any) (*http.Response, []byte) {
	c.t.Helper()
	return c.do(http.MethodPost, path, body, nil)
}

// emailUser creates a user with only email codes on and signs them in.
func emailUser(t *testing.T, env *testEnv, name string) (*store.User, *apiClient) {
	t.Helper()
	u := env.createUser(name, name+"@example.com", testPassword)
	c := env.newClient()
	c.login(name, testPassword)
	enableEmailTwoFactor(t, env, c, u.Email, testPassword, "")
	return u, c
}

// stepUp asks for a step-up code and returns the challenge and the code.
func (c *apiClient) stepUp(addr string) (challenge any, code string) {
	c.t.Helper()
	resp, data := c.post(stepUpPath, map[string]string{"password": testPassword})
	expectCode(c.t, "step-up", resp, data, http.StatusOK)
	return decodeMap(c.t, data)["challenge"], c.env.mailbox.takeCode(c.t, addr)
}

func proofBody(challenge any, code string) map[string]any {
	return map[string]any{"password": testPassword, "challenge": challenge, "code": code}
}

func wrongEmailCode(code string) string {
	if code == "000000" {
		return "000001"
	}
	return "000000"
}

func (e *testEnv) status(userID int64) store.TwoFactorStatus {
	e.t.Helper()
	st, err := e.store.GetTwoFactorStatus(context.Background(), userID)
	if err != nil {
		e.t.Fatal(err)
	}
	return st
}

// Password guesses at the two-factor settings share the account limit with
// login, whatever IP they come from, and stop before Argon2id runs.
func TestTwoFactorSettingsPasswordLimitSharedWithLogin(t *testing.T) {
	env := newPasswordEnv(t)
	env.createUser("bob", "bob-password")
	bob := env.clientAt("198.51.100.5")
	bob.login("bob", "bob-password")
	cookies := bob.client.Jar
	from := func(i int) *apiClient {
		c := env.clientAt(fmt.Sprintf("203.0.113.%d", i+1))
		c.client.Jar = cookies
		return c
	}
	// A right password is not counted.
	for i := 0; i < 3; i++ {
		resp, data := from(i).post(stepUpPath, map[string]string{"password": "bob-password"})
		expectCode(t, "right password, email off", resp, data, http.StatusConflict)
	}
	for i := 0; i < 20; i++ {
		resp, data := from(i).post(stepUpPath, map[string]string{"password": "wrong"})
		expectCode(t, fmt.Sprintf("wrong password %d", i), resp, data, http.StatusUnauthorized)
	}
	before := env.checks.Load()
	resp, data := from(50).post(stepUpPath, map[string]string{"password": "bob-password"})
	expectStatus(t, "settings over the limit", resp, data, http.StatusTooManyRequests, "too many requests, please try again later")
	resp, data = env.clientAt("192.0.2.9").post("/api/v1/auth/login", map[string]string{"identifier": "bob", "password": "bob-password"})
	expectCode(t, "login over the limit", resp, data, http.StatusTooManyRequests)
	if got := env.checks.Load() - before; got != 0 {
		t.Fatalf("refused attempts ran %d password checks, want 0", got)
	}
}

func TestStepUpEmailOnlyUser(t *testing.T) {
	env := newTwoFactorEnv(t, true)
	uma, c := emailUser(t, env, "uma")

	// Hostile: a stolen session and the password are not enough.
	for _, path := range []string{totpSetupPath, emailDisablePath} {
		resp, data := c.post(path, map[string]string{"password": testPassword})
		expectStatus(t, path+" with the password only", resp, data, http.StatusGone, "this confirmation code expired, request a new one")
	}
	resp, data := c.post(stepUpPath, map[string]string{"password": "wrong"})
	expectStatus(t, "step-up wrong password", resp, data, http.StatusUnauthorized, "password is incorrect")

	challenge, code := c.stepUp(uma.Email)
	// The password comes first and a wrong one costs no attempt.
	body := proofBody(challenge, code)
	body["password"] = "wrong"
	resp, data = c.post(totpSetupPath, body)
	expectCode(t, "wrong password", resp, data, http.StatusUnauthorized)
	resp, data = c.post(totpSetupPath, proofBody(challenge, ""))
	expectStatus(t, "missing code", resp, data, http.StatusBadRequest, "invalid code")
	resp, data = c.post(totpSetupPath, proofBody(challenge, wrongEmailCode(code)))
	expectStatus(t, "wrong code", resp, data, http.StatusBadRequest, "invalid code")
	resp, data = c.post(totpSetupPath, proofBody(challenge, code))
	expectCode(t, "right code", resp, data, http.StatusOK)
	// A code works once.
	resp, data = c.post(emailDisablePath, proofBody(challenge, code))
	expectCode(t, "reused challenge", resp, data, http.StatusGone)
	if !env.status(uma.ID).EmailEnabled {
		t.Fatal("email codes were turned off with a used code")
	}

	challenge, code = c.stepUp(uma.Email)
	resp, data = c.post(emailDisablePath, proofBody(challenge, code))
	expectCode(t, "email disable", resp, data, http.StatusOK)
	if env.status(uma.ID).EmailEnabled {
		t.Fatal("email codes are still on")
	}
	resp, data = c.post(stepUpPath, map[string]string{"password": testPassword})
	expectCode(t, "step-up with nothing on", resp, data, http.StatusConflict)
}

// Hostile: only a live step_up challenge of the same user is proof.
func TestStepUpRefusesOtherChallenges(t *testing.T) {
	env := newTwoFactorEnv(t, true)
	uma, umaC := emailUser(t, env, "uma")
	vic, vicC := emailUser(t, env, "vic")
	refused := func(name string, challenge any, code string) {
		t.Helper()
		resp, data := umaC.post(emailDisablePath, proofBody(challenge, code))
		expectCode(t, name, resp, data, http.StatusGone)
		if !env.status(uma.ID).EmailEnabled {
			t.Fatalf("%s turned email codes off", name)
		}
	}

	// Vic's own challenge with Vic's right code, used by Uma.
	challenge, code := vicC.stepUp(vic.Email)
	refused("other user's challenge", challenge, code)
	// Vic lost no attempt and can still use it.
	resp, data := vicC.post(emailDisablePath, proofBody(challenge, code))
	expectCode(t, "owner after misuse", resp, data, http.StatusOK)

	login := startLogin(t, env.newClient(), "uma", testPassword)
	refused("login challenge", login["challenge"], env.mailbox.takeCode(t, uma.Email))
	// Enroll and reset challenges with a known code, written directly.
	for _, purpose := range []string{"email_enroll", "reset"} {
		token, hash, err := auth.GenerateToken("glc_")
		if err != nil {
			t.Fatal(err)
		}
		at := func(d time.Duration) string { return time.Now().UTC().Add(d).Format(time.RFC3339) }
		if _, err := env.store.DB().Exec(`
			INSERT INTO two_factor_challenges (user_id, token_hash, purpose, email_code_hash, email_code_expires_at, expires_at, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, uma.ID, hash, purpose, auth.HashChallengeCode(hash, "123456"), at(time.Minute), at(time.Minute), at(0)); err != nil {
			t.Fatal(err)
		}
		refused(purpose+" challenge", token, "123456")
	}
	refused("unknown challenge", "glc_nope", "123456")
	refused("empty challenge", "", "123456")

	expire := func(column string, challenge any) {
		t.Helper()
		if _, err := env.store.DB().Exec(`UPDATE two_factor_challenges SET `+column+` = ? WHERE token_hash = ?`,
			time.Now().UTC().Add(-time.Second).Format(time.RFC3339), auth.HashToken(challenge.(string))); err != nil {
			t.Fatal(err)
		}
	}
	challenge, code = umaC.stepUp(uma.Email)
	expire("expires_at", challenge)
	refused("expired challenge", challenge, code)
	challenge, code = umaC.stepUp(uma.Email)
	expire("email_code_expires_at", challenge)
	resp, data = umaC.post(emailDisablePath, proofBody(challenge, code))
	expectCode(t, "expired code", resp, data, http.StatusBadRequest)
}

// Hostile: a step-up code must not sign anyone in.
func TestStepUpChallengeCannotSignIn(t *testing.T) {
	env := newTwoFactorEnv(t, true)
	uma, c := emailUser(t, env, "uma")
	challenge, code := c.stepUp(uma.Email)
	thief := env.newClient()
	resp, data := verify(thief, challenge, "email", code)
	expectCode(t, "verify", resp, data, http.StatusBadRequest)
	if hasSessionCookie(resp) || signedIn(t, thief) {
		t.Fatal("a step-up challenge signed in")
	}
	resp, data = thief.post("/api/v1/auth/2fa/email", map[string]any{"challenge": challenge})
	expectCode(t, "resend", resp, data, http.StatusBadRequest)
	// The attempts above cost nothing.
	resp, data = c.post(emailDisablePath, proofBody(challenge, code))
	expectCode(t, "proof still works", resp, data, http.StatusOK)
}

func TestStepUpEmailWording(t *testing.T) {
	env := newTwoFactorEnv(t, true)
	uma, c := emailUser(t, env, "uma")
	newest := func() string {
		msgs := env.mailbox.to(uma.Email)
		return msgs[len(msgs)-1].Text
	}
	if got := newest(); !strings.Contains(got, "confirm a change to security settings") {
		t.Fatalf("enrollment email:\n%s", got)
	}
	resp, data := c.post(stepUpPath, map[string]string{"password": testPassword})
	expectCode(t, "step-up", resp, data, http.StatusOK)
	if got := newest(); !strings.Contains(got, "confirm a change to security settings") {
		t.Fatalf("step-up email:\n%s", got)
	}
	startLogin(t, env.newClient(), "uma", testPassword)
	if got := newest(); !strings.Contains(got, "finish signing in") {
		t.Fatalf("sign-in email:\n%s", got)
	}
}

// When the code cannot be emailed, the user is told whom to ask.
func TestStepUpEmailUnavailable(t *testing.T) {
	env := newTwoFactorEnv(t, true)
	_, c := emailUser(t, env, "uma")
	const want = "could not email you a code, ask an admin to reset your two-factor sign-in"

	env.mailbox.mu.Lock()
	env.mailbox.err = errors.New("provider down")
	env.mailbox.mu.Unlock()
	resp, data := c.post(stepUpPath, map[string]string{"password": testPassword})
	expectStatus(t, "send fails", resp, data, http.StatusServiceUnavailable, want)

	off := httptest.NewServer(api.NewServer(env.cfg, env.store, env.engine).Handler())
	t.Cleanup(off.Close)
	c.base = off.URL
	resp, data = c.post(stepUpPath, map[string]string{"password": testPassword})
	expectStatus(t, "email off", resp, data, http.StatusServiceUnavailable, want)
}

// With TOTP on, even next to email codes, only a TOTP or recovery code is
// proof. Control of the inbox must not be enough to remove the app.
func TestStepUpWithTOTPRefusesEmailCode(t *testing.T) {
	waitForFreshStep(t)
	env := newTwoFactorEnv(t, true)
	uma, c := emailUser(t, env, "uma")
	challenge, code := c.stepUp(uma.Email)
	setupChallenge, setupCode := c.stepUp(uma.Email)
	resp, data := c.post(totpSetupPath, proofBody(setupChallenge, setupCode))
	expectCode(t, "totp setup", resp, data, http.StatusOK)
	secret := decodeMap(t, data)["secret"].(string)
	resp, data = c.post(totpEnablePath, map[string]string{"code": totpCode(t, secret, -1)})
	expectCode(t, "totp enable", resp, data, http.StatusOK)
	recovery := decodeMap(t, data)["recovery_codes"].([]any)

	resp, data = c.post(stepUpPath, map[string]string{"password": testPassword})
	expectCode(t, "step-up with TOTP on", resp, data, http.StatusConflict)
	for _, path := range []string{totpDisablePath, recoveryPath, emailDisablePath} {
		// The challenge from before TOTP was on is still live.
		resp, data = c.post(path, proofBody(challenge, code))
		expectCode(t, path+" with an emailed code", resp, data, http.StatusBadRequest)
	}
	if st := env.status(uma.ID); !st.TOTPEnabled || !st.EmailEnabled || st.RecoveryCodesLeft != 10 {
		t.Fatalf("status after refusals: %+v", st)
	}
	// Hostile: that challenge must not sign in either, even with a right
	// recovery code.
	thief := env.newClient()
	resp, data = verify(thief, challenge, "recovery", recovery[1].(string))
	expectCode(t, "sign in with a step-up challenge", resp, data, http.StatusBadRequest)
	if signedIn(t, thief) {
		t.Fatal("a step-up challenge signed in")
	}
	resp, data = c.post(emailDisablePath, map[string]any{"password": testPassword, "code": totpCode(t, secret, 0)})
	expectCode(t, "email disable with TOTP", resp, data, http.StatusOK)
	// Turning email back on also needs TOTP proof.
	resp, data = c.post(emailSetupPath, map[string]string{"password": testPassword})
	expectCode(t, "email setup with the password only", resp, data, http.StatusBadRequest)
	resp, data = c.post(emailSetupPath, map[string]any{"password": testPassword, "code": recovery[0]})
	expectCode(t, "email setup with a recovery code", resp, data, http.StatusOK)
}

// Wrong codes in settings and at sign-in share one limit. Over it, a right
// code is refused too.
func TestStepUpSharesFailedCodeLimitWithSignIn(t *testing.T) {
	t.Run("TOTP", func(t *testing.T) {
		waitForFreshStep(t)
		env := newTwoFactorEnv(t, true)
		uma := env.createUser("uma", "uma@example.com", testPassword)
		c := env.newClient()
		c.login("uma", testPassword)
		secret, recovery := enableTOTP(t, c, testPassword)
		for i := 0; i < 10; i++ {
			resp, data := c.post(totpDisablePath, proofBody("", wrongTOTPCode(t, secret)))
			expectCode(t, fmt.Sprintf("wrong code %d", i), resp, data, http.StatusBadRequest)
		}
		for name, code := range map[string]string{"TOTP": totpCode(t, secret, 0), "recovery": recovery[0]} {
			resp, data := c.post(totpDisablePath, proofBody("", code))
			expectStatus(t, "right "+name+" code over the limit", resp, data, http.StatusTooManyRequests, "too many attempts, try again later")
		}
		ch := startLogin(t, env.newClient(), "uma", testPassword)
		resp, data := verify(env.newClient(), ch["challenge"], "recovery", recovery[0])
		expectCode(t, "sign-in over the limit", resp, data, http.StatusTooManyRequests)
		if st := env.status(uma.ID); !st.TOTPEnabled || st.RecoveryCodesLeft != 10 {
			t.Fatalf("status: %+v", st)
		}
	})

	t.Run("email", func(t *testing.T) {
		env := newTwoFactorEnv(t, true)
		uma, c := emailUser(t, env, "uma")
		for i := 0; i < 2; i++ {
			challenge, code := c.stepUp(uma.Email)
			for j := 0; j < 5; j++ {
				resp, data := c.post(emailDisablePath, proofBody(challenge, wrongEmailCode(code)))
				expectCode(t, "wrong code", resp, data, http.StatusBadRequest)
			}
			if i == 0 {
				resp, data := c.post(emailDisablePath, proofBody(challenge, code))
				expectCode(t, "right code on a burned challenge", resp, data, http.StatusGone)
			}
		}
		challenge, code := c.stepUp(uma.Email)
		resp, data := c.post(emailDisablePath, proofBody(challenge, code))
		expectCode(t, "right code over the limit", resp, data, http.StatusTooManyRequests)
	})

	// Hostile: a stolen session must not guess the code of a pending secret,
	// because the reply holds the recovery codes.
	t.Run("pending TOTP", func(t *testing.T) {
		waitForFreshStep(t)
		env := newTwoFactorEnv(t, true)
		uma := env.createUser("uma", "uma@example.com", testPassword)
		c := env.newClient()
		c.login("uma", testPassword)
		resp, data := c.post(totpSetupPath, map[string]string{"password": testPassword})
		expectCode(t, "setup", resp, data, http.StatusOK)
		secret := decodeMap(t, data)["secret"].(string)
		for i := 0; i < 10; i++ {
			resp, data = c.post(totpEnablePath, map[string]string{"code": wrongTOTPCode(t, secret)})
			expectCode(t, fmt.Sprintf("wrong code %d", i), resp, data, http.StatusBadRequest)
		}
		resp, data = c.post(totpEnablePath, map[string]string{"code": totpCode(t, secret, 0)})
		expectCode(t, "right code over the limit", resp, data, http.StatusTooManyRequests)
		if env.status(uma.ID).TOTPEnabled {
			t.Fatal("TOTP was turned on over the limit")
		}
	})
}

// A server without its key answers 503 and does not count that as a wrong
// code. Recovery codes work without the key.
func TestStepUpWithoutSecretKeyKeepsFailureBudget(t *testing.T) {
	waitForFreshStep(t)
	env := newTwoFactorEnv(t, true)
	uma := env.createUser("uma", "uma@example.com", testPassword)
	c := env.newClient()
	c.login("uma", testPassword)
	secret, recovery := enableTOTP(t, c, testPassword)

	serve := func(key string) string {
		cfg := env.cfg
		cfg.SecretKey = key
		ts := httptest.NewServer(api.NewServer(cfg, env.store, env.engine).Handler())
		t.Cleanup(ts.Close)
		return ts.URL
	}
	c.base = serve("")
	for i := 0; i < 12; i++ {
		resp, data := c.post(totpDisablePath, proofBody("", totpCode(t, secret, 0)))
		expectStatus(t, "no key", resp, data, http.StatusServiceUnavailable, "authenticator apps are not configured on this server")
	}
	// A changed key is the server's fault too.
	c.base = serve("another-secret-key-0123456789abcdef")
	for i := 0; i < 12; i++ {
		resp, data := c.post(totpDisablePath, proofBody("", totpCode(t, secret, 0)))
		expectCode(t, "changed key", resp, data, http.StatusInternalServerError)
	}
	c.base = serve("")
	resp, data := c.post(totpDisablePath, proofBody("", recovery[0]))
	expectCode(t, "recovery code without a key", resp, data, http.StatusOK)
	if env.status(uma.ID).TOTPEnabled {
		t.Fatal("TOTP is still on")
	}
}

// Hostile: setups begun while no factor was on cannot be finished after
// another factor was turned on.
func TestTwoFactorOldSetupsDieWhenAnotherMethodIsOn(t *testing.T) {
	waitForFreshStep(t)
	env := newTwoFactorEnv(t, true)
	uma := env.createUser("uma", "uma@example.com", testPassword)
	c := env.newClient()
	c.login("uma", testPassword)
	resp, data := c.post(totpSetupPath, map[string]string{"password": testPassword})
	expectCode(t, "totp setup", resp, data, http.StatusOK)
	secret := decodeMap(t, data)["secret"].(string)
	enableEmailTwoFactor(t, env, c, uma.Email, testPassword, "")
	resp, data = c.post(totpEnablePath, map[string]string{"code": totpCode(t, secret, 0)})
	expectCode(t, "enable the old secret", resp, data, http.StatusNotFound)

	vic := env.createUser("vic", "vic@example.com", testPassword)
	c = env.newClient()
	c.login("vic", testPassword)
	resp, data = c.post(emailSetupPath, map[string]string{"password": testPassword})
	expectCode(t, "email setup", resp, data, http.StatusOK)
	enroll := decodeMap(t, data)["challenge"]
	code := env.mailbox.takeCode(t, vic.Email)
	enableTOTP(t, c, testPassword)
	resp, data = c.post("/api/v1/user/2fa/email/enable", map[string]any{"challenge": enroll, "code": code})
	expectCode(t, "finish the old enrollment", resp, data, http.StatusGone)
	if env.status(vic.ID).EmailEnabled {
		t.Fatal("email codes were turned on without TOTP proof")
	}
}

func TestStepUpNeedsSession(t *testing.T) {
	env := newTestEnvCfg(t, true, func(c *config.Config) { c.SecretKey = testSecretKey })
	_, c := emailUser(t, env, "uma")
	pat := env.newClient()
	pat.bearer = adminPATToken(t, c, "rw", "repo:read", "repo:write")
	resp, data := pat.post(stepUpPath, map[string]string{"password": testPassword})
	expectStatus(t, "PAT", resp, data, http.StatusForbidden, "this action needs a browser session")
	resp, data = env.newClient().post(stepUpPath, map[string]string{"password": testPassword})
	expectCode(t, "anonymous", resp, data, http.StatusUnauthorized)

	// Hostile: a leaked token, the password, and a made-up cookie must not
	// add up to a session without the second factor.
	req := map[string]string{"current_password": testPassword, "new_password": "NewPassword123!"}
	resp, data = pat.do(http.MethodPost, "/api/v1/auth/password", req, map[string]string{"Cookie": "gitly_session=gls_bogus"})
	expectCode(t, "change password with a PAT", resp, data, http.StatusOK)
	if hasSessionCookie(resp) {
		t.Fatal("a PAT and a password gave a session")
	}
}
