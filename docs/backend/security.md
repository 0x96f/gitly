# Auth and security model

## Credentials

| Credential | Format | Stored as | Lifetime | Where |
| --- | --- | --- | --- | --- |
| Session token | `gls_` + 32 random bytes, base64url | SHA-256 hex in `sessions.token_hash` | Ends 30 days after sign-in (`sessionDuration`), or after `GITLY_SESSION_IDLE_TIMEOUT` with no request (default 24 hours). An admin's [setup-only session](#admins-and-two-factor) ends after 1 hour (`setupSessionDuration`) | Cookie `__Host-gitly_session` when Secure, else `gitly_session`: HttpOnly, `SameSite=Lax`, path `/`. Secure if `GITLY_SECURE_COOKIES` is a valid boolean, else when `GITLY_PUBLIC_URL` starts with `https://` |
| Invite/reset link token | `gli_` (invite) or `glr_` (reset) + 32 random bytes | SHA-256 hex in `invite_tokens.token_hash` | Invite and admin reset 7 days (`inviteDuration`); forgot password 1 hour (`resetDuration`). Spent when first opened | Emailed. Returned in `setup_url` only when the email could not be sent |
| Setup ticket | `glt_` + 32 random bytes | SHA-256 hex in `invite_tokens.claim_hash` | 30 minutes (`setupTicketTTL`), single use | Returned by the claim endpoint; the setup page keeps it in memory |
| Personal access token | `glp_` + 32 random bytes | SHA-256 hex in `personal_access_tokens` | Optional `expires_in_days` (1 to 3650), else no expiry | `Authorization: Bearer ...` or HTTP Basic password |
| Two-factor challenge | `glc_` + 32 random bytes | SHA-256 hex in `two_factor_challenges.token_hash` | 10 minutes, 5 code attempts, single use | Returned by login, setup, email setup, and email step-up. The client sends it back with the code |
| TOTP secret | 20 random bytes, base32 | AES-256-GCM ciphertext in `user_two_factor` (key from `GITLY_SECRET_KEY`) | Until TOTP is turned off. Pending secrets last 15 minutes | Shown once during setup |
| Recovery code | `abcd-efgh-ijkl-mnop` (80 random bits) | SHA-256 hex in `two_factor_recovery_codes` | Single use | Shown once when TOTP is turned on or codes are regenerated |
| Email code | 6 digits | SHA-256 of the challenge token hash and the code, on the challenge row | 10 minutes | Emailed |
| Password | Argon2id (t=3, m=64 MiB, p=4, 32-byte key, 16-byte salt), PHC string | `users.password_hash` | n/a | Login, Basic auth. Failed checks are limited ([Rate limiting](#rate-limiting)) |

Details:

- `auth.GenerateToken(prefix)` returns the plaintext and its hash. Plaintext is shown to the user once and never stored. `auth.HashToken` is the SHA-256 hex.
- `auth.VerifyPassword` parses the PHC string and compares in constant time. It rejects unknown algorithms or versions.
- The minimum password length is 8 (checked in the API handlers and `main.go`, not in `auth`).
- Plaintext secrets are never in JSON models. `PersonalAccessToken.TokenHash` and `User.PasswordHash` are `json:"-"`. The PAT list returns only the 12-character `token_prefix`.
- Expired and idle sessions, and dead sign-in records, are deleted by the hourly cleanup job. Lookups already ignore them, so this only frees rows ([database.md](database.md#cleanup)).

## Request authentication (`api/middleware.go` `withAuth`)

Runs for every `/api/v1/*` request, after the CSRF check:

1. If the session cookie is present, hash it and look it up with `Store.GetSessionUser`. The cookie name is `__Host-gitly_session` when cookies are Secure, and `gitly_session` otherwise. In Secure mode the plain name is not read at all, so a sibling subdomain cannot plant a session. The lookup joins `users`, and requires `expires_at > now`, `last_seen_at` later than now minus `GITLY_SESSION_IDLE_TIMEOUT`, and `is_active = 1`. It sets `last_seen_at` to now only when the stored value is more than a minute old, so the idle clock can run up to a minute behind the last request. That write is best effort. If it fails, the error is logged and the request stays signed in. If valid, the request is a session request.
2. Otherwise, if `Authorization: Bearer <token>` is present, `Store.AuthenticatePAT("", hash)` checks the token hash, `is_active = 1`, and `expires_at` (null or in the future). It updates `last_used_at`. The user and scopes are put in the request context.
3. Otherwise the request is anonymous. Handlers decide whether that is allowed.

A session request has no PAT scopes, so it has full user access. Context keys are `ctxKeyUser`, `ctxKeyPATScopes`, and `ctxKeySessionHash` (the token hash of the cookie session). Read them with `currentUser(r)`, `currentPATScopes(r)`, and `currentSessionHash(r)`.

After this, `serveAPI` limits the session of an admin who still has to set up two-factor sign-in ([Admins and two-factor](#admins-and-two-factor)).

Disabling a user takes effect right away: `UpdateUserAdmin` deletes their sessions, and PAT, SSH-key, and Basic-auth lookups all join on `is_active = 1`. The SSH adapter also re-checks `IsActive` on every command, so an already-open SSH connection is refused (`security_test.go` covers this). The SSH server also re-checks on every command that the key used to sign in still exists and still belongs to the same user. So deleting a key stops new commands on an already-open connection. A command that is already running finishes (`gitssh/server_test.go` covers this).

## Invite, setup, and reset

Invites and password resets use the same one-time links, stored in `invite_tokens` with a `kind` of `invite` or `reset`.

- **Invite.** An admin creates a user with a username, email, role, and optional display name (`POST /admin/users`). Admins cannot set passwords: a body with `mode` other than `invite` gets 400. The user row has no password. Gitly emails the user their username and a link to `PublicBaseURL + "/setup/" + token` (`gli_` prefix, 7 days). The email is sent before the response, so the admin learns the result in `email_sent`.
- **Forgot password.** `POST /auth/forgot-password` takes a username or email and always returns the same 200 reply, so it cannot reveal whether an account exists. For an active account with a real email address, it creates a reset link (`glr_` prefix, 1 hour) and queues the email. The lookup and the writes run in a background job after the reply, so the reply does not depend on the account ([Sign-in timing](#sign-in-timing)). An account gets at most one reset email per 5 minutes (`resetCooldown`). Inactive accounts, unknown logins, and `@gitly.local` placeholder addresses get nothing.
- **Admin reset.** `POST /admin/users/{id}/reset` signs the user out and emails a new link: an invite if the user never set a password, otherwise a reset link that lasts 7 days.
- **Newest link wins.** Creating a link revokes the user's older unspent links of the same kind.
- **The link works once, when opened.** The setup page calls `POST /auth/setup/{token}/claim` from the browser after it loads. The claim spends the token (`claimed_at`) and returns the account details plus a setup ticket (`glt_` prefix, 30 minutes, `setupTicketTTL`). Only its hash is stored (`claim_hash`). The page keeps the ticket in memory, so closing or reloading the page leaves the link spent. The page never claims during server rendering, so link previews and mail scanners that do not run scripts do not spend the link. A `GET` never spends it.
- **Completing.** `POST /auth/setup` takes the ticket, a password (at least 8 characters), and an optional display name. In one transaction (`CompleteAuthClaimOrChallenge`) it marks the link used, sets the password and display name, revokes the user's other unspent links, and deletes all of the user's sessions. Then it signs the user in. For a user with TOTP on, everything after marking the link used waits for the second factor (see [Two-factor sign-in](#two-factor-sign-in)). An admin with email codes and no TOTP gets the new password saved, then a sign-in challenge instead of a session ([Admins and two-factor](#admins-and-two-factor)). The raw link token is not a ticket.
- Invalid, spent, or expired links and tickets, and inactive users, all return 404 `this link was already used or has expired`.
- The old password keeps working until a reset is completed. For a user with TOTP on, that means until the reset challenge is passed. Requesting a reset never locks anyone out.
- **Email off.** When email is off, or sending fails, admin create and reset return `email_sent: false` with `setup_url`, so the admin can pass the link on by hand. When the email was sent, the response has no link: the admin opening it would spend it.
- Changing your own password (`POST /auth/password`) requires the current password. It is rate limited per user and counts wrong current passwords against the per-account failure limit ([Rate limiting](#rate-limiting)). It deletes all of the user's sessions. It issues a fresh session cookie only if a session cookie signed the request in. A PAT request gets no cookie, even with a made-up cookie next to the token.

## Two-factor sign-in

The code is in `api/twofactor.go`, `auth/twofactor.go`, and `store/twofactor.go`. A user can turn on an authenticator app (TOTP), email codes, or both. It is optional for users and [required for admins](#admins-and-two-factor).

- **Methods.** TOTP uses 6-digit, 30-second SHA-1 codes and accepts one step of clock drift each way. Turning TOTP on also creates 10 recovery codes. Email codes are 6 digits. Sign-in codes are sent with `Server.SendTwoFactorCode`. Codes that change settings (email setup and step-up) are sent with `Server.SendSecurityCode`.
- **Secret key.** TOTP secrets are encrypted with `auth.SecretBox` (AES-256-GCM, key = SHA-256 of `GITLY_SECRET_KEY`). The context `totp:<user id>` is authenticated, so a secret copied to another user's row does not decrypt. Without the key, TOTP setup returns 503 `authenticator apps are not configured on this server`. A key shorter than 32 characters stops `gitly serve` at startup (and `NewServer` panics). If the key is lost, users with TOTP on can still sign in with a recovery code, or an admin can reset their two-factor. Gitly never skips the second step.
- **Login.** With any method on, a correct password returns a challenge instead of a session. The user finishes at `POST /auth/2fa/verify`. When email is the only method, the code is emailed at once. `POST /auth/2fa/email` sends a new code at most once per 60 seconds per challenge.
- **Password reset.** A reset link only proves the inbox. For a user with TOTP on, completing a reset therefore changes nothing but the link: in the same transaction that marks the link used, it creates a `reset` challenge that holds the new password hash and display name (`pending_password_hash`, `pending_display_name`). The password, display name, other links, and sessions all stay as they are, so the old password still works and the new one does not. The reply is the challenge, with methods `totp` and `recovery`. Email is never offered there, because it would not be a second factor. When the challenge is passed, `FinishResetChallenge` does in one transaction what completing does for other users: it uses up the challenge, sets the pending password and display name, revokes the user's unspent links, and deletes all sessions. Then verify signs the user in. If the challenge expires or runs out of attempts, the old password stays, and the user must ask for a new link. The pending hash is never sent to clients or logged, and it is cleared when the challenge is used or once it has expired. A user with only email codes is signed in directly when the reset completes. An admin with only email codes must then enter an emailed sign-in code.
- **Checking a code.** Verify first looks up the challenge without using an attempt, so a method the challenge does not offer gets 400 for free. Then `ReserveChallengeAttempt` uses up one attempt before any code is checked, so parallel guesses cannot pass 5 attempts. Only a correct code consumes the challenge (`ConsumeTwoFactorChallenge`), and only one request can consume it. Email code hashes are bound to the challenge token hash and compared with `auth.CodesEqual`. A TOTP code is accepted only if its time step is newer than the last accepted step (`AdvanceTOTPStep`), so a code cannot be replayed on a new challenge. Recovery codes are looked up only among the challenge user's unused codes.
- **Per-account limit.** A user may fail at most 10 codes in 15 minutes (`store.MaxFailedCodesPerUser`, `store.FailedCodesWindow`), counted across all their challenges of every purpose. Wrong codes in settings and at admin confirm count too, including wrong codes at `totp/enable`. For a TOTP or recovery code, the server makes a `step_up` challenge that it never sends out, so the attempt is counted. Without the limit, someone who knows the password could start new challenges to get 5 more guesses each time. The count is the sum of `attempts` on the user's challenges that expire in the window or later, minus one for each used challenge, since a challenge is used only after a correct code. A reserved attempt counts as failed until its challenge is used. `ReserveChallengeAttempt` checks the count in the same `UPDATE` that adds the attempt, so parallel requests cannot go over it. Over the limit, verify, email enable, `totp/enable`, and every [factor proof](#factor-proof) with a code return 429 `too many attempts, try again later` before any code is checked, even a correct one, and the code is not used up. Challenge rows stay for a day after they expire, so cleanup never removes failures the limit still counts. An admin 2FA reset deletes the challenges and so clears the count.
- **Sign-in errors.** 401 `invalid code` for a wrong code. 410 `this sign-in attempt expired, sign in again` for a used, expired, unknown, or exhausted challenge, or an inactive user. 429 `too many attempts, try again later` for a live challenge whose user is over the per-account limit.
- **Enabling TOTP** checks the code against the pending secret it read, and `EnableTOTP` turns on only that same ciphertext. If a parallel setup replaced the pending secret in between, enable returns 404 and the user starts again.
- **Settings** (`/user/2fa/*`) need a session cookie. A PAT gets 403, so a leaked token cannot turn the second factor off. Every change to the methods needs a [factor proof](#factor-proof). `totp/enable` and `email/enable` take only the new method's code, because their setup step took the proof. Every change deletes all the user's sessions and issues a fresh, unconfirmed one.
- **Old setups die.** Turning email codes on drops a pending TOTP secret. Turning TOTP on ends the user's email enrollments in progress. Both were started without proof of the new method.
- **Git transports.** Git Smart HTTP refuses Basic auth with a password (401) when the user has any method on, and always for admins. PATs and SSH keys keep working.
- **Lost second factor.** An admin calls `POST /admin/users/{id}/2fa/reset`, or the operator runs `gitly admin reset-2fa --username <user>`. Both call `Store.ResetTwoFactor`, which removes every method, recovery code, and challenge, and deletes the user's sessions. For an admin this does not remove the [email rule](#admins-and-two-factor). An admin who lost their inbox needs a new address: `gitly admin set-email --username <user> --email <address>`.

### Factor proof

A settings change or an admin confirm proves a factor that is already on. The body is `{password, code?, challenge?}` (`requireFactorProof`).

| Methods on | Proof |
| --- | --- |
| None | `password` |
| TOTP (with or without email codes) | `password` and `code`: an authenticator code or a recovery code. An emailed code is not accepted |
| Email codes only | `password`, plus `challenge` and `code` from `POST /user/2fa/email/step-up` (body `{password}`), which emails a fresh code |

It covers `totp/setup`, `totp/disable`, `recovery-codes`, `email/setup`, `email/disable`, and `POST /admin/confirm`. The errors are 401 `password is incorrect`, 400 `invalid code`, 410 for a dead or foreign email challenge, 429, and 503 when the server cannot check the code (no secret key) or cannot email one. A `step_up` challenge never signs anyone in.

## Admins and two-factor

Admins always need a second factor. The rule is computed from the role on each request and never stored (`effectiveTwoFactor`).

| Admin's state | What applies |
| --- | --- |
| TOTP on | The stored methods |
| No TOTP, email is on and the address is real (not `@gitly.local`) | Email codes are on by rule |
| No TOTP, email unavailable, email codes stored as on | Email codes stay on. The code cannot be sent, so the admin cannot sign in |
| None of these | **Setup required.** A password sign-in gives a session of 1 hour that may only set up TOTP |

- **Setup-only session.** It may use `GET /auth/me`, `POST /auth/logout`, `GET /user/2fa`, `POST /user/2fa/totp/setup`, `POST /user/2fa/totp/enable`, and the routes that need no sign-in (login, setup, forgot password, the second sign-in step, avatars). Every other `/api/v1` route returns 403 with `code: "two_factor_setup_required"`. `GET /auth/me` returns `two_factor_setup_required: true`. Setting up TOTP needs `GITLY_SECRET_KEY`.
- **Last method.** An admin cannot turn off their last method (409). Turning TOTP off is allowed only when email codes can be sent to them.
- **Promotion.** Making a user an admin deletes their sessions.
- **Git.** Admins need a PAT or an SSH key.
- **Server settings.** `gitly admin create` and the env bootstrap refuse to create an admin who could use no method. That means neither working email with a real address nor a valid `GITLY_SECRET_KEY`. `serve` logs a warning that names the active admins in that state. It does not check stored methods.

### Admin confirm

Changing users needs more than an admin session. `POST /admin/confirm` takes a [factor proof](#factor-proof) and returns `{confirmed_until}`. The session is confirmed for 10 minutes (`sessions.confirmed_until`). It also gets a new token, so a copy of the old cookie stops working. Confirming does not make the session live longer.

Creating a user, updating a user, resetting a user, and resetting a user's two-factor need a confirmed session (`requireConfirmedAdmin`). Otherwise they return 403 with `code: "confirmation_required"`. Listing users does not.

### Limits

- With only email codes, the inbox is a single point of failure. A user who lost their inbox asks an admin for a two-factor reset.
- A reset does not help an admin with a lost inbox, because email codes stay on by rule. The operator runs `gitly admin set-email` on the server.
- If email is down, admins whose only method is email cannot sign in.
- If an admin had turned email codes on, has no TOTP, and the server loses its email settings, they are locked out until the operator runs `gitly admin reset-2fa`. They then set up TOTP, which needs `GITLY_SECRET_KEY`.
- Malware in the admin's own browser can still act during the 10-minute window.

## `must_change_password`

The `users.must_change_password` column still exists, but nothing uses it. The API does not return it, and the backend never reads it to decide anything. No middleware blocks requests for it, and Git over HTTP or SSH is not affected. Do not rely on it as a control.

The admin user list returns `pending_setup: true` for a user who has not set a password yet, such as an invited user. The store computes it from an empty `password_hash`. Only admin responses include it, and the hash is never sent.

## CSRF (`auth.CheckCSRF`, applied in `Server.serveAPI`)

On every mutating request to `/api/v1/` (any method except GET, HEAD, OPTIONS):

- The check runs **unless** the request has an `Authorization: Bearer ...` header **and** no session cookie (`__Host-gitly_session` when cookies are Secure, else `gitly_session`). So Bearer-only API clients skip CSRF. A request with a cookie always needs it, even if it also has a Bearer header.
- The check requires the header `X-Gitly-CSRF: 1`.
- If `Origin` is present, it must match the origin of `GITLY_PUBLIC_URL` (scheme and host, default ports `:80` and `:443` removed). If there is no `Origin` but there is a `Referer`, the Referer's origin must match. `Origin: null` and unparseable values fail. If neither header is present, the request passes.
- Failure: 403 `CSRF validation failed`.

The CSRF check runs before routing, so even unknown mutating paths without the header get a 403.

## PAT scopes

Valid scopes at creation: `repo:read`, `repo:write`. At least one is required. Enforcement points:

1. `serveAPI`: any mutating request authenticated by a PAT without `repo:write` is rejected with 403 `token lacks repo:write scope`. This covers every mutating route. Creating and deleting tokens and SSH keys also need a session cookie: a PAT gets 403 `this action needs a browser session` there even with `repo:write`, so a token cannot mint new credentials or remove existing ones. Admin routes (`/admin/*`) refuse PATs the same way (`requireAdmin` calls `requireSession`), so a leaked admin token cannot list users, create admins, or reset accounts or two-factor sign-in. A PAT also gets no admin-only private fields, such as another user's `email`, on `GET /users/{username}`.
2. `resolveRepo`: a PAT can see a **private** repo only with `repo:read` or `repo:write`. Otherwise 404. The same check is repeated for the `head_repo` parameter (`resolveHeadRepoParam`) and for attachment downloads.
3. `resolveRepo` with `requireWrite` or `requireOwner`: also needs `repo:write`.
4. Git Smart HTTP (`githttp.authorize`): `upload-pack` on a private repo needs `repo:read` or `repo:write`. `receive-pack` needs `repo:write`.

Sessions, passwords (HTTP Basic), and SSH keys carry no scope restrictions. Password Basic auth is refused for admins and for users with two-factor on ([Two-factor sign-in](#two-factor-sign-in)). In `githttp`, an empty `Scopes` list means "full access" (`hasScope` returns true for it), which is how password auth is represented. PAT creation requires scopes, so a real PAT never has an empty list.

## Repository visibility: 404, never 403

For reads, an unauthorized viewer of a private repo always gets `404 not found`, so private repos cannot be probed. This applies in the API (`resolveRepo`), attachments, Git HTTP, and SSH (`ERROR: repository not found`).

- `Store.CanReadRepo`: public repos are readable by everyone. Private repos are readable only by the owner and collaborators (any permission).
- `Store.CanWriteRepo`: the owner and collaborators with `write`.
- Approvals: when a repo requires approvals, only the owner and write collaborators (and the PR author, if `allow_author_review` is on) may submit `approved` or `changes_requested` reviews. Only the owner may merge with `bypass_approvals`. Both return 403 to others.
- **Admins get no special repo access.** A non-collaborator admin gets 404 on private repos. `security_test.go` tests this.
- A 403 is returned only after read access is confirmed (for example, a reader without write permission, or a collaborator who is not the owner).

`resolveRepo(w, r, requireWrite, requireOwner)` is the single entry point for repo-scoped handlers. It returns the hydrated `*store.Repo` (including `viewer_can_write`, `viewer_is_owner`) or writes the error response and returns `false`. Always use it instead of calling the store directly in a repo handler.

Status codes used by `resolveRepo`: 404 not found or not readable, 401 `authentication required` for anonymous callers on write or owner routes, 403 `repository write permission required` / `repository owner permission required` / `token lacks repo:write scope`.

## Protected branches

Owners restrict creation, updates, deletion, force pushes, merge commits, and direct pushes on chosen branches ([git.md](git.md#protected-branches)). The security points:

- **Two places enforce it.** Both Git transports run `receive-pack` with a `pre-receive` hook when rules apply to the pusher. The REST API changes a branch only through the pull request merge, and `handleMergePull` checks the rules itself with `protect.CheckMerge` (`restrict_updates` and `require_linear_history`). Rules the user bypasses are left out of both.
- **Fails closed.** A push is rejected, not allowed, when the server cannot load the rules (HTTP 500, SSH `ERROR: repository not found`), when the hooks directory is missing or not absolute (HTTP 500, SSH `ERROR: internal server error`), or when the hook cannot read its rules, its input, or git's answer about ancestry or merge commits (the hook declines the push). A failure to load rules at merge time gives 500. A rule load error also fails fetches by a writer, because the rules are loaded with the access check.
- **The rules reach the hook through the environment, not the client.** The server builds git's environment from scratch and adds `GITLYHOOK_RULES` itself. A client cannot set it: Git HTTP does not copy request headers into the environment, and SSH accepts only `GIT_PROTOCOL` in `env` requests. The hook reads no config and no database. The name has no `GITLY_` prefix, so the deploy env coverage test does not treat it as a setting.
- **The hook is a symlink to the running binary** in `<GITLY_DATA_DIR>/git-hooks`, made at each start. Startup fails if it cannot be made. The directory is outside the repos, and `core.hooksPath` is passed on each push that has rules, so hooks in the repo do not run then.
- **Management is owner only.** Bypass users must be active and have write access when added. The owner has no automatic exemption.
- **Hostile input.** The hook limits stdin to 100000 lines of at most 4096 bytes, takes only 40 or 64 character lowercase hex IDs (which also keeps them from being read as git options), and `DecodeRules` rejects unknown fields, invalid branch names, and rules with no option on. Branch names are checked on create (`ValidateBranch`), and the branch must exist.
- **Known gap.** Matching is case-sensitive, which can be dodged on a case-insensitive filesystem ([TODO.md](../../TODO.md)).

## Restoring a backup

`gitly restore` treats the archive as untrusted input ([operator steps](../deployment.md#restore-a-backup)). An archive still replaces the whole database: accounts, password hashes, roles, tokens, SSH keys, and repository access. It can also replace the SSH host key. So whoever can write to the backup bucket can choose what is restored. Only restore archives you trust.

- **Checked before the swap.** Everything is extracted to staging directories beside the live data. A failed check changes nothing live.
- **Refused.** Anything but `gitly.db`, `repos/`, and `ssh_host_ed25519_key`. Symlinks, path traversal, and special files. A database that fails the SQLite integrity check, is not a Gitly database, or comes from a newer Gitly. An invalid host key. A cut-off or damaged archive.
- **Hook files cannot run.** Restored files lose their execute bits, so a hook file inside an archive never runs.
- **Git config is kept.** A repo's `config` file is restored as is. A tampered one can set options that git reads when the server uses that repo. Some options name commands or a hooks directory. This is one more reason to restore only trusted archives.
- **Orphan repos are dropped.** A repo directory with no database row is not restored. The backup copies the database before the repos, so a repo created in between has files but no row. A later repo would reuse its ID and expose the old code.
- **One process.** `serve` holds an exclusive lock on `<data>/gitly.lock`, and restore refuses while it is held. Restore must run as the owner of the data directory (uid 10001 in the container).
- **Signed out.** All sessions, invite and reset links, and two-factor challenges are deleted.
- **Comes back.** The rest of the database is as it was at backup time. Revoked access tokens and SSH keys work again, and changed passwords go back.

## Rate limiting

`auth.RateLimiter` is an in-memory sliding window per key. State is lost on restart and not shared across processes.

### Client IP (`auth.ClientIP`)

Per-IP limits key by the client IP from `auth.ClientIP`, which uses the trusted proxy list from `GITLY_TRUSTED_PROXIES` (`config.Config.TrustedProxies`). The API server and the Git Smart HTTP handler use the same list.

- If the direct peer (`RemoteAddr`) is not a trusted proxy, its address is the client IP and `X-Forwarded-For` is ignored.
- If the peer is trusted, the `X-Forwarded-For` entries are read from right to left. Each proxy appends the address it saw, so entries on the right come from proxies we trust and entries on the left may be made up by the client. Trusted addresses are skipped, and the first untrusted one is the client IP. If an entry does not parse, the walk stops at the last trusted hop to its right. If every entry is trusted, the leftmost one is used.
- Several `X-Forwarded-For` headers count as one list. `X-Real-IP` and `Forwarded` are never read. IPv4-mapped IPv6 addresses are turned into IPv4, so one client has one key.
- When `GITLY_TRUSTED_PROXIES` is unset, loopback and private ranges are trusted: `127.0.0.0/8`, `::1/128`, `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `fc00::/7`. This covers Caddy and `web/server.mjs` on the same host or Docker network. `none` trusts nothing. An invalid value stops `gitly serve` at startup.
- Anyone who can reach the backend port from a trusted address can set `X-Forwarded-For` and pick their own rate-limit key. Keep the backend port reachable only from your proxies ([deployment.md](../deployment.md)).

### Per-IP limits (`Server.rateLimit`)

| Limiter | Routes | Limit |
| --- | --- | --- |
| `loginLimiter` | `POST /auth/login` | 30 per 5 minutes |
| `setupLimiter` | `POST /auth/setup/{token}/claim` and `POST /auth/setup` | 30 per 5 minutes |
| `forgotLimiter` | `POST /auth/forgot-password` | 10 per 15 minutes |
| `tokenLimiter` | `POST /user/tokens` | 30 per minute |
| `attachmentLimiter` | `POST /repos/{owner}/{repo}/attachments` | 60 per minute |
| `avatarLimiter` | `PUT /user/avatar` and `DELETE /user/avatar` | 20 per minute |
| `twoFactorLimiter` | `POST /auth/2fa/verify` and `POST /auth/2fa/email` | 30 per 5 minutes |
| `twoFactorSettingsLimiter` | Every `POST /user/2fa/*` route and `POST /admin/confirm`, in one shared count | 30 per 5 minutes |

Over the limit: 429 `too many requests, please try again later`.

### Failed password limits (`passwordLimits` in `api/middleware.go`)

Password checks run Argon2id, so they are limited by failures. Each limiter takes a slot with `RateLimiter.Reserve` before the check and gives it back when the password is right. Only failures count, and parallel guesses cannot go over the limit. Over a limit, the request is refused before Argon2id runs, even when the password is right.

| Limiter | Applies to | Key | Limit |
| --- | --- | --- | --- |
| Per account | `POST /auth/login`, `POST /auth/password`, the password check of every [factor proof](#factor-proof) and of email step-up (2FA settings and admin confirm), Git Smart HTTP Basic auth with a password | `user:<id>` when the login matches a user, so the username and email share one count. Otherwise the lowercased login, so unknown logins are limited too and a 429 does not reveal which accounts exist. | 20 failures per 15 minutes |
| Per IP | Git Smart HTTP Basic auth with a password | Client IP | 30 failures per 15 minutes |
| `changePasswordLimiter` | `POST /auth/password` | User ID | 10 requests per 15 minutes |

- The per-account limit is shared: failures on Git HTTP also block web login, password change, 2FA settings, and admin confirm for that account, and the other way round. Anyone can therefore lock an account's password checks for up to 15 minutes by sending wrong passwords. Signed-in sessions, personal access tokens, and SSH keys keep working during that time.
- Over a limit, login, change password, 2FA settings, and admin confirm return 429 `too many requests, please try again later`. Git Smart HTTP returns 429 `too many failed sign-in attempts, try again later` with no `WWW-Authenticate` header, so git reports the error and does not erase the stored credentials (`githttp.ErrTooManyAttempts`).
- On Git Smart HTTP, a personal access token is tried first and is never limited, so CI that uses a token is not affected. A wrong or expired token sent with a real username falls through to the password check and counts as a failed password.
- A correct password for a user with two-factor on, or for an admin, still counts as a successful check, even though Git Smart HTTP then refuses it.
- When the account limit refuses a Git HTTP attempt, the per-IP slot is given back, because no password was checked.

SSH auth uses keys only and is not rate limited. Open SSH connections are capped (see below).

### Concurrent Git work (`limit.Limiter`)

These caps count what runs at the same time, not requests per window. They are constants, and like the rate limits they are per process and in memory. SSH and HTTP count separately.

| What | Key | Cap | Over the cap |
| --- | --- | --- | --- |
| SSH connections, signed in or not | Peer address, and all together | 64 per address, 512 in total | Closed at once |
| Git commands over SSH | User ID | 32 | Error message, exit status 1 |
| Git processes over HTTP, signed in | User ID | 32 | 429 |
| Git processes over HTTP, anonymous | Client IP, and all anonymous requests together | 32 per IP, 128 in total | 429 per IP, 503 for the total |

IPv6 addresses in the same /64 share a key (`limit.IPKey`), because one client usually controls a whole /64. Many addresses together can still fill the total caps. Stopping that needs a firewall in front of Gitly. Details are in [git.md](git.md#smart-http-backendinternalgithttphandlergo).

## Sign-in timing

REST login and Git HTTP Basic auth with a password take about the same time for every login. When the login matches no user, or the user is inactive or has no password yet, the code still runs one Argon2id check, against a dummy hash. The reply then takes as long as a wrong password.

- The dummy hash has the same Argon2id cost as a real one. It is made on the first such sign-in and kept for the life of the process (`passwordLimits.dummyHash`). That first sign-in takes one extra hash.
- These sign-ins count as failures, as a wrong password does. The account slot is kept, and the IP slot too on Git HTTP ([Failed password limits](#failed-password-limits-passwordlimits-in-apimiddlewarego)).
- An empty login or password gets 401 before any lookup. It does not run a check.
- Forgot password runs no password check. Its lookup, token write, and email queue run in a background job after the reply, so the reply comes back at once for every login ([Background work](architecture.md#background-work)).

## Security headers and content handling

- `ServeHTTP` sets `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, and `Referrer-Policy: same-origin` on every response.
- Raw file and attachment responses add `Content-Security-Policy: sandbox` and their own content-type rules ([api.md](api.md#git-browsing), [issues-and-pulls.md](issues-and-pulls.md#attachments-apiattachmentsgo)).
- Avatar responses add `Content-Security-Policy: default-src 'none'; sandbox` ([Avatars](#avatars)).
- No CORS headers are set. The web app talks to the API through its own origin and proxy.

## Avatars

Code is in `api/avatars.go`. `PUT /user/avatar` and `DELETE /user/avatar` go through the usual CSRF check and the PAT `repo:write` check in `serveAPI`.

Upload rules:

- The request body is capped at 1 MiB plus 64 KiB for multipart overhead. The file itself must be at most 1 MiB, else 413 `avatar exceeds 1MB limit`.
- Only PNG and JPEG are accepted. GIF, WebP, SVG, and everything else get 400.
- Three checks must agree. The filename extension must be `.png`, `.jpg`, or `.jpeg`. `http.DetectContentType` must report the matching type. `image.DecodeConfig` must parse the header as that format.
- Width and height must be at most 4096 pixels.
- The storage key is `avatar-<uuid>.png` or `avatar-<uuid>.jpg`. The server picks it, so the user's filename never reaches storage.
- The new object is stored first, then `users.avatar_key` is updated. If the update fails, the new object is deleted. If it succeeds, the old object is deleted. A failed delete of the old object is logged and does not fail the request.

Avatars share object storage with attachments. `GET /avatars/{key}` must not become a way to read attachment objects, such as files from private repos. So it serves a key only when both checks pass:

1. The key matches `^avatar-[0-9a-f-]{36}\.(png|jpg)$`. Attachment keys are bare UUIDs and never match.
2. `store.UserAvatarExists` finds a user whose `avatar_key` is that key.

Anything else gets 404 before storage is opened. The response sets `Content-Type` from the key's extension, `X-Content-Type-Options: nosniff`, and `Content-Security-Policy: default-src 'none'; sandbox`. Avatars are public, like user profiles.

## Names and input validation (`auth/validate.go`)

- **Usernames:** lowercase letters, digits, `-`, `_`, `.`. Max 39 characters. Must start with a letter or digit. No `..`, must not end in `.git`. Reserved: `api, login, logout, setup, forgot-password, two-factor-setup, admin, settings, new, assets, _server, explore, search, pulls, issues, notifications, stars, users, repos, attachments, static, health, healthz, metrics, git`.
- **Repository names:** same character set, max 100 characters, cannot start with `-`, no `..`, cannot end in `.git`. Reserved: `_server`, `api`, `assets`, `new`.
- `CreateUser` and `CreateRepo` lowercase and trim names before validating. Because columns are `COLLATE NOCASE`, lookups by username or repo name are case-insensitive.
- **SSH keys:** `auth.ParseAndFingerprintSSHKey` accepts a single `authorized_keys` line, no trailing data, key types ed25519, ecdsa (256, 384, 521), rsa, sk-ed25519, and sk-ecdsa-256. It returns the normalized line and the `SHA256:` fingerprint.
- **Refs and paths** are validated in the Git engine ([git.md](git.md#validation)).

## Body size limits

| Limit | Value | Where |
| --- | --- | --- |
| JSON request body | 1 MiB | `decodeJSON`, `decodeOptionalJSON`. Exceeding it gives 413 `request body too large`. |
| Upload request body | 12 MiB | `http.MaxBytesReader` in `handleUploadAttachment` |
| Attachment file | 10 MiB | Checked after reading. 413 `file exceeds 10MB limit`. |
| Avatar request body | 1 MiB + 64 KiB | `http.MaxBytesReader` in `handleUploadAvatar` |
| Avatar file | 1 MiB | Checked after reading. 413 `avatar exceeds 1MB limit`. |
| Blob via `/blob` | 1 MiB of content | `defaultMaxBlobBytes` in the Git engine. Larger files return `truncated: true`. |
| Git push pack | `GITLY_MAX_PUSH_SIZE`, default and maximum 1 GiB | `receive.maxInputSize` on `git receive-pack`, over Git HTTP and SSH. The push is rejected and no ref changes. |
| Repository size and owner quota | `GITLY_MAX_REPO_SIZE` (3 GiB per repo), `GITLY_REPO_QUOTA` (10 GiB per owner) | Caps each push's pack to the room left. Forks over the limits get 413. Approximate. See [git.md](git.md#repository-size-limits). |
| Git HTTP push request body | Push size limit + 16 MiB | `githttp` caps the body as sent and after gzip decoding. A larger `Content-Length` gets 413. |
| Git HTTP fetch request body | 64 MiB | Same caps, for `git-upload-pack` |
| Changed files in a diff | `GITLY_MAX_DIFF_FILES`, default 5000, maximum 10000 | Over it, `git diff` does not run and the diff is marked truncated. See [git.md](git.md#diff-size-caps). |
| Changed files in a merge | 100,000 per side, fixed | Checked before every `git merge-tree`. The merge route gives 422. See [git.md](git.md#merge-size-limit). |
| Git output read by the server | 64 MiB per log, ref, or directory listing, 64 MiB per `merge-tree`, 1 MiB per commit field, 256 MiB for any other buffered call | A pushed tree bomb or huge commit message cannot fill the server's memory. Language stats stop at 500,000 files and archives at 1,000,000 files. See [git.md](git.md#output-caps). |

See [git.md](git.md#smart-http-backendinternalgithttphandlergo) for how the Git limits behave.

## Timeouts

The `http.Server` in `cmd/gitly/main.go` sets `ReadHeaderTimeout` (10s) and `IdleTimeout` (120s) only. A server-wide `ReadTimeout` or `WriteTimeout` would cut off long Git transfers, so each handler sets its own deadlines with `http.ResponseController`.

| Requests | Deadline | Where |
| --- | --- | --- |
| REST API (`/api/v1/*`) | Body read within 30s of the start, response written within 60s | `restDeadlines` in `api/middleware.go`, applied in `serveAPI` |
| Attachment and avatar uploads | Body read within 5 minutes (12 MiB at about 42 KB/s), response within 6 minutes | `uploadDeadlines` |
| Raw file, archive, attachment, and avatar downloads | Cut off after 60s with no write. Up to 1 hour in total | `downloadDeadlines` |
| Git Smart HTTP | Cut off after 60s with no read or write. Up to 1 hour in total. A push gets [extra time](git.md#pushes-that-outlive-the-client) | `githttp` ([git.md](git.md#smart-http-backendinternalgithttphandlergo)) |
| Git SSH | Handshake 15s. Then closed after 5 minutes with no traffic. Each command up to 1 hour, and a push gets [extra time](git.md#pushes-that-outlive-the-client). At most 10 open sessions per connection | `gitssh` ([git.md](git.md#ssh-backendinternalgitsshservergo)) |

Routes get the upload or download deadlines through `handleWithDeadlines` in `registerRoutes`. Every other `/api/v1` route gets the REST default. Once a request body is read to the end, the read deadline moves to the write deadline. net/http keeps a read pending after the body, and if it times out, the request context is canceled.
