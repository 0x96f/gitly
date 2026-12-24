// Turns @username mentions in Markdown into links to the user's profile, but
// only for users the backend confirmed exist. The issue and pull request APIs
// return those names as `mentioned_users`; any other @name stays plain text.
//
// The rules match the backend parser in backend/internal/mention: an "@"
// counts only at the start of a text or after a character that cannot be part
// of a word, an email address, or a path, and the name must follow the
// username slug rules. Code is never touched, because code blocks and inline
// code are not text nodes, and text inside links stays as it is.

// Minimal mdast shapes, so this file does not depend on @types/mdast.
interface MdNode {
  type: string;
  value?: string;
  children?: MdNode[];
}

interface MentionLink extends MdNode {
  type: "link";
  url: string;
  children: MdNode[];
  data: { hProperties: { className: string[] } };
}

const MAX_NAME_LEN = 39;

function isNameChar(c: string): boolean {
  return /[A-Za-z0-9._-]/.test(c);
}

// isBoundary reports whether c may come right before a mention's "@".
function isBoundary(c: string): boolean {
  return !isNameChar(c) && c !== "/" && c !== "@" && c.charCodeAt(0) < 0x80;
}

function validName(name: string): boolean {
  return (
    name.length > 0 &&
    name.length <= MAX_NAME_LEN &&
    /^[a-z0-9]/.test(name) &&
    !name.includes("..") &&
    !name.endsWith(".git")
  );
}

// splitMentions splits text into plain text nodes and links for mentions of
// known users. It returns null when the text has no such mentions.
function splitMentions(
  text: string,
  known: ReadonlySet<string>,
): MdNode[] | null {
  if (!text.includes("@")) return null;
  const out: MdNode[] = [];
  let last = 0;
  for (let i = 0; i < text.length; i++) {
    if (text[i] !== "@" || (i > 0 && !isBoundary(text[i - 1]))) continue;
    let end = i + 1;
    while (end < text.length && isNameChar(text[end])) end++;
    const raw = text.slice(i + 1, end);
    const next = text[end];
    const at = i;
    i = end - 1;
    // "@bob/repo", "@bob@host", and "@bobé" are not mentions of bob.
    if (
      next !== undefined &&
      (next === "/" || next === "@" || next.charCodeAt(0) >= 0x80)
    )
      continue;
    // "thanks @bob." mentions bob: a full stop is not part of the name.
    const shown = raw.replace(/\.+$/, "");
    const name = shown.toLowerCase();
    if (!validName(name) || !known.has(name)) continue;
    if (at > last) out.push({ type: "text", value: text.slice(last, at) });
    const link: MentionLink = {
      type: "link",
      url: `/${name}`,
      children: [{ type: "text", value: `@${shown}` }],
      data: { hProperties: { className: ["mention"] } },
    };
    out.push(link);
    last = at + 1 + shown.length;
  }
  if (out.length === 0) return null;
  if (last < text.length) out.push({ type: "text", value: text.slice(last) });
  return out;
}

function visit(node: MdNode, known: ReadonlySet<string>): void {
  if (!node.children || node.type === "link" || node.type === "linkReference")
    return;
  const children: MdNode[] = [];
  for (const child of node.children) {
    if (child.type === "text" && child.value) {
      const parts = splitMentions(child.value, known);
      if (parts) {
        children.push(...parts);
        continue;
      }
    }
    visit(child, known);
    children.push(child);
  }
  node.children = children;
}

// renderMarkdownToHtml passes the linkable names in the file's data.
declare module "vfile" {
  interface DataMap {
    /** Lowercase usernames of users who exist. Only these are linked. */
    mentions: ReadonlySet<string>;
  }
}

// remarkMentions is a remark plugin that links @username mentions of known
// users. It reads the names from the file's data (see renderMarkdownToHtml),
// so one frozen processor serves every page.
export function remarkMentions() {
  return (tree: MdNode, file: { data: { mentions?: ReadonlySet<string> } }) => {
    const known = file.data.mentions;
    if (known && known.size > 0) visit(tree, known);
  };
}
