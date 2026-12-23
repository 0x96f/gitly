-- Required PR approvals: per-repo settings, requested reviewers, and a record
-- of owner bypasses.
ALTER TABLE repositories ADD COLUMN require_approvals INTEGER NOT NULL DEFAULT 0;
ALTER TABLE repositories ADD COLUMN required_approval_pct INTEGER NOT NULL DEFAULT 100 CHECK (required_approval_pct BETWEEN 1 AND 100);
ALTER TABLE repositories ADD COLUMN allow_author_review INTEGER NOT NULL DEFAULT 0;
ALTER TABLE repositories ADD COLUMN record_approval_bypass INTEGER NOT NULL DEFAULT 0;

-- Set when an owner merged without the required approvals.
ALTER TABLE pull_requests ADD COLUMN approvals_bypassed_by_id INTEGER REFERENCES users(id);

CREATE TABLE pr_reviewers (
    pr_id INTEGER NOT NULL REFERENCES pull_requests(id) ON DELETE CASCADE,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    requested_by_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
    auto_added INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    PRIMARY KEY(pr_id, user_id)
);
CREATE INDEX idx_pr_reviewers_user_id ON pr_reviewers(user_id);

-- Backfill: people who already gave a substantive review on an existing PR
-- (and could still review it) become auto-added reviewers, so turning on
-- required approvals later counts their past verdicts.
INSERT OR IGNORE INTO pr_reviewers (pr_id, user_id, requested_by_id, auto_added, created_at)
SELECT DISTINCT rv.pr_id, rv.author_id, NULL, 1, MIN(rv.created_at)
FROM pr_reviews rv
JOIN pull_requests pr ON pr.id = rv.pr_id
JOIN repositories r ON r.id = pr.repo_id
WHERE rv.state IN ('approved', 'changes_requested')
  AND rv.author_id <> pr.author_id
  AND (
    r.owner_id = rv.author_id
    OR EXISTS(
      SELECT 1 FROM repo_collaborators rc
      WHERE rc.repo_id = r.id AND rc.user_id = rv.author_id AND rc.permission = 'write'
    )
  )
GROUP BY rv.pr_id, rv.author_id;
