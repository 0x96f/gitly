package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Two-factor challenge purposes.
const (
	ChallengeLogin       = "login"
	ChallengeReset       = "reset"
	ChallengeEmailEnroll = "email_enroll"
	// ChallengeStepUp proves a factor that is already on, for a signed-in
	// user who changes security settings. It never signs anyone in.
	ChallengeStepUp = "step_up"
)

// TwoFactorStatus is the two-factor state of one user.
type TwoFactorStatus struct {
	TOTPEnabled       bool `json:"totp_enabled"`
	EmailEnabled      bool `json:"email_enabled"`
	RecoveryCodesLeft int  `json:"recovery_codes_left"`
}

// Enabled reports whether any two-factor method is on.
func (s TwoFactorStatus) Enabled() bool {
	return s.TOTPEnabled || s.EmailEnabled
}

// TwoFactorChallenge is a live challenge. Hashes are never sent to clients.
type TwoFactorChallenge struct {
	ID                 int64
	UserID             int64
	Purpose            string
	EmailCodeHash      string
	EmailCodeExpiresAt string
	EmailSentAt        string
	Attempts           int
	ExpiresAt          string
}

// GetTwoFactorStatus returns the two-factor state of userID. A user with no
// row has everything off.
func (s *Store) GetTwoFactorStatus(ctx context.Context, userID int64) (TwoFactorStatus, error) {
	var st TwoFactorStatus
	var totpOn, emailOn int
	err := s.db.QueryRowContext(ctx, `
		SELECT
			COALESCE((SELECT totp_enabled_at IS NOT NULL FROM user_two_factor WHERE user_id = ?), 0),
			COALESCE((SELECT email_enabled_at IS NOT NULL FROM user_two_factor WHERE user_id = ?), 0),
			(SELECT COUNT(*) FROM two_factor_recovery_codes WHERE user_id = ? AND used_at IS NULL)`,
		userID, userID, userID,
	).Scan(&totpOn, &emailOn, &st.RecoveryCodesLeft)
	if err != nil {
		return TwoFactorStatus{}, fmt.Errorf("get two-factor status: %w", err)
	}
	st.TOTPEnabled = intToBool(totpOn)
	st.EmailEnabled = intToBool(emailOn)
	return st, nil
}

// ensureTwoFactorRow creates the user's settings row if it does not exist.
func ensureTwoFactorRow(ctx context.Context, q interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, userID int64) error {
	_, err := q.ExecContext(ctx, `
		INSERT INTO user_two_factor (user_id, updated_at) VALUES (?, ?)
		ON CONFLICT(user_id) DO NOTHING`, userID, nowUTC())
	if err != nil {
		return fmt.Errorf("create two-factor row: %w", err)
	}
	return nil
}

// SetPendingTOTP stores an encrypted secret that is waiting for the user to
// confirm it with a code. It replaces any earlier pending secret.
func (s *Store) SetPendingTOTP(ctx context.Context, userID int64, encSecret []byte, expiresAt time.Time) error {
	if err := ensureTwoFactorRow(ctx, s.db, userID); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE user_two_factor
		SET totp_pending_secret = ?, totp_pending_expires_at = ?, updated_at = ?
		WHERE user_id = ?`,
		encSecret, formatTimeUTC(expiresAt), nowUTC(), userID)
	if err != nil {
		return fmt.Errorf("set pending totp: %w", err)
	}
	return nil
}

// GetPendingTOTP returns the unexpired pending secret, or ErrNotFound.
func (s *Store) GetPendingTOTP(ctx context.Context, userID int64) ([]byte, error) {
	var enc []byte
	err := s.db.QueryRowContext(ctx, `
		SELECT totp_pending_secret FROM user_two_factor
		WHERE user_id = ? AND totp_pending_secret IS NOT NULL AND totp_pending_expires_at > ?`,
		userID, nowUTC()).Scan(&enc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get pending totp: %w", err)
	}
	return enc, nil
}

// EnableTOTP turns on TOTP with the pending secret and replaces the user's
// recovery codes, in one transaction. encSecret is the pending ciphertext the
// user confirmed. step is the time step of the code that confirmed it, so
// that code cannot be used again to sign in. It returns ErrNotFound if there
// is no unexpired pending secret, or if the pending secret is no longer
// encSecret because a parallel setup replaced it.
//
// It also ends the user's email enrollments in progress. They were started
// without proof of the authenticator app, which is needed from now on.
func (s *Store) EnableTOTP(ctx context.Context, userID int64, encSecret []byte, step int64, recoveryHashes []string) error {
	if len(encSecret) == 0 {
		return ErrNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin enable totp: %w", err)
	}
	defer tx.Rollback()

	now := nowUTC()
	res, err := tx.ExecContext(ctx, `
		UPDATE user_two_factor
		SET totp_secret = totp_pending_secret, totp_enabled_at = ?, totp_last_step = ?,
		    totp_pending_secret = NULL, totp_pending_expires_at = NULL, updated_at = ?
		WHERE user_id = ? AND totp_pending_secret = ? AND totp_pending_expires_at > ?`,
		now, step, now, userID, encSecret, now)
	if err != nil {
		return fmt.Errorf("enable totp: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE two_factor_challenges SET expires_at = ?
		WHERE user_id = ? AND purpose = ? AND used_at IS NULL AND expires_at > ?`,
		now, userID, ChallengeEmailEnroll, now); err != nil {
		return fmt.Errorf("end email enrollments: %w", err)
	}
	if err := replaceRecoveryCodesTx(ctx, tx, userID, recoveryHashes); err != nil {
		return err
	}
	return tx.Commit()
}

