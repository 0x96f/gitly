-- Profile pictures: the storage key of a user's avatar, or NULL for none.
ALTER TABLE users ADD COLUMN avatar_key TEXT;
