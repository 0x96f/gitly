-- Size of each repository on disk, in bytes, as last measured with
-- `git count-objects`. The per-user repository quota sums it by owner_id,
-- which idx_repositories_owner_id (001) already covers. Existing rows start
-- at 0 until the server measures them.
ALTER TABLE repositories ADD COLUMN disk_size INTEGER NOT NULL DEFAULT 0;
