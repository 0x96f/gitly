import { useState } from "react";
import { createFileRoute, Link, useNavigate } from "@tanstack/react-router";
import {
  Check,
  ChevronLeft,
  ChevronRight,
  Code2,
  Copy,
  Ellipsis,
  GitCommitHorizontal,
  X,
} from "lucide-react";
import { encodeRefSplat, RefSelector, useRepo } from "~/components/repo";
import { Avatar, Button, buttonVariants, RelativeTime } from "~/components/ui";
import { getRepoCommitsFn } from "~/lib/repo-server";

interface CommitsSearch {
  page?: number;
  path?: string;
  ref?: string;
}

export const Route = createFileRoute("/$owner/$repo/commits/$")({
  validateSearch: (search: Record<string, unknown>): CommitsSearch => {
    const rawPage = Number(search.page);
    return {
      page:
        Number.isFinite(rawPage) && rawPage > 1
          ? Math.floor(rawPage)
          : undefined,
      path:
        typeof search.path === "string" && search.path.trim().length > 0
          ? search.path.trim()
          : undefined,
      ref:
        typeof search.ref === "string" && search.ref.trim().length > 0
          ? search.ref.trim()
          : undefined,
    };
  },
  loaderDeps: ({ search }) => ({
    page: search.page,
    path: search.path,
    ref: search.ref,
  }),
  loader: async ({ params, deps }) => {
    return getRepoCommitsFn({
      data: {
        owner: params.owner,
        repo: params.repo,
        splat: params._splat,
        ref: deps.ref,
        path: deps.path,
        page: deps.page ?? 1,
      },
    });
  },
  component: RepoCommitsPage,
});

