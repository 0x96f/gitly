package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// ReviewsSummary summarizes substantive reviewer verdicts on a pull request.
type ReviewsSummary struct {
	Approved         int `json:"approved"`
	ChangesRequested int `json:"changes_requested"`
}

// PullRequest represents a pull request hydrated with author, head repo metadata,
// labels, assignees, counts, and review summary.
type PullRequest struct {
	ID                    int64           `json:"id"`
	RepoID                int64           `json:"repo_id"`
	Number                int             `json:"number"`
	AuthorID              int64           `json:"-"`
	Author                User            `json:"author"`
	Title                 string          `json:"title"`
	Body                  string          `json:"body"`
	State                 string          `json:"state"`
	BaseBranch            string          `json:"base_branch"`
	HeadRepoID            int64           `json:"head_repo_id"`
	HeadRepoOwner         string          `json:"head_repo_owner"`
	HeadRepoName          string          `json:"head_repo_name"`
	HeadBranch            string          `json:"head_branch"`
	BaseSHA               string          `json:"base_sha"`
	HeadSHA               string          `json:"head_sha"`
	MergeCommitSHA        *string         `json:"merge_commit_sha"`
	MergeStrategy         *string         `json:"merge_strategy"`
	Mergeable             bool            `json:"mergeable"`
	MergedByID            *int64          `json:"-"`
	MergedBy              *User           `json:"merged_by"`
	ApprovalsBypassedByID *int64          `json:"-"`
	ApprovalsBypassedBy   *User           `json:"approvals_bypassed_by"`
	Reviewers             []PRReviewer    `json:"reviewers"`
	ApprovalStatus        *ApprovalStatus `json:"approval_status"`
	MergedAt              *string         `json:"merged_at"`
	ClosedAt              *string         `json:"closed_at"`
	Labels                []Label         `json:"labels"`
	Assignees             []User          `json:"assignees"`
	CommentsCount         int             `json:"comments_count"`
	ReviewsSummary        *ReviewsSummary `json:"reviews_summary,omitempty"`
	CreatedAt             string          `json:"created_at"`
	UpdatedAt             string          `json:"updated_at"`
	RepoOwner             string          `json:"repo_owner,omitempty"`
	RepoName              string          `json:"repo_name,omitempty"`
}

