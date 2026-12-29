# Components

Each folder under `web/src/components` has an `index.ts` barrel. Import from the barrel (`~/components/ui`), not from the file. Add new exports, with their props types, to the barrel.

## `components/ui`

| Component | What it does |
| --- | --- |
| `Avatar` | Initials avatar with a color picked by hashing `username`. Sizes `xs` to `xl`. The optional `src` prop (usually `user.avatar_url`) shows an image instead. If `src` is unset or fails to load, it shows the initials. Pass `src` wherever you have a `User` object. |
| `Badge`, `LabelChip` | `Badge` variants: `default`, `open`, `closed`, `merged`, `info`, `warning`, `danger`. `LabelChip` takes `name`, `color`, optional `onClick` and `onRemove`. |
| `Button`, `buttonVariants` | Variants `default`, `primary`, `emphasis`, `ghost`, `danger`, `success`. Sizes `xs`, `sm`, `md`. `asChild` copies the classes onto a child element. Use `buttonVariants(...)` to style a `Link`. |
| `Dropdown`, `DropdownItem`, `DropdownLabel`, `DropdownSeparator` | Click-to-open menu. `trigger` can be a node or `(open) => node`. Closes on outside click and Escape. Set `portal` to render the menu on `document.body` so an `overflow` container such as a scrollable table cannot clip it. |
| `FolderTabs`, `FolderTab`, `FolderTabLink` | Folder-style tabs that sit on top of a card. `FolderTabs` is the container. Its `variant` is `tablist` (default) or `nav`. `FolderTab` is a button that switches content in place. `FolderTabLink` is a router link with the usual `to` and `params`. Both take `active`, an optional `icon`, and an optional `count` badge. Used on the dashboard, repo pages and settings. |
| `Input`, `Textarea` | Styled fields with an `error` flag. |
| `Modal` | Portal dialog with `open`, `onClose`, `title`, `description`, `size` (`sm`, `md`, `lg`), `footer`. Locks body scroll and closes on Escape. |
| `RelativeTime`, `formatRelativeTime` | `<time>` that shows a UTC date on first render and switches to relative text after mount, updating each minute. This avoids a hydration mismatch. |

## `components/shell`

| Component | What it does |
| --- | --- |
| `GitlyLogo` | Modular anvil SVG mark. Uses `currentColor` for the neutral tiles so it follows the active light or dark theme, with fixed corner accent tiles. Props: `className`, `aria-hidden` (default `true`). |
| `Topbar` | Logo, nav (Repositories, Admin for admins), a "New" button, and a user menu with profile, settings and sign out. Below the `md` breakpoint the nav and "New" button are hidden. A menu button opens a drawer that slides in from the left with those links plus Profile and Settings. The drawer closes on Escape, a backdrop click, a link click, or a route change. Props: `user`, `currentPath`, `onLogout`. |
| `PageContainer` | Centered max-width wrapper. Props: `wide`, `flush`. |
| `ThemeToggle` | Cycles system, light, dark through `useTheme` ([styling.md](styling.md)). |

## `components/repo`

| Component | What it does |
| --- | --- |
| `RepoFrame`, `RepoContext`, `useRepo`, `useRepoContext` | Repo header, tabs and context. The header has Watch, Star, and Fork buttons. Watch calls `api.repos.watch` or `unwatch` and updates `viewer_watching` right away, rolling back on error. See [routing.md](routing.md). |
| `RepoNotFound` | Not-found card. Props: `owner`, `repo`, `signedIn`. |
| `RefSelector` | Branch and tag picker with tabs and a filter. Calls `onSelectRef(ref)`. The page decides where to navigate. |
| `PathBreadcrumb` | Clickable path segments. Props: `owner`, `repo`, `activeRef`, `defaultBranch`, `path`, `isFile`. |
| `FileTreeTable` | Directory entries. Props: `entries`, `filter`, `parentPath`, `compact`, `emptyMessage`. |
| `ReadmeCard` | Renders a README with `MarkdownView`. |
| `CodeCloneDropdown` | HTTPS and SSH clone URLs and archive links (`tar.gz` and `zip`). |
| `EmptyRepoCard` | Push instructions for an empty repo, using the repo's clone URLs. |
| helpers (`utils.ts`) | `formatCount`, `formatBytes`, `encodePathSegments`, `encodeRefSplat`, `isMarkdownPath`, `normalizeWebsiteUrl`, `displayWebsiteUrl`. |

## `components/repo-settings`

