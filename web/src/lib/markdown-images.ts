import { api } from "./api";

export interface MarkdownRepoContext {
  owner: string;
  repo: string;
  ref: string;
  filePath?: string;
}

// renderMarkdownToHtml passes repo context in the file's data so one frozen
// unified processor serves every page.
declare module "vfile" {
  interface DataMap {
    repoContext?: MarkdownRepoContext;
  }
}

// Minimal hast shapes, so this file does not depend on @types/hast.
interface HastNode {
  type: string;
  tagName?: string;
  properties?: Record<string, unknown>;
  children?: HastNode[];
}

const URL_SCHEME_RE = /^[a-zA-Z][a-zA-Z0-9+.-]*:/;

// resolveRepoImageUrl rewrites a repo-relative image path to a backend raw
// file URL. It returns null for absolute URLs, API paths, empty paths, or
// unsafe paths so callers leave them alone for the sanitizer.
export function resolveRepoImageUrl(
  rawSrc: string,
  ctx: MarkdownRepoContext,
): string | null {
  if (!ctx.owner || !ctx.repo) return null;

  const trimmed = rawSrc.trim();
  if (!trimmed) return null;

  if (
    URL_SCHEME_RE.test(trimmed) ||
    trimmed.startsWith("//") ||
    trimmed.startsWith("/api/v1/")
  ) {
    return null;
  }

  if (trimmed.includes("\\") || trimmed.includes("\0")) {
    return null;
  }

  const pathPart = trimmed.split(/[?#]/, 1)[0];
  if (!pathPart) return null;

  const segments: string[] = [];
  if (!pathPart.startsWith("/") && ctx.filePath) {
    const dirParts = ctx.filePath.split("/").filter(Boolean);
    dirParts.pop();
    segments.push(...dirParts);
  }

  for (const seg of pathPart.split("/")) {
    if (!seg || seg === ".") continue;
    if (seg === "..") {
      if (segments.length === 0) return null;
      segments.pop();
      continue;
    }

    let decoded = seg;
    try {
      decoded = decodeURIComponent(seg);
    } catch {
      decoded = seg;
    }

    if (
      decoded === "." ||
      decoded === ".." ||
      decoded.includes("/") ||
      decoded.includes("\\") ||
      decoded.includes("\0")
    ) {
      return null;
    }

    segments.push(decoded);
  }

  if (segments.length === 0) return null;

  return api.git.rawUrl(ctx.owner, ctx.repo, {
    ref: ctx.ref,
    path: segments.join("/"),
  });
}

function rewriteSrcSet(rawSrcSet: string, ctx: MarkdownRepoContext): string {
  return rawSrcSet
    .split(",")
    .map((candidate) => {
      const trimmed = candidate.trim();
      if (!trimmed) return trimmed;
      const match = /^(\S+)(?:\s+(.+))?$/.exec(trimmed);
      if (!match) return trimmed;
      const [, url, descriptor] = match;
      const resolved = resolveRepoImageUrl(url, ctx);
      if (!resolved) return trimmed;
      return descriptor ? `${resolved} ${descriptor}` : resolved;
    })
    .join(", ");
}

function visit(node: HastNode, ctx: MarkdownRepoContext): void {
  if (node.type === "element" && node.properties) {
    if (node.tagName === "img" && typeof node.properties.src === "string") {
      const resolved = resolveRepoImageUrl(node.properties.src, ctx);
      if (resolved) {
        node.properties.src = resolved;
      }
    } else if (
      node.tagName === "source" &&
      typeof node.properties.srcSet === "string"
    ) {
      node.properties.srcSet = rewriteSrcSet(node.properties.srcSet, ctx);
    }
  }

  if (node.children) {
    for (const child of node.children) {
      visit(child, ctx);
    }
  }
}

// rehypeRepoImages rewrites repo-relative image URLs on <img> and <source>
// elements using the repo context passed on the vfile.
export function rehypeRepoImages() {
  return (
    tree: HastNode,
    file: { data: { repoContext?: MarkdownRepoContext } },
  ) => {
    const ctx = file.data.repoContext;
    if (!ctx) return;
    visit(tree, ctx);
  };
}