// PRComment represents a general conversation comment on a pull request.
type PRComment struct {
	ID        int64  `json:"id"`
	PRID      int64  `json:"pr_id"`
	AuthorID  int64  `json:"-"`
	Author    User   `json:"author"`
	Body      string `json:"body"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// PRReview represents a code review submission on a pull request.
type PRReview struct {
	ID        int64  `json:"id"`
	PRID      int64  `json:"pr_id"`
	AuthorID  int64  `json:"-"`
	Author    User   `json:"author"`
	State     string `json:"state"`
	Body      string `json:"body"`
	CommitSHA string `json:"commit_sha"`
	CreatedAt string `json:"created_at"`
}

// PRInlineComment represents a diff-line anchored comment (or thread reply) on a PR.
type PRInlineComment struct {
	ID        int64  `json:"id"`
	PRID      int64  `json:"pr_id"`
	ReviewID  *int64 `json:"review_id"`
	AuthorID  int64  `json:"-"`
	Author    User   `json:"author"`
	Path      string `json:"path"`
	Side      string `json:"side"`
	Line      int    `json:"line"`
	StartLine *int   `json:"start_line"`
	CommitSHA string `json:"commit_sha"`
	Body      string `json:"body"`
	Resolved  bool   `json:"resolved"`
	ReplyToID *int64 `json:"reply_to_id"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// PRInlineCommentInput holds parameters for creating an inline diff comment.
type PRInlineCommentInput struct {
	Path      string
	Side      string
	Line      int
	StartLine *int
	CommitSHA string
	Body      string
	ReplyToID *int64
}

// PRFilter specifies filters for listing pull requests.
type PRFilter struct {
	State     string   // "", "all", "open", "closed", "merged"
	Labels    []string // all specified labels must match (case-insensitive)
	Assignees []string // all specified assignees must match (case-insensitive)
	Author    string   // author username (case-insensitive)
	Search    []string // free-text terms matching title or body (case-insensitive)
}

const prSelectCols = `
	pr.id, pr.repo_id, pr.number, pr.author_id, pr.title, pr.body, pr.state,
	pr.base_branch, pr.head_repo_id, hro.username, hr.name, pr.head_branch,
	pr.base_sha, pr.head_sha, pr.merge_commit_sha, pr.merge_strategy,
	pr.merged_by_id, pr.merged_at, pr.closed_at, pr.created_at, pr.updated_at,
	a.id, a.username, a.display_name, a.role, a.is_active, a.created_at, a.avatar_key,
	mb.id, mb.username, mb.display_name, mb.role, mb.is_active, mb.created_at, mb.avatar_key,
	pr.approvals_bypassed_by_id,
	ab.id, ab.username, ab.display_name, ab.role, ab.is_active, ab.created_at, ab.avatar_key,
	(SELECT COUNT(*) FROM pr_comments pc WHERE pc.pr_id = pr.id) AS comments_count`

func scanPullRequest(sc rowScanner, withRepoNames bool) (PullRequest, error) {
	var (
		pr             PullRequest
		mergeCommitSHA sql.NullString
		mergeStrategy  sql.NullString
		mergedByID     sql.NullInt64
		mergedAt       sql.NullString
		closedAt       sql.NullString
		authorActive   int
		mbID           sql.NullInt64
		mbUsername     sql.NullString
		mbDisplayName  sql.NullString
		mbRole         sql.NullString
		mbActive       sql.NullInt64
		mbCreatedAt    sql.NullString
		mbAvatar       sql.NullString
		abByID         sql.NullInt64
		abID           sql.NullInt64
		abUsername     sql.NullString
		abDisplayName  sql.NullString
		abRole         sql.NullString
		abActive       sql.NullInt64
		abCreatedAt    sql.NullString
		abAvatar       sql.NullString
	)
	dest := []any{
		&pr.ID, &pr.RepoID, &pr.Number, &pr.AuthorID, &pr.Title, &pr.Body, &pr.State,
		&pr.BaseBranch, &pr.HeadRepoID, &pr.HeadRepoOwner, &pr.HeadRepoName, &pr.HeadBranch,
		&pr.BaseSHA, &pr.HeadSHA, &mergeCommitSHA, &mergeStrategy,
		&mergedByID, &mergedAt, &closedAt, &pr.CreatedAt, &pr.UpdatedAt,
		&pr.Author.ID, &pr.Author.Username, &pr.Author.DisplayName, &pr.Author.Role, &authorActive, &pr.Author.CreatedAt, avatarDest(&pr.Author),
		&mbID, &mbUsername, &mbDisplayName, &mbRole, &mbActive, &mbCreatedAt, &mbAvatar,
		&abByID, &abID, &abUsername, &abDisplayName, &abRole, &abActive, &abCreatedAt, &abAvatar,
		&pr.CommentsCount,
	}
	if withRepoNames {
		dest = append(dest, &pr.RepoOwner, &pr.RepoName)
	}
	if err := sc.Scan(dest...); err != nil {
		return PullRequest{}, err
	}
	pr.Author.IsActive = intToBool(authorActive)
	pr.MergeCommitSHA = nullStringPtr(mergeCommitSHA)
	pr.MergeStrategy = nullStringPtr(mergeStrategy)
	pr.MergedByID = nullInt64Ptr(mergedByID)
	pr.MergedAt = nullStringPtr(mergedAt)
	pr.ClosedAt = nullStringPtr(closedAt)
	if mbID.Valid {
		pr.MergedBy = &User{
			ID:          mbID.Int64,
			Username:    mbUsername.String,
			DisplayName: mbDisplayName.String,
			Role:        mbRole.String,
			IsActive:    mbActive.Int64 != 0,
			CreatedAt:   mbCreatedAt.String,
		}
		pr.MergedBy.setAvatar(mbAvatar)
	}
	pr.ApprovalsBypassedByID = nullInt64Ptr(abByID)
	if abID.Valid {
		pr.ApprovalsBypassedBy = &User{
			ID:          abID.Int64,
			Username:    abUsername.String,
			DisplayName: abDisplayName.String,
			Role:        abRole.String,
			IsActive:    abActive.Int64 != 0,
			CreatedAt:   abCreatedAt.String,
		}
		pr.ApprovalsBypassedBy.setAvatar(abAvatar)
	}
	pr.Labels = []Label{}
	pr.Assignees = []User{}
	pr.Reviewers = []PRReviewer{}
	pr.ReviewsSummary = &ReviewsSummary{}
	return pr, nil
}

func (s *Store) hydratePullRequests(ctx context.Context, pulls []PullRequest) error {
	if len(pulls) == 0 {
		return nil
	}
	ids := make([]any, len(pulls))
	indexByID := make(map[int64]int, len(pulls))
	for i := range pulls {
		ids[i] = pulls[i].ID
		indexByID[pulls[i].ID] = i
		pulls[i].Labels = []Label{}
		pulls[i].Assignees = []User{}
		pulls[i].Reviewers = []PRReviewer{}
		pulls[i].ReviewsSummary = &ReviewsSummary{}
	}
	ph := sqlPlaceholders(len(pulls))

	// Labels
	lRows, err := s.db.QueryContext(ctx, `
		SELECT pl.pr_id, l.id, l.repo_id, l.name, l.color, l.description
		FROM pr_labels pl
		JOIN labels l ON l.id = pl.label_id
		WHERE pl.pr_id IN (`+ph+`)
		ORDER BY LOWER(l.name) ASC, l.id ASC`,
		ids...,
	)
	if err != nil {
		return fmt.Errorf("hydrate pr labels: %w", err)
	}
	defer lRows.Close()
	for lRows.Next() {
		var prID int64
		var l Label
		if err := lRows.Scan(&prID, &l.ID, &l.RepoID, &l.Name, &l.Color, &l.Description); err != nil {
			return fmt.Errorf("scan pr label: %w", err)
		}
		if idx, ok := indexByID[prID]; ok {
			pulls[idx].Labels = append(pulls[idx].Labels, l)
		}
	}
	if err := lRows.Err(); err != nil {
		return fmt.Errorf("hydrate pr labels rows: %w", err)
	}

	// Assignees (strictly public Users)
	aRows, err := s.db.QueryContext(ctx, `
		SELECT pa.pr_id, u.id, u.username, u.display_name, u.role, u.is_active, u.created_at, u.avatar_key
		FROM pr_assignees pa
		JOIN users u ON u.id = pa.user_id
		WHERE pa.pr_id IN (`+ph+`)
		ORDER BY u.username ASC, u.id ASC`,
		ids...,
	)
	if err != nil {
		return fmt.Errorf("hydrate pr assignees: %w", err)
	}
	defer aRows.Close()
	for aRows.Next() {
		var (
			prID     int64
			u        User
			isActive int
		)
		if err := aRows.Scan(&prID, &u.ID, &u.Username, &u.DisplayName, &u.Role, &isActive, &u.CreatedAt, avatarDest(&u)); err != nil {
			return fmt.Errorf("scan pr assignee: %w", err)
		}
		u.IsActive = intToBool(isActive)
		if idx, ok := indexByID[prID]; ok {
			pulls[idx].Assignees = append(pulls[idx].Assignees, u)
		}
	}
	if err := aRows.Err(); err != nil {
		return fmt.Errorf("hydrate pr assignees rows: %w", err)
	}

	// Reviews summary (latest substantive verdict per reviewer per PR)
	rRows, err := s.db.QueryContext(ctx, `
		SELECT pr_id, author_id, state, COALESCE(commit_sha, '')
		FROM pr_reviews
		WHERE pr_id IN (`+ph+`) AND state IN ('approved', 'changes_requested')
		ORDER BY created_at ASC, id ASC`,
		ids...,
	)
	if err != nil {
		return fmt.Errorf("hydrate pr reviews summary: %w", err)
	}
	defer rRows.Close()

	// Rows come oldest first, so the last row per reviewer is their latest
	// verdict. Earlier verdicts are never used, even when the latest one is
	// a stale approval.
	type review struct{ state, commitSHA string }
	latestReview := make(map[int64]map[int64]review)
	for rRows.Next() {
		var (
			prID     int64
			authorID int64
			rv       review
		)
		if err := rRows.Scan(&prID, &authorID, &rv.state, &rv.commitSHA); err != nil {
			return fmt.Errorf("scan pr review verdict: %w", err)
		}
		if latestReview[prID] == nil {
			latestReview[prID] = make(map[int64]review)
		}
		latestReview[prID][authorID] = rv
	}
	if err := rRows.Err(); err != nil {
		return fmt.Errorf("hydrate pr reviews summary rows: %w", err)
	}

	// latestVerdict holds each reviewer's current verdict against the PR's
	// head commit. A reviewer without one is left out, so they are pending.
	latestVerdict := make(map[int64]map[int64]string)
	for prID, byAuthor := range latestReview {
		idx, ok := indexByID[prID]
		if !ok {
			continue
		}
		latestVerdict[prID] = make(map[int64]string)
		summary := &ReviewsSummary{}
		for authorID, rv := range byAuthor {
			verdict := currentVerdict(rv.state, rv.commitSHA, pulls[idx].HeadSHA)
			if verdict == "" {
				continue
			}
			latestVerdict[prID][authorID] = verdict
			switch verdict {
			case "approved":
				summary.Approved++
			case "changes_requested":
				summary.ChangesRequested++
			}
		}
		pulls[idx].ReviewsSummary = summary
	}

	return s.hydratePRApprovals(ctx, pulls, ids, ph, latestVerdict)
}

// currentVerdict returns the verdict that a reviewer's latest substantive
// review gives on a PR whose head commit is headSHA, or "" for none
// (pending). An approval counts only for the commit it was given on, so a
// push makes it stale. An approval with no recorded commit is stale too. A
// changes_requested verdict keeps blocking after new pushes until the
// reviewer reviews again.
func currentVerdict(state, commitSHA, headSHA string) string {
	switch state {
	case "approved":
		if commitSHA == "" || commitSHA != headSHA {
			return ""
		}
		return state
	case "changes_requested":
		return state
	}
	return ""
}

func (s *Store) getPullRequestByID(ctx context.Context, prID int64) (*PullRequest, error) {
	pr, err := s.scanPullRequestByID(ctx, prID)
	if err != nil {
		return nil, err
	}
	slice := []PullRequest{*pr}
	if err := s.hydratePullRequests(ctx, slice); err != nil {
		return nil, err
	}
	return &slice[0], nil
}

// scanPullRequestByID loads one PR row without hydrating it.
func (s *Store) scanPullRequestByID(ctx context.Context, prID int64) (*PullRequest, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT `+prSelectCols+`
		FROM pull_requests pr
		JOIN repositories hr ON hr.id = pr.head_repo_id
		JOIN users hro ON hro.id = hr.owner_id
		JOIN users a ON a.id = pr.author_id
		LEFT JOIN users mb ON mb.id = pr.merged_by_id
		LEFT JOIN users ab ON ab.id = pr.approvals_bypassed_by_id
		WHERE pr.id = ?`,
		prID,
	)
	pr, err := scanPullRequest(row, false)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get pull request by id: %w", err)
	}
	return &pr, nil
}

// CreatePullRequest creates a new pull request in repoID using the shared
// issue/PR sequence. Every assignee must be eligible (see eligiblePRAssignee).
// The caller checks that the author may set assignees at all.
func (s *Store) CreatePullRequest(
	ctx context.Context,
	repoID, authorID int64,
	title, body, baseBranch string,
	headRepoID int64,
	headBranch, baseSHA, headSHA string,
	labelIDs, assigneeIDs []int64,
) (*PullRequest, error) {
	title = strings.TrimSpace(title)
	baseBranch = strings.TrimSpace(baseBranch)
	headBranch = strings.TrimSpace(headBranch)
	if title == "" || baseBranch == "" || headBranch == "" {
		return nil, fmt.Errorf("%w: title, base_branch, and head_branch are required", ErrInvalidInput)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin create pull request: %w", err)
	}
	defer tx.Rollback()

	cleanLabels, err := validateRepoLabelsTx(ctx, tx, repoID, labelIDs)
	if err != nil {
		return nil, err
	}
	cleanAssignees := dedupInt64(assigneeIDs)

	number, err := s.NextItemNumber(ctx, tx, repoID)
	if err != nil {
		return nil, err
	}

	now := nowUTC()
	res, err := tx.ExecContext(ctx, `
		INSERT INTO pull_requests (
			repo_id, number, author_id, title, body, state,
			base_branch, head_repo_id, head_branch, base_sha, head_sha,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, 'open', ?, ?, ?, ?, ?, ?, ?)`,
		repoID, number, authorID, title, body,
		baseBranch, headRepoID, headBranch, baseSHA, headSHA,
		now, now,
	)
	if err != nil {
		if isForeignKeyErr(err) {
			return nil, fmt.Errorf("%w: invalid repository, head repository, or author", ErrInvalidInput)
		}
		return nil, fmt.Errorf("insert pull request: %w", err)
	}
	prID, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("create pull request id: %w", err)
	}

	for _, lid := range cleanLabels {
		if _, err := tx.ExecContext(ctx, `INSERT INTO pr_labels (pr_id, label_id) VALUES (?, ?)`, prID, lid); err != nil {
			return nil, fmt.Errorf("insert pr label: %w", err)
		}
	}
	// The PR row exists now, so the author counts as a participant.
	if err := checkNewAssignees(cleanAssignees, nil, func(uid int64) (bool, error) {
		return eligiblePRAssignee(ctx, tx, repoID, prID, uid)
	}); err != nil {
		return nil, err
	}
	for _, uid := range cleanAssignees {
		if _, err := tx.ExecContext(ctx, `INSERT INTO pr_assignees (pr_id, user_id) VALUES (?, ?)`, prID, uid); err != nil {
			if isForeignKeyErr(err) {
				return nil, fmt.Errorf("%w: invalid assignee user id", ErrInvalidInput)
			}
			return nil, fmt.Errorf("insert pr assignee: %w", err)
		}
	}

	if _, err := tx.ExecContext(ctx, `UPDATE repositories SET updated_at = ? WHERE id = ?`, now, repoID); err != nil {
		return nil, fmt.Errorf("touch repo on create pull request: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit create pull request: %w", err)
	}

	return s.getPullRequestByID(ctx, prID)
}

func buildPRFilterWhere(repoID int64, filter PRFilter, includeState bool) (string, []any) {
	conds := []string{"pr.repo_id = ?"}
	args := []any{repoID}

	if includeState {
		st := strings.ToLower(strings.TrimSpace(filter.State))
		if st == "open" || st == "closed" || st == "merged" {
			conds = append(conds, "pr.state = ?")
			args = append(args, st)
		}
	}

	if author := strings.TrimSpace(filter.Author); author != "" {
		conds = append(conds, "a.username = ?")
		args = append(args, author)
	}

	for _, lbl := range filter.Labels {
		lbl = strings.TrimSpace(lbl)
		if lbl == "" {
			continue
		}
		conds = append(conds, `EXISTS(
			SELECT 1 FROM pr_labels pl
			JOIN labels l ON l.id = pl.label_id
			WHERE pl.pr_id = pr.id AND l.name = ?
		)`)
		args = append(args, lbl)
	}

	for _, asn := range filter.Assignees {
		asn = strings.TrimSpace(asn)
		if asn == "" {
			continue
		}
		conds = append(conds, `EXISTS(
			SELECT 1 FROM pr_assignees pa
			JOIN users u ON u.id = pa.user_id
			WHERE pa.pr_id = pr.id AND u.username = ?
		)`)
		args = append(args, asn)
	}

	for _, term := range filter.Search {
		term = strings.TrimSpace(term)
		if term == "" {
			continue
		}
		pat := escapeLike(term)
		conds = append(conds, `(LOWER(pr.title) LIKE ? ESCAPE '\' OR LOWER(pr.body) LIKE ? ESCAPE '\')`)
		args = append(args, pat, pat)
	}

	return strings.Join(conds, " AND "), args
}

// ListPullRequests lists filtered, paginated pull requests for repoID along with
// open/merged/closed counts (under non-state filters) and total matching count.
func (s *Store) ListPullRequests(
	ctx context.Context,
	repoID int64,
	filter PRFilter,
	page, perPage int,
) ([]PullRequest, int, int, int, int, error) {
	_, perPage, offset := normalizePagination(page, perPage)

	baseWhere, baseArgs := buildPRFilterWhere(repoID, filter, false)
	var openCount, mergedCount, closedCount int
	err := s.db.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN pr.state = 'open' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN pr.state = 'merged' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN pr.state = 'closed' THEN 1 ELSE 0 END), 0)
		FROM pull_requests pr
		JOIN users a ON a.id = pr.author_id
		WHERE `+baseWhere,
		baseArgs...,
	).Scan(&openCount, &mergedCount, &closedCount)
	if err != nil {
		return nil, 0, 0, 0, 0, fmt.Errorf("count pull requests by state: %w", err)
	}

	fullWhere, fullArgs := buildPRFilterWhere(repoID, filter, true)
	var total int
	err = s.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM pull_requests pr
		JOIN users a ON a.id = pr.author_id
		WHERE `+fullWhere,
		fullArgs...,
	).Scan(&total)
	if err != nil {
		return nil, 0, 0, 0, 0, fmt.Errorf("count filtered pull requests: %w", err)
	}

	listArgs := append(append([]any{}, fullArgs...), perPage, offset)
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+prSelectCols+`
		FROM pull_requests pr
		JOIN repositories hr ON hr.id = pr.head_repo_id
		JOIN users hro ON hro.id = hr.owner_id
		JOIN users a ON a.id = pr.author_id
		LEFT JOIN users mb ON mb.id = pr.merged_by_id
		LEFT JOIN users ab ON ab.id = pr.approvals_bypassed_by_id
		WHERE `+fullWhere+`
		ORDER BY pr.created_at DESC, pr.id DESC
		LIMIT ? OFFSET ?`,
		listArgs...,
	)
	if err != nil {
		return nil, 0, 0, 0, 0, fmt.Errorf("list pull requests: %w", err)
	}
	defer rows.Close()

	pulls := []PullRequest{}
	for rows.Next() {
		pr, err := scanPullRequest(rows, false)
		if err != nil {
			return nil, 0, 0, 0, 0, fmt.Errorf("scan pull request: %w", err)
		}
		pulls = append(pulls, pr)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, 0, 0, 0, fmt.Errorf("list pull requests rows: %w", err)
	}

	if err := s.hydratePullRequests(ctx, pulls); err != nil {
		return nil, 0, 0, 0, 0, err
	}

	return pulls, openCount, mergedCount, closedCount, total, nil
}

