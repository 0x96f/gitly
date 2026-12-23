# Frontend docs

The Gitly web app lives in `web/`. It is a TanStack Start app (TanStack Router, TanStack Query, React 19, Tailwind CSS v4, `@pierre/diffs` with `@pierre/highlights`). It renders pages on the server, hydrates them in the browser, and talks to the Go backend through the REST API under `/api/v1`. It holds no data of its own. Bun installs packages and runs scripts. Node 22+ runs the production server `web/server.mjs`.

For features, quick start, env vars and clone instructions, see the [project README](../../README.md). For the Go server, see the backend docs in [../backend/](../backend/architecture.md).

| File | Read this when you |
| --- | --- |
| [architecture.md](architecture.md) | want to know what runs where in dev and prod, how a request flows, or where a folder or file lives |
| [setup.md](setup.md) | need to install, run, build, typecheck, or containerize the web app |
| [routing.md](routing.md) | add or change a page, a search param, a redirect, or ref and path parsing |
| [data-fetching.md](data-fetching.md) | call the API, add a server function, or need data to refresh after a change |
| [auth.md](auth.md) | touch login, setup links, logout, settings, or the admin console |
| [components.md](components.md) | look for an existing component or add one |
| [issues-and-pulls.md](issues-and-pulls.md) | change issue and PR lists, comments, reviews, or the merge box |
| [code-and-diffs.md](code-and-diffs.md) | change file viewing, diffs, syntax highlighting, or inline diff comments |
| [markdown.md](markdown.md) | change Markdown rendering, sanitizing, the editor, or uploads |
| [styling.md](styling.md) | change colors, dark mode, or CSS |
| [recipes.md](recipes.md) | follow a step-by-step task, or sync `lib/types.ts` with the backend |
| [known-issues.md](known-issues.md) | want the gaps and likely bugs found while writing these docs |

## Suggested reading order

1. [architecture.md](architecture.md) for the big picture.
2. [setup.md](setup.md) to get it running.
3. [routing.md](routing.md) and [data-fetching.md](data-fetching.md), which explain how a page gets its data.
4. The topic file for your change (auth, issues and pulls, code and diffs, markdown, styling).
5. [recipes.md](recipes.md) before you start editing.
