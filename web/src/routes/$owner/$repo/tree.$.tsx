import { useState } from "react";
import { createFileRoute, Link, useNavigate } from "@tanstack/react-router";
import { History, Search, X } from "lucide-react";
import {
  encodeRefSplat,
  FileTreeTable,
  PathBreadcrumb,
  ReadmeCard,
  RefSelector,
  useRepo,
} from "~/components/repo";
import { buttonVariants } from "~/components/ui";
import { getRepoTreeFn } from "~/lib/repo-server";

interface TreeSearch {
  ref?: string;
}

export const Route = createFileRoute("/$owner/$repo/tree/$")({
  validateSearch: (search: Record<string, unknown>): TreeSearch => ({
    ref:
      typeof search.ref === "string" && search.ref.trim().length > 0
        ? search.ref.trim()
        : undefined,
  }),
  loaderDeps: ({ search }) => ({ ref: search.ref }),
  loader: async ({ params, deps }) => {
    return getRepoTreeFn({
      data: {
        owner: params.owner,
        repo: params.repo,
        splat: params._splat,
        ref: deps.ref,
      },
    });
  },
  component: RepoTreePage,
});

function RepoTreePage() {
  const repo = useRepo();
  const { owner, repo: repoName } = Route.useParams();
  const { tree, branches, tags, resolvedRef, resolvedPath, notFound, error } =
    Route.useLoaderData();
  const navigate = useNavigate();
  const [fileFilter, setFileFilter] = useState("");

  const defaultBranch = repo.default_branch || "main";
  const activeRef = resolvedRef || defaultBranch;

  const handleSelectRef = (nextRef: string) => {
    if (resolvedPath) {
      void navigate({
        to: "/$owner/$repo/tree/$",
        params: {
          owner,
          repo: repoName,
          _splat: encodeRefSplat(nextRef, resolvedPath),
        },
      });
    } else {
      void navigate({
        to: "/$owner/$repo",
        params: { owner, repo: repoName },
        search: nextRef === defaultBranch ? {} : { ref: nextRef },
      });
    }
  };

  if (notFound || !tree) {
    return (
      <div className="tngl-card p-8 text-center">
        <h2 className="text-sm font-semibold text-foreground-default">
          Directory not found
        </h2>
        <p className="mt-1 text-xs text-foreground-muted">
          {error ||
            `The path "${resolvedPath || "/"}" does not exist at ${activeRef}.`}
        </p>
        <div className="mt-4">
          <Link
            to="/$owner/$repo"
            params={{ owner, repo: repoName }}
            className={buttonVariants({ variant: "default", size: "sm" })}
          >
            Back to overview
          </Link>
        </div>
      </div>
    );
  }

  const normalizedPath = resolvedPath.replace(/^\/+|\/+$/g, "");
  const parentPath = normalizedPath
    ? normalizedPath.includes("/")
      ? normalizedPath.slice(0, normalizedPath.lastIndexOf("/"))
      : ""
    : null;

  return (
    <div>
      <div className="tngl-card overflow-hidden">
        {/* Tree Header Toolbar */}
        <div className="flex flex-col items-stretch gap-2.5 border-b border-border-default bg-background-subtle px-3.5 py-2.5 sm:flex-row sm:flex-wrap sm:items-center sm:justify-between">
          <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2.5">
            <RefSelector
              owner={owner}
              repo={repoName}
              currentRef={activeRef}
              defaultBranch={defaultBranch}
              branches={branches}
              tags={tags}
              onSelectRef={handleSelectRef}
            />
            <PathBreadcrumb
              owner={owner}
              repo={repoName}
              activeRef={activeRef}
              defaultBranch={defaultBranch}
              path={normalizedPath}
            />
          </div>

          <div className="flex w-full items-center gap-2 sm:w-auto">
            <div className="relative min-w-0 flex-1 sm:w-44 sm:flex-none">
              <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-foreground-subtle" />
              <input
                type="text"
                value={fileFilter}
                onChange={(e) => setFileFilter(e.target.value)}
                placeholder="Filter..."
                aria-label="Filter directory entries"
                className="h-7 w-full rounded-md border border-border-default bg-background-default pl-7 pr-6 text-xs text-foreground-default placeholder:text-foreground-placeholder focus:border-border-focus focus:outline-none"
              />
              {fileFilter ? (
                <button
                  type="button"
                  onClick={() => setFileFilter("")}
                  aria-label="Clear filter"
                  className="absolute right-1.5 top-1/2 -translate-y-1/2 rounded p-0.5 text-foreground-subtle hover:text-foreground-default cursor-pointer"
                >
                  <X className="size-3" />
                </button>
              ) : null}
            </div>

            <Link
              to="/$owner/$repo/commits/$"
              params={{
                owner,
                repo: repoName,
                _splat: encodeRefSplat(activeRef, normalizedPath || undefined),
              }}
              className={buttonVariants({ variant: "default", size: "sm" })}
            >
              <History className="size-3.5" />
              <span>History</span>
            </Link>
          </div>
        </div>

        {/* File Tree */}
        <FileTreeTable
          owner={owner}
          repo={repoName}
          activeRef={activeRef}
          entries={tree.entries}
          filter={fileFilter}
          parentPath={parentPath}
        />
      </div>

      {/* Directory README */}
      {tree.readme ? (
        <ReadmeCard
          owner={owner}
          repo={repoName}
          activeRef={activeRef}
          readme={tree.readme}
          className="mt-4"
        />
      ) : null}
    </div>
  );
}
