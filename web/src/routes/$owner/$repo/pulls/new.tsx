import { useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import { pageTitle } from "~/lib/instance";
import { createFileRoute, redirect, useRouter } from "@tanstack/react-router";
import {
  AlertCircle,
  AlertTriangle,
  ArrowLeft,
  ArrowRight,
  CheckCircle2,
  FileDiff,
  GitBranch,
  GitCommitHorizontal,
  GitFork,
  GitPullRequest,
  Loader2,
} from "lucide-react";
import { DiffViewer } from "~/components/code";
import {
  AppLink,
  loadNewPullDataFn,
  MetadataSidebar,
} from "~/components/issues-prs";
import { MarkdownEditor } from "~/components/markdown";
import { useRepo } from "~/components/repo";
import {
  Badge,
  Button,
  buttonVariants,
  Input,
  RelativeTime,
} from "~/components/ui";
import { api } from "~/lib/api";
import { ApiError } from "~/lib/api/client";
import { DiffWorkerProvider } from "~/lib/diffs";
import { useTheme } from "~/lib/theme";
import type { CompareResponse } from "~/lib/types/api";
import { getTruncatedDiffMessage, TOO_MANY_FILES_LABEL } from "~/lib/diffs";
import type { BranchInfo } from "~/lib/types/git";
import type { Repo } from "~/lib/types/repo";
import type { User } from "~/lib/types/user";

interface NewPullSearch {
  base?: string;
  head?: string;
  head_repo?: string;
}

export const Route = createFileRoute("/$owner/$repo/pulls/new")({
  validateSearch: (search: Record<string, unknown>): NewPullSearch => ({
    base:
      typeof search.base === "string" && search.base ? search.base : undefined,
    head:
      typeof search.head === "string" && search.head ? search.head : undefined,
    head_repo:
      typeof search.head_repo === "string" && search.head_repo
        ? search.head_repo
        : undefined,
  }),
  beforeLoad: ({ context, params }) => {
    if (!context.currentUser) {
      throw redirect({
        to: "/login",
        search: {
          return_url: `/${params.owner}/${params.repo}/pulls/new`,
        },
      });
    }
  },
  loader: async ({ params }) => {
    return loadNewPullDataFn({
      data: {
        owner: params.owner,
        repo: params.repo,
      },
    });
  },
  head: ({ params, matches }) => ({
    meta: [
      {
        title: pageTitle(
          matches,
          `New pull request · ${params.owner}/${params.repo}`,
        ),
      },
    ],
  }),
  component: NewPullPage,
});

function repoKey(r: { owner: { username: string }; name: string }): string {
  return `${r.owner.username}/${r.name}`;
}

function NewPullPage() {
  const { owner, repo } = Route.useParams();
  const search = Route.useSearch();
  const router = useRouter();
  const { mode: themeMode } = useTheme();
  const { currentUser = null } = Route.useRouteContext();
  const repoData = useRepo();
  const {
    branches: baseBranches,
    forks,
    labels: availableLabels,
    collaborators,
  } = Route.useLoaderData();

  const baseRepoKey = `${owner}/${repo}`;

  // Ordered head repository options: current repo + user's own fork(s) first + remaining forks
  const headRepoOptions = useMemo((): Repo[] => {
    if (!repoData) return [];
    const map = new Map<string, Repo>();
    map.set(repoKey(repoData), repoData);

    const sortedForks = [...forks].sort((a, b) => {
      const aMine = currentUser && a.owner.id === currentUser.id ? 0 : 1;
      const bMine = currentUser && b.owner.id === currentUser.id ? 0 : 1;
      if (aMine !== bMine) return aMine - bMine;
      return repoKey(a).localeCompare(repoKey(b));
    });

    for (const fork of sortedForks) {
      map.set(repoKey(fork), fork);
    }

    return Array.from(map.values());
  }, [repoData, forks, currentUser]);

  const defaultBaseBranch = useMemo(() => {
    if (search.base && baseBranches.some((b) => b.name === search.base)) {
      return search.base;
    }
    if (
      repoData?.default_branch &&
      baseBranches.some((b) => b.name === repoData.default_branch)
    ) {
      return repoData.default_branch;
    }
    return baseBranches[0]?.name ?? repoData?.default_branch ?? "main";
  }, [search.base, baseBranches, repoData]);

  const initialHeadRepo = useMemo(() => {
    if (
      search.head_repo &&
      headRepoOptions.some((r) => repoKey(r) === search.head_repo)
    ) {
      return search.head_repo;
    }
    return baseRepoKey;
  }, [search.head_repo, headRepoOptions, baseRepoKey]);

  const [baseBranch, setBaseBranch] = useState(defaultBaseBranch);
  const [headRepoKey, setHeadRepoKey] = useState(initialHeadRepo);
  const [headBranches, setHeadBranches] = useState<BranchInfo[]>(
    initialHeadRepo === baseRepoKey ? baseBranches : [],
  );
  const [loadingHeadBranches, setLoadingHeadBranches] = useState(false);

  const [headBranch, setHeadBranch] = useState(() => {
    if (search.head) return search.head;
    if (initialHeadRepo === baseRepoKey) {
      const alt = baseBranches.find((b) => b.name !== defaultBaseBranch);
      return alt?.name ?? defaultBaseBranch;
    }
    return "";
  });

  const [compare, setCompare] = useState<CompareResponse | null>(null);
  const [comparing, setComparing] = useState(false);
  const [compareError, setCompareError] = useState<string | null>(null);

  const [title, setTitle] = useState("");
  const titleTouchedRef = useRef(false);
  const [body, setBody] = useState("");
  const [selectedLabelIds, setSelectedLabelIds] = useState<number[]>([]);
  const [selectedAssignees, setSelectedAssignees] = useState<User[]>([]);
  const [previewTab, setPreviewTab] = useState<"diff" | "commits">("diff");
  const [submitting, setSubmitting] = useState(false);
  const [submitError, setSubmitError] = useState<string | null>(null);

  const isCrossFork = headRepoKey !== baseRepoKey;

  // Fetch head branches when headRepoKey changes
  useEffect(() => {
    if (!repoData) return;

    if (headRepoKey === baseRepoKey) {
      setHeadBranches(baseBranches);
      setHeadBranch((prev) => {
        if (prev && baseBranches.some((b) => b.name === prev)) return prev;
        const alt = baseBranches.find((b) => b.name !== baseBranch);
        return alt?.name ?? baseBranches[0]?.name ?? "";
      });
      return;
    }

    const [hOwner, hRepo] = headRepoKey.split("/");
    if (!hOwner || !hRepo) return;

    let cancelled = false;
    const controller = new AbortController();
    setLoadingHeadBranches(true);

    api.git
      .branches(hOwner, hRepo, { signal: controller.signal })
      .then((res) => {
        if (cancelled) return;
        const branches = res.branches ?? [];
        setHeadBranches(branches);
        setHeadBranch((prev) => {
          if (prev && branches.some((b) => b.name === prev)) return prev;
          const selectedRepo = headRepoOptions.find(
            (r) => repoKey(r) === headRepoKey,
          );
          const nonDefault = branches.find(
            (b) => b.name !== selectedRepo?.default_branch,
          );
          return nonDefault?.name ?? branches[0]?.name ?? "";
        });
      })
      .catch(() => {
        if (!cancelled) {
          setHeadBranches([]);
          setHeadBranch("");
        }
      })
      .finally(() => {
        if (!cancelled) {
          setLoadingHeadBranches(false);
        }
      });

    return () => {
      cancelled = true;
      controller.abort();
    };
  }, [
    headRepoKey,
    baseRepoKey,
    baseBranches,
    repoData,
    headRepoOptions,
    baseBranch,
  ]);

  // Run live compare whenever baseBranch, headBranch, or headRepoKey changes
  const isSameBranch = !isCrossFork && baseBranch === headBranch;

  useEffect(() => {
    if (!repoData || !baseBranch || !headBranch || isSameBranch) {
      setCompare(null);
      setCompareError(null);
      setComparing(false);
      return;
    }

    let cancelled = false;
    const controller = new AbortController();
    setComparing(true);
    setCompareError(null);

    api.git
      .compare(
        owner,
        repo,
        {
          base: baseBranch,
          head: headBranch,
          head_repo: isCrossFork ? headRepoKey : undefined,
        },
        { signal: controller.signal },
      )
      .then((res) => {
        if (cancelled) return;
        setCompare({
          ...res,
          commits: res.commits ?? [],
          files: res.files ?? [],
        });
        if (!titleTouchedRef.current) {
          if (res.commits && res.commits.length === 1) {
            setTitle(res.commits[0].subject);
          } else if (headBranch) {
            setTitle(headBranch.replace(/[-_/]+/g, " "));
          }
        }
      })
      .catch((err) => {
        if (cancelled) return;
        if (err instanceof DOMException && err.name === "AbortError") return;
        setCompare(null);
        setCompareError(
          err instanceof ApiError
            ? err.message
            : err instanceof Error
              ? err.message
              : "Failed to compare branches",
        );
      })
      .finally(() => {
        if (!cancelled) {
          setComparing(false);
        }
      });

    return () => {
      cancelled = true;
      controller.abort();
    };
  }, [
    owner,
    repo,
    repoData,
    baseBranch,
    headBranch,
    headRepoKey,
    isCrossFork,
    isSameBranch,
  ]);

  const selectedLabels = useMemo(
    () => availableLabels.filter((l) => selectedLabelIds.includes(l.id)),
    [availableLabels, selectedLabelIds],
  );

  const diffTotals = useMemo(() => {
    if (!compare?.files) return { additions: 0, deletions: 0 };
    return compare.files.reduce(
      (acc, f) => ({
        additions: acc.additions + f.additions,
        deletions: acc.deletions + f.deletions,
      }),
      { additions: 0, deletions: 0 },
    );
  }, [compare]);

  const submitPullRequest = async () => {
    if (submitting) return;
    if (!baseBranch || !headBranch || isSameBranch) {
      setSubmitError("Select two different branches to create a pull request.");
      return;
    }
    const trimmedTitle = title.trim();
    if (!trimmedTitle) {
      setSubmitError("Please enter a pull request title.");
      return;
    }

    setSubmitting(true);
    setSubmitError(null);
    try {
      const assigneeIds = selectedAssignees.map((u) => u.id);
      const res = await api.pulls.create(owner, repo, {
        title: trimmedTitle,
        body: body.trim() ? body : undefined,
        base_branch: baseBranch,
        head_branch: headBranch,
        head_repo: isCrossFork ? headRepoKey : undefined,
        label_ids: selectedLabelIds.length > 0 ? selectedLabelIds : undefined,
        assignee_ids: assigneeIds.length > 0 ? assigneeIds : undefined,
      });
      router.history.push(`/${owner}/${repo}/pulls/${res.pull.number}`);
    } catch (err) {
      setSubmitError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : "Failed to create pull request",
      );
      setSubmitting(false);
    }
  };

  const handleSubmit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    void submitPullRequest();
  };

  const selectClass =
    "h-8 rounded-md border border-border-default bg-background-default px-2.5 font-mono text-xs text-foreground-default transition-colors focus:border-border-focus focus:outline-none focus:ring-2 focus:ring-border-focus/25 disabled:opacity-55";

  return (
    <div className="space-y-4">
      {/* Main Form Card */}
      <div className="tngl-card p-4 sm:p-5">
        <div className="mb-4 flex flex-wrap items-center justify-between gap-2 border-b border-border-default pb-3">
          <div className="flex items-center gap-2">
            <GitPullRequest className="size-4 text-foreground-success" />
            <h1 className="text-base font-semibold text-foreground-default">
              Compare &amp; open pull request
            </h1>
          </div>
          <AppLink
            href={`/${owner}/${repo}/pulls`}
            className="inline-flex items-center gap-1 text-xs font-medium text-foreground-muted hover:text-foreground-default"
          >
            <ArrowLeft className="size-3.5" />
            Back to pull requests
          </AppLink>
        </div>

        {/* Branch & Fork Comparison Bar */}
        <div className="mb-5 rounded-md border border-border-default bg-background-subtle p-3">
          <div className="flex flex-wrap items-end gap-2.5">
            {/* Base branch */}
            <div className="min-w-40 flex-1 sm:flex-none">
              <label
                htmlFor="pr-base-branch"
                className="mb-1 flex items-center gap-1 text-[11px] font-semibold uppercase tracking-wide text-foreground-target-branch"
              >
                <GitBranch className="size-3" />
                Base ({owner}/{repo})
              </label>
              <select
                id="pr-base-branch"
                value={baseBranch}
                onChange={(e) => setBaseBranch(e.target.value)}
                disabled={baseBranches.length === 0 || submitting}
                className={`${selectClass} w-full`}
              >
                {baseBranches.length === 0 ? (
                  <option value="">No branches</option>
                ) : (
                  baseBranches.map((b) => (
                    <option key={b.name} value={b.name}>
                      {b.name}
                    </option>
                  ))
                )}
              </select>
            </div>

            <div className="hidden pb-2 text-foreground-subtle sm:flex">
              <ArrowLeft className="size-4" />
            </div>

            {/* Head repository (supports same-repo + cross-fork PRs) */}
            <div className="min-w-44 flex-1 sm:flex-none">
              <label
                htmlFor="pr-head-repo"
                className="mb-1 flex items-center gap-1 text-[11px] font-semibold uppercase tracking-wide text-foreground-pull-branch"
              >
                <GitFork className="size-3" />
                Head repository
              </label>
              <select
                id="pr-head-repo"
                value={headRepoKey}
                onChange={(e) => setHeadRepoKey(e.target.value)}
                disabled={submitting}
                className={`${selectClass} w-full`}
              >
                {headRepoOptions.map((r) => {
                  const key = repoKey(r);
                  const isMine =
                    currentUser &&
                    r.owner.id === currentUser.id &&
                    key !== baseRepoKey;
                  return (
                    <option key={r.id} value={key}>
                      {key}
                      {isMine ? " (your fork)" : ""}
                    </option>
                  );
                })}
              </select>
            </div>

            {/* Head branch */}
            <div className="min-w-40 flex-1 sm:flex-none">
              <label
                htmlFor="pr-head-branch"
                className="mb-1 flex items-center gap-1 text-[11px] font-semibold uppercase tracking-wide text-foreground-pull-branch"
              >
                <GitBranch className="size-3" />
                Compare branch
              </label>
              <select
                id="pr-head-branch"
                value={headBranch}
                onChange={(e) => setHeadBranch(e.target.value)}
                disabled={
                  loadingHeadBranches || headBranches.length === 0 || submitting
                }
                className={`${selectClass} w-full`}
              >
                {loadingHeadBranches ? (
                  <option value="">Loading branches…</option>
                ) : headBranches.length === 0 ? (
                  <option value="">No branches</option>
                ) : (
                  headBranches.map((b) => (
                    <option key={b.name} value={b.name}>
                      {b.name}
                    </option>
                  ))
                )}
              </select>
            </div>

            {/* Live mergeability / compare status pill */}
            <div className="flex items-center gap-2 pb-1 sm:ml-auto">
              {comparing ? (
                <span className="inline-flex items-center gap-1.5 text-xs text-foreground-muted">
                  <Loader2 className="size-3.5 animate-spin" />
                  Comparing…
                </span>
              ) : isSameBranch ? (
                <span className="text-xs text-foreground-subtle">
                  Choose a different branch to compare
                </span>
              ) : compare ? (
                compare.commits.length === 0 ? (
                  <Badge variant="default">No commits ahead</Badge>
                ) : compare.mergeable ? (
                  <Badge variant="open">
                    <CheckCircle2 className="size-3" />
                    Able to merge
                  </Badge>
                ) : (
                  <Badge variant="danger">
                    <AlertTriangle className="size-3" />
                    {compare.conflict_files.length === 0
                      ? "Can't be merged here"
                      : "Merge conflicts"}
                  </Badge>
                )
              ) : null}
            </div>
          </div>

          {compareError ? (
            <div className="mt-2.5 flex items-center gap-1.5 text-xs text-foreground-danger">
              <AlertCircle className="size-3.5 shrink-0" />
              <span>{compareError}</span>
            </div>
          ) : null}

          {compare && compare.commits.length > 0 ? (
            <div className="mt-2.5 flex flex-wrap items-center gap-3 border-t border-border-subtle pt-2.5 text-xs text-foreground-muted">
              <span className="inline-flex items-center gap-1">
                <GitCommitHorizontal className="size-3.5 text-foreground-subtle" />
                <strong className="font-mono text-foreground-default">
                  {compare.commits.length}
                </strong>{" "}
                {compare.commits.length === 1 ? "commit" : "commits"}
              </span>
              {compare.files_truncated ? (
                <span className="inline-flex items-center gap-1">
                  <FileDiff className="size-3.5 text-foreground-subtle" />
                  {TOO_MANY_FILES_LABEL}
                </span>
              ) : (
                <>
                  <span className="inline-flex items-center gap-1">
                    <FileDiff className="size-3.5 text-foreground-subtle" />
                    <strong className="font-mono text-foreground-default">
                      {compare.files.length}
                    </strong>{" "}
                    {compare.files.length === 1 ? "file" : "files"} changed
                  </span>
                  <span className="font-mono">
                    <span className="text-foreground-success">
                      +{diffTotals.additions}
                    </span>{" "}
                    <span className="text-foreground-danger">
                      -{diffTotals.deletions}
                    </span>
                  </span>
                </>
              )}
              <span className="inline-flex items-center gap-1 font-mono text-[11px] text-foreground-subtle sm:ml-auto">
                <span className="text-foreground-pull-branch">
                  {isCrossFork
                    ? `${headRepoKey.split("/")[0]}:${headBranch}`
                    : headBranch}
                </span>
                <ArrowRight className="size-3" />
                <span className="text-foreground-target-branch">
                  {baseBranch}
                </span>
              </span>
            </div>
          ) : null}
        </div>

        {/* PR Title, Body & Metadata Form */}
        <form
          onSubmit={handleSubmit}
          className="grid grid-cols-1 items-start gap-4 lg:grid-cols-[minmax(0,1fr)_16rem]"
        >
          <div className="space-y-3.5">
            <div>
              <label
                htmlFor="pr-title"
                className="mb-1.5 block text-xs font-semibold text-foreground-default"
              >
                Title
              </label>
              <Input
                id="pr-title"
                name="title"
                value={title}
                onChange={(e) => {
                  titleTouchedRef.current = true;
                  setTitle(e.target.value);
                }}
                placeholder="Summarize your changes"
                disabled={submitting}
                required
              />
            </div>

            <div>
              <label
                htmlFor="pr-body"
                className="mb-1.5 block text-xs font-semibold text-foreground-default"
              >
                Description
              </label>
              <MarkdownEditor
                id="pr-body"
                name="body"
                value={body}
                onChange={setBody}
                owner={owner}
                repo={repo}
                disabled={submitting}
                rows={7}
                minHeight="170px"
                placeholder="Explain the motivation and context for these changes... (Markdown supported)"
                onSubmitShortcut={() => void submitPullRequest()}
              />
            </div>

            {submitError ? (
              <div className="flex items-start gap-2 rounded-md border border-foreground-danger/30 bg-background-danger-subtle px-3 py-2 text-xs text-foreground-danger">
                <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
                <span>{submitError}</span>
              </div>
            ) : null}

            <div className="flex items-center justify-end gap-2 pt-1">
              <AppLink
                href={`/${owner}/${repo}/pulls`}
                className={buttonVariants({ variant: "default", size: "md" })}
              >
                Cancel
              </AppLink>
              <Button
                type="submit"
                variant="primary"
                size="md"
                disabled={
                  submitting ||
                  !title.trim() ||
                  !baseBranch ||
                  !headBranch ||
                  isSameBranch
                }
              >
                {submitting ? (
                  <>
                    <Loader2 className="size-3.5 animate-spin" />
                    <span>Creating…</span>
                  </>
                ) : (
                  "Create Pull Request"
                )}
              </Button>
            </div>
          </div>

          <MetadataSidebar
            availableLabels={availableLabels}
            selectedLabels={selectedLabels}
            onChangeLabels={(ids) => setSelectedLabelIds(ids)}
            selectedAssignees={selectedAssignees}
            onChangeAssignees={(_ids, users) => setSelectedAssignees(users)}
            repoOwner={repoData.owner}
            collaborators={collaborators}
            participants={currentUser ? [currentUser] : []}
            currentUser={currentUser}
            viewerCanWrite={repoData.viewer_can_write}
            canEdit={Boolean(currentUser)}
          />
        </form>
      </div>

      {/* Live Compare Preview: Commits & DiffViewer */}
      {compare &&
      (compare.commits.length > 0 ||
        compare.patch ||
        compare.patch_truncated) ? (
        <div className="space-y-3">
          <div className="flex items-center gap-1 border-b border-border-default pb-2">
            <button
              type="button"
              onClick={() => setPreviewTab("diff")}
              className={[
                "inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium transition-colors cursor-pointer",
                previewTab === "diff"
                  ? "bg-background-default text-foreground-default ring-1 ring-border-default"
                  : "text-foreground-muted hover:text-foreground-default",
              ].join(" ")}
            >
              <FileDiff className="size-3.5" />
              <span>Files changed</span>
              {compare.files_truncated ? null : (
                <span className="font-mono text-[11px] text-foreground-subtle">
                  {compare.files.length}
                </span>
              )}
            </button>
            <button
              type="button"
              onClick={() => setPreviewTab("commits")}
              className={[
                "inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium transition-colors cursor-pointer",
                previewTab === "commits"
                  ? "bg-background-default text-foreground-default ring-1 ring-border-default"
                  : "text-foreground-muted hover:text-foreground-default",
              ].join(" ")}
            >
              <GitCommitHorizontal className="size-3.5" />
              <span>Commits</span>
              <span className="font-mono text-[11px] text-foreground-subtle">
                {compare.commits.length}
              </span>
            </button>
          </div>

          {previewTab === "commits" ? (
            <div className="tngl-card divide-y divide-border-subtle overflow-hidden">
              {compare.commits.map((commit) => (
                <div
                  key={commit.sha}
                  className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5"
                >
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-[13px] font-medium text-foreground-default">
                      {commit.subject}
                    </div>
                    <div className="mt-0.5 text-xs text-foreground-muted">
                      <span>
                        {commit.author_username || commit.author_name}
                      </span>{" "}
                      <span className="text-foreground-subtle">
                        committed <RelativeTime date={commit.authored_at} />
                      </span>
                    </div>
                  </div>
                  <span className="rounded border border-border-default bg-background-subtle px-2 py-0.5 font-mono text-xs text-foreground-muted">
                    {commit.short_sha || commit.sha.slice(0, 7)}
                  </span>
                </div>
              ))}
            </div>
          ) : (
            <DiffWorkerProvider>
              <DiffViewer
                patch={compare.patch}
                theme={themeMode}
                showFileTree={compare.files.length > 1}
                emptyMessage={
                  getTruncatedDiffMessage(compare) ??
                  "No textual diff between the selected branches."
                }
              />
            </DiffWorkerProvider>
          )}
        </div>
      ) : null}
    </div>
  );
}
