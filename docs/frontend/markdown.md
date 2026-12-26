# Markdown

## Rendering: `web/src/lib/markdown.ts`

`renderMarkdownToHtml(md, mentions?, repoContext?)` runs `unified` with `remark-parse`, `remark-gfm`, `remarkMentions` (`web/src/lib/mentions.ts`), `remark-rehype` (with `allowDangerousHtml: true`), `rehype-raw`, `rehypeRepoImages` (`web/src/lib/markdown-images.ts`), `rehype-sanitize`, and `rehype-stringify`. Raw HTML in the Markdown source is parsed so tags like `<img>` and `<picture>` work, then cleaned by `rehype-sanitize` using a custom schema on top of the default one.

Schema changes:

- Link `href`: `http`, `https`, `mailto`.
- Image `src`: `https://...`, `/api/v1/attachments/<id>`, or `/api/v1/repos/<owner>/<repo>/raw?...`. Images keep `alt`, `title`, `width`, `height`, `loading`.
- `<source>` keeps `media`, `type`, and `srcSet` candidates using those same three URL forms (with optional width or pixel-density descriptors).
- `code` keeps a `language-*` class.
- Task lists keep disabled checkboxes and the `task-list-item` and `contains-task-list` classes.
- Links keep the `mention` class, and the GFM footnote class `data-footnote-backref`. Only one `className` rule per tag counts, so both are in one rule.

**Repo-relative images.** When `repoContext` (`owner`, `repo`, `ref`, `filePath`) is passed, `rehypeRepoImages` reads it from `file.data.repoContext` before sanitization. It resolves relative `img[src]` and `source[srcSet]` paths against `filePath`'s directory (or the repo root for leading `/`) into `/api/v1/repos/<owner>/<repo>/raw?...` URLs. Paths that try to escape above the repo root, use backslashes, or use disallowed schemes are left untouched so `rehype-sanitize` strips them. `ReadmeCard` and the blob Markdown preview pass `repoContext`.

**Mentions.** `remarkMentions` turns `@username` into a link to `/username` with the `mention` class, but only when the name is in `mentions`: the set of users the backend confirmed exist. Any other `@name`, such as an unknown or inactive user, stays plain text. The link shows the name as written and lowercases the URL. The plugin reads the set from the vfile's `data.mentions`, so one frozen processor serves every call. It matches the backend rules in `backend/internal/mention`; change both parsers together. It changes only text nodes, so code blocks, inline code, and text inside links are never linked.

Where the set comes from: the issue and PR detail APIs return `mentioned_users` ([api.md](../backend/api.md)). The issue and PR pages keep it with `useMentionedUsers` and provide it through `MentionsProvider` (`components/markdown/MentionsContext.tsx`). When a comment, review, or body is saved, the page merges the response's `mentioned_users`, so a new mention links right away. `MarkdownView` reads the set with `useMentions()`. The profile README card (`ProfileReadmeCard`) also provides it, using `readme_mentioned_users` from the profile API. Repo READMEs and the blob preview have no provider, so they never link mentions. Inline PR comments are plain text, so they are not linked either.

The same renderer runs on the server during SSR and in the browser.

## `MarkdownView`

Props: `content`, `className`, `emptyText`, `repoContext`. It memoizes the HTML and renders it with `dangerouslySetInnerHTML` inside `<article class="markup">`. Safety depends on the sanitizer, so do not render other HTML this way. The `.markup` styles are in `app.css` ([styling.md](styling.md)). Code blocks are styled only. `@pierre/diffs` does not highlight them. `ReadmeCard`, `CommentCard` and the blob page's Markdown preview use it. `ReadmeCard` and the blob page pass `repoContext` so relative images load.

## `MarkdownEditor`

Props: `value`, `onChange`, `placeholder`, `rows`, `minHeight`, `disabled`, `autoFocus`, `id`, `name`, `owner`, `repo`, `onSubmitShortcut`.

- Write and Preview tabs. Preview uses `MarkdownView`.
- `Ctrl` or `Cmd` plus `Enter` calls `onSubmitShortcut`.

## Attachments

Uploads work only when `owner` and `repo` are passed. Pick a file with the paperclip button, drag it in, or paste it. For each file the editor:

1. Inserts the placeholder `![Uploading name...]()` at the cursor.
2. Calls `api.attachments.upload(owner, repo, file)`, a multipart POST with the field `file`.
3. Replaces the placeholder with `![name](url)` for images or `[name](url)` for other files. The URL is the `url` in the response, which has the form `/api/v1/attachments/<id>` and passes the sanitizer.

On failure it shows an error. Size limits are enforced by the backend (the [project README](../../README.md) lists 10 MiB).

## Profile README editor

`ProfileReadmeEditor` (`components/profile`) edits the profile README. `ProfileReadmeCard` loads it with `React.lazy`, so Lexical (`lexical` 0.54 and the `@lexical/*` packages) loads only when the owner clicks Edit.

- The stored value is Markdown. The editor converts it with `@lexical/markdown` (`$convertFromMarkdownString` and `$convertToMarkdownString`). The transformer list (`lexical/transformers.ts`) is `CHECK_LIST`, then Lexical's `TRANSFORMERS` without `LINK`, then a custom `IMAGE`, then `LINK`. `CHECK_LIST` goes first so `- [ ] x` is not a plain bullet. `IMAGE` goes before `LINK` so `![a](u)` is not a link.
- It has a Rich tab and a Markdown tab.
- On open, the editor checks for lossy conversion. It renders the original Markdown and its Lexical round trip with `renderMarkdownToHtml`, then compares the HTML (ignoring whitespace between tags). Cosmetic rewrites, such as a different list marker, are not flagged. If the HTML differs, it opens in Markdown mode with a notice. Switching to Rich then asks for confirmation, because it could change the text.
- Raw HTML, tables and non-https images have no Rich equivalent. They stay in the document as literal text, so they survive in Rich mode and are flagged as lossy.
- Images must be https. This is enforced in the Image button, in Markdown import, and in paste (`ImageNode.importDOM`). An `ImageNode` created by `importJSON` with a non-https source is kept, but it renders nothing and exports no Markdown.
- The toolbar (`lexical/Toolbar.tsx`) has block, text format, list, quote, code block, image, undo and redo buttons. The Link and Image buttons open an inline form under the toolbar. Links allow `http:`, `https:` and `mailto:`. An empty link URL removes the link.
- The heading, quote and code block buttons do nothing inside a list. The editor does not depend on `@lexical/selection`, so it swaps only top-level non-list blocks. Use the list buttons to leave a list.
- A counter shows `n / 4,000` code points of the Markdown source. Save is disabled when the text is over the limit. The backend enforces the same limit ([api.md](../backend/api.md)).
- Images are inserted by https URL only. A note under the editor says images can only be added by URL and uploads are not supported yet. Attachments belong to a repo, and an attachment from a private repo would 404 for profile visitors.
- `Ctrl` or `Cmd` plus `Enter` saves. `Escape` cancels. Leaving with unsaved changes shows a warning.
- Save calls `api.user.setProfileReadme`. The card then passes the response to the route, which calls `router.invalidate()`.
