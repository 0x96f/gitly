package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"gitly/internal/api/types"
	"gitly/internal/auth"
	"gitly/internal/mail"
	"gitly/internal/store"
)

// Two-factor sign-in settings.
const (
	challengeTTL         = 10 * time.Minute
	maxChallengeAttempts = 5
	emailCodeTTL         = 10 * time.Minute
	emailResendCooldown  = 60 * time.Second
	pendingTOTPTTL       = 15 * time.Minute
	recoveryCodeCount    = 10
)

// Two-factor method names used in requests and responses.
const (
	methodTOTP     = "totp"
	methodRecovery = "recovery"
	methodEmail    = "email"
)

const (
	deadChallengeMessage   = "this sign-in attempt expired, sign in again"
	tooManyAttemptsMessage = "too many attempts, try again later"
	invalidCodeMessage     = "invalid code"
	totpUnavailableMsg     = "authenticator apps are not configured on this server"
	emailUnavailableMsg    = "email codes are not available for this account"
	needSessionMessage     = "this action needs a browser session"
	wrongPasswordMessage   = "password is incorrect"
	emailSendFailedMessage = "could not send the email, try again later"
	deadStepUpMessage      = "this confirmation code expired, request a new one"
	stepUpEmailFailedMsg   = "could not email you a code, ask an admin to reset your two-factor sign-in"
	lastAdminMethodMessage = "admins need two-factor sign-in, so the last method cannot be turned off"
)

// twoFactorStatus is the two-factor state of a user after the admin rule: an
// admin always has email codes on unless they have TOTP on.
type twoFactorStatus struct {
	store.TwoFactorStatus
	// Required means the user may not turn their last method off.
	Required bool
	// SetupRequired means the user needs a second factor but has none, and
	// email codes are not available. They must set up TOTP first.
	SetupRequired bool
}

// effectiveTwoFactor returns the two-factor state of user. Use it instead of
// Store.GetTwoFactorStatus, which does not know the admin rule. The rule is
// computed from the role on each call and never stored. user must be loaded
// with private fields, because the email address decides the result.
func effectiveTwoFactor(ctx context.Context, st *store.Store, mailer *mail.Mailer, user *store.User) (twoFactorStatus, error) {
	stored, err := st.GetTwoFactorStatus(ctx, user.ID)
	if err != nil {
		return twoFactorStatus{}, err
	}
	eff := twoFactorStatus{TwoFactorStatus: stored, Required: user.Role == "admin"}
	if eff.Required && !eff.TOTPEnabled {
		if canEmailCodes(mailer, user) {
			eff.EmailEnabled = true
		} else if !eff.EmailEnabled {
			eff.SetupRequired = true
		}
	}
	return eff, nil
}

func (s *Server) twoFactorStatus(ctx context.Context, user *store.User) (twoFactorStatus, error) {
	return effectiveTwoFactor(ctx, s.store, s.mailer, user)
}

// sessionNeedsSetup reports whether this request comes from the cookie
// session of an admin who has no second factor and cannot get email codes.
// Such a session may only be used to set up TOTP. Most requests need no
// query, because the role and the address are already loaded.
func (s *Server) sessionNeedsSetup(r *http.Request) (bool, error) {
	user := currentUser(r)
	if user == nil || user.Role != "admin" || s.emailAvailable(user) {
		return false, nil
	}
	if _, isPAT := currentPATScopes(r); isPAT {
		return false, nil
	}
	st, err := s.twoFactorStatus(r.Context(), user)
	return st.SetupRequired, err
}

// totpContext binds an encrypted TOTP secret to its user, so a ciphertext
// copied to another user's row does not decrypt.
func totpContext(userID int64) string {
	return fmt.Sprintf("totp:%d", userID)
}

// challengeMethods lists the methods that can finish a challenge of purpose
// for a user with status st. A reset challenge never offers email: the reset
// link already proved the inbox, so email would not be a second factor.
func challengeMethods(st twoFactorStatus, purpose string) []string {
	methods := []string{}
	if st.TOTPEnabled {
		methods = append(methods, methodTOTP, methodRecovery)
	}
	if st.EmailEnabled && purpose == store.ChallengeLogin {
		methods = append(methods, methodEmail)
	}
	return methods
}

