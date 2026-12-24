-- Pinned repositories: repos a user shows first on their profile, in order.
CREATE TABLE pinned_repos (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    position INTEGER NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (user_id, repo_id),
    UNIQUE (user_id, position)
);

CREATE INDEX idx_pinned_repos_repo_id ON pinned_repos(repo_id);
