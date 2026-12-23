-- Repo watching: watchers receive email notifications for issue and PR events.
CREATE TABLE watches (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    PRIMARY KEY(user_id, repo_id)
);
CREATE INDEX idx_watches_repo_id ON watches(repo_id);

-- New repos are watched by their creator. Give existing repos the same default.
INSERT OR IGNORE INTO watches (user_id, repo_id, created_at)
SELECT owner_id, id, created_at FROM repositories;

-- Invite and password reset links share one table, told apart by kind.
-- Opening a link claims it: the token is spent and a short-lived setup ticket
-- (stored only as a hash in claim_hash) is handed to the open page instead.
ALTER TABLE invite_tokens ADD COLUMN kind TEXT NOT NULL DEFAULT 'invite' CHECK (kind IN ('invite', 'reset'));
ALTER TABLE invite_tokens ADD COLUMN claimed_at TEXT;
ALTER TABLE invite_tokens ADD COLUMN claim_hash TEXT;
ALTER TABLE invite_tokens ADD COLUMN claim_expires_at TEXT;
CREATE UNIQUE INDEX idx_invite_tokens_claim_hash ON invite_tokens(claim_hash) WHERE claim_hash IS NOT NULL;