func hasMethod(methods []string, m string) bool {
	for _, x := range methods {
		if x == m {
			return true
		}
	}
	return false
}

// emailAvailable reports whether the server can email user a code.
func (s *Server) emailAvailable(user *store.User) bool {
	return canEmailCodes(s.mailer, user)
}

func canEmailCodes(mailer *mail.Mailer, user *store.User) bool {
	return mailer.Enabled() && user != nil && deliverable(user.Email)
}

// createChallenge stores a new challenge and returns its plaintext token,
// the token hash, the stored row, and its expiry.
func (s *Server) createChallenge(ctx context.Context, userID int64, purpose string) (token, tokenHash string, ch *store.TwoFactorChallenge, expiresAt time.Time, err error) {
	token, tokenHash, err = auth.GenerateToken("glc_")
	if err != nil {
		return "", "", nil, time.Time{}, err
	}
	expiresAt = time.Now().UTC().Add(challengeTTL)
	if err := s.store.CreateTwoFactorChallenge(ctx, userID, purpose, tokenHash, expiresAt); err != nil {
		return "", "", nil, time.Time{}, err
	}
	ch, err = s.store.GetTwoFactorChallenge(ctx, tokenHash, maxChallengeAttempts)
	if err != nil {
		return "", "", nil, time.Time{}, err
	}
	return token, tokenHash, ch, expiresAt, nil
}

// sendChallengeEmail emails user a new code for challenge ch. Only a hash of
// the code, bound to the challenge token, is stored.
func (s *Server) sendChallengeEmail(ctx context.Context, user *store.User, ch *store.TwoFactorChallenge, tokenHash string) error {
	code, err := auth.GenerateEmailCode()
	if err != nil {
		return err
	}
	if err := s.store.SetChallengeEmailCode(ctx, ch.ID, auth.HashChallengeCode(tokenHash, code), time.Now().UTC().Add(emailCodeTTL)); err != nil {
		return err
	}
	sendCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if ch.Purpose == store.ChallengeLogin {
		return s.SendTwoFactorCode(sendCtx, user, code, emailCodeTTL)
	}
	return s.SendSecurityCode(sendCtx, user, code, emailCodeTTL)
}

// startSignInChallenge answers a correct password for a user with
// two-factor on. It sets no cookie. If email is the only method,
// it sends the email code right away.
func (s *Server) startSignInChallenge(w http.ResponseWriter, r *http.Request, user *store.User, st twoFactorStatus, purpose string) {
	token, tokenHash, ch, expiresAt, err := s.createChallenge(r.Context(), user.ID, purpose)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start two-factor sign-in")
		return
	}
	methods := challengeMethods(st, purpose)
	var emailSent *bool
	if len(methods) == 1 && methods[0] == methodEmail {
		sent := false
		if err := s.sendChallengeEmail(r.Context(), user, ch, tokenHash); err != nil {
			log.Printf("two-factor: email code for user %d failed: %v", user.ID, err)
		} else {
			sent = true
		}
		emailSent = &sent
	}
	writeChallenge(w, token, methods, expiresAt, emailSent)
}

// writeChallenge writes the reply that asks the client for a second factor.
// email_sent is included only when emailSent is not nil.
func writeChallenge(w http.ResponseWriter, token string, methods []string, expiresAt time.Time, emailSent *bool) {
	writeJSON(w, http.StatusOK, types.TwoFactorChallengeReply{
		TwoFactorRequired: true,
		Challenge:         token,
		Methods:           methods,
		ExpiresAt:         expiresAt.Format(time.RFC3339),
		EmailSent:         emailSent,
	})
}

