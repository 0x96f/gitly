import { useMemo } from "react";
import { Link } from "@tanstack/react-router";
import { CornerLeftUp, FileCode2, FileText, Folder } from "lucide-react";
import { RelativeTime } from "~/components/ui";
import type { TreeEntry } from "~/lib/types/git";
import { encodeRefSplat, isMarkdownPath } from "./utils";

export interface FileTreeTableProps {
  owner: string;
  repo: string;
  activeRef: string;
  entries: TreeEntry[];
  filter?: string;
  parentPath?: string | null;
  compact?: boolean;
  emptyMessage?: string;
}

export function FileTreeTable({
  owner,
  repo,
  activeRef,
  entries,
  filter = "",
  parentPath = null,
  compact = false,
  emptyMessage = "No files in this directory.",
}: FileTreeTableProps) {
  const sortedFiltered = useMemo(() => {
    const q = filter.trim().toLowerCase();
    const filtered = q
      ? entries.filter((entry) => entry.name.toLowerCase().includes(q))
      : entries;

    return [...filtered].sort((a, b) => {
      if (a.kind !== b.kind) {
        return a.kind === "tree" ? -1 : 1;
      }
      return a.name.localeCompare(b.name);
    });
  }, [entries, filter]);

  return (
    <div className="divide-y divide-border-subtle">
      {parentPath !== null ? (
        <div className="flex items-center px-3.5 py-2 text-[13px] transition-colors hover:bg-background-subtle">
          {parentPath === "" ? (
            <Link
              to="/$owner/$repo"
              params={{ owner, repo }}
              search={activeRef ? { ref: activeRef } : {}}
              className="inline-flex items-center gap-2 font-mono text-xs font-medium text-foreground-muted hover:text-foreground-default"
            >
              <CornerLeftUp className="size-3.5" />
              <span>..</span>
            </Link>
          ) : (
            <Link
              to="/$owner/$repo/tree/$"
              params={{
                owner,
                repo,
                _splat: encodeRefSplat(activeRef, parentPath),
              }}
              className="inline-flex items-center gap-2 font-mono text-xs font-medium text-foreground-muted hover:text-foreground-default"
            >
              <CornerLeftUp className="size-3.5" />
              <span>..</span>
            </Link>
          )}
        </div>
      ) : null}

      {sortedFiltered.length === 0 ? (
        <div className="px-4 py-8 text-center text-xs text-foreground-subtle">
          {filter.trim()
            ? `No files matching "${filter.trim()}".`
            : emptyMessage}
        </div>
      ) : (
        sortedFiltered.map((entry) => {
          const isDir = entry.kind === "tree";
          const splat = encodeRefSplat(activeRef, entry.path);
          const isMd = !isDir && isMarkdownPath(entry.name);

          return (
            <div
              key={`${entry.kind}:${entry.path}`}
              className={[
                "group flex items-center gap-3 px-3.5 text-[13px] transition-colors hover:bg-background-subtle",
                compact ? "py-1.5" : "py-2",
              ].join(" ")}
            >
              <div className="flex min-w-0 flex-1 items-center gap-2 sm:w-[40%] sm:flex-none">
                {isDir ? (
                  <Folder className="size-4 shrink-0 fill-foreground-muted/15 text-foreground-muted" />
                ) : isMd ? (
                  <FileText className="size-4 shrink-0 text-foreground-subtle" />
                ) : (
                  <FileCode2 className="size-4 shrink-0 text-foreground-subtle" />
                )}
                {isDir ? (
                  <Link
                    to="/$owner/$repo/tree/$"
                    params={{ owner, repo, _splat: splat }}
                    className="truncate font-medium text-foreground-default hover:text-foreground-info hover:underline"
                  >
                    {entry.name}
                  </Link>
                ) : (
                  <Link
                    to="/$owner/$repo/blob/$"
                    params={{ owner, repo, _splat: splat }}
                    className="truncate text-foreground-default hover:text-foreground-info hover:underline"
                  >
                    {entry.name}
                  </Link>
                )}
              </div>

              <div className="hidden min-w-0 flex-1 sm:block">
                {entry.last_commit ? (
                  <Link
                    to="/$owner/$repo/commit/$sha"
                    params={{ owner, repo, sha: entry.last_commit.sha }}
                    className={[
                      "block truncate text-xs hover:text-foreground-default hover:underline",
                      compact
                        ? "text-foreground-subtle"
                        : "text-foreground-muted",
                    ].join(" ")}
                    title={entry.last_commit.subject}
                  >
                    {entry.last_commit.subject}
                  </Link>
                ) : null}
              </div>

              <div className="shrink-0 whitespace-nowrap text-right text-xs text-foreground-subtle tabular-nums">
                {entry.last_commit?.authored_at ? (
                  <RelativeTime date={entry.last_commit.authored_at} />
                ) : null}
              </div>
            </div>
          );
        })
      )}
    </div>
  );
}
