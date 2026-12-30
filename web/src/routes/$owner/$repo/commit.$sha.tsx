import { useMemo, useState } from "react";
import { createFileRoute, Link } from "@tanstack/react-router";
import { Check, Code2, Copy, GitCommitHorizontal } from "lucide-react";
import { DiffViewer } from "~/components/code";
import { encodeRefSplat } from "~/components/repo";
import { Avatar, buttonVariants, RelativeTime } from "~/components/ui";
import { getTruncatedDiffMessage, TOO_MANY_FILES_LABEL } from "~/lib/diffs";
import { getRepoCommitDetailFn } from "~/lib/repo-server";
import { useTheme } from "~/lib/theme";

export const Route = createFileRoute("/$owner/$repo/commit/$sha")({
  loader: async ({ params }) => {
    return getRepoCommitDetailFn({
      data: {
        owner: params.owner,
        repo: params.repo,
        sha: params.sha,
      },
    });
  },
  component: RepoCommitDetailPage,
});

function RepoCommitDetailPage() {
  const { owner, repo: repoName, sha } = Route.useParams();
  const { detail, prerenderedByFile, notFound, error } = Route.useLoaderData();
  const { mode: themeMode } = useTheme();
  const [copiedSha, setCopiedSha] = useState(false);

  const stats = useMemo(() => {
    if (!detail) return { files: 0, additions: 0, deletions: 0 };
    let additions = 0;
    let deletions = 0;
    for (const file of detail.files ?? []) {
      additions += file.additions;
      deletions += file.deletions;
    }
    return {
      files: detail.files?.length ?? 0,
      additions,
      deletions,
    };
  }, [detail]);

  if (notFound || !detail) {
    return (
      <div className="tngl-card p-8 text-center">
        <h2 className="text-sm font-semibold text-foreground-default">
          Commit not found
        </h2>
        <p className="mt-1 text-xs text-foreground-muted">
          {error || `Could not find commit ${sha}.`}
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

  const { commit } = detail;
  const parents = commit.parents ?? [];

  const handleCopySha = async () => {
    try {
      await navigator.clipboard.writeText(commit.sha);
      setCopiedSha(true);
      window.setTimeout(() => setCopiedSha(false), 1600);
    } catch {
      // Clipboard unavailable
    }
  };

  return (
    <div className="space-y-4">
      {/* Commit Header Card */}
      <section className="tngl-card overflow-hidden">
        <div className="border-b border-border-default p-4 sm:p-5">
          <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
            <div className="min-w-0 flex-1">
              <h1 className="text-base font-semibold leading-snug text-foreground-default">
                {commit.subject}
              </h1>
              {commit.body && commit.body.trim() ? (
                <pre className="mt-2.5 whitespace-pre-wrap rounded-md border border-border-default bg-background-subtle p-3 font-mono text-xs leading-relaxed text-foreground-muted">
                  {commit.body.trim()}
                </pre>
              ) : null}
            </div>

            <Link
              to="/$owner/$repo/tree/$"
              params={{
                owner,
                repo: repoName,
                _splat: encodeRefSplat(commit.sha),
              }}
              className={buttonVariants({
                variant: "default",
                size: "sm",
                className: "shrink-0 self-start",
              })}
            >
              <Code2 className="size-3.5" />
              <span>Browse files</span>
            </Link>
          </div>
        </div>

        {/* Commit Metadata Footer */}
        <div className="flex flex-wrap items-center justify-between gap-3 bg-background-subtle px-4 py-2.5 text-xs sm:px-5">
          <div className="flex flex-wrap items-center gap-2 text-foreground-muted">
            <Avatar
              username={commit.author_username || commit.author_name}
              name={commit.author_name}
              size="sm"
            />
            {commit.author_username ? (
              <Link
                to="/$owner"
                params={{ owner: commit.author_username }}
                className="font-semibold text-foreground-default hover:underline"
              >
                {commit.author_username}
              </Link>
            ) : (
              <span className="font-semibold text-foreground-default">
                {commit.author_name}
              </span>
            )}
            <span className="text-foreground-subtle">committed</span>
            <RelativeTime date={commit.authored_at} />

            <span className="text-border-strong">·</span>
            {detail.files_truncated ? (
              <span className="text-foreground-default">
                {TOO_MANY_FILES_LABEL}
              </span>
            ) : (
              <>
                <span className="tabular-nums text-foreground-default">
                  {stats.files} {stats.files === 1 ? "file" : "files"} changed
                </span>
                <span className="font-mono font-medium text-foreground-success tabular-nums">
                  +{stats.additions}
                </span>
                <span className="font-mono font-medium text-foreground-danger tabular-nums">
                  -{stats.deletions}
                </span>
              </>
            )}
          </div>

          <div className="flex flex-wrap items-center gap-3 text-foreground-subtle">
            {parents.length > 0 ? (
              <div className="flex items-center gap-1.5">
                <span>{parents.length === 1 ? "parent" : "parents"}</span>
                {parents.map((parentSha) => (
                  <Link
                    key={parentSha}
                    to="/$owner/$repo/commit/$sha"
                    params={{ owner, repo: repoName, sha: parentSha }}
                    className="rounded border border-border-default bg-background-default px-1.5 py-0.5 font-mono text-[11px] text-foreground-muted hover:border-border-strong hover:text-foreground-default"
                  >
                    {parentSha.slice(0, 7)}
                  </Link>
                ))}
              </div>
            ) : null}

            <div className="inline-flex items-center gap-1">
              <GitCommitHorizontal className="size-3.5" />
              <code className="font-mono text-[11px] text-foreground-default">
                {commit.sha.slice(0, 12)}
              </code>
              <button
                type="button"
                onClick={() => void handleCopySha()}
                title={`Copy full commit SHA (${commit.sha})`}
                className="rounded p-1 text-foreground-muted transition-colors hover:bg-background-inset hover:text-foreground-default cursor-pointer"
              >
                {copiedSha ? (
                  <Check className="size-3.5 text-foreground-success" />
                ) : (
                  <Copy className="size-3.5" />
                )}
              </button>
            </div>
          </div>
        </div>
      </section>

      {/* Diff Viewer */}
      <DiffViewer
        patch={detail.patch}
        theme={themeMode}
        prerenderedByFile={prerenderedByFile}
        showFileTree
        emptyMessage={
          getTruncatedDiffMessage(detail) ?? "No file changes in this commit."
        }
      />
    </div>
  );
}
