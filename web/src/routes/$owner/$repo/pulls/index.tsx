import { createFileRoute, useNavigate } from "@tanstack/react-router";
import {
  ArrowRight,
  CheckCircle2,
  FileWarning,
  GitMerge,
  GitPullRequest,
  GitPullRequestClosed,
  MessageSquare,
  RotateCcw,
} from "lucide-react";
import {
  AppLink,
  loadPullsListFn,
  NotFoundCard,
  PaginationBar,
  QueryFilterBar,
  toggleLabelInQuery,
} from "~/components/issues-prs";
import {
  Avatar,
  Badge,
  Button,
  LabelChip,
  RelativeTime,
} from "~/components/ui";
import type { PullRequest } from "~/lib/types";

interface PullsSearch {
  q?: string;
  page?: number;
}

export const Route = createFileRoute("/$owner/$repo/pulls/")({
  validateSearch: (search: Record<string, unknown>): PullsSearch => {
    const q = typeof search.q === "string" ? search.q : undefined;
    const rawPage =
      typeof search.page === "number"
        ? search.page
        : typeof search.page === "string"
          ? Number.parseInt(search.page, 10)
          : undefined;
    const page =
      rawPage !== undefined && Number.isFinite(rawPage) && rawPage > 1
        ? rawPage
        : undefined;
    return { q, page };
  },
  loaderDeps: ({ search }) => ({
    q: search.q ?? "is:open",
    page: search.page ?? 1,
  }),
  loader: async ({ params, deps }) => {
    return loadPullsListFn({
      data: {
        owner: params.owner,
        repo: params.repo,
        q: deps.q,
        page: deps.page,
      },
    });
  },
  head: ({ params }) => ({
    meta: [{ title: `Pull Requests · ${params.owner}/${params.repo} — Gitly` }],
  }),
  component: PullsListPage,
});

function PullStateBadge({ state }: { state: PullRequest["state"] }) {
  if (state === "merged") {
    return (
      <Badge variant="merged">
        <GitMerge className="size-3" />
        Merged
      </Badge>
    );
  }
  if (state === "closed") {
    return (
      <Badge variant="closed">
        <GitPullRequestClosed className="size-3" />
        Closed
      </Badge>
    );
  }
  return (
    <Badge variant="open">
      <GitPullRequest className="size-3" />
      Open
    </Badge>
  );
}

