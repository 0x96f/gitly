import {
  CHECK_LIST,
  LINK,
  TRANSFORMERS,
  type TextMatchTransformer,
  type Transformer,
} from "@lexical/markdown";
import {
  $createImageNode,
  $isImageNode,
  ImageNode,
  isHttpsUrl,
} from "./ImageNode";

export const PROFILE_README_MAX_CHARS = 4000;

// Link URLs the editor accepts. Matches the backend's safe-scheme rule.
export function isSafeLinkUrl(value: string): boolean {
  try {
    const protocol = new URL(value).protocol;
    return (
      protocol === "http:" || protocol === "https:" || protocol === "mailto:"
    );
  } catch {
    return false;
  }
}

// Escapes characters that would end a Markdown image early.
function encodeSrc(src: string): string {
  return src
    .replace(/\s/g, (c) => encodeURIComponent(c))
    .replace(/\(/g, "%28")
    .replace(/\)/g, "%29");
}

export const IMAGE: TextMatchTransformer = {
  dependencies: [ImageNode],
  export: (node) => {
    if (!$isImageNode(node)) return null;
    if (!isHttpsUrl(node.getSrc())) return "";
    const alt = node.getAlt().replace(/[[\]\n]/g, " ");
    return `![${alt}](${encodeSrc(node.getSrc())})`;
  },
  importRegExp: /!\[([^\]\n]*)\]\(([^()\s]+)\)/,
  regExp: /!\[([^\]\n]*)\]\(([^()\s]+)\)$/,
  replace: (textNode, match) => {
    const [, alt, src] = match;
    // Non-https images stay as plain text, so Markdown mode keeps them.
    if (!isHttpsUrl(src)) return;
    textNode.replace($createImageNode(src, alt));
  },
  trigger: ")",
  type: "text-match",
};

// Lexical's defaults plus task lists and images. CHECK_LIST goes first so
// "- [ ] x" is not read as a plain bullet, and IMAGE goes before LINK so
// "![a](u)" is not read as a link.
export const TRANSFORMERS_LIST: Transformer[] = [
  CHECK_LIST,
  ...TRANSFORMERS.filter((t) => t !== LINK),
  IMAGE,
  LINK,
];
