import { useEffect, useMemo, useState } from "react";
import {
  File as PierreFile,
  type FileContents,
  type SelectedLineRange,
  type SupportedLanguages,
} from "@pierre/diffs/react";
import {
  buildFileOptions,
  DIFFS_CONTAINER_STYLE,
  type DiffTheme,
} from "~/lib/diffs";

export interface CodeFileViewerProps {
  name: string;
  contents: string;
  theme: DiffTheme;
  prerenderedHTML?: string;
  selectedLines?: SelectedLineRange | null;
  onLineSelected?: (range: SelectedLineRange | null) => void;
  disableHeader?: boolean;
  wrapLines?: boolean;
  lang?: SupportedLanguages;
  className?: string;
}

export function CodeFileViewer({
  name,
  contents,
  theme,
  prerenderedHTML,
  selectedLines,
  onLineSelected,
  disableHeader = false,
  wrapLines = false,
  lang,
  className = "",
}: CodeFileViewerProps) {
  const [hydrated, setHydrated] = useState(false);

  useEffect(() => {
    setHydrated(true);
  }, []);

  const file = useMemo<FileContents>(
    () => ({
      name,
      contents,
      lang,
      cacheKey: `${name}:${contents.length}`,
    }),
    [name, contents, lang],
  );

  const options = useMemo(
    () =>
      buildFileOptions(theme, {
        disableFileHeader: disableHeader,
        overflow: wrapLines ? "wrap" : "scroll",
        enableLineSelection: Boolean(onLineSelected),
        onLineSelected,
      }),
    [theme, disableHeader, wrapLines, onLineSelected],
  );

  const showFallback = !prerenderedHTML && !hydrated;

  return (
    <div
      className={`tngl-card overflow-hidden ${className}`.trim()}
      data-theme={theme === "system" ? undefined : theme}
    >
      {showFallback ? (
        <div className="overflow-x-auto bg-background-default">
          {!disableHeader && (
            <div className="flex items-center justify-between border-b border-border-default bg-background-subtle px-3.5 py-2 text-xs font-medium text-foreground-muted">
              <span className="truncate font-mono">{name}</span>
            </div>
          )}
          <pre
            className="m-0 overflow-x-auto p-3.5 font-mono text-[13px] leading-[21px] text-foreground-default"
            style={{ whiteSpace: wrapLines ? "pre-wrap" : "pre" }}
          >
            <code>{contents}</code>
          </pre>
        </div>
      ) : (
        <PierreFile
          file={file}
          options={options}
          selectedLines={selectedLines}
          prerenderedHTML={prerenderedHTML}
          style={DIFFS_CONTAINER_STYLE}
          className="block w-full"
        />
      )}
    </div>
  );
}
