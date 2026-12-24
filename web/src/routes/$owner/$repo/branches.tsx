import { useMemo, useState } from "react";
import { createFileRoute, Link } from "@tanstack/react-router";
import { GitBranch, GitCommitHorizontal, Search, X } from "lucide-react";
import { encodeRefSplat, useRepo } from "~/components/repo";
import { Badge, buttonVariants, RelativeTime } from "~/components/ui";
import { getRepoBranchesFn } from "~/lib/repo-server";

export const Route = createFileRoute("/$owner/$repo/branches")({
  loader: async ({ params }) => {
    return getRepoBranchesFn({
      data: { owner: params.owner, repo: params.repo },
    });
  },
  component: RepoBranchesPage,
});

function RepoBranchesPage() {
  const repo = useRepo();
  const { owner, repo: repoName } = Route.useParams();
  const { branches } = Route.useLoaderData();
  const [query, setQuery] = useState("");

  const defaultBranch = repo.default_branch || "main";

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    const list = q
      ? branches.filter(
          (b) =>
            b.name.toLowerCase().includes(q) ||
            b.subject.toLowerCase().includes(q),
        )
      : branches;
    return [...list].sort((a, b) => {
      if (a.is_default || a.name === defaultBranch) return -1;
      if (b.is_default || b.name === defaultBranch) return 1;
      return (
        new Date(b.updated_at).getTime() - new Date(a.updated_at).getTime()
      );
    });
  }, [branches, defaultBranch, query]);

  return (
    <div className="tngl-card overflow-hidden">
      <div className="flex flex-wrap items-center justify-between gap-2.5 border-b border-border-default bg-background-subtle px-4 py-2.5">
        <div className="flex items-center gap-2 text-xs font-semibold text-foreground-default">
          <GitBranch className="size-3.5 text-foreground-muted" />
          <span>Branches</span>
          <span className="rounded-full bg-background-inset leading-none px-1.5 py-0.5 text-[11px] font-medium text-foreground-muted tabular-nums">
            {branches.length}
          </span>
        </div>

        <div className="relative w-56">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-foreground-subtle" />
          <input
            type="text"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Filter branches..."
            className="h-7 w-full rounded-md border border-border-default bg-background-default pl-7 pr-6 text-xs text-foreground-default placeholder:text-foreground-placeholder focus:border-border-focus focus:outline-none"
          />
          {query ? (
            <button
              type="button"
              onClick={() => setQuery("")}
              aria-label="Clear filter"
              className="absolute right-1.5 top-1/2 -translate-y-1/2 rounded p-0.5 text-foreground-subtle hover:text-foreground-default cursor-pointer"
            >
              <X className="size-3" />
            </button>
          ) : null}
        </div>
      </div>

      {filtered.length === 0 ? (
        <div className="px-4 py-10 text-center text-xs text-foreground-subtle">
          {branches.length === 0
            ? "This repository does not have any branches yet."
            : `No branches matching "${query.trim()}".`}
        </div>
      ) : (
        <div className="divide-y divide-border-subtle">
          {filtered.map((branch) => {
            const isDef = branch.is_default || branch.name === defaultBranch;
            return (
              <div
                key={branch.name}
                className="flex flex-col gap-2 px-4 py-3 transition-colors hover:bg-background-subtle sm:flex-row sm:items-center sm:justify-between"
              >
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <Link
                      to="/$owner/$repo"
                      params={{ owner, repo: repoName }}
                      search={
                        branch.name === defaultBranch
                          ? {}
                          : { ref: branch.name }
                      }
                      className="rounded border border-border-default bg-background-subtle px-2 py-0.5 font-mono text-xs font-medium text-foreground-default hover:border-border-strong hover:text-foreground-info"
                    >
                      {branch.name}
                    </Link>
                    {isDef ? <Badge variant="info">default</Badge> : null}
                  </div>
                  <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-xs text-foreground-subtle">
                    <Link
                      to="/$owner/$repo/commit/$sha"
                      params={{ owner, repo: repoName, sha: branch.sha }}
                      className="font-mono text-[11px] text-foreground-muted hover:text-foreground-default hover:underline"
                    >
                      {branch.sha.slice(0, 7)}
                    </Link>
                    {branch.subject ? (
                      <>
                        <span>·</span>
                        <span className="truncate max-w-md text-foreground-muted">
                          {branch.subject}
                        </span>
                      </>
                    ) : null}
                    <span>·</span>
                    <span>updated</span>
                    <RelativeTime date={branch.updated_at} />
                  </div>
                </div>

                <div className="flex shrink-0 items-center gap-1.5">
                  <Link
                    to="/$owner/$repo/commits/$"
                    params={{
                      owner,
                      repo: repoName,
                      _splat: encodeRefSplat(branch.name),
                    }}
                    className={buttonVariants({
                      variant: "default",
                      size: "xs",
                    })}
                  >
                    <GitCommitHorizontal className="size-3" />
                    <span>Commits</span>
                  </Link>
                  <Link
                    to="/$owner/$repo/tree/$"
                    params={{
                      owner,
                      repo: repoName,
                      _splat: encodeRefSplat(branch.name),
                    }}
                    className={buttonVariants({
                      variant: "default",
                      size: "xs",
                    })}
                  >
                    Browse
                  </Link>
                </div>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
