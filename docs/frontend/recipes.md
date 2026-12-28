# Recipes

Each recipe follows code that already exists. Run `make typecheck-web` at the end ([setup.md](setup.md)).

## Add a page or route

1. Create `web/src/routes/<path>.tsx` that exports `Route = createFileRoute('<url>')({...})`. Folders and dots become URL segments, and `$x` is a param. Example to copy: `routes/$owner/$repo/tags.tsx`.
2. Under `$owner/$repo/`, the page already sits inside `RepoFrame` and can use `useRepo()` ([routing.md](routing.md)).
3. For a signed-in-only page, add a guard as in `new.tsx`:

   ```ts
   beforeLoad: ({ context }) => {
     if (!context.currentUser) {
       throw redirect({ to: '/login', search: { return_url: '/new' } })
     }
   },
   ```

4. For search params, add `validateSearch` and copy the ones the loader needs into `loaderDeps`.
5. Run `bun run dev` once so `routeTree.gen.ts` regenerates.
6. Link to it with `<Link to="..." params={...}>`. Add a nav entry in `RepoFrame` or `Topbar` if needed.

## Add an API call with SSR support

1. Add or update types in `lib/types/` (see the last recipe).
2. Add a method to the right group file in `lib/api/` (for example `lib/api/pulls.ts`). Import `apiFetch`, `encodeSeg` and `buildQuery` from `./client`. Reads take `opts?: ApiRequestOptions` and pass it to `apiFetch`.
3. Add a server function next to the others, as in `lib/repo-server.ts`:

   ```ts
   export const getThingFn = createServerFn({ method: 'GET' })
     .validator((input: { owner: string; repo: string }) => input)
     .handler(async ({ data }) => {
       const cookie = getRequestHeader('cookie') ?? undefined
       try {
         return await api.things.list(data.owner, data.repo, { cookie })
       } catch (err) {
         if (err instanceof ApiError && err.status === 404) return null
         throw err
       }
     })
   ```

   (`api.things` is a placeholder for your new group.)
4. Call it from the route `loader` with `getThingFn({ data: {...} })` and read it with `Route.useLoaderData()`.

More detail: [data-fetching.md](data-fetching.md).

## Add a mutation that refreshes the page

There is no `useMutation` in the code, so follow the handler pattern:

1. Add a write method to the right group file in `lib/api/` using `jsonRequest(method, body)`. It runs in the browser, so the CSRF header is added for you.
2. In the component, keep `busy` and `error` state. Call the method in a `try`, show `err.message` when it is an `ApiError`, and reset `busy` in `finally`.
3. On success, update local state from the response. If other pages or the layout need the new data, call `router.invalidate()` (from `useRouter()`), or `refreshRepo()` from `useRepoContext()` for repo data. For a quick local change, use `updateRepoLocal`.


## Add a UI component

1. Create `web/src/components/<folder>/Name.tsx`. Export a props interface and a named function component.
2. Use design tokens and `tngl-*` classes, and the `Button`, `Input` and `Modal` primitives. Avoid raw colors ([styling.md](styling.md)).
3. Add it to the folder's `index.ts` barrel together with its props type, and list it in [components.md](components.md).
4. Components that need repo data call `useRepo()`. Components that navigate use the typed `Link` or `AppLink` (string hrefs).
5. Keep code that only runs in the browser (`window`, `document`, `navigator`) inside effects or event handlers, because components also render on the server.

## Keep `lib/types/` in sync with the backend

`web/src/lib/types/` holds hand-written types for the backend's JSON. Nothing generates or checks them, so they can drift. There is one file per domain, and each file starts with a comment naming the Go file it mirrors. There is no barrel (`index.ts` or `export *`). Import from the specific file, for example `import type { Repo } from "~/lib/types/repo"`.

| File | Mirrors |
| --- | --- |
| `api.ts` | `backend/internal/api/types/*.go`, one to one, with the same type names. This includes wrappers such as `RepoResponse` (`{ repo }`), `UsersResponse` (`{ users }`) and `OKResponse` (`{ ok }`). |
| `user.ts` | `backend/internal/store/users.go`: `User`, `UserRole`, `SSHKey`, `PersonalAccessToken`. |
| `repo.ts` | `backend/internal/store/repos.go`: `Repo`, `RepoForkSource`, `Collaborator`, `CollaboratorPermission`. |
| `issue.ts` | `backend/internal/store/issues.go`: `Issue`, `IssueComment`, `IssueState`, `Label`. Also the web-only `DashboardIssue`. |
| `pull.ts` | `backend/internal/store/pulls.go`: `PullRequest`, the `PR*` types, `MergeStrategy`. Also the web-only `DashboardPR`. |
| `git.ts` | `backend/internal/git/types.go`: `TreeEntry`, `CommitSummary`, `BranchInfo`, `TagInfo`, `LanguageStat`, `ReadmeFile`, `DiffFileStat`, plus `BlobResponse`. |
| `auth.ts` | Web-only sign-in and two-factor types: `AuthLinkKind`, `TwoFactorMethod`, `LoginReply`. |
| `instance.ts` | Web-only `InstanceInfo` (branding from the web server env). |

When a backend response changes:

1. Find the Go struct and its `json:"..."` tags. See [../backend/api.md](../backend/api.md) for the endpoints.
2. Update the matching type. Match the JSON key names exactly (snake_case). An `omitempty` field is optional (`?`). A pointer without `omitempty` is `T | null` when it can be nil, and plain `T` when the handler never sends nil.
3. In the group file in `lib/api/`, use the named response type as the `apiFetch` generic, never an inline shape. Update request bodies and any server function that fills defaults (for example `res.labels ?? []`).
4. Run `make typecheck-web`. It finds type errors but not shape drift, so compare the fields by hand.
