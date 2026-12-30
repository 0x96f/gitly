package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"gitly/internal/auth"
)

// User represents a Gitly account. Private fields (Email, PendingSetup)
// are omitted from public projections and only populated when includePrivate is true.
type User struct {
	ID                 int64  `json:"id"`
	Username           string `json:"username"`
	Email              string `json:"email,omitempty"`
	DisplayName        string `json:"display_name"`
	PasswordHash       string `json:"-"`
	Role               string `json:"role"`
	IsActive           bool   `json:"is_active"`
	MustChangePassword bool   `json:"-"`                       // Unused column; never sent to clients.
	PendingSetup       bool   `json:"pending_setup,omitempty"` // Admin-only: no password set yet.
	CreatedAt          string `json:"created_at"`
	UpdatedAt          string `json:"-"`
	AvatarKey          string `json:"-"`
	AvatarURL          string `json:"avatar_url,omitempty"`
}

// setAvatar sets AvatarKey and AvatarURL together from a nullable column.
func (u *User) setAvatar(key sql.NullString) {
	u.AvatarKey, u.AvatarURL = "", ""
	if key.Valid && key.String != "" {
		u.AvatarKey = key.String
		u.AvatarURL = "/api/v1/avatars/" + key.String
	}
}

// Public returns a sanitized copy of u with all private fields cleared.
func (u User) Public() User {
	u.Email = ""
	u.PasswordHash = ""
	u.MustChangePassword = false
	u.PendingSetup = false
	return u
}

// avatarScanner scans a nullable avatar_key column into a User, setting
// AvatarKey and AvatarURL together. It lets hand-written selects add the
// column without extra variables.
type avatarScanner struct{ u *User }

func avatarDest(u *User) avatarScanner { return avatarScanner{u: u} }

// Scan implements sql.Scanner.
func (a avatarScanner) Scan(src any) error {
	var key sql.NullString
	if err := key.Scan(src); err != nil {
		return err
	}
	a.u.setAvatar(key)
	return nil
}

// InviteToken represents a one-time link token for an invite or a password reset.
type InviteToken struct {
	ID        int64   `json:"id"`
	UserID    int64   `json:"user_id"`
	Kind      string  `json:"kind"`
	TokenHash string  `json:"-"`
	ExpiresAt string  `json:"expires_at"`
	UsedAt    *string `json:"used_at,omitempty"`
	CreatedAt string  `json:"created_at"`
	User      *User   `json:"user,omitempty"`
}

// Session represents an authenticated web session.
type Session struct {
	ID         int64  `json:"id"`
	UserID     int64  `json:"user_id"`
	TokenHash  string `json:"-"`
	ExpiresAt  string `json:"expires_at"`
	LastSeenAt string `json:"last_seen_at"`
	CreatedAt  string `json:"created_at"`
}

// SSHKey represents a user's authorized SSH public key.
type SSHKey struct {
	ID          int64   `json:"id"`
	UserID      int64   `json:"-"`
	Title       string  `json:"title"`
	PublicKey   string  `json:"public_key,omitempty"`
	Fingerprint string  `json:"fingerprint"`
	LastUsedAt  *string `json:"last_used_at"`
	CreatedAt   string  `json:"created_at"`
}

