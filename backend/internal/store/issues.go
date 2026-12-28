package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Label represents a repository-scoped issue/PR label.
type Label struct {
	ID          int64  `json:"id"`
	RepoID      int64  `json:"repo_id"`
	Name        string `json:"name"`
	Color       string `json:"color"`
	Description string `json:"description"`
}

// Issue represents a repository issue hydrated with author, labels, assignees, and counts.
type Issue struct {
	ID            int64   `json:"id"`
	RepoID        int64   `json:"repo_id"`
	Number        int     `json:"number"`
	AuthorID      int64   `json:"-"`
	Author        User    `json:"author"`
	Title         string  `json:"title"`
	Body          string  `json:"body"`
	State         string  `json:"state"`
	Labels        []Label `json:"labels"`
	Assignees     []User  `json:"assignees"`
	CommentsCount int     `json:"comments_count"`
	ClosedByID    *int64  `json:"-"`
	ClosedBy      *User   `json:"closed_by"`
	ClosedAt      *string `json:"closed_at"`
	CreatedAt     string  `json:"created_at"`
	UpdatedAt     string  `json:"updated_at"`
	RepoOwner     string  `json:"repo_owner,omitempty"`
	RepoName      string  `json:"repo_name,omitempty"`
}

// IssueComment represents a comment on an issue.
type IssueComment struct {
	ID        int64  `json:"id"`
	IssueID   int64  `json:"issue_id"`
	AuthorID  int64  `json:"-"`
	Author    User   `json:"author"`
	Body      string `json:"body"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// IssueFilter specifies filters for listing repository issues.
type IssueFilter struct {
	State     string   // "", "all", "open", "closed"
	Labels    []string // all specified labels must match (case-insensitive)
	Assignees []string // all specified assignees must match (case-insensitive)
	Author    string   // author username (case-insensitive)
	Search    []string // free-text terms matching title or body (case-insensitive)
}

func normalizeHexColor(color string) (string, error) {
	c := strings.TrimPrefix(strings.TrimSpace(strings.ToLower(color)), "#")
	if len(c) != 6 {
		return "", fmt.Errorf("%w: color must be a 6-digit hex value", ErrInvalidInput)
	}
	for i := 0; i < 6; i++ {
		ch := c[i]
		isHex := (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')
		if !isHex {
			return "", fmt.Errorf("%w: color must be a 6-digit hex value", ErrInvalidInput)
		}
	}
	return c, nil
}

// ListLabels lists all labels for repoID ordered alphabetically.
func (s *Store) ListLabels(ctx context.Context, repoID int64) ([]Label, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, repo_id, name, color, description
		FROM labels
		WHERE repo_id = ?
		ORDER BY LOWER(name) ASC, id ASC`,
		repoID,
	)
	if err != nil {
		return nil, fmt.Errorf("list labels: %w", err)
	}
	defer rows.Close()

	labels := []Label{}
	for rows.Next() {
		var l Label
		if err := rows.Scan(&l.ID, &l.RepoID, &l.Name, &l.Color, &l.Description); err != nil {
			return nil, fmt.Errorf("scan label: %w", err)
		}
		labels = append(labels, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list labels rows: %w", err)
	}
	return labels, nil
}

// GetLabelByID fetches a single label scoped to repoID.
func (s *Store) GetLabelByID(ctx context.Context, repoID, labelID int64) (*Label, error) {
	var l Label
	err := s.db.QueryRowContext(ctx, `
		SELECT id, repo_id, name, color, description
		FROM labels
		WHERE id = ? AND repo_id = ?`,
		labelID, repoID,
	).Scan(&l.ID, &l.RepoID, &l.Name, &l.Color, &l.Description)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get label by id: %w", err)
	}
	return &l, nil
}

// CreateLabel creates a new label in repoID.
func (s *Store) CreateLabel(ctx context.Context, repoID int64, name, color, description string) (*Label, error) {
	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)
	if name == "" {
		return nil, fmt.Errorf("%w: label name is required", ErrInvalidInput)
	}
	normColor, err := normalizeHexColor(color)
	if err != nil {
		return nil, err
	}

	res, err := s.db.ExecContext(ctx, `
		INSERT INTO labels (repo_id, name, color, description)
		VALUES (?, ?, ?, ?)`,
		repoID, name, normColor, description,
	)
	if err != nil {
		if isUniqueConstraintErr(err) {
			return nil, fmt.Errorf("%w: label already exists", ErrConflict)
		}
		if isForeignKeyErr(err) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("create label: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("create label id: %w", err)
	}
	return &Label{
		ID:          id,
		RepoID:      repoID,
		Name:        name,
		Color:       normColor,
		Description: description,
	}, nil
}