// handleTwoFactorEmail sends a new email code for a login challenge.
func (s *Server) handleTwoFactorEmail(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Challenge string `json:"challenge"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	tokenHash := auth.HashToken(strings.TrimSpace(req.Challenge))
	ch, err := s.store.GetTwoFactorChallenge(r.Context(), tokenHash, maxChallengeAttempts)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusGone, deadChallengeMessage)
			return
		}
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	user, err := s.store.GetUserByID(r.Context(), ch.UserID, true)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	st, err := s.twoFactorStatus(r.Context(), user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	if !hasMethod(challengeMethods(st, ch.Purpose), methodEmail) {
		writeError(w, http.StatusBadRequest, "email codes are not a method for this sign-in")
		return
	}
	if !s.emailAvailable(user) {
		writeError(w, http.StatusServiceUnavailable, emailUnavailableMsg)
		return
	}
	if ch.EmailSentAt != "" {
		if sentAt, err := time.Parse(time.RFC3339, ch.EmailSentAt); err == nil && time.Since(sentAt) < emailResendCooldown {
			writeError(w, http.StatusTooManyRequests, "wait before requesting another code")
			return
		}
	}
	if err := s.sendChallengeEmail(r.Context(), user, ch, tokenHash); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusGone, deadChallengeMessage)
			return
		}
		log.Printf("two-factor: email code for user %d failed: %v", user.ID, err)
		writeError(w, http.StatusServiceUnavailable, emailSendFailedMessage)
		return
	}
	writeJSON(w, http.StatusOK, types.OKResponse{OK: true})
}

// checkTOTP checks a TOTP code for userID and records its time step, so the
// same code cannot be used twice. A replayed code counts as wrong.
func (s *Server) checkTOTP(ctx context.Context, userID int64, code string) (bool, error) {
	if s.secretBox == nil {
		return false, errTOTPUnavailable
	}
	enc, err := s.store.GetTOTPSecret(ctx, userID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	secret, err := s.secretBox.Open(enc, totpContext(userID))
	if err != nil {
		return false, err
	}
	step, ok := auth.VerifyTOTP(string(secret), code, time.Now())
	if !ok {
		return false, nil
	}
	return s.store.AdvanceTOTPStep(ctx, userID, step)
}

var errTOTPUnavailable = errors.New("totp unavailable")

// checkSecondFactor checks code as a TOTP code if it looks like one, and as
// a recovery code otherwise. It is used by settings that need proof of the
// second factor of a user with TOTP on.
func (s *Server) checkSecondFactor(ctx context.Context, userID int64, code string) (bool, error) {
	code = strings.TrimSpace(code)
	if isSixDigits(code) {
		return s.checkTOTP(ctx, userID, code)
	}
	if code == "" {
		return false, nil
	}
	return s.store.UseRecoveryCode(ctx, userID, auth.HashRecoveryCode(code))
}

func isSixDigits(s string) bool {
	if len(s) != 6 {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// handleTwoFactorVerify finishes a login or reset challenge with a code and
// signs the user in.
func (s *Server) handleTwoFactorVerify(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Challenge string `json:"challenge"`
		Method    string `json:"method"`
		Code      string `json:"code"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	tokenHash := auth.HashToken(strings.TrimSpace(req.Challenge))

	// Look the challenge up first, without using an attempt, so a request
	// with a method this challenge does not offer costs nothing.
	ch, err := s.store.GetTwoFactorChallenge(ctx, tokenHash, maxChallengeAttempts)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusGone, deadChallengeMessage)
			return
		}
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	if ch.Purpose != store.ChallengeLogin && ch.Purpose != store.ChallengeReset {
		writeError(w, http.StatusBadRequest, "this challenge cannot be used to sign in")
		return
	}
	user, err := s.store.GetUserByID(ctx, ch.UserID, true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	st, err := s.twoFactorStatus(ctx, user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	if !hasMethod(challengeMethods(st, ch.Purpose), req.Method) {
		writeError(w, http.StatusBadRequest, "this sign-in method is not available")
		return
	}
	if req.Method == methodTOTP && s.secretBox == nil {
		writeError(w, http.StatusServiceUnavailable, totpUnavailableMsg)
		return
	}

	// Use up an attempt before checking the code, so parallel guesses cannot
	// get past maxChallengeAttempts.
	ch, err = s.store.ReserveChallengeAttempt(ctx, tokenHash, maxChallengeAttempts)
	if err != nil {
		writeReserveError(w, err)
		return
	}

	var ok bool
	switch req.Method {
	case methodTOTP:
		ok, err = s.checkTOTP(ctx, ch.UserID, req.Code)
	case methodRecovery:
		if strings.TrimSpace(req.Code) != "" {
			ok, err = s.store.UseRecoveryCode(ctx, ch.UserID, auth.HashRecoveryCode(req.Code))
		}
	case methodEmail:
		ok = emailCodeMatches(ch, tokenHash, req.Code)
	}
	if err != nil {
		log.Printf("two-factor: check %s code for user %d: %v", req.Method, ch.UserID, err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	if !ok {
		writeError(w, http.StatusUnauthorized, invalidCodeMessage)
		return
	}

	// Only one request can finish a challenge. A reset challenge also
	// applies the new password from the reset form now, and signs the user
	// out everywhere, in the same transaction.
	if ch.Purpose == store.ChallengeReset {
		_, err = s.store.FinishResetChallenge(ctx, ch.ID)
	} else {
		err = s.store.ConsumeTwoFactorChallenge(ctx, ch.ID)
	}
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusGone, deadChallengeMessage)
			return
		}
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	// Load the user again: finishing a reset may have changed them.
	user, err = s.store.GetUserByID(ctx, ch.UserID, true)
	if err != nil || !user.IsActive {
		writeError(w, http.StatusGone, deadChallengeMessage)
		return
	}
	if err := s.createAndSetSession(w, r, user.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create session")
		return
	}
	writeJSON(w, http.StatusOK, types.UserResponse{User: user})
}

// writeReserveError answers a failed ReserveChallengeAttempt. A user over
// the per-account limit gets 429, and a dead challenge gets 410.
func writeReserveError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrTooManyAttempts):
		writeError(w, http.StatusTooManyRequests, tooManyAttemptsMessage)
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusGone, deadChallengeMessage)
	default:
		writeError(w, http.StatusInternalServerError, "internal server error")
	}
}

