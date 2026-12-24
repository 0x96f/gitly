import { Link } from "@tanstack/react-router";
import { encodeRefSplat } from "./utils";

export interface PathBreadcrumbProps {
  owner: string;
  repo: string;
  activeRef: string;
  defaultBranch: string;
  path: string;
  isFile?: boolean;
}

export function PathBreadcrumb({
  owner,
  repo,
  activeRef,
  defaultBranch,
  path,
  isFile = false,
}: PathBreadcrumbProps) {
  const segments = path.split("/").filter(Boolean);

  return (
    <nav
      aria-label="Repository path"
      className="flex min-w-0 flex-wrap items-center gap-1 font-mono text-xs"
    >
      <Link
        to="/$owner/$repo"
        params={{ owner, repo }}
        search={
          activeRef && activeRef !== defaultBranch ? { ref: activeRef } : {}
        }
        className="font-semibold text-foreground-default hover:text-foreground-info hover:underline"
      >
        {repo}
      </Link>
      {segments.map((segment, index) => {
        const isLast = index === segments.length - 1;
        const subPath = segments.slice(0, index + 1).join("/");

        return (
          <span
            key={subPath}
            className="inline-flex items-center gap-1 min-w-0"
          >
            <span className="text-foreground-subtle">/</span>
            {isLast ? (
              <span
                className={
                  isFile
                    ? "font-semibold text-foreground-default"
                    : "font-semibold text-foreground-default"
                }
              >
                {segment}
              </span>
            ) : (
              <Link
                to="/$owner/$repo/tree/$"
                params={{
                  owner,
                  repo,
                  _splat: encodeRefSplat(activeRef, subPath),
                }}
                className="text-foreground-muted hover:text-foreground-default hover:underline"
              >
                {segment}
              </Link>
            )}
          </span>
        );
      })}
    </nav>
  );
}
