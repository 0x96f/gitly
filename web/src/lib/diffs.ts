import { createElement, type CSSProperties, type ReactNode } from "react";
import {
  parsePatchFiles,
  registerCustomTheme,
  type AnnotationSide,
  type BaseCodeOptions,
  type BaseDiffOptions,
  type FileDiffMetadata,
  type HighlighterTypes,
  type HunkSeparators,
  type ParsePatchOptions,
  type SupportedLanguages,
  type ThemesType,
  type ThemeTypes,
} from "@pierre/diffs";
import {
  WorkerPoolContextProvider,
  type FileDiffOptions,
  type FileOptions,
  type WorkerInitializationRenderOptions,
  type WorkerPoolOptions,
} from "@pierre/diffs/react";

export type DiffTheme = ThemeTypes;
export type DiffCommentSide = "left" | "right";

/**
 * Explicitly use `@pierre/highlights` (diffs.com/highlights) as the primary
 * syntax highlighter across all file viewers, diff viewers, workers, and SSR.
 */
export const PREFERRED_HIGHLIGHTER: HighlighterTypes = "highlights";

/** Name of the custom dark theme based on the 0x96f Darker VS Code theme. */
export const DARK_THEME_NAME = "0x96f-darker";

// Register the dark theme for both backends. Shiki loads the TextMate theme,
// and Highlights loads the Zed copy. Themes resolve on the main thread (and
// during SSR), then pass to workers already resolved.
registerCustomTheme(
  DARK_THEME_NAME,
  // JSON imports widen `type` to string, so restore the literal here.
  async () => ({
    ...(await import("./themes/0x96f-darker.json")).default,
    type: "dark" as const,
  }),
  "textmate",
);
registerCustomTheme(
  DARK_THEME_NAME,
  () => import("./themes/0x96f-darker-zed"),
  "zed",
);

/**
 * Dual-theme configuration synced with Gitly's system/light/dark theme mode.
 * Light uses the bundled pierre-light theme. Dark uses 0x96f Darker.
 */
export const DIFFS_THEME: ThemesType = {
  light: "pierre-light",
  dark: DARK_THEME_NAME,
};

/**
 * Maximum byte length eligible for SSR pre-highlighting. Larger files/patches
 * fall back to client-side worker highlighting so SSR stays fast and safe.
 */
export const MAX_SSR_PRELOAD_BYTES = 400 * 1024;

/**
 * Default container CSS custom properties that cascade into `@pierre/diffs`
 * shadow DOM for crisp Tangled-style code typography.
 */
export const DIFFS_CONTAINER_STYLE: CSSProperties = {
  "--diffs-font-family":
    "'IBM Plex Mono', 'JetBrains Mono', ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace",
  "--diffs-font-size": "13px",
  "--diffs-line-height": "21px",
  "--diffs-header-font-family":
    "'Inter', ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, sans-serif",
} as CSSProperties;

export const DEFAULT_CODE_OPTIONS: BaseCodeOptions = {
  theme: DIFFS_THEME,
  preferredHighlighter: PREFERRED_HIGHLIGHTER,
  overflow: "scroll",
};

export const DEFAULT_DIFF_OPTIONS: Omit<BaseDiffOptions, "hunkSeparators"> & {
  hunkSeparators?: Exclude<HunkSeparators, "custom">;
} = {
  ...DEFAULT_CODE_OPTIONS,
  diffStyle: "unified",
  diffIndicators: "classic",
  hunkSeparators: "line-info",
  lineDiffType: "word-alt",
};

export function buildFileOptions<LAnnotation = undefined>(
  theme: DiffTheme,
  overrides?: Partial<FileOptions<LAnnotation, undefined>>,
): FileOptions<LAnnotation, undefined> {
  return {
    ...DEFAULT_CODE_OPTIONS,
    ...overrides,
    theme: DIFFS_THEME,
    themeType: theme,
    preferredHighlighter: PREFERRED_HIGHLIGHTER,
  };
}

export function buildDiffOptions<LAnnotation = undefined>(
  theme: DiffTheme,
  overrides?: Partial<FileDiffOptions<LAnnotation, undefined>>,
): FileDiffOptions<LAnnotation, undefined> {
  return {
    ...DEFAULT_DIFF_OPTIONS,
    ...overrides,
    theme: DIFFS_THEME,
    themeType: theme,
    preferredHighlighter: PREFERRED_HIGHLIGHTER,
  };
}

