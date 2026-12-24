import { createFileRoute, Link } from "@tanstack/react-router";
import { Star } from "lucide-react";
import { Avatar } from "~/components/ui";
import { getRepoStarsFn } from "~/lib/repo-server";

export const Route = createFileRoute("/$owner/$repo/stars")({
  loader: async ({ params }) => {
    return getRepoStarsFn({
      data: { owner: params.owner, repo: params.repo },
    });
  },
  component: RepoStarsPage,
});

function RepoStarsPage() {
  const { users } = Route.useLoaderData();

  return (
    <div className="tngl-card overflow-hidden">
      <div className="flex items-center justify-between gap-2 border-b border-border-default bg-background-subtle px-4 py-2.5">
        <div className="flex items-center gap-2 text-xs font-semibold text-foreground-default">
          <Star className="size-3.5 text-foreground-muted" />
          <span>Stargazers</span>
          <span className="rounded-full bg-background-inset leading-none px-1.5 py-0.5 text-[11px] font-medium text-foreground-muted tabular-nums">
            {users.length}
          </span>
        </div>
      </div>

      {users.length === 0 ? (
        <div className="px-4 py-10 text-center text-xs text-foreground-subtle">
          No one has starred this repository yet.
        </div>
      ) : (
        <div className="grid grid-cols-1 divide-y divide-border-subtle sm:grid-cols-2 sm:divide-y-0">
          {users.map((user) => (
            <Link
              key={user.id}
              to="/$owner"
              params={{ owner: user.username }}
              className="flex items-center gap-3 border-b border-border-subtle px-4 py-3 transition-colors hover:bg-background-subtle"
            >
              <Avatar
                username={user.username}
                src={user.avatar_url}
                name={user.display_name || user.username}
                size="lg"
              />
              <div className="min-w-0">
                <div className="truncate text-[13px] font-semibold text-foreground-default">
                  {user.display_name || user.username}
                </div>
                <div className="truncate font-mono text-xs text-foreground-muted">
                  @{user.username}
                </div>
              </div>
            </Link>
          ))}
        </div>
      )}
    </div>
  );
}
