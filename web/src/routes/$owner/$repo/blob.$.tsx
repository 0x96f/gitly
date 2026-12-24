import { useState } from "react";
import { createFileRoute, Link, useNavigate } from "@tanstack/react-router";
import {
  Check,
  Code2,
  Copy,
  Download,
  Eye,
  FileCode2,
  FileWarning,
  History,
} from "lucide-react";
import { CodeFileViewer } from "~/components/code";
import { MarkdownView } from "~/components/markdown";
import {
  encodeRefSplat,
  formatBytes,
  isMarkdownPath,
  PathBreadcrumb,
  RefSelector,
  useRepo,
} from "~/components/repo";
import { Avatar, buttonVariants, RelativeTime } from "~/components/ui";
import { api } from "~/lib/api";
import { getRepoBlobFn } from "~/lib/repo-server";
import { useTheme } from "~/lib/theme";

interface BlobSearch {
  ref?: string;
}

export const Route = createFileRoute("/$owner/$repo/blob/$")({
  validateSearch: (search: Record<string, unknown>): BlobSearch => ({
    ref:
      typeof search.ref === "string" && search.ref.trim().length > 0
        ? search.ref.trim()
        : undefined,
  }),
  loaderDeps: ({ search }) => ({ ref: search.ref }),
  loader: async ({ params, deps }) => {
    return getRepoBlobFn({
      data: {
        owner: params.owner,
        repo: params.repo,
        splat: params._splat,
        ref: deps.ref,
      },
    });
  },
  component: RepoBlobPage,
});