// GetTOTPSecret returns the encrypted secret of a user with TOTP on, or
// ErrNotFound.
func (s *Store) GetTOTPSecret(ctx context.Context, userID int64) ([]byte, error) {
	var enc []byte
	err := s.db.QueryRowContext(ctx, `
		SELECT totp_secret FROM user_two_factor
		WHERE user_id = ? AND totp_enabled_at IS NOT NULL AND totp_secret IS NOT NULL`,
		userID).Scan(&enc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get totp secret: %w", err)
	}
	return enc, nil
}

// TOTPSecret is the encrypted TOTP secret of one user.
type TOTPSecret struct {
	UserID     int64
	Ciphertext []byte
}

// ListTOTPSecrets returns every stored TOTP secret, ordered by user. A
// restore uses it to find secrets that the current key cannot decrypt.
func (s *Store) ListTOTPSecrets(ctx context.Context) ([]TOTPSecret, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT user_id, totp_secret FROM user_two_factor
		WHERE totp_secret IS NOT NULL ORDER BY user_id`)
	if err != nil {
		return nil, fmt.Errorf("list totp secrets: %w", err)
	}
	defer rows.Close()
	var out []TOTPSecret
	for rows.Next() {
		var sec TOTPSecret
		if err := rows.Scan(&sec.UserID, &sec.Ciphertext); err != nil {
			return nil, fmt.Errorf("scan totp secret: %w", err)
		}
		out = append(out, sec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list totp secrets: %w", err)
	}
	return out, nil
}

// AdvanceTOTPStep records step as used. It returns false if step is not
// newer than the last accepted step, which means the code was already used.
// The check and the update are one statement, so two requests with the same
// code cannot both succeed.
func (s *Store) AdvanceTOTPStep(ctx context.Context, userID int64, step int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE user_two_factor SET totp_last_step = ?, updated_at = ?
		WHERE user_id = ? AND totp_enabled_at IS NOT NULL AND totp_last_step < ?`,
		step, nowUTC(), userID, step)
	if err != nil {
		return false, fmt.Errorf("advance totp step: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("advance totp step: %w", err)
	}
	return n == 1, nil
}

// DisableTOTP turns TOTP off and deletes the secret and recovery codes.
func (s *Store) DisableTOTP(ctx context.Context, userID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin disable totp: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		UPDATE user_two_factor
		SET totp_secret = NULL, totp_enabled_at = NULL, totp_last_step = 0,
		    totp_pending_secret = NULL, totp_pending_expires_at = NULL, updated_at = ?
		WHERE user_id = ?`, nowUTC(), userID); err != nil {
		return fmt.Errorf("disable totp: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM two_factor_recovery_codes WHERE user_id = ?`, userID); err != nil {
		return fmt.Errorf("delete recovery codes: %w", err)
	}
	return tx.Commit()
}

