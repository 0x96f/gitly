-- The attachment quota sums size_bytes by uploader on every upload.
CREATE INDEX IF NOT EXISTS idx_attachments_uploader_id ON attachments(uploader_id);