function RepoBlobPage() {
  const repo = useRepo();
  const { owner, repo: repoName } = Route.useParams();
  const {
    blob,
    prerenderedHTML,
    branches,
    tags,
    resolvedRef,
    resolvedPath,
    notFound,
    error,
  } = Route.useLoaderData();
  const navigate = useNavigate();
  const { resolved: resolvedTheme } = useTheme();

  const isMarkdown = blob
    ? !blob.is_binary && isMarkdownPath(blob.path || blob.name)
    : false;
  const [viewMode, setViewMode] = useState<"preview" | "code">("preview");
  const [copied, setCopied] = useState(false);

  const defaultBranch = repo.default_branch || "main";
  const activeRef = resolvedRef || defaultBranch;

  const handleSelectRef = (nextRef: string) => {
    void navigate({
      to: "/$owner/$repo/blob/$",
      params: {
        owner,
        repo: repoName,
        _splat: encodeRefSplat(nextRef, resolvedPath),
      },
    });
  };

  if (notFound || !blob) {
    return (
      <div className="tngl-card p-8 text-center">
        <h2 className="text-sm font-semibold text-foreground-default">
          File not found
        </h2>
        <p className="mt-1 text-xs text-foreground-muted">
          {error ||
            `The file "${resolvedPath}" does not exist at ${activeRef}.`}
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

  const rawUrl = api.git.rawUrl(owner, repoName, {
    ref: activeRef,
    path: blob.path || resolvedPath,
  });

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(blob.content);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1600);
    } catch {
      // Clipboard unavailable
    }
  };

  const showMarkdownPreview = isMarkdown && viewMode === "preview";

  return (
    <div className="tngl-card overflow-hidden">
      {/* Top Breadcrumb & Ref Switcher */}
      <div className="flex flex-wrap items-center justify-between gap-2.5 border-b border-border-default bg-background-subtle px-3.5 py-2.5">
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
            path={blob.path || resolvedPath}
            isFile
          />
        </div>
      </div>

      {/* Last Commit Banner */}
      {blob.last_commit ? (
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border-default bg-background-default px-3.5 py-2 text-xs">
          <div className="flex min-w-0 flex-1 items-center gap-2">
            <Avatar
              username={
                blob.last_commit.author_username || blob.last_commit.author_name
              }
              name={blob.last_commit.author_name}
              size="sm"
            />
            <span className="shrink-0 font-medium text-foreground-default">
              {blob.last_commit.author_username || blob.last_commit.author_name}
            </span>
            <Link
              to="/$owner/$repo/commit/$sha"
              params={{ owner, repo: repoName, sha: blob.last_commit.sha }}
              className="truncate text-foreground-muted hover:text-foreground-default hover:underline"
              title={blob.last_commit.subject}
            >
              {blob.last_commit.subject}
            </Link>
          </div>

          <div className="flex shrink-0 items-center gap-2 text-foreground-subtle">
            <Link
              to="/$owner/$repo/commit/$sha"
              params={{ owner, repo: repoName, sha: blob.last_commit.sha }}
              className="rounded border border-border-default bg-background-subtle px-1.5 py-0.5 font-mono text-[11px] text-foreground-muted hover:border-border-strong hover:text-foreground-default"
            >
              {blob.last_commit.short_sha}
            </Link>
            <RelativeTime date={blob.last_commit.authored_at} />
          </div>
        </div>
      ) : null}

      {/* File Metadata & Segmented Action Bar */}
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border-default bg-background-subtle px-3.5 py-2">
        <div className="flex flex-wrap items-center gap-2 text-xs text-foreground-muted">
          <FileCode2 className="size-3.5 text-foreground-subtle" />
          <span className="tabular-nums">{formatBytes(blob.size)}</span>
          {!blob.is_binary ? (
            <>
              <span className="text-border-strong">·</span>
              <span className="tabular-nums">
                {blob.lines} {blob.lines === 1 ? "line" : "lines"}
              </span>
            </>
          ) : null}
          <span className="text-border-strong">·</span>
          <span>
            at{" "}
            <code className="font-mono text-[11px] text-foreground-default">
              {activeRef}
            </code>
          </span>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {/* Markdown Preview / Code Segmented Toggle */}
          {isMarkdown ? (
            <div className="inline-flex overflow-hidden rounded-md border border-border-default bg-background-default text-xs font-medium">
              <button
                type="button"
                onClick={() => setViewMode("preview")}
                className={[
                  "inline-flex h-7 items-center gap-1.5 px-2.5 transition-colors cursor-pointer",
                  viewMode === "preview"
                    ? "bg-background-inset text-foreground-default"
                    : "text-foreground-muted hover:bg-background-subtle hover:text-foreground-default",
                ].join(" ")}
              >
                <Eye className="size-3.5" />
                <span>Preview</span>
              </button>
              <button
                type="button"
                onClick={() => setViewMode("code")}
                className={[
                  "inline-flex h-7 items-center gap-1.5 border-l border-border-default px-2.5 transition-colors cursor-pointer",
                  viewMode === "code"
                    ? "bg-background-inset text-foreground-default"
                    : "text-foreground-muted hover:bg-background-subtle hover:text-foreground-default",
                ].join(" ")}
              >
                <Code2 className="size-3.5" />
                <span>Code</span>
              </button>
            </div>
          ) : null}

          {/* Raw | Copy | History Segmented Group */}
          <div className="inline-flex overflow-hidden rounded-md border border-border-default bg-background-default text-xs font-medium">
            <a
              href={rawUrl}
              target="_blank"
              rel="noopener noreferrer"
              className="inline-flex h-7 items-center px-2.5 text-foreground-muted transition-colors hover:bg-background-subtle hover:text-foreground-default"
            >
              Raw
            </a>

            {!blob.is_binary ? (
              <button
                type="button"
                onClick={() => void handleCopy()}
                className="inline-flex h-7 items-center gap-1 border-l border-border-default px-2.5 text-foreground-muted transition-colors hover:bg-background-subtle hover:text-foreground-default cursor-pointer"
              >
                {copied ? (
                  <>
                    <Check className="size-3.5 text-foreground-success" />
                    <span className="text-foreground-success">Copied</span>
                  </>
                ) : (
                  <>
                    <Copy className="size-3.5" />
                    <span>Copy</span>
                  </>
                )}
              </button>
            ) : null}

            <Link
              to="/$owner/$repo/commits/$"
              params={{
                owner,
                repo: repoName,
                _splat: encodeRefSplat(activeRef, blob.path || resolvedPath),
              }}
              className="inline-flex h-7 items-center gap-1 border-l border-border-default px-2.5 text-foreground-muted transition-colors hover:bg-background-subtle hover:text-foreground-default"
            >
              <History className="size-3.5" />
              <span>History</span>
            </Link>
          </div>
        </div>
      </div>

      {/* File Content */}
      {blob.is_binary ? (
        <div className="px-6 py-12 text-center">
          <div className="mx-auto flex size-10 items-center justify-center rounded-full border border-border-default bg-background-subtle text-foreground-muted">
            <FileWarning className="size-5" />
          </div>
          <p className="mt-3 text-sm font-medium text-foreground-default">
            Binary file ({formatBytes(blob.size)})
          </p>
          <p className="mt-1 text-xs text-foreground-muted">
            Preview is not available for binary files.
          </p>
          <div className="mt-4">
            <a
              href={rawUrl}
              download={blob.name}
              className={buttonVariants({ variant: "default", size: "sm" })}
            >
              <Download className="size-3.5" />
              <span>Download raw file</span>
            </a>
          </div>
        </div>
      ) : showMarkdownPreview ? (
        <div className="bg-background-default p-5 sm:p-6">
          <MarkdownView
            content={blob.content}
            repoContext={{
              owner,
              repo: repoName,
              ref: activeRef,
              filePath: blob.path || resolvedPath,
            }}
          />
        </div>
      ) : (
        <CodeFileViewer
          name={blob.path || blob.name}
          contents={blob.content}
          theme={resolvedTheme}
          prerenderedHTML={prerenderedHTML}
          disableHeader
          className="rounded-none border-0"
        />
      )}
    </div>
  );
}
