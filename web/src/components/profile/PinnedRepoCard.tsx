import {
  BookMarked,
  CircleDot,
  GitFork,
  GitPullRequest,
  Lock,
  Star,
} from "lucide-react";
import { Link } from "@tanstack/react-router";
import { Badge, RelativeTime } from "~/components/ui";
import type { Repo } from "~/lib/types/repo";

// One pinned repository on a user profile. Cards sit in an equal-height grid,
// so the description grows (flex-1) and keeps the footers aligned.
// With showActivity the footer also shows open issues, open PRs, and the
// last update time (used by the profile repository grid).
export function PinnedRepoCard({
  repo,
  showActivity = false,
}: {
  repo: Repo;
  showActivity?: boolean;
}) {
  return (
    <div className="tngl-card flex h-full flex-col p-4">
      <div className="flex flex-wrap items-center gap-2">
        <BookMarked className="size-3.5 shrink-0 text-foreground-subtle" />
        <Link
          to="/$owner/$repo"
          params={{ owner: repo.owner.username, repo: repo.name }}
          className="min-w-0 truncate text-[14px] font-semibold text-foreground-default hover:text-foreground-info"
        >
          {repo.name}
        </Link>

        {repo.is_private ? (
          <Badge variant="default">
            <Lock className="size-2.5" />
            <span>Private</span>
          </Badge>
        ) : null}
      </div>

      {repo.forked_from ? (
        <div className="mt-1 text-[11px] text-foreground-subtle">
          forked from{" "}
          <Link
            to="/$owner/$repo"
            params={{
              owner: repo.forked_from.owner_username,
              repo: repo.forked_from.name,
            }}
            className="hover:text-foreground-default hover:underline"
          >
            {repo.forked_from.owner_username}/{repo.forked_from.name}
          </Link>
        </div>
      ) : null}

      <p className="mt-1 line-clamp-2 flex-1 text-[13px] text-foreground-muted">
        {repo.description}
      </p>

      <div className="mt-3 flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-foreground-subtle">
        <span className="inline-flex items-center gap-1">
          <Star className="size-3.5" />
          <span className="font-mono">{repo.stars_count}</span>
        </span>
        <span className="inline-flex items-center gap-1">
          <GitFork className="size-3.5" />
          <span className="font-mono">{repo.forks_count}</span>
        </span>
        {showActivity && repo.open_issues_count > 0 ? (
          <Link
            to="/$owner/$repo/issues"
            params={{ owner: repo.owner.username, repo: repo.name }}
            className="inline-flex items-center gap-1 hover:text-foreground-default"
          >
            <CircleDot className="size-3.5" />
            <span className="font-mono">{repo.open_issues_count}</span>
          </Link>
        ) : null}
        {showActivity && repo.open_prs_count > 0 ? (
          <Link
            to="/$owner/$repo/pulls"
            params={{ owner: repo.owner.username, repo: repo.name }}
            className="inline-flex items-center gap-1 hover:text-foreground-default"
          >
            <GitPullRequest className="size-3.5" />
            <span className="font-mono">{repo.open_prs_count}</span>
          </Link>
        ) : null}
        {showActivity ? (
          <span>
            Updated <RelativeTime date={repo.updated_at} />
          </span>
        ) : null}
      </div>
    </div>
  );
}
