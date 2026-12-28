package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"gitly/internal/auth"
)

// ForkOrigin identifies the upstream repository from which a repository was forked.
type ForkOrigin struct {
	ID            int64  `json:"id"`
	OwnerUsername string `json:"owner_username"`
	Name          string `json:"name"`
}

// Repo represents a Git repository hydrated with owner, counts, and viewer permissions.
type Repo struct {
	ID                   int64       `json:"id"`
	OwnerID              int64       `json:"-"`
	Owner                User        `json:"owner"`
	Name                 string      `json:"name"`
	Description          string      `json:"description"`
	Website              string      `json:"website"`
	IsPrivate            bool        `json:"is_private"`
	DefaultBranch        string      `json:"default_branch"`
	ForkedFromID         *int64      `json:"-"`
	ForkedFrom           *ForkOrigin `json:"forked_from"`
	StarsCount           int         `json:"stars_count"`
	ForksCount           int         `json:"forks_count"`
	RequireApprovals     bool        `json:"require_approvals"`
	RequiredApprovalPct  int         `json:"required_approval_pct"`
	AllowAuthorReview    bool        `json:"allow_author_review"`
	RecordApprovalBypass bool        `json:"record_approval_bypass"`
	OpenIssuesCount      int         `json:"open_issues_count"`
	OpenPRsCount         int         `json:"open_prs_count"`
	ViewerStarred        bool        `json:"viewer_starred"`
	ViewerWatching       bool        `json:"viewer_watching"`
	ViewerCanWrite       bool        `json:"viewer_can_write"`
	ViewerIsOwner        bool        `json:"viewer_is_owner"`
	CloneHTTPSURL        string      `json:"clone_https_url"`
	CloneSSHURL          string      `json:"clone_ssh_url"`
	CreatedAt            string      `json:"created_at"`
	UpdatedAt            string      `json:"updated_at"`
}

// PopulateCloneURLs computes the HTTP and SSH clone URLs from server config values.
func (r *Repo) PopulateCloneURLs(gitHTTPBaseURL, sshHost string, sshPort int) {
	base := strings.TrimRight(gitHTTPBaseURL, "/")
	if base != "" {
		r.CloneHTTPSURL = fmt.Sprintf("%s/%s/%s.git", base, r.Owner.Username, r.Name)
	}
	if sshHost != "" {
		if sshPort == 22 || sshPort <= 0 {
			r.CloneSSHURL = fmt.Sprintf("git@%s:%s/%s.git", sshHost, r.Owner.Username, r.Name)
		} else {
			r.CloneSSHURL = fmt.Sprintf("ssh://git@%s:%d/%s/%s.git", sshHost, sshPort, r.Owner.Username, r.Name)
		}
	}
}

// Collaborator represents a user granted explicit read or write access to a repository.
type Collaborator struct {
	RepoID     int64  `json:"-"`
	UserID     int64  `json:"-"`
	User       User   `json:"user"`
	Permission string `json:"permission"`
	CreatedAt  string `json:"created_at"`
}

func viewerArg(viewerID *int64) any {
	if viewerID == nil {
		return nil
	}
	return *viewerID
}

