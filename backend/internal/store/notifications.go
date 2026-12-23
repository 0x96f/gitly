package store

import (
	"context"
	"fmt"
	"strings"
)

// WatchRepo makes userID watch repoID. Watching twice is not an error.
func (s *Store) WatchRepo(ctx context.Context, userID, repoID int64) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO watches (user_id, repo_id, created_at) VALUES (?, ?, ?)`,
		userID, repoID, nowUTC(),
	)
	if err != nil {
		if isForeignKeyErr(err) {
			return ErrNotFound
		}
		return fmt.Errorf("watch repo: %w", err)
	}
	return nil
}

// UnwatchRepo stops userID watching repoID. Unwatching twice is not an error.
func (s *Store) UnwatchRepo(ctx context.Context, userID, repoID int64) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM watches WHERE user_id = ? AND repo_id = ?`, userID, repoID); err != nil {
		return fmt.Errorf("unwatch repo: %w", err)
	}
	return nil
}

// Participants of an issue: its author, its assignees, and everyone who commented.
const issueParticipantsSQL = `
	SELECT author_id FROM issues WHERE id = ?
	UNION SELECT user_id FROM issue_assignees WHERE issue_id = ?
	UNION SELECT author_id FROM issue_comments WHERE issue_id = ?`

// Participants of a pull request: its author, its assignees, requested reviewers, and everyone who
// commented, reviewed, or left an inline comment.
const prParticipantsSQL = `
	SELECT author_id FROM pull_requests WHERE id = ?
	UNION SELECT user_id FROM pr_assignees WHERE pr_id = ?
	UNION SELECT user_id FROM pr_reviewers WHERE pr_id = ?
	UNION SELECT author_id FROM pr_comments WHERE pr_id = ?
	UNION SELECT author_id FROM pr_reviews WHERE pr_id = ?
	UNION SELECT author_id FROM pr_inline_comments WHERE pr_id = ?`

// ListIssueRecipients returns who should get email about an event on issueID:
// the repo's watchers plus the issue's participants. See listRecipients for
// the filters that apply.
func (s *Store) ListIssueRecipients(ctx context.Context, repoID, issueID, actorID int64) ([]User, error) {
	return s.listRecipients(ctx, repoID, actorID, issueParticipantsSQL, issueID, issueID, issueID)
}

// ListPRRecipients returns who should get email about an event on prID: the
// repo's watchers plus the pull request's participants.
func (s *Store) ListPRRecipients(ctx context.Context, repoID, prID, actorID int64) ([]User, error) {
	return s.listRecipients(ctx, repoID, actorID, prParticipantsSQL, prID, prID, prID, prID, prID, prID)
}

// listRecipients returns active users, other than actorID, who watch repoID or
// appear in the participants query. Each user must still be able to read the
// repo: a removed collaborator on a private repo gets nothing, even if they
// watched it or commented earlier. Users come back with their email address.
func (s *Store) listRecipients(ctx context.Context, repoID, actorID int64, participantsSQL string, participantArgs ...any) ([]User, error) {
	query := `
		SELECT u.id, u.username, u.email, u.display_name
		FROM users u
		JOIN repositories r ON r.id = ?
		WHERE u.is_active = 1
		  AND u.id <> ?
		  AND (
			EXISTS(SELECT 1 FROM watches w WHERE w.repo_id = r.id AND w.user_id = u.id)
			OR u.id IN (` + participantsSQL + `)
		  )
		  AND ` + canReadRepoSQL + `
		ORDER BY u.id`
	args := append([]any{repoID, actorID}, participantArgs...)
	return s.queryRecipients(ctx, query, args...)
}

// ListMentionRecipients returns the users named in usernames who should get
// email about being mentioned on repoID. It applies the same filters as
// listRecipients: active users other than actorID who can read the repo.
// Unknown names are skipped. Names must already be lowercase.
func (s *Store) ListMentionRecipients(ctx context.Context, repoID, actorID int64, usernames []string) ([]User, error) {
	if len(usernames) == 0 {
		return []User{}, nil
	}
	query := `
		SELECT u.id, u.username, u.email, u.display_name
		FROM users u
		JOIN repositories r ON r.id = ?
		WHERE u.is_active = 1
		  AND u.id <> ?
		  AND u.username IN (` + strings.TrimSuffix(strings.Repeat("?,", len(usernames)), ",") + `)
		  AND ` + canReadRepoSQL + `
		ORDER BY u.id`
	args := []any{repoID, actorID}
	for _, name := range usernames {
		args = append(args, name)
	}
	return s.queryRecipients(ctx, query, args...)
}

// usernameChunk keeps each IN list well under SQLite's bound-variable limit.
const usernameChunk = 500

// ListActiveUsernames returns which of usernames belong to active users, in
// the order given. Unknown and inactive names are left out. Names must
// already be lowercase. The web UI uses it to link only real users.
func (s *Store) ListActiveUsernames(ctx context.Context, usernames []string) ([]string, error) {
	found := map[string]bool{}
	for start := 0; start < len(usernames); start += usernameChunk {
		chunk := usernames[start:min(start+usernameChunk, len(usernames))]
		args := make([]any, len(chunk))
		for i, name := range chunk {
			args[i] = name
		}
		rows, err := s.db.QueryContext(ctx, `
			SELECT username FROM users
			WHERE is_active = 1
			  AND username IN (`+strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("list active usernames: %w", err)
		}
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				rows.Close()
				return nil, fmt.Errorf("scan active username: %w", err)
			}
			found[name] = true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, fmt.Errorf("iterate active usernames: %w", err)
		}
	}
	out := []string{}
	for _, name := range usernames {
		if found[name] {
			out = append(out, name)
		}
	}
	return out, nil
}

// canReadRepoSQL is true when user u can read repo r: the repo is public, or
// u owns it or collaborates on it. On a private repo, a removed collaborator
// fails this check even if they watched it or commented earlier.
const canReadRepoSQL = `(
			r.is_private = 0
			OR r.owner_id = u.id
			OR EXISTS(SELECT 1 FROM repo_collaborators rc WHERE rc.repo_id = r.id AND rc.user_id = u.id)
		  )`

// queryRecipients runs a recipients query that selects id, username, email,
// and display_name of active users.
func (s *Store) queryRecipients(ctx context.Context, query string, args ...any) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list notification recipients: %w", err)
	}
	defer rows.Close()

	users := []User{}
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.Username, &u.Email, &u.DisplayName); err != nil {
			return nil, fmt.Errorf("scan notification recipient: %w", err)
		}
		u.IsActive = true
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate notification recipients: %w", err)
	}
	return users, nil
}
