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
)

// totpContext binds an encrypted TOTP secret to its user, so a ciphertext
// copied to another user's row does not decrypt.
func totpContext(userID int64) string {
	return fmt.Sprintf("totp:%d", userID)
}

// challengeMethods lists the methods that can finish a challenge of purpose
// for a user with status st. A reset challenge never offers email: the reset
// link already proved the inbox, so email would not be a second factor.
func challengeMethods(st store.TwoFactorStatus, purpose string) []string {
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
	return s.mailer.Enabled() && user != nil && deliverable(user.Email)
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
	return s.SendTwoFactorCode(sendCtx, user, code, emailCodeTTL)
}

// startSignInChallenge answers a correct password for a user with
// two-factor on. It sets no cookie. If email is the only method,
// it sends the email code right away.
func (s *Server) startSignInChallenge(w http.ResponseWriter, r *http.Request, user *store.User, st store.TwoFactorStatus, purpose string) {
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
	st, err := s.store.GetTwoFactorStatus(r.Context(), ch.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	if !hasMethod(challengeMethods(st, ch.Purpose), methodEmail) {
		writeError(w, http.StatusBadRequest, "email codes are not a method for this sign-in")
		return
	}
	user, err := s.store.GetUserByID(r.Context(), ch.UserID, true)
	if err != nil {
		writeStoreError(w, err)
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
	st, err := s.store.GetTwoFactorStatus(ctx, ch.UserID)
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
	user, err := s.store.GetUserByID(ctx, ch.UserID, true)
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

// passwordMatches re-reads the user and checks password against its hash.
func (s *Server) passwordMatches(ctx context.Context, userID int64, password string) (bool, error) {
	full, err := s.store.GetUserByID(ctx, userID, true)
	if err != nil {
		return false, err
	}
	return full.PasswordHash != "" && auth.VerifyPassword(password, full.PasswordHash), nil
}

// checkPasswordOrFail writes 401 for a wrong password.
func (s *Server) checkPasswordOrFail(w http.ResponseWriter, r *http.Request, userID int64, password string) bool {
	ok, err := s.passwordMatches(r.Context(), userID, password)
	if err != nil {
		writeStoreError(w, err)
		return false
	}
	if !ok {
		writeError(w, http.StatusUnauthorized, wrongPasswordMessage)
		return false
	}
	return true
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
	st, err := s.store.GetTwoFactorStatus(r.Context(), user.ID)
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
	})
}

// handleTOTPSetup creates a pending TOTP secret and returns it for the
// authenticator app. TOTP stays off until the user confirms a code.
func (s *Server) handleTOTPSetup(w http.ResponseWriter, r *http.Request) {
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
	if s.secretBox == nil {
		writeError(w, http.StatusServiceUnavailable, totpUnavailableMsg)
		return
	}
	if !s.checkPasswordOrFail(w, r, user.ID, req.Password) {
		return
	}
	st, err := s.store.GetTwoFactorStatus(r.Context(), user.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if st.TOTPEnabled {
		writeError(w, http.StatusConflict, "an authenticator app is already set up")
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
	st, err := s.store.GetTwoFactorStatus(r.Context(), user.ID)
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
	step, ok := auth.VerifyTOTP(string(secret), req.Code, time.Now())
	if !ok {
		writeError(w, http.StatusBadRequest, invalidCodeMessage)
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

// requireTOTPProof checks the password and a TOTP or recovery code of a user
// with TOTP on. It writes the error response and returns false on failure.
func (s *Server) requireTOTPProof(w http.ResponseWriter, r *http.Request, user *store.User, password, code string) bool {
	st, err := s.store.GetTwoFactorStatus(r.Context(), user.ID)
	if err != nil {
		writeStoreError(w, err)
		return false
	}
	if !st.TOTPEnabled {
		writeError(w, http.StatusConflict, "no authenticator app is set up")
		return false
	}
	if !s.checkPasswordOrFail(w, r, user.ID, password) {
		return false
	}
	ok, err := s.checkSecondFactor(r.Context(), user.ID, code)
	if errors.Is(err, errTOTPUnavailable) {
		writeError(w, http.StatusServiceUnavailable, totpUnavailableMsg)
		return false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal server error")
		return false
	}
	if !ok {
		writeError(w, http.StatusBadRequest, invalidCodeMessage)
		return false
	}
	return true
}

// handleTOTPDisable turns TOTP off. It needs the password and a TOTP or
// recovery code.
func (s *Server) handleTOTPDisable(w http.ResponseWriter, r *http.Request) {
	user, ok := requireSession(w, r)
	if !ok {
		return
	}
	var req struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if !s.requireTOTPProof(w, r, user, req.Password, req.Code) {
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
	var req struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if !s.requireTOTPProof(w, r, user, req.Password, req.Code) {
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
// email two-factor on, which proves the inbox works.
func (s *Server) handleEmailTwoFactorSetup(w http.ResponseWriter, r *http.Request) {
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
	full, err := s.store.GetUserByID(r.Context(), user.ID, true)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if !s.emailAvailable(full) {
		writeError(w, http.StatusServiceUnavailable, emailUnavailableMsg)
		return
	}
	if !s.checkPasswordOrFail(w, r, user.ID, req.Password) {
		return
	}
	st, err := s.store.GetTwoFactorStatus(r.Context(), user.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if st.EmailEnabled {
		writeError(w, http.StatusConflict, "email codes are already on")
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
// password.
func (s *Server) handleEmailTwoFactorDisable(w http.ResponseWriter, r *http.Request) {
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
	st, err := s.store.GetTwoFactorStatus(r.Context(), user.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if !st.EmailEnabled {
		writeError(w, http.StatusConflict, "email codes are not on")
		return
	}
	if !s.checkPasswordOrFail(w, r, user.ID, req.Password) {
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
	if _, ok := requireAdmin(w, r); !ok {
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
