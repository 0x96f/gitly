# Backend documentation

The backend is one Go program in `backend/` (module `gitly`). It runs an HTTP server (REST API, Git Smart HTTP, `/healthz`) and a built-in SSH server for Git, and keeps its data in SQLite plus bare Git repositories on disk. It shells out to the `git` CLI for all repository work. Features, quick start, and the environment variable table are in the [root README](../../README.md). The web UI is documented in [../frontend/](../frontend/).

## Files

| File | Read this when |
| --- | --- |
| [architecture.md](architecture.md) | You need the big picture: processes, startup and shutdown, packages and who imports whom, where data lives on disk, how a request flows. |
| [setup.md](setup.md) | You are setting up the backend, running it, building it, creating an admin, resetting local data, or working on the Docker image or config loading. |
| [database.md](database.md) | You are touching SQL, the schema, migrations, store error handling, or issue and PR filter queries. |
| [security.md](security.md) | You are touching login, sessions, tokens, CSRF, permissions, rate limits, or input validation. |
| [api.md](api.md) | You need an endpoint's path, permission, body, or response, or you are adding one. |
| [git.md](git.md) | You are touching the Git engine, merges, Smart HTTP, SSH, or post-push sync. |
| [issues-and-pulls.md](issues-and-pulls.md) | You are touching issues, pull requests, reviews, merging, attachments, or the dashboard. |
| [testing.md](testing.md) | You want to run tests or add some. |
| [recipes.md](recipes.md) | You want step-by-step instructions for adding an endpoint, store method, migration, or Git operation. |
| [known-issues.md](known-issues.md) | You want to know which gaps and sharp edges exist before relying on a behavior. |

## Suggested reading order

1. [architecture.md](architecture.md) for the layout.
2. [setup.md](setup.md) to get it running.
3. [security.md](security.md) and [database.md](database.md), because every change touches permissions or SQL.
4. [api.md](api.md), [git.md](git.md), and [issues-and-pulls.md](issues-and-pulls.md) for the area you are changing.
5. [recipes.md](recipes.md) and [testing.md](testing.md) before you write code.
6. [known-issues.md](known-issues.md) as a checklist of gaps that are not handled.
