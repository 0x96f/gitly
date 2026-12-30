# REST API reference

Routes are registered in `backend/internal/api/server.go` `registerRoutes`, using Go 1.22+ `ServeMux` patterns (`"GET /api/v1/repos/{owner}/{repo}"`). Handlers are named `handle<Thing>` in the files listed in the [package map](architecture.md#package-map).

## Conventions

- Base path `/api/v1`. All bodies are JSON (`Content-Type: application/json; charset=utf-8`) except raw blobs, archives, attachment downloads, and the attachment upload (multipart).
- **Errors:** `{"error": "message"}` with the status codes below. Errors the client must react to also have `code`: `confirmation_required` or `two_factor_setup_required` (both 403).
- **Success:** a JSON object. Single objects are wrapped by name (`{"repo": ...}`, `{"issue": ...}`). Lists use a plural name (`{"issues": [...]}`). Actions with no data return `{"ok": true}`.
- Mutating requests need the CSRF header unless they use Bearer-only auth (see [security.md](security.md)).
- Responses for paths that are not under `/api/v1/` and not `/healthz` or a Git path get a JSON `404 not found`. For unknown paths **under** `/api/v1/`, the response comes from Go's `ServeMux`, so unmatched routes and wrong methods produce its default plain-text 404 and 405, not the JSON error shape.
- Pagination: `page` (default 1) and `per_page` (default 30, max 100) on issue, PR, and commit lists.
- Auth column: **public** (anonymous OK, subject to repo visibility), **login** (any signed-in user), **session** (signed in with a session cookie; a personal access token gets 403), **reader** (can read the repo, signed in), **write** (owner or `write` collaborator), **owner**, **admin**.
- Any request that can mutate also needs `repo:write` if it uses a PAT.

| Status | Meaning |
| --- | --- |
| 400 | Invalid input or path value (`invalid issue number`, validation text) |
| 401 | `authentication required`, or bad login credentials |
| 403 | CSRF failure, missing permission, missing PAT scope, admin confirmation or two-factor setup needed |
| 404 | Not found, or private repo you cannot read |
| 409 | Conflict (duplicate name, merge conflict, PR not open) |
| 413 | Body or file too large |
| 429 | Rate limited |
| 500 | Server error (`internal server error`, `git operation failed`) |

## Health

| Method | Path | Auth | Notes |
| --- | --- | --- | --- |
| GET | `/healthz` | public | `{"ok": true}`. Does not touch the database. |

## Auth

| Method | Path | Auth | Notes |
| --- | --- | --- | --- |
| GET | `/auth/me` | public | `{"user": User}` or `{"user": null}` when signed out. Includes `email`. Adds `two_factor_setup_required: true` for the session of an admin who must set up TOTP. Such a session gets 403 with `code: "two_factor_setup_required"` on almost every other route ([security.md](security.md#admins-and-two-factor)). |
| POST | `/auth/login` | public, rate limited | Body `{identifier, password}` (username or email). Sets the session cookie. `{"user"}`. 401 `invalid credentials` for any failure, including inactive users and users with no password. When the user has two-factor on, it sets no cookie and returns `{two_factor_required: true, challenge, methods, expires_at}` instead. `methods` has `totp` and `recovery` when TOTP is on, and `email` when email codes are on. Email codes are on by rule for an admin without TOTP when email works for them. An admin with no method and no email gets a 1 hour session that may only set up TOTP. If `email` is the only method, the code is emailed right away and the reply adds `email_sent`. See [security.md](security.md#two-factor-sign-in). |
| POST | `/auth/logout` | public | Deletes the session for the cookie and clears it. `{"ok": true}`. |
| POST | `/auth/setup/{token}/claim` | public, rate limited | Opens an invite or reset link and spends it. `{kind, username, email, display_name, ticket, expires_at}`. `kind` is `invite` or `reset`. 404 when the link is spent, expired, or unknown. See [security.md](security.md#invite-setup-and-reset). |
| POST | `/auth/setup` | public, rate limited | Body `{ticket, password, display_name?}`. Password at least 8. Sets the password, signs the user out everywhere, then signs them in here. `{"user"}`. An admin whose only method is email gets the password saved, then a `login` challenge like the login one instead of a cookie. 404 for a spent or expired ticket. When the user has TOTP on, it only spends the link: the password, display name, and sessions do not change yet, and no cookie is set. The reply is a `reset` challenge like the login one, with methods `totp` and `recovery` only. The new password and display name are applied when the challenge is passed at `/auth/2fa/verify`. Until then the old password keeps working and the new one gets 401 at login. If the challenge dies, nothing changes and the user needs a new link. |
| POST | `/auth/2fa/verify` | public, rate limited | Body `{challenge, method, code}`. `method` is `totp`, `email`, or `recovery`. Correct code: uses up the challenge, sets the session cookie, `{"user"}`. For a `reset` challenge it first sets the new password and display name from `/auth/setup` and signs the user out everywhere else. 401 `invalid code` (one of 5 attempts used). 410 when the challenge is used, expired, out of attempts, unknown, or its user is inactive. 429 `too many attempts, try again later` when the user failed 10 codes in the last 15 minutes across all challenges; no code is checked. 400 when the method is not offered by this challenge. 503 for `totp` when the server has no secret key. |
| POST | `/auth/2fa/email` | public, rate limited | Body `{challenge}`. Emails a new code for a login challenge that offers `email`. `{"ok": true}`. 429 within 60 seconds of the last code. 400 when email is not a method of the challenge (including reset challenges). 410 for a dead challenge. 503 when email is off or sending fails. |
| POST | `/auth/forgot-password` | public, rate limited | Body `{login}` (username or email). Always `{ok: true, message}`, whether or not the account exists. Emails a reset link to active accounts, at most once per 5 minutes. The lookup and the email run in a background job after the reply, so the reply and its timing do not depend on the account ([security.md](security.md#sign-in-timing)). 400 when `login` is empty. |
| POST | `/auth/password` | login | Body `{current_password, new_password}`. `{"ok": true}`. Deletes all sessions. A request signed in with a session cookie gets a fresh one. A PAT request gets none. |

## Admin (role `admin`)

Every admin route needs a session cookie. A personal access token gets 403 `this action needs a browser session`, whatever its scopes.

The routes that change users also need a confirmed session. Without one they return 403 with `code: "confirmation_required"`. Call `POST /admin/confirm` and retry. `GET /admin/users` needs no confirmation ([security.md](security.md#admin-confirm)).

| Method | Path | Notes |
| --- | --- | --- |
| POST | `/admin/confirm` | Body: a [factor proof](security.md#factor-proof) `{password, code?, challenge?}`. Confirms this session for 10 minutes and gives it a new cookie. `{confirmed_until}` (RFC 3339). Errors: 401 `password is incorrect`, 400 `invalid code`, 410 dead email challenge, 429, 503. Shares the two-factor settings rate limit. |
| GET | `/admin/users` | `{"users": [...]}` with private fields. Each user has `pending_setup: true` while they have not set a password yet. It is omitted when false. |
| POST | `/admin/users` | Body `{username, email, display_name?, role?}`. `role` defaults to `user`. Creates the user without a password and emails an invite link. 201 `{user, email_sent}`, plus `setup_url` only when `email_sent` is false. A `mode` other than `invite` gets 400: admins cannot set passwords. |
| PATCH | `/admin/users/{id}` | Body: any of `role`, `is_active`, `display_name`. Refuses to demote or deactivate the last active admin (400). Deactivating a user or making them an admin deletes their sessions. `{"user"}`. |
| POST | `/admin/users/{id}/reset` | No body. Deletes the user's sessions and emails a new link: an invite if the user has no password, otherwise a reset link. `{ok, email_sent}`, plus `setup_url` only when `email_sent` is false. |
| POST | `/admin/users/{id}/2fa/reset` | No body. Turns off every two-factor method of the user, deletes their recovery codes and challenges, and deletes their sessions. `{"ok": true}`. 404 for an unknown user. |

## Two-factor settings

All of these need a session cookie. A personal access token gets 403 `this action needs a browser session`. The POST routes and `POST /admin/confirm` share a rate limit of 30 per 5 minutes per IP. Turning a method on or off, or making new recovery codes, deletes all the user's sessions and sets a fresh, unconfirmed session cookie on this response.

"Proof" below is a [factor proof](security.md#factor-proof): `{password, code?, challenge?}`. With no method on, the password is enough. With TOTP on, `code` is an authenticator code or a recovery code. With only email codes on, `challenge` and `code` come from `/user/2fa/email/step-up`. A proof can fail with 401 `password is incorrect`, 400 `invalid code`, 410 for a dead email challenge, 429 (too many wrong passwords or codes), or 503 (no secret key to check a TOTP code). See [security.md](security.md#two-factor-sign-in).

| Method | Path | Notes |
| --- | --- | --- |
| GET | `/user/2fa` | `{totp_enabled, email_enabled, recovery_codes_left, totp_available, email_available, required, setup_required}`. `totp_available` is false when the server has no secret key. `email_available` is false when email is off or the address is a placeholder. `required` is true for admins. `email_enabled` is true for an admin whose email codes are on by rule. `setup_required` means the admin must set up TOTP. |
| POST | `/user/2fa/totp/setup` | Body: proof. Makes a new secret that waits 15 minutes for confirmation. `{secret, uri, qr_code}`. `uri` is an `otpauth://` URL (issuer = instance name, account = username). `qr_code` is a PNG data URI. 409 if TOTP is already on. 503 without a secret key. |
| POST | `/user/2fa/totp/enable` | Body `{code}`. Turns TOTP on with the pending secret. `{recovery_codes: [10 codes]}`, shown only here. 400 `invalid code`. 404 when there is no pending setup (it expired or a newer setup replaced it). 409 if already on. 429 after too many wrong codes. 503 without a secret key. |
| POST | `/user/2fa/totp/disable` | Body: proof. Turns TOTP off and deletes the recovery codes. `{"ok": true}`. 409 if TOTP is off, or if the user is an admin who cannot get email codes. |
| POST | `/user/2fa/recovery-codes` | Body: proof. Replaces all recovery codes. `{recovery_codes: [...]}`. 409 if TOTP is off. |
| POST | `/user/2fa/email/setup` | Body: proof. Emails a code to the user. `{challenge}`. 409 if email codes are on. 503 when email is off, the address is a placeholder, or sending fails. |
| POST | `/user/2fa/email/enable` | Body `{challenge, code}`. Turns email codes on. `{"ok": true}`. 401 `invalid code`. 410 for a dead challenge or one that belongs to another user. 429 `too many attempts, try again later` over the per-account limit, as for verify. |
| POST | `/user/2fa/email/disable` | Body: proof. `{"ok": true}`. 409 if email codes are off, or if the user is an admin without TOTP. |
| POST | `/user/2fa/email/step-up` | Body `{password}`. Emails a code that serves as proof for a user whose only method is email. `{challenge}`. 401 wrong password. 409 if TOTP is on or email codes are off. 429 over the failure limit. 503 when the code cannot be sent. |

## Current user and profiles

| Method | Path | Auth | Notes |
| --- | --- | --- | --- |
| PATCH | `/user/profile` | login | Body `{display_name}`. `{"user"}`. |
| PUT | `/user/pinned-repos` | login | Body `{repo_ids: [id, ...]}`. Replaces your pinned repos, in the given order. At most 6 IDs, no duplicates (400). Every ID must be a repo you own, or the request gets 404 and nothing changes; this includes other users' private repos. An empty or missing `repo_ids` removes all pins. 200 `{"pinned_repos": [...]}`, including your private pins. |
| PUT | `/user/profile-readme` | login | Body `{readme}`. Saves your profile README. The text is stored as given: it is not trimmed or sanitized, because the web renderer sanitizes it. At most 4000 characters, counted as Unicode code points, not bytes. A NUL byte or invalid UTF-8 gets 400. (Go's JSON decoder already replaces invalid UTF-8 with U+FFFD, so in practice only NUL and length trigger 400.) 200 `{"readme", "mentioned_users"}`. A PAT needs `repo:write`. |
| PUT | `/user/avatar` | login, rate limited | `multipart/form-data` with a `file` field. PNG or JPEG only, at most 1 MiB and 4096x4096 pixels. 200 `{"user"}` with the new `avatar_url`. 413 when the file is too large. 400 for any other rejected file. The old avatar object is deleted. See [security.md](security.md#avatars). |
| DELETE | `/user/avatar` | login, rate limited | Clears the avatar and deletes its object. 200 `{"user"}` without `avatar_url`. Also 200 when there is no avatar. |
| GET | `/user/dashboard` | login | `{repos, starred, recent_issues, recent_prs}`. See [issues-and-pulls.md](issues-and-pulls.md#dashboard). |
| GET | `/user/ssh-keys` | login | `{"keys": [...]}`. `public_key` is blanked in responses. |
| POST | `/user/ssh-keys` | session | Body `{title, public_key}`. 201 `{"key"}`. 409 if the fingerprint exists. Session only: a personal access token gets 403 `this action needs a browser session`, so a token cannot mint or remove credentials. |
| DELETE | `/user/ssh-keys/{id}` | session | Only your own keys. Session only: a personal access token gets 403 `this action needs a browser session`, so a token cannot mint or remove credentials. |
| GET | `/user/tokens` | login | `{"tokens": [...]}` (metadata only) |
| POST | `/user/tokens` | session, rate limited | Body `{name, scopes: ["repo:read"|"repo:write"], expires_in_days?}`. 201 `{token, plaintext_token}`. The plaintext is shown only here. Session only: a personal access token gets 403 `this action needs a browser session`, so a token cannot mint or remove credentials. |
| DELETE | `/user/tokens/{id}` | session | Only your own tokens. Session only: a personal access token gets 403 `this action needs a browser session`, so a token cannot mint or remove credentials. |
| GET | `/users/search?q=` | login | Up to 20 active users, matching username or display name. Public fields only. |
| GET | `/avatars/{key}` | public | Streams an avatar image. 404 unless `key` looks like `avatar-<uuid>.png` or `.jpg` and a user has that avatar. Cached for a year as `immutable`, because each upload gets a new key. |
| GET | `/users/{username}` | public | `{user, repos, pinned_repos, readme, readme_mentioned_users}`. `repos` is the user's public repos. When you view your own profile it also includes your private repos. `pinned_repos` is the repos the user pinned, in pin order, always an array (`[]` when there are none). It follows the same visibility rule as `repos`: private pins show only on your own profile, not to other users or admins. `readme` is the user's profile README (`""` when none). `readme_mentioned_users` lists the usernames mentioned in it that exist, for linking. A user object has `avatar_url` (`/api/v1/avatars/<key>`) only when the user has an avatar. The user object includes `email` only for yourself or when the viewer is an admin signed in with a session (not a personal access token). |

## Repositories, collaborators, stars, forks

| Method | Path | Auth | Notes |
| --- | --- | --- | --- |
| POST | `/repos` | login | Body `{name, description, website, is_private, init_readme}`. Default branch is `main`. 201 `{"repo"}`. With `init_readme`, creates a first commit with `README.md`. If Git initialization fails, the DB row and disk dir are removed and the response is 500. |
| GET | `/repos/{owner}/{repo}` | public | `{"repo"}` (see model below) |
| PATCH | `/repos/{owner}/{repo}` | owner | Any of `name`, `description`, `website`, `is_private`, `default_branch`. A new `default_branch` also sets Git `HEAD` in the same database transaction. If Git fails, the response is 500 `failed to update git HEAD` and nothing changes ([database.md](database.md#store-methods-that-also-change-git)). Also `require_approvals`, `required_approval_pct`, `allow_author_review`, `record_approval_bypass` ([issues-and-pulls.md](issues-and-pulls.md#required-approvals)); `required_approval_pct` outside 1 to 100 gives 400. Changing the default branch checks the branch exists (if the repo is not empty) and updates `HEAD`. |
| DELETE | `/repos/{owner}/{repo}` | owner | Moves the bare repo aside, deletes the DB row, then removes the moved files. If the move fails, 500 `failed to delete repository` and nothing changes. If the DB delete fails, the files are moved back. `{"ok": true}`. See [git.md](git.md#repository-delete-and-trash). |
| GET | `/repos/{owner}/{repo}/collaborators` | reader | `{"collaborators": [{user, permission, created_at}]}` |
| POST | `/repos/{owner}/{repo}/collaborators` | owner | Body `{username, permission}` (`read` default, or `write`). Adds or updates. The owner cannot be added. `{"collaborator"}`. Emails the user when newly added, not on a permission change. |
| DELETE | `/repos/{owner}/{repo}/collaborators/{username}` | owner | |
| PUT / DELETE | `/repos/{owner}/{repo}/watch` | login + can read | `{watching}`. Idempotent. Watchers get email about the repo's issues and pull requests ([issues-and-pulls.md](issues-and-pulls.md#email-notifications)). |
| PUT / DELETE | `/repos/{owner}/{repo}/star` | login + can read | `{starred, stars_count}`. Idempotent. |
| GET | `/repos/{owner}/{repo}/stars` | public | `{"users": [...]}` |
| POST | `/repos/{owner}/{repo}/fork` | login + can read | Optional body `{name}`. Without a name, tries `<name>`, `<name>-fork`, `<name>-fork-2` ... up to `-fork-20` and takes the first free one in your account. Copies visibility and default branch. 201 `{"repo"}`. 413 when the source repo is over `GITLY_MAX_REPO_SIZE`, or the fork would put you over `GITLY_REPO_QUOTA`. The messages start with `repository too large to fork` or `repository quota exceeded` ([git.md](git.md#repository-size-limits)). |
| GET | `/repos/{owner}/{repo}/forks` | public | `{"forks": [...]}`, only forks the viewer can see |

**Repo model** (`store.Repo`): `id`, `owner` (public user), `name`, `description`, `website`, `is_private`, `default_branch`, `forked_from` (`{id, owner_username, name}` or null, hidden if the origin is private to the viewer), `stars_count`, `forks_count`, `open_issues_count`, `open_prs_count`, `viewer_starred`, `viewer_watching`, `viewer_can_write`, `viewer_is_owner`, `clone_https_url`, `clone_ssh_url`, `created_at`, `updated_at`. Clone URLs are computed from config in `Repo.PopulateCloneURLs`, never stored. There is no endpoint that lists or searches all repositories.

## Git browsing

All are GET and public (subject to visibility). `ref` is a branch, tag, or commit SHA and defaults to the repo's default branch. `path` is repo-relative. Refs and paths are validated by the Git engine ([git.md](git.md#validation)), and invalid values give 400.

| Path | Query | Response |
| --- | --- | --- |
| `/repos/{o}/{r}/overview` | `ref` | `{ref, default_branch, is_empty, entries, commits (5), branches, tags, counts{commits,branches,tags}, languages, readme}`. If `ref` is omitted and the default branch is missing, falls back to the HEAD branch, then the newest branch. An empty repo returns `is_empty: true` with empty lists. `languages` is empty when the tree has too many files to count ([git.md](git.md#output-caps)). |
| `/repos/{o}/{r}/tree` | `ref`, `path` | `{ref, path, entries, readme}`. Entries are directories first, then files, each with `last_commit`. Empty repo: empty entries at root, 404 for other paths. A directory whose listing is over 64 MiB gives 422 `directory is too large to display`, here and on the overview. |
| `/repos/{o}/{r}/blob` | `ref`, `path` | `BlobContent`: `{ref, path, name, size, lines, is_binary, content, truncated, last_commit}`. Binary files have no content. |
| `/repos/{o}/{r}/raw` | `ref`, `path` | Streams the file with `X-Content-Type-Options: nosniff`. `.svg` files whose content starts with an `<svg` root element are served as `image/svg+xml` with `Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; sandbox`. `.avif` files with a valid ISO BMFF AVIF header are served as `image/avif` with `Content-Security-Policy: sandbox`. All other files use `http.DetectContentType`, with HTML and non-SVG XML downgraded to `text/plain; charset=utf-8` and `Content-Security-Policy: sandbox`. |
| `/repos/{o}/{r}/commits` | `ref`, `path`, `page`, `per_page` | `{ref, commits, has_more}` |
| `/repos/{o}/{r}/commits/{sha}` | `max_patch_bytes` (optional) | `{commit, patch, patch_truncated, files_truncated, files}`. See the diff size limit below. |
| `/repos/{o}/{r}/branches` | | `{"branches": [{name, sha, is_default, updated_at, subject}]}`, newest first |
| `/repos/{o}/{r}/tags` | | `{"tags": [{name, sha, message, created_at}]}`, newest first |
| `/repos/{o}/{r}/archive/{ref...}` | `format` = `tar.gz` (default) or `zip` | Streams the archive as an attachment. `ref` may contain slashes. The download name is `<repo>-<sanitized ref>.<format>`. A tree with over 1,000,000 files gives 422 `repository has too many files to archive`. |
| `/repos/{o}/{r}/compare` | `base` (default: default branch), `head` (required), `head_repo` (`owner/repo`, optional) | `{base_sha, head_sha, mergeable, conflict_files, commits, patch, patch_truncated, files_truncated, files}`. `head_repo` allows cross-fork compare and must be readable by the viewer. |

**Diff size limit.** The commit, compare, and PR diff responses include `patch_truncated` and `files_truncated` (bool). When the patch is over 10 MiB, `patch` is `""`, `patch_truncated` is `true`, and `files` still lists every file with its stats. The commit and PR diff routes accept `max_patch_bytes`, which lowers this cap for one request. It cannot raise the cap. A missing, invalid, zero, or negative value keeps the default. The compare route does not take it. When the diff changes more files than the server's limit, the response is still 200, with both flags `true` and empty `files` and `patch`. If the file list is over 64 MiB, the route returns 422 `diff is too large to display`. The limits are described in [git.md](git.md#diff-size-caps).

`DiffFile` is `{path, old_path, status, additions, deletions}` with status `added`, `modified`, `deleted`, `renamed`, or `copied`.

The archive handler writes headers and the 200 status before it starts `git archive`. If git fails midway, the client sees a truncated download, not an error status.

## Labels

| Method | Path | Auth | Notes |
| --- | --- | --- | --- |
| GET | `/repos/{o}/{r}/labels` | public | `{"labels": [{id, repo_id, name, color, description}]}` sorted by name |
| POST | `/repos/{o}/{r}/labels` | write | Body `{name, color, description}`. `color` is 6 hex digits, with or without `#`; it is stored lowercase without `#`. 201. 409 on duplicate name (case-insensitive). |
| PATCH | `/repos/{o}/{r}/labels/{id}` | write | Any of `name`, `color`, `description` |
| DELETE | `/repos/{o}/{r}/labels/{id}` | write | |

## Issues

"Author or writer" means the user who created the item, or someone with write access.

| Method | Path | Auth | Notes |
| --- | --- | --- | --- |
| GET | `/repos/{o}/{r}/issues` | public | Query `q` ([database.md](database.md#storequerygo-filter-query-parsing)), `page`, `per_page`. `{issues, counts: {open, closed}, total}` |
| POST | `/repos/{o}/{r}/issues` | reader | Body `{title, body, label_ids, assignee_ids}`. 201 `{"issue"}`. Labels must belong to the repo. A non-empty `assignee_ids` needs write access (403 otherwise) and eligible assignees (400 otherwise, see [Assignees](issues-and-pulls.md#assignees)). |
| GET | `/repos/{o}/{r}/issues/{number}` | public | `{issue, comments, mentioned_users}` (see below) |
| PATCH | `/repos/{o}/{r}/issues/{number}` | author or writer | Any of `title`, `body`, `state` (`open` or `closed`). Closing records `closed_by` and `closed_at`; reopening clears them. Returns `{issue, mentioned_users}`. |
| POST | `.../issues/{number}/comments` | reader | Body `{body}`. 201 `{comment, mentioned_users}` |
| PATCH / DELETE | `.../issues/{number}/comments/{commentId}` | comment author or writer | PATCH returns `{comment, mentioned_users}`. |
| PUT | `.../issues/{number}/labels` | author or writer | Body `{label_ids}`. Replaces the set. `{"labels"}` |
| PUT | `.../issues/{number}/assignees` | write | Body `{user_ids}`. Replaces the set. `{"assignees"}`. At most 10. Newly added users must be eligible ([Assignees](issues-and-pulls.md#assignees)), 400 otherwise. Emails newly added assignees. |

## Pull requests

| Method | Path | Auth | Notes |
| --- | --- | --- | --- |
| GET | `/repos/{o}/{r}/pulls` | public | Query `q`, `page`, `per_page`. `{pulls, counts: {open, merged, closed}, total}` |
| POST | `/repos/{o}/{r}/pulls` | reader | Body `{title, body, base_branch, head_branch, head_repo?, label_ids, assignee_ids}`. `head_repo` is `owner/repo` (default: same repo). The viewer must be able to read the head repo. Same-repo PRs need different base and head branches. Both branches must exist. A non-empty `assignee_ids` needs write access (403 otherwise) and eligible assignees (400 otherwise). 201 `{"pull"}` |
| GET | `/repos/{o}/{r}/pulls/{number}` | public | `{pull, comments, reviews, inline_comments, commits, mentioned_users}`. `pull.mergeable` is computed live for open PRs. `pull` also has `reviewers`, `approval_status`, and `approvals_bypassed_by` ([issues-and-pulls.md](issues-and-pulls.md#required-approvals)). Signed-in viewers with write access also get `base_branch_rules: {restrict_updates, require_linear_history}`, the protected branch options on the base branch that they do not bypass. It is omitted for everyone else. |
| GET | `.../pulls/{number}/diff` | public | Query `max_patch_bytes` (optional). `{base_sha, head_sha, mergeable, conflict_files, patch, patch_truncated, files_truncated, files, inline_comments, merge_blocked_reason}`. See the diff size limit under Git browsing. `merge_blocked_reason` is always present. It is `"author_access_lost"` when the PR is open and its author can no longer read the head repository or the base repository. Only signed-in viewers with write access get that value. It is `""` otherwise. |
| PATCH | `.../pulls/{number}` | author or writer | Any of `title`, `body`, `state` (`open` or `closed`). A merged PR cannot change state (409). Returns `{pull, mentioned_users}`. |
| POST | `.../pulls/{number}/comments` | reader | Body `{body}`. 201 `{comment, mentioned_users}` |
| PATCH / DELETE | `.../pulls/{number}/comments/{commentId}` | comment author or writer | PATCH returns `{comment, mentioned_users}`. |
| POST | `.../pulls/{number}/reviews` | reader | Body `{state, body, inline_comments: [...]}` with `state` in `approved`, `changes_requested`, `commented`. Each inline item is `{path, side, line, start_line?, body, reply_to_id?}`. 201 `{review, inline_comments, mentioned_users}`. When the repo requires approvals, `approved` and `changes_requested` from a non-eligible user give 403. |
| POST | `.../pulls/{number}/inline-comments` | reader | Body `{path, side, line, start_line?, commit_sha?, body, reply_to_id?}`. `side` is `left` or `right`. `commit_sha` defaults to the PR's current head. 201 `{"inline_comment"}` |
| PATCH | `.../pulls/{number}/inline-comments/{commentId}` | see notes | Body `{body?, resolved?}`. Editing the body needs comment author or writer. Changing `resolved` also allows the PR author. |
| DELETE | `.../pulls/{number}/inline-comments/{commentId}` | comment author or writer | Replies are deleted by cascade. |

`mentioned_users` lists the lowercase usernames of active users @mentioned in the returned text: the whole thread for the two GETs, or the one saved body for the others. Unknown and inactive names are left out. The web UI links only these names ([frontend markdown](../frontend/markdown.md)). Inline comments are shown as plain text, so their mentions are not listed. The rules are in [issues-and-pulls.md](issues-and-pulls.md#email-notifications).
| POST | `.../pulls/{number}/merge` | write | Optional body `{strategy, commit_title, commit_message, delete_branch, bypass_approvals}`. With required approvals on, unmet approvals give 409. `bypass_approvals` is owner only when approvals are unmet (403 otherwise). When approvals are met, the flag is ignored for everyone. `strategy` is `merge` (default), `squash`, or `rebase`. `{"pull"}` Protected branch rules on the base branch can refuse it with 403 (see below). |
| PUT | `.../pulls/{number}/labels` | author or writer | Body `{label_ids}`. |
| PUT | `.../pulls/{number}/assignees` | write | Body `{user_ids}`. Same rules as issue assignees. `{"assignees"}`. Emails newly added assignees. |
| PUT | `.../pulls/{number}/reviewers` | write | Body `{user_ids}`. Replaces the set and returns `{reviewers}`. 400 if a newly requested ID is not an active owner or write collaborator, or is the PR author. Existing reviewers are not checked again, so an ineligible one can always be kept or removed. 409 if the PR is not open. Emails newly added reviewers. |

Merge errors: 403 `branch "main" is protected: updating this branch is not allowed` (`restrict_updates`) or `... merge commits are not allowed; use squash or rebase` (`require_linear_history` with the `merge` strategy, which is also the default) ([git.md](git.md#protected-branches)), 500 if the rules cannot be loaded, 409 `pull request is not open`, 409 `merge conflict`, 409 `ref changed concurrently, please retry`, 422 `this pull request has too many changed files to merge here; merge it locally and push the result` ([merge size limit](git.md#merge-size-limit); no branch moves and the PR stays open), 400 for an invalid strategy.

## Protected branches

All routes are owner only (`resolveRepo` with `requireOwner`). A private repo the viewer cannot read gives 404, an anonymous caller gets 401, a reader who is not the owner gets 403, and a PAT without `repo:write` gets 403. How rules work: [git.md](git.md#protected-branches).

A rule is `{id, branch, restrict_creations, restrict_updates, restrict_deletions, require_linear_history, block_force_pushes, require_pull_request, bypass_users, created_at, updated_at}`. `branch` is an exact branch name. `bypass_users` is a list of public users, never null.

| Method | Path | Notes |
| --- | --- | --- |
| GET | `/repos/{o}/{r}/branch-protections` | `{"branch_protections": [...]}` |
| POST | `/repos/{o}/{r}/branch-protections` | Body `{branch, ...options}`. Options left out default to `restrict_deletions`, `block_force_pushes`, and `require_pull_request` on, and the rest off. 201 `{"branch_protection"}`. 400 for a bad branch name, or `select at least one rule` when every option is off. 409 `this branch is already protected`. 422 `branch does not exist`. |
| PATCH | `/repos/{o}/{r}/branch-protections/{id}` | Any of the six options. A `branch` field is ignored, because a rule cannot change its branch. `{"branch_protection"}`. 400 `select at least one rule` if the result has every option off. |
| DELETE | `/repos/{o}/{r}/branch-protections/{id}` | `{"ok": true}` |
| POST | `/repos/{o}/{r}/branch-protections/{id}/bypass` | Body `{username}`. Adds the user to the rule's bypass list and returns `{"branch_protection"}`. The user must be active and have write access now, else 422 `user must have write access to this repository`. 404 for an unknown user. |
| DELETE | `/repos/{o}/{r}/branch-protections/{id}/bypass/{username}` | Returns `{"branch_protection"}`. 404 for an unknown user or a user who is not on the list. |

A rule ID that does not exist, belongs to another repo, or is not a number gives 404.

## Attachments

| Method | Path | Auth | Notes |
| --- | --- | --- | --- |
| POST | `/repos/{o}/{r}/attachments` | reader, rate limited | `multipart/form-data` with a `file` field. 201 `{id, filename, url, content_type, size_bytes}`. `url` is `/api/v1/attachments/<id>`. 413 `file exceeds 10MB limit` or `upload exceeds maximum size` when the file is too big, and 413 `attachment quota exceeded: each user may store at most N bytes of attachments` when the upload would take the user over `GITLY_ATTACHMENT_QUOTA`. |
| GET | `/attachments/{id}` | public (checks the repo) | Streams the file. See [issues-and-pulls.md](issues-and-pulls.md#attachments-apiattachmentsgo). |

## Dashboard

`GET /user/dashboard` is described in [issues-and-pulls.md](issues-and-pulls.md#dashboard).
