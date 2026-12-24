import { unified } from "unified";
import remarkParse from "remark-parse";
import remarkGfm from "remark-gfm";
import remarkRehype from "remark-rehype";
import rehypeSanitize, {
  defaultSchema,
  type Options as SanitizeSchema,
} from "rehype-sanitize";
import rehypeStringify from "rehype-stringify";
import { remarkMentions } from "./mentions";

const gitlySanitizeSchema: SanitizeSchema = {
  ...defaultSchema,
  protocols: {
    ...defaultSchema.protocols,
    href: ["http", "https", "mailto"],
    src: ["https"],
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
      ["src", /^(?:https:\/\/|\/api\/v1\/attachments\/[0-9a-fA-F-]+$)/],
      "alt",
      "title",
      "width",
      "height",
      "loading",
    ],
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
  .use(remarkRehype)
  .use(rehypeSanitize, gitlySanitizeSchema)
  .use(rehypeStringify);

// renderMarkdownToHtml renders md as sanitized HTML. @mentions become profile
// links only for names in mentions; without it, no mention is linked.
export function renderMarkdownToHtml(
  md: string,
  mentions?: ReadonlySet<string>,
): string {
  if (!md) return "";
  return String(
    markdownProcessor.processSync({ value: md, data: { mentions } }),
  );
}