// emailCodeMatches reports whether code is the unexpired email code of ch.
func emailCodeMatches(ch *store.TwoFactorChallenge, tokenHash, code string) bool {
	if ch.EmailCodeHash == "" || strings.TrimSpace(code) == "" {
		return false
	}
	exp, err := time.Parse(time.RFC3339, ch.EmailCodeExpiresAt)
	if err != nil || !time.Now().Before(exp) {
		return false
	}
	return auth.CodesEqual(auth.HashChallengeCode(tokenHash, code), ch.EmailCodeHash)
}

// requireSession returns the signed-in user of a cookie session. It refuses
// personal access tokens with 403. Two-factor settings, credential management,
// and admin routes use it, so a leaked token cannot turn the second factor
// off, mint credentials, or act as an admin.
func requireSession(w http.ResponseWriter, r *http.Request) (*store.User, bool) {
	user, ok := requireUser(w, r)
	if !ok {
		return nil, false
	}
	if _, isPAT := currentPATScopes(r); isPAT {
		writeError(w, http.StatusForbidden, needSessionMessage)
		return nil, false
	}
	return user, true
}

// checkPasswordOrFail re-reads the user and checks password against its hash.
// It counts against the same per-account failure limit as login, so a stolen
// session gives no extra guesses. It writes 401 for a wrong password and 429
// over the limit.
func (s *Server) checkPasswordOrFail(w http.ResponseWriter, r *http.Request, userID int64, password string) bool {
	full, err := s.store.GetUserByID(r.Context(), userID, true)
	if err != nil {
		writeStoreError(w, err)
		return false
	}
	// Take the slot before the check, so parallel guesses cannot go over
	// the limit. A right password gives it back.
	release, ok := s.passwords.accountFailures.Reserve(accountKeyForUser(userID))
	if !ok {
		writeError(w, http.StatusTooManyRequests, tooManyRequestsMessage)
		return false
	}
	if full.PasswordHash == "" || !s.passwords.verify(password, full.PasswordHash) {
		writeError(w, http.StatusUnauthorized, wrongPasswordMessage)
		return false
	}
	release()
	return true
}

// factorProof is the part of a request body that proves who the user is:
// the password, plus a code from a factor that is already on. Challenge is
// the token from handleStepUpEmail and goes with an emailed code only.
type factorProof struct {
	Password  string `json:"password"`
	Code      string `json:"code"`
	Challenge string `json:"challenge"`
}

