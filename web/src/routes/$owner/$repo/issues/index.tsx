import { createFileRoute, useNavigate } from "@tanstack/react-router";
import {
  CheckCircle2,
  CircleDot,
  MessageSquare,
  RotateCcw,
} from "lucide-react";
import {
  AppLink,
  loadIssuesListFn,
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

interface IssuesSearch {
  q?: string;
  page?: number;
}

export const Route = createFileRoute("/$owner/$repo/issues/")({
  validateSearch: (search: Record<string, unknown>): IssuesSearch => {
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
    return loadIssuesListFn({
      data: {
        owner: params.owner,
        repo: params.repo,
        q: deps.q,
        page: deps.page,
      },
    });
  },
  head: ({ params }) => ({
    meta: [{ title: `Issues · ${params.owner}/${params.repo} — Gitly` }],
  }),
  component: IssuesListPage,
});

function IssuesListPage() {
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
        kind="issues"
        query={activeQuery}
        onQueryChange={updateQuery}
        counts={list.counts}
        labels={labels}
        canCreate={Boolean(currentUser)}
        newHref={`/${owner}/${repo}/issues/new`}
        newLabel="New issue"
      />

      {list.issues.length === 0 ? (
        <div className="px-6 py-12 text-center">
          <div className="mx-auto flex size-10 items-center justify-center rounded-full bg-background-inset text-foreground-muted">
            <CircleDot className="size-5" />
          </div>
          <h3 className="mt-3 text-sm font-semibold text-foreground-default">
            No matching issues
          </h3>
          <p className="mx-auto mt-1 max-w-sm text-xs text-foreground-muted">
            {activeQuery !== "is:open"
              ? "Try adjusting or clearing your search filters to see more issues."
              : "There are no open issues in this repository yet."}
          </p>
          <div className="mt-4 flex items-center justify-center gap-2">
            {activeQuery !== "is:open" ? (
              <Button
                size="sm"
                variant="default"
                onClick={() => updateQuery("is:open")}
              >
                <RotateCcw className="size-3.5" />
                Reset filters
              </Button>
            ) : null}
          </div>
        </div>
      ) : (
        <div className="space-y-2 p-3">
          {list.issues.map((issue) => (
            <div
              key={issue.id}
              className="tngl-card flex flex-col gap-2 p-3 transition-colors hover:border-border-strong sm:flex-row sm:items-start sm:justify-between"
            >
              <div className="min-w-0 flex-1 space-y-1.5">
                <div className="flex flex-wrap items-center gap-2">
                  <Badge variant={issue.state === "open" ? "open" : "closed"}>
                    {issue.state === "open" ? (
                      <CircleDot className="size-3" />
                    ) : (
                      <CheckCircle2 className="size-3" />
                    )}
                    {issue.state === "open" ? "Open" : "Closed"}
                  </Badge>

                  <AppLink
                    href={`/${owner}/${repo}/issues/${issue.number}`}
                    className="min-w-0 text-[14px] font-semibold text-foreground-default hover:text-foreground-info transition-colors"
                  >
                    {issue.title}
                  </AppLink>

                  <span className="font-mono text-xs text-foreground-subtle">
                    #{issue.number}
                  </span>
                </div>

                <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 text-xs text-foreground-muted">
                  <AppLink
                    href={`/${issue.author.username}`}
                    className="inline-flex items-center gap-1.5 hover:text-foreground-default"
                  >
                    <Avatar
                      username={issue.author.username}
                      src={issue.author.avatar_url}
                      name={issue.author.display_name}
                      size="xs"
                    />
                    <span className="font-medium">{issue.author.username}</span>
                  </AppLink>
                  <span className="text-foreground-subtle">
                    opened <RelativeTime date={issue.created_at} />
                  </span>

                  {issue.labels.length > 0 ? (
                    <div className="flex flex-wrap items-center gap-1">
                      {issue.labels.map((label) => (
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
                {issue.assignees.length > 0 ? (
                  <div
                    className="flex items-center -space-x-1.5"
                    aria-label={`Assigned to ${issue.assignees.map((u) => u.username).join(", ")}`}
                  >
                    {issue.assignees.slice(0, 4).map((assignee) => (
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
                  href={`/${owner}/${repo}/issues/${issue.number}`}
                  className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-xs text-foreground-muted hover:bg-background-inset hover:text-foreground-default"
                  aria-label={`${issue.comments_count} comments`}
                >
                  <MessageSquare className="size-3.5 text-foreground-subtle" />
                  <span className="font-mono text-[11px]">
                    {issue.comments_count}
                  </span>
                </AppLink>
              </div>
            </div>
          ))}
        </div>
      )}

      <PaginationBar
        page={currentPage}
        itemCount={list.issues.length}
        total={list.total}
        onPageChange={updatePage}
      />
    </div>
  );
}