// repoSelectPrefix returns the SELECT ... FROM clause and matching args for hydrating Repo rows.
// Owner is always projected as a public User (no email).
func repoSelectPrefix(viewerID *int64) (string, []any) {
	v := viewerArg(viewerID)
	query := `
		SELECT
			r.id, r.owner_id, r.name, r.description, r.website, r.is_private,
			r.default_branch, r.forked_from_id, r.stars_count, r.forks_count,
			r.created_at, r.updated_at,
			r.require_approvals, r.required_approval_pct, r.allow_author_review, r.record_approval_bypass,
			o.id, o.username, o.display_name, o.role, o.is_active, o.created_at, o.avatar_key,
			(SELECT COUNT(*) FROM issues i WHERE i.repo_id = r.id AND i.state = 'open') AS open_issues_count,
			(SELECT COUNT(*) FROM pull_requests pr WHERE pr.repo_id = r.id AND pr.state = 'open') AS open_prs_count,
			CASE WHEN ? IS NOT NULL AND EXISTS(
				SELECT 1 FROM stars st WHERE st.repo_id = r.id AND st.user_id = ?
			) THEN 1 ELSE 0 END AS viewer_starred,
			CASE WHEN ? IS NOT NULL AND EXISTS(
				SELECT 1 FROM watches wa WHERE wa.repo_id = r.id AND wa.user_id = ?
			) THEN 1 ELSE 0 END AS viewer_watching,
			CASE WHEN ? IS NOT NULL AND r.owner_id = ? THEN 1 ELSE 0 END AS viewer_is_owner,
			CASE WHEN ? IS NOT NULL AND (
				r.owner_id = ? OR EXISTS(
					SELECT 1 FROM repo_collaborators rc
					WHERE rc.repo_id = r.id AND rc.user_id = ? AND rc.permission = 'write'
				)
			) THEN 1 ELSE 0 END AS viewer_can_write,
			CASE WHEN f.id IS NOT NULL AND (
				f.is_private = 0 OR (
					? IS NOT NULL AND (
						f.owner_id = ? OR EXISTS(
							SELECT 1 FROM repo_collaborators fc
							WHERE fc.repo_id = f.id AND fc.user_id = ?
						)
					)
				)
			) THEN f.id ELSE NULL END AS fork_origin_id,
			fo.username AS fork_origin_owner,
			f.name AS fork_origin_name
		FROM repositories r
		JOIN users o ON o.id = r.owner_id
		LEFT JOIN repositories f ON f.id = r.forked_from_id
		LEFT JOIN users fo ON fo.id = f.owner_id`
	args := []any{v, v, v, v, v, v, v, v, v, v, v, v}
	return query, args
}

func scanRepo(sc rowScanner) (Repo, error) {
	var (
		r               Repo
		isPrivate       int
		forkedFromID    sql.NullInt64
		ownerIsActive   int
		viewerStarred   int
		viewerWatching  int
		viewerIsOwner   int
		viewerCanWrite  int
		forkOriginID    sql.NullInt64
		forkOriginOwner sql.NullString
		forkOriginName  sql.NullString
		reqApprovals    int
		allowAuthor     int
		recordBypass    int
	)
	if err := sc.Scan(
		&r.ID, &r.OwnerID, &r.Name, &r.Description, &r.Website, &isPrivate,
		&r.DefaultBranch, &forkedFromID, &r.StarsCount, &r.ForksCount,
		&r.CreatedAt, &r.UpdatedAt,
		&reqApprovals, &r.RequiredApprovalPct, &allowAuthor, &recordBypass,
		&r.Owner.ID, &r.Owner.Username, &r.Owner.DisplayName, &r.Owner.Role, &ownerIsActive, &r.Owner.CreatedAt, avatarDest(&r.Owner),
		&r.OpenIssuesCount, &r.OpenPRsCount,
		&viewerStarred, &viewerWatching, &viewerIsOwner, &viewerCanWrite,
		&forkOriginID, &forkOriginOwner, &forkOriginName,
	); err != nil {
		return Repo{}, err
	}
	r.IsPrivate = intToBool(isPrivate)
	r.RequireApprovals = intToBool(reqApprovals)
	r.AllowAuthorReview = intToBool(allowAuthor)
	r.RecordApprovalBypass = intToBool(recordBypass)
	r.ForkedFromID = nullInt64Ptr(forkedFromID)
	r.Owner.IsActive = intToBool(ownerIsActive)
	r.ViewerStarred = intToBool(viewerStarred)
	r.ViewerWatching = intToBool(viewerWatching)
	r.ViewerIsOwner = intToBool(viewerIsOwner)
	r.ViewerCanWrite = intToBool(viewerCanWrite)
	if forkOriginID.Valid && forkOriginOwner.Valid && forkOriginName.Valid {
		r.ForkedFrom = &ForkOrigin{
			ID:            forkOriginID.Int64,
			OwnerUsername: forkOriginOwner.String,
			Name:          forkOriginName.String,
		}
	}
	return r, nil
}

