# Auth and security model

## Credentials

| Credential | Format | Stored as | Lifetime | Where |
| --- | --- | --- | --- | --- |
| Session token | `gls_` + 32 random bytes, base64url | SHA-256 hex in `sessions.token_hash` | 30 days (`sessionDuration`) | Cookie `gitly_session`: HttpOnly, `SameSite=Lax`, path `/`, `Secure` only if `GITLY_SECURE_COOKIES` is true |
| Invite/reset link token | `gli_` (invite) or `glr_` (reset) + 32 random bytes | SHA-256 hex in `invite_tokens.token_hash` | Invite and admin reset 7 days (`inviteDuration`); forgot password 1 hour (`resetDuration`). Spent when first opened | Emailed. Returned in `setup_url` only when the email could not be sent |
| Setup ticket | `glt_` + 32 random bytes | SHA-256 hex in `invite_tokens.claim_hash` | 30 minutes (`setupTicketTTL`), single use | Returned by the claim endpoint; the setup page keeps it in memory |
| Personal access token | `glp_` + 32 random bytes | SHA-256 hex in `personal_access_tokens` | Optional `expires_in_days` (1 to 3650), else no expiry | `Authorization: Bearer ...` or HTTP Basic password |
| Password | Argon2id (t=3, m=64 MiB, p=4, 32-byte key, 16-byte salt), PHC string | `users.password_hash` | n/a | Login, Basic auth |

Details:

- `auth.GenerateToken(prefix)` returns the plaintext and its hash. Plaintext is shown to the user once and never stored. `auth.HashToken` is the SHA-256 hex.
- `auth.VerifyPassword` parses the PHC string and compares in constant time. It rejects unknown algorithms or versions.
- The minimum password length is 8 (checked in the API handlers and `main.go`, not in `auth`).
- Plaintext secrets are never in JSON models. `PersonalAccessToken.TokenHash` and `User.PasswordHash` are `json:"-"`. The PAT list returns only the 12-character `token_prefix`.

## Request authentication (`api/middleware.go` `withAuth`)

Runs for every `/api/v1/*` request, after the CSRF check:

1. If a `gitly_session` cookie is present, hash it and look it up with `Store.GetSessionUser`. It joins `users`, requires `expires_at > now` and `is_active = 1`, and updates `last_seen_at`. If valid, the request is a session request.
2. Otherwise, if `Authorization: Bearer <token>` is present, `Store.AuthenticatePAT("", hash)` checks the token hash, `is_active = 1`, and `expires_at` (null or in the future). It updates `last_used_at`. The user and scopes are put in the request context.
3. Otherwise the request is anonymous. Handlers decide whether that is allowed.

A session request has no PAT scopes, so it has full user access. Context keys are `ctxKeyUser` and `ctxKeyPATScopes`. Read them with `currentUser(r)` and `currentPATScopes(r)`.

Disabling a user takes effect right away: `UpdateUserAdmin` deletes their sessions, and PAT, SSH-key, and Basic-auth lookups all join on `is_active = 1`. The SSH adapter also re-checks `IsActive` on every command, so an already-open SSH connection is refused (`security_test.go` covers this).

## Invite, setup, and reset

Invites and password resets use the same one-time links, stored in `invite_tokens` with a `kind` of `invite` or `reset`.

- **Invite.** An admin creates a user with a username, email, role, and optional display name (`POST /admin/users`). Admins cannot set passwords: a body with `mode` other than `invite` gets 400. The user row has no password. Gitly emails the user their username and a link to `PublicBaseURL + "/setup/" + token` (`gli_` prefix, 7 days). The email is sent before the response, so the admin learns the result in `email_sent`.
- **Forgot password.** `POST /auth/forgot-password` takes a username or email and always returns the same 200 reply, so it cannot reveal whether an account exists. For an active account with a real email address, it creates a reset link (`glr_` prefix, 1 hour) and queues the email. An account gets at most one reset email per 5 minutes (`resetCooldown`). Inactive accounts, unknown logins, and `@gitly.local` placeholder addresses get nothing.
- **Admin reset.** `POST /admin/users/{id}/reset` signs the user out and emails a new link: an invite if the user never set a password, otherwise a reset link that lasts 7 days.
- **Newest link wins.** Creating a link revokes the user's older unspent links of the same kind.
- **The link works once, when opened.** The setup page calls `POST /auth/setup/{token}/claim` from the browser after it loads. The claim spends the token (`claimed_at`) and returns the account details plus a setup ticket (`glt_` prefix, 30 minutes, `setupTicketTTL`). Only its hash is stored (`claim_hash`). The page keeps the ticket in memory, so closing or reloading the page leaves the link spent. The page never claims during server rendering, so link previews and mail scanners that do not run scripts do not spend the link. A `GET` never spends it.
- **Completing.** `POST /auth/setup` takes the ticket, a password (at least 8 characters), and an optional display name. In one transaction (`CompleteAuthClaim`) it marks the link used, sets the password, clears `must_change_password`, revokes the user's other unspent links, and deletes all of the user's sessions. Then it signs the user in. The raw link token is not a ticket.
- Invalid, spent, or expired links and tickets, and inactive users, all return 404 `this link was already used or has expired`.
- The old password keeps working until a reset is completed. Requesting a reset never locks anyone out.
- **Email off.** When email is off, or sending fails, admin create and reset return `email_sent: false` with `setup_url`, so the admin can pass the link on by hand. When the email was sent, the response has no link: the admin opening it would spend it.
- Changing your own password (`POST /auth/password`) requires the current password. It clears `must_change_password`, deletes all of the user's sessions, and issues a fresh session cookie if the request came with a cookie.

