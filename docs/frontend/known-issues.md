# Known issues

Gaps and likely bugs found while writing these docs. They are documented, not fixed.

- TanStack Query is installed and wired (`QueryClientProvider`, defaults in `router.tsx`), but no code uses `useQuery` or `useMutation`. Data comes from loaders, local state and `router.invalidate()` ([data-fetching.md](data-fetching.md)).
- Pre-highlighted code uses the light theme unless the `gitly_theme` cookie is exactly `dark`. A user on `system` with a dark OS may see light code in the server HTML until the client re-renders it ([code-and-diffs.md](code-and-diffs.md)).
- `RepoFrame` uses the class `tngl-repo-header`, which has no rule in `app.css`.
- The Vite dev server proxies only `/api`. Git Smart HTTP paths are proxied only by `server.mjs` in production ([architecture.md](architecture.md)).
- `@pierre/highlights` is not in `web/package.json`. It arrives through `@pierre/diffs`, and `@pierre/diffs` and `@vitejs/plugin-react` use the `latest` tag.
- There is no forced password-change screen, although `User.must_change_password` exists in the types ([auth.md](auth.md)).
- Issue and PR server functions refetch the current user and repo that the root and layout routes already loaded. This is extra backend calls on each page load.
- `PRInlineComment` is declared twice (`components/code/DiffViewer.tsx` and `lib/types.ts`) with different author types.
- `lib/types.ts` is hand-written, with no check against the backend ([recipes.md](recipes.md)).