// CreateRepo creates a new repository. If forkedFromID is non-nil, it verifies
// the upstream repository exists and atomically increments its forks_count.
func (s *Store) CreateRepo(
	ctx context.Context,
	ownerID int64,
	name, description, website string,
	isPrivate bool,
	defaultBranch string,
	forkedFromID *int64,
) (*Repo, error) {
	name = strings.TrimSpace(strings.ToLower(name))
	description = strings.TrimSpace(description)
	website = strings.TrimSpace(website)
	defaultBranch = strings.TrimSpace(defaultBranch)
	if defaultBranch == "" {
		defaultBranch = "main"
	}

	if err := auth.ValidateRepoName(name); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin create repo: %w", err)
	}
	defer tx.Rollback()

	var forkIDArg any
	if forkedFromID != nil {
		res, err := tx.ExecContext(ctx, `UPDATE repositories SET forks_count = forks_count + 1 WHERE id = ?`, *forkedFromID)
		if err != nil {
			return nil, fmt.Errorf("increment upstream forks_count: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return nil, fmt.Errorf("increment upstream forks_count rows: %w", err)
		}
		if affected == 0 {
			return nil, ErrNotFound
		}
		forkIDArg = *forkedFromID
	}

	now := nowUTC()
	res, err := tx.ExecContext(ctx, `
		INSERT INTO repositories (
			owner_id, name, description, website, is_private, default_branch, forked_from_id,
			next_item_number, stars_count, forks_count, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, 1, 0, 0, ?, ?)`,
		ownerID, name, description, website, boolToInt(isPrivate), defaultBranch, forkIDArg, now, now,
	)
	if err != nil {
		if isUniqueConstraintErr(err) {
			return nil, fmt.Errorf("%w: repository already exists", ErrConflict)
		}
		if isForeignKeyErr(err) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("insert repository: %w", err)
	}

	newID, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("create repo last insert id: %w", err)
	}

	// The creator watches the new repo (and a fork's creator watches the fork).
	if _, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO watches (user_id, repo_id, created_at) VALUES (?, ?, ?)`,
		ownerID, newID, now,
	); err != nil {
		return nil, fmt.Errorf("watch new repo: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit create repo: %w", err)
	}

	return s.GetRepoByID(ctx, newID, &ownerID)
}

// GetRepoByOwnerAndName fetches a hydrated repository by owner username and repo name.
func (s *Store) GetRepoByOwnerAndName(ctx context.Context, ownerUsername, repoName string, viewerID *int64) (*Repo, error) {
	ownerUsername = strings.TrimSpace(ownerUsername)
	repoName = strings.TrimSpace(repoName)
	if ownerUsername == "" || repoName == "" {
		return nil, ErrNotFound
	}
	prefix, args := repoSelectPrefix(viewerID)
	args = append(args, ownerUsername, repoName)
	row := s.db.QueryRowContext(ctx, prefix+` WHERE o.username = ? AND r.name = ?`, args...)
	r, err := scanRepo(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get repo by owner and name: %w", err)
	}
	return &r, nil
}

// GetRepoByID fetches a hydrated repository by ID.
func (s *Store) GetRepoByID(ctx context.Context, id int64, viewerID *int64) (*Repo, error) {
	prefix, args := repoSelectPrefix(viewerID)
	args = append(args, id)
	row := s.db.QueryRowContext(ctx, prefix+` WHERE r.id = ?`, args...)
	r, err := scanRepo(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get repo by id: %w", err)
	}
	return &r, nil
}

// CanReadRepo reports whether viewerID (or a guest when nil) is allowed to read repoID.
// CRITICAL: Private repositories are strictly accessible ONLY to their owner or explicit
// collaborators (never guests, never non-collaborator admins).
func (s *Store) CanReadRepo(ctx context.Context, repoID int64, viewerID *int64) (bool, error) {
	var (
		ownerID   int64
		isPrivate int
	)
	err := s.db.QueryRowContext(ctx, `SELECT owner_id, is_private FROM repositories WHERE id = ?`, repoID).Scan(&ownerID, &isPrivate)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("can read repo: %w", err)
	}
	if !intToBool(isPrivate) {
		return true, nil
	}
	if viewerID == nil {
		return false, nil
	}
	if *viewerID == ownerID {
		return true, nil
	}
	var exists int
	err = s.db.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM repo_collaborators WHERE repo_id = ? AND user_id = ?)`,
		repoID, *viewerID,
	).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("can read repo collaborator check: %w", err)
	}
	return exists == 1, nil
}