// UpdateLabel updates a label scoped to repoID.
func (s *Store) UpdateLabel(ctx context.Context, repoID, labelID int64, name, color, description *string) (*Label, error) {
	var sets []string
	var args []any

	if name != nil {
		n := strings.TrimSpace(*name)
		if n == "" {
			return nil, fmt.Errorf("%w: label name cannot be empty", ErrInvalidInput)
		}
		sets = append(sets, "name = ?")
		args = append(args, n)
	}
	if color != nil {
		c, err := normalizeHexColor(*color)
		if err != nil {
			return nil, err
		}
		sets = append(sets, "color = ?")
		args = append(args, c)
	}
	if description != nil {
		sets = append(sets, "description = ?")
		args = append(args, strings.TrimSpace(*description))
	}

	if len(sets) == 0 {
		return s.GetLabelByID(ctx, repoID, labelID)
	}

	args = append(args, labelID, repoID)
	res, err := s.db.ExecContext(ctx, `UPDATE labels SET `+strings.Join(sets, ", ")+` WHERE id = ? AND repo_id = ?`, args...)
	if err != nil {
		if isUniqueConstraintErr(err) {
			return nil, fmt.Errorf("%w: label name already exists", ErrConflict)
		}
		return nil, fmt.Errorf("update label: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("update label rows: %w", err)
	}
	if affected == 0 {
		return nil, ErrNotFound
	}
	return s.GetLabelByID(ctx, repoID, labelID)
}

// DeleteLabel deletes a label scoped to repoID.
func (s *Store) DeleteLabel(ctx context.Context, repoID, labelID int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM labels WHERE id = ? AND repo_id = ?`, labelID, repoID)
	if err != nil {
		return fmt.Errorf("delete label: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete label rows: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// NextItemNumber atomically increments repositories.next_item_number inside tx
// and returns the newly allocated issue/PR number for repoID.
func (s *Store) NextItemNumber(ctx context.Context, tx *sql.Tx, repoID int64) (int, error) {
	var allocated int
	err := tx.QueryRowContext(ctx, `
		UPDATE repositories
		SET next_item_number = next_item_number + 1
		WHERE id = ?
		RETURNING next_item_number - 1`,
		repoID,
	).Scan(&allocated)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("next item number: %w", err)
	}
	return allocated, nil
}

func validateRepoLabelsTx(ctx context.Context, tx *sql.Tx, repoID int64, labelIDs []int64) ([]int64, error) {
	unique := dedupInt64(labelIDs)
	if len(unique) == 0 {
		return nil, nil
	}
	args := make([]any, 0, len(unique)+1)
	args = append(args, repoID)
	for _, id := range unique {
		args = append(args, id)
	}
	var count int
	err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM labels WHERE repo_id = ? AND id IN (`+sqlPlaceholders(len(unique))+`)`,
		args...,
	).Scan(&count)
	if err != nil {
		return nil, fmt.Errorf("validate repo labels: %w", err)
	}
	if count != len(unique) {
		return nil, fmt.Errorf("%w: one or more labels do not belong to this repository", ErrInvalidInput)
	}
	return unique, nil
}

