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

Where the set comes from: the issue and PR detail APIs return `mentioned_users` ([api.md](../backend/api.md)). The issue and PR pages keep it with `useMentionedUsers` and provide it through `MentionsProvider` (`components/markdown/MentionsContext.tsx`). When a comment, review, or body is saved, the page merges the response's `mentioned_users`, so a new mention links right away. `MarkdownView` reads the set with `useMentions()`. READMEs and the blob preview have no provider, so they never link mentions. Inline PR comments are plain text, so they are not linked either.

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