// CanWriteRepo reports whether viewerID has write access to repoID.
// CRITICAL: Write access is strictly limited to the repository owner or explicit
// 'write' collaborators (never non-collaborator admins).
func (s *Store) CanWriteRepo(ctx context.Context, repoID int64, viewerID int64) (bool, error) {
	var ownerID int64
	err := s.db.QueryRowContext(ctx, `SELECT owner_id FROM repositories WHERE id = ?`, repoID).Scan(&ownerID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("can write repo: %w", err)
	}
	if viewerID == ownerID {
		return true, nil
	}
	var exists int
	err = s.db.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM repo_collaborators
			WHERE repo_id = ? AND user_id = ? AND permission = 'write'
		)`,
		repoID, viewerID,
	).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("can write repo collaborator check: %w", err)
	}
	return exists == 1, nil
}

func (s *Store) queryRepos(ctx context.Context, query string, args ...any) ([]Repo, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	repos := []Repo{}
	for rows.Next() {
		r, err := scanRepo(rows)
		if err != nil {
			return nil, err
		}
		repos = append(repos, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return repos, nil
}

// ListUserRepos lists repositories owned by ownerID. When includePrivate is false
// (or viewerID is nil), only public repositories are returned. When includePrivate
// is true, private repositories are included only if viewerID can read them.
func (s *Store) ListUserRepos(ctx context.Context, ownerID int64, includePrivate bool, viewerID *int64) ([]Repo, error) {
	prefix, args := repoSelectPrefix(viewerID)
	var where string
	if !includePrivate || viewerID == nil {
		where = ` WHERE r.owner_id = ? AND r.is_private = 0`
		args = append(args, ownerID)
	} else {
		where = ` WHERE r.owner_id = ? AND (
			r.is_private = 0 OR r.owner_id = ? OR EXISTS(
				SELECT 1 FROM repo_collaborators vc WHERE vc.repo_id = r.id AND vc.user_id = ?
			)
		)`
		args = append(args, ownerID, *viewerID, *viewerID)
	}
	repos, err := s.queryRepos(ctx, prefix+where+` ORDER BY r.updated_at DESC, r.id DESC`, args...)
	if err != nil {
		return nil, fmt.Errorf("list user repos: %w", err)
	}
	return repos, nil
}

// ListAccessibleRepos returns repositories owned by userID or where userID is a collaborator.
func (s *Store) ListAccessibleRepos(ctx context.Context, userID int64) ([]Repo, error) {
	prefix, args := repoSelectPrefix(&userID)
	where := ` WHERE r.owner_id = ? OR EXISTS(
		SELECT 1 FROM repo_collaborators vc WHERE vc.repo_id = r.id AND vc.user_id = ?
	)`
	args = append(args, userID, userID)
	repos, err := s.queryRepos(ctx, prefix+where+` ORDER BY r.updated_at DESC, r.id DESC`, args...)
	if err != nil {
		return nil, fmt.Errorf("list accessible repos: %w", err)
	}
	return repos, nil
}

// ListStarredRepos returns repositories starred by userID that viewerID is allowed to see.
func (s *Store) ListStarredRepos(ctx context.Context, userID int64, viewerID *int64) ([]Repo, error) {
	prefix, args := repoSelectPrefix(viewerID)
	query := prefix + `
		JOIN stars user_star ON user_star.repo_id = r.id AND user_star.user_id = ?`
	args = append(args, userID)

	if viewerID == nil {
		query += ` WHERE r.is_private = 0`
	} else {
		query += ` WHERE (
			r.is_private = 0 OR r.owner_id = ? OR EXISTS(
				SELECT 1 FROM repo_collaborators vc WHERE vc.repo_id = r.id AND vc.user_id = ?
			)
		)`
		args = append(args, *viewerID, *viewerID)
	}
	query += ` ORDER BY user_star.created_at DESC, r.id DESC`

	repos, err := s.queryRepos(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list starred repos: %w", err)
	}
	return repos, nil
}

// MaxPinnedRepos is the most repositories a user can pin to their profile.
const MaxPinnedRepos = 6

// ListPinnedRepos returns the repositories userID pinned to their profile, in pin
// order. Only repos userID still owns are returned. Private repos follow the same
// rule as ListUserRepos: they are hidden unless includePrivate is true and viewerID
// can read them.
func (s *Store) ListPinnedRepos(ctx context.Context, userID int64, includePrivate bool, viewerID *int64) ([]Repo, error) {
	prefix, args := repoSelectPrefix(viewerID)
	query := prefix + `
		JOIN pinned_repos p ON p.repo_id = r.id AND p.user_id = ?`
	args = append(args, userID)

	if !includePrivate || viewerID == nil {
		query += ` WHERE r.owner_id = ? AND r.is_private = 0`
		args = append(args, userID)
	} else {
		query += ` WHERE r.owner_id = ? AND (
			r.is_private = 0 OR r.owner_id = ? OR EXISTS(
				SELECT 1 FROM repo_collaborators vc WHERE vc.repo_id = r.id AND vc.user_id = ?
			)
		)`
		args = append(args, userID, *viewerID, *viewerID)
	}
	query += ` ORDER BY p.position`

	repos, err := s.queryRepos(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list pinned repos: %w", err)
	}
	return repos, nil
}

// SetPinnedRepos replaces userID's pinned repositories with repoIDs, in that order.
// Every ID must be a repo that userID owns. If one is not, it returns ErrNotFound
// and leaves the existing pins unchanged. An empty list removes all pins.
func (s *Store) SetPinnedRepos(ctx context.Context, userID int64, repoIDs []int64) error {
	if len(repoIDs) > MaxPinnedRepos {
		return fmt.Errorf("%w: you can pin at most %d repositories", ErrInvalidInput, MaxPinnedRepos)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin set pinned repos: %w", err)
	}
	defer tx.Rollback()

	// Check each ID on its own, so a duplicate ID cannot make the check pass.
	for _, repoID := range repoIDs {
		var owned int
		if err := tx.QueryRowContext(ctx,
			`SELECT EXISTS(SELECT 1 FROM repositories WHERE id = ? AND owner_id = ?)`,
			repoID, userID,
		).Scan(&owned); err != nil {
			return fmt.Errorf("check pinned repo owner: %w", err)
		}
		if owned == 0 {
			return ErrNotFound
		}
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM pinned_repos WHERE user_id = ?`, userID); err != nil {
		return fmt.Errorf("delete pinned repos: %w", err)
	}

	now := nowUTC()
	for i, repoID := range repoIDs {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO pinned_repos (user_id, repo_id, position, created_at) VALUES (?, ?, ?, ?)`,
			userID, repoID, i, now,
		); err != nil {
			if isUniqueConstraintErr(err) {
				return fmt.Errorf("%w: duplicate repository in pinned list", ErrInvalidInput)
			}
			return fmt.Errorf("insert pinned repo: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit set pinned repos: %w", err)
	}
	return nil
}

// ListForks lists direct forks of repoID, filtering out private forks that viewerID cannot read.
func (s *Store) ListForks(ctx context.Context, repoID int64, viewerID *int64) ([]Repo, error) {
	prefix, args := repoSelectPrefix(viewerID)
	query := prefix + ` WHERE r.forked_from_id = ?`
	args = append(args, repoID)

	if viewerID == nil {
		query += ` AND r.is_private = 0`
	} else {
		query += ` AND (
			r.is_private = 0 OR r.owner_id = ? OR EXISTS(
				SELECT 1 FROM repo_collaborators vc WHERE vc.repo_id = r.id AND vc.user_id = ?
			)
		)`
		args = append(args, *viewerID, *viewerID)
	}
	query += ` ORDER BY r.stars_count DESC, r.created_at DESC, r.id DESC`

	repos, err := s.queryRepos(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list forks: %w", err)
	}
	return repos, nil
}

// ApprovalSettingsUpdate holds optional changes to a repo's approval settings.
// Nil fields are left unchanged.
type ApprovalSettingsUpdate struct {
	RequireApprovals     *bool
	RequiredApprovalPct  *int
	AllowAuthorReview    *bool
	RecordApprovalBypass *bool
}

// UpdateRepo updates repository metadata and returns the hydrated repository for its owner.
func (s *Store) UpdateRepo(
	ctx context.Context,
	repoID int64,
	name, description, website *string,
	isPrivate *bool,
	defaultBranch *string,
	approvals ApprovalSettingsUpdate,
) (*Repo, error) {
	return s.UpdateRepoThen(ctx, repoID, name, description, website, isPrivate, defaultBranch, approvals, nil)
}

// UpdateRepoThen updates repository metadata like UpdateRepo, and runs apply
// inside the same transaction right before the commit. apply is where the
// caller changes Git, for example the HEAD branch. apply runs only after the
// update succeeded, so a missing repo or a name conflict never reaches Git. If
// apply fails, the transaction rolls back and the returned error wraps apply's
// error. If the commit fails after apply succeeded, the error wraps
// ErrCommitFailed and the caller must undo what apply did. apply must not call
// the Store: the transaction holds the only database connection.
func (s *Store) UpdateRepoThen(
	ctx context.Context,
	repoID int64,
	name, description, website *string,
	isPrivate *bool,
	defaultBranch *string,
	approvals ApprovalSettingsUpdate,
	apply func() error,
) (*Repo, error) {
	var sets []string
	var args []any

	if name != nil {
		n := strings.TrimSpace(strings.ToLower(*name))
		if err := auth.ValidateRepoName(n); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		sets = append(sets, "name = ?")
		args = append(args, n)
	}
	if description != nil {
		sets = append(sets, "description = ?")
		args = append(args, strings.TrimSpace(*description))
	}
	if website != nil {
		sets = append(sets, "website = ?")
		args = append(args, strings.TrimSpace(*website))
	}
	if isPrivate != nil {
		sets = append(sets, "is_private = ?")
		args = append(args, boolToInt(*isPrivate))
	}
	if defaultBranch != nil {
		b := strings.TrimSpace(*defaultBranch)
		if b == "" {
			return nil, fmt.Errorf("%w: default branch cannot be empty", ErrInvalidInput)
		}
		sets = append(sets, "default_branch = ?")
		args = append(args, b)
	}
	if approvals.RequireApprovals != nil {
		sets = append(sets, "require_approvals = ?")
		args = append(args, boolToInt(*approvals.RequireApprovals))
	}
	if approvals.RequiredApprovalPct != nil {
		pct := *approvals.RequiredApprovalPct
		if pct < 1 || pct > 100 {
			return nil, fmt.Errorf("%w: required approval percentage must be between 1 and 100", ErrInvalidInput)
		}
		sets = append(sets, "required_approval_pct = ?")
		args = append(args, pct)
	}
	if approvals.AllowAuthorReview != nil {
		sets = append(sets, "allow_author_review = ?")
		args = append(args, boolToInt(*approvals.AllowAuthorReview))
	}
	if approvals.RecordApprovalBypass != nil {
		sets = append(sets, "record_approval_bypass = ?")
		args = append(args, boolToInt(*approvals.RecordApprovalBypass))
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin update repo: %w", err)
	}
	defer tx.Rollback()

	var ownerID int64
	if err := tx.QueryRowContext(ctx, `SELECT owner_id FROM repositories WHERE id = ?`, repoID).Scan(&ownerID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("lookup repo for update: %w", err)
	}

	if len(sets) > 0 {
		sets = append(sets, "updated_at = ?")
		args = append(args, nowUTC(), repoID)

		if _, err := tx.ExecContext(ctx, `UPDATE repositories SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...); err != nil {
			if isUniqueConstraintErr(err) {
				return nil, fmt.Errorf("%w: repository name already exists", ErrConflict)
			}
			return nil, fmt.Errorf("update repo: %w", err)
		}
	}

	if err := commitAfterApply(tx, apply); err != nil {
		return nil, err
	}
	return s.GetRepoByID(ctx, repoID, &ownerID)
}

