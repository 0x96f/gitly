package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"gitly/internal/api/types"
	"gitly/internal/auth"
	"gitly/internal/store"
)

// sessionCookieName returns the session cookie name. With Secure cookies it
// is the __Host- name only. The plain name is not accepted as a fallback,
// because a sibling subdomain could set it (cookie tossing).
func (s *Server) sessionCookieName() string {
	if s.cfg.SecureCookies {
		return secureSessionCookieName
	}
	return insecureSessionCookieName
}

func (s *Server) setSessionCookie(w http.ResponseWriter, token string, maxAge time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     s.sessionCookieName(),
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cfg.SecureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(maxAge.Seconds()),
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     s.sessionCookieName(),
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cfg.SecureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

func (s *Server) createAndSetSession(w http.ResponseWriter, r *http.Request, userID int64) error {
	return s.createAndSetSessionFor(w, r, userID, sessionDuration)
}

func (s *Server) createAndSetSessionFor(w http.ResponseWriter, r *http.Request, userID int64, lifetime time.Duration) error {
	plaintext, hash, err := auth.GenerateToken("gls_")
	if err != nil {
		return err
	}
	if _, err := s.store.CreateSession(r.Context(), userID, hash, time.Now().UTC().Add(lifetime)); err != nil {
		return err
	}
	s.setSessionCookie(w, plaintext, lifetime)
	return nil
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	needsSetup, err := s.sessionNeedsSetup(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	writeJSON(w, http.StatusOK, types.AuthMeResponse{User: currentUser(r), TwoFactorSetupRequired: needsSetup})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Identifier string `json:"identifier"`
		Password   string `json:"password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Identifier = strings.TrimSpace(req.Identifier)
	if req.Identifier == "" || req.Password == "" {
		writeError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}

	user, err := s.store.GetUserByIdentifier(r.Context(), req.Identifier)
	if err != nil {
		user = nil
	}
	// Take a failure slot for this account before checking the password.
	// Over the limit, refuse without running Argon2id. A right password
	// gives the slot back, so only failures count.
	release, ok := s.passwords.accountFailures.Reserve(accountKey(req.Identifier, user))
	if !ok {
		writeError(w, http.StatusTooManyRequests, tooManyRequestsMessage)
		return
	}
	if user == nil || !user.IsActive || user.PasswordHash == "" {
		// Run Argon2id anyway, so this reply takes as long as a wrong
		// password. The slot is kept, as for a wrong password.
		s.passwords.verifyNoAccount(req.Password)
		writeError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	if !s.passwords.verify(req.Password, user.PasswordHash) {
		writeError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	release()

	// With two-factor on, the password alone gives no session. The client
	// gets a challenge to finish at /auth/2fa/verify. An admin who has no
	// method yet and cannot get email gets a session that can only set up
	// TOTP.
	st, err := s.twoFactorStatus(r.Context(), user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	if st.Enabled() {
		s.startSignInChallenge(w, r, user, st, store.ChallengeLogin)
		return
	}

	lifetime := sessionDuration
	if st.SetupRequired {
		lifetime = setupSessionDuration
	}
	if err := s.createAndSetSessionFor(w, r, user.ID, lifetime); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create session")
		return
	}

	writeJSON(w, http.StatusOK, types.UserResponse{User: user})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(s.sessionCookieName()); err == nil && strings.TrimSpace(c.Value) != "" {
		_ = s.store.DeleteSession(r.Context(), auth.HashToken(strings.TrimSpace(c.Value)))
	}
	s.clearSessionCookie(w)
	writeJSON(w, http.StatusOK, types.OKResponse{OK: true})
}

const invalidLinkMessage = "this link was already used or has expired"

// handleAuthSetupClaim spends an invite or reset link the first time its page
// opens. It returns the account details and a short-lived setup ticket. The
// web page keeps the ticket in memory only, so closing or reloading the page
// leaves the link unusable. The page calls this from the browser, never
// during server rendering, so link previews and most mail scanners (which do
// not run scripts) do not spend the link.
func (s *Server) handleAuthSetupClaim(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.PathValue("token"))
	if token == "" {
		writeError(w, http.StatusNotFound, invalidLinkMessage)
		return
	}

	ticket, ticketHash, err := auth.GenerateToken("glt_")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create setup ticket")
		return
	}
	expiresAt := time.Now().UTC().Add(setupTicketTTL)
	inv, err := s.store.ClaimAuthToken(r.Context(), auth.HashToken(token), ticketHash, expiresAt)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, invalidLinkMessage)
			return
		}
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	writeJSON(w, http.StatusOK, types.AuthSetupClaimResponse{
		Kind:        inv.Kind,
		Username:    inv.User.Username,
		Email:       inv.User.Email,
		DisplayName: inv.User.DisplayName,
		Ticket:      ticket,
		ExpiresAt:   expiresAt.Format(time.RFC3339),
	})
}

// handleAuthSetupComplete sets the password with a ticket from
// handleAuthSetupClaim, signs the user out of every other session, and signs
// them in here. For a user with TOTP on it changes nothing yet: it returns a
// reset challenge, and the new password and display name are applied only
// when that challenge is passed at /auth/2fa/verify. An admin whose only
// method is email gets a sign-in challenge instead of a session.
func (s *Server) handleAuthSetupComplete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Ticket      string  `json:"ticket"`
		Password    string  `json:"password"`
		DisplayName *string `json:"display_name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Ticket = strings.TrimSpace(req.Ticket)
	if req.Ticket == "" {
		writeError(w, http.StatusNotFound, invalidLinkMessage)
		return
	}
	if len(req.Password) < 8 {
		writeError(w, http.StatusBadRequest, "password must be at least 8 characters")
		return
	}

	pwHash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to hash password")
		return
	}

	// A challenge token is made up front. The store uses it only if the user
	// has TOTP on, in the same transaction that spends the link.
	chToken, chHash, err := auth.GenerateToken("glc_")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start two-factor sign-in")
		return
	}
	chExpires := time.Now().UTC().Add(challengeTTL)
	res, err := s.store.CompleteAuthClaimOrChallenge(r.Context(), auth.HashToken(req.Ticket), pwHash, req.DisplayName,
		store.PendingResetChallenge{TokenHash: chHash, ExpiresAt: chExpires})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, invalidLinkMessage)
			return
		}
		writeStoreError(w, err)
		return
	}
	user := res.User

	// A user with an authenticator app must pass it before the password
	// changes and before getting a session. Email codes are not offered: the
	// link already proved the inbox, so email would not be a second factor.
	if res.Deferred {
		st, err := s.twoFactorStatus(r.Context(), user)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal server error")
			return
		}
		writeChallenge(w, chToken, challengeMethods(st, store.ChallengeReset), chExpires, nil)
		return
	}

	// The password is saved, but an admin still needs a second factor to
	// get a full session, as at login.
	lifetime := sessionDuration
	if user.Role == "admin" {
		st, err := s.twoFactorStatus(r.Context(), user)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal server error")
			return
		}
		if st.Enabled() {
			s.startSignInChallenge(w, r, user, st, store.ChallengeLogin)
			return
		}
		if st.SetupRequired {
			lifetime = setupSessionDuration
		}
	}
	if err := s.createAndSetSessionFor(w, r, user.ID, lifetime); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create session")
		return
	}

	writeJSON(w, http.StatusOK, types.UserResponse{User: user})
}