// SetEmailTwoFactor turns email two-factor on or off. Turning it on also
// drops a pending TOTP secret. That setup was started without proof of the
// email factor, which is needed from now on.
func (s *Store) SetEmailTwoFactor(ctx context.Context, userID int64, enabled bool) error {
	if err := ensureTwoFactorRow(ctx, s.db, userID); err != nil {
		return err
	}
	now := nowUTC()
	query := `UPDATE user_two_factor SET email_enabled_at = NULL, updated_at = ? WHERE user_id = ?`
	args := []any{now, userID}
	if enabled {
		query = `
			UPDATE user_two_factor
			SET email_enabled_at = ?, totp_pending_secret = NULL, totp_pending_expires_at = NULL, updated_at = ?
			WHERE user_id = ?`
		args = []any{now, now, userID}
	}
	if _, err := s.db.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("set email two-factor: %w", err)
	}
	return nil
}

// ResetTwoFactor turns every method off, deletes recovery codes and live
// challenges, and signs the user out everywhere. Admins use it when a user
// has lost their second factor.
func (s *Store) ResetTwoFactor(ctx context.Context, userID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin reset two-factor: %w", err)
	}
	defer tx.Rollback()
	for _, q := range []string{
		`DELETE FROM user_two_factor WHERE user_id = ?`,
		`DELETE FROM two_factor_recovery_codes WHERE user_id = ?`,
		`DELETE FROM two_factor_challenges WHERE user_id = ?`,
		`DELETE FROM sessions WHERE user_id = ?`,
	} {
		if _, err := tx.ExecContext(ctx, q, userID); err != nil {
			return fmt.Errorf("reset two-factor: %w", err)
		}
	}
	return tx.Commit()
}

func replaceRecoveryCodesTx(ctx context.Context, tx *sql.Tx, userID int64, hashes []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM two_factor_recovery_codes WHERE user_id = ?`, userID); err != nil {
		return fmt.Errorf("delete recovery codes: %w", err)
	}
	now := nowUTC()
	for _, h := range hashes {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO two_factor_recovery_codes (user_id, code_hash, created_at) VALUES (?, ?, ?)`,
			userID, h, now); err != nil {
			return fmt.Errorf("insert recovery code: %w", err)
		}
	}
	return nil
}

// ReplaceRecoveryCodes deletes the user's recovery codes and stores new ones.
func (s *Store) ReplaceRecoveryCodes(ctx context.Context, userID int64, hashes []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin replace recovery codes: %w", err)
	}
	defer tx.Rollback()
	if err := replaceRecoveryCodesTx(ctx, tx, userID, hashes); err != nil {
		return err
	}
	return tx.Commit()
}

// UseRecoveryCode marks one unused recovery code of userID as used. It
// returns false if no unused code of that user has this hash.
func (s *Store) UseRecoveryCode(ctx context.Context, userID int64, codeHash string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE two_factor_recovery_codes SET used_at = ?
		WHERE id = (
			SELECT id FROM two_factor_recovery_codes
			WHERE user_id = ? AND code_hash = ? AND used_at IS NULL
			LIMIT 1
		)`, nowUTC(), userID, codeHash)
	if err != nil {
		return false, fmt.Errorf("use recovery code: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("use recovery code: %w", err)
	}
	return n == 1, nil
}

// Per-user limit on failed second-factor codes. It counts across all of a
// user's challenges in the window, so starting new challenges does not give
// more guesses.
const (
	MaxFailedCodesPerUser = 10
	FailedCodesWindow     = 15 * time.Minute
	// challengeRetention is how long a challenge row stays after it
	// expires. It is longer than FailedCodesWindow, so cleanup never removes
	// a failure the limit still needs to count.
	challengeRetention = 24 * time.Hour
)

// ErrTooManyAttempts means the challenge is live, but its user has used up
// their failed codes for now.
var ErrTooManyAttempts = errors.New("too many failed two-factor codes")

type execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// cleanupChallenges deletes challenges that expired more than
// challengeRetention ago. It also clears the pending password of expired
// reset challenges right away, so it is not kept longer than needed.
func cleanupChallenges(ctx context.Context, q execer) error {
	now := time.Now().UTC()
	if _, err := q.ExecContext(ctx, `DELETE FROM two_factor_challenges WHERE expires_at <= ?`,
		formatTimeUTC(now.Add(-challengeRetention))); err != nil {
		return fmt.Errorf("delete old challenges: %w", err)
	}
	if _, err := q.ExecContext(ctx, `
		UPDATE two_factor_challenges SET pending_password_hash = NULL, pending_display_name = NULL
		WHERE expires_at <= ? AND (pending_password_hash IS NOT NULL OR pending_display_name IS NOT NULL)`,
		formatTimeUTC(now)); err != nil {
		return fmt.Errorf("clear expired pending passwords: %w", err)
	}
	return nil
}

// insertChallenge cleans up old challenges and stores a new one.
// pendingPassword and pendingDisplayName are nil except for reset
// challenges.
func insertChallenge(ctx context.Context, q execer, userID int64, purpose, tokenHash string, expiresAt time.Time, pendingPassword, pendingDisplayName any) error {
	if err := cleanupChallenges(ctx, q); err != nil {
		return err
	}
	if _, err := q.ExecContext(ctx, `
		INSERT INTO two_factor_challenges
			(user_id, token_hash, purpose, pending_password_hash, pending_display_name, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		userID, tokenHash, purpose, pendingPassword, pendingDisplayName, formatTimeUTC(expiresAt), nowUTC()); err != nil {
		return fmt.Errorf("create two-factor challenge: %w", err)
	}
	return nil
}