// DeleteRepo deletes a repository and, if it was a fork, safely decrements the
// upstream repository's forks_count.
func (s *Store) DeleteRepo(ctx context.Context, repoID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delete repo: %w", err)
	}
	defer tx.Rollback()

	var forkedFromID sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT forked_from_id FROM repositories WHERE id = ?`, repoID).Scan(&forkedFromID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("lookup repo for delete: %w", err)
	}

	// Preserve cross-fork PR history in upstream repos while satisfying the NOT NULL FK on head_repo_id.
	if _, err := tx.ExecContext(ctx, `
		UPDATE pull_requests SET head_repo_id = repo_id
		WHERE head_repo_id = ? AND repo_id != ?`,
		repoID, repoID,
	); err != nil {
		return fmt.Errorf("detach cross-fork pull requests: %w", err)
	}

	// Delete PRs owned by this repo before deleting the repo row to avoid self-FK conflicts on head_repo_id.
	if _, err := tx.ExecContext(ctx, `DELETE FROM pull_requests WHERE repo_id = ?`, repoID); err != nil {
		return fmt.Errorf("delete repo pull requests: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM repositories WHERE id = ?`, repoID); err != nil {
		return fmt.Errorf("delete repository: %w", err)
	}

	if forkedFromID.Valid {
		if _, err := tx.ExecContext(ctx, `
			UPDATE repositories SET forks_count = MAX(0, forks_count - 1) WHERE id = ?`,
			forkedFromID.Int64,
		); err != nil {
			return fmt.Errorf("decrement upstream forks_count: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit delete repo: %w", err)
	}
	return nil
}