// requireFactorProof checks the password and then a factor that is already
// on. It writes the error response and returns false on failure.
//   - No factor on: the password is enough.
//   - TOTP on: a TOTP or recovery code. An emailed code is not accepted.
//   - Only email on: a code emailed for a step_up challenge.
func (s *Server) requireFactorProof(w http.ResponseWriter, r *http.Request, user *store.User, proof factorProof) bool {
	if !s.checkPasswordOrFail(w, r, user.ID, proof.Password) {
		return false
	}
	st, err := s.twoFactorStatus(r.Context(), user)
	if err != nil {
		writeStoreError(w, err)
		return false
	}
	switch {
	case st.TOTPEnabled:
		code := strings.TrimSpace(proof.Code)
		if code == "" {
			writeError(w, http.StatusBadRequest, invalidCodeMessage)
			return false
		}
		// Refuse before using up an attempt, so a missing server key does
		// not count as a failed code. Recovery codes work without the key.
		if s.secretBox == nil && isSixDigits(code) {
			writeError(w, http.StatusServiceUnavailable, totpUnavailableMsg)
			return false
		}
		return s.countedCodeCheck(w, r, user.ID, func() (bool, error) {
			return s.checkSecondFactor(r.Context(), user.ID, code)
		})
	case st.EmailEnabled:
		return s.checkStepUpEmail(w, r, user.ID, proof)
	default:
		return true
	}
}

// countedCodeCheck runs check, which tests one code of userID, and counts a
// wrong code against the user's failed-code limit shared with sign-in. The
// limit counts attempts on challenges, so it makes a step_up challenge that
// only the server knows. It writes the error response and returns false when
// the code is wrong or the user is over the limit.
func (s *Server) countedCodeCheck(w http.ResponseWriter, r *http.Request, userID int64, check func() (bool, error)) bool {
	ctx := r.Context()
	_, tokenHash, ch, _, err := s.createChallenge(ctx, userID, store.ChallengeStepUp)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal server error")
		return false
	}
	if _, err := s.store.ReserveChallengeAttempt(ctx, tokenHash, maxChallengeAttempts); err != nil {
		writeReserveError(w, err)
		return false
	}
	ok, err := check()
	if err != nil {
		// The server failed, not the user. A used challenge does not count
		// as a failure, so give the attempt back that way.
		_ = s.store.ConsumeTwoFactorChallenge(ctx, ch.ID)
		log.Printf("two-factor: check code for user %d: %v", userID, err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return false
	}
	if !ok {
		writeError(w, http.StatusBadRequest, invalidCodeMessage)
		return false
	}
	if err := s.store.ConsumeTwoFactorChallenge(ctx, ch.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal server error")
		return false
	}
	return true
}

// checkStepUpEmail checks a code from handleStepUpEmail and uses up its
// challenge.
func (s *Server) checkStepUpEmail(w http.ResponseWriter, r *http.Request, userID int64, proof factorProof) bool {
	ctx := r.Context()
	tokenHash := auth.HashToken(strings.TrimSpace(proof.Challenge))
	ch, err := s.store.GetTwoFactorChallenge(ctx, tokenHash, maxChallengeAttempts)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusInternalServerError, "internal server error")
		return false
	}
	// Another user's challenge, or one for another purpose, looks dead
	// here and loses no attempt.
	if err != nil || ch.UserID != userID || ch.Purpose != store.ChallengeStepUp {
		writeError(w, http.StatusGone, deadStepUpMessage)
		return false
	}
	if strings.TrimSpace(proof.Code) == "" {
		writeError(w, http.StatusBadRequest, invalidCodeMessage)
		return false
	}
	// Use up an attempt before the check, so parallel guesses cannot go
	// over the limits.
	ch, err = s.store.ReserveChallengeAttempt(ctx, tokenHash, maxChallengeAttempts)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusGone, deadStepUpMessage)
		return false
	}
	if err != nil {
		writeReserveError(w, err)
		return false
	}
	if !emailCodeMatches(ch, tokenHash, proof.Code) {
		writeError(w, http.StatusBadRequest, invalidCodeMessage)
		return false
	}
	// Only one request can use a challenge.
	if err := s.store.ConsumeTwoFactorChallenge(ctx, ch.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusGone, deadStepUpMessage)
			return false
		}
		writeError(w, http.StatusInternalServerError, "internal server error")
		return false
	}
	return true
}

