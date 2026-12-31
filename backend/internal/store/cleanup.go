package store

import (
	"context"
	"fmt"
	"time"
)

// authTokenRetention is how long an invite or reset link row stays after it
// was created, even once it can no longer be used. HasRecentAuthToken reads
// recent rows for the forgot-password cooldown, so cleanup must not remove
// them early.
const authTokenRetention = 24 * time.Hour

// AuthCleanupResult counts the rows that DeleteExpiredAuthRecords or
// DeleteAllAuthRecords removed.
type AuthCleanupResult struct {
	Sessions   int64
	AuthTokens int64
	Challenges int64
}

// Total returns the number of rows removed from all tables.
func (r AuthCleanupResult) Total() int64 {
	return r.Sessions + r.AuthTokens + r.Challenges
}

// DeleteExpiredAuthRecords deletes sign-in records that can never be used
// again, in one transaction. now is the current time.
//
//   - Sessions whose expires_at is at or before now, or whose last_seen_at
//     is at or before now minus the session idle timeout.
//   - Invite and reset links created more than 24 hours ago that are used,
//     or unclaimed and expired, or claimed with an expired setup ticket. A
//     claimed link is accepted until claim_expires_at even after expires_at
//     has passed, so claimed rows are judged by claim_expires_at only.
//   - Two-factor challenges that expired more than 24 hours ago. Recently
//     expired rows still count toward the per-user limit on failed codes.
func (s *Store) DeleteExpiredAuthRecords(ctx context.Context, now time.Time) (AuthCleanupResult, error) {
	var res AuthCleanupResult
	nowStr := formatTimeUTC(now)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return res, fmt.Errorf("begin auth cleanup: %w", err)
	}
	defer tx.Rollback()

	r, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ? OR last_seen_at <= ?`,
		nowStr, formatTimeUTC(now.Add(-s.sessionIdleTimeout)))
	if err != nil {
		return res, fmt.Errorf("delete expired sessions: %w", err)
	}
	if res.Sessions, err = r.RowsAffected(); err != nil {
		return res, fmt.Errorf("delete expired sessions: %w", err)
	}

	r, err = tx.ExecContext(ctx, `
		DELETE FROM invite_tokens
		WHERE created_at <= ?
		  AND (
		        used_at IS NOT NULL
		     OR (claimed_at IS NULL AND expires_at <= ?)
		     OR (claimed_at IS NOT NULL AND (claim_expires_at IS NULL OR claim_expires_at <= ?))
		  )`,
		formatTimeUTC(now.Add(-authTokenRetention)), nowStr, nowStr)
	if err != nil {
		return res, fmt.Errorf("delete dead auth tokens: %w", err)
	}
	if res.AuthTokens, err = r.RowsAffected(); err != nil {
		return res, fmt.Errorf("delete dead auth tokens: %w", err)
	}

	r, err = tx.ExecContext(ctx, `DELETE FROM two_factor_challenges WHERE expires_at <= ?`,
		formatTimeUTC(now.Add(-challengeRetention)))
	if err != nil {
		return res, fmt.Errorf("delete old challenges: %w", err)
	}
	if res.Challenges, err = r.RowsAffected(); err != nil {
		return res, fmt.Errorf("delete old challenges: %w", err)
	}
	// A reset challenge holds a pending password hash. Clear it as soon as
	// the challenge expires, as cleanupChallenges does.
	if _, err := tx.ExecContext(ctx, `
		UPDATE two_factor_challenges SET pending_password_hash = NULL, pending_display_name = NULL
		WHERE expires_at <= ? AND (pending_password_hash IS NOT NULL OR pending_display_name IS NOT NULL)`,
		nowStr); err != nil {
		return res, fmt.Errorf("clear expired pending passwords: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return AuthCleanupResult{}, fmt.Errorf("commit auth cleanup: %w", err)
	}
	return res, nil
}

// DeleteAllAuthRecords deletes every session, every invite and reset link,
// and every two-factor challenge, in one transaction. A restore uses it, so
// that a sign-in or link that was ended after the backup was made does not
// work again. Passwords, access tokens, and SSH keys stay.
func (s *Store) DeleteAllAuthRecords(ctx context.Context) (AuthCleanupResult, error) {
	var res AuthCleanupResult
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return res, fmt.Errorf("begin auth wipe: %w", err)
	}
	defer tx.Rollback()

	for _, t := range []struct {
		table string
		count *int64
	}{
		{"sessions", &res.Sessions},
		{"invite_tokens", &res.AuthTokens},
		{"two_factor_challenges", &res.Challenges},
	} {
		r, err := tx.ExecContext(ctx, `DELETE FROM `+t.table)
		if err != nil {
			return AuthCleanupResult{}, fmt.Errorf("delete all %s: %w", t.table, err)
		}
		if *t.count, err = r.RowsAffected(); err != nil {
			return AuthCleanupResult{}, fmt.Errorf("delete all %s: %w", t.table, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return AuthCleanupResult{}, fmt.Errorf("commit auth wipe: %w", err)
	}
	return res, nil
}