function PullsListPage() {
  const { owner, repo } = Route.useParams();
  const search = Route.useSearch();
  const navigate = useNavigate({ from: Route.fullPath });
  const { currentUser, repo: repoData, list, labels } = Route.useLoaderData();

  const activeQuery = search.q ?? "is:open";
  const currentPage = search.page ?? 1;

  if (!repoData) {
    return (
      <NotFoundCard
        title="Repository not found"
        description={`We couldn't find ${owner}/${repo}, or you don't have permission to view it.`}
        backHref="/"
        backLabel="Back to home"
      />
    );
  }

  const updateQuery = (nextQ: string) => {
    void navigate({
      search: {
        q: nextQ,
        page: undefined,
      },
    });
  };

  const updatePage = (nextPage: number) => {
    void navigate({
      search: {
        q: search.q,
        page: nextPage > 1 ? nextPage : undefined,
      },
    });
  };

  return (
    <div className="tngl-card overflow-hidden">
      <QueryFilterBar
        kind="pulls"
        query={activeQuery}
        onQueryChange={updateQuery}
        counts={list.counts}
        labels={labels}
        canCreate={Boolean(currentUser)}
        newHref={`/${owner}/${repo}/pulls/new`}
        newLabel="New pull request"
      />

      {list.pulls.length === 0 ? (
        <div className="px-6 py-12 text-center">
          <div className="mx-auto flex size-10 items-center justify-center rounded-full bg-background-inset text-foreground-muted">
            <GitPullRequest className="size-5" />
          </div>
          <h3 className="mt-3 text-sm font-semibold text-foreground-default">
            No matching pull requests
          </h3>
          <p className="mx-auto mt-1 max-w-sm text-xs text-foreground-muted">
            {activeQuery !== "is:open"
              ? "Try adjusting or clearing your search filters to see more pull requests."
              : "There are no open pull requests in this repository yet."}
          </p>
          {activeQuery !== "is:open" ? (
            <div className="mt-4">
              <Button
                size="sm"
                variant="default"
                onClick={() => updateQuery("is:open")}
              >
                <RotateCcw className="size-3.5" />
                Reset filters
              </Button>
            </div>
          ) : null}
        </div>
      ) : (
        <div className="space-y-2 p-3">
          {list.pulls.map((pull) => {
            const isCrossFork =
              pull.head_repo_owner !== owner || pull.head_repo_name !== repo;
            const headDisplay = isCrossFork
              ? `${pull.head_repo_owner}:${pull.head_branch}`
              : pull.head_branch;
            const approved = pull.reviews_summary?.approved ?? 0;
            const changesRequested =
              pull.reviews_summary?.changes_requested ?? 0;

            return (
              <div
                key={pull.id}
                className="tngl-card flex flex-col gap-2 p-3 transition-colors hover:border-border-strong sm:flex-row sm:items-start sm:justify-between"
              >
                <div className="min-w-0 flex-1 space-y-1.5">
                  <div className="flex flex-wrap items-center gap-2">
                    <PullStateBadge state={pull.state} />

                    <AppLink
                      href={`/${owner}/${repo}/pulls/${pull.number}`}
                      className="min-w-0 text-[14px] font-semibold text-foreground-default hover:text-foreground-info transition-colors"
                    >
                      {pull.title}
                    </AppLink>

                    <span className="font-mono text-xs text-foreground-subtle">
                      #{pull.number}
                    </span>

                    {changesRequested > 0 ? (
                      <Badge variant="danger">
                        <FileWarning className="size-3" />
                        Changes requested
                      </Badge>
                    ) : approved > 0 ? (
                      <Badge variant="open">
                        <CheckCircle2 className="size-3" />
                        Approved{approved > 1 ? ` (${approved})` : ""}
                      </Badge>
                    ) : null}
                  </div>

                  <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 text-xs text-foreground-muted">
                    <AppLink
                      href={`/${pull.author.username}`}
                      className="inline-flex items-center gap-1.5 hover:text-foreground-default"
                    >
                      <Avatar
                        username={pull.author.username}
                        src={pull.author.avatar_url}
                        name={pull.author.display_name}
                        size="xs"
                      />
                      <span className="font-medium">
                        {pull.author.username}
                      </span>
                    </AppLink>

                    <span className="text-foreground-subtle">
                      {pull.state === "merged" && pull.merged_at ? (
                        <>
                          merged <RelativeTime date={pull.merged_at} />
                        </>
                      ) : (
                        <>
                          opened <RelativeTime date={pull.created_at} />
                        </>
                      )}
                    </span>

                    {/* Branch summary: head -> base */}
                    <span className="inline-flex max-w-full items-center gap-1 rounded border border-border-default bg-background-subtle px-1.5 py-0.5 font-mono text-[11px]">
                      <span className="max-w-36 truncate text-foreground-pull-branch">
                        {headDisplay}
                      </span>
                      <ArrowRight className="size-3 shrink-0 text-foreground-subtle" />
                      <span className="max-w-28 truncate text-foreground-target-branch">
                        {pull.base_branch}
                      </span>
                    </span>

                    {pull.labels.length > 0 ? (
                      <div className="flex flex-wrap items-center gap-1">
                        {pull.labels.map((label) => (
                          <LabelChip
                            key={label.id}
                            name={label.name}
                            color={label.color}
                            description={label.description}
                            onClick={() =>
                              updateQuery(
                                toggleLabelInQuery(activeQuery, label.name),
                              )
                            }
                          />
                        ))}
                      </div>
                    ) : null}
                  </div>
                </div>

                {/* Right side: assignees + comment count */}
                <div className="flex shrink-0 items-center gap-3 self-end sm:self-center">
                  {pull.assignees.length > 0 ? (
                    <div
                      className="flex items-center -space-x-1.5"
                      aria-label={`Assigned to ${pull.assignees.map((u) => u.username).join(", ")}`}
                    >
                      {pull.assignees.slice(0, 4).map((assignee) => (
                        <AppLink
                          key={assignee.id}
                          href={`/${assignee.username}`}
                          className="rounded-full ring-2 ring-background-default hover:z-10"
                        >
                          <Avatar
                            username={assignee.username}
                            src={assignee.avatar_url}
                            name={assignee.display_name}
                            size="sm"
                          />
                        </AppLink>
                      ))}
                    </div>
                  ) : null}

                  <AppLink
                    href={`/${owner}/${repo}/pulls/${pull.number}`}
                    className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-xs text-foreground-muted hover:bg-background-inset hover:text-foreground-default"
                    aria-label={`${pull.comments_count} comments`}
                  >
                    <MessageSquare className="size-3.5 text-foreground-subtle" />
                    <span className="font-mono text-[11px]">
                      {pull.comments_count}
                    </span>
                  </AppLink>
                </div>
              </div>
            );
          })}
        </div>
      )}

      <PaginationBar
        page={currentPage}
        itemCount={list.pulls.length}
        total={list.total}
        onPageChange={updatePage}
      />
    </div>
  );
}
