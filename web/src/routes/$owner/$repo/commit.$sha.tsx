import { useEffect, useId, useMemo, useRef, useState } from "react";
import { createFileRoute, Link } from "@tanstack/react-router";
import {
  Check,
  ChevronDown,
  ChevronUp,
  Code2,
  Copy,
  GitCommitHorizontal,
} from "lucide-react";
import { DiffLoadCard, DiffViewer } from "~/components/code";
import { encodeRefSplat } from "~/components/repo";
import { Avatar, buttonVariants, RelativeTime } from "~/components/ui";
import { api } from "~/lib/api";
import { getTruncatedDiffMessage, TOO_MANY_FILES_LABEL } from "~/lib/diffs";
import { getRepoCommitDetailFn } from "~/lib/repo-server";
import { useTheme } from "~/lib/theme";
import { useFullDiff } from "~/lib/use-full-diff";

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
  // Fetch by the resolved SHA: the URL may name a ref that has since moved.
  const fullDiff = useFullDiff(detail, true, (signal) =>
    api.git.commit(owner, repoName, detail!.commit.sha, undefined, { signal }),
  );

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
  const commitBody = commit.body?.trim() ?? "";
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
              {commitBody ? (
                <CommitBody key={commit.sha} body={commitBody} />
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
      {fullDiff.loading || fullDiff.error ? (
        <DiffLoadCard error={fullDiff.error} onRetry={fullDiff.retry} />
      ) : (
        <DiffViewer
          patch={fullDiff.diff?.patch ?? ""}
          theme={themeMode}
          prerenderedByFile={prerenderedByFile}
          showFileTree
          emptyMessage={
            getTruncatedDiffMessage(fullDiff.diff) ??
            "No file changes in this commit."
          }
        />
      )}
    </div>
  );
}

const MAX_COLLAPSED_LINES = 8;

function hasMoreThanLines(text: string, maxLines: number): boolean {
  let lineBreaks = 0;
  for (let i = 0; i < text.length; i++) {
    const ch = text[i];
    if (ch === "\n") {
      lineBreaks += 1;
    } else if (ch === "\r") {
      lineBreaks += 1;
      if (text[i + 1] === "\n") {
        i += 1;
      }
    } else {
      continue;
    }
    if (lineBreaks >= maxLines) {
      return true;
    }
  }
  return false;
}

function CommitBody({ body }: { body: string }) {
  const bodyId = useId();
  const preRef = useRef<HTMLPreElement>(null);
  const [expanded, setExpanded] = useState(false);
  const [isOverflowing, setIsOverflowing] = useState(() =>
    hasMoreThanLines(body, MAX_COLLAPSED_LINES),
  );

  useEffect(() => {
    const el = preRef.current;
    if (!el) return;

    let cancelled = false;

    const measure = () => {
      if (cancelled) return;
      if (!expanded) {
        setIsOverflowing(el.scrollHeight > el.clientHeight + 2);
        return;
      }

      const lineHeight = Number.parseFloat(getComputedStyle(el).lineHeight);
      if (!Number.isFinite(lineHeight) || lineHeight <= 0) {
        setIsOverflowing(true);
        return;
      }
      setIsOverflowing(el.scrollHeight > lineHeight * MAX_COLLAPSED_LINES + 2);
    };

    measure();

    let observer: ResizeObserver | undefined;
    if (typeof ResizeObserver !== "undefined") {
      observer = new ResizeObserver(measure);
      observer.observe(el);
    }

    if (typeof document !== "undefined" && document.fonts?.ready) {
      void document.fonts.ready.then(measure, () => {});
    }

    return () => {
      cancelled = true;
      observer?.disconnect();
    };
  }, [body, expanded]);

  return (
    <div className="mt-2.5 overflow-hidden rounded-md border border-border-default bg-background-subtle">
      <div className="relative p-3">
        <pre
          id={bodyId}
          ref={preRef}
          className={`whitespace-pre-wrap break-words font-mono text-xs leading-5 text-foreground-muted${
            !expanded ? " max-h-40 overflow-hidden" : ""
          }`}
        >
          {body}
        </pre>
        {isOverflowing && !expanded ? (
          <div
            aria-hidden="true"
            className="pointer-events-none absolute inset-x-0 bottom-0 h-10 bg-linear-to-t from-background-subtle via-background-subtle/75 to-transparent"
          />
        ) : null}
      </div>
      {isOverflowing ? (
        <button
          type="button"
          aria-expanded={expanded}
          aria-controls={bodyId}
          onClick={() => setExpanded((prev) => !prev)}
          className="flex w-full items-center justify-center gap-1.5 border-t border-border-subtle bg-background-subtle px-3 py-1.5 text-xs font-medium text-foreground-muted transition-colors hover:bg-background-inset hover:text-foreground-default cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-border-focus/40"
        >
          {expanded ? (
            <>
              <ChevronUp className="size-3.5" aria-hidden="true" />
              <span>Show less</span>
            </>
          ) : (
            <>
              <ChevronDown className="size-3.5" aria-hidden="true" />
              <span>Show more</span>
            </>
          )}
        </button>
      ) : null}
    </div>
  );
}
