import { useEffect, useState, type FormEvent } from "react";
import {
  Check,
  CheckCircle2,
  CircleDot,
  GitMerge,
  GitPullRequest,
  GitPullRequestClosed,
  Plus,
  Search,
  Tag,
  X,
} from "lucide-react";
import { buttonVariants, Dropdown } from "~/components/ui";
import type { Label } from "~/lib/types/issue";
import { AppLink } from "./AppLink";
import {
  getActiveStatusFromQuery,
  hasLabelInQuery,
  setStatusInQuery,
  toggleLabelInQuery,
} from "./query";

export type QueryFilterKind = "issues" | "pulls";

export interface QueryFilterBarProps {
  kind: QueryFilterKind;
  query: string;
  onQueryChange: (nextQuery: string) => void;
  counts: {
    open: number;
    closed: number;
    merged?: number;
  };
  labels?: Label[];
  newHref?: string;
  newLabel?: string;
  canCreate?: boolean;
}

export function QueryFilterBar({
  kind,
  query,
  onQueryChange,
  counts,
  labels = [],
  newHref,
  newLabel,
  canCreate = false,
}: QueryFilterBarProps) {
  const [draft, setDraft] = useState(query);

  useEffect(() => {
    setDraft(query);
  }, [query]);

  const activeStatus =
    kind === "issues"
      ? getActiveStatusFromQuery(query, ["open", "closed"] as const)
      : getActiveStatusFromQuery(query, ["open", "merged", "closed"] as const);

  const handleSubmit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    onQueryChange(draft.trim());
  };

  const handleClear = () => {
    setDraft("");
    onQueryChange("");
  };

  const handleToggleStatus = (status: "open" | "merged" | "closed") => {
    const next =
      activeStatus === status
        ? setStatusInQuery(query, null)
        : setStatusInQuery(query, status);
    onQueryChange(next);
  };

  const segmentBtnClass = (active: boolean) =>
    [
      "inline-flex items-center gap-1.5 rounded px-2.5 py-1 text-xs font-medium transition-colors cursor-pointer whitespace-nowrap",
      active
        ? "bg-background-default text-foreground-default shadow-2xs ring-1 ring-border-default"
        : "text-foreground-muted hover:text-foreground-default",
    ].join(" ");

  return (
    <div className="flex flex-col gap-2.5 border-b border-border-default bg-background-subtle/50 px-3.5 py-3">
      <div className="flex flex-wrap items-center justify-between gap-2.5">
        {/* Status quick-toggle segmented buttons */}
        <div
          className="inline-flex items-center gap-0.5 rounded-md border border-border-default bg-background-inset/80 p-0.5"
          role="group"
          aria-label={
            kind === "issues"
              ? "Filter issues by status"
              : "Filter pull requests by status"
          }
        >
          <button
            type="button"
            onClick={() => handleToggleStatus("open")}
            aria-pressed={activeStatus === "open"}
            className={segmentBtnClass(activeStatus === "open")}
          >
            {kind === "issues" ? (
              <CircleDot className="size-3.5 text-foreground-success" />
            ) : (
              <GitPullRequest className="size-3.5 text-foreground-success" />
            )}
            <span>Open</span>
            <span className="font-mono text-[11px] text-foreground-subtle">
              {counts.open}
            </span>
          </button>

          {kind === "pulls" ? (
            <button
              type="button"
              onClick={() => handleToggleStatus("merged")}
              aria-pressed={activeStatus === "merged"}
              className={segmentBtnClass(activeStatus === "merged")}
            >
              <GitMerge className="size-3.5 text-foreground-pull-branch" />
              <span>Merged</span>
              <span className="font-mono text-[11px] text-foreground-subtle">
                {counts.merged ?? 0}
              </span>
            </button>
          ) : null}

          <button
            type="button"
            onClick={() => handleToggleStatus("closed")}
            aria-pressed={activeStatus === "closed"}
            className={segmentBtnClass(activeStatus === "closed")}
          >
            {kind === "issues" ? (
              <CheckCircle2 className="size-3.5 text-foreground-danger" />
            ) : (
              <GitPullRequestClosed className="size-3.5 text-foreground-danger" />
            )}
            <span>Closed</span>
            <span className="font-mono text-[11px] text-foreground-subtle">
              {counts.closed}
            </span>
          </button>
        </div>

        {/* Right actions: optional Labels filter dropdown + New primary button */}
        <div className="flex items-center gap-2">
          {labels.length > 0 ? (
            <Dropdown
              align="right"
              menuClassName="w-60 p-1"
              trigger={
                <button
                  type="button"
                  className={buttonVariants({ variant: "default", size: "sm" })}
                >
                  <Tag className="size-3.5 text-foreground-muted" />
                  <span>Labels</span>
                </button>
              }
            >
              <div className="px-2.5 py-1.5 text-[11px] font-medium uppercase tracking-wide text-foreground-subtle">
                Filter by label
              </div>
              <div className="max-h-60 overflow-y-auto">
                {labels.map((label) => {
                  const selected = hasLabelInQuery(query, label.name);
                  const hex = label.color.replace(/^#/, "");
                  return (
                    <button
                      key={label.id}
                      type="button"
                      onClick={() =>
                        onQueryChange(toggleLabelInQuery(query, label.name))
                      }
                      className="flex w-full items-center gap-2 rounded px-2.5 py-1.5 text-left text-xs text-foreground-default hover:bg-background-subtle cursor-pointer"
                    >
                      <span
                        className="size-2.5 shrink-0 rounded-full ring-1 ring-inset ring-black/15"
                        style={{ backgroundColor: `#${hex}` }}
                      />
                      <span className="min-w-0 flex-1 truncate font-medium">
                        {label.name}
                      </span>
                      {selected ? (
                        <Check className="size-3.5 shrink-0 text-foreground-info" />
                      ) : null}
                    </button>
                  );
                })}
              </div>
            </Dropdown>
          ) : null}

          {canCreate && newHref ? (
            <AppLink
              href={newHref}
              className={buttonVariants({ variant: "primary", size: "sm" })}
            >
              <Plus className="size-3.5" />
              <span>
                {newLabel ||
                  (kind === "issues" ? "New issue" : "New pull request")}
              </span>
            </AppLink>
          ) : null}
        </div>
      </div>

      {/* Structured search/filter input */}
      <form onSubmit={handleSubmit} className="relative flex items-center">
        <Search className="pointer-events-none absolute left-2.5 size-3.5 text-foreground-subtle" />
        <input
          type="text"
          value={draft}
          onChange={(e) => setDraft(e.target.value)}
          placeholder={
            kind === "issues"
              ? "Filter issues (e.g. is:open label:bug assignee:alice)..."
              : "Filter pull requests (e.g. is:open label:enhancement assignee:bob)..."
          }
          aria-label="Filter query"
          className="h-8 w-full rounded-md border border-border-default bg-background-default pl-8 pr-16 font-mono text-xs text-foreground-default placeholder:font-sans placeholder:text-foreground-placeholder transition-colors focus:border-border-focus focus:outline-none focus:ring-2 focus:ring-border-focus/25"
        />
        {draft.length > 0 ? (
          <button
            type="button"
            onClick={handleClear}
            aria-label="Clear filter query"
            className="absolute right-2 inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-foreground-subtle hover:bg-background-inset hover:text-foreground-default cursor-pointer"
          >
            <X className="size-3" />
            <span>Clear</span>
          </button>
        ) : null}
      </form>
    </div>
  );
}
