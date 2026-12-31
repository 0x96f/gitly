# Backend setup

How to build, run, and reset the backend on its own. For the full stack (web UI, Docker Compose, quick start) and the environment variable table, see the [root README](../../README.md). For the web side see [../frontend/](../frontend/).

## Prerequisites

- Go 1.26 or newer (`backend/go.mod` says `go 1.26.0`).
- Git 2.40 or newer on `PATH`. The backend runs the `git` CLI for everything. It needs `git merge-tree --write-tree` (added in 2.38) for mergeability checks and merges, and its `--merge-base` option (added in 2.40) for rebase merges.
- No C compiler. The SQLite driver (`modernc.org/sqlite`) is pure Go, and release builds use `CGO_ENABLED=0`.

## Run in development

From the repository root:

```bash
make dev-backend
```

This runs `cd backend && GITLY_DATA_DIR="$(DATA_DIR)" go run ./cmd/gitly serve`. `DATA_DIR` defaults to `<repo root>/data` (override with `make dev-backend DATA_DIR=/tmp/gitly`). The directory is created if needed and is ignored by Git (`.gitignore` lists `data/`, `*.db`, `*.db-wal`, `*.db-shm`).

Defaults bind to `127.0.0.1:8080` (HTTP) and `127.0.0.1:2222` (SSH). Check it is up:

```bash
curl http://127.0.0.1:8080/healthz    # {"ok":true}
```

You can also run it by hand: `cd backend && GITLY_DATA_DIR=./data go run ./cmd/gitly serve`. With no subcommand, `serve` is the default.

The web UI is not needed to work on the backend. Any HTTP client works. Note that mutating requests that use a session cookie need the `X-Gitly-CSRF: 1` header, and the `Origin` (if sent) must match `GITLY_PUBLIC_URL`. A Bearer token avoids both (see [security.md](security.md)).

## Build

```bash
make build-backend
```

This first runs `make generate-backend` (`go tool templ generate`) to refresh the email templates. Then it runs `cd backend && mkdir -p bin && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/gitly ./cmd/gitly`. The output is `backend/bin/gitly` (ignored by Git). It is a single static binary. Migrations are embedded in it.

## Migrations

Migrations run automatically every time the server (or any subcommand) opens the database. To apply them and exit:

```bash
make migrate            # or: gitly migrate
```

