import { useMemo, useState } from "react";
import { Link } from "@tanstack/react-router";
import { Check, ChevronDown, GitBranch, Search, Tag } from "lucide-react";
import { Dropdown } from "~/components/ui";
import type { BranchInfo, TagInfo } from "~/lib/types/git";

export interface RefSelectorProps {
  owner: string;
  repo: string;
  currentRef: string;
  defaultBranch: string;
  branches: BranchInfo[];
  tags: TagInfo[];
  onSelectRef: (ref: string) => void;
  className?: string;
}

export function RefSelector({
  owner,
  repo,
  currentRef,
  defaultBranch,
  branches,
  tags,
  onSelectRef,
  className = "",
}: RefSelectorProps) {
  const [tab, setTab] = useState<"branches" | "tags">("branches");
  const [query, setQuery] = useState("");

  const isTag = useMemo(
    () =>
      tags.some((t) => t.name === currentRef) &&
      !branches.some((b) => b.name === currentRef),
    [tags, branches, currentRef],
  );

  const filteredBranches = useMemo(() => {
    const q = query.trim().toLowerCase();
    const list = q
      ? branches.filter((b) => b.name.toLowerCase().includes(q))
      : branches;
    return [...list].sort((a, b) => {
      if (a.is_default || a.name === defaultBranch) return -1;
      if (b.is_default || b.name === defaultBranch) return 1;
      return a.name.localeCompare(b.name);
    });
  }, [branches, defaultBranch, query]);

  const filteredTags = useMemo(() => {
    const q = query.trim().toLowerCase();
    return q ? tags.filter((t) => t.name.toLowerCase().includes(q)) : tags;
  }, [tags, query]);

  const displayRef = currentRef || defaultBranch || "main";

  return (
    <Dropdown
      align="left"
      className={className}
      menuClassName="w-72 p-0 overflow-hidden"
      trigger={
        <button
          type="button"
          className="inline-flex h-8 max-w-52 items-center gap-1.5 rounded-md border border-border-default bg-background-default px-2.5 text-[13px] font-medium text-foreground-default transition-colors hover:border-border-strong hover:bg-background-subtle cursor-pointer"
        >
          {isTag ? (
            <Tag className="size-3.5 shrink-0 text-foreground-muted" />
          ) : (
            <GitBranch className="size-3.5 shrink-0 text-foreground-muted" />
          )}
          <span className="truncate font-mono text-xs">{displayRef}</span>
          <ChevronDown className="size-3.5 shrink-0 text-foreground-subtle" />
        </button>
      }
    >
      <RefSelectorMenu
        owner={owner}
        repo={repo}
        currentRef={displayRef}
        defaultBranch={defaultBranch}
        tab={tab}
        setTab={setTab}
        query={query}
        setQuery={setQuery}
        branches={filteredBranches}
        tags={filteredTags}
        totalBranches={branches.length}
        totalTags={tags.length}
        onSelectRef={onSelectRef}
      />
    </Dropdown>
  );
}

interface RefSelectorMenuProps {
  owner: string;
  repo: string;
  currentRef: string;
  defaultBranch: string;
  tab: "branches" | "tags";
  setTab: (tab: "branches" | "tags") => void;
  query: string;
  setQuery: (q: string) => void;
  branches: BranchInfo[];
  tags: TagInfo[];
  totalBranches: number;
  totalTags: number;
  onSelectRef: (ref: string) => void;
}

