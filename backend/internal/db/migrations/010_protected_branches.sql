-- Protected branches: per-repo rules that match branch names by exact name
-- or glob. A matching branch rejects force pushes and deletion, and may also
-- require changes to go through a pull request.
CREATE TABLE protected_branches (
    id INTEGER PRIMARY KEY,
    repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    pattern TEXT NOT NULL,
    require_pull_request INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE (repo_id, pattern)
);

-- Users who skip one rule. Rows go away with the rule or the user.
CREATE TABLE protected_branch_bypass (
    rule_id INTEGER NOT NULL REFERENCES protected_branches(id) ON DELETE CASCADE,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    PRIMARY KEY (rule_id, user_id)
);
CREATE INDEX idx_protected_branch_bypass_user_id ON protected_branch_bypass(user_id);
