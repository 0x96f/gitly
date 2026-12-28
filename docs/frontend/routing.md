# Routing

TanStack Router, file-based. Each file in `web/src/routes` calls `createFileRoute('<path>')`. `$name` segments are params and a lone `$` is a splat (`params._splat`). The route tree is generated ([setup.md](setup.md)).

## Root: `__root.tsx`

- `beforeLoad` calls `getCurrentUserFn()` (a server function) and puts `currentUser` in the route context. Every child route can read `context.currentUser`. On any error it returns `null`.
- `loader` reads `themeMode` (via `getThemeModeFn` on SSR or `getThemeMode()` in the browser).
- It renders the HTML shell, the stylesheet, Google Fonts links, and `THEME_INIT_SCRIPT` inline in `<head>` ([styling.md](styling.md)).
- It wraps the app in `ThemeProvider` and `RootAuthContext`. `useCurrentUser()` and `useRootAuth()` (`currentUser`, `refreshUser`) read auth context. `refreshUser` calls `router.invalidate()`.
- Its loader also returns `instance` (`{ name, description }`) from `getInstanceFn()`, which reads the web server's `GITLY_INSTANCE_NAME` and `GITLY_INSTANCE_DESCRIPTION` env vars (not the backend API). The browser caches it in a module variable after the first load, so client navigation does not refetch it. It only changes when the web server restarts. `InstanceContext` and `useInstance()` (in `lib/instance.tsx`) expose it to components. Use `useInstance()` for brand text, and never hardcode the instance name.
- Page titles: in a route `head`, destructure `matches` and call `pageTitle(matches, "Settings")` from `lib/instance.tsx`. It returns `Settings — <instance name>`.
- It renders `Topbar` on every page except `/login`, `/forgot-password`, and `/setup/*`.
- `RootNotFound` is the global 404.
- Router defaults (`web/src/router.tsx`): `scrollRestoration: true`, `defaultPreload: 'intent'`, `defaultPreloadStaleTime: 0`.

## Layout route: `$owner/$repo.tsx`

Every `/:owner/:repo/...` page is a child of this route.

- Its loader calls `getRepoFn`. A 404 becomes `repo: null`, which renders `RepoNotFound` instead of the children.
- Otherwise it renders `<RepoFrame>` with `<Outlet />`.
- It keeps the loaded repo in local state. `updateRepoLocal(updater)` changes it without a refetch. `refreshRepo()` calls `router.invalidate()`.
- `RepoFrame` (`components/repo/RepoFrame.tsx`) draws the header (owner/name, visibility, website, star and fork buttons, counts) and the tabs (Code, Issues, Pull requests, Settings). It provides `RepoContext` and wraps content in `DiffWorkerProvider` ([code-and-diffs.md](code-and-diffs.md)).
- Star and fork actions live here. Starring updates the repo optimistically and rolls back if the call fails. Signed-out users are sent to `/login?return_url=...`.
- Child components read the repo with `useRepo()` or `useRepoContext()` (`repo`, `currentUser`, `refreshRepo`, `updateRepoLocal`). Those throw outside `RepoFrame`.
- `RepoFrame` widens the page for `/pulls/<number>`, `/pulls/new` and `/commit/...`.

## Route table

The "Auth" column lists what the route file does itself. Pages that load private data rely on the backend to return 404 or 403.

