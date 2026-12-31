# Gitly

A self-hosted Git forge with a single Go backend (REST API, Git Smart HTTP, built-in Git SSH server, and SQLite) paired with a TanStack Start web UI.

## Features

- **Git Hosting & Transports**: Bare Git repositories served over Git Smart HTTP and a built-in Go SSH server (Git operations only; persistent Ed25519 host key auto-generated on first start).
- **Code Browsing & Diffs**: Repository overview with sanitized GFM Markdown README rendering, language breakdown, file tree and blob viewers, raw file access, commit history, commit diffs, branches, tags, branch/fork compare, and source archive downloads. Syntax highlighting and unified/split diffs are powered by `@pierre/diffs` with `@pierre/highlights` (SSR pre-highlighting + Web Worker pool).
- **Repositories & Collaboration**: Public and private repositories, collaborator access control (`read` / `write`), watching, starring, and forking.
- **Issues & Pull Requests**: Issues and same-repo or cross-fork pull requests with Markdown descriptions, comments, labels, assignees, file attachments (up to 10 MiB), PR reviews, requested reviewers with optional required approvals (percentage threshold and owner bypass), inline diff comments, merge conflict checks (`git merge-tree --write-tree`), automatic PR head sync on push, and `merge`, `squash`, or `rebase` merges with optional head branch deletion.
- **Protected Branches**: Repo owners protect existing branches with options to restrict creations, updates, and deletions, require linear history, block force pushes, and require pull requests. Chosen users can bypass a rule. Enforced for Git HTTP and SSH pushes with a `pre-receive` hook, and for pull request merges.
- **User Profiles**: Avatars, up to 6 pinned repos, and a Markdown profile README edited in place with a rich or Markdown editor.
- **Email Notifications**: Watchers and participants get email when issues and pull requests are opened, commented on, closed, reopened, merged, or pushed to. Users also get email when they are assigned or added as a collaborator. Email goes through Cloudflare Email Service or Resend, and is optional.
- **Auth & Administration**: Admin-provisioned accounts with emailed one-time setup links (`/setup/:token`), forgot password (`/forgot-password`), HTTP-only session cookies with CSRF protection, user-managed SSH public keys, scoped Personal Access Tokens (`repo:read`, `repo:write`), an admin user management console (`/admin/users`), and two-factor sign-in (required for admins).

## Stack

- **Backend**: Go 1.26, SQLite in WAL mode (`modernc.org/sqlite`, zero CGO), `golang.org/x/crypto` (SSH + password hashing), native `git` CLI
- **Frontend**: TanStack Start, TanStack Router, TanStack Query, React 19, Tailwind CSS v4, `@pierre/diffs` + `@pierre/highlights`, Tangled-inspired light/dark UI

## Prerequisites

- **Local development**: Go 1.26+, Git 2.40+ (for `git merge-tree --write-tree --merge-base`), Bun, and Node.js 22+ (for running the production web server `web/server.mjs`)
- **Container deployment**: Docker with Compose v2

## Quick Start

### Local Development

