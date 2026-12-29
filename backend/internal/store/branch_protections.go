package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"gitly/internal/protect"
)

// BranchProtection is one protected branch rule of a repository. The
// embedded rule holds the exact branch name and the options; its JSON
// fields sit at the top level of the object.
type BranchProtection struct {
	ID     int64 `json:"id"`
	RepoID int64 `json:"-"`
	protect.Rule
	// BypassUsers skip this rule. Never nil. Only public user fields are
	// set. Ordered by username.
	BypassUsers []User `json:"bypass_users"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

// BranchProtectionOptions are the options to change on a rule. Nil fields
// stay as they are. The branch of a rule cannot change.
type BranchProtectionOptions struct {
	RestrictCreations    *bool
	RestrictUpdates      *bool
	RestrictDeletions    *bool
	RequireLinearHistory *bool
	BlockForcePushes     *bool
	RequirePullRequest   *bool
}

// Apply returns r with the non-nil options set.
func (o BranchProtectionOptions) Apply(r protect.Rule) protect.Rule {
	set := func(dst *bool, src *bool) {
		if src != nil {
			*dst = *src
		}
	}
	set(&r.RestrictCreations, o.RestrictCreations)
	set(&r.RestrictUpdates, o.RestrictUpdates)
	set(&r.RestrictDeletions, o.RestrictDeletions)
	set(&r.RequireLinearHistory, o.RequireLinearHistory)
	set(&r.BlockForcePushes, o.BlockForcePushes)
	set(&r.RequirePullRequest, o.RequirePullRequest)
	return r
}

// ruleCols are the columns of protect.Rule, in the order scanRule reads.
const ruleCols = `branch, restrict_creations, restrict_updates, restrict_deletions, require_linear_history, block_force_pushes, require_pull_request`

const branchProtectionSelectCols = `id, repo_id, ` + ruleCols + `, created_at, updated_at`

// ruleDest returns scan targets for ruleCols. Call fill after Scan to copy
// the integer options into r.
func ruleDest(r *protect.Rule) (dest []any, fill func()) {
	var opts [6]int
	dest = []any{&r.Branch, &opts[0], &opts[1], &opts[2], &opts[3], &opts[4], &opts[5]}
	fill = func() {
		r.RestrictCreations = intToBool(opts[0])
		r.RestrictUpdates = intToBool(opts[1])
		r.RestrictDeletions = intToBool(opts[2])
		r.RequireLinearHistory = intToBool(opts[3])
		r.BlockForcePushes = intToBool(opts[4])
		r.RequirePullRequest = intToBool(opts[5])
	}
	return dest, fill
}

func scanBranchProtection(sc rowScanner) (BranchProtection, error) {
	var bp BranchProtection
	ruleDst, fill := ruleDest(&bp.Rule)
	dest := append([]any{&bp.ID, &bp.RepoID}, ruleDst...)
	dest = append(dest, &bp.CreatedAt, &bp.UpdatedAt)
	if err := sc.Scan(dest...); err != nil {
		return BranchProtection{}, err
	}
	fill()
	bp.BypassUsers = []User{}
	return bp, nil
}

// validateBranchName wraps a protect.ValidateBranch failure in
// ErrInvalidInput, so the API shows the message with a 400.
func validateBranchName(branch string) error {
	if err := protect.ValidateBranch(branch); err != nil {
		return fmt.Errorf("%w: %s", ErrInvalidInput, err.Error())
	}
	return nil
}

// errNoRuleOption is returned when a rule would have no option on.
var errNoRuleOption = fmt.Errorf("%w: select at least one rule", ErrInvalidInput)

// errDuplicateBranchProtection is returned when a repo already has a rule
// for the branch.
var errDuplicateBranchProtection = fmt.Errorf("%w: this branch is already protected", ErrConflict)

// ListBranchProtections returns the rules of repoID ordered by branch.
// The result is never nil.
func (s *Store) ListBranchProtections(ctx context.Context, repoID int64) ([]BranchProtection, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+branchProtectionSelectCols+`
		FROM protected_branches
		WHERE repo_id = ?
		ORDER BY branch ASC, id ASC`,
		repoID,
	)
	if err != nil {
		return nil, fmt.Errorf("list branch protections: %w", err)
	}
	defer rows.Close()

	rules := []BranchProtection{}
	for rows.Next() {
		bp, err := scanBranchProtection(rows)
		if err != nil {
			return nil, fmt.Errorf("scan branch protection: %w", err)
		}
		rules = append(rules, bp)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list branch protections rows: %w", err)
	}
	// Close before the next query: the store has a single connection.
	rows.Close()

	if err := s.hydrateBranchProtectionBypass(ctx, rules); err != nil {
		return nil, err
	}
	return rules, nil
}

// GetBranchProtection returns rule id of repoID. A rule of another repo is
// ErrNotFound.
func (s *Store) GetBranchProtection(ctx context.Context, repoID, id int64) (*BranchProtection, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT `+branchProtectionSelectCols+`
		FROM protected_branches
		WHERE id = ? AND repo_id = ?`,
		id, repoID,
	)
	bp, err := scanBranchProtection(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get branch protection: %w", err)
	}
	rules := []BranchProtection{bp}
	if err := s.hydrateBranchProtectionBypass(ctx, rules); err != nil {
		return nil, err
	}
	return &rules[0], nil
}