export function sideToAnnotationSide(side: DiffCommentSide): AnnotationSide {
  return side === "left" ? "deletions" : "additions";
}

export function annotationSideToSide(side: AnnotationSide): DiffCommentSide {
  return side === "deletions" ? "left" : "right";
}

/**
 * Safely parse a unified git patch string into `FileDiffMetadata[]`.
 * Returns an empty array for empty or malformed patches instead of throwing.
 */
export function parseUnifiedPatch(
  patch: string,
  options?: ParsePatchOptions,
): FileDiffMetadata[] {
  if (!patch || !patch.trim()) {
    return [];
  }
  try {
    const parsedPatches = parsePatchFiles(patch, options);
    return parsedPatches
      .flatMap((entry) => entry.files)
      .filter((fileDiff) => Boolean(fileDiff.name || fileDiff.prevName));
  } catch {
    return [];
  }
}

export function getFileDiffStats(fileDiff: FileDiffMetadata): {
  additions: number;
  deletions: number;
} {
  let additions = 0;
  let deletions = 0;
  for (const hunk of fileDiff.hunks) {
    additions += hunk.additionLines;
    deletions += hunk.deletionLines;
  }
  return { additions, deletions };
}

export function getFileDiffAnchorId(path: string, index: number): string {
  const normalized = path
    .replace(/[^a-zA-Z0-9_-]+/g, "-")
    .replace(/^-+|-+$/g, "");
  return `diff-file-${index}-${normalized || "file"}`;
}

function getUtf8ByteLength(text: string): number {
  if (text.length === 0) return 0;
  if (typeof TextEncoder !== "undefined") {
    return new TextEncoder().encode(text).byteLength;
  }
  return text.length * 2;
}

export interface PreloadHighlightedFileInput {
  name: string;
  contents: string;
  theme?: DiffTheme;
  disableFileHeader?: boolean;
  lang?: SupportedLanguages;
  maxBytes?: number;
}

/**
 * Server-side pre-highlighter for a single file using `@pierre/diffs/ssr` and
 * `@pierre/highlights`. Gracefully skips oversized files and catches errors so
 * SSR never fails.
 */
export async function preloadHighlightedFile({
  name,
  contents,
  theme = "system",
  disableFileHeader = false,
  lang,
  maxBytes = MAX_SSR_PRELOAD_BYTES,
}: PreloadHighlightedFileInput): Promise<string | undefined> {
  if (!contents || getUtf8ByteLength(contents) > maxBytes) {
    return undefined;
  }
  try {
    const { preloadFile } = await import("@pierre/diffs/ssr");
    const result = await preloadFile({
      file: { name, contents, lang },
      options: buildFileOptions(theme, { disableFileHeader }),
    });
    return result.prerenderedHTML;
  } catch {
    return undefined;
  }
}

export interface PreloadHighlightedFileDiffInput {
  fileDiff: FileDiffMetadata;
  theme?: DiffTheme;
  diffStyle?: "unified" | "split";
  disableFileHeader?: boolean;
  maxBytes?: number;
}

/**
 * Server-side pre-highlighter for a single parsed `FileDiffMetadata`.
 */
export async function preloadHighlightedFileDiff({
  fileDiff,
  theme = "system",
  diffStyle = "unified",
  disableFileHeader = true,
  maxBytes = MAX_SSR_PRELOAD_BYTES,
}: PreloadHighlightedFileDiffInput): Promise<string | undefined> {
  const approxChars =
    fileDiff.additionCharacterCount + fileDiff.deletionCharacterCount;
  if (approxChars === 0 || approxChars > maxBytes) {
    return undefined;
  }
  try {
    const { preloadFileDiff } = await import("@pierre/diffs/ssr");
    const result = await preloadFileDiff({
      fileDiff,
      options: buildDiffOptions(theme, { diffStyle, disableFileHeader }),
    });
    return result.prerenderedHTML;
  } catch {
    return undefined;
  }
}

export interface PreloadHighlightedPatchInput {
  patch: string;
  theme?: DiffTheme;
  diffStyle?: "unified" | "split";
  disableFileHeader?: boolean;
  maxBytes?: number;
  maxFiles?: number;
}

