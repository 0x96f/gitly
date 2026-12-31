# Testing

Run everything:

```bash
make test-backend            # runs: cd backend && go test ./...
cd backend && go test ./...  # same thing
```

Run one test or package:

```bash
cd backend && go test ./internal/api -run TestAuthAdminCSRFAndInviteFlow
cd backend && go test ./internal/store -run TestParseFilterQuery -v
cd backend && go test ./internal/git
```

**Requirements.** Tests in `git`, `githttp`, `gitssh`, and `api` run the real `git` binary (clone, push, `merge-tree`, `archive`). No test calls `t.Skip` when it is missing. Use Git 2.40 or newer. `gitssh` and `api` tests also open local TCP listeners on `127.0.0.1`. No test needs network access, except the optional S3 integration test, which is skipped unless you point it at an S3 endpoint. Tests use `t.TempDir()` for files and `:memory:` SQLite in the `db` and `store` tests, so they leave nothing behind.

| File | What it covers |
| --- | --- |
| `internal/backup/*_test.go` | Restore onto empty and existing data, an archive made by the real `deploy/backup.py`, hostile archives, orphan and lock cleanup, schema versions, swap rollback, and crash recovery |
| `internal/auth/auth_test.go` | Argon2id hash and verify, token generation and hashing, SSH key parsing and fingerprints, username and repo-name validation, rate limiter windows, `CheckCSRF` cases |
| `internal/config/config_test.go` | Default values, env overrides, email settings and provider selection, `EnsureDirs` permissions |
| `internal/storage/*_test.go` | `ValidateKey` (including hostile keys), the local store (Put, Open, Delete, List, file mode, atomic write), and an optional S3 integration test that runs only when an S3 endpoint is configured through environment variables (see the test file) |
| `internal/mail/mail_test.go` | Cloudflare and Resend request shapes against an `httptest` server, error and retry handling, the idempotency key reused on retry, capped hostile replies, a hostile from name, header-injection and bad-address rejection, queue behavior (drain, full queue, close, disabled), HTML escaping in templates, and the auth email texts |
| `internal/db/db_test.go` | `Open` and migrations (idempotent, recorded in `schema_migrations`, file modes), check constraints, `NOCASE` uniqueness, and cascades |
| `internal/git/engine_test.go` | `ValidateRef` and `ValidateRelPath`. `TestBranchExists` (exact branch match, a tag with the same name does not count). Init, browse, README, languages, and archive. Fork, `SyncPRHead`, `Compare`, mergeability, and the three merge strategies. The helper `commitFilesToRepo` builds commits in a bare repo through a temp clone. |
| `internal/githttp/handler_test.go` | Smart HTTP with a `mockBackend`: anonymous and authenticated clone and push, private repo 401 and 404 behavior, read-only PAT, unknown service, bad credentials, gzip bodies, `info/refs` header, and `OnPush` calls |
| `internal/gitssh/server_test.go` | Host key generation and reuse, `parseGitCommand` cases, and an end-to-end SSH server with a mock backend (clone, push, unauthorized push, unknown key, shell and invalid command rejection) |
| `internal/store/notifications_test.go` | Creator auto-watch (repos and forks), watch toggles, and notification recipients: participants, watchers, the actor left out, inactive users, and lost access on private repos |
| `internal/store/store_test.go` | External test package (`store_test`). Users, invite and reset link claims, sessions, SSH keys, PATs, repo isolation, stars and forks, shared numbering, labels and filter queries, PRs, reviews, inline comments, merge, attachments, pinned repos, profile README, and `ParseFilterQuery` |
| `internal/api/api_test.go` | Full HTTP flows through `httptest`: auth, admin, CSRF, and invite flow; private repo isolation, collaborators, and attachments; issues, stars, forks, cross-fork PRs; merge and rebase strategies and SSH keys; pinned repos on the profile; profile README |
| `internal/api/notify_test.go` | Every issue and PR email event and its recipients, edits that must not send email, unwatching, private repo access for watching and email, admin create with email off, and the forgot password flow (identical replies, cooldown, newest link wins, session sign-out, expired links, inactive users) |
| `internal/api/step_up_test.go`, `internal/store/step_up_test.go` | Factor proof for two-factor settings, the shared password and failed-code limits, and dead or foreign challenges. In the store: old setups ending, session confirm, sign-out on promotion, and `SetUserEmail` |
| `internal/api/admin_two_factor_test.go` | Admin confirm, the required second factor, the setup-only session, and Git HTTP refusing admin passwords |
| `internal/db/migrations_test.go` | Migrations 011 and 012 on existing rows |
| `internal/api/security_test.go` | Path traversal, symlinks, and flag injection in Git endpoints and SSH exec. Private repo non-disclosure for guests, other users, and non-collaborator admins. CSRF variants. Invite single-use and expiry. Disabled-user lockout across session, PAT, Basic auth, and SSH. Read-only PAT rejection on all mutating routes. Upload and download hardening. File modes and default bind addresses. |
| `internal/api/atomic_test.go` | Merge and default-branch changes leave the database or Git unchanged when the other side fails. Repo delete moves files aside and restores them when the database delete fails |
| `internal/api/onpush_errors_test.go` | `OnPush` logs store and Git errors, and sets `HEAD` back when saving an adopted default branch fails |
| `internal/api/maintenance_test.go` | The cleanup job (expired sessions and links, trash sweep), the size backfill, and the maintenance loop running at start and stopping on `Stop` |
| `internal/api/repo_limits_test.go` | Per-repo and per-owner push limits, collaborator pushes counting against the owner, delete-only pushes on a full repo, fork 413 responses, and the push limit that `ResolveRepoAccess` returns |
| `internal/api/login_timing_test.go` | A login with no usable account runs one password check, over REST and Git HTTP Basic |
| `internal/api/forgot_background_test.go` | Forgot password replies before its lookup runs, sends one email after it runs, and drops jobs past the cap |
| `internal/store/cleanup_test.go` | `DeleteExpiredAuthRecords`: which sessions, links, and challenges are deleted and which are kept |
| `internal/store/apply_test.go` | `...Then` methods run `apply` inside the transaction, and roll back when `apply` fails |
| `internal/store/repo_size_test.go` | Saving and reading `disk_size`, listing repo IDs for the size backfill, and `RepoExists` |
| `internal/git/size_test.go` | `RepoSize` on a real repo and the `git count-objects -v` parser |
| `internal/git/changecount_test.go` | The changed file count against `git diff-tree`, the diff and merge file limits, tree bombs and empty folder bombs, malformed and missing trees, merge commit diffs against the first parent, criss-cross merge bases, and ignored replace refs |
| `internal/git/process_test.go` | `GraceContext` and `StopGracefully` (SIGTERM, then SIGKILL, for the whole process group), and no ref lock left after a canceled git |
| `internal/api/diff_files_cap_test.go` | A tree bomb pull request over the API (diff routes answer 200 with `files_truncated`, merge answers 422), and a pull request over the diff limit that still merges |
| `internal/api/shutdown_push_test.go` | `BeginShutdown` on the API server stops a Git HTTP push that hangs in a hook |
| `internal/api/onpush_shutdown_test.go` | `BeginShutdown` cuts a hanging `OnPush` short, whether it began before or during it, leaves no ref lock, and logs the PRs that were not synced |
| `cmd/gitly/shutdown_test.go` | The HTTP and SSH servers stop at the same time with the same deadline, and `shutdownTimeout` is below `stop_grace_period` in both compose files |
| `internal/githttp/push_disconnect_test.go`, `internal/gitssh/push_disconnect_test.go` | A push whose client disconnects still finishes, a push stopped after the grace leaves no ref lock, a disconnect mid-pack changes no ref, and shutdown stops a blocked push. Over SSH, `Shutdown` also returns at its deadline when `OnPush` is stuck |
| `internal/git/trash_test.go` | `TrashRepo`, `RestoreRepo`, `PurgeTrash`, and `SweepTrash` on real directories, and hostile trash paths |
| `internal/limit/limit_test.go` | Per-key and total caps, releasing twice, dropping idle keys, concurrent use, and `IPKey` with odd and hostile addresses |
| `internal/githttp/limits_test.go`, `internal/gitssh/limits_test.go` | Push size, idle timeout, and concurrency caps. Over HTTP: the gzip bomb, caps per user, per anonymous IP (with a spoofed `X-Forwarded-For`), and for all anonymous requests. Over SSH: the command timeout, caps on sessions, connections, and commands per user, and `Accept` errors. On both, a push whose client is gone keeps its slot |
| `internal/githttp/push_limit_test.go`, `internal/gitssh/push_limit_test.go` | The push limit as `receive.maxInputSize` over each transport, and the body cap on Git HTTP |
| `internal/protect/protect_test.go` | `IsZeroID`, `Rule.Any`, `ValidateBranch` (including glob characters and hostile names), the `Check` cases for each option and update type, `CheckMerge` (`restrict_updates`, linear history by strategy), rule JSON round trip, and hostile `DecodeRules` input |
| `internal/protect/hook_test.go` | `RunPreReceive` against a real repo, the rules env var (unset, unreadable), malformed stdin, non-hex IDs in the git history checks, ignored replace refs, `InstallHook` (symlink, replacing an existing path), and `IsHookInvocation` |
| `internal/store/branch_protections_test.go` | Rule create, list, update, and delete, duplicate branches, rules with no option on, the schema `CHECK` constraints on options (`TestBranchProtectionsSchemaRejectsBadOptions`), rules of another repo returning not found, the bypass list, and cascade on repo delete |
| `internal/api/branch_protections_test.go` | The branch protection endpoints as owner (defaults, `select at least one rule`, `branch does not exist`), access control (anonymous, reader, non-owner, private repo, read-only PAT), hostile input, and the bypass list including the write access check |
| `internal/api/merge_protected_test.go` | Merging with `delete_branch` keeps a head branch that is protected for the merger, and `TestMergeRespectsBaseBranchRules` (`restrict_updates` and linear history refuse a merge, bypass users and squash still merge, `base_branch_rules` on the pull request) |
| `internal/api/protected_push_test.go` | Real pushes through the API server over HTTP: force push and delete rejected, require pull request, restrict creations, restrict updates, linear history (`TestProtectedBranchRestrictCreationsHTTP`, `...RestrictUpdatesHTTP`, `...LinearHistoryHTTP`), bypass users, fail closed with no hooks dir, and the `PushRules` that `ResolveRepoAccess` returns |
| `internal/githttp/protected_push_test.go` | The pre-receive hook over Git HTTP with a mock backend: rejected pushes and messages, fail closed with no hooks dir, a clean git environment, server env rules not weakening protection, and replace refs that cannot bypass a rule or hide missing objects |
| `internal/gitssh/protected_push_test.go` | The same over SSH: rejected pushes, `TestLinearHistoryPushSSH`, fail closed with no hooks dir, an `env` request that cannot set the rules, and a clean git environment with replace refs off |

