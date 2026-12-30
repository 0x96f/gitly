-- Adds the challenge purpose 'step_up': proof of a factor that is already on,
-- needed to change two-factor settings or to confirm an admin session.
--
-- SQLite cannot change a CHECK constraint in place, so the table is rebuilt
-- with every row and id kept. Nothing references this table, so dropping the
-- old one is safe with foreign keys on.
CREATE TABLE two_factor_challenges_new (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash TEXT NOT NULL UNIQUE,
    purpose TEXT NOT NULL CHECK (purpose IN ('login', 'reset', 'email_enroll', 'step_up')),
    email_code_hash TEXT,
    email_code_expires_at TEXT,
    email_sent_at TEXT,
    attempts INTEGER NOT NULL DEFAULT 0,
    -- For 'reset' only. See 004_two_factor.sql.
    pending_password_hash TEXT,
    pending_display_name TEXT,
    expires_at TEXT NOT NULL,
    used_at TEXT,
    created_at TEXT NOT NULL
);

INSERT INTO two_factor_challenges_new
    (id, user_id, token_hash, purpose, email_code_hash, email_code_expires_at, email_sent_at,
     attempts, pending_password_hash, pending_display_name, expires_at, used_at, created_at)
SELECT id, user_id, token_hash, purpose, email_code_hash, email_code_expires_at, email_sent_at,
       attempts, pending_password_hash, pending_display_name, expires_at, used_at, created_at
FROM two_factor_challenges;

DROP TABLE two_factor_challenges;
ALTER TABLE two_factor_challenges_new RENAME TO two_factor_challenges;

CREATE INDEX idx_two_factor_challenges_user_id ON two_factor_challenges(user_id, expires_at);
CREATE INDEX idx_two_factor_challenges_expires_at ON two_factor_challenges(expires_at);