## `must_change_password`

It is a flag on the user that the API returns (to the user themselves and to admins). **The backend does not enforce it.** No middleware blocks requests while the flag is set, and Git over HTTP or SSH is not affected. Enforcement is up to the client. Do not rely on it as a server-side control.

## CSRF (`auth.CheckCSRF`, applied in `Server.serveAPI`)

On every mutating request to `/api/v1/` (any method except GET, HEAD, OPTIONS):

- The check runs **unless** the request has an `Authorization: Bearer ...` header **and** no `gitly_session` cookie. So Bearer-only API clients skip CSRF. A request with a cookie always needs it, even if it also has a Bearer header.
- The check requires the header `X-Gitly-CSRF: 1`.
- If `Origin` is present, it must match the origin of `GITLY_PUBLIC_URL` (scheme and host, default ports `:80` and `:443` removed). If there is no `Origin` but there is a `Referer`, the Referer's origin must match. `Origin: null` and unparseable values fail. If neither header is present, the request passes.
- Failure: 403 `CSRF validation failed`.

The CSRF check runs before routing, so even unknown mutating paths without the header get a 403.

## PAT scopes

Valid scopes at creation: `repo:read`, `repo:write`. At least one is required. Enforcement points:

1. `serveAPI`: any mutating request authenticated by a PAT without `repo:write` is rejected with 403 `token lacks repo:write scope`. This covers every mutating route, including creating tokens and SSH keys.
2. `resolveRepo`: a PAT can see a **private** repo only with `repo:read` or `repo:write`. Otherwise 404. The same check is repeated for the `head_repo` parameter (`resolveHeadRepoParam`) and for attachment downloads.
3. `resolveRepo` with `requireWrite` or `requireOwner`: also needs `repo:write`.
4. Git Smart HTTP (`githttp.authorize`): `upload-pack` on a private repo needs `repo:read` or `repo:write`. `receive-pack` needs `repo:write`.

Sessions, passwords (HTTP Basic), and SSH keys carry no scope restrictions. In `githttp`, an empty `Scopes` list means "full access" (`hasScope` returns true for it), which is how password auth is represented. PAT creation requires scopes, so a real PAT never has an empty list.

## Repository visibility: 404, never 403

For reads, an unauthorized viewer of a private repo always gets `404 not found`, so private repos cannot be probed. This applies in the API (`resolveRepo`), attachments, Git HTTP, and SSH (`ERROR: repository not found`).

- `Store.CanReadRepo`: public repos are readable by everyone. Private repos are readable only by the owner and collaborators (any permission).
- `Store.CanWriteRepo`: the owner and collaborators with `write`.
- Approvals: when a repo requires approvals, only the owner and write collaborators (and the PR author, if `allow_author_review` is on) may submit `approved` or `changes_requested` reviews. Only the owner may merge with `bypass_approvals`. Both return 403 to others.
- **Admins get no special repo access.** A non-collaborator admin gets 404 on private repos. `security_test.go` tests this.
- A 403 is returned only after read access is confirmed (for example, a reader without write permission, or a collaborator who is not the owner).

`resolveRepo(w, r, requireWrite, requireOwner)` is the single entry point for repo-scoped handlers. It returns the hydrated `*store.Repo` (including `viewer_can_write`, `viewer_is_owner`) or writes the error response and returns `false`. Always use it instead of calling the store directly in a repo handler.

Status codes used by `resolveRepo`: 404 not found or not readable, 401 `authentication required` for anonymous callers on write or owner routes, 403 `repository write permission required` / `repository owner permission required` / `token lacks repo:write scope`.

## Rate limiting

`auth.RateLimiter` is an in-memory sliding window per key. State is lost on restart and not shared across processes. `Server.rateLimit` keys by client IP taken from `RemoteAddr` only. It does not read `X-Forwarded-For`, so behind a reverse proxy every client shares the proxy's address and one bucket.

| Limiter | Routes | Limit |
| --- | --- | --- |
| `loginLimiter` | `POST /auth/login` | 30 per 5 minutes |
| `setupLimiter` | `POST /auth/setup/{token}/claim` and `POST /auth/setup` | 30 per 5 minutes |
| `forgotLimiter` | `POST /auth/forgot-password` | 10 per 15 minutes |
| `tokenLimiter` | `POST /user/tokens` | 30 per minute |
| `attachmentLimiter` | `POST /repos/{owner}/{repo}/attachments` | 60 per minute |

Over the limit: 429 `too many requests, please try again later`. Basic auth on Git Smart HTTP and SSH auth are not rate limited.

## Security headers and content handling

- `ServeHTTP` sets `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, and `Referrer-Policy: same-origin` on every response.
- Raw file and attachment responses add `Content-Security-Policy: sandbox` and their own content-type rules ([api.md](api.md#git-browsing), [issues-and-pulls.md](issues-and-pulls.md#attachments-apiattachmentsgo)).
- No CORS headers are set. The web app talks to the API through its own origin and proxy.

## Names and input validation (`auth/validate.go`)

- **Usernames:** lowercase letters, digits, `-`, `_`, `.`. Max 39 characters. Must start with a letter or digit. No `..`, must not end in `.git`. Reserved: `api, login, logout, setup, admin, settings, new, assets, _server, explore, search, pulls, issues, notifications, stars, users, repos, attachments, static, health, healthz, metrics, git`.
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
| Blob via `/blob` | 1 MiB of content | `defaultMaxBlobBytes` in the Git engine. Larger files return `truncated: true`. |

Git Smart HTTP request bodies have no size limit in this code.
