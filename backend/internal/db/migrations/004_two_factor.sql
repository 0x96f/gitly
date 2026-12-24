-- Two-factor sign-in: per-user settings, recovery codes, and short-lived
-- challenges for the second sign-in step and for email enrollment.

-- One row per user who has started or finished setting up two-factor.
-- TOTP secrets are AES-GCM ciphertext (see auth.SecretBox), never plaintext.
CREATE TABLE user_two_factor (
    user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    totp_secret BLOB,
    totp_enabled_at TEXT,
    -- Highest TOTP time step already accepted. Codes at or before it are
    -- rejected, so a code cannot be used twice.
    totp_last_step INTEGER NOT NULL DEFAULT 0,
    -- A secret shown during setup but not yet confirmed with a code.
    totp_pending_secret BLOB,
    totp_pending_expires_at TEXT,
    email_enabled_at TEXT,
    updated_at TEXT NOT NULL
);

-- Single-use recovery codes for TOTP users. Only SHA-256 hashes are stored.
CREATE TABLE two_factor_recovery_codes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    code_hash TEXT NOT NULL,
    used_at TEXT,
    created_at TEXT NOT NULL
);
CREATE INDEX idx_two_factor_recovery_codes_user_id ON two_factor_recovery_codes(user_id);

-- A challenge is issued after a correct password (purpose 'login'), after a
-- password reset for a user with TOTP on ('reset'), or when a signed-in
-- user confirms email two-factor ('email_enroll'). Only the token hash and
-- the email code hash are stored. A challenge dies when used, when it
-- expires, or when it runs out of attempts. Rows stay for a day after they
-- expire, because the per-user limit on failed codes counts them.
CREATE TABLE two_factor_challenges (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash TEXT NOT NULL UNIQUE,
    purpose TEXT NOT NULL CHECK (purpose IN ('login', 'reset', 'email_enroll')),
    email_code_hash TEXT,
    email_code_expires_at TEXT,
    email_sent_at TEXT,
    attempts INTEGER NOT NULL DEFAULT 0,
    -- For 'reset' only: the new password hash and display name from the
    -- reset form. They are applied only when the challenge is passed, so the
    -- reset link alone cannot change the password. Cleared once expired.
    pending_password_hash TEXT,
    pending_display_name TEXT,
    expires_at TEXT NOT NULL,
    used_at TEXT,
    created_at TEXT NOT NULL
);
CREATE INDEX idx_two_factor_challenges_user_id ON two_factor_challenges(user_id, expires_at);
CREATE INDEX idx_two_factor_challenges_expires_at ON two_factor_challenges(expires_at);