// CreateIssue creates a new issue in repoID using the shared issue/PR sequence,
// validating that all labelIDs belong to repoID and that every assignee is
// eligible (see eligibleIssueAssignee). The caller checks that the author may
// set assignees at all.
func (s *Store) CreateIssue(
	ctx context.Context,
	repoID, authorID int64,
	title, body string,
	labelIDs, assigneeIDs []int64,
) (*Issue, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, fmt.Errorf("%w: title is required", ErrInvalidInput)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin create issue: %w", err)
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
		INSERT INTO issues (repo_id, number, author_id, title, body, state, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 'open', ?, ?)`,
		repoID, number, authorID, title, body, now, now,
	)
	if err != nil {
		if isForeignKeyErr(err) {
			return nil, fmt.Errorf("%w: invalid author or repository", ErrInvalidInput)
		}
		return nil, fmt.Errorf("insert issue: %w", err)
	}
	issueID, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("create issue id: %w", err)
	}

	for _, lid := range cleanLabels {
		if _, err := tx.ExecContext(ctx, `INSERT INTO issue_labels (issue_id, label_id) VALUES (?, ?)`, issueID, lid); err != nil {
			return nil, fmt.Errorf("insert issue label: %w", err)
		}
	}
	// The issue row exists now, so the author counts as a participant.
	if err := checkNewAssignees(cleanAssignees, nil, func(uid int64) (bool, error) {
		return eligibleIssueAssignee(ctx, tx, repoID, issueID, uid)
	}); err != nil {
		return nil, err
	}
	for _, uid := range cleanAssignees {
		if _, err := tx.ExecContext(ctx, `INSERT INTO issue_assignees (issue_id, user_id) VALUES (?, ?)`, issueID, uid); err != nil {
			if isForeignKeyErr(err) {
				return nil, fmt.Errorf("%w: invalid assignee user id", ErrInvalidInput)
			}
			return nil, fmt.Errorf("insert issue assignee: %w", err)
		}
	}

	if _, err := tx.ExecContext(ctx, `UPDATE repositories SET updated_at = ? WHERE id = ?`, now, repoID); err != nil {
		return nil, fmt.Errorf("touch repo on create issue: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit create issue: %w", err)
	}

	return s.getIssueByID(ctx, issueID)
}

func buildIssueFilterWhere(repoID int64, filter IssueFilter, includeState bool) (string, []any) {
	conds := []string{"i.repo_id = ?"}
	args := []any{repoID}

	if includeState {
		st := strings.ToLower(strings.TrimSpace(filter.State))
		if st == "open" || st == "closed" {
			conds = append(conds, "i.state = ?")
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
			SELECT 1 FROM issue_labels il
			JOIN labels l ON l.id = il.label_id
			WHERE il.issue_id = i.id AND l.name = ?
		)`)
		args = append(args, lbl)
	}

	for _, asn := range filter.Assignees {
		asn = strings.TrimSpace(asn)
		if asn == "" {
			continue
		}
		conds = append(conds, `EXISTS(
			SELECT 1 FROM issue_assignees ia
			JOIN users u ON u.id = ia.user_id
			WHERE ia.issue_id = i.id AND u.username = ?
		)`)
		args = append(args, asn)
	}

	for _, term := range filter.Search {
		term = strings.TrimSpace(term)
		if term == "" {
			continue
		}
		pat := escapeLike(term)
		conds = append(conds, `(LOWER(i.title) LIKE ? ESCAPE '\' OR LOWER(i.body) LIKE ? ESCAPE '\')`)
		args = append(args, pat, pat)
	}

	return strings.Join(conds, " AND "), args
}

const issueSelectCols = `
	i.id, i.repo_id, i.number, i.author_id, i.title, i.body, i.state,
	i.closed_by_id, i.closed_at, i.created_at, i.updated_at,
	a.id, a.username, a.display_name, a.role, a.is_active, a.created_at, a.avatar_key,
	cb.id, cb.username, cb.display_name, cb.role, cb.is_active, cb.created_at, cb.avatar_key,
	(SELECT COUNT(*) FROM issue_comments ic WHERE ic.issue_id = i.id) AS comments_count`

func scanIssue(sc rowScanner, withRepoNames bool) (Issue, error) {
	var (
		iss           Issue
		closedByID    sql.NullInt64
		closedAt      sql.NullString
		authorActive  int
		cbID          sql.NullInt64
		cbUsername    sql.NullString
		cbDisplayName sql.NullString
		cbRole        sql.NullString
		cbActive      sql.NullInt64
		cbCreatedAt   sql.NullString
		cbAvatar      sql.NullString
	)
	dest := []any{
		&iss.ID, &iss.RepoID, &iss.Number, &iss.AuthorID, &iss.Title, &iss.Body, &iss.State,
		&closedByID, &closedAt, &iss.CreatedAt, &iss.UpdatedAt,
		&iss.Author.ID, &iss.Author.Username, &iss.Author.DisplayName, &iss.Author.Role, &authorActive, &iss.Author.CreatedAt, avatarDest(&iss.Author),
		&cbID, &cbUsername, &cbDisplayName, &cbRole, &cbActive, &cbCreatedAt, &cbAvatar,
		&iss.CommentsCount,
	}
	if withRepoNames {
		dest = append(dest, &iss.RepoOwner, &iss.RepoName)
	}
	if err := sc.Scan(dest...); err != nil {
		return Issue{}, err
	}
	iss.Author.IsActive = intToBool(authorActive)
	iss.ClosedByID = nullInt64Ptr(closedByID)
	iss.ClosedAt = nullStringPtr(closedAt)
	if cbID.Valid {
		iss.ClosedBy = &User{
			ID:          cbID.Int64,
			Username:    cbUsername.String,
			DisplayName: cbDisplayName.String,
			Role:        cbRole.String,
			IsActive:    cbActive.Int64 != 0,
			CreatedAt:   cbCreatedAt.String,
		}
		iss.ClosedBy.setAvatar(cbAvatar)
	}
	iss.Labels = []Label{}
	iss.Assignees = []User{}
	return iss, nil
}

