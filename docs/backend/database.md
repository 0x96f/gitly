# Database and store

## Opening the database (`db/db.go`)

- Driver: `modernc.org/sqlite` registered as `"sqlite"`.
- `SetMaxOpenConns(1)`, `SetMaxIdleConns(1)`, connection lifetime unlimited. One connection means writes are serialized and the connection-scoped pragmas stay set.
- Pragmas, run once at open: `journal_mode=WAL`, `foreign_keys=ON`, `busy_timeout=5000`, `synchronous=NORMAL`.
- `":memory:"` and `file:` paths are accepted (tests use `:memory:`). File paths get their parent directory created (0700) and the DB file plus `-wal` and `-shm` chmodded to 0600.

**Single-connection rule.** Because there is only one connection, you must not run a second query while a `*sql.Tx` or an open `*sql.Rows` is still in use on the same `Store`. It will wait for the connection forever. Existing code follows these patterns:

- Inside a transaction, use `tx.ExecContext` and `tx.QueryRowContext` only. (`NextItemNumber` takes a `*sql.Tx` for this reason.)
- Finish iterating (or close) one `Rows` before starting the next query. Hydration helpers such as `hydrateIssues` run their queries one after another.
- Call `s.getIssueByID`-style reload helpers only after `tx.Commit()`.
- Inside the `apply` callback of a `...Then` method, do not call the store at all ([below](#store-methods-that-also-change-git)).

## Store methods that also change Git

Some writes must match a Git change made in the same step. A PR merge moves the base branch, and a repo update points `HEAD` at a new default branch. `Store.UpdateRepoThen` and `Store.MarkPullRequestMergedThen` take an `apply func() error`. The store runs it inside the transaction, right before `Commit`. The plain methods (`UpdateRepo`, `MarkPullRequestMerged`) call the `...Then` version with a nil `apply`.

- `apply` runs only after the database write succeeds. A missing row, a name conflict, a PR that is not open, or an unmet approval gate or refused bypass in `MarkPullRequestMergedThen` never reaches Git.
- If `apply` returns an error, the transaction rolls back and the error wraps `apply`'s error. The caller must make sure a failed `apply` leaves Git unchanged.
- If the commit fails after `apply` succeeded, the error wraps `ErrCommitFailed`. The caller must undo what `apply` did. The API does this: it moves the branch or `HEAD` back, and logs it if that fails (`api/pulls.go`, `api/repos.go`).
- `apply` must not call the store. The transaction holds the only connection ([single-connection rule](#opening-the-database-dbdbgo)), so the call would wait forever.

Callers handle the errors like this:

| Error from `...Then` | Meaning | API response |
| --- | --- | --- |
| `apply` error, from Git | Transaction rolled back, DB unchanged | Merge: the Git error (for example 409). Repo update: 500 `failed to update git HEAD` |
| `ErrCommitFailed` | Git changed, DB did not. The caller then undoes the Git change | Store error (500). The undo is attempted first, and a failed undo is logged |
| Store error | Transaction rolled back, Git was not called | Store error (403, 404, 409, and so on) |

## Cleanup

`store.DeleteExpiredAuthRecords` deletes sign-in records that can never be used again, in one transaction. `api.RunMaintenance` calls it at startup and every hour ([background work](architecture.md#background-work)). It deletes:

- Sessions whose `expires_at` has passed, or whose `last_seen_at` is at or before now minus `GITLY_SESSION_IDLE_TIMEOUT`.
- Invite and reset links created more than 24 hours ago that are used, or unclaimed and expired, or claimed with an expired setup ticket (`claim_expires_at`). A claimed link stays valid until its ticket expires, even after `expires_at`, so claimed links are judged by `claim_expires_at` only. The 24 hours keep recent reset rows for the forgot-password cooldown (`HasRecentAuthToken`).
- Two-factor challenges that expired more than 24 hours ago. The rows stay for a day so the failed-code limit still counts them ([security.md](security.md#two-factor-sign-in)). Challenges are also cleaned up when a new one is created.

The same job also clears the pending password of expired reset challenges, and sweeps repository trash ([git.md](git.md#repository-delete-and-trash)). The log lines are listed in [architecture.md](architecture.md#background-work).

## Migrations

- Files are `backend/internal/db/migrations/NNN_name.sql`, embedded with `//go:embed migrations/*.sql`.
- `db.Migrate` creates `schema_migrations(version TEXT PRIMARY KEY, applied_at TEXT)`, lists the embedded `.sql` files, sorts them by file name, and skips those already recorded.
- Each file runs in its own transaction together with the insert into `schema_migrations`. A failure rolls back that file and stops startup.
- The version string is the file name (for example `001_initial.sql`).
- `gitly restore` migrates an older backup and refuses one from a newer Gitly ([restore](../deployment.md#restore-a-backup)).

Rules for new migrations:

1. Add a new file with the next number, for example `002_add_thing.sql`. Zero-pad so that string sorting matches numeric order.
2. Never edit a migration that may have run on someone's database. Fix mistakes with a new migration.
3. Write plain SQL that works in one `Exec` call. Foreign keys are on, so order table changes with that in mind.
4. Add or update a test in `db/db_test.go` if you add constraints or cascades.

## Schema overview

Most tables are in `001_initial.sql`. `002_notifications.sql` adds `watches` and the link-claim columns on `invite_tokens`. `003_pr_approvals.sql` adds the PR approval settings. `004_two_factor.sql` adds the two-factor tables. `005_user_avatars.sql` adds `users.avatar_key`. `006_pinned_repos.sql` adds `pinned_repos`. `007_profile_readme.sql` adds `users.profile_readme`. `008_attachments_uploader_index.sql` adds an index on `attachments.uploader_id`. `009_repo_disk_size.sql` adds `repositories.disk_size`. `010_protected_branches.sql` adds `protected_branches` and `protected_branch_bypass`. `011_two_factor_step_up.sql` rebuilds `two_factor_challenges` to allow the `step_up` purpose, keeping every row. `012_session_confirmation.sql` adds `sessions.confirmed_until` and deletes the sessions of admins who have no two-factor method on. Timestamps are `TEXT` (see conventions below).

**Accounts and credentials**

| Table | Purpose | Notes |
| --- | --- | --- |
| `users` | Accounts | `username` and `email` are `UNIQUE COLLATE NOCASE`. `role` is `CHECK` in (`admin`, `user`). `password_hash` is nullable (invited users have none until setup). `is_active` is a 0/1 int. `must_change_password` is an unused 0/1 column that the API never returns. `avatar_key` is the storage key of the user's avatar, or NULL for none. It is `json:"-"`; the API exposes `avatar_url` instead. `profile_readme` is the user's profile README Markdown (`TEXT NOT NULL DEFAULT ''`). It is not part of the `User` JSON. Read it with `GetProfileReadme` and write it with `SetProfileReadme`. |
| `invite_tokens` | One-time invite and password reset links | `kind` is `CHECK` in (`invite`, `reset`). Stores `token_hash` only. Opening a link sets `claimed_at`, `claim_hash` (hash of the setup ticket, unique when set), and `claim_expires_at`. `used_at` is set when the password is saved, or when a newer link revokes this one. Cascade on user delete. Dead rows are deleted by the [cleanup job](#cleanup). See [security.md](security.md#invite-setup-and-reset). |
| `sessions` | Web sessions | Stores `token_hash` only. `expires_at`, `last_seen_at`. `confirmed_until` is set by [admin confirm](security.md#admin-confirm), and NULL means not confirmed. Cascade on user delete. Expired or idle rows (no use within the idle timeout) are deleted by the [cleanup job](#cleanup). |
| `ssh_keys` | User SSH public keys | `fingerprint` is globally `UNIQUE` (the same key cannot be on two accounts). |
| `user_two_factor` | Two-factor settings, one row per user | Primary key `user_id`, cascade on user delete. `totp_secret` and `totp_pending_secret` are AES-GCM ciphertext (`auth.SecretBox`, context `totp:<user id>`), never plaintext. `totp_enabled_at` and `email_enabled_at` are set when a method is on. `totp_last_step` is the newest accepted TOTP time step; `AdvanceTOTPStep` only moves it forward, so a code cannot be used twice. No row means everything is off. |
| `two_factor_recovery_codes` | Single-use recovery codes | SHA-256 of the normalized code only. `used_at` is set when used. Cascade on user delete. |
| `two_factor_challenges` | Second sign-in step, email enrollment, and step-up | `token_hash` unique. `purpose` is `CHECK` in (`login`, `reset`, `email_enroll`, `step_up`). A `step_up` challenge proves a factor for a signed-in user and never signs anyone in. Holds the hash of the current email code (bound to the token hash), its expiry, `email_sent_at`, `attempts`, `expires_at`, and `used_at`. A `reset` challenge also holds `pending_password_hash` and `pending_display_name` from the reset form; they are applied when it is passed and cleared when it is used or has expired. `attempts` and `used_at` of rows that expire within the last 15 minutes or later feed the per-user limit on failed codes, so when a new challenge is created, only rows that expired more than a day ago are deleted. Index on (`user_id`, `expires_at`). Cascade on user delete. See [security.md](security.md#two-factor-sign-in). |
| `personal_access_tokens` | PATs | `token_hash` unique, `token_prefix` (first 12 chars) for display, `scopes` is a comma-separated string, `expires_at` nullable. |

**Repositories**

| Table | Purpose | Notes |
| --- | --- | --- |
| `repositories` | Repos | `UNIQUE(owner_id, name)`, `name` is `NOCASE`. `owner_id` cascades on user delete. `forked_from_id` is `ON DELETE SET NULL`. `next_item_number` is the shared issue/PR counter. `require_approvals`, `required_approval_pct` (`CHECK` 1 to 100), `allow_author_review`, and `record_approval_bypass` hold the PR approval settings. `stars_count` and `forks_count` are denormalized counters kept in sync by the store. `disk_size` is the repo's last measured size in bytes, from migration 009. It is `0` until the repo is measured ([Repository size limits](git.md#repository-size-limits)). |
| `repo_collaborators` | Per-repo access | Primary key `(repo_id, user_id)`. `permission` is `CHECK` in (`read`, `write`). |
| `stars` | Stars | Primary key `(user_id, repo_id)`. |
| `pinned_repos` | Repos a user pins to their profile | Primary key `(user_id, repo_id)`, `UNIQUE(user_id, position)`. `position` starts at 0 and sets the display order. Cascade on user and repo delete. `SetPinnedRepos` replaces all of a user's pins in one transaction, allows at most `MaxPinnedRepos` (6), and accepts only repos the user owns. `ListPinnedRepos` also filters on `owner_id`, so a pin for a repo the user no longer owns is not shown. |
| `watches` | Who gets email about a repo | Primary key `(user_id, repo_id)`. Cascade on user and repo delete. A repo's creator watches it from the start (`CreateRepo`, including forks). The migration made every existing owner watch their repos. |
| `protected_branches` | Protected branch rules | `UNIQUE(repo_id, branch)`: one rule per branch, exact name, no globs. Six option columns (`restrict_creations`, `restrict_updates`, `restrict_deletions`, `require_linear_history`, `block_force_pushes`, `require_pull_request`), each a 0/1 int with `CHECK (... IN (0, 1))`. The store requires at least one option on. Cascade on repo delete. See [git.md](git.md#protected-branches). |
| `protected_branch_bypass` | Users who skip one rule | Primary key `(rule_id, user_id)`, with an index on `user_id`. Cascade on rule and user delete. |
| `labels` | Per-repo labels | `UNIQUE(repo_id, name)`, `NOCASE`. `color` is 6 hex digits without `#`. |
| `attachments` | Uploaded files metadata | `id` is a TEXT UUID. Cascade on repo delete. `handleDeleteRepo` also deletes the stored objects, best effort. |

**Issues and pull requests**

| Table | Purpose | Notes |
| --- | --- | --- |
| `issues` | Issues | `UNIQUE(repo_id, number)`. `state` is `CHECK` in (`open`, `closed`). `author_id` has no cascade. |
| `issue_comments`, `issue_labels`, `issue_assignees` | Children of issues | Cascade on issue delete. |
| `pull_requests` | PRs | `UNIQUE(repo_id, number)`. `state` is `CHECK` in (`open`, `closed`, `merged`). `head_repo_id` is `NOT NULL` with no cascade. Stores `base_sha`, `head_sha`, `merge_commit_sha`, `merge_strategy`, and `approvals_bypassed_by_id` (set when an owner merged without the required approvals). |
| `pr_reviewers` | Requested reviewers | Primary key (`pr_id`, `user_id`). Has `requested_by_id`, `auto_added`, `created_at`. Cascades on PR or user delete. |
| `pr_comments`, `pr_reviews`, `pr_inline_comments`, `pr_labels`, `pr_assignees` | Children of PRs | Cascade on PR delete. `pr_reviews.state` is `CHECK` in (`approved`, `changes_requested`, `commented`). `pr_inline_comments.side` is `CHECK` in (`left`, `right`). `review_id` is `ON DELETE SET NULL`. `reply_to_id` self-references with `ON DELETE CASCADE`, so deleting a comment deletes its replies. |

Delete behavior to remember:

- Deleting a repository row cascades to collaborators, stars, pins, labels, issues (and their children), PRs where `repo_id` is that repo, and attachments rows.
- `Store.DeleteRepo` does extra work in one transaction. First it repoints PRs in other repos whose `head_repo_id` is the deleted repo to their own base repo (`head_repo_id = repo_id`), because `head_repo_id` is `NOT NULL` with no cascade. Then it deletes the repo's own PRs, then the repo row. Finally it decrements the upstream `forks_count` (never below 0).
- Nothing in the code deletes users. The `ON DELETE CASCADE` on `users` exists in the schema and is exercised only by `db_test.go`.

## Store conventions

`store.Store` (`store/store.go`) holds only a `*sql.DB`. Every method takes `context.Context` first.

**Sentinel errors.** `ErrNotFound`, `ErrConflict`, `ErrForbidden`, `ErrInvalidInput`. Store methods return either the bare sentinel or `fmt.Errorf("%w: human message", ErrX)`. Other errors are wrapped with context and are treated as server errors.

`api/server.go` `writeStoreError` maps them:

| Store error | HTTP status | Body message |
| --- | --- | --- |
| `ErrNotFound` | 404 | `not found` |
| `ErrConflict` | 409 | text after the first `": "` of the error (via `cleanStoreErrMsg`), else `conflict` |
| `ErrInvalidInput` | 400 | same rule, else `invalid input` |
| `ErrForbidden` | 403 | text after the first `": "` of the error (via `cleanStoreErrMsg`), else `forbidden` |
| anything else | 500 | `internal server error` |

So the text after `"%w: "` is shown to API clients. Keep it safe and readable, and do not put internal details there.

**Constraint helpers.** `isUniqueConstraintErr`, `isForeignKeyErr`, `isCheckConstraintErr` match on the driver's error text. Typical use is mapping a unique violation to `ErrConflict` and a foreign-key violation to `ErrNotFound` or `ErrInvalidInput`.

**Timestamps.** Stored as UTC strings in RFC 3339 format (`time.RFC3339`, for example `2026-01-02T15:04:05Z`) from `nowUTC()` or `formatTimeUTC()`. Comparisons such as `expires_at > ?` are plain string comparisons and work because the format is fixed-width UTC. Do not store other formats. The migration runner also writes `applied_at` in RFC 3339 UTC.

**Public vs private user fields.** `store.User` has `Email`, `PasswordHash`, `PendingSetup` (admin-only, true when there is no password hash). `PasswordHash` and the unused `MustChangePassword` are `json:"-"`. `scanUser(sc, includePrivate)` fills the private fields only when `includePrivate` is true. Queries that embed users in other objects (issue authors, repo owners, collaborators, stargazers) select only public columns. `store_test.go` has `assertNoEmailInJSON` to guard against leaks. Follow this pattern when you add a model that embeds a user.

**Pagination.** `normalizePagination(page, perPage)` clamps `page >= 1`, default `perPage` 30, max 100. The API layer's `parseQueryInt` falls back to the default for missing, non-numeric, or non-positive values.

**LIKE search.** `escapeLike` lowercases and escapes `%`, `_`, and `\`. Queries use `LOWER(col) LIKE ? ESCAPE '\'`.

**Per-repo issue and PR numbers.** Issues and PRs share one counter, `repositories.next_item_number`. `Store.NextItemNumber(ctx, tx, repoID)` runs inside the creating transaction:

```sql
UPDATE repositories SET next_item_number = next_item_number + 1
WHERE id = ? RETURNING next_item_number - 1
```

So the first item in a repo is `#1`, and an issue and a PR never share a number. `CreateIssue` and `CreatePullRequest` allocate the number and insert the row in the same transaction. If that transaction rolls back, the counter update rolls back too, so numbers have no gaps from failed creates.

## `store/query.go`: filter query parsing

`ParseFilterQuery(q)` parses the `q` query parameter used by the issue and PR list endpoints. It is a small, GitHub-style search syntax.

- Tokens split on whitespace. Quotes (`"` or `'`) keep text together, including `label:"good first issue"`. A backslash can escape the quote character or another backslash.
- `is:open`, `is:closed`, `is:merged`, `is:all` set the state. Other `is:` values are ignored.
- `label:<name>` (repeatable, all must match), `assignee:<username>` (repeatable, all must match), `author:<username>` (last one wins).
- Anything else, including unknown `key:value` tokens and quoted phrases, becomes a free-text term. Each term must appear in the title or body (case-insensitive substring).
- Limits keep one request from causing unbounded SQL work. The parser reads only the first 512 bytes of `q`. It keeps at most 10 free-text terms (deduplicated, case-insensitive), 10 labels, and 10 assignees. Each term is cut to 256 bytes. Cuts never split a UTF-8 character. Extra tokens are ignored without an error.
- `IssueFilterFromQuery` and `PRFilterFromQuery` convert the result to `IssueFilter` and `PRFilter`.
- With no `is:` token (or `is:all`) the list includes all states. Issues treat only `open` and `closed` as state filters; PRs also accept `merged`. A PR query with `is:merged` and an issue query with `is:merged` therefore behave differently: the issue query ignores the state.
- The list endpoints also return per-state counts computed under all non-state filters, so tab counts stay correct while filtering.