/** Shown in place of file and line counts when `files_truncated` is true. */
export const TOO_MANY_FILES_LABEL = "Too many files";

/** Why the server left a diff out, or undefined when it did not. */
export function getTruncatedDiffMessage(
  diff?: { patch_truncated: boolean; files_truncated: boolean } | null,
): string | undefined {
  if (diff?.files_truncated) {
    return "This diff changes too many files to display.";
  }
  if (diff?.patch_truncated) return "This diff is too large to display.";
  return undefined;
}

export interface PreloadedPatchResult {
  prerenderedByFile: Record<string, string>;
}

/**
 * Server-side pre-highlighter for a multi-file unified git patch using
 * `@pierre/diffs/ssr` (`preloadFileDiff`) with `@pierre/highlights`.
 * Skips SSR highlighting for patches exceeding `maxBytes` (default 400KB)
 * and catches errors cleanly so SSR never crashes.
 */
export async function preloadHighlightedPatch({
  patch,
  theme = "system",
  diffStyle = "unified",
  disableFileHeader = true,
  maxBytes = MAX_SSR_PRELOAD_BYTES,
  maxFiles = 25,
}: PreloadHighlightedPatchInput): Promise<PreloadedPatchResult> {
  // Check the size first, so a large patch is never parsed.
  if (getUtf8ByteLength(patch) > maxBytes) {
    return { prerenderedByFile: {} };
  }
  const files = parseUnifiedPatch(patch);
  if (files.length === 0) {
    return { prerenderedByFile: {} };
  }

  try {
    const { preloadFileDiff } = await import("@pierre/diffs/ssr");
    const options = buildDiffOptions(theme, { diffStyle, disableFileHeader });
    const targets = files.slice(0, maxFiles);
    const entries = await Promise.all(
      targets.map(async (fileDiff): Promise<[string, string] | null> => {
        if (fileDiff.hunks.length === 0) return null;
        try {
          const result = await preloadFileDiff({ fileDiff, options });
          return [fileDiff.name, result.prerenderedHTML];
        } catch {
          return null;
        }
      }),
    );

    const prerenderedByFile: Record<string, string> = {};
    for (const entry of entries) {
      if (entry != null) {
        prerenderedByFile[entry[0]] = entry[1];
      }
    }
    return { prerenderedByFile };
  } catch {
    return { prerenderedByFile: {} };
  }
}

function createDiffWorker(): Worker {
  return new Worker(
    new URL("@pierre/diffs/worker/worker.js", import.meta.url),
    { type: "module" },
  );
}

const WORKER_POOL_OPTIONS: WorkerPoolOptions = {
  workerFactory: createDiffWorker,
  poolSize: 2,
  mainThreadMaxCharacters: 20_000,
  onWorkerError(event) {
    if (
      "preventDefault" in event &&
      typeof event.preventDefault === "function"
    ) {
      event.preventDefault();
    }
  },
};

const WORKER_HIGHLIGHTER_OPTIONS: WorkerInitializationRenderOptions = {
  theme: DIFFS_THEME,
  preferredHighlighter: PREFERRED_HIGHLIGHTER,
};

export interface DiffWorkerProviderProps {
  children: ReactNode;
  enabled?: boolean;
}

/**
 * Provides a shared `@pierre/diffs` Web Worker pool configured for
 * `@pierre/highlights`. Safe for SSR: `WorkerPoolContextProvider` skips worker
 * initialization when `window` is undefined, and non-worker environments
 * gracefully fall back to main-thread highlighting.
 */
export function DiffWorkerProvider({
  children,
  enabled = true,
}: DiffWorkerProviderProps): ReactNode {
  if (!enabled) {
    return children;
  }

  // On SSR (`typeof window === 'undefined'`), `WorkerPoolContextProvider`
  // renders the Provider with `value={undefined}` without touching `Worker`,
  // keeping SSR and client hydration trees identical. Only bypass if running
  // inside a browser-like DOM environment that lacks `Worker` (e.g. jsdom).
  if (typeof window !== "undefined" && typeof Worker === "undefined") {
    return children;
  }

  return createElement(WorkerPoolContextProvider, {
    poolOptions: WORKER_POOL_OPTIONS,
    highlighterOptions: WORKER_HIGHLIGHTER_OPTIONS,
    children,
  });
}
