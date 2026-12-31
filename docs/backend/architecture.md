# Architecture

## Process model

One binary (`backend/cmd/gitly/main.go`) runs two servers in one process:

- An HTTP server. It serves the REST API under `/api/v1/`, Git Smart HTTP, and `/healthz`.
- A built-in SSH server for `git-upload-pack` and `git-receive-pack`.

Both share one `store.Store`, one `git.Engine`, and one `api.TransportAdapter`.

### Subcommands

`run` in `main.go` picks the subcommand: `serve` (the default), `migrate`, `admin create`, `admin set-email`, `admin reset-2fa`, `storage migrate`, and `restore`. All of them call `config.Load`. `migrate` and the `admin` commands then call `openCLIDB`, which checks for an interrupted restore, then calls `Config.EnsureDirs` and `db.Open`. They take no lock, so they can run next to a live server. `serve` does its own checks ([below](#startup-sequence-cmdserve)). `db.Open` applies migrations, so `migrate` is just "open the database and exit". `restore` swaps a backup archive into the data directory while the server is stopped ([Restore a backup](../deployment.md#restore-a-backup)). `storage migrate --from <local|s3> --to <local|s3>` copies every attachment object from one storage backend to the other. It does not open the database, never deletes the source, and refuses objects over 64 MiB.

### Startup sequence (`cmdServe`)

1. `config.Load()` reads the environment.
2. `backup.CheckNoInterruptedRestore` refuses to start if `<data>/gitly.restore-in-progress` exists, which means a restore is moving files or died while it did. Run `gitly restore` again to recover. This comes before `EnsureDirs`, which would create an empty repos directory where the old one must be put back.
3. `EnsureDirs()` creates the data and repos directories, and `attachments/` only when storage is local, with mode 0700 (and chmods them to 0700 if they already exist).
4. `serve` takes an exclusive lock on `<data>/gitly.lock` and holds it until it exits, so `gitly restore` cannot replace the data under it. Then it checks the marker again, because a restore may have started and died since step 2.
5. `db.Open()` opens SQLite at `GITLY_DB_PATH`, sets pragmas, runs pending migrations, and chmods the DB files to 0600.
6. `store.New()` wraps the connection.
7. `bootstrapAdmin()` creates the first admin. It only runs if `GITLY_ADMIN_USERNAME` and `GITLY_ADMIN_PASSWORD` are both set and no admin exists. The password must be at least 8 characters. The email defaults to `<username>@gitly.local`. It fails startup when the admin could use neither emailed codes nor an authenticator app ([security.md](security.md#admins-and-two-factor)). Then `serve` logs a warning that names any active admins in that state.
8. `git.NewEngine(cfg.ReposDir())`.
9. `newMailer(cfg)` builds the email sender for the provider in `GITLY_MAIL_PROVIDER` (`cloudflare` or `resend`). There is no default. If it is empty, email is off, and startup logs that any other mail settings are ignored because `GITLY_MAIL_PROVIDER` is not set. If the selected provider's settings are incomplete, or the value is unknown, startup fails. The startup log names the provider.
10. `api.NewServer(cfg, store, engine, api.WithMailer(mailer))`. This builds the `TransportAdapter`, the Git HTTP handler, the rate limiters, and the notifier, and registers routes.
11. `protect.InstallHook` creates the `git-hooks/pre-receive` symlink, and `SetHooksDir` passes the directory to the transport adapter.
12. `gitssh.NewServer(...)` loads or generates the host key. It gets `apiServer.Transport().SSHBackend()` as its backend.
13. The HTTP server starts with `ReadHeaderTimeout` 10s and `IdleTimeout` 120s. There is no read, write, or request timeout, so long Git transfers are not cut off.
14. The SSH server starts in its own goroutine.
15. The maintenance loop starts (`StartMaintenance`). It runs in the background, so startup does not wait for it. See [Background work](#background-work).

### Shutdown

On SIGINT or SIGTERM, or when either server returns an error, `cmdServe` calls `shutdown` (`cmd/gitly/main.go`). After a server error it still returns that error, so one failing server takes down the other. The whole shutdown takes at most 25 seconds (`shutdownTimeout`):

1. The HTTP and SSH servers stop at the same time (`stopServers`). Both take no new requests and wait for running ones, for at most 20 seconds (`serverStopTimeout`). SSH connections are closed at once. The HTTP `Shutdown` also calls `api.Server.BeginShutdown` (registered with `RegisterOnShutdown`), which tells the Git HTTP handler to stop running pushes, and tells `OnPush` to finish soon.
2. `WaitBackground` waits for running background jobs.
3. The maintenance loop stops. A run in progress is canceled.
4. The mailer stops taking email and sends what is queued. Whatever is still queued when the 25 seconds are over is dropped.

Steps 2 to 4 always have at least 5 seconds, because the servers get only 20.

The 20 seconds fit the slowest push over HTTP or SSH: 5 seconds to finish, SIGTERM, 5 more until SIGKILL ([git.md](git.md#pushes-that-outlive-the-client)), 5 for `OnPush` ([git.md](git.md#transportadapter-and-onpush)), and 5 to stop a git command that `OnPush` started. If a server is still not done, the error is logged and shutdown goes on.

Both compose files set `stop_grace_period: 30s`, so Docker does not kill the backend while git updates refs. `shutdownTimeout` must stay below that. A test checks it.

### Background work

Three kinds of work run in the background of the backend process.

- **Background jobs** (`Server.runInBackground`, `api/server.go`). A handler starts a job and replies without waiting. Forgot password uses this. Each job has the request's values but not its cancellation, and stops after 30 seconds. At most 8 run at once. Any more are logged (`<name>: too many background jobs, dropped`) and dropped. `WaitBackground` waits for running jobs at shutdown.
- **Maintenance** (`Server.StartMaintenance`, `api/maintenance.go`). One goroutine. At startup it runs `RunMaintenance`, then `BackfillRepoSizes`. After that, `RunMaintenance` runs every hour. `RunMaintenance` deletes expired sign-in records ([database.md](database.md#cleanup)) and sweeps repository trash ([git.md](git.md#repository-delete-and-trash)). `BackfillRepoSizes` measures every repo and saves its size, and it runs only at startup ([git.md](git.md#repository-size-limits)). `Maintenance.Stop` cancels the loop and waits for it.
- **Email queue** (`mail`). Notification email is sent from an in-memory queue. See [the package map](#package-map).

The maintenance job logs these lines:

| Line | When |
| --- | --- |
| `maintenance: deleted N expired sessions, N invite and reset links, N two-factor challenges` | Only when at least one row was deleted |
| `maintenance: delete expired sign-in records: <error>` | The cleanup failed. The trash sweep still runs |
| `maintenance: removed N deleted repository directories` | Trash whose repo row was gone was removed |
| `maintenance: restored repository files from <path>: the repository was not deleted` | A crash left the files moved aside, so they were restored |
| `maintenance: left <path> in place: its repository still exists` | Trash kept for a live repo |
| `maintenance: sweep trash: <error>` | The sweep hit an error. Other trash is still handled |
| `maintenance: recorded the size of N repositories` | Once, at startup, after the size backfill |
| `maintenance: repo <id>: measure size: <error>` or `save size: <error>` | One repo was skipped in the backfill |

---

## Package map

All packages are under `backend/internal/` unless noted.

| Package | Responsibility | Key files |
| --- | --- | --- |
| `cmd/gitly` (`backend/cmd/gitly`) | CLI entry point, wiring, signal handling, admin bootstrap | `main.go` |
| `config` | Reads env vars, computes data paths, creates directories | `config.go` |
| `backup` | Restores a backup archive: extracts and checks it, swaps it in, and recovers from an interrupted swap. Holds the data directory lock | `lock.go`, `extract.go`, `staged.go`, `swap.go`, `restore.go` |
| `db` | Opens SQLite, pragmas, embedded migrations | `db.go`, `migrations/001_initial.sql` |
| `auth` | Password hashing, token generation and hashing, SSH key parsing, CSRF check, name validation, rate limiter | `auth.go`, `validate.go`, `ratelimit.go` |
| `store` | All SQL. Models, queries, filter-query parsing, cleanup of expired sign-in records | `store.go`, `users.go`, `repos.go`, `issues.go`, `pulls.go`, `attachments.go`, `query.go`, `cleanup.go` |
| `git` | Wraps the `git` CLI for bare repos: init, browse, diff, merge, archive, connectivity check | `engine.go`, `browse.go`, `merge.go`, `languages.go`, `fsck.go`, `types.go` |
| `protect` | Protected branch rules, the checks that enforce them, and the `pre-receive` hook. A leaf package | `protect.go`, `hook.go` |
| `githttp` | Git Smart HTTP handler (`info/refs`, `git-upload-pack`, `git-receive-pack`) | `handler.go` |
| `gitssh` | Built-in SSH server for Git commands | `server.go` |
| `limit` | Caps how many things run at once, in total and per key. Used by both Git transports. A leaf package | `limit.go` |
| `storage` | `Storage` interface (Put, Open, Delete, List) for attachment bytes. A local-disk version and an S3 version | `storage.go`, `local.go`, `s3.go` |
| `mail` | Cloudflare Email Service and Resend clients, background send queue, email templates (HTML with [templ](https://templ.guide/), text with embedded `.txt.tmpl` files) | `mail.go`, `cloudflare.go`, `resend.go`, `templates.go`; wording and markup live in the subpackage `mail/templates/` (`*.templ`, generated `*_templ.go` that is committed, `*.txt.tmpl`) |
| `api/types` | JSON response structs of the REST API. Only types, no logic. Imports `store` and `git` | `types.go`, `users.go`, `repos.go`, `git.go`, `issues.go`, `pulls.go` |
| `api` | REST handlers, middleware, route table, transport adapter, email notifications, background jobs and maintenance | `server.go`, `middleware.go`, `auth.go`, `admin.go`, `users.go`, `repos.go`, `git.go`, `issues.go`, `pulls.go`, `attachments.go`, `transport_adapter.go`, `notify.go`, `maintenance.go` |

### Dependency direction

Verified from the Go imports:

```
cmd/gitly -> api, auth, backup, config, db, git, gitssh, mail, protect, store

backup   -> auth, config, db, git, store
api      -> auth, config, git, githttp, gitssh, mail, protect, store, api/types
api/types -> git, store  (response structs only)
store    -> auth, protect   (auth: name validation only)
githttp  -> auth, git, limit, protect
gitssh   -> git, limit, protect
config   -> auth
git, auth, db, limit, protect -> (no internal imports)
mail -> mail/templates (which imports no internal packages)
```

Two design points to keep:

- `githttp` and `gitssh` do not know about the store. They define a small `Backend` interface each. `api/transport_adapter.go` implements both. This is the only place where the transports touch the database. If you need a new transport check (for example, a new permission rule), add it to the interface and the adapter.
- `store` does not import `git`. Anything that needs both database state and repository state is orchestrated in `api` handlers (for example create repo, fork, merge).

---

## Data directory layout

By default everything lives under `GITLY_DATA_DIR` (default `./data`). `GITLY_DB_PATH` and `GITLY_REPOS_DIR` can move the database and the repos elsewhere. With `GITLY_STORAGE_TYPE=s3`, attachments are in the bucket and there is no `attachments/` directory. Paths come from `config.Config` methods.

```
<data>/                          0700   created by EnsureDirs
  gitly.db                       0600   SQLite database
  gitly.db-wal, gitly.db-shm     0600   chmodded at open if they exist
  gitly.lock                            locked by serve while it runs
  gitly.restore-in-progress             exists only during a restore swap, or after one died
  repos/                         0700
    <repo_id>.git/                      bare repository, one per repositories.id
    <repo_id>.git.deleting-<hex>/       repo moved aside by a delete, removed soon after; see git.md
  attachments/                   0700
    <uuid>                       0600   one file per attachment, no extension
  ssh_host_ed25519_key           0600   created on first start by gitssh
  git-hooks/                     0755   created at serve start
    pre-receive                         symlink to the gitly binary (absolute path), see git.md
  *.pre-restore-<UTC time>              old data kept by a restore, beside the path it replaced
  .gitly-restore-<db|repos|key>-<hex>/  staging during a restore, or left by a killed one
```

Details:

- **Restore staging.** Each staging directory is beside the data it replaces: `db` next to the database, `repos` next to the repos directory, and `key` in `<data>`.
- **Repos are named by numeric ID, not by owner or name.** `Engine.RepoPath(id)` returns `<repos>/<id>.git`. User-supplied names never reach the filesystem. This means renaming a repo (`PATCH /repos/{owner}/{repo}` with `name`) does not touch disk. It also means that to find a repo on disk you must look up its ID in the `repositories` table.
- **Bare repo permissions** come from `git init --bare` inside the 0700 `repos/` directory. The code does not chmod them.
- **Attachments.** `handleUploadAttachment` generates a UUID v4, puts the bytes in the configured `storage.Storage` under that key, and stores the same UUID in `attachments.storage_path`. The local version writes one file per key to `attachments/<key>` with mode 0600, through a temp file and an atomic rename. The S3 version stores the object under `GITLY_S3_BASE_PATH` in the bucket. Every key must pass `storage.ValidateKey`: ASCII letters, digits, `-`, `_`, and `.`, not starting with `.`, at most 128 bytes. On read, a `storage_path` that fails this check is treated as not found.
- **Git repos are not in object storage.** Git needs a filesystem, so repos always stay under `GITLY_REPOS_DIR`.
- **One writer, one replicator.** The backend is the only writer of the SQLite file. In Docker Compose, Litestream must be the only process that replicates it. Do not run a second replicator or copy tool against the live file.
- **Git hooks.** `protect.InstallHook` makes `git-hooks/pre-receive` at every `serve` start, so it always points at the running binary. A failure stops startup. See [Protected branches](git.md#protected-branches).
- **SSH host key.** `gitssh.LoadOrGenerateHostKey` reads the file if it exists. Otherwise it creates an Ed25519 key, writes it with mode 0600, and creates the parent directory with 0700. A file that exists but cannot be parsed is a startup error. The key is never regenerated automatically.

## Request flow

### REST API

1. `api.Server.ServeHTTP` (`backend/internal/api/server.go`) sets the security headers, then dispatches by path: `/healthz`, `/api/v1/*`, or a Git Smart HTTP path. Anything else gets a JSON 404.
2. `serveAPI` runs the CSRF check on mutating methods, then `withAuth` (session cookie, then Bearer PAT), then rejects mutating requests made with a PAT that lacks `repo:write`. Details: [security.md](security.md).
3. `http.ServeMux` matches the route registered in `registerRoutes` and calls the handler.
4. The handler calls `resolveRepo` (for repo routes), decodes input, and calls `store` and/or `git.Engine`.
5. It answers with `writeJSON` or, on error, `writeStoreError` / `writeGitError` ([database.md](database.md), [git.md](git.md)).

### Git over HTTP

1. `ServeHTTP` sees a Git path (`isGitSmartHTTPPath`) and hands the request to `githttp.Handler`.
2. The handler parses owner, repo, and service, authenticates with HTTP Basic through `Backend.AuthenticateBasic`, and loads access with `Backend.ResolveRepoAccess`. Both are implemented by `api.TransportAdapter`.
3. `authorize` applies the rules per service.
4. The handler runs `git upload-pack` or `git receive-pack` (`--stateless-rpc`) on `repos/<id>.git` and streams the output. After a successful push it calls `OnPush`.

### Git over SSH

1. `gitssh.Server` accepts a TCP connection and does the SSH handshake. Public key auth runs `Backend.AuthenticateSSHKey` with the key fingerprint.
2. A session `exec` request goes through `parseGitCommand`, then `Backend.ResolveRepoAccess`.
3. The server runs `git upload-pack` or `git receive-pack` directly (no shell) and wires it to the channel. After a successful push it calls `OnPush`.

Rules for each transport are in [git.md](git.md).