func (s *Store) hydrateIssues(ctx context.Context, issues []Issue) error {
	if len(issues) == 0 {
		return nil
	}
	ids := make([]any, len(issues))
	indexByID := make(map[int64]int, len(issues))
	for i := range issues {
		ids[i] = issues[i].ID
		indexByID[issues[i].ID] = i
		issues[i].Labels = []Label{}
		issues[i].Assignees = []User{}
	}
	ph := sqlPlaceholders(len(issues))

	// Hydrate labels
	lRows, err := s.db.QueryContext(ctx, `
		SELECT il.issue_id, l.id, l.repo_id, l.name, l.color, l.description
		FROM issue_labels il
		JOIN labels l ON l.id = il.label_id
		WHERE il.issue_id IN (`+ph+`)
		ORDER BY LOWER(l.name) ASC, l.id ASC`,
		ids...,
	)
	if err != nil {
		return fmt.Errorf("hydrate issue labels: %w", err)
	}
	defer lRows.Close()
	for lRows.Next() {
		var issueID int64
		var l Label
		if err := lRows.Scan(&issueID, &l.ID, &l.RepoID, &l.Name, &l.Color, &l.Description); err != nil {
			return fmt.Errorf("scan issue label: %w", err)
		}
		if idx, ok := indexByID[issueID]; ok {
			issues[idx].Labels = append(issues[idx].Labels, l)
		}
	}
	if err := lRows.Err(); err != nil {
		return fmt.Errorf("hydrate issue labels rows: %w", err)
	}

	// Hydrate assignees (strictly public Users)
	aRows, err := s.db.QueryContext(ctx, `
		SELECT ia.issue_id, u.id, u.username, u.display_name, u.role, u.is_active, u.created_at, u.avatar_key
		FROM issue_assignees ia
		JOIN users u ON u.id = ia.user_id
		WHERE ia.issue_id IN (`+ph+`)
		ORDER BY u.username ASC, u.id ASC`,
		ids...,
	)
	if err != nil {
		return fmt.Errorf("hydrate issue assignees: %w", err)
	}
	defer aRows.Close()
	for aRows.Next() {
		var (
			issueID  int64
			u        User
			isActive int
		)
		if err := aRows.Scan(&issueID, &u.ID, &u.Username, &u.DisplayName, &u.Role, &isActive, &u.CreatedAt, avatarDest(&u)); err != nil {
			return fmt.Errorf("scan issue assignee: %w", err)
		}
		u.IsActive = intToBool(isActive)
		if idx, ok := indexByID[issueID]; ok {
			issues[idx].Assignees = append(issues[idx].Assignees, u)
		}
	}
	if err := aRows.Err(); err != nil {
		return fmt.Errorf("hydrate issue assignees rows: %w", err)
	}
	return nil
}