// handleStepUpEmail emails a code that proves the email factor for
// requireFactorProof. It is only for users whose one factor is email. Anyone
// with TOTP on must use that instead.
func (s *Server) handleStepUpEmail(w http.ResponseWriter, r *http.Request) {
	user, ok := requireSession(w, r)
	if !ok {
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if !s.checkPasswordOrFail(w, r, user.ID, req.Password) {
		return
	}
	st, err := s.twoFactorStatus(r.Context(), user)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if st.TOTPEnabled {
		writeError(w, http.StatusConflict, "use a code from your authenticator app or a recovery code")
		return
	}
	if !st.EmailEnabled {
		writeError(w, http.StatusConflict, "email codes are not on")
		return
	}
	if !s.emailAvailable(user) {
		writeError(w, http.StatusServiceUnavailable, stepUpEmailFailedMsg)
		return
	}
	token, tokenHash, ch, _, err := s.createChallenge(r.Context(), user.ID, store.ChallengeStepUp)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	if err := s.sendChallengeEmail(r.Context(), user, ch, tokenHash); err != nil {
		log.Printf("two-factor: step-up code for user %d failed: %v", user.ID, err)
		writeError(w, http.StatusServiceUnavailable, stepUpEmailFailedMsg)
		return
	}
	writeJSON(w, http.StatusOK, types.TwoFactorChallengeResponse{Challenge: token})
}

// restartSessions signs the user out everywhere and gives this request a
// fresh session, as a password change does.
func (s *Server) restartSessions(w http.ResponseWriter, r *http.Request, userID int64) error {
	if err := s.store.DeleteUserSessions(r.Context(), userID); err != nil {
		return err
	}
	return s.createAndSetSession(w, r, userID)
}

func (s *Server) handleGetTwoFactor(w http.ResponseWriter, r *http.Request) {
	user, ok := requireSession(w, r)
	if !ok {
		return
	}
	st, err := s.twoFactorStatus(r.Context(), user)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.TwoFactorStatus{
		TOTPEnabled:       st.TOTPEnabled,
		EmailEnabled:      st.EmailEnabled,
		RecoveryCodesLeft: st.RecoveryCodesLeft,
		TOTPAvailable:     s.secretBox != nil,
		EmailAvailable:    s.emailAvailable(user),
		Required:          st.Required,
		SetupRequired:     st.SetupRequired,
	})
}

// handleTOTPSetup creates a pending TOTP secret and returns it for the
// authenticator app. TOTP stays off until the user confirms a code. It needs
// the password, and an emailed code when email codes are on.
func (s *Server) handleTOTPSetup(w http.ResponseWriter, r *http.Request) {
	user, ok := requireSession(w, r)
	if !ok {
		return
	}
	var req factorProof
	if !decodeJSON(w, r, &req) {
		return
	}
	if s.secretBox == nil {
		writeError(w, http.StatusServiceUnavailable, totpUnavailableMsg)
		return
	}
	st, err := s.twoFactorStatus(r.Context(), user)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if st.TOTPEnabled {
		writeError(w, http.StatusConflict, "an authenticator app is already set up")
		return
	}
	if !s.requireFactorProof(w, r, user, req) {
		return
	}
	key, err := auth.GenerateTOTPKey(s.cfg.InstanceName, user.Username)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create secret")
		return
	}
	qr, err := auth.TOTPQRCodeDataURI(key)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create QR code")
		return
	}
	enc, err := s.secretBox.Seal([]byte(key.Secret()), totpContext(user.ID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to store secret")
		return
	}
	if err := s.store.SetPendingTOTP(r.Context(), user.ID, enc, time.Now().UTC().Add(pendingTOTPTTL)); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.TOTPSetup{
		Secret: key.Secret(),
		URI:    key.URL(),
		QRCode: qr,
	})
}

