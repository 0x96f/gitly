import { useMemo, useState } from "react";
import { createFileRoute, Link } from "@tanstack/react-router";
import { Download, Search, Tag, X } from "lucide-react";
import { encodeRefSplat } from "~/components/repo";
import { buttonVariants, RelativeTime } from "~/components/ui";
import { api } from "~/lib/api";
import { getRepoTagsFn } from "~/lib/repo-server";

export const Route = createFileRoute("/$owner/$repo/tags")({
  loader: async ({ params }) => {
    return getRepoTagsFn({
      data: { owner: params.owner, repo: params.repo },
    });
  },
  component: RepoTagsPage,
});

function RepoTagsPage() {
  const { owner, repo: repoName } = Route.useParams();
  const { tags } = Route.useLoaderData();
  const [query, setQuery] = useState("");

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return tags;
    return tags.filter(
      (t) =>
        t.name.toLowerCase().includes(q) ||
        (t.message && t.message.toLowerCase().includes(q)),
    );
  }, [tags, query]);

  return (
    <div className="tngl-card overflow-hidden">
      <div className="flex flex-wrap items-center justify-between gap-2.5 border-b border-border-default bg-background-subtle px-4 py-2.5">
        <div className="flex items-center gap-2 text-xs font-semibold text-foreground-default">
          <Tag className="size-3.5 text-foreground-muted" />
          <span>Tags</span>
          <span className="rounded-full bg-background-inset leading-none px-1.5 py-0.5 text-[11px] font-medium text-foreground-muted tabular-nums">
            {tags.length}
          </span>
        </div>

        <div className="relative w-56">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-foreground-subtle" />
          <input
            type="text"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Filter tags..."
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
          {tags.length === 0
            ? "No tags have been published for this repository yet."
            : `No tags matching "${query.trim()}".`}
        </div>
      ) : (
        <div className="divide-y divide-border-subtle">
          {filtered.map((tag) => (
            <div
              key={tag.name}
              className="flex flex-col gap-2 px-4 py-3 transition-colors hover:bg-background-subtle sm:flex-row sm:items-center sm:justify-between"
            >
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <Link
                    to="/$owner/$repo/tree/$"
                    params={{
                      owner,
                      repo: repoName,
                      _splat: encodeRefSplat(tag.name),
                    }}
                    className="inline-flex items-center gap-1.5 font-mono text-xs font-semibold text-foreground-default hover:text-foreground-info hover:underline"
                  >
                    <Tag className="size-3.5 text-foreground-muted" />
                    <span>{tag.name}</span>
                  </Link>
                  <Link
                    to="/$owner/$repo/commit/$sha"
                    params={{ owner, repo: repoName, sha: tag.sha }}
                    className="rounded border border-border-default bg-background-subtle px-1.5 py-0.5 font-mono text-[11px] text-foreground-muted hover:border-border-strong hover:text-foreground-default"
                  >
                    {tag.sha.slice(0, 7)}
                  </Link>
                  <RelativeTime
                    date={tag.created_at}
                    className="text-xs text-foreground-subtle"
                  />
                </div>
                {tag.message ? (
                  <p className="mt-1 truncate text-xs text-foreground-muted">
                    {tag.message}
                  </p>
                ) : null}
              </div>

              <div className="flex shrink-0 items-center gap-1.5">
                <a
                  href={api.git.archiveUrl(owner, repoName, tag.name, "tar.gz")}
                  className={buttonVariants({ variant: "default", size: "xs" })}
                >
                  <Download className="size-3" />
                  <span>tar.gz</span>
                </a>
                <a
                  href={api.git.archiveUrl(owner, repoName, tag.name, "zip")}
                  className={buttonVariants({ variant: "default", size: "xs" })}
                >
                  <Download className="size-3" />
                  <span>zip</span>
                </a>
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