func (s *Store) getIssueByID(ctx context.Context, issueID int64) (*Issue, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT `+issueSelectCols+`
		FROM issues i
		JOIN users a ON a.id = i.author_id
		LEFT JOIN users cb ON cb.id = i.closed_by_id
		WHERE i.id = ?`,
		issueID,
	)
	iss, err := scanIssue(row, false)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get issue by id: %w", err)
	}
	slice := []Issue{iss}
	if err := s.hydrateIssues(ctx, slice); err != nil {
		return nil, err
	}
	return &slice[0], nil
}

// ListIssues returns filtered, paginated issues for repoID along with open/closed counts
// (under the non-state filters) and total matching count.
func (s *Store) ListIssues(
	ctx context.Context,
	repoID int64,
	filter IssueFilter,
	page, perPage int,
) ([]Issue, int, int, int, error) {
	_, perPage, offset := normalizePagination(page, perPage)

	// Open & closed counts under non-state filters
	baseWhere, baseArgs := buildIssueFilterWhere(repoID, filter, false)
	var openCount, closedCount int
	err := s.db.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN i.state = 'open' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN i.state = 'closed' THEN 1 ELSE 0 END), 0)
		FROM issues i
		JOIN users a ON a.id = i.author_id
		WHERE `+baseWhere,
		baseArgs...,
	).Scan(&openCount, &closedCount)
	if err != nil {
		return nil, 0, 0, 0, fmt.Errorf("count issues by state: %w", err)
	}

	// Total matching all filters (including state)
	fullWhere, fullArgs := buildIssueFilterWhere(repoID, filter, true)
	var total int
	err = s.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM issues i
		JOIN users a ON a.id = i.author_id
		WHERE `+fullWhere,
		fullArgs...,
	).Scan(&total)
	if err != nil {
		return nil, 0, 0, 0, fmt.Errorf("count filtered issues: %w", err)
	}

	listArgs := append(append([]any{}, fullArgs...), perPage, offset)
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+issueSelectCols+`
		FROM issues i
		JOIN users a ON a.id = i.author_id
		LEFT JOIN users cb ON cb.id = i.closed_by_id
		WHERE `+fullWhere+`
		ORDER BY i.created_at DESC, i.id DESC
		LIMIT ? OFFSET ?`,
		listArgs...,
	)
	if err != nil {
		return nil, 0, 0, 0, fmt.Errorf("list issues: %w", err)
	}
	defer rows.Close()

	issues := []Issue{}
	for rows.Next() {
		iss, err := scanIssue(rows, false)
		if err != nil {
			return nil, 0, 0, 0, fmt.Errorf("scan issue: %w", err)
		}
		issues = append(issues, iss)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, 0, 0, fmt.Errorf("list issues rows: %w", err)
	}

	if err := s.hydrateIssues(ctx, issues); err != nil {
		return nil, 0, 0, 0, err
	}

	return issues, openCount, closedCount, total, nil
}

// GetIssue fetches an issue by repoID and number along with its chronological comments.
func (s *Store) GetIssue(ctx context.Context, repoID int64, number int) (*Issue, []IssueComment, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT `+issueSelectCols+`
		FROM issues i
		JOIN users a ON a.id = i.author_id
		LEFT JOIN users cb ON cb.id = i.closed_by_id
		WHERE i.repo_id = ? AND i.number = ?`,
		repoID, number,
	)
	iss, err := scanIssue(row, false)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, fmt.Errorf("get issue: %w", err)
	}
	slice := []Issue{iss}
	if err := s.hydrateIssues(ctx, slice); err != nil {
		return nil, nil, err
	}
	hydrated := slice[0]

	cRows, err := s.db.QueryContext(ctx, `
		SELECT c.id, c.issue_id, c.author_id, c.body, c.created_at, c.updated_at,
		       u.id, u.username, u.display_name, u.role, u.is_active, u.created_at, u.avatar_key
		FROM issue_comments c
		JOIN users u ON u.id = c.author_id
		WHERE c.issue_id = ?
		ORDER BY c.created_at ASC, c.id ASC`,
		hydrated.ID,
	)
	if err != nil {
		return nil, nil, fmt.Errorf("list issue comments: %w", err)
	}
	defer cRows.Close()

	comments := []IssueComment{}
	for cRows.Next() {
		var (
			c        IssueComment
			isActive int
		)
		if err := cRows.Scan(
			&c.ID, &c.IssueID, &c.AuthorID, &c.Body, &c.CreatedAt, &c.UpdatedAt,
			&c.Author.ID, &c.Author.Username, &c.Author.DisplayName, &c.Author.Role, &isActive, &c.Author.CreatedAt, avatarDest(&c.Author),
		); err != nil {
			return nil, nil, fmt.Errorf("scan issue comment: %w", err)
		}
		c.Author.IsActive = intToBool(isActive)
		comments = append(comments, c)
	}
	if err := cRows.Err(); err != nil {
		return nil, nil, fmt.Errorf("list issue comments rows: %w", err)
	}

	return &hydrated, comments, nil
}