// handleAuthForgotPassword emails a password reset link. The reply is the
// same whether or not the account exists, so it cannot be used to find
// accounts. One account gets at most one reset email per resetCooldown.
func (s *Server) handleAuthForgotPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Login string `json:"login"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	login := strings.TrimSpace(req.Login)
	if login == "" {
		writeError(w, http.StatusBadRequest, "enter your username or email")
		return
	}

	// The lookup and token write run after the reply, so the reply takes
	// as long for unknown accounts as for real ones.
	s.runInBackground(r, "forgot password", func(ctx context.Context) {
		s.queuePasswordReset(ctx, login)
	})
	writeJSON(w, http.StatusOK, types.ForgotPasswordResponse{
		OK:      true,
		Message: "If an account matches, we sent it an email with a link to reset the password.",
	})
}

// queuePasswordReset creates a reset link for login and queues the email.
// It runs as a background job after the reply is sent. Errors are logged,
// never returned.
func (s *Server) queuePasswordReset(ctx context.Context, login string) {
	if !s.mailer.Enabled() {
		return
	}
	user, err := s.store.GetUserByIdentifier(ctx, login)
	if err != nil || user == nil || !user.IsActive || !deliverable(user.Email) {
		return
	}
	recent, err := s.store.HasRecentAuthToken(ctx, user.ID, store.AuthTokenReset, time.Now().UTC().Add(-resetCooldown))
	if err != nil || recent {
		return
	}
	plaintext, hash, err := auth.GenerateToken("glr_")
	if err != nil {
		return
	}
	if _, err := s.store.CreateAuthToken(ctx, user.ID, store.AuthTokenReset, hash, time.Now().UTC().Add(resetDuration)); err != nil {
		log.Printf("forgot password: create reset token for user %d: %v", user.ID, err)
		return
	}
	// Queue instead of sending inline, so this job does not wait on the
	// mail provider.
	s.mailer.Enqueue(s.authLinkEmail(user, store.AuthTokenReset, plaintext, resetDuration, false))
}

func (s *Server) handleAuthChangePassword(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}
	userKey := accountKeyForUser(user.ID)
	if !s.changePasswordLimiter.Allow(userKey) {
		writeError(w, http.StatusTooManyRequests, tooManyRequestsMessage)
		return
	}

	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.NewPassword) < 8 {
		writeError(w, http.StatusBadRequest, "new password must be at least 8 characters")
		return
	}

	// Re-fetch user with password hash to verify current_password.
	fullUser, err := s.store.GetUserByID(r.Context(), user.ID, true)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	// The current password counts against the same per-account failure
	// limit as login and Git HTTP Basic auth.
	release, ok := s.passwords.accountFailures.Reserve(userKey)
	if !ok {
		writeError(w, http.StatusTooManyRequests, tooManyRequestsMessage)
		return
	}
	if fullUser.PasswordHash == "" || !s.passwords.verify(req.CurrentPassword, fullUser.PasswordHash) {
		writeError(w, http.StatusBadRequest, "current password is incorrect")
		return
	}
	release()

	newHash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to hash password")
		return
	}

	if err := s.store.UpdateUserPassword(r.Context(), user.ID, newHash, false); err != nil {
		writeStoreError(w, err)
		return
	}

	// Invalidate all existing sessions and re-issue a fresh session cookie if using session auth.
	// A token request gets none, even with a made-up cookie next to it: a
	// token and a password must not add up to a session without two-factor.
	_ = s.store.DeleteUserSessions(r.Context(), user.ID)
	if currentSessionHash(r) != "" {
		_ = s.createAndSetSession(w, r, user.ID)
	}

	writeJSON(w, http.StatusOK, types.OKResponse{OK: true})
}
