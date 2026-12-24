import { useState } from "react";
import { createFileRoute, Link, useNavigate } from "@tanstack/react-router";
import { GitBranch, GitCommitHorizontal, Search, Tag, X } from "lucide-react";
import {
  CodeCloneDropdown,
  EmptyRepoCard,
  encodeRefSplat,
  FileTreeTable,
  formatCount,
  ReadmeCard,
  RefSelector,
  useRepo,
} from "~/components/repo";
import { Badge, RelativeTime } from "~/components/ui";
import { getRepoOverviewFn } from "~/lib/repo-server";

interface OverviewSearch {
  ref?: string;
}

export const Route = createFileRoute("/$owner/$repo/")({
  validateSearch: (search: Record<string, unknown>): OverviewSearch => ({
    ref:
      typeof search.ref === "string" && search.ref.trim().length > 0
        ? search.ref.trim()
        : undefined,
  }),
  loaderDeps: ({ search }) => ({ ref: search.ref }),
  loader: async ({ params, deps }) => {
    return getRepoOverviewFn({
      data: { owner: params.owner, repo: params.repo, ref: deps.ref },
    });
  },
  component: RepoOverviewPage,
});

function RepoOverviewPage() {
  const repo = useRepo();
  const { owner, repo: repoName } = Route.useParams();
  const { overview, error } = Route.useLoaderData();
  const navigate = useNavigate();

  const [fileFilter, setFileFilter] = useState("");

  if (!overview) {
    return (
      <div className="tngl-card p-8 text-center">
        <p className="text-sm font-medium text-foreground-default">
          Unable to load repository contents
        </p>
        {error ? (
          <p className="mt-1 text-xs text-foreground-muted">{error}</p>
        ) : null}
      </div>
    );
  }

  if (overview.is_empty) {
    return <EmptyRepoCard repo={repo} />;
  }

  const defaultBranch =
    overview.default_branch || repo.default_branch || "main";
  const activeRef = overview.ref || defaultBranch;
  const commitsCount = overview.counts?.commits ?? overview.commits.length;
  const branchesCount = overview.counts?.branches ?? overview.branches.length;
  const tagsCount = overview.counts?.tags ?? overview.tags.length;

  const latestCommits = overview.commits.slice(0, 5);
  const previewBranches = [...overview.branches]
    .sort((a, b) => {
      if (a.is_default || a.name === defaultBranch) return -1;
      if (b.is_default || b.name === defaultBranch) return 1;
      return (
        new Date(b.updated_at).getTime() - new Date(a.updated_at).getTime()
      );
    })
    .slice(0, 5);
  const previewTags = overview.tags.slice(0, 5);

  const handleSelectRef = (nextRef: string) => {
    void navigate({
      to: "/$owner/$repo",
      params: { owner, repo: repoName },
      search: nextRef === defaultBranch ? {} : { ref: nextRef },
    });
  };

  return (
    <div>
      {/* Primary Tangled Overview Card */}
      <div className="tngl-card overflow-hidden">
        {/* Repo Toolbar */}
        <div className="flex flex-wrap items-center justify-between gap-2.5 bg-background-subtle px-3.5 py-2.5">
          <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
            <RefSelector
              owner={owner}
              repo={repoName}
              currentRef={activeRef}
              defaultBranch={defaultBranch}
              branches={overview.branches}
              tags={overview.tags}
              onSelectRef={handleSelectRef}
            />

            {/* Quick File Filter */}
            <div className="relative min-w-36 max-w-56 flex-1">
              <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-foreground-subtle" />
              <input
                type="text"
                value={fileFilter}
                onChange={(e) => setFileFilter(e.target.value)}
                placeholder="Filter files..."
                aria-label="Filter files"
                className="h-8 w-full rounded-md border border-border-default bg-background-default pl-7 pr-7 text-xs text-foreground-default placeholder:text-foreground-placeholder transition-colors focus:border-border-focus focus:outline-none focus:ring-2 focus:ring-border-focus/20"
              />
              {fileFilter ? (
                <button
                  type="button"
                  onClick={() => setFileFilter("")}
                  aria-label="Clear file filter"
                  className="absolute right-2 top-1/2 -translate-y-1/2 rounded p-0.5 text-foreground-subtle hover:text-foreground-default cursor-pointer"
                >
                  <X className="size-3" />
                </button>
              ) : null}
            </div>
          </div>

          {/* Stat Links & Code Dropdown */}
          <div className="flex flex-wrap items-center gap-3">
            <div className="hidden items-center gap-3 text-xs text-foreground-muted lg:flex">
              <Link
                to="/$owner/$repo/commits/$"
                params={{
                  owner,
                  repo: repoName,
                  _splat: encodeRefSplat(activeRef),
                }}
                className="inline-flex items-center gap-1 transition-colors hover:text-foreground-default"
              >
                <GitCommitHorizontal className="size-3.5 text-foreground-subtle" />
                <span className="font-semibold text-foreground-default tabular-nums">
                  {formatCount(commitsCount)}
                </span>
                <span>{commitsCount === 1 ? "commit" : "commits"}</span>
              </Link>

              <Link
                to="/$owner/$repo/branches"
                params={{ owner, repo: repoName }}
                className="inline-flex items-center gap-1 transition-colors hover:text-foreground-default"
              >
                <GitBranch className="size-3.5 text-foreground-subtle" />
                <span className="font-semibold text-foreground-default tabular-nums">
                  {formatCount(branchesCount)}
                </span>
                <span>{branchesCount === 1 ? "branch" : "branches"}</span>
              </Link>

              <Link
                to="/$owner/$repo/tags"
                params={{ owner, repo: repoName }}
                className="inline-flex items-center gap-1 transition-colors hover:text-foreground-default"
              >
                <Tag className="size-3.5 text-foreground-subtle" />
                <span className="font-semibold text-foreground-default tabular-nums">
                  {formatCount(tagsCount)}
                </span>
                <span>{tagsCount === 1 ? "tag" : "tags"}</span>
              </Link>
            </div>

            <CodeCloneDropdown
              owner={owner}
              repo={repoName}
              activeRef={activeRef}
              cloneHttpsUrl={repo.clone_https_url}
              cloneSshUrl={repo.clone_ssh_url}
            />
          </div>
        </div>

        {/* Asymmetric 2-Column Split (3fr Files | 2fr Metadata) */}
        <div className="grid grid-cols-1 border-t border-border-default md:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
          {/* Left Column: Files */}
          <div className="min-w-0 md:border-r md:border-border-default">
            <div className="flex items-center justify-between border-b border-border-subtle px-3.5 py-2 text-xs font-medium text-foreground-muted">
              <span>Files</span>
              <span className="font-mono text-[11px] text-foreground-subtle">
                {overview.entries.length}{" "}
                {overview.entries.length === 1 ? "item" : "items"}
              </span>
            </div>
            <FileTreeTable
              owner={owner}
              repo={repoName}
              activeRef={activeRef}
              entries={overview.entries}
              filter={fileFilter}
              compact
            />
          </div>

          {/* Right Column: Commits, Branches, Tags, Languages */}
          <div className="min-w-0 divide-y divide-border-default border-t border-border-default md:border-t-0">
            {/* Commits Section */}
            <section className="p-3.5">
              <div className="mb-2.5 flex items-center justify-between gap-2">
                <Link
                  to="/$owner/$repo/commits/$"
                  params={{
                    owner,
                    repo: repoName,
                    _splat: encodeRefSplat(activeRef),
                  }}
                  className="inline-flex items-center gap-1.5 text-xs font-semibold text-foreground-default hover:text-foreground-info"
                >
                  <GitCommitHorizontal className="size-3.5 text-foreground-muted" />
                  <span>Commits</span>
                  <span className="rounded-full bg-background-inset leading-none px-1.5 py-0.5 text-[11px] font-medium text-foreground-muted tabular-nums">
                    {formatCount(commitsCount)}
                  </span>
                </Link>
                <Link
                  to="/$owner/$repo/commits/$"
                  params={{
                    owner,
                    repo: repoName,
                    _splat: encodeRefSplat(activeRef),
                  }}
                  className="text-[11px] font-medium text-foreground-subtle hover:text-foreground-default hover:underline"
                >
                  View all
                </Link>
              </div>

              {latestCommits.length === 0 ? (
                <p className="text-xs text-foreground-subtle">
                  No commits yet.
                </p>
              ) : (
                <ul className="space-y-2">
                  {latestCommits.map((commit) => (
                    <li key={commit.sha} className="min-w-0 text-xs">
                      <div className="flex items-start justify-between gap-2">
                        <Link
                          to="/$owner/$repo/commit/$sha"
                          params={{ owner, repo: repoName, sha: commit.sha }}
                          className="truncate font-medium text-foreground-default hover:text-foreground-info hover:underline"
                          title={commit.subject}
                        >
                          {commit.subject}
                        </Link>
                        <Link
                          to="/$owner/$repo/commit/$sha"
                          params={{ owner, repo: repoName, sha: commit.sha }}
                          className="shrink-0 rounded border border-border-default bg-background-subtle px-1.5 py-0.5 font-mono text-[11px] text-foreground-muted hover:border-border-strong hover:text-foreground-default"
                        >
                          {commit.short_sha}
                        </Link>
                      </div>
                      <div className="mt-0.5 flex items-center gap-1.5 text-[11px] text-foreground-subtle">
                        <span className="truncate">
                          {commit.author_username || commit.author_name}
                        </span>
                        <span>·</span>
                        <RelativeTime
                          date={commit.authored_at}
                          className="shrink-0"
                        />
                      </div>
                    </li>
                  ))}
                </ul>
              )}
            </section>

            {/* Branches Section */}
            <section className="p-3.5">
              <div className="mb-2.5 flex items-center justify-between gap-2">
                <Link
                  to="/$owner/$repo/branches"
                  params={{ owner, repo: repoName }}
                  className="inline-flex items-center gap-1.5 text-xs font-semibold text-foreground-default hover:text-foreground-info"
                >
                  <GitBranch className="size-3.5 text-foreground-muted" />
                  <span>Branches</span>
                  <span className="rounded-full bg-background-inset leading-none px-1.5 py-0.5 text-[11px] font-medium text-foreground-muted tabular-nums">
                    {formatCount(branchesCount)}
                  </span>
                </Link>
                <Link
                  to="/$owner/$repo/branches"
                  params={{ owner, repo: repoName }}
                  className="text-[11px] font-medium text-foreground-subtle hover:text-foreground-default hover:underline"
                >
                  View all
                </Link>
              </div>

              {previewBranches.length === 0 ? (
                <p className="text-xs text-foreground-subtle">
                  No branches yet.
                </p>
              ) : (
                <ul className="space-y-1.5">
                  {previewBranches.map((branch) => {
                    const isDef =
                      branch.is_default || branch.name === defaultBranch;
                    return (
                      <li
                        key={branch.name}
                        className="flex items-center justify-between gap-2 text-xs"
                      >
                        <div className="flex min-w-0 items-center gap-1.5">
                          <Link
                            to="/$owner/$repo"
                            params={{ owner, repo: repoName }}
                            search={
                              branch.name === defaultBranch
                                ? {}
                                : { ref: branch.name }
                            }
                            className="truncate font-mono text-xs text-foreground-default hover:text-foreground-info hover:underline"
                          >
                            {branch.name}
                          </Link>
                          {isDef ? (
                            <Badge
                              variant="default"
                              className="px-1.5 py-0 text-[10px]"
                            >
                              default
                            </Badge>
                          ) : null}
                        </div>
                        <RelativeTime
                          date={branch.updated_at}
                          className="shrink-0 text-[11px] text-foreground-subtle"
                        />
                      </li>
                    );
                  })}
                </ul>
              )}
            </section>

            {/* Tags Section */}
            <section className="p-3.5">
              <div className="mb-2.5 flex items-center justify-between gap-2">
                <Link
                  to="/$owner/$repo/tags"
                  params={{ owner, repo: repoName }}
                  className="inline-flex items-center gap-1.5 text-xs font-semibold text-foreground-default hover:text-foreground-info"
                >
                  <Tag className="size-3.5 text-foreground-muted" />
                  <span>Tags</span>
                  <span className="rounded-full bg-background-inset leading-none px-1.5 py-0.5 text-[11px] font-medium text-foreground-muted tabular-nums">
                    {formatCount(tagsCount)}
                  </span>
                </Link>
                {tagsCount > 0 ? (
                  <Link
                    to="/$owner/$repo/tags"
                    params={{ owner, repo: repoName }}
                    className="text-[11px] font-medium text-foreground-subtle hover:text-foreground-default hover:underline"
                  >
                    View all
                  </Link>
                ) : null}
              </div>

              {previewTags.length === 0 ? (
                <p className="text-xs text-foreground-subtle">No tags yet</p>
              ) : (
                <ul className="space-y-1.5">
                  {previewTags.map((tag) => (
                    <li
                      key={tag.name}
                      className="flex items-center justify-between gap-2 text-xs"
                    >
                      <Link
                        to="/$owner/$repo"
                        params={{ owner, repo: repoName }}
                        search={{ ref: tag.name }}
                        className="truncate font-mono text-xs text-foreground-default hover:text-foreground-info hover:underline"
                      >
                        {tag.name}
                      </Link>
                      <RelativeTime
                        date={tag.created_at}
                        className="shrink-0 text-[11px] text-foreground-subtle"
                      />
                    </li>
                  ))}
                </ul>
              )}
            </section>

            {/* Languages Section */}
            {overview.languages.length > 0 ? (
              <section className="p-3.5">
                <h2 className="mb-2.5 text-xs font-semibold text-foreground-default">
                  Languages
                </h2>
                <div
                  className="flex h-2 w-full overflow-hidden rounded-full bg-background-inset"
                  aria-label="Language breakdown"
                >
                  {overview.languages.map((lang) => (
                    <div
                      key={lang.name}
                      style={{
                        width: `${Math.max(lang.percentage, 0.5)}%`,
                        backgroundColor: lang.color || "#6e6e6e",
                      }}
                      title={`${lang.name}: ${lang.percentage.toFixed(1)}%`}
                    />
                  ))}
                </div>
                <ul className="mt-2.5 flex flex-wrap gap-x-3.5 gap-y-1.5 text-xs">
                  {overview.languages.map((lang) => (
                    <li
                      key={lang.name}
                      className="inline-flex items-center gap-1.5 text-foreground-muted"
                    >
                      <span
                        className="size-2 shrink-0 rounded-full"
                        style={{ backgroundColor: lang.color || "#6e6e6e" }}
                        aria-hidden="true"
                      />
                      <span className="font-medium text-foreground-default">
                        {lang.name}
                      </span>
                      <span className="text-[11px] text-foreground-subtle tabular-nums">
                        {lang.percentage.toFixed(1)}%
                      </span>
                    </li>
                  ))}
                </ul>
              </section>
            ) : null}
          </div>
        </div>
      </div>

      {/* Layered README Card */}
      {overview.readme ? (
        <ReadmeCard
          owner={owner}
          repo={repoName}
          activeRef={activeRef}
          readme={overview.readme}
          className="mt-4"
        />
      ) : null}
    </div>
  );
}