function RefSelectorMenu({
  owner,
  repo,
  currentRef,
  defaultBranch,
  tab,
  setTab,
  query,
  setQuery,
  branches,
  tags,
  totalBranches,
  totalTags,
  onSelectRef,
}: RefSelectorMenuProps) {
  return (
    <div onClick={(e) => e.stopPropagation()}>
      <div className="border-b border-border-default p-2">
        <div className="relative">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-foreground-subtle" />
          <input
            type="text"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Find a branch or tag..."
            className="h-7 w-full rounded border border-border-default bg-background-subtle pl-7 pr-2 text-xs text-foreground-default placeholder:text-foreground-placeholder focus:border-border-focus focus:bg-background-default focus:outline-none"
          />
        </div>
        <div className="mt-2 grid grid-cols-2 gap-1 rounded bg-background-inset p-0.5 text-xs">
          <button
            type="button"
            onClick={() => setTab("branches")}
            className={[
              "rounded px-2 py-1 font-medium transition-colors cursor-pointer",
              tab === "branches"
                ? "bg-background-default text-foreground-default shadow-2xs"
                : "text-foreground-muted hover:text-foreground-default",
            ].join(" ")}
          >
            Branches ({totalBranches})
          </button>
          <button
            type="button"
            onClick={() => setTab("tags")}
            className={[
              "rounded px-2 py-1 font-medium transition-colors cursor-pointer",
              tab === "tags"
                ? "bg-background-default text-foreground-default shadow-2xs"
                : "text-foreground-muted hover:text-foreground-default",
            ].join(" ")}
          >
            Tags ({totalTags})
          </button>
        </div>
      </div>

      <div className="max-h-60 overflow-y-auto py-1">
        {tab === "branches" ? (
          branches.length > 0 ? (
            branches.map((branch) => {
              const active = branch.name === currentRef;
              const isDef = branch.is_default || branch.name === defaultBranch;
              return (
                <button
                  key={branch.name}
                  type="button"
                  onClick={() => {
                    onSelectRef(branch.name);
                    document.dispatchEvent(
                      new KeyboardEvent("keydown", { key: "Escape" }),
                    );
                  }}
                  className={[
                    "flex w-full items-center justify-between gap-2 px-3 py-1.5 text-left text-xs transition-colors cursor-pointer",
                    active
                      ? "bg-background-inset font-medium text-foreground-default"
                      : "text-foreground-default hover:bg-background-subtle",
                  ].join(" ")}
                >
                  <span className="flex min-w-0 items-center gap-1.5">
                    <Check
                      className={`size-3.5 shrink-0 ${active ? "text-foreground-default" : "opacity-0"}`}
                    />
                    <span className="truncate font-mono">{branch.name}</span>
                  </span>
                  {isDef ? (
                    <span className="shrink-0 rounded-full border border-border-default bg-background-subtle px-1.5 py-0.5 text-[10px] text-foreground-muted">
                      default
                    </span>
                  ) : null}
                </button>
              );
            })
          ) : (
            <div className="px-3 py-4 text-center text-xs text-foreground-subtle">
              No matching branches
            </div>
          )
        ) : tags.length > 0 ? (
          tags.map((tag) => {
            const active = tag.name === currentRef;
            return (
              <button
                key={tag.name}
                type="button"
                onClick={() => {
                  onSelectRef(tag.name);
                  document.dispatchEvent(
                    new KeyboardEvent("keydown", { key: "Escape" }),
                  );
                }}
                className={[
                  "flex w-full items-center gap-1.5 px-3 py-1.5 text-left text-xs transition-colors cursor-pointer",
                  active
                    ? "bg-background-inset font-medium text-foreground-default"
                    : "text-foreground-default hover:bg-background-subtle",
                ].join(" ")}
              >
                <Check
                  className={`size-3.5 shrink-0 ${active ? "text-foreground-default" : "opacity-0"}`}
                />
                <span className="truncate font-mono">{tag.name}</span>
              </button>
            );
          })
        ) : (
          <div className="px-3 py-4 text-center text-xs text-foreground-subtle">
            {totalTags === 0 ? "No tags yet" : "No matching tags"}
          </div>
        )}
      </div>

      <div className="flex items-center justify-between border-t border-border-default bg-background-subtle px-3 py-2 text-[11px] font-medium">
        <Link
          to="/$owner/$repo/branches"
          params={{ owner, repo }}
          onClick={() =>
            document.dispatchEvent(
              new KeyboardEvent("keydown", { key: "Escape" }),
            )
          }
          className="text-foreground-muted hover:text-foreground-default hover:underline"
        >
          View all branches
        </Link>
        <Link
          to="/$owner/$repo/tags"
          params={{ owner, repo }}
          onClick={() =>
            document.dispatchEvent(
              new KeyboardEvent("keydown", { key: "Escape" }),
            )
          }
          className="text-foreground-muted hover:text-foreground-default hover:underline"
        >
          View all tags
        </Link>
      </div>
    </div>
  );
}