| Component | What it does |
| --- | --- |
| `ProtectedBranchesCard` | Card on the repo settings page. Props: `owner`, `repo`, `initialRules` (`BranchProtection[]`), `branches` (`BranchInfo[]`). Each rule shows its branch, a badge for each option that is on (for example "No force push", "PR required", "Linear history"), Edit and Delete buttons (delete asks to confirm), and its bypass users, with a form to add one by username (needs write access) and a button to remove one. The add and edit forms open in a modal. Adding picks a branch from a select of existing branches that have no rule yet (the button is disabled when there are none). Editing changes only the options. The modal has two checkbox groups: "Branch lifecycle" (restrict creations, restrict updates, restrict deletions, require linear history, block force pushes) and "Peer review" (require a pull request before merging). New rules start with deletions, force pushes, and pull request checked, as the API does. API errors, such as a duplicate branch, show in the card. State is local. |

`getRepoSettingsDataFn` (`lib/repo-server.ts`) loads the rules with `api.repos.listBranchProtections` and the branches with `api.git.branches`. Each falls back to an empty list if its call fails. Rules, patterns and enforcement: [backend git.md](../backend/git.md#protected-branches).

## `components/profile`

| Component | What it does |
| --- | --- |
| `PinnedRepoCard` | Card for one pinned repo on a user profile: name link, Private badge, "forked from" line, two-line description, and star and fork counts. With `showActivity` the footer also shows open issue and PR counts and the update time; the profile repository grid uses this. Props: `repo`, `showActivity` (optional). |
| `PinReposModal` | Modal where the profile owner picks up to `MAX_PINNED_REPOS` (6) repos. Props: `open`, `onClose`, `repos`, `pinned`. Checking a repo appends it, so selection order is display order. Save calls `api.user.setPinnedRepos`, then `router.invalidate()`. |
| `ProfileReadmeCard` | The profile README at the top of the profile's main column. It renders `MarkdownView` inside `MentionsProvider`. Visitors see nothing when there is no README. The owner sees an "Add README" prompt, or an Edit button on an existing one. Props: `username`, `readme`, `mentionedUsers`, `isSelf`, `onSaved`. After a save the route calls `router.invalidate()`. |
| `ProfileReadmeEditor` | Rich (Lexical) and Markdown editor for the profile README. Lazy-loaded by the card, so Lexical loads only when the owner clicks Edit. Opens in Markdown mode when the rendered HTML of a Lexical round trip differs from the original. Link and image buttons open an inline form under the toolbar. Images must be https, links allow http, https and mailto. Props: `initialValue`, `onSaved`, `onCancel`. See [markdown.md](markdown.md#profile-readme-editor). |

## `components/code`

| Component | What it does |
| --- | --- |
| `CodeFileViewer` | One file with highlighting. Props include `name`, `contents`, `theme`, `prerenderedHTML`, `selectedLines`, `onLineSelected`, `wrapLines`, `disableHeader`. |
| `DiffViewer` | Multi-file diff with file list, collapse, unified or split view, wrapping, and inline review comments. |

Details: [code-and-diffs.md](code-and-diffs.md).

## `components/issues-prs`

| Component | What it does |
| --- | --- |
| `AppLink` | Plain `<a href>` that does client-side navigation on a normal left click. Use it for string hrefs that do not fit the typed `Link`. |
| `NotFoundCard` | Not-found card with a back link. |
| `PaginationBar` | Previous and next buttons. Props: `page`, `itemCount`, `total`, `pageSize` (default 25), `onPageChange`, `bordered` (default true; false removes the top border). |
| `QueryFilterBar` | Search box, status tabs with counts, label filter, "New" button. |
| `MetadataSidebar` | Labels and assignees. |
| `CommentCard` | One comment or description, with edit and delete. |
| `PRMergeBox` | Merge state and merge form. |
| `PRReviewPopover` | Review submit popover. |
| `query.ts` helpers | `tokenizeQuery`, `getActiveStatusFromQuery`, `setStatusInQuery`, `toggleLabelInQuery`, `toggleAssigneeInQuery`, `hasLabelInQuery`. |
| `server.ts` | The six `load*Fn` server functions. The barrel re-exports them. |

Details: [issues-and-pulls.md](issues-and-pulls.md).

## `components/markdown`

| Component | What it does |
| --- | --- |
| `MarkdownView` | Renders sanitized Markdown. |
| `MarkdownEditor` | Textarea with Write and Preview tabs and attachment upload. |

Details: [markdown.md](markdown.md).