1. **Create an initial admin user** (stored in `./data/gitly.db` by default). Admins need two-factor sign-in, so set a secret key for authenticator apps first:

   ```bash
   openssl rand -base64 48                        # run once, keep the value
   export GITLY_SECRET_KEY='<paste the value>'
   make admin USERNAME=alice EMAIL=alice@test.com PASSWORD=changeme123 DISPLAY_NAME="Alice"
   ```

   _(Password must be at least 8 characters. Alternatively, set `GITLY_ADMIN_USERNAME`, `GITLY_ADMIN_EMAIL`, and `GITLY_ADMIN_PASSWORD` when starting the backend to bootstrap an admin automatically if none exists yet. Instead of the secret key, you can set up [email](#choosing-an-email-provider) and use a real address.)_

2. **Start the backend** (HTTP API + Git Smart HTTP on `127.0.0.1:8080`, Git SSH on `127.0.0.1:2222`):

   ```bash
   export GITLY_SECRET_KEY='<the same value>'
   make dev-backend
   ```

3. **Start the web UI** in a second terminal (Vite dev server on `http://127.0.0.1:3000`, proxying `/api` to `GITLY_API_URL`):

   ```bash
   make dev-web
   ```

Email templates are [templ](https://templ.guide/) files in `backend/internal/mail/templates/`. After you edit a `.templ` file, run `make generate-backend` (the build and test targets run it for you) and commit the generated `*_templ.go` files. To see every email with sample data, run `make preview-emails` and open `backend/build/emails/index.html` in a browser.

Open `http://localhost:3000` and sign in with your admin account. With no email set up, you set up an authenticator app at the first sign-in.

### CLI Subcommands

The backend binary (`backend/bin/gitly` after `make build-backend`) supports:

```bash
gitly [serve]                                                                       # Run HTTP + SSH servers (default)
gitly migrate                                                                       # Apply embedded SQLite migrations and exit
gitly admin create --username <user> --email <email> --password <pass> [--display-name <name>]
gitly admin set-email --username <user> --email <address>                           # Change an address; signs the user out and ends open links and codes
gitly admin reset-2fa --username <user>                                             # Turn off two-factor sign-in for a user who lost their second factor
gitly restore --from <archive.tar.gz | -> [--force]                                 # Restore a backup archive. Stop the server first
```

You can also run migrations via `make migrate`.

### Production Build (Local)

```bash
make build
```

This builds `backend/bin/gitly` and `web/dist`. Run both processes:

```bash
./backend/bin/gitly serve
```

```bash
cd web && node server.mjs
```

`web/server.mjs` serves the SSR app and static assets on `http://127.0.0.1:3000` by default (`HOST=0.0.0.0` in Docker) and proxies `/api/*` and Git Smart HTTP requests (`/:owner/:repo.git/...`) to `GITLY_API_URL`.

### Docker Compose

Compose runs the web UI, the backend, and the services that keep your data safe:

- `seaweedfs`: an S3-compatible object store. Attachments and database backups live here. It sits on a separate internal `storage` network that only the backend and the Litestream jobs join, because its filer and master HTTP ports have no authentication. The `web` container cannot reach it, and no port is published to the host.
- `seaweedfs-init`: a one-shot job that creates the buckets `gitly-attachments` and `gitly-db`.
- `db-restore`: a one-shot job that restores the database from SeaweedFS if the `gitly-db` volume is empty and a backup exists.
- `backend`: the Gitly server. The database is on the named volume `gitly-db`. Git repos and the SSH host key stay in `./data`.
- `litestream`: a sidecar that copies every database change to SeaweedFS.
- `web`: the web UI.

Services start in this order: `seaweedfs`, `seaweedfs-init` (with `volume-init`, which makes the `gitly-db` volume writable by uid 10001), `db-restore`, `backend`, then `litestream` and `web`.

Put the object store secrets in a `.env` file first (see `.env.example`). Compose refuses to start if any of them is missing:

- `GITLY_S3_ACCESS_KEY` and `GITLY_S3_SECRET_KEY`: used by the backend only. Scoped to `gitly-attachments`.
- `LITESTREAM_S3_ACCESS_KEY` and `LITESTREAM_S3_SECRET_KEY`: used by Litestream only. Scoped to `gitly-db`.

The first admin also needs a way to do two-factor sign-in. Add `GITLY_SECRET_KEY` (from `openssl rand -base64 48`) to `.env`, or set up email there and use a real admin address. Without either, the backend does not start when `GITLY_ADMIN_USERNAME` is set.

Then start the stack:

```bash
GITLY_ADMIN_USERNAME=alice \
GITLY_ADMIN_EMAIL=alice@test.com \
GITLY_ADMIN_PASSWORD=changeme123 \
docker compose up --build -d
```

- Web UI: `http://localhost:3000`
- Backend API & Git Smart HTTP: `http://localhost:8080` (healthcheck at `/healthz`)
- Git SSH: `localhost:2222`

To create an admin user later in a running Compose stack (run `docker compose up --build -d` first):

```bash
docker compose exec backend gitly admin create \
  --username alice \
  --email alice@test.com \
  --password changeme123
```

_(Or, if the stack is not running yet, use `docker compose run --rm backend admin create ...`.)_

#### Backups

- **Database:** Litestream replicates it to SeaweedFS continuously. To restore, stop the backend, remove the `gitly-db` volume, and start the stack again. `db-restore` pulls the replica. See [docs/backend/setup.md](docs/backend/setup.md#backup-and-restore) for details and point-in-time restore.
- **Attachments:** they live in the SeaweedFS `seaweedfs-data` volume. Back up that volume.
- **Git repos:** they live in `./data/repos`. Back that up too. Litestream does not cover repos.

This stack does not make the `.tar.gz` archives that `gitly restore` reads. Use the steps above to restore it. The archives come from the daily backup of the [SST deploy](docs/deployment.md#restore-a-backup).

## Git over HTTPS and SSH

### HTTPS (Personal Access Tokens)

Create a Personal Access Token (`glp_...`) under **Settings -> Personal Access Tokens** with `repo:read` (clone/fetch) or `repo:write` (push).

```bash
git clone http://localhost:8080/alice/my-repo.git
```

When prompted for credentials (or for private repos / pushes), enter your Gitly username (or a placeholder such as `x-access-token`, `token`, or `git`) and paste the `glp_...` token as the password. Account username + password authentication is also accepted over HTTP Basic Auth, except for admins and users with two-factor sign-in. They must use a token or SSH.

### SSH

Add your SSH public key under **Settings -> SSH Keys**, then clone or push over the built-in SSH server:

```bash
git clone ssh://git@localhost:2222/alice/my-repo.git
```

_(When `GITLY_SSH_PORT=22`, Gitly formats clone URLs in SCP-style as `git@<host>:owner/repo.git`.)_

The SSH server stores its auto-generated Ed25519 host key at `$GITLY_DATA_DIR/ssh_host_ed25519_key` and rejects interactive shell sessions.

## Environment Variables

### Backend (`backend/internal/config/config.go`)

| Variable               | Default (Binary)        | Docker Compose          | Description                                                                             |
| ---------------------- | ----------------------- | ----------------------- | --------------------------------------------------------------------------------------- |
| `GITLY_HTTP_ADDR`      | `127.0.0.1:8080`        | `0.0.0.0:8080`          | Bind address for HTTP API, `/healthz`, and Git Smart HTTP                               |
| `GITLY_SSH_ADDR`       | `127.0.0.1:2222`        | `0.0.0.0:2222`          | Bind address for the built-in Git SSH server                                            |
| `GITLY_PUBLIC_URL`     | `http://localhost:3000` | `http://localhost:3000` | Public web origin used for CSRF validation and user setup links                         |
| `GITLY_GIT_HTTP_URL`   | `http://localhost:8080` | `http://localhost:8080` | Base URL shown for HTTP(S) repository clone URLs                                        |
| `GITLY_SSH_HOST`       | `localhost`             | `localhost`             | Hostname shown for SSH repository clone URLs                                            |
| `GITLY_SSH_PORT`       | `2222`                  | `2222`                  | Port shown for SSH clone URLs (`22` uses `git@host:owner/repo.git`)                     |
| `GITLY_DATA_DIR`       | `./data`                | `/var/lib/gitly/data`   | Directory storing `gitly.db`, bare `repos/`, `attachments/`, and SSH host key           |
| `GITLY_DB_PATH`        | `<data>/gitly.db`       | `/var/lib/gitly/db/gitly.db` | SQLite database file                                                               |
| `GITLY_REPOS_DIR`      | `<data>/repos`          | `<data>/repos`          | Directory storing bare Git repositories                                                 |
| `GITLY_STORAGE_TYPE`   | `local`                 | `s3`                    | Attachment storage: `local` (files in `<data>/attachments/`) or `s3`                    |
| `GITLY_S3_ENDPOINT`    | _(empty)_               | `http://seaweedfs:8333` | Full URL of the S3-compatible API (used with `s3`)                                      |
| `GITLY_S3_REGION`      | `us-east-1`             | `us-east-1`             | S3 region                                                                               |
| `GITLY_S3_BUCKET`      | _(empty)_               | `gitly-attachments`     | Bucket for attachments. It must already exist                                           |
| `GITLY_S3_ACCESS_KEY`  | _(empty)_               | from `.env`             | S3 access key                                                                           |
| `GITLY_S3_SECRET_KEY`  | _(empty)_               | from `.env`             | S3 secret key                                                                           |
| `GITLY_S3_BASE_PATH`   | `attachments/`          | `attachments/`          | Key prefix inside the bucket                                                            |
| `GITLY_ATTACHMENT_QUOTA` | `250MiB`              | `250MiB`                | Total size of attachments one user may store, across all repos. A byte count, or a number with `KiB`, `MiB`, or `GiB` (any case). `0` means no limit. Uploads over it get 413. An invalid value stops startup |
| `GITLY_MAX_PUSH_SIZE`  | `1GiB`                  | `1GiB`                  | Largest pack one Git push may send, over HTTPS or SSH. A byte count, or a number with `KiB`, `MiB`, or `GiB` (any case). Must be above `0` and at most `1GiB`. A larger push is rejected and creates no refs. An invalid value stops startup |
| `GITLY_MAX_DIFF_FILES` | `5000`                  | `5000`                  | Most changed files a commit, compare, or pull request diff may have and still be shown. A whole number from `1` to `10000`. Over the limit, the diff shows as too large to display; commits still show, and merging works up to a separate fixed limit of 100,000 changed files per side. An invalid value stops startup |
| `GITLY_MAX_REPO_SIZE`  | `3GiB`                  | `3GiB`                  | Largest size one repo may grow to on disk. Each push may send only the room left under it, and a repo at the limit accepts only pushes that delete refs. Forks of a repo over it get 413. A byte count, or a number with `KiB`, `MiB`, or `GiB` (any case). `0` means no limit. An invalid value stops startup. See [repository size limits](docs/backend/git.md#repository-size-limits) |
| `GITLY_REPO_QUOTA`     | `10GiB`                 | `10GiB`                 | Total size of all repos one user owns. Pushes by collaborators count against the owner. Same format as `GITLY_MAX_REPO_SIZE`. `0` means no limit. An invalid value stops startup |
| `GITLY_SECURE_COOKIES` | automatic               | automatic               | `true` or `false` forces the `Secure` attribute on session cookies. Unset, empty, or invalid means automatic: `Secure` when `GITLY_PUBLIC_URL` starts with `https://`. With `Secure`, the cookie is named `__Host-gitly_session`, otherwise `gitly_session` |
| `GITLY_SESSION_IDLE_TIMEOUT` | `24h`             | `24h`                   | Sign a web session out after this long without a request. A Go duration such as `24h` or `90m`, from `5m` to `720h`. Sessions also end 30 days after sign-in. An invalid value stops startup |
| `GITLY_ADMIN_USERNAME` | _(empty)_               | _(empty)_               | Optional initial admin username bootstrapped on startup if no admin exists              |
| `GITLY_ADMIN_EMAIL`    | _(empty)_               | _(empty)_               | Optional initial admin email (defaults to `<GITLY_ADMIN_USERNAME>@gitly.local`). Set a real address for emailed sign-in codes |
| `GITLY_ADMIN_PASSWORD` | _(empty)_               | _(empty)_               | Optional initial admin password (min 8 characters; required with username to bootstrap) |
| `GITLY_MAIL_PROVIDER`  | _(empty)_               | _(empty)_               | Email provider: `cloudflare` or `resend` (any case). Empty means email is off. Any other value stops startup |
| `GITLY_CF_ACCOUNT_ID`  | _(empty)_               | _(empty)_               | Cloudflare account ID for sending email (Cloudflare provider)                           |
| `GITLY_CF_API_TOKEN`   | _(empty)_               | _(empty)_               | Cloudflare API token with the **Email Sending: Edit** permission (Cloudflare provider)  |
| `GITLY_RESEND_API_KEY` | _(empty)_               | _(empty)_               | Resend API key with **Sending access** (Resend provider)                                |
| `GITLY_MAIL_FROM`      | _(empty)_               | _(empty)_               | Sender address, on a domain verified with your email provider                           |
| `GITLY_MAIL_FROM_NAME` | instance name           | instance name           | Sender display name. Defaults to the instance name                                      |
| `GITLY_INSTANCE_NAME`  | `Gitly`                 | `Gitly`                 | Instance name shown in the web UI, emails, and the authenticator app. Up to 64 characters, no control characters. Set it on both the backend and the web server. An invalid value stops the backend at startup. The web server logs a warning and uses the default |
| `GITLY_INSTANCE_DESCRIPTION` | `Self-hosted git server and code collaboration` | `Self-hosted git server and code collaboration` | Instance tagline shown in the web UI. Up to 200 characters, no control characters. Set it on both the backend and the web server. An invalid value stops the backend at startup. The web server logs a warning and uses the default |
| `GITLY_SECRET_KEY`     | _(empty)_               | _(empty)_               | Key that encrypts stored secrets. Needed for authenticator app two-factor. At least 32 characters. Bootstrapping or creating an admin needs it, unless email works and the admin has a real address |
| `GITLY_TRUSTED_PROXIES` | loopback and private ranges | loopback and private ranges | Comma-separated IPs or CIDRs of reverse proxies whose `X-Forwarded-For` is believed for rate limits. Default: `127.0.0.0/8,::1/128,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fc00::/7`. `none` trusts no proxy. An invalid value stops startup |

Attachment bytes go through the storage layer. Git repos always stay on the local filesystem, because git needs one. With `GITLY_STORAGE_TYPE=s3`, the backend checks at startup that the bucket exists and fails to start if it does not. It never creates buckets.

Rate limits key by client IP. Gitly reads the client IP from `X-Forwarded-For` only when the request comes from an address in `GITLY_TRUSTED_PROXIES`, so the default works behind Caddy and the web server on the same host or Docker network. Anyone who can reach the backend port from a trusted address can set `X-Forwarded-For` and pick their own rate-limit key, so keep port 8080 reachable only from your proxies, or list just their addresses. Failed password checks are also limited per account. See [docs/backend/security.md](docs/backend/security.md#rate-limiting).

Email is off unless you set `GITLY_MAIL_PROVIDER`. With email off, Gitly sends no notifications, forgot password sends nothing, and admins get the invite link to share by hand. `GITLY_PUBLIC_URL` must be the address users open, because email links are built from it.

### Choosing an email provider

Set `GITLY_MAIL_PROVIDER` to `cloudflare` or `resend`. The value is not case-sensitive. There is no default: when it is empty, email is off. Any other value stops startup. `GITLY_MAIL_FROM` and `GITLY_MAIL_FROM_NAME` are shared by both providers.

- **Cloudflare Email Service** needs `GITLY_CF_ACCOUNT_ID`, `GITLY_CF_API_TOKEN`, and `GITLY_MAIL_FROM`. Cloudflare Email Sending needs the Workers Paid plan.
- **Resend** needs `GITLY_RESEND_API_KEY` and `GITLY_MAIL_FROM`. First verify the sending domain in Resend by adding its SPF and DKIM DNS records. Then create an API key with "Sending access" limited to that domain.

If `GITLY_MAIL_PROVIDER` is empty, email stays off. Any `GITLY_CF_ACCOUNT_ID`, `GITLY_CF_API_TOKEN`, `GITLY_RESEND_API_KEY`, or `GITLY_MAIL_FROM` you set is ignored, and the startup log says so. If the provider is set but its required settings are incomplete, the backend stops at startup. You may set both providers' credentials at once. Only the selected one is used, so switching is one variable. The startup log names the provider in use.

**Upgrading:** if you already send email through Cloudflare, add `GITLY_MAIL_PROVIDER=cloudflare`. Without it, email turns off after the upgrade, and the startup log says the mail settings are ignored.

Both providers retry once after 2 seconds on a 429 or 5xx reply or a network error. Resend also gets an idempotency key with each message, reused on the retry, so a retry cannot send a duplicate.

Users can turn on two-factor sign-in in Settings, with an authenticator app (TOTP, with recovery codes), email codes, or both. Email codes need email to be on. Authenticator apps need `GITLY_SECRET_KEY`, which encrypts the TOTP secrets in the database. Generate one with `openssl rand -base64 48`. A key shorter than 32 characters stops the backend at startup. Keep the key with your database backups: if it is lost, users with an authenticator app can sign in only with a recovery code, or after their two-factor is reset. Users with two-factor on must use a personal access token or SSH, not their password, for Git.

Admins must have two-factor sign-in. An admin without an authenticator app gets emailed codes when email works and their address is real. Without that, they must set up an authenticator app at sign-in. Admins also confirm their identity before they change users. See [docs/backend/security.md](docs/backend/security.md#admins-and-two-factor).

### Web (`web/server.mjs` & `web/vite.config.ts`)

| Variable        | Default                 | Docker Compose        | Description                                                                  |
| --------------- | ----------------------- | --------------------- | ---------------------------------------------------------------------------- |
| `HOST`          | `127.0.0.1`             | `0.0.0.0`             | Bind host for `web/server.mjs`                                               |
| `PORT`          | `3000`                  | `3000`                | Listen port for `web/server.mjs`                                             |
| `GITLY_API_URL` | `http://127.0.0.1:8080` | `http://backend:8080` | Upstream backend URL used for SSR API fetches and `/api` + Git HTTP proxying |

## Running Tests

Run the full test and typecheck suite:

```bash
make test
```

Or run each individually:

```bash
make test-backend     # Go unit & integration tests (backend: go test ./...)
make generate-backend  # Regenerate templ email templates (backend: go tool templ generate)
make preview-emails    # Render every email with sample data into backend/build/emails/
make typecheck-web    # TypeScript typecheck (web: bun run typecheck)
```