// UpdateIssue updates an issue's title, body, and/or state ('open' or 'closed').
func (s *Store) UpdateIssue(
	ctx context.Context,
	repoID int64,
	number int,
	title, body, state *string,
	actorID int64,
) (*Issue, error) {
	var issueID int64
	var currentState string
	err := s.db.QueryRowContext(ctx, `SELECT id, state FROM issues WHERE repo_id = ? AND number = ?`, repoID, number).Scan(&issueID, &currentState)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lookup issue for update: %w", err)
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
			return nil, fmt.Errorf("%w: issue state must be 'open' or 'closed'", ErrInvalidInput)
		}
		sets = append(sets, "state = ?")
		args = append(args, st)
		if st == "closed" && currentState != "closed" {
			sets = append(sets, "closed_by_id = ?", "closed_at = ?")
			args = append(args, actorID, now)
		} else if st == "open" {
			sets = append(sets, "closed_by_id = NULL", "closed_at = NULL")
		}
	}

	if len(sets) == 0 {
		return s.getIssueByID(ctx, issueID)
	}

	sets = append(sets, "updated_at = ?")
	args = append(args, now, issueID)

	if _, err := s.db.ExecContext(ctx, `UPDATE issues SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...); err != nil {
		return nil, fmt.Errorf("update issue: %w", err)
	}
	return s.getIssueByID(ctx, issueID)
}

// SetIssueLabels replaces all labels on issueID after verifying all labelIDs belong to repoID.
func (s *Store) SetIssueLabels(ctx context.Context, repoID, issueID int64, labelIDs []int64) ([]Label, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin set issue labels: %w", err)
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM issues WHERE id = ? AND repo_id = ?)`, issueID, repoID).Scan(&exists); err != nil {
		return nil, fmt.Errorf("verify issue exists: %w", err)
	}
	if exists == 0 {
		return nil, ErrNotFound
	}

	cleanLabels, err := validateRepoLabelsTx(ctx, tx, repoID, labelIDs)
	if err != nil {
		return nil, err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM issue_labels WHERE issue_id = ?`, issueID); err != nil {
		return nil, fmt.Errorf("clear issue labels: %w", err)
	}
	for _, lid := range cleanLabels {
		if _, err := tx.ExecContext(ctx, `INSERT INTO issue_labels (issue_id, label_id) VALUES (?, ?)`, issueID, lid); err != nil {
			return nil, fmt.Errorf("insert issue label: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE issues SET updated_at = ? WHERE id = ?`, nowUTC(), issueID); err != nil {
		return nil, fmt.Errorf("touch issue on set labels: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit set issue labels: %w", err)
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT l.id, l.repo_id, l.name, l.color, l.description
		FROM issue_labels il
		JOIN labels l ON l.id = il.label_id
		WHERE il.issue_id = ?
		ORDER BY LOWER(l.name) ASC, l.id ASC`,
		issueID,
	)
	if err != nil {
		return nil, fmt.Errorf("reload issue labels: %w", err)
	}
	defer rows.Close()

	labels := []Label{}
	for rows.Next() {
		var l Label
		if err := rows.Scan(&l.ID, &l.RepoID, &l.Name, &l.Color, &l.Description); err != nil {
			return nil, fmt.Errorf("scan issue label: %w", err)
		}
		labels = append(labels, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reload issue labels rows: %w", err)
	}
	return labels, nil
}

// MaxAssignees is the most users one issue or pull request can have assigned.
const MaxAssignees = 10

// Error texts for the assignee rules. The API returns them as 400 messages.
const (
	assigneeRuleMsg = "user cannot be assigned: assignees must be active users who are the repository owner, a collaborator, the author, or a commenter"
	assigneeCapMsg  = "at most 10 assignees are allowed"
)

// assigneeEligibilitySQL returns a query that reports whether an active user
// may be assigned in a repo. Arguments: repo ID, user ID, then the arguments
// of participant. Eligible users are the repo owner, any collaborator, and,
// only while the repo is public, a participant (participant is an SQL
// condition on u.id). On a private repo only the owner and collaborators can
// read it, so only they are eligible there.
func assigneeEligibilitySQL(participant string) string {
	return `
		SELECT EXISTS(
			SELECT 1 FROM users u JOIN repositories r ON r.id = ?
			WHERE u.id = ? AND u.is_active = 1 AND (
				r.owner_id = u.id
				OR EXISTS(SELECT 1 FROM repo_collaborators rc WHERE rc.repo_id = r.id AND rc.user_id = u.id)
				OR (r.is_private = 0 AND (` + participant + `))
			)
		)`
}

// issueAssigneeSQL counts the issue author and its commenters as participants.
var issueAssigneeSQL = assigneeEligibilitySQL(`
	EXISTS(SELECT 1 FROM issues i WHERE i.id = ? AND i.repo_id = r.id AND i.author_id = u.id)
	OR EXISTS(SELECT 1 FROM issue_comments c WHERE c.issue_id = ? AND c.author_id = u.id)`)

// eligibleIssueAssignee reports whether userID may be newly assigned to
// issueID in repoID: an active owner or collaborator, or the issue author or
// a commenter while the repo is public.
func eligibleIssueAssignee(ctx context.Context, q queryRower, repoID, issueID, userID int64) (bool, error) {
	var ok int
	if err := q.QueryRowContext(ctx, issueAssigneeSQL, repoID, userID, issueID, issueID).Scan(&ok); err != nil {
		return false, fmt.Errorf("check eligible issue assignee: %w", err)
	}
	return ok == 1, nil
}

// checkNewAssignees enforces the assignee rules on the final set clean. It
// allows at most MaxAssignees users, and every user not already in existing
// must pass eligible. Users already assigned are not checked again, so one
// who lost eligibility can stay and can always be removed.
func checkNewAssignees(clean []int64, existing map[int64]bool, eligible func(userID int64) (bool, error)) error {
	if len(clean) > MaxAssignees {
		return fmt.Errorf("%w: %s", ErrInvalidInput, assigneeCapMsg)
	}
	for _, uid := range clean {
		if existing[uid] {
			continue
		}
		ok, err := eligible(uid)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: %s", ErrInvalidInput, assigneeRuleMsg)
		}
	}
	return nil
}

// assignedUserIDs returns the user IDs in the assignee table (issue_assignees
// or pr_assignees) for one item. table and column are constants from callers.
func assignedUserIDs(ctx context.Context, tx *sql.Tx, table, column string, itemID int64) (map[int64]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT user_id FROM `+table+` WHERE `+column+` = ?`, itemID)
	if err != nil {
		return nil, fmt.Errorf("list current assignees: %w", err)
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var uid int64
		if err := rows.Scan(&uid); err != nil {
			return nil, fmt.Errorf("scan current assignee: %w", err)
		}
		out[uid] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list current assignees rows: %w", err)
	}
	return out, nil
}