// handleTOTPEnable turns TOTP on once the user proves their app has the
// pending secret. It returns new recovery codes, shown only this once.
func (s *Server) handleTOTPEnable(w http.ResponseWriter, r *http.Request) {
	user, ok := requireSession(w, r)
	if !ok {
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if s.secretBox == nil {
		writeError(w, http.StatusServiceUnavailable, totpUnavailableMsg)
		return
	}
	st, err := s.twoFactorStatus(r.Context(), user)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if st.TOTPEnabled {
		writeError(w, http.StatusConflict, "an authenticator app is already set up")
		return
	}
	enc, err := s.store.GetPendingTOTP(r.Context(), user.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "no authenticator setup in progress, start again")
			return
		}
		writeStoreError(w, err)
		return
	}
	secret, err := s.secretBox.Open(enc, totpContext(user.ID))
	if err != nil {
		writeError(w, http.StatusNotFound, "no authenticator setup in progress, start again")
		return
	}
	if strings.TrimSpace(req.Code) == "" {
		writeError(w, http.StatusBadRequest, invalidCodeMessage)
		return
	}
	// Wrong codes count. Without a limit, a stolen session could guess the
	// code of a pending secret and receive the recovery codes.
	var step int64
	if !s.countedCodeCheck(w, r, user.ID, func() (bool, error) {
		var match bool
		step, match = auth.VerifyTOTP(string(secret), req.Code, time.Now())
		return match, nil
	}) {
		return
	}
	codes, hashes, err := auth.GenerateRecoveryCodes(recoveryCodeCount)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create recovery codes")
		return
	}
	// Enable only the secret this code was checked against. If a parallel
	// setup replaced it, the store refuses.
	if err := s.store.EnableTOTP(r.Context(), user.ID, enc, step, hashes); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "no authenticator setup in progress, start again")
			return
		}
		writeStoreError(w, err)
		return
	}
	if err := s.restartSessions(w, r, user.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create session")
		return
	}
	writeJSON(w, http.StatusOK, types.RecoveryCodesResponse{RecoveryCodes: codes})
}

// handleTOTPDisable turns TOTP off. It needs the password and a TOTP or
// recovery code.
func (s *Server) handleTOTPDisable(w http.ResponseWriter, r *http.Request) {
	user, ok := requireSession(w, r)
	if !ok {
		return
	}
	var req factorProof
	if !decodeJSON(w, r, &req) {
		return
	}
	st, err := s.twoFactorStatus(r.Context(), user)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if !st.TOTPEnabled {
		writeError(w, http.StatusConflict, "no authenticator app is set up")
		return
	}
	// Without TOTP an admin falls back to email codes, so those must work.
	// Check before the proof, so a refusal does not use up a code.
	if st.Required && !s.emailAvailable(user) {
		writeError(w, http.StatusConflict, lastAdminMethodMessage)
		return
	}
	if !s.requireFactorProof(w, r, user, req) {
		return
	}
	if err := s.store.DisableTOTP(r.Context(), user.ID); err != nil {
		writeStoreError(w, err)
		return
	}
	if err := s.restartSessions(w, r, user.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create session")
		return
	}
	writeJSON(w, http.StatusOK, types.OKResponse{OK: true})
}

// handleRegenerateRecoveryCodes replaces all recovery codes. It needs the
// password and a TOTP or recovery code.
func (s *Server) handleRegenerateRecoveryCodes(w http.ResponseWriter, r *http.Request) {
	user, ok := requireSession(w, r)
	if !ok {
		return
	}
	var req factorProof
	if !decodeJSON(w, r, &req) {
		return
	}
	st, err := s.twoFactorStatus(r.Context(), user)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if !st.TOTPEnabled {
		writeError(w, http.StatusConflict, "no authenticator app is set up")
		return
	}
	if !s.requireFactorProof(w, r, user, req) {
		return
	}
	codes, hashes, err := auth.GenerateRecoveryCodes(recoveryCodeCount)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create recovery codes")
		return
	}
	if err := s.store.ReplaceRecoveryCodes(r.Context(), user.ID, hashes); err != nil {
		writeStoreError(w, err)
		return
	}
	if err := s.restartSessions(w, r, user.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create session")
		return
	}
	writeJSON(w, http.StatusOK, types.RecoveryCodesResponse{RecoveryCodes: codes})
}

