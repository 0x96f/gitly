import { unified } from "unified";
import remarkParse from "remark-parse";
import remarkGfm from "remark-gfm";
import remarkRehype from "remark-rehype";
import rehypeRaw from "rehype-raw";
import rehypeSanitize, {
  defaultSchema,
  type Options as SanitizeSchema,
} from "rehype-sanitize";
import rehypeStringify from "rehype-stringify";
import { remarkMentions } from "./mentions";
import {
  rehypeRepoImages,
  type MarkdownRepoContext,
} from "./markdown-images";

export type { MarkdownRepoContext };

const REPO_RAW_URL_PATTERN = String.raw`\/api\/v1\/repos\/(?!\.(?:\/|$))(?![^/]*\.\.)[A-Za-z0-9._-]+\/(?!\.(?:\/|$))(?![^/]*\.\.)[A-Za-z0-9._-]+\/raw\?`;

const ALLOWED_IMAGE_SRC_RE = new RegExp(
  `^(?:https:\\/\\/\\S+|\\/api\\/v1\\/attachments\\/[0-9a-fA-F-]+|${REPO_RAW_URL_PATTERN}[^\\s#]+)$`,
);

const SRCSET_URL_PATTERN = `(?:https:\\/\\/[^\\s,]+|\\/api\\/v1\\/attachments\\/[0-9a-fA-F-]+|${REPO_RAW_URL_PATTERN}[^\\s#,]+)`;
const SRCSET_CANDIDATE_PATTERN = `${SRCSET_URL_PATTERN}(?:\\s+(?:\\d+w|\\d+(?:\\.\\d+)?x))?`;
const ALLOWED_SRCSET_RE = new RegExp(
  `^${SRCSET_CANDIDATE_PATTERN}(?:\\s*,\\s*${SRCSET_CANDIDATE_PATTERN})*$`,
);

const gitlySanitizeSchema: SanitizeSchema = {
  ...defaultSchema,
  protocols: {
    ...defaultSchema.protocols,
    href: ["http", "https", "mailto"],
    src: ["https"],
    srcSet: ["https"],
  },
  attributes: {
    ...defaultSchema.attributes,
    // Only one className rule per tag counts, so keep the GFM footnote class
    // and add the mention class (see ./mentions) in the same rule.
    a: [
      ...(defaultSchema.attributes?.a ?? []).filter(
        (entry) => !(Array.isArray(entry) && entry[0] === "className"),
      ),
      ["className", "data-footnote-backref", "mention"],
    ],
    code: [
      ...(defaultSchema.attributes?.code ?? []),
      ["className", /^language-[\w-]+$/],
    ],
    img: [
      ...(defaultSchema.attributes?.img ?? []).filter(
        (entry) => entry !== "src",
      ),
      ["src", ALLOWED_IMAGE_SRC_RE],
      "alt",
      "title",
      "width",
      "height",
      "loading",
    ],
    source: [["srcSet", ALLOWED_SRCSET_RE], "media", "type"],
    input: [["disabled", true], ["type", "checkbox"], "checked"],
    li: [["className", "task-list-item"]],
    ul: [
      ...(defaultSchema.attributes?.ul ?? []),
      ["className", "contains-task-list"],
    ],
    ol: [
      ...(defaultSchema.attributes?.ol ?? []),
      ["className", "contains-task-list"],
    ],
  },
};

const markdownProcessor = unified()
  .use(remarkParse)
  .use(remarkGfm)
  .use(remarkMentions)
  .use(remarkRehype, { allowDangerousHtml: true })
  .use(rehypeRaw)
  .use(rehypeRepoImages)
  .use(rehypeSanitize, gitlySanitizeSchema)
  .use(rehypeStringify);

// renderMarkdownToHtml renders md as sanitized HTML. @mentions become profile
// links only for names in mentions; without it, no mention is linked. When
// repoContext is provided, repo-relative image URLs resolve to raw file URLs.
export function renderMarkdownToHtml(
  md: string,
  mentions?: ReadonlySet<string>,
  repoContext?: MarkdownRepoContext,
): string {
  if (!md) return "";
  return String(
    markdownProcessor.processSync({
      value: md,
      data: { mentions, repoContext },
    }),
  );
}