// hydrateBranchProtectionBypass fills BypassUsers of each rule with one
// query. It selects public user columns only.
func (s *Store) hydrateBranchProtectionBypass(ctx context.Context, rules []BranchProtection) error {
	if len(rules) == 0 {
		return nil
	}
	ids := make([]any, len(rules))
	byID := make(map[int64]int, len(rules))
	for i := range rules {
		ids[i] = rules[i].ID
		byID[rules[i].ID] = i
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT b.rule_id,
		       u.id, u.username, u.display_name, u.role, u.is_active, u.created_at, u.avatar_key
		FROM protected_branch_bypass b
		JOIN users u ON u.id = b.user_id
		WHERE b.rule_id IN (`+sqlPlaceholders(len(ids))+`)
		ORDER BY u.username ASC, u.id ASC`,
		ids...,
	)
	if err != nil {
		return fmt.Errorf("list branch protection bypass users: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			ruleID   int64
			u        User
			isActive int
		)
		if err := rows.Scan(
			&ruleID,
			&u.ID, &u.Username, &u.DisplayName, &u.Role, &isActive, &u.CreatedAt, avatarDest(&u),
		); err != nil {
			return fmt.Errorf("scan branch protection bypass user: %w", err)
		}
		u.IsActive = intToBool(isActive)
		if i, ok := byID[ruleID]; ok {
			rules[i].BypassUsers = append(rules[i].BypassUsers, u)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("list branch protection bypass users rows: %w", err)
	}
	return nil
}

// CreateBranchProtection adds rule to repoID. An invalid branch name or a
// rule with no option on is ErrInvalidInput, a branch the repo already
// protects is ErrConflict, and a missing repo is ErrNotFound. It does not
// check that the branch exists; the caller does.
func (s *Store) CreateBranchProtection(ctx context.Context, repoID int64, rule protect.Rule) (*BranchProtection, error) {
	if err := validateBranchName(rule.Branch); err != nil {
		return nil, err
	}
	if !rule.Any() {
		return nil, errNoRuleOption
	}
	now := nowUTC()
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO protected_branches (repo_id, `+ruleCols+`, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		repoID, rule.Branch,
		boolToInt(rule.RestrictCreations), boolToInt(rule.RestrictUpdates), boolToInt(rule.RestrictDeletions),
		boolToInt(rule.RequireLinearHistory), boolToInt(rule.BlockForcePushes), boolToInt(rule.RequirePullRequest),
		now, now,
	)
	if err != nil {
		switch {
		case isUniqueConstraintErr(err):
			return nil, errDuplicateBranchProtection
		case isForeignKeyErr(err):
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("create branch protection: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("create branch protection id: %w", err)
	}
	return s.GetBranchProtection(ctx, repoID, id)
}

// UpdateBranchProtection sets the options that are not nil and bumps
// updated_at. A result with no option on is ErrInvalidInput, and a rule
// that is not in repoID is ErrNotFound. The read and the write run in one
// transaction, so a concurrent update cannot leave a rule with no option.
func (s *Store) UpdateBranchProtection(ctx context.Context, repoID, id int64, opts BranchProtectionOptions) (*BranchProtection, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin update branch protection: %w", err)
	}
	defer tx.Rollback()

	cur, err := scanBranchProtection(tx.QueryRowContext(ctx, `
		SELECT `+branchProtectionSelectCols+`
		FROM protected_branches
		WHERE id = ? AND repo_id = ?`,
		id, repoID,
	))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("lookup branch protection: %w", err)
	}
	next := opts.Apply(cur.Rule)
	if !next.Any() {
		return nil, errNoRuleOption
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE protected_branches
		SET restrict_creations = ?,
		    restrict_updates = ?,
		    restrict_deletions = ?,
		    require_linear_history = ?,
		    block_force_pushes = ?,
		    require_pull_request = ?,
		    updated_at = ?
		WHERE id = ? AND repo_id = ?`,
		boolToInt(next.RestrictCreations), boolToInt(next.RestrictUpdates), boolToInt(next.RestrictDeletions),
		boolToInt(next.RequireLinearHistory), boolToInt(next.BlockForcePushes), boolToInt(next.RequirePullRequest),
		nowUTC(), id, repoID,
	); err != nil {
		return nil, fmt.Errorf("update branch protection: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit update branch protection: %w", err)
	}
	return s.GetBranchProtection(ctx, repoID, id)
}