// TouchRepoUpdatedAt updates a repository's updated_at timestamp to now (UTC).
func (s *Store) TouchRepoUpdatedAt(ctx context.Context, repoID int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE repositories SET updated_at = ? WHERE id = ?`, nowUTC(), repoID)
	if err != nil {
		return fmt.Errorf("touch repo updated_at: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("touch repo updated_at rows: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// ListCollaborators returns all collaborators for repoID with public User info.
func (s *Store) ListCollaborators(ctx context.Context, repoID int64) ([]Collaborator, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT rc.repo_id, rc.user_id, rc.permission, rc.created_at,
		       u.id, u.username, u.display_name, u.role, u.is_active, u.created_at, u.avatar_key
		FROM repo_collaborators rc
		JOIN users u ON u.id = rc.user_id
		WHERE rc.repo_id = ?
		ORDER BY rc.created_at ASC, rc.user_id ASC`,
		repoID,
	)
	if err != nil {
		return nil, fmt.Errorf("list collaborators: %w", err)
	}
	defer rows.Close()

	collabs := []Collaborator{}
	for rows.Next() {
		var (
			c        Collaborator
			isActive int
		)
		if err := rows.Scan(
			&c.RepoID, &c.UserID, &c.Permission, &c.CreatedAt,
			&c.User.ID, &c.User.Username, &c.User.DisplayName, &c.User.Role, &isActive, &c.User.CreatedAt, avatarDest(&c.User),
		); err != nil {
			return nil, fmt.Errorf("scan collaborator: %w", err)
		}
		c.User.IsActive = intToBool(isActive)
		collabs = append(collabs, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list collaborators rows: %w", err)
	}
	return collabs, nil
}