To add one, see [recipes.md](recipes.md#add-a-migration). How the runner works is in [database.md](database.md).

## Create an admin

There is no sign-up. Create the first admin with the CLI or the bootstrap variables.

Admins need two-factor sign-in. So creating one needs email that works and a real address (not `@gitly.local`), or `GITLY_SECRET_KEY` with at least 32 characters for an authenticator app. Set the same values for the CLI and the server. For local work, a secret key is the simplest:

```bash
openssl rand -base64 48                        # run once, keep the value
export GITLY_SECRET_KEY='<paste the value>'    # in every shell that runs gitly
make admin USERNAME=alice EMAIL=alice@test.com PASSWORD=changeme123 DISPLAY_NAME="Alice"
# or: gitly admin create --username alice --email alice@test.com --password changeme123 [--display-name Alice]
```

- `--username`, `--email`, and `--password` are required. The password must be at least 8 characters.
- If `--display-name` is empty, the username is used.
- The command fails with a conflict error if the username or email already exists. It does not check whether another admin exists.
- The command and the bootstrap fail when the admin could use no two-factor method ([security.md](security.md#admins-and-two-factor)).
- At the first sign-in, an admin without email codes must set up an authenticator app.
- `gitly admin set-email --username alice --email alice@developer.com` changes an address. It signs the user out, revokes their open invite and reset links, and ends their live codes.
- `gitly admin reset-2fa --username alice` removes a user's two-factor methods.
- Bootstrap alternative: start the server with `GITLY_ADMIN_USERNAME` and `GITLY_ADMIN_PASSWORD` (and `GITLY_ADMIN_EMAIL`, needed for email codes). The account is created only if no admin exists yet. Details are in [architecture.md](architecture.md#startup-sequence-cmdserve).

Other users are created by an admin through the API (`POST /api/v1/admin/users`), see [api.md](api.md).

## Reset local data

Everything is under the data directory ([layout](architecture.md#data-directory-layout)). Stop the server, then:

```bash
rm -rf data        # the default DATA_DIR from make targets
```

The next start recreates the directories, the database, and a new SSH host key. If you want to keep the host key (so SSH clients do not warn about a changed key), delete only `data/gitly.db*`, `data/repos`, and `data/attachments`.

Do not delete only the database or only `repos/`. Bare repos are named by numeric repo ID, and a fresh database reuses IDs from 1, so old repo directories would be attached to new repos.

## Backup and restore

This section covers the default Docker Compose stack (SeaweedFS and Litestream). It does not make `.tar.gz` backup archives. To restore an archive from the SST deploy with `gitly restore`, see [Restore a backup](../deployment.md#restore-a-backup). The restore lock does not cover the Litestream container, so stop the whole stack (`docker compose down`) before you run `gitly restore` against this stack.

What is stored where:

| Data | Where | How it is protected |
| --- | --- | --- |
| SQLite database | Named volume `gitly-db`, at `/var/lib/gitly/db/gitly.db` | Litestream replicates the WAL to `s3://gitly-db/gitly.db` in SeaweedFS |
| Attachments | SeaweedFS, bucket `gitly-attachments`, in the `seaweedfs-data` volume | Back up the `seaweedfs-data` volume |
| Git repos and SSH host key | `./data` bind mount (`./data/repos`) | Back up `./data`. Litestream does not cover repos |

Keep the database backup and the repos backup close in time. Repos are named by numeric repo ID, so a restored database must match the repos on disk.

A backup taken during a repo delete can include `<id>.git.deleting-<hex>` directories under `repos/`. These are repos moved aside by a delete, not live repos. The backend removes them, or restores them if their repo row still exists, at startup and every hour ([git.md](git.md#repository-delete-and-trash)). Do not copy one over a live `<id>.git` directory.

**Restore the database.** Stop the backend, remove the `gitly-db` volume, and start the stack again:

```bash
docker compose stop backend litestream
docker compose rm -f backend litestream db-restore volume-init
docker volume rm gitly_gitly-db   # "<compose project>_gitly-db"; check with: docker volume ls
docker compose up -d
```

`db-restore` runs `litestream restore -if-db-not-exists -if-replica-exists`. On an empty volume with a replica in SeaweedFS, it restores the database before the backend starts. This also recovers the database on a fresh host, once `seaweedfs-data` is back.

For point-in-time restore, run `litestream restore -timestamp <time>` against the replica. See the Litestream docs.

**Upgrade an existing Compose install.** Older installs kept everything in `./data`. Do these steps before the first start of the new stack:

1. Stop the old stack so the database has no leftover `-wal` file. Then copy the database into the `gitly-db` volume, owned by uid 10001. Compose creates the volume and runs this through the `volume-init` service:

   ```bash
   docker compose down
   docker compose run --rm --no-deps --user 0 -v ./data:/old:ro --entrypoint sh volume-init \
     -c 'cp /old/gitly.db /var/lib/gitly/db/ && chown 10001:10001 /var/lib/gitly/db/gitly.db'
   ```

   If you skip this step, the backend refuses to start. It sees `./data/gitly.db` but no database at `GITLY_DB_PATH`, and it stops rather than create an empty database.

2. Start the new stack with `./data/attachments` still mounted.
3. Copy the attachments into SeaweedFS from inside the backend container:

   ```bash
   docker compose exec backend gitly storage migrate --from local --to s3
   ```

   The command never deletes the source files. Check the attachments in the UI, then remove `./data/attachments` yourself.

## Configuration behavior

The variable names, defaults, and meanings are in the [root README](../../README.md#environment-variables). These details come from `backend/internal/config/config.go` and are not in the README:

- Values are read once at startup (`config.Load`). Changing the environment needs a restart.
- Leading and trailing whitespace is trimmed. An empty or whitespace-only value counts as unset and the default is used.
- `GITLY_PUBLIC_URL` and `GITLY_GIT_HTTP_URL` have all trailing slashes removed. `GITLY_PUBLIC_URL` is compared to the `Origin` header for CSRF and is used to build setup links.
- Invalid values fall back silently, with no error or log line:
  - `GITLY_SSH_PORT` that is not an integer from 1 to 65535 becomes `2222`.
  - `GITLY_SECURE_COOKIES` that `strconv.ParseBool` cannot parse is treated as unset. The session cookie is then `Secure` when `GITLY_PUBLIC_URL` starts with `https://` (any case), and not otherwise. Accepted values are `1`, `t`, `T`, `TRUE`, `true`, `True`, `0`, `f`, `F`, `FALSE`, `false`, `False`.
- Some values are checked by `Config.Validate`, and an invalid one stops `serve` at startup:
  - `GITLY_TRUSTED_PROXIES` that is not a comma-separated list of IPs or CIDRs, or `none`.
  - `GITLY_ATTACHMENT_QUOTA` that is not a byte count or a number with `KiB`, `MiB`, or `GiB`. `0` is allowed and means no limit.
  - `GITLY_MAX_PUSH_SIZE` that is not a valid size, is `0`, or is above `1GiB`.
  - `GITLY_MAX_DIFF_FILES` that is not a whole number from `1` to `10000`.
  - `GITLY_MAX_REPO_SIZE` and `GITLY_REPO_QUOTA` that are not a byte count or a number with `KiB`, `MiB`, or `GiB`. `0` is allowed and means no limit.
  - `GITLY_SESSION_IDLE_TIMEOUT` that is not a Go duration such as `24h` or `90m`, or is outside `5m` to `720h`. Only `serve` checks it. `migrate` and `admin` do not.
- `GITLY_INSTANCE_NAME` and `GITLY_INSTANCE_DESCRIPTION` are trimmed. Empty means the default (`Gitly` and `Self-hosted git server and code collaboration`). A value that is not valid UTF-8, has a control or format character (CR, LF, tab, U+2028, bidi overrides), or is over 64 characters (name) or 200 (description) stops startup, because these values go into email headers. `GITLY_MAIL_FROM_NAME` defaults to the instance name and has the same character check. The web server reads the same two variables for the UI, so set them on both; the compose files and the SST deploy pass them to both. The name is also the authenticator app issuer; a `:` in it is shown as a space there.
- `GITLY_SSH_HOST` and `GITLY_SSH_PORT` only change the clone URLs shown to users. The SSH listener uses `GITLY_SSH_ADDR`. Keep them consistent yourself.
- The admin password is not trimmed. The admin username and email are.
- When `GITLY_DB_PATH` is set, `<data>/gitly.db` exists, and no file exists at `GITLY_DB_PATH`, `serve` exits with an error (`Config.CheckLegacyDB`). This stops an upgraded install from starting on a new, empty database.
- `GITLY_STORAGE_TYPE` is lowercased. `local` (or empty) keeps attachments on disk. With `s3`, startup checks that the bucket exists (HeadBucket) and fails if it does not. Gitly does not create buckets. `attachments/` is created only for local storage.
- `GITLY_DB_PATH` and `GITLY_REPOS_DIR` override the default `<data>/gitly.db` and `<data>/repos`.
- A bad bootstrap password (under 8 characters), or a bootstrap admin who could use no two-factor method, makes `serve` fail at startup. A bad listen address fails when that server starts, and the process exits.

## Docker image

`Dockerfile.backend` has two stages.

- **Build stage:** `golang:1.26-alpine`. Downloads modules, runs `go tool templ generate`, then builds `./cmd/gitly` with `CGO_ENABLED=0 -trimpath -ldflags="-s -w"` into `/out/gitly`.
- **Run stage:** `alpine:3.21` with `git`, `ca-certificates`, and `tzdata` installed. The binary is at `/usr/local/bin/gitly`.
- **User:** a non-root user `gitly` (uid 10001, home `/var/lib/gitly`). The data directory `/var/lib/gitly/data` is created and owned by it.
- **Environment defaults:** `GITLY_HTTP_ADDR=0.0.0.0:8080`, `GITLY_SSH_ADDR=0.0.0.0:2222`, `GITLY_DATA_DIR=/var/lib/gitly/data`.
- **Ports and volume:** `EXPOSE 8080 2222`, `VOLUME /var/lib/gitly/data`. Mount persistent storage there. In `docker-compose.yml` it is `./data:/var/lib/gitly/data`, and the database is on the separate named volume `gitly-db` (see [Backup and restore](#backup-and-restore)). The process runs as uid 10001 and runs `EnsureDirs` at startup, so a bind-mounted host directory must be writable by that user.
- **Healthcheck:** `wget -q -O /dev/null http://127.0.0.1:8080/healthz` every 10 seconds (3 second timeout, 5 second start period, 5 retries). It checks only HTTP, not SSH. `/healthz` does not touch the database.
- **Entrypoint:** `gitly`, default command `serve`. So extra commands go after the image name, for example `docker compose run --rm backend admin create --username alice ...`.

Build it alone with `docker build -f Dockerfile.backend -t gitly-backend .` from the repository root (the build context must be the root, because the Dockerfile copies `backend/`).
