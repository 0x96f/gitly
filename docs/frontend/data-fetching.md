# Data fetching

## Backend contract

- API base: `/api/v1`.
- Session cookie: `__Host-gitly_session` over HTTPS, `gitly_session` in local http dev. The name comes from the backend.
- Mutating requests need header `X-Gitly-CSRF: 1` and a matching `Origin` or `Referer`.
- Errors come back as `{"error": "..."}`.

How the backend enforces this: [../backend/security.md](../backend/security.md). Endpoints: [../backend/api.md](../backend/api.md).

## The client: `web/src/lib/api/`

`apiFetch<T>(path, opts)` in `client.ts` is the one HTTP function. `ApiError` lives there too, so import it from `~/lib/api/client`. `api` (from `index.ts`) is a typed client with one file per group: `auth`, `admin`, `user`, `repos`, `git`, `labels`, `issues`, `pulls` and `attachments`.

- Paths are normalized: `/repos/x` becomes `/api/v1/repos/x`. Absolute URLs pass through.
- Base URL: empty string in the browser (same origin). On the server, `GITLY_API_URL` (default `http://127.0.0.1:8080`) with trailing slashes trimmed.
- Server side: sets the `Cookie` header from `opts.cookie`. It never adds the CSRF header, so server-side use is for reads only.
- Browser side: `credentials: 'include'`. For any method other than GET or HEAD it adds `X-Gitly-CSRF: 1`. The browser sets `Origin` itself.
- Sets `Accept: application/json`. Sets `Content-Type: application/json` when there is a body, except for `FormData`.
- 204 returns `undefined`.
- Non-2xx throws `ApiError(status, message)`. The message is the `error` field of the JSON body, else the plain-text body, else the status text.
- Read methods take `ApiRequestOptions` (`cookie`, `signal`). Write methods take none, so they run in the browser only.
- `api.git.rawUrl`, `api.git.archiveUrl` and `api.attachments.url` return same-origin URL strings. They do not fetch.

Query strings go through `buildQuery`, which drops empty values. Path segments go through `encodeSeg`. Use both when you add a method.

## Server functions (SSR)

Server functions use `createServerFn({ method: 'GET' })` with `.validator(...)` and `.handler(...)`. Each handler reads the incoming cookie with `getRequestHeader('cookie')` and passes it to `api.*` as `{ cookie }`. That is how SSR requests act as the signed-in user.

| File | Functions |
| --- | --- |
| `lib/auth-server.ts` | `getCurrentUserFn`, `getDashboardFn`, `getAdminUsersFn`, `getSettingsDataFn`, `getUserProfileFn` |
| `lib/repo-server.ts` | `getRepoFn`, `getRepoOverviewFn`, `getRepoTreeFn`, `getRepoBlobFn`, `getRepoCommitsFn`, `getRepoCommitDetailFn`, `getRepoBranchesFn`, `getRepoTagsFn`, `getRepoStarsFn`, `getRepoForksFn`, `getRepoSettingsDataFn` |
| `lib/theme-server.ts` | `getThemeModeFn` |
| `lib/instance-server.ts` | `getInstanceFn` (instance name and tagline from the web server's `GITLY_INSTANCE_NAME` and `GITLY_INSTANCE_DESCRIPTION` env vars, not the backend API. Values are trimmed and checked like the backend does. Empty or invalid values fall back to the defaults, and an invalid one logs a warning once) |
| `components/issues-prs/server.ts` | `loadIssuesListFn`, `loadNewIssueDataFn`, `loadIssueDetailFn`, `loadPullsListFn`, `loadNewPullDataFn`, `loadPullDetailFn` |

Patterns to copy:

- A 404 becomes a value (`null` or `notFound: true`), so the page renders a "not found" card. Other errors are either returned as an `error` string (the `repo-server.ts` loaders) or rethrown (some auth and issue loaders).
- Secondary data (labels, collaborators, branches) is wrapped in `.catch(() => [])` so a failure there does not break the page.
- Independent calls run with `Promise.all`.
- The issue and PR server functions fetch the current user and repo again (`fetchCurrentUser`, `fetchRepoSafe`) and return them in the loader data, even though the root and layout routes already did.
- Blob, commit and PR loaders also pre-highlight code ([code-and-diffs.md](code-and-diffs.md)).
- Commit and PR loaders ask for a patch only if it is at most 400 KB (`max_patch_bytes`). The browser fetches a larger one with `useFullDiff` ([code-and-diffs.md](code-and-diffs.md#ssr-flow)).

Only the `Cookie` header goes to the backend. The backend's `Set-Cookie` is never relayed by a server function. Login and logout run in the browser against the same-origin `/api` proxy, so the browser stores the cookie.

## Refreshing data after a mutation

The pattern in the code:

1. Call `api.<group>.<method>(...)` from an event handler.
2. Update component state with the response (for example `setIssue(res.issue)`). Detail pages copy loader data into `useState` and re-sync with `useEffect` when the loader data changes.
3. Where other pages depend on the change, call `router.invalidate()`, which re-runs the active loaders. Examples: login, setup, profile save, admin user changes, and `refreshRepo()`.

See [recipes.md](recipes.md) for a step-by-step version.
