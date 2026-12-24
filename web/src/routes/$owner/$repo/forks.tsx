import { createFileRoute, Link } from "@tanstack/react-router";
import { GitFork, Lock, Star } from "lucide-react";
import { formatCount } from "~/components/repo";
import { Avatar, Badge, RelativeTime } from "~/components/ui";
import { getRepoForksFn } from "~/lib/repo-server";

export const Route = createFileRoute("/$owner/$repo/forks")({
  loader: async ({ params }) => {
    return getRepoForksFn({
      data: { owner: params.owner, repo: params.repo },
    });
  },
  component: RepoForksPage,
});

function RepoForksPage() {
  const { forks } = Route.useLoaderData();

  return (
    <div className="tngl-card overflow-hidden">
      <div className="flex items-center justify-between gap-2 border-b border-border-default bg-background-subtle px-4 py-2.5">
        <div className="flex items-center gap-2 text-xs font-semibold text-foreground-default">
          <GitFork className="size-3.5 text-foreground-muted" />
          <span>Forks</span>
          <span className="rounded-full bg-background-inset leading-none px-1.5 py-0.5 text-[11px] font-medium text-foreground-muted tabular-nums">
            {forks.length}
          </span>
        </div>
      </div>

      {forks.length === 0 ? (
        <div className="px-4 py-10 text-center text-xs text-foreground-subtle">
          No forks of this repository yet.
        </div>
      ) : (
        <div className="divide-y divide-border-subtle">
          {forks.map((fork) => (
            <div
              key={fork.id}
              className="flex flex-col gap-2 px-4 py-3 transition-colors hover:bg-background-subtle sm:flex-row sm:items-center sm:justify-between"
            >
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <Avatar
                    username={fork.owner.username}
                    src={fork.owner.avatar_url}
                    name={fork.owner.display_name || fork.owner.username}
                    size="sm"
                  />
                  <Link
                    to="/$owner/$repo"
                    params={{ owner: fork.owner.username, repo: fork.name }}
                    className="text-[13px] font-semibold text-foreground-default hover:text-foreground-info hover:underline"
                  >
                    {fork.owner.username}/{fork.name}
                  </Link>
                  {fork.is_private ? (
                    <Badge variant="default">
                      <Lock className="size-2.5" />
                      <span>Private</span>
                    </Badge>
                  ) : null}
                </div>
                {fork.description ? (
                  <p className="mt-1 truncate text-xs text-foreground-muted">
                    {fork.description}
                  </p>
                ) : null}
              </div>

              <div className="flex shrink-0 items-center gap-3 text-xs text-foreground-subtle">
                <span className="inline-flex items-center gap-1 tabular-nums">
                  <Star className="size-3" />
                  <span>{formatCount(fork.stars_count)}</span>
                </span>
                <span>
                  updated <RelativeTime date={fork.updated_at} />
                </span>
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