// UpsertCollaborator adds or updates a collaborator's permission ('read' or
// 'write'). The bool is true only when userID was not a collaborator before.
func (s *Store) UpsertCollaborator(ctx context.Context, repoID, userID int64, permission string) (*Collaborator, bool, error) {
	permission = strings.TrimSpace(strings.ToLower(permission))
	if permission != "read" && permission != "write" {
		return nil, false, fmt.Errorf("%w: permission must be 'read' or 'write'", ErrInvalidInput)
	}

	var ownerID int64
	if err := s.db.QueryRowContext(ctx, `SELECT owner_id FROM repositories WHERE id = ?`, repoID).Scan(&ownerID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, ErrNotFound
		}
		return nil, false, fmt.Errorf("lookup repo owner: %w", err)
	}
	if ownerID == userID {
		return nil, false, fmt.Errorf("%w: repository owner cannot be added as a collaborator", ErrInvalidInput)
	}

	now := nowUTC()
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO repo_collaborators (repo_id, user_id, permission, created_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(repo_id, user_id) DO NOTHING`,
		repoID, userID, permission, now,
	)
	if err != nil {
		if isForeignKeyErr(err) {
			return nil, false, ErrNotFound
		}
		return nil, false, fmt.Errorf("upsert collaborator: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, false, fmt.Errorf("upsert collaborator rows affected: %w", err)
	}
	created := n > 0
	if !created {
		if _, err := s.db.ExecContext(ctx,
			`UPDATE repo_collaborators SET permission = ? WHERE repo_id = ? AND user_id = ?`,
			permission, repoID, userID,
		); err != nil {
			return nil, false, fmt.Errorf("update collaborator permission: %w", err)
		}
	}

	var (
		c        Collaborator
		isActive int
	)
	err = s.db.QueryRowContext(ctx, `
		SELECT rc.repo_id, rc.user_id, rc.permission, rc.created_at,
		       u.id, u.username, u.display_name, u.role, u.is_active, u.created_at, u.avatar_key
		FROM repo_collaborators rc
		JOIN users u ON u.id = rc.user_id
		WHERE rc.repo_id = ? AND rc.user_id = ?`,
		repoID, userID,
	).Scan(
		&c.RepoID, &c.UserID, &c.Permission, &c.CreatedAt,
		&c.User.ID, &c.User.Username, &c.User.DisplayName, &c.User.Role, &isActive, &c.User.CreatedAt, avatarDest(&c.User),
	)
	if err != nil {
		return nil, false, fmt.Errorf("load upserted collaborator: %w", err)
	}
	c.User.IsActive = intToBool(isActive)
	return &c, created, nil
}

// RemoveCollaborator removes userID from repoID's collaborators.
func (s *Store) RemoveCollaborator(ctx context.Context, repoID, userID int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM repo_collaborators WHERE repo_id = ? AND user_id = ?`, repoID, userID)
	if err != nil {
		return fmt.Errorf("remove collaborator: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("remove collaborator rows: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// StarRepo idempotently stars repoID for userID inside a transaction and returns
// the updated stars_count.
func (s *Store) StarRepo(ctx context.Context, userID, repoID int64) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin star repo: %w", err)
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM repositories WHERE id = ?)`, repoID).Scan(&exists); err != nil {
		return 0, fmt.Errorf("check repo exists for star: %w", err)
	}
	if exists == 0 {
		return 0, ErrNotFound
	}

	res, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO stars (user_id, repo_id, created_at) VALUES (?, ?, ?)`,
		userID, repoID, nowUTC(),
	)
	if err != nil {
		if isForeignKeyErr(err) {
			return 0, ErrNotFound
		}
		return 0, fmt.Errorf("insert star: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("insert star rows: %w", err)
	}
	if affected > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE repositories SET stars_count = stars_count + 1 WHERE id = ?`, repoID); err != nil {
			return 0, fmt.Errorf("increment stars_count: %w", err)
		}
	}

	var count int
	if err := tx.QueryRowContext(ctx, `SELECT stars_count FROM repositories WHERE id = ?`, repoID).Scan(&count); err != nil {
		return 0, fmt.Errorf("read stars_count: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit star repo: %w", err)
	}
	return count, nil
}

// UnstarRepo idempotently removes userID's star from repoID inside a transaction
// and returns the updated stars_count.
func (s *Store) UnstarRepo(ctx context.Context, userID, repoID int64) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin unstar repo: %w", err)
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM repositories WHERE id = ?)`, repoID).Scan(&exists); err != nil {
		return 0, fmt.Errorf("check repo exists for unstar: %w", err)
	}
	if exists == 0 {
		return 0, ErrNotFound
	}

	res, err := tx.ExecContext(ctx, `DELETE FROM stars WHERE user_id = ? AND repo_id = ?`, userID, repoID)
	if err != nil {
		return 0, fmt.Errorf("delete star: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("delete star rows: %w", err)
	}
	if affected > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE repositories SET stars_count = MAX(0, stars_count - 1) WHERE id = ?`, repoID); err != nil {
			return 0, fmt.Errorf("decrement stars_count: %w", err)
		}
	}

	var count int
	if err := tx.QueryRowContext(ctx, `SELECT stars_count FROM repositories WHERE id = ?`, repoID).Scan(&count); err != nil {
		return 0, fmt.Errorf("read stars_count: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit unstar repo: %w", err)
	}
	return count, nil
}

// ListStargazers returns public User records for everyone who starred repoID.
func (s *Store) ListStargazers(ctx context.Context, repoID int64) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT u.id, u.username, u.display_name, u.role, u.is_active, u.created_at, u.avatar_key
		FROM stars st
		JOIN users u ON u.id = st.user_id
		WHERE st.repo_id = ?
		ORDER BY st.created_at DESC, u.id DESC`,
		repoID,
	)
	if err != nil {
		return nil, fmt.Errorf("list stargazers: %w", err)
	}
	defer rows.Close()

	users := []User{}
	for rows.Next() {
		var (
			u        User
			isActive int
		)
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &isActive, &u.CreatedAt, avatarDest(&u)); err != nil {
			return nil, fmt.Errorf("scan stargazer: %w", err)
		}
		u.IsActive = intToBool(isActive)
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list stargazers rows: %w", err)
	}
	return users, nil
}