| File | URL | Shows | Data | Auth or redirect |
| --- | --- | --- | --- | --- |
| `index.tsx` | `/` | Dashboard: your repos, starred repos, recent issues and PRs | loader: `getDashboardFn` | `beforeLoad` redirects to `/login` if signed out |
| `login.tsx` | `/login` | Sign-in form | none; submits with `api.auth.login` | Signed-in users go to `return_url` (sanitized) or `/`. Search: `return_url` |
| `forgot-password.tsx` | `/forgot-password` | Request a password reset email | none; submits with `api.auth.forgotPassword` | Signed-in users go to `/` |
| `setup.$token.tsx` | `/setup/:token` | One-time account setup or password reset form | none on the server; claims the link in the browser with `api.auth.claimSetup` ([auth.md](auth.md#setup-and-reset-links-setuptokentsx)) | none |
| `new.tsx` | `/new` | Create repository | none; `api.repos.create` | redirects to `/login?return_url=/new` |
| `settings.tsx` | `/settings` | Tabs: profile and password, SSH keys, tokens. Search: `tab` (`profile`, `ssh-keys`, `tokens`) | loader: `getSettingsDataFn` | redirects to `/login` |
| `admin.users.tsx` | `/admin/users` | User management console | loader: `getAdminUsersFn` | signed out goes to `/login`; non-admin goes to `/` |
| `$owner/index.tsx` | `/:owner` | User profile: a grid of up to 6 pinned repos (owner edits them in a modal) above the repo list. The repo list is a 2-column card grid, 20 per page, filtered client-side. `ProfileReadmeCard` sits at the top of the main column. After a README save the page calls `router.invalidate()` | loader: `getUserProfileFn` (404 becomes `null`) | none |
| `$owner/$repo.tsx` | layout | see above | loader: `getRepoFn` | none |
| `$owner/$repo/index.tsx` | `/:owner/:repo` | Overview: file tree, README, languages, clone box, or empty-repo help | loader: `getRepoOverviewFn`. Search: `ref` | none |
| `$owner/$repo/tree.$.tsx` | `/:owner/:repo/tree/<ref>/<path>` | Directory listing | loader: `getRepoTreeFn`. Search: `ref` | none |
| `$owner/$repo/blob.$.tsx` | `/:owner/:repo/blob/<ref>/<path>` | File viewer, Markdown preview, raw link | loader: `getRepoBlobFn` (pre-highlights). Search: `ref` | none |
| `$owner/$repo/commits.$.tsx` | `/:owner/:repo/commits/<ref>` | Commit history, paginated | loader: `getRepoCommitsFn`. Search: `ref`, `path`, `page` | none |
| `$owner/$repo/commit.$sha.tsx` | `/:owner/:repo/commit/:sha` | One commit and its diff | loader: `getRepoCommitDetailFn` (pre-highlights) | none |
| `$owner/$repo/branches.tsx` | `.../branches` | Branch list | loader: `getRepoBranchesFn` | none |
| `$owner/$repo/tags.tsx` | `.../tags` | Tag list with archive links | loader: `getRepoTagsFn` | none |
| `$owner/$repo/forks.tsx` | `.../forks` | Forks | loader: `getRepoForksFn` | none |
| `$owner/$repo/stars.tsx` | `.../stars` | Stargazers | loader: `getRepoStarsFn` | none |
| `$owner/$repo/settings.tsx` | `.../settings` | General settings, Pull request approvals card (require approvals, percent, author review, record bypass), collaborators, labels, danger zone (delete) | loader: `getRepoSettingsDataFn` | no redirect in the route; the backend enforces permissions |
| `$owner/$repo/issues/index.tsx` | `.../issues` | Issue list. Search: `q`, `page` | loader: `loadIssuesListFn` | none |
| `$owner/$repo/issues/new.tsx` | `.../issues/new` | New issue form | loader: `loadNewIssueDataFn` | redirects to `/login` with `return_url` |
| `$owner/$repo/issues/$number.tsx` | `.../issues/:number` | Issue detail | loader: `loadIssueDetailFn` | none |
| `$owner/$repo/pulls/index.tsx` | `.../pulls` | PR list. Search: `q`, `page` | loader: `loadPullsListFn` | none |
| `$owner/$repo/pulls/new.tsx` | `.../pulls/new` | New PR form (same repo or fork). Has its own search params, including `head_repo` | loader: `loadNewPullDataFn` | redirects to `/login` with `return_url` |
| `$owner/$repo/pulls/$number.tsx` | `.../pulls/:number` | PR detail. Search: `tab` (`conversation`, `commits`, `files`) | loader: `loadPullDetailFn` (pre-highlights) | none |

Every loader calls a server function. These run on the server during SSR, and over an RPC call on client-side navigation ([data-fetching.md](data-fetching.md)). No route uses `useQuery`.

## Auth guards and redirects

- Guards live in `beforeLoad` and read `context.currentUser` from the root route. Signed-out users are sent with `throw redirect({ to: '/login', search: { return_url } })`.
- `/admin/users` also redirects non-admins to `/`.
- `/login` redirects signed-in users away.
- Components that cannot throw (such as `RepoFrame`) call `router.history.push('/login?return_url=...')`.
- Detail pages show a sign-in link with `return_url` when the user is signed out.
- `return_url` is checked by `sanitizeReturnUrl` and again by `server.mjs` ([auth.md](auth.md)).

## Search params

Each route validates its own search with `validateSearch`, which turns bad input into `undefined`. `loaderDeps` copies the search values the loader depends on, so a search change re-runs the loader. Keep the two in step when you add a param.

## Splat routes and ref parsing

`tree.$`, `blob.$` and `commits.$` take a splat that holds the ref and (for tree and blob) the path, for example `/tree/feature/x/src/app.ts`. Branch names can contain slashes, so the split is not trivial.

Resolution happens on the server in `web/src/lib/repo-server.ts` (`cleanSplat`, `resolveRefAndPathFromSplat`):

1. Strip leading and trailing slashes and URL-decode each segment.
2. Fetch branches and tags. Sort their names by length, longest first.
3. The first name that equals the splat, or is a prefix followed by `/`, is the ref. The rest is the path.
4. If nothing matches, the first segment is the ref and the rest is the path.

If `?ref=` is present, it wins. For tree and blob the whole splat is then the path. For commits the splat is ignored and the path comes from `?path=`.

The loaders return `resolvedRef` and `resolvedPath`. Pages use those instead of re-parsing. The blob loader returns "File path is required" as not found when the path is empty.

To build links, use `encodeRefSplat(ref, path)` from `web/src/components/repo/utils.ts`. It encodes each segment and joins them. Other helpers in that file: `encodePathSegments`, `formatCount`, `formatBytes`, `isMarkdownPath`, `normalizeWebsiteUrl`, `displayWebsiteUrl`.