// handleEmailTwoFactorSetup emails a code that the user must enter to turn
// email two-factor on, which proves the inbox works. It needs the password,
// and a TOTP or recovery code when TOTP is on.
func (s *Server) handleEmailTwoFactorSetup(w http.ResponseWriter, r *http.Request) {
	user, ok := requireSession(w, r)
	if !ok {
		return
	}
	var req factorProof
	if !decodeJSON(w, r, &req) {
		return
	}
	full, err := s.store.GetUserByID(r.Context(), user.ID, true)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if !s.emailAvailable(full) {
		writeError(w, http.StatusServiceUnavailable, emailUnavailableMsg)
		return
	}
	st, err := s.twoFactorStatus(r.Context(), user)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if st.EmailEnabled {
		writeError(w, http.StatusConflict, "email codes are already on")
		return
	}
	if !s.requireFactorProof(w, r, user, req) {
		return
	}
	token, tokenHash, ch, _, err := s.createChallenge(r.Context(), user.ID, store.ChallengeEmailEnroll)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start email setup")
		return
	}
	if err := s.sendChallengeEmail(r.Context(), full, ch, tokenHash); err != nil {
		log.Printf("two-factor: email setup code for user %d failed: %v", user.ID, err)
		writeError(w, http.StatusServiceUnavailable, emailSendFailedMessage)
		return
	}
	writeJSON(w, http.StatusOK, types.TwoFactorChallengeResponse{Challenge: token})
}

// handleEmailTwoFactorEnable turns email two-factor on with the code from
// handleEmailTwoFactorSetup.
func (s *Server) handleEmailTwoFactorEnable(w http.ResponseWriter, r *http.Request) {
	user, ok := requireSession(w, r)
	if !ok {
		return
	}
	var req struct {
		Challenge string `json:"challenge"`
		Code      string `json:"code"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	tokenHash := auth.HashToken(strings.TrimSpace(req.Challenge))
	ch, err := s.store.GetTwoFactorChallenge(ctx, tokenHash, maxChallengeAttempts)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusGone, deadChallengeMessage)
			return
		}
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	// Another user's challenge, or one for signing in, looks dead here.
	if ch.UserID != user.ID || ch.Purpose != store.ChallengeEmailEnroll {
		writeError(w, http.StatusGone, deadChallengeMessage)
		return
	}
	ch, err = s.store.ReserveChallengeAttempt(ctx, tokenHash, maxChallengeAttempts)
	if err != nil {
		writeReserveError(w, err)
		return
	}
	if !emailCodeMatches(ch, tokenHash, req.Code) {
		writeError(w, http.StatusUnauthorized, invalidCodeMessage)
		return
	}
	if err := s.store.ConsumeTwoFactorChallenge(ctx, ch.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusGone, deadChallengeMessage)
			return
		}
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	if err := s.store.SetEmailTwoFactor(ctx, user.ID, true); err != nil {
		writeStoreError(w, err)
		return
	}
	if err := s.restartSessions(w, r, user.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create session")
		return
	}
	writeJSON(w, http.StatusOK, types.OKResponse{OK: true})
}

// handleEmailTwoFactorDisable turns email two-factor off. It needs the
// password and proof of a factor that is on.
func (s *Server) handleEmailTwoFactorDisable(w http.ResponseWriter, r *http.Request) {
	user, ok := requireSession(w, r)
	if !ok {
		return
	}
	var req factorProof
	if !decodeJSON(w, r, &req) {
		return
	}
	st, err := s.twoFactorStatus(r.Context(), user)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if !st.EmailEnabled {
		writeError(w, http.StatusConflict, "email codes are not on")
		return
	}
	// Email codes stay on by rule for an admin without TOTP.
	if st.Required && !st.TOTPEnabled {
		writeError(w, http.StatusConflict, lastAdminMethodMessage)
		return
	}
	if !s.requireFactorProof(w, r, user, req) {
		return
	}
	if err := s.store.SetEmailTwoFactor(r.Context(), user.ID, false); err != nil {
		writeStoreError(w, err)
		return
	}
	if err := s.restartSessions(w, r, user.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create session")
		return
	}
	writeJSON(w, http.StatusOK, types.OKResponse{OK: true})
}

// handleAdminResetTwoFactor turns off every two-factor method of a user who
// lost their second factor, and signs them out everywhere.
func (s *Server) handleAdminResetTwoFactor(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireConfirmedAdmin(w, r); !ok {
		return
	}
	targetID, ok := parsePathInt64(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid user id")
		return
	}
	if _, err := s.store.GetUserByID(r.Context(), targetID, false); err != nil {
		writeStoreError(w, err)
		return
	}
	if err := s.store.ResetTwoFactor(r.Context(), targetID); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.OKResponse{OK: true})
}
