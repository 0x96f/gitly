package api_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"gitly/internal/api"
	"gitly/internal/auth"
	"gitly/internal/store"
)

// Admins always need a second factor, and must confirm their identity before
// they change users. These helpers do both the way a real admin would.

// takeCode returns the code in the newest two-factor email to addr and
// removes that email, so tests that count messages do not see it.
func (m *mailRecorder) takeCode(t *testing.T, addr string) string {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.msgs) - 1; i >= 0; i-- {
		if m.msgs[i].To != addr {
			continue
		}
		if match := emailCodeRe.FindStringSubmatch(m.msgs[i].Text); match != nil {
			m.msgs = append(m.msgs[:i:i], m.msgs[i+1:]...)
			return match[1]
		}
	}
	t.Fatalf("no code emailed to %s", addr)
	return ""
}

// enrollTOTPInStore turns TOTP on for u straight in the store and keeps the
// recovery codes for later proofs. It needs no server key. Use it for admins
// who cannot get email.
func (e *testEnv) enrollTOTPInStore(u *store.User) {
	e.t.Helper()
	ctx := context.Background()
	codes, hashes, err := auth.GenerateRecoveryCodes(40)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.store.SetPendingTOTP(ctx, u.ID, []byte("test-secret"), time.Now().Add(time.Hour)); err != nil {
		e.t.Fatal(err)
	}
	if err := e.store.EnableTOTP(ctx, u.ID, []byte("test-secret"), 1, hashes); err != nil {
		e.t.Fatal(err)
	}
	if e.recovery == nil {
		e.recovery = map[int64][]string{}
	}
	e.recovery[u.ID] = codes
}

func (e *testEnv) nextRecoveryCode(userID int64) string {
	e.t.Helper()
	codes := e.recovery[userID]
	if len(codes) == 0 {
		e.t.Fatalf("no recovery codes left for user %d", userID)
	}
	e.recovery[userID] = codes[1:]
	return codes[0]
}

// signInAdmin signs an admin in with the password and a second factor: an
// emailed code when the admin can get email, else a recovery code. The
// session is not confirmed.
func (c *apiClient) signInAdmin(identifier, password string) {
	c.t.Helper()
	u, err := c.env.store.GetUserByIdentifier(context.Background(), identifier)
	if err != nil {
		c.t.Fatalf("find admin %s: %v", identifier, err)
	}
	if (!c.env.mailer.Enabled() || !api.DeliverableEmail(u.Email)) && c.env.recovery[u.ID] == nil {
		c.env.enrollTOTPInStore(u)
	}
	ch := startLogin(c.t, c, identifier, password)
	method, code := "recovery", ""
	if methodsOf(ch) == "email" {
		method, code = "email", c.env.mailbox.takeCode(c.t, u.Email)
	} else {
		code = c.env.nextRecoveryCode(u.ID)
	}
	resp, data := verify(c, ch["challenge"], method, code)
	expectCode(c.t, "admin sign-in", resp, data, http.StatusOK)
}

// stepUpProof returns a body that passes the password and second factor
// checks of settings and POST /admin/confirm for the signed-in user.
func (c *apiClient) stepUpProof(password string) map[string]any {
	c.t.Helper()
	resp, data := c.do(http.MethodGet, "/api/v1/auth/me", nil, nil)
	expectCode(c.t, "me", resp, data, http.StatusOK)
	me := decodeMap(c.t, data)["user"].(map[string]any)
	resp, data = c.do(http.MethodGet, "/api/v1/user/2fa", nil, nil)
	expectCode(c.t, "2fa status", resp, data, http.StatusOK)
	st := decodeMap(c.t, data)
	body := map[string]any{"password": password}
	switch {
	case st["totp_enabled"] == true:
		body["code"] = c.env.nextRecoveryCode(int64(me["id"].(float64)))
	case st["email_enabled"] == true:
		resp, data = c.do(http.MethodPost, "/api/v1/user/2fa/email/step-up", map[string]string{"password": password}, nil)
		expectCode(c.t, "step-up email", resp, data, http.StatusOK)
		body["challenge"] = decodeMap(c.t, data)["challenge"]
		body["code"] = c.env.mailbox.takeCode(c.t, me["email"].(string))
	}
	return body
}

// confirmAdmin confirms the admin's identity for this session.
func (c *apiClient) confirmAdmin(password string) {
	c.t.Helper()
	resp, data := c.do(http.MethodPost, "/api/v1/admin/confirm", c.stepUpProof(password), nil)
	expectCode(c.t, "admin confirm", resp, data, http.StatusOK)
}

// loginAdmin signs an admin in and confirms the session, so it can change
// users.
func (c *apiClient) loginAdmin(identifier, password string) {
	c.t.Helper()
	c.signInAdmin(identifier, password)
	c.confirmAdmin(password)
}

// gitToken returns a token for Git over HTTP. Git refuses an
// admin's password.
func (c *apiClient) gitToken() string {
	c.t.Helper()
	return adminPATToken(c.t, c, "git", "repo:read", "repo:write")
}
