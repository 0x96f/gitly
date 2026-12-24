import { BookMarked, GitFork, Lock, Star } from "lucide-react";
import { Link } from "@tanstack/react-router";
import { Badge } from "~/components/ui";
import type { Repo } from "~/lib/types";

// One pinned repository on a user profile. Cards sit in an equal-height grid,
// so the description grows (flex-1) and keeps the footers aligned.
export function PinnedRepoCard({ repo }: { repo: Repo }) {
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

      <div className="mt-3 flex items-center gap-x-4 text-xs text-foreground-subtle">
        <span className="inline-flex items-center gap-1">
          <Star className="size-3.5" />
          <span className="font-mono">{repo.stars_count}</span>
        </span>
        <span className="inline-flex items-center gap-1">
          <GitFork className="size-3.5" />
          <span className="font-mono">{repo.forks_count}</span>
        </span>
      </div>
    </div>
  );
}