function RepoCommitsPage() {
  const repo = useRepo();
  const { owner, repo: repoName } = Route.useParams();
  const {
    data,
    branches,
    tags,
    resolvedRef,
    resolvedPath,
    page,
    notFound,
    error,
  } = Route.useLoaderData();
  const navigate = useNavigate();

  const [expandedBodies, setExpandedBodies] = useState<Record<string, boolean>>(
    {},
  );
  const [copiedSha, setCopiedSha] = useState<string | null>(null);

  const defaultBranch = repo.default_branch || "main";
  const activeRef = resolvedRef || defaultBranch;

  const handleSelectRef = (nextRef: string) => {
    void navigate({
      to: "/$owner/$repo/commits/$",
      params: {
        owner,
        repo: repoName,
        _splat: encodeRefSplat(nextRef, resolvedPath || undefined),
      },
      search: {},
    });
  };

  const handleClearPath = () => {
    void navigate({
      to: "/$owner/$repo/commits/$",
      params: {
        owner,
        repo: repoName,
        _splat: encodeRefSplat(activeRef),
      },
      search: {},
    });
  };

  const handlePageChange = (nextPage: number) => {
    void navigate({
      to: "/$owner/$repo/commits/$",
      params: {
        owner,
        repo: repoName,
        _splat: encodeRefSplat(activeRef, resolvedPath || undefined),
      },
      search: nextPage > 1 ? { page: nextPage } : {},
    });
  };

  const handleCopySha = async (sha: string) => {
    try {
      await navigator.clipboard.writeText(sha);
      setCopiedSha(sha);
      window.setTimeout(
        () => setCopiedSha((prev) => (prev === sha ? null : prev)),
        1500,
      );
    } catch {
      // Clipboard unavailable
    }
  };

  const toggleBody = (sha: string) => {
    setExpandedBodies((prev) => ({ ...prev, [sha]: !prev[sha] }));
  };

  const commits = data?.commits ?? [];
  const hasMore = data?.has_more ?? false;

  return (
    <div className="tngl-card overflow-hidden">
      {/* Header Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-2.5 border-b border-border-default bg-background-subtle px-3.5 py-2.5">
        <div className="flex min-w-0 flex-wrap items-center gap-2.5">
          <RefSelector
            owner={owner}
            repo={repoName}
            currentRef={activeRef}
            defaultBranch={defaultBranch}
            branches={branches}
            tags={tags}
            onSelectRef={handleSelectRef}
          />
          <div className="flex items-center gap-1.5 text-xs font-semibold text-foreground-default">
            <GitCommitHorizontal className="size-3.5 text-foreground-muted" />
            <span>Commits</span>
          </div>
          {resolvedPath ? (
            <span className="inline-flex items-center gap-1 rounded-full border border-border-default bg-background-default px-2.5 py-0.5 font-mono text-[11px] text-foreground-muted">
              <span className="truncate max-w-64">{resolvedPath}</span>
              <button
                type="button"
                onClick={handleClearPath}
                aria-label="Clear path filter"
                className="ml-0.5 rounded-full p-0.5 text-foreground-subtle hover:bg-background-inset hover:text-foreground-default cursor-pointer"
              >
                <X className="size-2.5" />
              </button>
            </span>
          ) : null}
        </div>
      </div>

      {/* Content */}
      {notFound || !data ? (
        <div className="p-8 text-center">
          <p className="text-sm font-medium text-foreground-default">
            Commits not found
          </p>
          <p className="mt-1 text-xs text-foreground-muted">
            {error || `Could not load commits for ref "${activeRef}".`}
          </p>
        </div>
      ) : commits.length === 0 ? (
        <div className="p-8 text-center text-xs text-foreground-subtle">
          No commits found for this ref
          {resolvedPath ? ` and path "${resolvedPath}"` : ""}.
        </div>
      ) : (
        <div className="divide-y divide-border-subtle">
          {commits.map((commit) => {
            const hasBody = Boolean(commit.body && commit.body.trim());
            const bodyExpanded = Boolean(expandedBodies[commit.sha]);

            return (
              <div
                key={commit.sha}
                className="flex flex-col gap-2 px-4 py-3 transition-colors hover:bg-background-subtle sm:flex-row sm:items-start sm:justify-between"
              >
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-1.5">
                    <Link
                      to="/$owner/$repo/commit/$sha"
                      params={{ owner, repo: repoName, sha: commit.sha }}
                      className="truncate text-[13px] font-semibold text-foreground-default hover:text-foreground-info hover:underline"
                    >
                      {commit.subject}
                    </Link>
                    {hasBody ? (
                      <button
                        type="button"
                        onClick={() => toggleBody(commit.sha)}
                        aria-expanded={bodyExpanded}
                        title={
                          bodyExpanded ? "Hide commit body" : "Show commit body"
                        }
                        className="inline-flex h-5 shrink-0 items-center rounded border border-border-default bg-background-inset px-1.5 text-foreground-muted hover:text-foreground-default cursor-pointer"
                      >
                        <Ellipsis className="size-3" />
                      </button>
                    ) : null}
                  </div>

                  {hasBody && bodyExpanded ? (
                    <pre className="mt-2 whitespace-pre-wrap rounded-md border border-border-default bg-background-subtle px-3 py-2 font-mono text-xs leading-relaxed text-foreground-muted">
                      {commit.body?.trim()}
                    </pre>
                  ) : null}

                  <div className="mt-1 flex flex-wrap items-center gap-1.5 text-xs text-foreground-subtle">
                    <Avatar
                      username={commit.author_username || commit.author_name}
                      name={commit.author_name}
                      size="xs"
                    />
                    {commit.author_username ? (
                      <Link
                        to="/$owner"
                        params={{ owner: commit.author_username }}
                        className="font-medium text-foreground-muted hover:text-foreground-default hover:underline"
                      >
                        {commit.author_username}
                      </Link>
                    ) : (
                      <span className="font-medium text-foreground-muted">
                        {commit.author_name}
                      </span>
                    )}
                    <span>committed</span>
                    <RelativeTime date={commit.authored_at} />
                  </div>
                </div>

                {/* Right: Copyable SHA + Tree Browse */}
                <div className="flex shrink-0 items-center gap-1.5">
                  <div className="inline-flex overflow-hidden rounded-md border border-border-default bg-background-default text-xs">
                    <button
                      type="button"
                      onClick={() => void handleCopySha(commit.sha)}
                      title={`Copy full SHA (${commit.sha})`}
                      className="inline-flex h-7 items-center justify-center px-2 text-foreground-muted transition-colors hover:bg-background-subtle hover:text-foreground-default cursor-pointer"
                    >
                      {copiedSha === commit.sha ? (
                        <Check className="size-3 text-foreground-success" />
                      ) : (
                        <Copy className="size-3" />
                      )}
                    </button>
                    <Link
                      to="/$owner/$repo/commit/$sha"
                      params={{ owner, repo: repoName, sha: commit.sha }}
                      className="inline-flex h-7 items-center border-l border-border-default bg-background-subtle px-2 font-mono text-[11px] font-medium text-foreground-default transition-colors hover:bg-background-inset"
                    >
                      {commit.short_sha}
                    </Link>
                  </div>

                  <Link
                    to="/$owner/$repo/tree/$"
                    params={{
                      owner,
                      repo: repoName,
                      _splat: encodeRefSplat(commit.sha),
                    }}
                    title="Browse repository at this commit"
                    className={buttonVariants({
                      variant: "default",
                      size: "sm",
                      className: "px-2",
                    })}
                  >
                    <Code2 className="size-3.5 text-foreground-muted" />
                  </Link>
                </div>
              </div>
            );
          })}
        </div>
      )}

      {/* Pagination Footer */}
      {page > 1 || hasMore ? (
        <div className="flex items-center justify-between border-t border-border-default bg-background-subtle px-4 py-2.5">
          <Button
            variant="default"
            size="sm"
            disabled={page <= 1}
            onClick={() => handlePageChange(page - 1)}
          >
            <ChevronLeft className="size-3.5" />
            <span>Previous</span>
          </Button>
          <span className="text-xs text-foreground-subtle tabular-nums">
            Page {page}
          </span>
          <Button
            variant="default"
            size="sm"
            disabled={!hasMore}
            onClick={() => handlePageChange(page + 1)}
          >
            <span>Next</span>
            <ChevronRight className="size-3.5" />
          </Button>
        </div>
      ) : null}
    </div>
  );
}