// SetIssueAssignees replaces all assignees on issueID and returns public User
// records. Newly added users must be eligible (see eligibleIssueAssignee), and
// the set holds at most MaxAssignees users. The second result lists users in
// the final set who were not assigned before the call, in request order, with
// email and is_active loaded so callers can notify them. It is never nil.
func (s *Store) SetIssueAssignees(ctx context.Context, issueID int64, userIDs []int64) ([]User, []User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("begin set issue assignees: %w", err)
	}
	defer tx.Rollback()

	var repoID int64
	err = tx.QueryRowContext(ctx, `SELECT repo_id FROM issues WHERE id = ?`, issueID).Scan(&repoID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, fmt.Errorf("verify issue exists: %w", err)
	}

	cleanUsers := dedupInt64(userIDs)
	existing, err := assignedUserIDs(ctx, tx, "issue_assignees", "issue_id", issueID)
	if err != nil {
		return nil, nil, err
	}
	if err := checkNewAssignees(cleanUsers, existing, func(uid int64) (bool, error) {
		return eligibleIssueAssignee(ctx, tx, repoID, issueID, uid)
	}); err != nil {
		return nil, nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM issue_assignees WHERE issue_id = ?`, issueID); err != nil {
		return nil, nil, fmt.Errorf("clear issue assignees: %w", err)
	}
	for _, uid := range cleanUsers {
		if _, err := tx.ExecContext(ctx, `INSERT INTO issue_assignees (issue_id, user_id) VALUES (?, ?)`, issueID, uid); err != nil {
			if isForeignKeyErr(err) {
				return nil, nil, fmt.Errorf("%w: invalid assignee user id", ErrInvalidInput)
			}
			return nil, nil, fmt.Errorf("insert issue assignee: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE issues SET updated_at = ? WHERE id = ?`, nowUTC(), issueID); err != nil {
		return nil, nil, fmt.Errorf("touch issue on set assignees: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, nil, fmt.Errorf("commit set issue assignees: %w", err)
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
		FROM issue_assignees ia
		JOIN users u ON u.id = ia.user_id
		WHERE ia.issue_id = ?
		ORDER BY u.username ASC, u.id ASC`,
		issueID,
	)
	if err != nil {
		return nil, nil, fmt.Errorf("reload issue assignees: %w", err)
	}
	defer rows.Close()

	users := []User{}
	for rows.Next() {
		var (
			u        User
			isActive int
		)
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &isActive, &u.CreatedAt, avatarDest(&u)); err != nil {
			return nil, nil, fmt.Errorf("scan issue assignee: %w", err)
		}
		u.IsActive = intToBool(isActive)
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("reload issue assignees rows: %w", err)
	}
	return users, added, nil
}

// CreateIssueComment appends a comment to issueID and updates issue.updated_at.
func (s *Store) CreateIssueComment(ctx context.Context, issueID, authorID int64, body string) (*IssueComment, error) {
	if strings.TrimSpace(body) == "" {
		return nil, fmt.Errorf("%w: comment body is required", ErrInvalidInput)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin create issue comment: %w", err)
	}
	defer tx.Rollback()

	now := nowUTC()
	res, err := tx.ExecContext(ctx, `
		INSERT INTO issue_comments (issue_id, author_id, body, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)`,
		issueID, authorID, body, now, now,
	)
	if err != nil {
		if isForeignKeyErr(err) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("insert issue comment: %w", err)
	}
	commentID, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("create issue comment id: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `UPDATE issues SET updated_at = ? WHERE id = ?`, now, issueID); err != nil {
		return nil, fmt.Errorf("touch issue on comment: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit create issue comment: %w", err)
	}

	return s.GetIssueComment(ctx, commentID)
}

// GetIssueComment fetches a single issue comment by ID.
func (s *Store) GetIssueComment(ctx context.Context, commentID int64) (*IssueComment, error) {
	var (
		c        IssueComment
		isActive int
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT c.id, c.issue_id, c.author_id, c.body, c.created_at, c.updated_at,
		       u.id, u.username, u.display_name, u.role, u.is_active, u.created_at, u.avatar_key
		FROM issue_comments c
		JOIN users u ON u.id = c.author_id
		WHERE c.id = ?`,
		commentID,
	).Scan(
		&c.ID, &c.IssueID, &c.AuthorID, &c.Body, &c.CreatedAt, &c.UpdatedAt,
		&c.Author.ID, &c.Author.Username, &c.Author.DisplayName, &c.Author.Role, &isActive, &c.Author.CreatedAt, avatarDest(&c.Author),
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get issue comment: %w", err)
	}
	c.Author.IsActive = intToBool(isActive)
	return &c, nil
}