// PersonalAccessToken represents a user's personal access token metadata.
type PersonalAccessToken struct {
	ID          int64    `json:"id"`
	UserID      int64    `json:"-"`
	Name        string   `json:"name"`
	TokenPrefix string   `json:"token_prefix"`
	TokenHash   string   `json:"-"`
	Scopes      []string `json:"scopes"`
	ExpiresAt   *string  `json:"expires_at"`
	LastUsedAt  *string  `json:"last_used_at"`
	CreatedAt   string   `json:"created_at"`
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanUser(sc rowScanner, includePrivate bool) (User, error) {
	var (
		u            User
		email        string
		passwordHash sql.NullString
		isActive     int
		mustChange   int
		avatarKey    sql.NullString
	)
	if err := sc.Scan(
		&u.ID,
		&u.Username,
		&email,
		&u.DisplayName,
		&passwordHash,
		&u.Role,
		&isActive,
		&mustChange,
		&u.CreatedAt,
		&u.UpdatedAt,
		&avatarKey,
	); err != nil {
		return User{}, err
	}
	u.setAvatar(avatarKey)
	u.IsActive = intToBool(isActive)
	if includePrivate {
		u.Email = email
		u.MustChangePassword = intToBool(mustChange)
		if passwordHash.Valid {
			u.PasswordHash = passwordHash.String
		}
		u.PendingSetup = u.PasswordHash == ""
	}
	return u, nil
}

// normalizeEmail trims and lowercases email, and refuses values that are
// not an address.
func normalizeEmail(email string) (string, error) {
	email = strings.TrimSpace(strings.ToLower(email))
	if email == "" || !strings.Contains(email, "@") {
		return "", fmt.Errorf("%w: valid email is required", ErrInvalidInput)
	}
	return email, nil
}

const userSelectCols = `id, username, email, display_name, password_hash, role, is_active, must_change_password, created_at, updated_at, avatar_key`

// CreateUser creates a new user account.
func (s *Store) CreateUser(
	ctx context.Context,
	username, email, displayName string,
	passwordHash *string,
	role string,
	mustChangePassword bool,
) (*User, error) {
	username = strings.TrimSpace(strings.ToLower(username))
	displayName = strings.TrimSpace(displayName)
	role = strings.TrimSpace(strings.ToLower(role))
	if role == "" {
		role = "user"
	}

	if err := auth.ValidateUsername(username); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	email, err := normalizeEmail(email)
	if err != nil {
		return nil, err
	}
	if role != "admin" && role != "user" {
		return nil, fmt.Errorf("%w: role must be 'admin' or 'user'", ErrInvalidInput)
	}

	var pw sql.NullString
	if passwordHash != nil && *passwordHash != "" {
		pw = sql.NullString{String: *passwordHash, Valid: true}
	}

	now := nowUTC()
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO users (username, email, display_name, password_hash, role, is_active, must_change_password, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 1, ?, ?, ?)`,
		username, email, displayName, pw, role, boolToInt(mustChangePassword), now, now,
	)
	if err != nil {
		if isUniqueConstraintErr(err) {
			return nil, fmt.Errorf("%w: username or email already exists", ErrConflict)
		}
		return nil, fmt.Errorf("create user: %w", err)
	}

	id, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("create user last insert id: %w", err)
	}

	return s.GetUserByID(ctx, id, true)
}

// GetUserByID fetches a user by ID.
func (s *Store) GetUserByID(ctx context.Context, id int64, includePrivate bool) (*User, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+userSelectCols+` FROM users WHERE id = ?`, id)
	u, err := scanUser(row, includePrivate)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get user by id: %w", err)
	}
	return &u, nil
}

// GetUserByUsername fetches a user by case-insensitive username.
func (s *Store) GetUserByUsername(ctx context.Context, username string, includePrivate bool) (*User, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return nil, ErrNotFound
	}
	row := s.db.QueryRowContext(ctx, `SELECT `+userSelectCols+` FROM users WHERE username = ?`, username)
	u, err := scanUser(row, includePrivate)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get user by username: %w", err)
	}
	return &u, nil
}

// GetUserByIdentifier looks up a user by username OR email (case-insensitive) for authentication.
// Always includes private fields (email, password hash, must_change_password).
func (s *Store) GetUserByIdentifier(ctx context.Context, identifier string) (*User, error) {
	identifier = strings.TrimSpace(identifier)
	if identifier == "" {
		return nil, ErrNotFound
	}
	row := s.db.QueryRowContext(ctx, `
		SELECT `+userSelectCols+`
		FROM users
		WHERE username = ? OR email = ?`,
		identifier, identifier,
	)
	u, err := scanUser(row, true)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get user by identifier: %w", err)
	}
	return &u, nil
}

// ListUsers returns all users ordered by creation order.
func (s *Store) ListUsers(ctx context.Context, includePrivate bool) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+userSelectCols+` FROM users ORDER BY id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()

	users := []User{}
	for rows.Next() {
		u, err := scanUser(rows, includePrivate)
		if err != nil {
			return nil, fmt.Errorf("scan user: %w", err)
		}
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list users rows: %w", err)
	}
	return users, nil
}

// SearchUsers searches active users by username or display name.
// Returned users are strictly public (emails are never included).
func (s *Store) SearchUsers(ctx context.Context, q string, limit int) ([]User, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	q = strings.TrimSpace(q)

	var (
		rows *sql.Rows
		err  error
	)
	if q == "" {
		rows, err = s.db.QueryContext(ctx, `
			SELECT `+userSelectCols+`
			FROM users
			WHERE is_active = 1
			ORDER BY username ASC
			LIMIT ?`,
			limit,
		)
	} else {
		pattern := escapeLike(q)
		rows, err = s.db.QueryContext(ctx, `
			SELECT `+userSelectCols+`
			FROM users
			WHERE is_active = 1
			  AND (LOWER(username) LIKE ? ESCAPE '\' OR LOWER(display_name) LIKE ? ESCAPE '\')
			ORDER BY CASE WHEN LOWER(username) = LOWER(?) THEN 0 ELSE 1 END, username ASC
			LIMIT ?`,
			pattern, pattern, q, limit,
		)
	}
	if err != nil {
		return nil, fmt.Errorf("search users: %w", err)
	}
	defer rows.Close()

	users := []User{}
	for rows.Next() {
		u, err := scanUser(rows, false)
		if err != nil {
			return nil, fmt.Errorf("scan searched user: %w", err)
		}
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("search users rows: %w", err)
	}
	return users, nil
}

// UpdateUserAdmin updates administrative fields on a user. Deactivating a user
// or making them an admin also signs them out everywhere. An admin needs a
// second factor, so sessions made without one must not carry over.
func (s *Store) UpdateUserAdmin(
	ctx context.Context,
	id int64,
	role *string,
	isActive *bool,
	displayName *string,
) (*User, error) {
	var sets []string
	var args []any
	makeAdmin := false

	if role != nil {
		r := strings.TrimSpace(strings.ToLower(*role))
		makeAdmin = r == "admin"
		if r != "admin" && r != "user" {
			return nil, fmt.Errorf("%w: role must be 'admin' or 'user'", ErrInvalidInput)
		}
		sets = append(sets, "role = ?")
		args = append(args, r)
	}
	if isActive != nil {
		sets = append(sets, "is_active = ?")
		args = append(args, boolToInt(*isActive))
	}
	if displayName != nil {
		sets = append(sets, "display_name = ?")
		args = append(args, strings.TrimSpace(*displayName))
	}

	if len(sets) == 0 {
		return s.GetUserByID(ctx, id, true)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin update user admin: %w", err)
	}
	defer tx.Rollback()

	promoted := false
	if makeAdmin {
		var oldRole string
		err := tx.QueryRowContext(ctx, `SELECT role FROM users WHERE id = ?`, id).Scan(&oldRole)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("read role: %w", err)
		}
		promoted = oldRole != "admin"
	}

	sets = append(sets, "updated_at = ?")
	args = append(args, nowUTC(), id)

	res, err := tx.ExecContext(ctx, `UPDATE users SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("update user admin: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("update user admin rows: %w", err)
	}
	if affected == 0 {
		return nil, ErrNotFound
	}

	if promoted || (isActive != nil && !*isActive) {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, id); err != nil {
			return nil, fmt.Errorf("delete sessions on update user admin: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit update user admin: %w", err)
	}

	return s.GetUserByID(ctx, id, true)
}

// GetProfileReadme returns the user's profile README Markdown. It is an empty
// string when the user has not written one.
func (s *Store) GetProfileReadme(ctx context.Context, userID int64) (string, error) {
	var readme string
	err := s.db.QueryRowContext(ctx, `SELECT profile_readme FROM users WHERE id = ?`, userID).Scan(&readme)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("get profile readme: %w", err)
	}
	return readme, nil
}

// SetProfileReadme stores the user's profile README text verbatim.
func (s *Store) SetProfileReadme(ctx context.Context, userID int64, readme string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE users SET profile_readme = ?, updated_at = ? WHERE id = ?`,
		readme, nowUTC(), userID,
	)
	if err != nil {
		return fmt.Errorf("set profile readme: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("set profile readme rows: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateUserProfile updates a user's display name.
func (s *Store) UpdateUserProfile(ctx context.Context, id int64, displayName string) (*User, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE users SET display_name = ?, updated_at = ? WHERE id = ?`,
		strings.TrimSpace(displayName), nowUTC(), id,
	)
	if err != nil {
		return nil, fmt.Errorf("update user profile: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("update user profile rows: %w", err)
	}
	if affected == 0 {
		return nil, ErrNotFound
	}
	return s.GetUserByID(ctx, id, true)
}

// UpdateUserPassword updates a user's password hash and must_change_password flag.
func (s *Store) UpdateUserPassword(ctx context.Context, id int64, passwordHash string, mustChangePassword bool) error {
	if passwordHash == "" {
		return fmt.Errorf("%w: password hash is required", ErrInvalidInput)
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE users SET password_hash = ?, must_change_password = ?, updated_at = ? WHERE id = ?`,
		passwordHash, boolToInt(mustChangePassword), nowUTC(), id,
	)
	if err != nil {
		return fmt.Errorf("update user password: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update user password rows: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// SetUserEmail changes the email address of a user. The operator uses it when
// an admin's address cannot receive codes. In one transaction it also signs
// the user out everywhere, revokes their unspent invite and reset links, and
// ends their live two-factor challenges, because those were sent to the old
// address. Challenges are expired, not deleted, so failed codes still count.
func (s *Store) SetUserEmail(ctx context.Context, userID int64, email string) (*User, error) {
	email, err := normalizeEmail(email)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin set user email: %w", err)
	}
	defer tx.Rollback()

	now := nowUTC()
	res, err := tx.ExecContext(ctx, `UPDATE users SET email = ?, updated_at = ? WHERE id = ?`, email, now, userID)
	if err != nil {
		if isUniqueConstraintErr(err) {
			return nil, fmt.Errorf("%w: email already exists", ErrConflict)
		}
		return nil, fmt.Errorf("set user email: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return nil, ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
		return nil, fmt.Errorf("delete sessions on email change: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE invite_tokens SET used_at = ? WHERE user_id = ? AND used_at IS NULL`, now, userID); err != nil {
		return nil, fmt.Errorf("revoke auth tokens on email change: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE two_factor_challenges SET expires_at = ?
		WHERE user_id = ? AND used_at IS NULL AND expires_at > ?`, now, userID, now); err != nil {
		return nil, fmt.Errorf("end challenges on email change: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit set user email: %w", err)
	}
	return s.GetUserByID(ctx, userID, true)
}

// HasAnyAdmin reports whether at least one admin user exists.
func (s *Store) HasAnyAdmin(ctx context.Context) (bool, error) {
	var exists int
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE role = 'admin')`).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("has any admin: %w", err)
	}
	return exists == 1, nil
}

// Kinds of one-time link tokens kept in the invite_tokens table.
const (
	AuthTokenInvite = "invite"
	AuthTokenReset  = "reset"
)

// CreateAuthToken stores a hashed one-time link token of kind (AuthTokenInvite
// or AuthTokenReset) for userID. Older unspent tokens of the same kind for the
// same user stop working, so only the newest link is valid.
func (s *Store) CreateAuthToken(ctx context.Context, userID int64, kind, tokenHash string, expiresAt time.Time) (*InviteToken, error) {
	if tokenHash == "" {
		return nil, fmt.Errorf("%w: token hash is required", ErrInvalidInput)
	}
	if kind != AuthTokenInvite && kind != AuthTokenReset {
		return nil, fmt.Errorf("%w: unknown token kind", ErrInvalidInput)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin create auth token: %w", err)
	}
	defer tx.Rollback()

	now := nowUTC()
	exp := formatTimeUTC(expiresAt)
	if _, err := tx.ExecContext(ctx, `
		UPDATE invite_tokens SET used_at = ?
		WHERE user_id = ? AND kind = ? AND used_at IS NULL`,
		now, userID, kind,
	); err != nil {
		return nil, fmt.Errorf("revoke older auth tokens: %w", err)
	}
	res, err := tx.ExecContext(ctx, `
		INSERT INTO invite_tokens (user_id, token_hash, kind, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?)`,
		userID, tokenHash, kind, exp, now,
	)
	if err != nil {
		if isUniqueConstraintErr(err) {
			return nil, fmt.Errorf("%w: token already exists", ErrConflict)
		}
		if isForeignKeyErr(err) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("create auth token: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("create auth token id: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit create auth token: %w", err)
	}
	return &InviteToken{
		ID:        id,
		UserID:    userID,
		Kind:      kind,
		TokenHash: tokenHash,
		ExpiresAt: exp,
		CreatedAt: now,
	}, nil
}

// HasRecentAuthToken reports whether a token of kind was created for userID
// after since. Forgot password uses it to limit how often one account gets email.
func (s *Store) HasRecentAuthToken(ctx context.Context, userID int64, kind string, since time.Time) (bool, error) {
	var exists int
	err := s.db.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM invite_tokens WHERE user_id = ? AND kind = ? AND created_at > ?)`,
		userID, kind, formatTimeUTC(since),
	).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("has recent auth token: %w", err)
	}
	return exists == 1, nil
}

// ClaimAuthToken spends a link token the first time its page is opened. The
// token must be unspent, unclaimed, and unexpired, and its user active. It
// stores claimHash, the hash of a short-lived setup ticket, which
// CompleteAuthClaim accepts until claimExpiresAt. The returned token carries
// the user, including email.
func (s *Store) ClaimAuthToken(ctx context.Context, tokenHash, claimHash string, claimExpiresAt time.Time) (*InviteToken, error) {
	if tokenHash == "" || claimHash == "" {
		return nil, ErrNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin claim auth token: %w", err)
	}
	defer tx.Rollback()

	now := nowUTC()
	var (
		inv InviteToken
		u   User
	)
	err = tx.QueryRowContext(ctx, `
		SELECT t.id, t.user_id, t.kind, t.expires_at, t.created_at,
		       u.id, u.username, u.email, u.display_name, u.role, u.created_at
		FROM invite_tokens t
		JOIN users u ON u.id = t.user_id
		WHERE t.token_hash = ?
		  AND t.used_at IS NULL
		  AND t.claimed_at IS NULL
		  AND t.expires_at > ?
		  AND u.is_active = 1`,
		tokenHash, now,
	).Scan(&inv.ID, &inv.UserID, &inv.Kind, &inv.ExpiresAt, &inv.CreatedAt,
		&u.ID, &u.Username, &u.Email, &u.DisplayName, &u.Role, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lookup auth token: %w", err)
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE invite_tokens SET claimed_at = ?, claim_hash = ?, claim_expires_at = ?
		WHERE id = ? AND claimed_at IS NULL AND used_at IS NULL`,
		now, claimHash, formatTimeUTC(claimExpiresAt), inv.ID,
	)
	if err != nil {
		if isUniqueConstraintErr(err) {
			return nil, fmt.Errorf("%w: claim already exists", ErrConflict)
		}
		return nil, fmt.Errorf("claim auth token: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return nil, ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit claim auth token: %w", err)
	}
	u.IsActive = true
	inv.TokenHash = tokenHash
	inv.User = &u
	return &inv, nil
}

// PendingResetChallenge is the reset challenge CompleteAuthClaimOrChallenge
// creates when the user has TOTP on. Only the token hash is stored.
type PendingResetChallenge struct {
	TokenHash string
	ExpiresAt time.Time
}

// AuthClaimResult is the outcome of CompleteAuthClaimOrChallenge.
type AuthClaimResult struct {
	User *User
	Kind string
	// Deferred is true when the user has TOTP on. Then nothing but the link
	// changed: the new password and display name wait in a reset challenge
	// until FinishResetChallenge applies them.
	Deferred bool
}

// CompleteAuthClaim finishes an invite or reset for a user without TOTP. See
// CompleteAuthClaimOrChallenge. It refuses users with TOTP on, because their
// password must wait for the second factor.
func (s *Store) CompleteAuthClaim(ctx context.Context, claimHash, passwordHash string, displayName *string) (*User, string, error) {
	res, err := s.CompleteAuthClaimOrChallenge(ctx, claimHash, passwordHash, displayName, PendingResetChallenge{})
	if err != nil {
		return nil, "", err
	}
	return res.User, res.Kind, nil
}

// CompleteAuthClaimOrChallenge finishes an invite or reset with the setup
// ticket handed out by ClaimAuthToken. In one transaction it marks the token
// used and then:
//   - For a user without TOTP, sets the password (and display name, if
//     given), clears must_change_password, revokes the user's other unspent
//     link tokens, and signs the user out everywhere.
//   - For a user with TOTP on, changes nothing else. It creates the reset
//     challenge ch holding the new password hash and display name. The link
//     only proves the inbox, so the password must wait for the second factor.
//
// A user with TOTP on and an empty ch.TokenHash gets ErrInvalidInput, and
// the token stays unused.
func (s *Store) CompleteAuthClaimOrChallenge(ctx context.Context, claimHash, passwordHash string, displayName *string, ch PendingResetChallenge) (*AuthClaimResult, error) {
	if claimHash == "" || passwordHash == "" {
		return nil, ErrNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin complete auth claim: %w", err)
	}
	defer tx.Rollback()

	now := nowUTC()
	var (
		tokenID, userID int64
		kind            string
		totpOn          int
	)
	err = tx.QueryRowContext(ctx, `
		SELECT t.id, t.user_id, t.kind,
		       EXISTS(SELECT 1 FROM user_two_factor f WHERE f.user_id = t.user_id AND f.totp_enabled_at IS NOT NULL)
		FROM invite_tokens t
		JOIN users u ON u.id = t.user_id
		WHERE t.claim_hash = ?
		  AND t.used_at IS NULL
		  AND t.claim_expires_at > ?
		  AND u.is_active = 1`,
		claimHash, now,
	).Scan(&tokenID, &userID, &kind, &totpOn)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lookup auth claim: %w", err)
	}
	deferred := totpOn == 1
	if deferred && ch.TokenHash == "" {
		return nil, fmt.Errorf("%w: a user with TOTP on needs a reset challenge", ErrInvalidInput)
	}

	res, err := tx.ExecContext(ctx, `UPDATE invite_tokens SET used_at = ? WHERE id = ? AND used_at IS NULL`, now, tokenID)
	if err != nil {
		return nil, fmt.Errorf("mark auth token used: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return nil, ErrNotFound
	}

	if deferred {
		var dn any
		if displayName != nil && strings.TrimSpace(*displayName) != "" {
			dn = strings.TrimSpace(*displayName)
		}
		if err := insertChallenge(ctx, tx, userID, ChallengeReset, ch.TokenHash, ch.ExpiresAt, passwordHash, dn); err != nil {
			return nil, err
		}
	} else if err := applyAuthPasswordTx(ctx, tx, userID, passwordHash, displayName, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit complete auth claim: %w", err)
	}

	user, err := s.GetUserByID(ctx, userID, true)
	if err != nil {
		return nil, err
	}
	return &AuthClaimResult{User: user, Kind: kind, Deferred: deferred}, nil
}

// applyAuthPasswordTx sets a password from an invite or reset (and the
// display name, if given), clears must_change_password, revokes the user's
// unspent link tokens, and signs the user out everywhere.
func applyAuthPasswordTx(ctx context.Context, tx *sql.Tx, userID int64, passwordHash string, displayName *string, now string) error {
	var err error
	if displayName != nil && strings.TrimSpace(*displayName) != "" {
		_, err = tx.ExecContext(ctx, `
			UPDATE users SET password_hash = ?, display_name = ?, must_change_password = 0, updated_at = ?
			WHERE id = ?`,
			passwordHash, strings.TrimSpace(*displayName), now, userID,
		)
	} else {
		_, err = tx.ExecContext(ctx, `
			UPDATE users SET password_hash = ?, must_change_password = 0, updated_at = ?
			WHERE id = ?`,
			passwordHash, now, userID,
		)
	}
	if err != nil {
		return fmt.Errorf("set password on auth claim: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE invite_tokens SET used_at = ? WHERE user_id = ? AND used_at IS NULL`, now, userID); err != nil {
		return fmt.Errorf("revoke other auth tokens: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
		return fmt.Errorf("delete sessions on auth claim: %w", err)
	}
	return nil
}

// CreateSession stores a new authenticated session.
func (s *Store) CreateSession(ctx context.Context, userID int64, tokenHash string, expiresAt time.Time) (*Session, error) {
	if tokenHash == "" {
		return nil, fmt.Errorf("%w: token hash is required", ErrInvalidInput)
	}
	now := nowUTC()
	exp := formatTimeUTC(expiresAt)
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO sessions (user_id, token_hash, expires_at, last_seen_at, created_at)
		VALUES (?, ?, ?, ?, ?)`,
		userID, tokenHash, exp, now, now,
	)
	if err != nil {
		if isUniqueConstraintErr(err) {
			return nil, fmt.Errorf("%w: session already exists", ErrConflict)
		}
		if isForeignKeyErr(err) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("create session: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("create session id: %w", err)
	}
	return &Session{
		ID:         id,
		UserID:     userID,
		TokenHash:  tokenHash,
		ExpiresAt:  exp,
		LastSeenAt: now,
		CreatedAt:  now,
	}, nil
}

// sessionTouchInterval is how stale a session's last_seen_at must be before
// GetSessionUser writes a new one. Writing on every request would make each
// authenticated request a SQLite write. It must stay far below the minimum
// idle timeout, so the lag cannot sign anyone out early.
const sessionTouchInterval = time.Minute

// GetSessionUser validates a session token hash and returns the user (with
// private fields). The session must not be expired, must have been used
// within the idle timeout, and the user must be active. It updates
// last_seen_at when the stored value is more than sessionTouchInterval old.
// That update is best effort: a failure is logged and the user is still
// returned, so a busy database does not sign people out.
func (s *Store) GetSessionUser(ctx context.Context, tokenHash string) (*User, error) {
	if tokenHash == "" {
		return nil, ErrNotFound
	}
	nowTime := time.Now().UTC()
	now := formatTimeUTC(nowTime)
	idleBound := formatTimeUTC(nowTime.Add(-s.sessionIdleTimeout))
	var (
		sessionID  int64
		lastSeenAt string
	)
	row := s.db.QueryRowContext(ctx, `
		SELECT s.id, s.last_seen_at, u.id, u.username, u.email, u.display_name, u.password_hash, u.role, u.is_active, u.must_change_password, u.created_at, u.updated_at, u.avatar_key
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ?
		  AND s.expires_at > ?
		  AND s.last_seen_at > ?
		  AND u.is_active = 1`,
		tokenHash, now, idleBound,
	)

	var (
		u            User
		email        string
		passwordHash sql.NullString
		isActive     int
		mustChange   int
		avatarKey    sql.NullString
	)
	err := row.Scan(
		&sessionID, &lastSeenAt,
		&u.ID, &u.Username, &email, &u.DisplayName, &passwordHash, &u.Role, &isActive, &mustChange, &u.CreatedAt, &u.UpdatedAt, &avatarKey,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get session user: %w", err)
	}
	u.setAvatar(avatarKey)
	u.IsActive = intToBool(isActive)
	u.Email = email
	u.MustChangePassword = intToBool(mustChange)
	if passwordHash.Valid {
		u.PasswordHash = passwordHash.String
	}

	// A last_seen_at that does not parse counts as stale and is rewritten.
	if seen, err := time.Parse(time.RFC3339, lastSeenAt); err != nil || nowTime.Sub(seen) > sessionTouchInterval {
		if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET last_seen_at = ? WHERE id = ?`, now, sessionID); err != nil {
			log.Printf("store: touch session %d last_seen_at: %v", sessionID, err)
		}
	}
	return &u, nil
}

// ConfirmSession records that the user of a session proved their identity
// again. It gives the session a new token, so a copy of the old cookie stops
// working, and sets confirmed_until. Both change in one statement. The
// session does not live longer than before. It returns ErrNotFound if no
// session has oldTokenHash, for example after a parallel confirmation.
func (s *Store) ConfirmSession(ctx context.Context, oldTokenHash, newTokenHash string, confirmedUntil time.Time) error {
	if oldTokenHash == "" || newTokenHash == "" {
		return ErrNotFound
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE sessions SET token_hash = ?, confirmed_until = ? WHERE token_hash = ?`,
		newTokenHash, formatTimeUTC(confirmedUntil), oldTokenHash)
	if err != nil {
		return fmt.Errorf("confirm session: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return ErrNotFound
	}
	return nil
}

// SessionConfirmed reports whether the session with tokenHash was confirmed
// with ConfirmSession and that confirmation has not run out.
func (s *Store) SessionConfirmed(ctx context.Context, tokenHash string) (bool, error) {
	var ok int
	err := s.db.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM sessions WHERE token_hash = ? AND confirmed_until > ?)`,
		tokenHash, nowUTC()).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("session confirmed: %w", err)
	}
	return ok == 1, nil
}

// DeleteSession removes a single session by token hash.
func (s *Store) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	if err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return nil
}

// DeleteUserSessions removes all sessions belonging to userID.
func (s *Store) DeleteUserSessions(ctx context.Context, userID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID)
	if err != nil {
		return fmt.Errorf("delete user sessions: %w", err)
	}
	return nil
}

// CreateSSHKey registers a new SSH public key for userID.
func (s *Store) CreateSSHKey(ctx context.Context, userID int64, title, publicKey, fingerprint string) (*SSHKey, error) {
	title = strings.TrimSpace(title)
	publicKey = strings.TrimSpace(publicKey)
	fingerprint = strings.TrimSpace(fingerprint)
	if title == "" || publicKey == "" || fingerprint == "" {
		return nil, fmt.Errorf("%w: title, public key, and fingerprint are required", ErrInvalidInput)
	}
	now := nowUTC()
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO ssh_keys (user_id, title, public_key, fingerprint, created_at)
		VALUES (?, ?, ?, ?, ?)`,
		userID, title, publicKey, fingerprint, now,
	)
	if err != nil {
		if isUniqueConstraintErr(err) {
			return nil, fmt.Errorf("%w: ssh key already registered", ErrConflict)
		}
		if isForeignKeyErr(err) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("create ssh key: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("create ssh key id: %w", err)
	}
	return &SSHKey{
		ID:          id,
		UserID:      userID,
		Title:       title,
		PublicKey:   publicKey,
		Fingerprint: fingerprint,
		LastUsedAt:  nil,
		CreatedAt:   now,
	}, nil
}

// ListSSHKeys returns all SSH keys belonging to userID.
func (s *Store) ListSSHKeys(ctx context.Context, userID int64) ([]SSHKey, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, user_id, title, public_key, fingerprint, last_used_at, created_at
		FROM ssh_keys
		WHERE user_id = ?
		ORDER BY created_at DESC, id DESC`,
		userID,
	)
	if err != nil {
		return nil, fmt.Errorf("list ssh keys: %w", err)
	}
	defer rows.Close()

	keys := []SSHKey{}
	for rows.Next() {
		var (
			k          SSHKey
			lastUsedAt sql.NullString
		)
		if err := rows.Scan(&k.ID, &k.UserID, &k.Title, &k.PublicKey, &k.Fingerprint, &lastUsedAt, &k.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan ssh key: %w", err)
		}
		k.LastUsedAt = nullStringPtr(lastUsedAt)
		keys = append(keys, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list ssh keys rows: %w", err)
	}
	return keys, nil
}

// DeleteSSHKey removes an SSH key owned by userID.
func (s *Store) DeleteSSHKey(ctx context.Context, userID, keyID int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM ssh_keys WHERE id = ? AND user_id = ?`, keyID, userID)
	if err != nil {
		return fmt.Errorf("delete ssh key: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete ssh key rows: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// GetUserBySSHFingerprint authenticates an SSH key by SHA-256 fingerprint,
// checks that the owning user is active, updates last_used_at, and returns the user.
func (s *Store) GetUserBySSHFingerprint(ctx context.Context, fingerprint string) (*User, error) {
	fingerprint = strings.TrimSpace(fingerprint)
	if fingerprint == "" {
		return nil, ErrNotFound
	}
	var (
		keyID        int64
		u            User
		email        string
		passwordHash sql.NullString
		isActive     int
		mustChange   int
		avatarKey    sql.NullString
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT k.id, u.id, u.username, u.email, u.display_name, u.password_hash, u.role, u.is_active, u.must_change_password, u.created_at, u.updated_at, u.avatar_key
		FROM ssh_keys k
		JOIN users u ON u.id = k.user_id
		WHERE k.fingerprint = ?
		  AND u.is_active = 1`,
		fingerprint,
	).Scan(
		&keyID,
		&u.ID, &u.Username, &email, &u.DisplayName, &passwordHash, &u.Role, &isActive, &mustChange, &u.CreatedAt, &u.UpdatedAt, &avatarKey,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get user by ssh fingerprint: %w", err)
	}
	u.setAvatar(avatarKey)
	u.IsActive = intToBool(isActive)
	u.Email = email
	u.MustChangePassword = intToBool(mustChange)
	if passwordHash.Valid {
		u.PasswordHash = passwordHash.String
	}

	if _, err := s.db.ExecContext(ctx, `UPDATE ssh_keys SET last_used_at = ? WHERE id = ?`, nowUTC(), keyID); err != nil {
		return nil, fmt.Errorf("touch ssh key last_used_at: %w", err)
	}
	return &u, nil
}

func encodeScopes(scopes []string) (string, []string) {
	cleaned := make([]string, 0, len(scopes))
	seen := make(map[string]struct{}, len(scopes))
	for _, sc := range scopes {
		sc = strings.TrimSpace(sc)
		if sc == "" {
			continue
		}
		if _, ok := seen[sc]; ok {
			continue
		}
		seen[sc] = struct{}{}
		cleaned = append(cleaned, sc)
	}
	return strings.Join(cleaned, ","), cleaned
}

func decodeScopes(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// CreatePAT creates a personal access token for userID.
func (s *Store) CreatePAT(
	ctx context.Context,
	userID int64,
	name, tokenPrefix, tokenHash string,
	scopes []string,
	expiresAt *time.Time,
) (*PersonalAccessToken, error) {
	name = strings.TrimSpace(name)
	tokenPrefix = strings.TrimSpace(tokenPrefix)
	if name == "" || tokenPrefix == "" || tokenHash == "" {
		return nil, fmt.Errorf("%w: name, token prefix, and token hash are required", ErrInvalidInput)
	}

	encodedScopes, cleanScopes := encodeScopes(scopes)
	var exp sql.NullString
	var expPtr *string
	if expiresAt != nil {
		v := formatTimeUTC(*expiresAt)
		exp = sql.NullString{String: v, Valid: true}
		expPtr = &v
	}

	now := nowUTC()
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO personal_access_tokens (user_id, name, token_prefix, token_hash, scopes, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		userID, name, tokenPrefix, tokenHash, encodedScopes, exp, now,
	)
	if err != nil {
		if isUniqueConstraintErr(err) {
			return nil, fmt.Errorf("%w: token already exists", ErrConflict)
		}
		if isForeignKeyErr(err) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("create pat: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("create pat id: %w", err)
	}
	return &PersonalAccessToken{
		ID:          id,
		UserID:      userID,
		Name:        name,
		TokenPrefix: tokenPrefix,
		TokenHash:   tokenHash,
		Scopes:      cleanScopes,
		ExpiresAt:   expPtr,
		LastUsedAt:  nil,
		CreatedAt:   now,
	}, nil
}

// ListPATs lists all personal access tokens belonging to userID.
func (s *Store) ListPATs(ctx context.Context, userID int64) ([]PersonalAccessToken, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, user_id, name, token_prefix, scopes, expires_at, last_used_at, created_at
		FROM personal_access_tokens
		WHERE user_id = ?
		ORDER BY created_at DESC, id DESC`,
		userID,
	)
	if err != nil {
		return nil, fmt.Errorf("list pats: %w", err)
	}
	defer rows.Close()

	tokens := []PersonalAccessToken{}
	for rows.Next() {
		var (
			p          PersonalAccessToken
			rawScopes  string
			expiresAt  sql.NullString
			lastUsedAt sql.NullString
		)
		if err := rows.Scan(&p.ID, &p.UserID, &p.Name, &p.TokenPrefix, &rawScopes, &expiresAt, &lastUsedAt, &p.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan pat: %w", err)
		}
		p.Scopes = decodeScopes(rawScopes)
		p.ExpiresAt = nullStringPtr(expiresAt)
		p.LastUsedAt = nullStringPtr(lastUsedAt)
		tokens = append(tokens, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list pats rows: %w", err)
	}
	return tokens, nil
}

// DeletePAT deletes a personal access token owned by userID.
func (s *Store) DeletePAT(ctx context.Context, userID, tokenID int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM personal_access_tokens WHERE id = ? AND user_id = ?`, tokenID, userID)
	if err != nil {
		return fmt.Errorf("delete pat: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete pat rows: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// AuthenticatePAT validates a personal access token hash (and optional username
// for HTTP Basic Auth), checks expiration and user active status, updates
// last_used_at, and returns the user and token scopes.
func (s *Store) AuthenticatePAT(ctx context.Context, username, tokenHash string) (*User, []string, error) {
	if tokenHash == "" {
		return nil, nil, ErrNotFound
	}
	username = strings.TrimSpace(username)
	now := nowUTC()

	var (
		tokenID      int64
		rawScopes    string
		u            User
		email        string
		passwordHash sql.NullString
		isActive     int
		mustChange   int
		avatarKey    sql.NullString
		err          error
	)

	if username != "" {
		err = s.db.QueryRowContext(ctx, `
			SELECT p.id, p.scopes,
			       u.id, u.username, u.email, u.display_name, u.password_hash, u.role, u.is_active, u.must_change_password, u.created_at, u.updated_at, u.avatar_key
			FROM personal_access_tokens p
			JOIN users u ON u.id = p.user_id
			WHERE p.token_hash = ?
			  AND u.username = ?
			  AND u.is_active = 1
			  AND (p.expires_at IS NULL OR p.expires_at > ?)`,
			tokenHash, username, now,
		).Scan(
			&tokenID, &rawScopes,
			&u.ID, &u.Username, &email, &u.DisplayName, &passwordHash, &u.Role, &isActive, &mustChange, &u.CreatedAt, &u.UpdatedAt, &avatarKey,
		)
	} else {
		err = s.db.QueryRowContext(ctx, `
			SELECT p.id, p.scopes,
			       u.id, u.username, u.email, u.display_name, u.password_hash, u.role, u.is_active, u.must_change_password, u.created_at, u.updated_at, u.avatar_key
			FROM personal_access_tokens p
			JOIN users u ON u.id = p.user_id
			WHERE p.token_hash = ?
			  AND u.is_active = 1
			  AND (p.expires_at IS NULL OR p.expires_at > ?)`,
			tokenHash, now,
		).Scan(
			&tokenID, &rawScopes,
			&u.ID, &u.Username, &email, &u.DisplayName, &passwordHash, &u.Role, &isActive, &mustChange, &u.CreatedAt, &u.UpdatedAt, &avatarKey,
		)
	}

	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, fmt.Errorf("authenticate pat: %w", err)
	}

	u.setAvatar(avatarKey)
	u.IsActive = intToBool(isActive)
	u.Email = email
	u.MustChangePassword = intToBool(mustChange)
	if passwordHash.Valid {
		u.PasswordHash = passwordHash.String
	}

	if _, err := s.db.ExecContext(ctx, `UPDATE personal_access_tokens SET last_used_at = ? WHERE id = ?`, now, tokenID); err != nil {
		return nil, nil, fmt.Errorf("touch pat last_used_at: %w", err)
	}

	return &u, decodeScopes(rawScopes), nil
}

// SetUserAvatarKey sets a user's avatar key in one transaction and returns
// the previous key ("" if none). An empty newKey clears the avatar.
func (s *Store) SetUserAvatarKey(ctx context.Context, userID int64, newKey string) (oldKey string, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("begin set avatar key: %w", err)
	}
	defer tx.Rollback()

	var old sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT avatar_key FROM users WHERE id = ?`, userID).Scan(&old)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read avatar key: %w", err)
	}
	var val any
	if newKey != "" {
		val = newKey
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE users SET avatar_key = ?, updated_at = ? WHERE id = ?`,
		val, nowUTC(), userID,
	); err != nil {
		return "", fmt.Errorf("update avatar key: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("commit set avatar key: %w", err)
	}
	return old.String, nil
}

// UserAvatarExists reports whether any user currently uses the avatar key.
func (s *Store) UserAvatarExists(ctx context.Context, key string) (bool, error) {
	if key == "" {
		return false, nil
	}
	var n int
	if err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM users WHERE avatar_key = ?)`, key).Scan(&n); err != nil {
		return false, fmt.Errorf("check avatar key: %w", err)
	}
	return n == 1, nil
}
