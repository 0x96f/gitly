-- Profile README: short Markdown intro shown on a user's profile page.
ALTER TABLE users ADD COLUMN profile_readme TEXT NOT NULL DEFAULT '';