// CreateTwoFactorChallenge stores a new challenge. Only the token hash is
// stored. Reset challenges are made by CompleteAuthClaimOrChallenge instead,
// because they carry the new password.
func (s *Store) CreateTwoFactorChallenge(ctx context.Context, userID int64, purpose, tokenHash string, expiresAt time.Time) error {
	if purpose == ChallengeReset {
		return fmt.Errorf("%w: reset challenges need a pending password", ErrInvalidInput)
	}
	return insertChallenge(ctx, s.db, userID, purpose, tokenHash, expiresAt, nil, nil)
}

const challengeCols = `c.id, c.user_id, c.purpose, COALESCE(c.email_code_hash, ''),
	COALESCE(c.email_code_expires_at, ''), COALESCE(c.email_sent_at, ''), c.attempts, c.expires_at`

func scanChallenge(sc rowScanner) (*TwoFactorChallenge, error) {
	var c TwoFactorChallenge
	if err := sc.Scan(&c.ID, &c.UserID, &c.Purpose, &c.EmailCodeHash,
		&c.EmailCodeExpiresAt, &c.EmailSentAt, &c.Attempts, &c.ExpiresAt); err != nil {
		return nil, err
	}
	return &c, nil
}

// GetTwoFactorChallenge returns a live challenge: unused, unexpired, with
// attempts left, and owned by an active user. Otherwise it returns
// ErrNotFound. It does not use up an attempt.
func (s *Store) GetTwoFactorChallenge(ctx context.Context, tokenHash string, maxAttempts int) (*TwoFactorChallenge, error) {
	if tokenHash == "" {
		return nil, ErrNotFound
	}
	c, err := scanChallenge(s.db.QueryRowContext(ctx, `
		SELECT `+challengeCols+`
		FROM two_factor_challenges c
		JOIN users u ON u.id = c.user_id
		WHERE c.token_hash = ? AND c.used_at IS NULL AND c.expires_at > ?
		  AND c.attempts < ? AND u.is_active = 1`,
		tokenHash, nowUTC(), maxAttempts))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get two-factor challenge: %w", err)
	}
	return c, nil
}

