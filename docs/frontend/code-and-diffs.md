# Code viewing and diffs

`@pierre/diffs` renders code and diffs. `@pierre/highlights` is its highlighter, selected explicitly (`PREFERRED_HIGHLIGHTER = 'highlights'` in `web/src/lib/diffs.ts`). `highlights` is a dependency of `@pierre/diffs`. It is not listed in `web/package.json`.

## `web/src/lib/diffs.ts`

- Config: `DIFFS_THEME` (`pierre-light` and `0x96f-darker`), `DIFFS_CONTAINER_STYLE` (CSS custom properties for font and line height that reach into the library's shadow DOM), `DEFAULT_CODE_OPTIONS`, `DEFAULT_DIFF_OPTIONS`. Always build options with `buildFileOptions(theme, overrides)` or `buildDiffOptions(theme, overrides)`. They force the theme and highlighter.
- Dark theme: `0x96f-darker` is based on the 0x96f Darker VS Code theme. It lives in `web/src/lib/themes/` in two formats. `0x96f-darker.json` is the TextMate (Shiki) theme, and `0x96f-darker-zed.ts` is a Zed copy for Highlights. `diffs.ts` registers both with `registerCustomTheme` when the module loads. Themes resolve on the main thread and during SSR, and workers receive them already resolved. Keep the two files' colors in sync.
- Parsing: `parseUnifiedPatch(patch)` wraps `parsePatchFiles` and returns `[]` on bad input. `getFileDiffStats` counts additions and deletions. `getFileDiffAnchorId(path, index)` builds the element `id` used by "jump to file".
- Side mapping: `sideToAnnotationSide` and `annotationSideToSide` convert between `left`/`right` and the library's `deletions`/`additions`.
- SSR pre-highlighting: `preloadHighlightedFile`, `preloadHighlightedFileDiff`, `preloadHighlightedPatch`. They import `@pierre/diffs/ssr` lazily and return HTML. They skip input over `MAX_SSR_PRELOAD_BYTES` (400 KB). `preloadHighlightedPatch` checks the size before it parses the patch. It highlights at most 25 files (`maxFiles`) and returns `prerenderedByFile`, keyed by file name. All of them swallow errors and return nothing, so SSR never fails because of highlighting.
- Worker pool: `DiffWorkerProvider` wraps `WorkerPoolContextProvider` with a pool of 2 module workers (`@pierre/diffs/worker/worker.js`). Content under 20,000 characters is highlighted on the main thread. When the browser has no `Worker`, it renders only its children. `RepoFrame` mounts it for every repo page, and the PR page mounts it as well.

## Components

- `CodeFileViewer` (`components/code`): renders one file with `File` from `@pierre/diffs/react`. Optional line selection (`onLineSelected`) and wrap toggle.
- `DiffViewer` (`components/code`): takes a unified `patch` string and parses it with `parseUnifiedPatch`. It has a unified and split toggle (`initialDiffStyle`, default `unified`), a wrap toggle, collapse for each file and for all files, an optional file tree with filter (`showFileTree`), `+/-` stats per file, change badges (a rename shows `old -> new`), and copy path. Inline comments are described below. When the patch is empty it shows `emptyMessage`. The commit, compare (new PR), and PR files pages get `emptyMessage` from `getTruncatedDiffMessage` in `lib/diffs.ts`. It is "This diff is too large to display." when the response has `patch_truncated: true`. The backend sends an empty patch when it is over the size cap. The cap is 10 MiB, or less when the request sets `max_patch_bytes`. On the commit and PR pages, the browser fetches such a patch itself ([SSR flow](#ssr-flow)), so the message there means it is over 10 MiB. It is "This diff changes too many files to display." when the response has `files_truncated: true`, which means the diff is over the server's file limit (default 5000) and `files` is empty. The pages then show "Too many files" instead of the file and line counts, and hide the count on the "Files changed" tab ([git.md](../backend/git.md#diff-size-caps)).

## SSR flow

Blob page: `getRepoBlobFn` fetches the file. If it is text, it runs `preloadHighlightedFile` and returns `prerenderedHTML`. The page passes that to `CodeFileViewer`. On the client the library takes over and highlights through the worker pool. Without pre-rendered HTML, the viewer shows a plain `<pre>` until after hydration.

Diffs: `getRepoCommitDetailFn` and `loadPullDetailFn` pre-highlight in the unified style only and return `prerenderedByFile`. `DiffViewer` uses `prerenderedByFile` only while the current style equals `initialDiffStyle`. After the user switches to split, files render on the client. Each file card shows "Highlighting diff..." until pre-rendered HTML or hydration is available.

Large diffs: both loaders pass `maxPatchBytes: MAX_SSR_PRELOAD_BYTES`, so a patch over 400 KB never goes through SSR into the HTML. The response then has `patch: ""` and `patch_truncated: true`, with `files` still filled in. The page passes the loader's diff to `useFullDiff` (`web/src/lib/use-full-diff.ts`), which fetches it again in the browser without `max_patch_bytes`. It does not fetch when `files_truncated` is true.

- `DiffLoadCard` (`components/code`) takes the place of `DiffViewer` while the fetch runs, and shows the error with a Retry button if it fails. SSR renders the loading state.
- A result belongs to the loader diff object it was fetched for. A loader re-run or another commit or PR fetches again.
- The commit page fetches by the resolved commit SHA, not the URL parameter, which may be a moving ref.
- The PR page fetches only while the Files tab is open. It then uses the fetched response for everything it reads from the diff, such as stats and conflict files. New inline comments send its `head_sha` as `commit_sha`. A jump to a file (from an inline comment in the Conversation tab) waits until the diff is shown.
- A fetched diff has no pre-highlighted HTML, so its files render on the client.

The server reads the `gitly_theme` cookie with `getThemeMode(cookie)` and passes the resulting mode (`system`, `light`, or `dark`) directly to `@pierre/diffs`. In `system` mode, `@pierre/diffs` omits the forced `color-scheme` rule, so its `light-dark()` CSS follows `prefers-color-scheme` on first paint without waiting for hydration.

## Inline diff comments

`DiffViewer` takes `inlineComments`, `canComment`, `currentUserId`, `onCreateInlineComment`, `onToggleResolve` and `onDeleteInlineComment`. Comments are turned into line annotations (one per side and line) and rendered by `renderAnnotation` as threads. A thread is a root comment and its replies (`reply_to_id`). Each thread can be resolved, replied to, or deleted. When `canComment` is true, the gutter utility button and a click on a line number open a composer for that line. The page-level wiring is in [issues-and-pulls.md](issues-and-pulls.md).

`DiffViewer` exports its own `PRInlineComment` type, with a slim author (`id`, `username`, `display_name`). `lib/types/pull.ts` has another `PRInlineComment` with a full `User` author. Both are structurally compatible for the fields the viewer reads.