// GetPullRequest fetches a pull request by repoID and number along with its
// conversation comments, reviews, and inline diff comments.
func (s *Store) GetPullRequest(
	ctx context.Context,
	repoID int64,
	number int,
) (*PullRequest, []PRComment, []PRReview, []PRInlineComment, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT `+prSelectCols+`
		FROM pull_requests pr
		JOIN repositories hr ON hr.id = pr.head_repo_id
		JOIN users hro ON hro.id = hr.owner_id
		JOIN users a ON a.id = pr.author_id
		LEFT JOIN users mb ON mb.id = pr.merged_by_id
		LEFT JOIN users ab ON ab.id = pr.approvals_bypassed_by_id
		WHERE pr.repo_id = ? AND pr.number = ?`,
		repoID, number,
	)
	pr, err := scanPullRequest(row, false)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("get pull request: %w", err)
	}
	slice := []PullRequest{pr}
	if err := s.hydratePullRequests(ctx, slice); err != nil {
		return nil, nil, nil, nil, err
	}
	hydrated := slice[0]

	// Comments
	cRows, err := s.db.QueryContext(ctx, `
		SELECT c.id, c.pr_id, c.author_id, c.body, c.created_at, c.updated_at,
		       u.id, u.username, u.display_name, u.role, u.is_active, u.created_at, u.avatar_key
		FROM pr_comments c
		JOIN users u ON u.id = c.author_id
		WHERE c.pr_id = ?
		ORDER BY c.created_at ASC, c.id ASC`,
		hydrated.ID,
	)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("list pr comments: %w", err)
	}
	defer cRows.Close()

	comments := []PRComment{}
	for cRows.Next() {
		var (
			c        PRComment
			isActive int
		)
		if err := cRows.Scan(
			&c.ID, &c.PRID, &c.AuthorID, &c.Body, &c.CreatedAt, &c.UpdatedAt,
			&c.Author.ID, &c.Author.Username, &c.Author.DisplayName, &c.Author.Role, &isActive, &c.Author.CreatedAt, avatarDest(&c.Author),
		); err != nil {
			return nil, nil, nil, nil, fmt.Errorf("scan pr comment: %w", err)
		}
		c.Author.IsActive = intToBool(isActive)
		comments = append(comments, c)
	}
	if err := cRows.Err(); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("list pr comments rows: %w", err)
	}

	// Reviews
	rRows, err := s.db.QueryContext(ctx, `
		SELECT rv.id, rv.pr_id, rv.author_id, rv.state, rv.body, rv.commit_sha, rv.created_at,
		       u.id, u.username, u.display_name, u.role, u.is_active, u.created_at, u.avatar_key
		FROM pr_reviews rv
		JOIN users u ON u.id = rv.author_id
		WHERE rv.pr_id = ?
		ORDER BY rv.created_at ASC, rv.id ASC`,
		hydrated.ID,
	)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("list pr reviews: %w", err)
	}
	defer rRows.Close()

	reviews := []PRReview{}
	for rRows.Next() {
		var (
			rv       PRReview
			isActive int
		)
		if err := rRows.Scan(
			&rv.ID, &rv.PRID, &rv.AuthorID, &rv.State, &rv.Body, &rv.CommitSHA, &rv.CreatedAt,
			&rv.Author.ID, &rv.Author.Username, &rv.Author.DisplayName, &rv.Author.Role, &isActive, &rv.Author.CreatedAt, avatarDest(&rv.Author),
		); err != nil {
			return nil, nil, nil, nil, fmt.Errorf("scan pr review: %w", err)
		}
		rv.Author.IsActive = intToBool(isActive)
		reviews = append(reviews, rv)
	}
	if err := rRows.Err(); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("list pr reviews rows: %w", err)
	}

	// Inline comments
	inlineComments, err := s.ListPRInlineComments(ctx, hydrated.ID)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	return &hydrated, comments, reviews, inlineComments, nil
}

// ListOpenPRsForHeadRepo returns all open pull requests whose head branch lives
// in headRepoID (including target RepoOwner/RepoName for post-push ref sync).
func (s *Store) ListOpenPRsForHeadRepo(ctx context.Context, headRepoID int64) ([]PullRequest, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+prSelectCols+`, ro.username AS repo_owner, r.name AS repo_name
		FROM pull_requests pr
		JOIN repositories r ON r.id = pr.repo_id
		JOIN users ro ON ro.id = r.owner_id
		JOIN repositories hr ON hr.id = pr.head_repo_id
		JOIN users hro ON hro.id = hr.owner_id
		JOIN users a ON a.id = pr.author_id
		LEFT JOIN users mb ON mb.id = pr.merged_by_id
		LEFT JOIN users ab ON ab.id = pr.approvals_bypassed_by_id
		WHERE pr.head_repo_id = ? AND pr.state = 'open'
		ORDER BY pr.id ASC`,
		headRepoID,
	)
	if err != nil {
		return nil, fmt.Errorf("list open prs for head repo: %w", err)
	}
	defer rows.Close()

	pulls := []PullRequest{}
	for rows.Next() {
		pr, err := scanPullRequest(rows, true)
		if err != nil {
			return nil, fmt.Errorf("scan open pr for head repo: %w", err)
		}
		pulls = append(pulls, pr)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list open prs for head repo rows: %w", err)
	}
	return pulls, nil
}

// UpdatePRSHAs updates the base_sha and head_sha of a pull request (e.g. on git push).
func (s *Store) UpdatePRSHAs(ctx context.Context, prID int64, baseSHA, headSHA string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE pull_requests SET base_sha = ?, head_sha = ?, updated_at = ? WHERE id = ?`,
		baseSHA, headSHA, nowUTC(), prID,
	)
	if err != nil {
		return fmt.Errorf("update pr shas: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update pr shas rows: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// errMergedPRState is returned when an update tries to close or reopen a
// merged PR.
var errMergedPRState = fmt.Errorf("%w: cannot change state of a merged pull request", ErrConflict)

// UpdatePullRequest updates a PR's title, body, and/or state ('open' or 'closed').
// Merged pull requests cannot change state, even when the merge lands while
// the update runs. In that case nothing is saved and ErrConflict is returned.
func (s *Store) UpdatePullRequest(
	ctx context.Context,
	repoID int64,
	number int,
	title, body, state *string,
) (*PullRequest, error) {
	var prID int64
	var currentState string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, state FROM pull_requests WHERE repo_id = ? AND number = ?`,
		repoID, number,
	).Scan(&prID, &currentState)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lookup pr for update: %w", err)
	}

	var sets []string
	var args []any
	now := nowUTC()

	if title != nil {
		t := strings.TrimSpace(*title)
		if t == "" {
			return nil, fmt.Errorf("%w: title cannot be empty", ErrInvalidInput)
		}
		sets = append(sets, "title = ?")
		args = append(args, t)
	}
	if body != nil {
		sets = append(sets, "body = ?")
		args = append(args, *body)
	}
	if state != nil {
		st := strings.TrimSpace(strings.ToLower(*state))
		if st != "open" && st != "closed" {
			return nil, fmt.Errorf("%w: pull request state must be 'open' or 'closed'", ErrInvalidInput)
		}
		if currentState == "merged" {
			return nil, errMergedPRState
		}
		sets = append(sets, "state = ?")
		args = append(args, st)
		if st == "closed" {
			// The CASE reads the old row, so closing a closed PR keeps its time.
			sets = append(sets, "closed_at = CASE WHEN state = 'closed' THEN closed_at ELSE ? END")
			args = append(args, now)
		} else {
			sets = append(sets, "closed_at = NULL")
		}
	}

	if len(sets) == 0 {
		return s.getPullRequestByID(ctx, prID)
	}

	sets = append(sets, "updated_at = ?")
	args = append(args, now, prID)

	query := `UPDATE pull_requests SET ` + strings.Join(sets, ", ") + ` WHERE id = ?`
	if state != nil {
		// A merge can commit after the state was read above. Check again here so
		// the update never overwrites 'merged'.
		query += ` AND state <> 'merged'`
	}
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("update pull request: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("update pull request rows: %w", err)
	}
	if affected == 0 {
		if state == nil {
			return nil, ErrNotFound
		}
		// The PR was either deleted or merged since it was read.
		if _, err := s.getPullRequestByID(ctx, prID); err != nil {
			return nil, err
		}
		return nil, errMergedPRState
	}
	return s.getPullRequestByID(ctx, prID)
}

// PRMergeInput holds the commit metadata and approval options for merging a
// pull request.
type PRMergeInput struct {
	HeadSHA         string
	MergeSHA        string
	Strategy        string
	BypassApprovals bool
}

// MarkPullRequestMerged transitions an open PR to 'merged' using the same
// transactional approval gate as MarkPullRequestMergedThen, without an apply
// hook. The returned string is the unmet approval reason when an owner
// bypassed required approvals, or "" otherwise.
func (s *Store) MarkPullRequestMerged(
	ctx context.Context,
	prID, mergedByID int64,
	in PRMergeInput,
) (*PullRequest, string, error) {
	return s.MarkPullRequestMergedThen(ctx, prID, mergedByID, in, nil)
}

// MarkPullRequestMergedThen transitions an open PR to 'merged' and runs apply
// inside the same transaction right before the commit. apply is where the
// caller moves the base branch in Git.
//
// Inside the transaction, the store re-checks the repository's required
// approvals against in.HeadSHA before updating the row or running apply.
// Errors are checked in order:
//   - Invalid MergeSHA or Strategy returns ErrInvalidInput.
//   - A missing PR returns ErrNotFound.
//   - A PR that is not open returns ErrConflict ("pull request is not open").
//   - Unmet required approvals return ErrConflict with the approval status
//     reason when BypassApprovals is false, or ErrForbidden when mergedByID
//     is not the repository owner.
//
// When the repository owner merges with BypassApprovals set and required
// approvals are unmet, the returned bypassReason holds the unmet approval
// reason (and approvals_bypassed_by_id is recorded when record_approval_bypass
// is enabled). Otherwise bypassReason is "".
//
// apply runs only after the update succeeds, so failed validation or approval
// checks never reach Git. If apply fails, the transaction rolls back and the
// returned error wraps apply's error. If the commit fails after apply
// succeeded, the error wraps ErrCommitFailed and the caller must undo what
// apply did. apply must not call the Store: the transaction holds the only
// database connection.
func (s *Store) MarkPullRequestMergedThen(
	ctx context.Context,
	prID, mergedByID int64,
	in PRMergeInput,
	apply func() error,
) (*PullRequest, string, error) {
	strategy := strings.TrimSpace(strings.ToLower(in.Strategy))
	mergeSHA := strings.TrimSpace(in.MergeSHA)
	if mergeSHA == "" {
		return nil, "", fmt.Errorf("%w: merge commit sha is required", ErrInvalidInput)
	}
	if strategy != "merge" && strategy != "squash" && strategy != "rebase" {
		return nil, "", fmt.Errorf("%w: merge strategy must be 'merge', 'squash', or 'rebase'", ErrInvalidInput)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, "", fmt.Errorf("begin mark pull request merged: %w", err)
	}
	defer tx.Rollback()

	var (
		repoID, prAuthorID int64
		state              string
		cfg                repoApprovalConfig
		req, allow, recBy  int
	)
	err = tx.QueryRowContext(ctx, `
		SELECT pr.repo_id, pr.author_id, pr.state,
		       r.owner_id, r.require_approvals, r.required_approval_pct, r.allow_author_review, r.record_approval_bypass
		FROM pull_requests pr
		JOIN repositories r ON r.id = pr.repo_id
		WHERE pr.id = ?`,
		prID,
	).Scan(&repoID, &prAuthorID, &state, &cfg.ownerID, &req, &cfg.pct, &allow, &recBy)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", fmt.Errorf("load pr for merge: %w", err)
	}
	if state != "open" {
		return nil, "", fmt.Errorf("%w: pull request is not open", ErrConflict)
	}
	cfg.required = intToBool(req)
	cfg.allowAuthor = intToBool(allow)
	cfg.recordBypass = intToBool(recBy)

	var (
		bypassReason string
		bypassedByID *int64
	)
	if cfg.required {
		status, err := computePRApprovalStatus(ctx, tx, repoID, prID, prAuthorID, in.HeadSHA, cfg)
		if err != nil {
			return nil, "", err
		}
		if !status.Satisfied {
			if !in.BypassApprovals {
				return nil, "", fmt.Errorf("%w: %s", ErrConflict, status.Reason)
			}
			if mergedByID != cfg.ownerID {
				return nil, "", fmt.Errorf("%w: only the repository owner can bypass required approvals", ErrForbidden)
			}
			bypassReason = status.Reason
			if cfg.recordBypass {
				bypassedByID = &mergedByID
			}
		}
	}

	now := nowUTC()
	res, err := tx.ExecContext(ctx, `
		UPDATE pull_requests
		SET state = 'merged',
		    merge_commit_sha = ?,
		    merge_strategy = ?,
		    merged_by_id = ?,
		    approvals_bypassed_by_id = ?,
		    merged_at = ?,
		    updated_at = ?
		WHERE id = ? AND state = 'open'`,
		mergeSHA, strategy, mergedByID, int64PtrArg(bypassedByID), now, now, prID,
	)
	if err != nil {
		if isForeignKeyErr(err) {
			return nil, "", fmt.Errorf("%w: invalid merged_by user id", ErrInvalidInput)
		}
		return nil, "", fmt.Errorf("mark pull request merged: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, "", fmt.Errorf("mark pull request merged rows: %w", err)
	}
	if affected == 0 {
		return nil, "", fmt.Errorf("%w: pull request is not open", ErrConflict)
	}

	if err := commitAfterApply(tx, apply); err != nil {
		return nil, "", err
	}
	pr, err := s.getPullRequestByID(ctx, prID)
	if err != nil {
		return nil, "", err
	}
	return pr, bypassReason, nil
}

// ErrCommitFailed means a transaction's commit failed after its apply hook
// succeeded. The database change did not happen, so the caller must undo the
// work apply did.
var ErrCommitFailed = errors.New("commit failed after apply")

// commitAfterApply runs apply (when not nil) and then commits tx. If apply
// fails, tx is left for the caller's deferred Rollback and the error wraps
// apply's error. If the commit fails, the error wraps ErrCommitFailed.
func commitAfterApply(tx *sql.Tx, apply func() error) error {
	if apply != nil {
		if err := apply(); err != nil {
			return fmt.Errorf("apply: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		if apply == nil {
			return fmt.Errorf("commit: %w", err)
		}
		return fmt.Errorf("%w: %v", ErrCommitFailed, err)
	}
	return nil
}

// SetPRLabels replaces all labels on prID after verifying all labelIDs belong to repoID.
func (s *Store) SetPRLabels(ctx context.Context, repoID, prID int64, labelIDs []int64) ([]Label, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin set pr labels: %w", err)
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pull_requests WHERE id = ? AND repo_id = ?)`, prID, repoID).Scan(&exists); err != nil {
		return nil, fmt.Errorf("verify pr exists: %w", err)
	}
	if exists == 0 {
		return nil, ErrNotFound
	}

	cleanLabels, err := validateRepoLabelsTx(ctx, tx, repoID, labelIDs)
	if err != nil {
		return nil, err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM pr_labels WHERE pr_id = ?`, prID); err != nil {
		return nil, fmt.Errorf("clear pr labels: %w", err)
	}
	for _, lid := range cleanLabels {
		if _, err := tx.ExecContext(ctx, `INSERT INTO pr_labels (pr_id, label_id) VALUES (?, ?)`, prID, lid); err != nil {
			return nil, fmt.Errorf("insert pr label: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE pull_requests SET updated_at = ? WHERE id = ?`, nowUTC(), prID); err != nil {
		return nil, fmt.Errorf("touch pr on set labels: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit set pr labels: %w", err)
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT l.id, l.repo_id, l.name, l.color, l.description
		FROM pr_labels pl
		JOIN labels l ON l.id = pl.label_id
		WHERE pl.pr_id = ?
		ORDER BY LOWER(l.name) ASC, l.id ASC`,
		prID,
	)
	if err != nil {
		return nil, fmt.Errorf("reload pr labels: %w", err)
	}
	defer rows.Close()

	labels := []Label{}
	for rows.Next() {
		var l Label
		if err := rows.Scan(&l.ID, &l.RepoID, &l.Name, &l.Color, &l.Description); err != nil {
			return nil, fmt.Errorf("scan pr label: %w", err)
		}
		labels = append(labels, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reload pr labels rows: %w", err)
	}
	return labels, nil
}

// prAssigneeSQL counts the PR author and anyone who commented, reviewed, or
// left an inline comment on the PR as participants.
var prAssigneeSQL = assigneeEligibilitySQL(`
	EXISTS(SELECT 1 FROM pull_requests p WHERE p.id = ? AND p.repo_id = r.id AND p.author_id = u.id)
	OR EXISTS(SELECT 1 FROM pr_comments c WHERE c.pr_id = ? AND c.author_id = u.id)
	OR EXISTS(SELECT 1 FROM pr_reviews rv WHERE rv.pr_id = ? AND rv.author_id = u.id)
	OR EXISTS(SELECT 1 FROM pr_inline_comments ic WHERE ic.pr_id = ? AND ic.author_id = u.id)`)

// eligiblePRAssignee reports whether userID may be newly assigned to prID in
// repoID: an active owner or collaborator, or the PR author or a commenter or
// reviewer while the repo is public.
func eligiblePRAssignee(ctx context.Context, q queryRower, repoID, prID, userID int64) (bool, error) {
	var ok int
	if err := q.QueryRowContext(ctx, prAssigneeSQL, repoID, userID, prID, prID, prID, prID).Scan(&ok); err != nil {
		return false, fmt.Errorf("check eligible pr assignee: %w", err)
	}
	return ok == 1, nil
}

// SetPRAssignees replaces all assignees on prID and returns public User
// records. Newly added users must be eligible (see eligiblePRAssignee), and
// the set holds at most MaxAssignees users. The second result lists users in
// the final set who were not assigned before the call, in request order, with
// email and is_active loaded so callers can notify them. It is never nil.
func (s *Store) SetPRAssignees(ctx context.Context, prID int64, userIDs []int64) ([]User, []User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("begin set pr assignees: %w", err)
	}
	defer tx.Rollback()

	var repoID int64
	err = tx.QueryRowContext(ctx, `SELECT repo_id FROM pull_requests WHERE id = ?`, prID).Scan(&repoID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, fmt.Errorf("verify pr exists: %w", err)
	}

	cleanUsers := dedupInt64(userIDs)
	existing, err := assignedUserIDs(ctx, tx, "pr_assignees", "pr_id", prID)
	if err != nil {
		return nil, nil, err
	}
	if err := checkNewAssignees(cleanUsers, existing, func(uid int64) (bool, error) {
		return eligiblePRAssignee(ctx, tx, repoID, prID, uid)
	}); err != nil {
		return nil, nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM pr_assignees WHERE pr_id = ?`, prID); err != nil {
		return nil, nil, fmt.Errorf("clear pr assignees: %w", err)
	}
	for _, uid := range cleanUsers {
		if _, err := tx.ExecContext(ctx, `INSERT INTO pr_assignees (pr_id, user_id) VALUES (?, ?)`, prID, uid); err != nil {
			if isForeignKeyErr(err) {
				return nil, nil, fmt.Errorf("%w: invalid assignee user id", ErrInvalidInput)
			}
			return nil, nil, fmt.Errorf("insert pr assignee: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE pull_requests SET updated_at = ? WHERE id = ?`, nowUTC(), prID); err != nil {
		return nil, nil, fmt.Errorf("touch pr on set assignees: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, nil, fmt.Errorf("commit set pr assignees: %w", err)
	}

	added := []User{}
	for _, uid := range cleanUsers {
		if existing[uid] {
			continue
		}
		var (
			u      User
			active int
		)
		if err := s.db.QueryRowContext(ctx, `
			SELECT id, username, email, display_name, role, is_active, created_at, avatar_key FROM users WHERE id = ?`, uid,
		).Scan(&u.ID, &u.Username, &u.Email, &u.DisplayName, &u.Role, &active, &u.CreatedAt, avatarDest(&u)); err != nil {
			return nil, nil, fmt.Errorf("load added assignee: %w", err)
		}
		u.IsActive = intToBool(active)
		added = append(added, u)
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT u.id, u.username, u.display_name, u.role, u.is_active, u.created_at, u.avatar_key
		FROM pr_assignees pa
		JOIN users u ON u.id = pa.user_id
		WHERE pa.pr_id = ?
		ORDER BY u.username ASC, u.id ASC`,
		prID,
	)
	if err != nil {
		return nil, nil, fmt.Errorf("reload pr assignees: %w", err)
	}
	defer rows.Close()

	users := []User{}
	for rows.Next() {
		var (
			u        User
			isActive int
		)
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &isActive, &u.CreatedAt, avatarDest(&u)); err != nil {
			return nil, nil, fmt.Errorf("scan pr assignee: %w", err)
		}
		u.IsActive = intToBool(isActive)
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("reload pr assignees rows: %w", err)
	}
	return users, added, nil
}

// CreatePRComment appends a conversation comment to prID.
func (s *Store) CreatePRComment(ctx context.Context, prID, authorID int64, body string) (*PRComment, error) {
	if strings.TrimSpace(body) == "" {
		return nil, fmt.Errorf("%w: comment body is required", ErrInvalidInput)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin create pr comment: %w", err)
	}
	defer tx.Rollback()

	now := nowUTC()
	res, err := tx.ExecContext(ctx, `
		INSERT INTO pr_comments (pr_id, author_id, body, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)`,
		prID, authorID, body, now, now,
	)
	if err != nil {
		if isForeignKeyErr(err) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("insert pr comment: %w", err)
	}
	commentID, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("create pr comment id: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `UPDATE pull_requests SET updated_at = ? WHERE id = ?`, now, prID); err != nil {
		return nil, fmt.Errorf("touch pr on comment: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit create pr comment: %w", err)
	}

	return s.GetPRComment(ctx, commentID)
}

// GetPRComment fetches a PR conversation comment by ID.
func (s *Store) GetPRComment(ctx context.Context, commentID int64) (*PRComment, error) {
	var (
		c        PRComment
		isActive int
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT c.id, c.pr_id, c.author_id, c.body, c.created_at, c.updated_at,
		       u.id, u.username, u.display_name, u.role, u.is_active, u.created_at, u.avatar_key
		FROM pr_comments c
		JOIN users u ON u.id = c.author_id
		WHERE c.id = ?`,
		commentID,
	).Scan(
		&c.ID, &c.PRID, &c.AuthorID, &c.Body, &c.CreatedAt, &c.UpdatedAt,
		&c.Author.ID, &c.Author.Username, &c.Author.DisplayName, &c.Author.Role, &isActive, &c.Author.CreatedAt, avatarDest(&c.Author),
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get pr comment: %w", err)
	}
	c.Author.IsActive = intToBool(isActive)
	return &c, nil
}

// UpdatePRComment updates a PR conversation comment's body.
func (s *Store) UpdatePRComment(ctx context.Context, commentID int64, body string) (*PRComment, error) {
	if strings.TrimSpace(body) == "" {
		return nil, fmt.Errorf("%w: comment body cannot be empty", ErrInvalidInput)
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE pr_comments SET body = ?, updated_at = ? WHERE id = ?`,
		body, nowUTC(), commentID,
	)
	if err != nil {
		return nil, fmt.Errorf("update pr comment: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("update pr comment rows: %w", err)
	}
	if affected == 0 {
		return nil, ErrNotFound
	}
	return s.GetPRComment(ctx, commentID)
}

// DeletePRComment deletes a PR conversation comment by ID.
func (s *Store) DeletePRComment(ctx context.Context, commentID int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM pr_comments WHERE id = ?`, commentID)
	if err != nil {
		return fmt.Errorf("delete pr comment: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete pr comment rows: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func validateInlineCommentInput(in PRInlineCommentInput) (string, string, error) {
	path := strings.TrimSpace(in.Path)
	side := strings.TrimSpace(strings.ToLower(in.Side))
	if path == "" {
		return "", "", fmt.Errorf("%w: inline comment path is required", ErrInvalidInput)
	}
	if side != "left" && side != "right" {
		return "", "", fmt.Errorf("%w: inline comment side must be 'left' or 'right'", ErrInvalidInput)
	}
	if in.Line <= 0 {
		return "", "", fmt.Errorf("%w: inline comment line must be positive", ErrInvalidInput)
	}
	if in.StartLine != nil && (*in.StartLine <= 0 || *in.StartLine > in.Line) {
		return "", "", fmt.Errorf("%w: inline comment start_line must be between 1 and line", ErrInvalidInput)
	}
	if strings.TrimSpace(in.Body) == "" {
		return "", "", fmt.Errorf("%w: inline comment body is required", ErrInvalidInput)
	}
	return path, side, nil
}

func scanPRInlineComment(sc rowScanner) (PRInlineComment, error) {
	var (
		c         PRInlineComment
		reviewID  sql.NullInt64
		startLine sql.NullInt64
		resolved  int
		replyToID sql.NullInt64
		isActive  int
	)
	if err := sc.Scan(
		&c.ID, &c.PRID, &reviewID, &c.AuthorID, &c.Path, &c.Side, &c.Line,
		&startLine, &c.CommitSHA, &c.Body, &resolved, &replyToID, &c.CreatedAt, &c.UpdatedAt,
		&c.Author.ID, &c.Author.Username, &c.Author.DisplayName, &c.Author.Role, &isActive, &c.Author.CreatedAt, avatarDest(&c.Author),
	); err != nil {
		return PRInlineComment{}, err
	}
	c.ReviewID = nullInt64Ptr(reviewID)
	c.StartLine = nullIntPtr(startLine)
	c.Resolved = intToBool(resolved)
	c.ReplyToID = nullInt64Ptr(replyToID)
	c.Author.IsActive = intToBool(isActive)
	return c, nil
}

const inlineCommentSelectCols = `
	ic.id, ic.pr_id, ic.review_id, ic.author_id, ic.path, ic.side, ic.line,
	ic.start_line, ic.commit_sha, ic.body, ic.resolved, ic.reply_to_id, ic.created_at, ic.updated_at,
	u.id, u.username, u.display_name, u.role, u.is_active, u.created_at, u.avatar_key`

// CreatePRReview transactionally inserts a PR review along with any attached inline diff comments.
func (s *Store) CreatePRReview(
	ctx context.Context,
	prID, authorID int64,
	state, body, commitSHA string,
	inlineInputs []PRInlineCommentInput,
) (*PRReview, []PRInlineComment, error) {
	state = strings.TrimSpace(strings.ToLower(state))
	if state != "approved" && state != "changes_requested" && state != "commented" {
		return nil, nil, fmt.Errorf("%w: review state must be 'approved', 'changes_requested', or 'commented'", ErrInvalidInput)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("begin create pr review: %w", err)
	}
	defer tx.Rollback()

	now := nowUTC()
	res, err := tx.ExecContext(ctx, `
		INSERT INTO pr_reviews (pr_id, author_id, state, body, commit_sha, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		prID, authorID, state, body, commitSHA, now,
	)
	if err != nil {
		if isForeignKeyErr(err) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, fmt.Errorf("insert pr review: %w", err)
	}
	reviewID, err := res.LastInsertId()
	if err != nil {
		return nil, nil, fmt.Errorf("create pr review id: %w", err)
	}

	inlineIDs := make([]int64, 0, len(inlineInputs))
	for _, in := range inlineInputs {
		path, side, err := validateInlineCommentInput(in)
		if err != nil {
			return nil, nil, err
		}
		sha := in.CommitSHA
		if sha == "" {
			sha = commitSHA
		}
		var startLineArg any
		if in.StartLine != nil {
			startLineArg = *in.StartLine
		}
		var replyToArg any
		if in.ReplyToID != nil {
			var parentPRID int64
			err := tx.QueryRowContext(ctx, `SELECT pr_id FROM pr_inline_comments WHERE id = ?`, *in.ReplyToID).Scan(&parentPRID)
			if errors.Is(err, sql.ErrNoRows) || (err == nil && parentPRID != prID) {
				return nil, nil, fmt.Errorf("%w: invalid reply_to_id", ErrInvalidInput)
			}
			if err != nil {
				return nil, nil, fmt.Errorf("verify inline reply target: %w", err)
			}
			replyToArg = *in.ReplyToID
		}

		cRes, err := tx.ExecContext(ctx, `
			INSERT INTO pr_inline_comments (
				pr_id, review_id, author_id, path, side, line, start_line,
				commit_sha, body, resolved, reply_to_id, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?)`,
			prID, reviewID, authorID, path, side, in.Line, startLineArg,
			sha, in.Body, replyToArg, now, now,
		)
		if err != nil {
			return nil, nil, fmt.Errorf("insert review inline comment: %w", err)
		}
		cid, err := cRes.LastInsertId()
		if err != nil {
			return nil, nil, fmt.Errorf("review inline comment id: %w", err)
		}
		inlineIDs = append(inlineIDs, cid)
	}

	if state == "approved" || state == "changes_requested" {
		var repoID, prAuthorID int64
		if err := tx.QueryRowContext(ctx, `SELECT repo_id, author_id FROM pull_requests WHERE id = ?`, prID).Scan(&repoID, &prAuthorID); err != nil {
			return nil, nil, fmt.Errorf("lookup pr for reviewer auto-add: %w", err)
		}
		ok, err := eligibleReviewer(ctx, tx, repoID, prAuthorID, authorID)
		if err != nil {
			return nil, nil, err
		}
		if ok {
			if _, err := tx.ExecContext(ctx, `
				INSERT OR IGNORE INTO pr_reviewers (pr_id, user_id, requested_by_id, auto_added, created_at)
				VALUES (?, ?, NULL, 1, ?)`, prID, authorID, now); err != nil {
				return nil, nil, fmt.Errorf("auto-add pr reviewer: %w", err)
			}
		}
	}

	if _, err := tx.ExecContext(ctx, `UPDATE pull_requests SET updated_at = ? WHERE id = ?`, now, prID); err != nil {
		return nil, nil, fmt.Errorf("touch pr on review: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, nil, fmt.Errorf("commit create pr review: %w", err)
	}

	var (
		rv       PRReview
		isActive int
	)
	err = s.db.QueryRowContext(ctx, `
		SELECT rv.id, rv.pr_id, rv.author_id, rv.state, rv.body, rv.commit_sha, rv.created_at,
		       u.id, u.username, u.display_name, u.role, u.is_active, u.created_at, u.avatar_key
		FROM pr_reviews rv
		JOIN users u ON u.id = rv.author_id
		WHERE rv.id = ?`,
		reviewID,
	).Scan(
		&rv.ID, &rv.PRID, &rv.AuthorID, &rv.State, &rv.Body, &rv.CommitSHA, &rv.CreatedAt,
		&rv.Author.ID, &rv.Author.Username, &rv.Author.DisplayName, &rv.Author.Role, &isActive, &rv.Author.CreatedAt, avatarDest(&rv.Author),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("load created pr review: %w", err)
	}
	rv.Author.IsActive = intToBool(isActive)

	inlineComments := []PRInlineComment{}
	if len(inlineIDs) > 0 {
		args := make([]any, len(inlineIDs))
		for i, id := range inlineIDs {
			args[i] = id
		}
		rows, err := s.db.QueryContext(ctx, `
			SELECT `+inlineCommentSelectCols+`
			FROM pr_inline_comments ic
			JOIN users u ON u.id = ic.author_id
			WHERE ic.id IN (`+sqlPlaceholders(len(inlineIDs))+`)
			ORDER BY ic.id ASC`,
			args...,
		)
		if err != nil {
			return nil, nil, fmt.Errorf("load review inline comments: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			ic, err := scanPRInlineComment(rows)
			if err != nil {
				return nil, nil, fmt.Errorf("scan review inline comment: %w", err)
			}
			inlineComments = append(inlineComments, ic)
		}
		if err := rows.Err(); err != nil {
			return nil, nil, fmt.Errorf("load review inline comments rows: %w", err)
		}
	}

	return &rv, inlineComments, nil
}

// CreatePRInlineComment creates a standalone inline diff comment or thread reply on prID.
func (s *Store) CreatePRInlineComment(
	ctx context.Context,
	prID, authorID int64,
	input PRInlineCommentInput,
) (*PRInlineComment, error) {
	path, side, err := validateInlineCommentInput(input)
	if err != nil {
		return nil, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin create pr inline comment: %w", err)
	}
	defer tx.Rollback()

	var startLineArg any
	if input.StartLine != nil {
		startLineArg = *input.StartLine
	}
	var replyToArg any
	if input.ReplyToID != nil {
		var parentPRID int64
		err := tx.QueryRowContext(ctx, `SELECT pr_id FROM pr_inline_comments WHERE id = ?`, *input.ReplyToID).Scan(&parentPRID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && parentPRID != prID) {
			return nil, fmt.Errorf("%w: invalid reply_to_id", ErrInvalidInput)
		}
		if err != nil {
			return nil, fmt.Errorf("verify inline reply target: %w", err)
		}
		replyToArg = *input.ReplyToID
	}

	now := nowUTC()
	res, err := tx.ExecContext(ctx, `
		INSERT INTO pr_inline_comments (
			pr_id, review_id, author_id, path, side, line, start_line,
			commit_sha, body, resolved, reply_to_id, created_at, updated_at
		) VALUES (?, NULL, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?)`,
		prID, authorID, path, side, input.Line, startLineArg,
		input.CommitSHA, input.Body, replyToArg, now, now,
	)
	if err != nil {
		if isForeignKeyErr(err) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("insert pr inline comment: %w", err)
	}
	commentID, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("create pr inline comment id: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `UPDATE pull_requests SET updated_at = ? WHERE id = ?`, now, prID); err != nil {
		return nil, fmt.Errorf("touch pr on inline comment: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit create pr inline comment: %w", err)
	}

	return s.GetPRInlineComment(ctx, commentID)
}

// GetPRInlineComment fetches an inline diff comment by ID.
func (s *Store) GetPRInlineComment(ctx context.Context, commentID int64) (*PRInlineComment, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT `+inlineCommentSelectCols+`
		FROM pr_inline_comments ic
		JOIN users u ON u.id = ic.author_id
		WHERE ic.id = ?`,
		commentID,
	)
	ic, err := scanPRInlineComment(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get pr inline comment: %w", err)
	}
	return &ic, nil
}

// UpdatePRInlineComment updates an inline diff comment's body and/or resolved status.
func (s *Store) UpdatePRInlineComment(ctx context.Context, commentID int64, body *string, resolved *bool) (*PRInlineComment, error) {
	var sets []string
	var args []any

	if body != nil {
		if strings.TrimSpace(*body) == "" {
			return nil, fmt.Errorf("%w: comment body cannot be empty", ErrInvalidInput)
		}
		sets = append(sets, "body = ?")
		args = append(args, *body)
	}
	if resolved != nil {
		sets = append(sets, "resolved = ?")
		args = append(args, boolToInt(*resolved))
	}

	if len(sets) == 0 {
		return s.GetPRInlineComment(ctx, commentID)
	}

	sets = append(sets, "updated_at = ?")
	args = append(args, nowUTC(), commentID)

	res, err := s.db.ExecContext(ctx, `UPDATE pr_inline_comments SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("update pr inline comment: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("update pr inline comment rows: %w", err)
	}
	if affected == 0 {
		return nil, ErrNotFound
	}
	return s.GetPRInlineComment(ctx, commentID)
}

// DeletePRInlineComment deletes an inline diff comment by ID.
func (s *Store) DeletePRInlineComment(ctx context.Context, commentID int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM pr_inline_comments WHERE id = ?`, commentID)
	if err != nil {
		return fmt.Errorf("delete pr inline comment: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete pr inline comment rows: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// ListPRInlineComments lists all inline diff comments for prID chronologically.
func (s *Store) ListPRInlineComments(ctx context.Context, prID int64) ([]PRInlineComment, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+inlineCommentSelectCols+`
		FROM pr_inline_comments ic
		JOIN users u ON u.id = ic.author_id
		WHERE ic.pr_id = ?
		ORDER BY ic.created_at ASC, ic.id ASC`,
		prID,
	)
	if err != nil {
		return nil, fmt.Errorf("list pr inline comments: %w", err)
	}
	defer rows.Close()

	comments := []PRInlineComment{}
	for rows.Next() {
		ic, err := scanPRInlineComment(rows)
		if err != nil {
			return nil, fmt.Errorf("scan pr inline comment: %w", err)
		}
		comments = append(comments, ic)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list pr inline comments rows: %w", err)
	}
	return comments, nil
}

// ListRecentUserPRs returns recent open pull requests across repositories owned by
// or collaborated on by userID, populated with RepoOwner and RepoName for the dashboard.
func (s *Store) ListRecentUserPRs(ctx context.Context, userID int64, limit int) ([]PullRequest, error) {
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT `+prSelectCols+`, ro.username AS repo_owner, r.name AS repo_name
		FROM pull_requests pr
		JOIN repositories r ON r.id = pr.repo_id
		JOIN users ro ON ro.id = r.owner_id
		JOIN repositories hr ON hr.id = pr.head_repo_id
		JOIN users hro ON hro.id = hr.owner_id
		JOIN users a ON a.id = pr.author_id
		LEFT JOIN users mb ON mb.id = pr.merged_by_id
		LEFT JOIN users ab ON ab.id = pr.approvals_bypassed_by_id
		WHERE pr.state = 'open'
		  AND (
			r.owner_id = ? OR EXISTS(
				SELECT 1 FROM repo_collaborators rc WHERE rc.repo_id = r.id AND rc.user_id = ?
			)
		  )
		ORDER BY pr.updated_at DESC, pr.id DESC
		LIMIT ?`,
		userID, userID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list recent user prs: %w", err)
	}
	defer rows.Close()

	pulls := []PullRequest{}
	for rows.Next() {
		pr, err := scanPullRequest(rows, true)
		if err != nil {
			return nil, fmt.Errorf("scan recent user pr: %w", err)
		}
		pulls = append(pulls, pr)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list recent user prs rows: %w", err)
	}

	if err := s.hydratePullRequests(ctx, pulls); err != nil {
		return nil, err
	}
	return pulls, nil
}

// PRReviewer is a user asked to review a pull request, with their current verdict.
type PRReviewer struct {
	User      User   `json:"user"`
	State     string `json:"state"` // "pending", "approved", or "changes_requested"
	AutoAdded bool   `json:"auto_added"`
	Eligible  bool   `json:"eligible"`
}

// ApprovalStatus describes whether a pull request has enough approvals to merge.
type ApprovalStatus struct {
	Required         bool   `json:"required"`
	RequiredPct      int    `json:"required_pct"`
	ReviewersCount   int    `json:"reviewers_count"`
	Approvals        int    `json:"approvals"`
	Needed           int    `json:"needed"`
	ChangesRequested int    `json:"changes_requested"`
	Satisfied        bool   `json:"satisfied"`
	Reason           string `json:"reason"`
}

// ComputeApprovalStatus counts only eligible reviewers. Needed is
// ceil(N*pct/100). Satisfied needs at least one reviewer, no changes
// requested, and enough approvals.
func ComputeApprovalStatus(required bool, pct int, reviewers []PRReviewer) ApprovalStatus {
	st := ApprovalStatus{Required: required, RequiredPct: pct}
	for _, rv := range reviewers {
		if !rv.Eligible {
			continue
		}
		st.ReviewersCount++
		switch rv.State {
		case "approved":
			st.Approvals++
		case "changes_requested":
			st.ChangesRequested++
		}
	}
	st.Needed = (st.ReviewersCount*pct + 99) / 100
	st.Satisfied = !required || (st.ReviewersCount > 0 && st.ChangesRequested == 0 && st.Approvals >= st.Needed)
	if !st.Satisfied {
		switch {
		case st.ReviewersCount == 0:
			st.Reason = "no reviewers requested"
		case st.ChangesRequested > 0:
			st.Reason = "changes requested"
		default:
			st.Reason = fmt.Sprintf("%d of %d required approvals", st.Approvals, st.Needed)
		}
	}
	return st
}

// queryRower is satisfied by *sql.DB and *sql.Tx.
type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// querier is satisfied by *sql.DB and *sql.Tx.
type querier interface {
	queryRower
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type repoApprovalConfig struct {
	ownerID      int64
	required     bool
	pct          int
	allowAuthor  bool
	recordBypass bool
}

func reviewerEligible(userID, ownerID, prAuthorID int64, isWriter, allowAuthor bool) bool {
	return (userID == ownerID || isWriter) && (userID != prAuthorID || allowAuthor)
}

// eligibleReviewer reports whether userID may review a PR by prAuthorID in
// repoID: the owner or a write collaborator, and the PR author only when the
// repo allows author review.
func eligibleReviewer(ctx context.Context, q queryRower, repoID, prAuthorID, userID int64) (bool, error) {
	var ok int
	err := q.QueryRowContext(ctx, `
		SELECT CASE WHEN (
			r.owner_id = ? OR EXISTS(
				SELECT 1 FROM repo_collaborators rc
				WHERE rc.repo_id = r.id AND rc.user_id = ? AND rc.permission = 'write'
			)
		) AND (? <> ? OR r.allow_author_review = 1) THEN 1 ELSE 0 END
		FROM repositories r WHERE r.id = ?`,
		userID, userID, userID, prAuthorID, repoID,
	).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("check eligible reviewer: %w", err)
	}
	return ok == 1, nil
}

// reviewerRuleMsg is the 400 message for a user who cannot be requested.
const reviewerRuleMsg = "user cannot be requested as a reviewer: reviewers must be active users who are the repository owner or a write collaborator, and not the pull request author"

// requestableReviewer reports whether userID may be newly requested as a
// reviewer on a PR by prAuthorID in repoID: an active owner or write
// collaborator who is not the PR author. The author is never requestable,
// even when allow_author_review is on. They can still review, and then
// eligibleReviewer decides whether their verdict counts.
func requestableReviewer(ctx context.Context, q queryRower, repoID, prAuthorID, userID int64) (bool, error) {
	var ok int
	err := q.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM users u JOIN repositories r ON r.id = ?
			WHERE u.id = ? AND u.id <> ? AND u.is_active = 1 AND (
				r.owner_id = u.id OR EXISTS(
					SELECT 1 FROM repo_collaborators rc
					WHERE rc.repo_id = r.id AND rc.user_id = u.id AND rc.permission = 'write'
				)
			)
		)`,
		repoID, userID, prAuthorID,
	).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check requestable reviewer: %w", err)
	}
	return ok == 1, nil
}

// IsEligibleReviewer reports whether userID can be a reviewer on a PR by prAuthorID.
func (s *Store) IsEligibleReviewer(ctx context.Context, repoID, prAuthorID, userID int64) (bool, error) {
	return eligibleReviewer(ctx, s.db, repoID, prAuthorID, userID)
}

// latestPRReviewVerdicts returns each reviewer's current verdict on prID
// against headSHA. Reviewers with no active verdict are omitted.
func latestPRReviewVerdicts(ctx context.Context, q querier, prID int64, headSHA string) (map[int64]string, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT author_id, state, COALESCE(commit_sha, '')
		FROM pr_reviews
		WHERE pr_id = ? AND state IN ('approved', 'changes_requested')
		ORDER BY created_at ASC, id ASC`,
		prID,
	)
	if err != nil {
		return nil, fmt.Errorf("load pr review verdicts: %w", err)
	}
	defer rows.Close()

	type review struct{ state, commitSHA string }
	latest := make(map[int64]review)
	for rows.Next() {
		var (
			authorID int64
			rv       review
		)
		if err := rows.Scan(&authorID, &rv.state, &rv.commitSHA); err != nil {
			return nil, fmt.Errorf("scan pr review verdict: %w", err)
		}
		latest[authorID] = rv
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load pr review verdicts rows: %w", err)
	}

	verdicts := make(map[int64]string, len(latest))
	for authorID, rv := range latest {
		if v := currentVerdict(rv.state, rv.commitSHA, headSHA); v != "" {
			verdicts[authorID] = v
		}
	}
	return verdicts, nil
}

// repoWriteCollaborators returns the set of user IDs with write permission on repoID.
func repoWriteCollaborators(ctx context.Context, q querier, repoID int64) (map[int64]bool, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT user_id FROM repo_collaborators
		WHERE repo_id = ? AND permission = 'write'`,
		repoID,
	)
	if err != nil {
		return nil, fmt.Errorf("load repo write collaborators: %w", err)
	}
	defer rows.Close()

	writers := make(map[int64]bool)
	for rows.Next() {
		var userID int64
		if err := rows.Scan(&userID); err != nil {
			return nil, fmt.Errorf("scan repo write collaborator: %w", err)
		}
		writers[userID] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load repo write collaborators rows: %w", err)
	}
	return writers, nil
}

// prReviewerUserIDs returns the user IDs currently listed as reviewers on prID.
func prReviewerUserIDs(ctx context.Context, q querier, prID int64) ([]int64, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT pv.user_id
		FROM pr_reviewers pv
		JOIN users u ON u.id = pv.user_id
		WHERE pv.pr_id = ?
		ORDER BY pv.user_id ASC`,
		prID,
	)
	if err != nil {
		return nil, fmt.Errorf("load pr reviewer ids: %w", err)
	}
	defer rows.Close()

	var userIDs []int64
	for rows.Next() {
		var uid int64
		if err := rows.Scan(&uid); err != nil {
			return nil, fmt.Errorf("scan pr reviewer id: %w", err)
		}
		userIDs = append(userIDs, uid)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load pr reviewer ids rows: %w", err)
	}
	return userIDs, nil
}

// computePRApprovalStatus evaluates a PR's approval status on q using sequential
// queries so it can run safely inside a single-connection SQLite transaction.
func computePRApprovalStatus(
	ctx context.Context,
	q querier,
	repoID, prID, prAuthorID int64,
	headSHA string,
	cfg repoApprovalConfig,
) (ApprovalStatus, error) {
	verdicts, err := latestPRReviewVerdicts(ctx, q, prID, headSHA)
	if err != nil {
		return ApprovalStatus{}, err
	}
	writers, err := repoWriteCollaborators(ctx, q, repoID)
	if err != nil {
		return ApprovalStatus{}, err
	}
	reviewerIDs, err := prReviewerUserIDs(ctx, q, prID)
	if err != nil {
		return ApprovalStatus{}, err
	}

	reviewers := make([]PRReviewer, 0, len(reviewerIDs))
	for _, uid := range reviewerIDs {
		state := verdicts[uid]
		if state == "" {
			state = "pending"
		}
		reviewers = append(reviewers, PRReviewer{
			State:    state,
			Eligible: reviewerEligible(uid, cfg.ownerID, prAuthorID, writers[uid], cfg.allowAuthor),
		})
	}
	return ComputeApprovalStatus(cfg.required, cfg.pct, reviewers), nil
}

// hydratePRApprovals fills Reviewers and ApprovalStatus for pulls. Eligibility
// is evaluated now, from current ownership and collaborator permissions.
func (s *Store) hydratePRApprovals(ctx context.Context, pulls []PullRequest, ids []any, ph string, verdicts map[int64]map[int64]string) error {
	indexByID := make(map[int64]int, len(pulls))
	repoIDs := []any{}
	seenRepo := map[int64]bool{}
	for i := range pulls {
		indexByID[pulls[i].ID] = i
		if !seenRepo[pulls[i].RepoID] {
			seenRepo[pulls[i].RepoID] = true
			repoIDs = append(repoIDs, pulls[i].RepoID)
		}
	}
	rph := sqlPlaceholders(len(repoIDs))

	cfgs := map[int64]repoApprovalConfig{}
	cRows, err := s.db.QueryContext(ctx, `
		SELECT id, owner_id, require_approvals, required_approval_pct, allow_author_review
		FROM repositories WHERE id IN (`+rph+`)`, repoIDs...)
	if err != nil {
		return fmt.Errorf("hydrate pr approval settings: %w", err)
	}
	defer cRows.Close()
	for cRows.Next() {
		var (
			id, req, allow int
			c              repoApprovalConfig
		)
		if err := cRows.Scan(&id, &c.ownerID, &req, &c.pct, &allow); err != nil {
			return fmt.Errorf("scan pr approval settings: %w", err)
		}
		c.required, c.allowAuthor = intToBool(req), intToBool(allow)
		cfgs[int64(id)] = c
	}
	if err := cRows.Err(); err != nil {
		return fmt.Errorf("hydrate pr approval settings rows: %w", err)
	}

	writers := map[int64]map[int64]bool{}
	wRows, err := s.db.QueryContext(ctx, `
		SELECT repo_id, user_id FROM repo_collaborators
		WHERE permission = 'write' AND repo_id IN (`+rph+`)`, repoIDs...)
	if err != nil {
		return fmt.Errorf("hydrate pr write collaborators: %w", err)
	}
	defer wRows.Close()
	for wRows.Next() {
		var repoID, userID int64
		if err := wRows.Scan(&repoID, &userID); err != nil {
			return fmt.Errorf("scan pr write collaborator: %w", err)
		}
		if writers[repoID] == nil {
			writers[repoID] = map[int64]bool{}
		}
		writers[repoID][userID] = true
	}
	if err := wRows.Err(); err != nil {
		return fmt.Errorf("hydrate pr write collaborators rows: %w", err)
	}

	rRows, err := s.db.QueryContext(ctx, `
		SELECT pv.pr_id, pv.auto_added, u.id, u.username, u.display_name, u.role, u.is_active, u.created_at, u.avatar_key
		FROM pr_reviewers pv
		JOIN users u ON u.id = pv.user_id
		WHERE pv.pr_id IN (`+ph+`)
		ORDER BY u.username ASC, u.id ASC`, ids...)
	if err != nil {
		return fmt.Errorf("hydrate pr reviewers: %w", err)
	}
	defer rRows.Close()
	for rRows.Next() {
		var (
			prID         int64
			auto, active int
			u            User
		)
		if err := rRows.Scan(&prID, &auto, &u.ID, &u.Username, &u.DisplayName, &u.Role, &active, &u.CreatedAt, avatarDest(&u)); err != nil {
			return fmt.Errorf("scan pr reviewer: %w", err)
		}
		u.IsActive = intToBool(active)
		idx, ok := indexByID[prID]
		if !ok {
			continue
		}
		pr := &pulls[idx]
		c := cfgs[pr.RepoID]
		state := verdicts[prID][u.ID]
		if state == "" {
			state = "pending"
		}
		eligible := reviewerEligible(u.ID, c.ownerID, pr.AuthorID, writers[pr.RepoID][u.ID], c.allowAuthor)
		pr.Reviewers = append(pr.Reviewers, PRReviewer{User: u, State: state, AutoAdded: intToBool(auto), Eligible: eligible})
	}
	if err := rRows.Err(); err != nil {
		return fmt.Errorf("hydrate pr reviewers rows: %w", err)
	}

	for i := range pulls {
		c := cfgs[pulls[i].RepoID]
		st := ComputeApprovalStatus(c.required, c.pct, pulls[i].Reviewers)
		pulls[i].ApprovalStatus = &st
	}
	return nil
}

// PRApprovalStatus returns a fresh approval status for prID, measured
// against its stored head_sha.
func (s *Store) PRApprovalStatus(ctx context.Context, repoID, prID int64) (*ApprovalStatus, error) {
	var (
		prAuthorID int64
		headSHA    string
		cfg        repoApprovalConfig
		req, allow int
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT pr.author_id, pr.head_sha,
		       r.owner_id, r.require_approvals, r.required_approval_pct, r.allow_author_review
		FROM pull_requests pr
		JOIN repositories r ON r.id = pr.repo_id
		WHERE pr.id = ? AND pr.repo_id = ?`,
		prID, repoID,
	).Scan(&prAuthorID, &headSHA, &cfg.ownerID, &req, &cfg.pct, &allow)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("load pr approval status: %w", err)
	}
	cfg.required = intToBool(req)
	cfg.allowAuthor = intToBool(allow)

	st, err := computePRApprovalStatus(ctx, s.db, repoID, prID, prAuthorID, headSHA, cfg)
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// PRApprovalStatusAt returns the approval status of prID as if its head
// commit were headSHA. The merge gate passes the exact commit it is about to
// merge, so only approvals of that commit count, even if the stored head_sha
// moves while the merge runs.
func (s *Store) PRApprovalStatusAt(ctx context.Context, repoID, prID int64, headSHA string) (*ApprovalStatus, error) {
	var (
		prAuthorID int64
		cfg        repoApprovalConfig
		req, allow int
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT pr.author_id,
		       r.owner_id, r.require_approvals, r.required_approval_pct, r.allow_author_review
		FROM pull_requests pr
		JOIN repositories r ON r.id = pr.repo_id
		WHERE pr.id = ? AND pr.repo_id = ?`,
		prID, repoID,
	).Scan(&prAuthorID, &cfg.ownerID, &req, &cfg.pct, &allow)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("load pr approval status: %w", err)
	}
	cfg.required = intToBool(req)
	cfg.allowAuthor = intToBool(allow)

	st, err := computePRApprovalStatus(ctx, s.db, repoID, prID, prAuthorID, headSHA, cfg)
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// SetPRReviewers replaces the requested reviewers on an open PR. Every newly
// requested user must be requestable (see requestableReviewer). Existing reviewers who stay keep
// their rows, even if they are no longer eligible. added holds only the newly
// requested users, with email, for notifications.
func (s *Store) SetPRReviewers(ctx context.Context, repoID int64, prID int64, userIDs []int64, requestedByID int64) ([]PRReviewer, []User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("begin set pr reviewers: %w", err)
	}
	defer tx.Rollback()

	var state string
	var prAuthorID int64
	err = tx.QueryRowContext(ctx, `SELECT state, author_id FROM pull_requests WHERE id = ? AND repo_id = ?`, prID, repoID).Scan(&state, &prAuthorID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, fmt.Errorf("verify pr for reviewers: %w", err)
	}
	if state != "open" {
		return nil, nil, fmt.Errorf("%w: pull request is not open", ErrConflict)
	}

	existing := map[int64]bool{}
	eRows, err := tx.QueryContext(ctx, `SELECT user_id FROM pr_reviewers WHERE pr_id = ?`, prID)
	if err != nil {
		return nil, nil, fmt.Errorf("list pr reviewers: %w", err)
	}
	for eRows.Next() {
		var uid int64
		if err := eRows.Scan(&uid); err != nil {
			eRows.Close()
			return nil, nil, fmt.Errorf("scan pr reviewer id: %w", err)
		}
		existing[uid] = true
	}
	eRows.Close()
	if err := eRows.Err(); err != nil {
		return nil, nil, fmt.Errorf("list pr reviewers rows: %w", err)
	}

	// Only new reviewers must be eligible. A reviewer who is already on the PR
	// may have lost eligibility since (collaborator removed or downgraded, or
	// author review turned off). Their row stays when kept, and the read path
	// marks them as not eligible. Checking them here would block every save
	// that keeps them, so they could never be removed through the UI.
	clean := dedupInt64(userIDs)
	for _, uid := range clean {
		if existing[uid] {
			continue
		}
		ok, err := requestableReviewer(ctx, tx, repoID, prAuthorID, uid)
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			return nil, nil, fmt.Errorf("%w: %s", ErrInvalidInput, reviewerRuleMsg)
		}
	}

	keep := map[int64]bool{}
	now := nowUTC()
	var addedIDs []int64
	for _, uid := range clean {
		keep[uid] = true
		if existing[uid] {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO pr_reviewers (pr_id, user_id, requested_by_id, auto_added, created_at)
			VALUES (?, ?, ?, 0, ?)`, prID, uid, requestedByID, now); err != nil {
			if isForeignKeyErr(err) {
				return nil, nil, fmt.Errorf("%w: %s", ErrInvalidInput, reviewerRuleMsg)
			}
			return nil, nil, fmt.Errorf("insert pr reviewer: %w", err)
		}
		addedIDs = append(addedIDs, uid)
	}
	for uid := range existing {
		if keep[uid] {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM pr_reviewers WHERE pr_id = ? AND user_id = ?`, prID, uid); err != nil {
			return nil, nil, fmt.Errorf("delete pr reviewer: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE pull_requests SET updated_at = ? WHERE id = ?`, now, prID); err != nil {
		return nil, nil, fmt.Errorf("touch pr on set reviewers: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, fmt.Errorf("commit set pr reviewers: %w", err)
	}

	added := []User{}
	for _, uid := range addedIDs {
		var (
			u      User
			active int
		)
		if err := s.db.QueryRowContext(ctx, `
			SELECT id, username, email, display_name, role, is_active, created_at, avatar_key FROM users WHERE id = ?`, uid,
		).Scan(&u.ID, &u.Username, &u.Email, &u.DisplayName, &u.Role, &active, &u.CreatedAt, avatarDest(&u)); err != nil {
			return nil, nil, fmt.Errorf("load added reviewer: %w", err)
		}
		u.IsActive = intToBool(active)
		added = append(added, u)
	}

	pr, err := s.getPullRequestByID(ctx, prID)
	if err != nil {
		return nil, nil, err
	}
	return pr.Reviewers, added, nil
}

// int64PtrArg turns an optional ID into a SQL argument (NULL when nil).
func int64PtrArg(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}
