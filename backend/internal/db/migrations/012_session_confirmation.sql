-- Until when an admin session may change users. NULL means the admin has not
-- confirmed their identity in this session.
ALTER TABLE sessions ADD COLUMN confirmed_until TEXT;

-- Admins now always need a second factor. Sign out admins with no method on,
-- because their sessions were made with a password alone.
DELETE FROM sessions WHERE user_id IN (
    SELECT u.id FROM users u
    WHERE u.role = 'admin' AND NOT EXISTS (
        SELECT 1 FROM user_two_factor f
        WHERE f.user_id = u.id
          AND (f.totp_enabled_at IS NOT NULL OR f.email_enabled_at IS NOT NULL)
    )
);
