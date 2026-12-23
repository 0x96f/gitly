# REST API reference

Routes are registered in `backend/internal/api/server.go` `registerRoutes`, using Go 1.22+ `ServeMux` patterns (`"GET /api/v1/repos/{owner}/{repo}"`). Handlers are named `handle<Thing>` in the files listed in the [package map](architecture.md#package-map).

## Conventions

- Base path `/api/v1`. All bodies are JSON (`Content-Type: application/json; charset=utf-8`) except raw blobs, archives, attachment downloads, and the attachment upload (multipart).
- **Errors:** `{"error": "message"}` with the status codes below.
- **Success:** a JSON object. Single objects are wrapped by name (`{"repo": ...}`, `{"issue": ...}`). Lists use a plural name (`{"issues": [...]}`). Actions with no data return `{"ok": true}`.
- Mutating requests need the CSRF header unless they use Bearer-only auth (see [security.md](security.md)).
- Responses for paths that are not under `/api/v1/` and not `/healthz` or a Git path get a JSON `404 not found`. For unknown paths **under** `/api/v1/`, the response comes from Go's `ServeMux`, so unmatched routes and wrong methods produce its default plain-text 404 and 405, not the JSON error shape.
- Pagination: `page` (default 1) and `per_page` (default 30, max 100) on issue, PR, and commit lists.
- Auth column: **public** (anonymous OK, subject to repo visibility), **login** (any signed-in user), **reader** (can read the repo, signed in), **write** (owner or `write` collaborator), **owner**, **admin**.
- Any request that can mutate also needs `repo:write` if it uses a PAT.

| Status | Meaning |
| --- | --- |
| 400 | Invalid input or path value (`invalid issue number`, validation text) |
| 401 | `authentication required`, or bad login credentials |
| 403 | CSRF failure, missing permission, missing PAT scope |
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
| GET | `/auth/me` | public | `{"user": User}` or `{"user": null}` when signed out. Includes `email` and `must_change_password`. |
| POST | `/auth/login` | public, rate limited | Body `{identifier, password}` (username or email). Sets the session cookie. `{"user"}`. 401 `invalid credentials` for any failure, including inactive users and users with no password. |
| POST | `/auth/logout` | public | Deletes the session for the cookie and clears it. `{"ok": true}`. |
| POST | `/auth/setup/{token}/claim` | public, rate limited | Opens an invite or reset link and spends it. `{kind, username, email, display_name, ticket, expires_at}`. `kind` is `invite` or `reset`. 404 when the link is spent, expired, or unknown. See [security.md](security.md#invite-setup-and-reset). |
| POST | `/auth/setup` | public, rate limited | Body `{ticket, password, display_name?}`. Password at least 8. Sets the password, signs the user out everywhere, then signs them in here. `{"user"}`. 404 for a spent or expired ticket. |
| POST | `/auth/forgot-password` | public, rate limited | Body `{login}` (username or email). Always `{ok: true, message}`, whether or not the account exists. Emails a reset link to active accounts, at most once per 5 minutes. 400 when `login` is empty. |
| POST | `/auth/password` | login | Body `{current_password, new_password}`. `{"ok": true}`. |

## Admin (role `admin`)

| Method | Path | Notes |
| --- | --- | --- |
| GET | `/admin/users` | `{"users": [...]}` with private fields |
| POST | `/admin/users` | Body `{username, email, display_name?, role?}`. `role` defaults to `user`. Creates the user without a password and emails an invite link. 201 `{user, email_sent}`, plus `setup_url` only when `email_sent` is false. A `mode` other than `invite` gets 400: admins cannot set passwords. |
| PATCH | `/admin/users/{id}` | Body: any of `role`, `is_active`, `display_name`. Refuses to demote or deactivate the last active admin (400). Deactivating deletes the user's sessions. `{"user"}`. |
| POST | `/admin/users/{id}/reset` | No body. Deletes the user's sessions and emails a new link: an invite if the user has no password, otherwise a reset link. `{ok, email_sent}`, plus `setup_url` only when `email_sent` is false. |

## Current user and profiles

| Method | Path | Auth | Notes |
| --- | --- | --- | --- |
| PATCH | `/user/profile` | login | Body `{display_name}`. `{"user"}`. |
| GET | `/user/dashboard` | login | `{repos, starred, recent_issues, recent_prs}`. See [issues-and-pulls.md](issues-and-pulls.md#dashboard). |
| GET | `/user/ssh-keys` | login | `{"keys": [...]}`. `public_key` is blanked in responses. |
| POST | `/user/ssh-keys` | login | Body `{title, public_key}`. 201 `{"key"}`. 409 if the fingerprint exists. |
| DELETE | `/user/ssh-keys/{id}` | login | Only your own keys. |
| GET | `/user/tokens` | login | `{"tokens": [...]}` (metadata only) |
| POST | `/user/tokens` | login, rate limited | Body `{name, scopes: ["repo:read"|"repo:write"], expires_in_days?}`. 201 `{token, plaintext_token}`. The plaintext is shown only here. |
| DELETE | `/user/tokens/{id}` | login | Only your own tokens. |
| GET | `/users/search?q=` | login | Up to 20 active users, matching username or display name. Public fields only. |
| GET | `/users/{username}` | public | `{user, repos}`. `repos` is the user's public repos. When you view your own profile it also includes your private repos. The user object includes `email` only for yourself or when the viewer is an admin. |

## Repositories, collaborators, stars, forks

| Method | Path | Auth | Notes |
| --- | --- | --- | --- |
| POST | `/repos` | login | Body `{name, description, website, is_private, init_readme}`. Default branch is `main`. 201 `{"repo"}`. With `init_readme`, creates a first commit with `README.md`. If Git initialization fails, the DB row and disk dir are removed and the response is 500. |
| GET | `/repos/{owner}/{repo}` | public | `{"repo"}` (see model below) |
| PATCH | `/repos/{owner}/{repo}` | owner | Any of `name`, `description`, `website`, `is_private`, `default_branch`. Also `require_approvals`, `required_approval_pct`, `allow_author_review`, `record_approval_bypass` ([issues-and-pulls.md](issues-and-pulls.md#required-approvals)); `required_approval_pct` outside 1 to 100 gives 400. Changing the default branch checks the branch exists (if the repo is not empty) and updates `HEAD`. |
| DELETE | `/repos/{owner}/{repo}` | owner | Deletes the DB rows, then the bare repo. `{"ok": true}`. |
| GET | `/repos/{owner}/{repo}/collaborators` | reader | `{"collaborators": [{user, permission, created_at}]}` |
| POST | `/repos/{owner}/{repo}/collaborators` | owner | Body `{username, permission}` (`read` default, or `write`). Adds or updates. The owner cannot be added. `{"collaborator"}`. |
| DELETE | `/repos/{owner}/{repo}/collaborators/{username}` | owner | |
| PUT / DELETE | `/repos/{owner}/{repo}/watch` | login + can read | `{watching}`. Idempotent. Watchers get email about the repo's issues and pull requests ([issues-and-pulls.md](issues-and-pulls.md#email-notifications)). |
| PUT / DELETE | `/repos/{owner}/{repo}/star` | login + can read | `{starred, stars_count}`. Idempotent. |
| GET | `/repos/{owner}/{repo}/stars` | public | `{"users": [...]}` |
| POST | `/repos/{owner}/{repo}/fork` | login + can read | Optional body `{name}`. Without a name, tries `<name>`, `<name>-fork`, `<name>-fork-2` ... up to `-fork-20` and takes the first free one in your account. Copies visibility and default branch. 201 `{"repo"}`. |
| GET | `/repos/{owner}/{repo}/forks` | public | `{"forks": [...]}`, only forks the viewer can see |

**Repo model** (`store.Repo`): `id`, `owner` (public user), `name`, `description`, `website`, `is_private`, `default_branch`, `forked_from` (`{id, owner_username, name}` or null, hidden if the origin is private to the viewer), `stars_count`, `forks_count`, `open_issues_count`, `open_prs_count`, `viewer_starred`, `viewer_watching`, `viewer_can_write`, `viewer_is_owner`, `clone_https_url`, `clone_ssh_url`, `created_at`, `updated_at`. Clone URLs are computed from config in `Repo.PopulateCloneURLs`, never stored. There is no endpoint that lists or searches all repositories.

## Git browsing

All are GET and public (subject to visibility). `ref` is a branch, tag, or commit SHA and defaults to the repo's default branch. `path` is repo-relative. Refs and paths are validated by the Git engine ([git.md](git.md#validation)), and invalid values give 400.

| Path | Query | Response |
| --- | --- | --- |
| `/repos/{o}/{r}/overview` | `ref` | `{ref, default_branch, is_empty, entries, commits (5), branches, tags, counts{commits,branches,tags}, languages, readme}`. If `ref` is omitted and the default branch is missing, falls back to the HEAD branch, then the newest branch. An empty repo returns `is_empty: true` with empty lists. |
| `/repos/{o}/{r}/tree` | `ref`, `path` | `{ref, path, entries, readme}`. Entries are directories first, then files, each with `last_commit`. Empty repo: empty entries at root, 404 for other paths. |
| `/repos/{o}/{r}/blob` | `ref`, `path` | `BlobContent`: `{ref, path, name, size, lines, is_binary, content, truncated, last_commit}`. Binary files have no content. |
| `/repos/{o}/{r}/raw` | `ref`, `path` | Streams the file. Content type is sniffed with `http.DetectContentType`; anything that looks like HTML, XML, or SVG is served as `text/plain; charset=utf-8`. Adds `nosniff` and `Content-Security-Policy: sandbox`. |
| `/repos/{o}/{r}/commits` | `ref`, `path`, `page`, `per_page` | `{ref, commits, has_more}` |
| `/repos/{o}/{r}/commits/{sha}` | | `{commit, patch, files}` |
| `/repos/{o}/{r}/branches` | | `{"branches": [{name, sha, is_default, updated_at, subject}]}`, newest first |
| `/repos/{o}/{r}/tags` | | `{"tags": [{name, sha, message, created_at}]}`, newest first |
| `/repos/{o}/{r}/archive/{ref...}` | `format` = `tar.gz` (default) or `zip` | Streams the archive as an attachment. `ref` may contain slashes. The download name is `<repo>-<sanitized ref>.<format>`. |
| `/repos/{o}/{r}/compare` | `base` (default: default branch), `head` (required), `head_repo` (`owner/repo`, optional) | `{base_sha, head_sha, mergeable, conflict_files, commits, patch, files}`. `head_repo` allows cross-fork compare and must be readable by the viewer. |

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
| POST | `/repos/{o}/{r}/issues` | reader | Body `{title, body, label_ids, assignee_ids}`. 201 `{"issue"}`. Labels must belong to the repo. |
| GET | `/repos/{o}/{r}/issues/{number}` | public | `{issue, comments, mentioned_users}` (see below) |
| PATCH | `/repos/{o}/{r}/issues/{number}` | author or writer | Any of `title`, `body`, `state` (`open` or `closed`). Closing records `closed_by` and `closed_at`; reopening clears them. Returns `{issue, mentioned_users}`. |
| POST | `.../issues/{number}/comments` | reader | Body `{body}`. 201 `{comment, mentioned_users}` |
| PATCH / DELETE | `.../issues/{number}/comments/{commentId}` | comment author or writer | PATCH returns `{comment, mentioned_users}`. |
| PUT | `.../issues/{number}/labels` | author or writer | Body `{label_ids}`. Replaces the set. `{"labels"}` |
| PUT | `.../issues/{number}/assignees` | author or writer | Body `{user_ids}`. Replaces the set. `{"assignees"}`. User IDs only need to exist. They are not required to be collaborators. |

## Pull requests

| Method | Path | Auth | Notes |
| --- | --- | --- | --- |
| GET | `/repos/{o}/{r}/pulls` | public | Query `q`, `page`, `per_page`. `{pulls, counts: {open, merged, closed}, total}` |
| POST | `/repos/{o}/{r}/pulls` | reader | Body `{title, body, base_branch, head_branch, head_repo?, label_ids, assignee_ids}`. `head_repo` is `owner/repo` (default: same repo). The viewer must be able to read the head repo. Same-repo PRs need different base and head branches. Both branches must exist. 201 `{"pull"}` |
| GET | `/repos/{o}/{r}/pulls/{number}` | public | `{pull, comments, reviews, inline_comments, commits, mentioned_users}`. `pull.mergeable` is computed live for open PRs. `pull` also has `reviewers`, `approval_status`, and `approvals_bypassed_by` ([issues-and-pulls.md](issues-and-pulls.md#required-approvals)). |
| GET | `.../pulls/{number}/diff` | public | `{base_sha, head_sha, mergeable, conflict_files, patch, files, inline_comments}` |
| PATCH | `.../pulls/{number}` | author or writer | Any of `title`, `body`, `state` (`open` or `closed`). A merged PR cannot change state (409). Returns `{pull, mentioned_users}`. |
| POST | `.../pulls/{number}/comments` | reader | Body `{body}`. 201 `{comment, mentioned_users}` |
| PATCH / DELETE | `.../pulls/{number}/comments/{commentId}` | comment author or writer | PATCH returns `{comment, mentioned_users}`. |
| POST | `.../pulls/{number}/reviews` | reader | Body `{state, body, inline_comments: [...]}` with `state` in `approved`, `changes_requested`, `commented`. Each inline item is `{path, side, line, start_line?, body, reply_to_id?}`. 201 `{review, inline_comments, mentioned_users}`. When the repo requires approvals, `approved` and `changes_requested` from a non-eligible user give 403. |
| POST | `.../pulls/{number}/inline-comments` | reader | Body `{path, side, line, start_line?, commit_sha?, body, reply_to_id?}`. `side` is `left` or `right`. `commit_sha` defaults to the PR's current head. 201 `{"inline_comment"}` |
| PATCH | `.../pulls/{number}/inline-comments/{commentId}` | see notes | Body `{body?, resolved?}`. Editing the body needs comment author or writer. Changing `resolved` also allows the PR author. |
| DELETE | `.../pulls/{number}/inline-comments/{commentId}` | comment author or writer | Replies are deleted by cascade. |

`mentioned_users` lists the lowercase usernames of active users @mentioned in the returned text: the whole thread for the two GETs, or the one saved body for the others. Unknown and inactive names are left out. The web UI links only these names ([frontend markdown](../frontend/markdown.md)). Inline comments are shown as plain text, so their mentions are not listed. The rules are in [issues-and-pulls.md](issues-and-pulls.md#email-notifications).
| POST | `.../pulls/{number}/merge` | write | Optional body `{strategy, commit_title, commit_message, delete_branch, bypass_approvals}`. With required approvals on, unmet approvals give 409. `bypass_approvals` is owner only when approvals are unmet (403 otherwise). When approvals are met, the flag is ignored for everyone. `strategy` is `merge` (default), `squash`, or `rebase`. `{"pull"}` |
| PUT | `.../pulls/{number}/labels` | author or writer | Body `{label_ids}`. |
| PUT | `.../pulls/{number}/assignees` | author or writer | Body `{user_ids}`. |
| PUT | `.../pulls/{number}/reviewers` | author or writer | Body `{user_ids}`. Replaces the set and returns `{reviewers}`. 400 if a newly requested ID is not an eligible reviewer. Existing reviewers are not checked again, so an ineligible one can always be kept or removed. 403 if a user without write access removes a reviewer who has already approved or requested changes. 409 if the PR is not open. Emails newly added reviewers. |

Merge errors: 409 `pull request is not open`, 409 `merge conflict`, 409 `ref changed concurrently, please retry`, 400 for an invalid strategy.

## Attachments

| Method | Path | Auth | Notes |
| --- | --- | --- | --- |
| POST | `/repos/{o}/{r}/attachments` | reader, rate limited | `multipart/form-data` with a `file` field. 201 `{id, filename, url, content_type, size_bytes}`. `url` is `/api/v1/attachments/<id>`. |
| GET | `/attachments/{id}` | public (checks the repo) | Streams the file. See [issues-and-pulls.md](issues-and-pulls.md#attachments-apiattachmentsgo). |

## Dashboard

`GET /user/dashboard` is described in [issues-and-pulls.md](issues-and-pulls.md#dashboard).
