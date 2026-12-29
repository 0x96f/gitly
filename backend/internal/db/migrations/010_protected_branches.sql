-- Protected branches: one rule per existing branch, matched by exact name.
-- Each option turns on one restriction for users who are not on the rule's
-- bypass list. A rule has at least one option on; the store enforces that.
CREATE TABLE protected_branches (
    id INTEGER PRIMARY KEY,
    repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    branch TEXT NOT NULL,
    restrict_creations INTEGER NOT NULL DEFAULT 0 CHECK (restrict_creations IN (0, 1)),
    restrict_updates INTEGER NOT NULL DEFAULT 0 CHECK (restrict_updates IN (0, 1)),
    restrict_deletions INTEGER NOT NULL DEFAULT 0 CHECK (restrict_deletions IN (0, 1)),
    require_linear_history INTEGER NOT NULL DEFAULT 0 CHECK (require_linear_history IN (0, 1)),
    block_force_pushes INTEGER NOT NULL DEFAULT 0 CHECK (block_force_pushes IN (0, 1)),
    require_pull_request INTEGER NOT NULL DEFAULT 0 CHECK (require_pull_request IN (0, 1)),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE (repo_id, branch)
);

-- Users who skip one rule. Rows go away with the rule or the user.
CREATE TABLE protected_branch_bypass (
    rule_id INTEGER NOT NULL REFERENCES protected_branches(id) ON DELETE CASCADE,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    PRIMARY KEY (rule_id, user_id)
);
CREATE INDEX idx_protected_branch_bypass_user_id ON protected_branch_bypass(user_id);