// DeleteBranchProtection removes rule id of repoID and its bypass list.
func (s *Store) DeleteBranchProtection(ctx context.Context, repoID, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM protected_branches WHERE id = ? AND repo_id = ?`, id, repoID)
	if err != nil {
		return fmt.Errorf("delete branch protection: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete branch protection rows: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// AddBranchProtectionBypass puts userID on the bypass list of rule id. It
// is idempotent. A rule outside repoID or a missing user is ErrNotFound.
// It does not check that the user can write to the repo; the caller does.
func (s *Store) AddBranchProtectionBypass(ctx context.Context, repoID, id, userID int64) (*BranchProtection, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin add branch protection bypass: %w", err)
	}
	defer tx.Rollback()

	var exists int
	err = tx.QueryRowContext(ctx,
		`SELECT 1 FROM protected_branches WHERE id = ? AND repo_id = ?`, id, repoID,
	).Scan(&exists)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("lookup branch protection: %w", err)
	}

	now := nowUTC()
	res, err := tx.ExecContext(ctx, `
		INSERT INTO protected_branch_bypass (rule_id, user_id, created_at)
		VALUES (?, ?, ?)
		ON CONFLICT(rule_id, user_id) DO NOTHING`,
		id, userID, now,
	)
	if err != nil {
		if isForeignKeyErr(err) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("add branch protection bypass: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("add branch protection bypass rows: %w", err)
	}
	if n > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE protected_branches SET updated_at = ? WHERE id = ?`, now, id); err != nil {
			return nil, fmt.Errorf("touch branch protection: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit add branch protection bypass: %w", err)
	}
	return s.GetBranchProtection(ctx, repoID, id)
}

// RemoveBranchProtectionBypass takes userID off the bypass list of rule id.
// It is ErrNotFound when the rule is not in repoID or the user is not on
// the list.
func (s *Store) RemoveBranchProtectionBypass(ctx context.Context, repoID, id, userID int64) (*BranchProtection, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin remove branch protection bypass: %w", err)
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `
		DELETE FROM protected_branch_bypass
		WHERE user_id = ?
		  AND rule_id = (SELECT id FROM protected_branches WHERE id = ? AND repo_id = ?)`,
		userID, id, repoID,
	)
	if err != nil {
		return nil, fmt.Errorf("remove branch protection bypass: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("remove branch protection bypass rows: %w", err)
	}
	if n == 0 {
		return nil, ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `UPDATE protected_branches SET updated_at = ? WHERE id = ?`, nowUTC(), id); err != nil {
		return nil, fmt.Errorf("touch branch protection: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit remove branch protection bypass: %w", err)
	}
	return s.GetBranchProtection(ctx, repoID, id)
}

// PushRulesForUser returns the rules of repoID that apply to userID, that
// is, every rule whose bypass list does not include userID. It runs one
// query. The result is never nil.
func (s *Store) PushRulesForUser(ctx context.Context, repoID, userID int64) ([]protect.Rule, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT p.branch, p.restrict_creations, p.restrict_updates, p.restrict_deletions,
		       p.require_linear_history, p.block_force_pushes, p.require_pull_request
		FROM protected_branches p
		WHERE p.repo_id = ?
		  AND NOT EXISTS (
		    SELECT 1 FROM protected_branch_bypass b
		    WHERE b.rule_id = p.id AND b.user_id = ?
		  )
		ORDER BY p.branch ASC, p.id ASC`,
		repoID, userID,
	)
	if err != nil {
		return nil, fmt.Errorf("list push rules: %w", err)
	}
	defer rows.Close()

	rules := []protect.Rule{}
	for rows.Next() {
		var r protect.Rule
		dest, fill := ruleDest(&r)
		if err := rows.Scan(dest...); err != nil {
			return nil, fmt.Errorf("scan push rule: %w", err)
		}
		fill()
		rules = append(rules, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list push rules rows: %w", err)
	}
	return rules, nil
}