**Hook binary in tests.** The `api`, `githttp`, and `gitssh` test packages each have a `TestMain` (in `main_test.go`). When the test binary is started through a symlink named `pre-receive`, it runs `protect.RunPreReceive` instead of the tests. Protected branch tests use `protect.InstallHook` to make that symlink, so git runs the test binary as the hook, as it runs the gitly binary in production.

**Shared helpers.** Test helpers are local to each package (there is no shared test package). In `internal/api` (package `api_test`):

- `newTestEnv(t)` builds a temp data dir, config, a file DB in that dir (via `db.Open`), store, engine, `api.Server`, and an `httptest.Server`. Email goes to `env.mailbox`, an in-memory recorder. `newTestEnvWithMail(t, false)` builds the same with email off. Call `env.mailer.Wait()` before checking queued notifications.
- `env.linkToken(addr)` pulls the setup token out of the newest invite or reset email. `client.claimLink(token)` opens it and returns the ticket, and `client.completeSetup(ticket, password)` sets the password.
- `env.createAdmin(username, email, password)` creates an admin directly through the store.
- `client.signInAdmin(id, pw)` signs an admin in with both factors, and `client.loginAdmin(id, pw)` also confirms the session so it can change users (`client.confirmAdmin(pw)`). Use `client.gitToken()` for Git over HTTP, which refuses admin passwords. These are in `admin_helpers_test.go`.
- `env.newClient()` returns an `apiClient` with a cookie jar. `client.do(method, path, body, headers)` sends JSON and adds `X-Gitly-CSRF: 1` on mutating methods (pass a header with an empty value to remove it). `client.login(id, pw)` signs in. Set `client.bearer` for PAT calls.
- `runGitCmd(t, dir, args...)` runs git with a clean environment and fixed author.
- `api.WithBackgroundHook(hook)` is an `api.Option`, defined in `background_export_test.go` (package `api`, so only tests see it). Every background job calls `hook` before it starts, so a test can hold jobs back until it closes a channel. `gatedEnv` in `forgot_background_test.go` does this.
- `transport.SetOnPushShutdownGrace(d)`, defined in `onpush_shutdown_export_test.go`, lowers the 5 seconds `OnPush` gets after shutdown began.
- `atomic_test.go` and `onpush_errors_test.go` open a second handle with `db.Open(env.cfg.DBPath())` and create a trigger that aborts one write (`RAISE(ABORT, ...)`). A store write then fails while the Git side of the same request runs normally. Use this to make a store step fail partway through a handler.
- In `security_test.go`: `createUserViaAdmin` (creates the user, then sets the password through the invite email), `generateSSHKeyPair`, `startTestSSHServer`, `validPNGBytes`, `uploadRawFile`.

In `internal/store` tests, `newTestStore(t)` opens `:memory:` through `db.Open`, and `mustCreateUser` inserts a user with a dummy hash.

## Writing new tests

- Package style: `internal/api` and `internal/store` tests are external packages (`api_test`, `store_test`), so they only use exported APIs. The `auth`, `config`, `db`, `git`, `githttp`, and `gitssh` tests are in the same package as the code.
- For new HTTP endpoints, add a case to the closest existing flow in `api_test.go`, or a new `Test...` that starts with `newTestEnv`. Cover success, anonymous, a user with no access to a private repo (expect 404), and a read-only PAT on mutating routes (expect 403).
- For new store methods, use `newTestStore` (in-memory SQLite) and check error sentinels with `errors.Is`.
- For Git engine changes, build real commits with `commitFilesToRepo` and add a hostile ref or path case.
- Tests that need a transport backend use small mocks (`mockBackend` in `githttp`, `mockSSHBackend` in `gitssh`) instead of the real store.

