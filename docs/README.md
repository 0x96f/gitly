# Gitly docs

These docs explain how Gitly works inside and how to run it in production. For features, quick start, env vars, the CLI, and clone instructions, see the [project README](../README.md).

## Deployment

| Doc | Covers |
| --- | --- |
| [VM deployment](deployment.md) | Hosting Gitly on a Linux VM (Hetzner example), low-traffic sizing, Docker Compose + Caddy, and Cloudflare DNS/proxy setup |

## Backend: Go server ([`backend/`](backend/README.md))

Read these when you change the REST API, auth, the SQLite store, migrations, the Git engine, or the HTTP and SSH transports.

| Doc                                              | Covers                                                          |
| ------------------------------------------------ | --------------------------------------------------------------- |
| [Architecture](backend/architecture.md)          | Process model, packages, data directory, request flow           |
| [Setup](backend/setup.md)                        | Running, building, and configuring the backend on its own       |
| [Database](backend/database.md)                  | SQLite setup, migrations, schema, store conventions             |
| [Security](backend/security.md)                  | Sessions, tokens, CSRF, PAT scopes, visibility, rate limits     |
| [API](backend/api.md)                            | REST endpoint reference                                         |
| [Git](backend/git.md)                            | Git engine, Smart HTTP, SSH, post-push sync                     |
| [Issues and pull requests](backend/issues-and-pulls.md) | Issues, PRs, reviews, merging, attachments               |
| [Testing](backend/testing.md)                    | Test suites and how to run them                                 |
| [Recipes](backend/recipes.md)                    | Adding endpoints, store methods, migrations, Git operations     |
| [Known issues](backend/known-issues.md)          | Gaps and likely bugs found while writing these docs             |

## Frontend: web UI ([`frontend/`](frontend/README.md))

Read these when you change pages, data loading, components, diffs, Markdown, or styling.

| Doc                                                | Covers                                                       |
| -------------------------------------------------- | ------------------------------------------------------------ |
| [Architecture](frontend/architecture.md)           | Dev and prod runtime, request flow, directory map            |
| [Setup](frontend/setup.md)                         | Install, dev server, build, prod server, scripts, checks     |
| [Routing](frontend/routing.md)                     | Route table, layouts, splat parsing, auth redirects          |
| [Data fetching](frontend/data-fetching.md)         | SSR fetches, API client, CSRF header, invalidation           |
| [Auth](frontend/auth.md)                           | Login, setup links, settings, admin console                  |
| [Components](frontend/components.md)               | Component catalog by folder                                  |
| [Issues and pull requests](frontend/issues-and-pulls.md) | Filters, sidebar, comments, reviews, merge box         |
| [Code and diffs](frontend/code-and-diffs.md)       | File viewer, diff viewer, highlighting                       |
| [Markdown](frontend/markdown.md)                   | Rendering, sanitization, editor, attachments                 |
| [Styling](frontend/styling.md)                     | Theme, dark mode, CSS tokens, Tailwind                       |
| [Recipes](frontend/recipes.md)                     | Adding routes, API calls, components; syncing types          |
| [Known issues](frontend/known-issues.md)           | Gaps and likely bugs found while writing these docs          |

## How the pieces fit

```text
browser ──► web (TanStack Start SSR, :3000) ──► backend (Go, :8080) ──► SQLite + bare repos in GITLY_DATA_DIR
                 │  proxies /api/* and Git HTTP        ▲
git client ──────┴─────────── HTTP ────────────────────┤
git client ─────────────────── SSH (:2222) ─────────────┘
```

The web server renders pages on the server and calls the backend REST API at `/api/v1`. It also passes `/api/*` straight through to the backend. The production server, `web/server.mjs`, passes Git Smart HTTP requests through as well. The Vite dev server proxies only `/api`. Git clients can reach the backend over HTTP, either directly or through the web server, and over SSH. The backend is the only process that reads or writes the database and the repositories on disk.

[Agent instructions](../AGENTS.md) hold the repo map, the checks to run, and the rules that span both apps.