// ReserveChallengeAttempt uses up one attempt of a live challenge and returns
// it. Call it before checking a code, so parallel guesses cannot get past
// maxAttempts or MaxFailedCodesPerUser.
//
// The per-user count is every attempt on the user's challenges that expire
// within or after the last FailedCodesWindow, so each failure counts for at
// least the full window even though a challenge lives longer. It is minus one for each used challenge, because a
// challenge is used only after a correct code. A reserved attempt counts as
// failed until its challenge is used. The check and the increment are one
// statement, so parallel requests cannot go over the limit.
//
// It returns ErrNotFound if the challenge is used, expired, out of attempts,
// or owned by an inactive user, and ErrTooManyAttempts if the challenge is
// live but its user is over the limit.
func (s *Store) ReserveChallengeAttempt(ctx context.Context, tokenHash string, maxAttempts int) (*TwoFactorChallenge, error) {
	if tokenHash == "" {
		return nil, ErrNotFound
	}
	now := time.Now().UTC()
	var id int64
	err := s.db.QueryRowContext(ctx, `
		UPDATE two_factor_challenges SET attempts = attempts + 1
		WHERE token_hash = ? AND used_at IS NULL AND expires_at > ? AND attempts < ?
		  AND user_id IN (SELECT id FROM users WHERE is_active = 1)
		  AND (
			SELECT COALESCE(SUM(f.attempts - (f.used_at IS NOT NULL)), 0)
			FROM two_factor_challenges f
			WHERE f.user_id = two_factor_challenges.user_id AND f.expires_at > ?
		  ) < ?
		RETURNING id`,
		tokenHash, formatTimeUTC(now), maxAttempts,
		formatTimeUTC(now.Add(-FailedCodesWindow)), MaxFailedCodesPerUser).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		// A challenge that is still live was refused only by the per-user
		// limit. Tell that apart from a dead challenge.
		if _, gerr := s.GetTwoFactorChallenge(ctx, tokenHash, maxAttempts); gerr == nil {
			return nil, ErrTooManyAttempts
		}
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("reserve challenge attempt: %w", err)
	}
	c, err := scanChallenge(s.db.QueryRowContext(ctx, `
		SELECT `+challengeCols+` FROM two_factor_challenges c WHERE c.id = ?`, id))
	if err != nil {
		return nil, fmt.Errorf("load challenge: %w", err)
	}
	return c, nil
}

// SetChallengeEmailCode stores the hash of a newly sent email code on a live
// challenge.
func (s *Store) SetChallengeEmailCode(ctx context.Context, challengeID int64, codeHash string, codeExpiresAt time.Time) error {
	now := nowUTC()
	res, err := s.db.ExecContext(ctx, `
		UPDATE two_factor_challenges
		SET email_code_hash = ?, email_code_expires_at = ?, email_sent_at = ?
		WHERE id = ? AND used_at IS NULL AND expires_at > ?`,
		codeHash, formatTimeUTC(codeExpiresAt), now, challengeID, now)
	if err != nil {
		return fmt.Errorf("set challenge email code: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return ErrNotFound
	}
	return nil
}

// ConsumeTwoFactorChallenge marks a challenge used. It returns ErrNotFound if
// it was already used, so only one request can finish a challenge.
func (s *Store) ConsumeTwoFactorChallenge(ctx context.Context, challengeID int64) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE two_factor_challenges SET used_at = ? WHERE id = ? AND used_at IS NULL`,
		nowUTC(), challengeID)
	if err != nil {
		return fmt.Errorf("consume two-factor challenge: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return ErrNotFound
	}
	return nil
}

// FinishResetChallenge passes a reset challenge. In one transaction it marks
// the challenge used, sets the password and display name the challenge
// holds, clears must_change_password, revokes the user's unspent link
// tokens, and signs the user out everywhere. It returns the user ID, or
// ErrNotFound if the challenge is not a live reset challenge of an active
// user, so only one request can finish it.
func (s *Store) FinishResetChallenge(ctx context.Context, challengeID int64) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin finish reset challenge: %w", err)
	}
	defer tx.Rollback()

	now := nowUTC()
	var (
		userID      int64
		pwHash      string
		displayName sql.NullString
	)
	// Claim the challenge first. RETURNING shows the row after the update,
	// which still has the pending values.
	err = tx.QueryRowContext(ctx, `
		UPDATE two_factor_challenges SET used_at = ?
		WHERE id = ? AND purpose = ? AND used_at IS NULL AND expires_at > ?
		  AND pending_password_hash IS NOT NULL
		  AND user_id IN (SELECT id FROM users WHERE is_active = 1)
		RETURNING user_id, pending_password_hash, pending_display_name`,
		now, challengeID, ChallengeReset, now).Scan(&userID, &pwHash, &displayName)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("finish reset challenge: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE two_factor_challenges SET pending_password_hash = NULL, pending_display_name = NULL
		WHERE id = ?`, challengeID); err != nil {
		return 0, fmt.Errorf("clear pending password: %w", err)
	}
	var dn *string
	if displayName.Valid {
		dn = &displayName.String
	}
	if err := applyAuthPasswordTx(ctx, tx, userID, pwHash, dn, now); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit finish reset challenge: %w", err)
	}
	return userID, nil
}