// UpdateIssueComment updates an issue comment's body.
func (s *Store) UpdateIssueComment(ctx context.Context, commentID int64, body string) (*IssueComment, error) {
	if strings.TrimSpace(body) == "" {
		return nil, fmt.Errorf("%w: comment body cannot be empty", ErrInvalidInput)
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE issue_comments SET body = ?, updated_at = ? WHERE id = ?`,
		body, nowUTC(), commentID,
	)
	if err != nil {
		return nil, fmt.Errorf("update issue comment: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("update issue comment rows: %w", err)
	}
	if affected == 0 {
		return nil, ErrNotFound
	}
	return s.GetIssueComment(ctx, commentID)
}

// DeleteIssueComment deletes an issue comment by ID.
func (s *Store) DeleteIssueComment(ctx context.Context, commentID int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM issue_comments WHERE id = ?`, commentID)
	if err != nil {
		return fmt.Errorf("delete issue comment: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete issue comment rows: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// ListRecentUserIssues returns recent open issues across repositories owned by
// or collaborated on by userID, populated with RepoOwner and RepoName for the dashboard.
func (s *Store) ListRecentUserIssues(ctx context.Context, userID int64, limit int) ([]Issue, error) {
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT `+issueSelectCols+`, ro.username AS repo_owner, r.name AS repo_name
		FROM issues i
		JOIN repositories r ON r.id = i.repo_id
		JOIN users ro ON ro.id = r.owner_id
		JOIN users a ON a.id = i.author_id
		LEFT JOIN users cb ON cb.id = i.closed_by_id
		WHERE i.state = 'open'
		  AND (
			r.owner_id = ? OR EXISTS(
				SELECT 1 FROM repo_collaborators rc WHERE rc.repo_id = r.id AND rc.user_id = ?
			)
		  )
		ORDER BY i.updated_at DESC, i.id DESC
		LIMIT ?`,
		userID, userID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list recent user issues: %w", err)
	}
	defer rows.Close()

	issues := []Issue{}
	for rows.Next() {
		iss, err := scanIssue(rows, true)
		if err != nil {
			return nil, fmt.Errorf("scan recent user issue: %w", err)
		}
		issues = append(issues, iss)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list recent user issues rows: %w", err)
	}

	if err := s.hydrateIssues(ctx, issues); err != nil {
		return nil, err
	}
	return issues, nil
}
