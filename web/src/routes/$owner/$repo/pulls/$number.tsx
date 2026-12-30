import { useEffect, useMemo, useState } from "react";
import { pageTitle } from "~/lib/instance";
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import {
  AlertCircle,
  ArrowLeft,
  ArrowRight,
  Check,
  CheckCircle2,
  Copy,
  FileCode2,
  FileDiff,
  FileWarning,
  GitCommitHorizontal,
  GitMerge,
  GitPullRequest,
  GitPullRequestClosed,
  Loader2,
  MessageSquare,
  Pencil,
  RotateCcw,
} from "lucide-react";
import {
  DiffLoadCard,
  DiffViewer,
  type CreateInlineCommentInput,
} from "~/components/code";
import {
  AppLink,
  CommentCard,
  loadPullDetailFn,
  MetadataSidebar,
  NotFoundCard,
  PRMergeBox,
  PRReviewPopover,
} from "~/components/issues-prs";
import {
  MarkdownEditor,
  MarkdownView,
  MentionsProvider,
  useMentionedUsers,
} from "~/components/markdown";
import { useRepo } from "~/components/repo";
import {
  Avatar,
  Badge,
  Button,
  buttonVariants,
  Input,
  RelativeTime,
} from "~/components/ui";
import { api } from "~/lib/api";
import { ApiError } from "~/lib/api/client";
import {
  DiffWorkerProvider,
  getFileDiffAnchorId,
  getTruncatedDiffMessage,
  parseUnifiedPatch,
  TOO_MANY_FILES_LABEL,
} from "~/lib/diffs";
import { useTheme } from "~/lib/theme";
import { useFullDiff } from "~/lib/use-full-diff";
import type { PRComment, PRInlineComment, PRReview, PRReviewState, PullRequest } from "~/lib/types/pull";
import type { User } from "~/lib/types/user";

type PullTab = "conversation" | "commits" | "files";

interface PullDetailSearch {
  tab?: PullTab;
}

export const Route = createFileRoute("/$owner/$repo/pulls/$number")({
  validateSearch: (search: Record<string, unknown>): PullDetailSearch => {
    const raw = search.tab;
    if (raw === "commits" || raw === "files" || raw === "conversation") {
      return { tab: raw };
    }
    return { tab: undefined };
  },
  loader: async ({ params }) => {
    const num = Number.parseInt(params.number, 10);
    return loadPullDetailFn({
      data: {
        owner: params.owner,
        repo: params.repo,
        number: num,
      },
    });
  },
  head: ({ params, loaderData, matches }) => ({
    meta: [
      {
        title: loaderData?.detail?.pull
          ? pageTitle(
              matches,
              `${loaderData.detail.pull.title} · #${loaderData.detail.pull.number} · ${params.owner}/${params.repo}`,
            )
          : pageTitle(
              matches,
              `Pull Request #${params.number} · ${params.owner}/${params.repo}`,
            ),
      },
    ],
  }),
  component: PullDetailPage,
});

type TimelineItem =
  | { kind: "comment"; createdAt: string; id: string; comment: PRComment }
  | { kind: "review"; createdAt: string; id: string; review: PRReview };

function reviewStateMeta(state: PRReviewState) {
  switch (state) {
    case "approved":
      return {
        label: "Approved",
        variant: "open" as const,
        Icon: CheckCircle2,
      };
    case "changes_requested":
      return {
        label: "Changes requested",
        variant: "danger" as const,
        Icon: FileWarning,
      };
    default:
      return {
        label: "Reviewed",
        variant: "default" as const,
        Icon: MessageSquare,
      };
  }
}

function PullDetailPage() {
  const { owner, repo, number } = Route.useParams();
  const search = Route.useSearch();
  const navigate = useNavigate({ from: Route.fullPath });
  const { currentUser = null } = Route.useRouteContext();
  const repoData = useRepo();
  const loaderData = Route.useLoaderData();
  const { mode: themeMode } = useTheme();

  const {
    diff: loaderDiff,
    prerenderedByFile,
    labels: availableLabels,
    collaborators,
  } = loaderData;

  const activeTab: PullTab = search.tab ?? "conversation";

  // Use `diff` below, not `loaderDiff`, so two versions are never mixed.
  const fullDiff = useFullDiff(loaderDiff, activeTab === "files", (signal) =>
    api.pulls.diff(owner, repo, loaderData.detail!.pull.number, undefined, {
      signal,
    }),
  );
  const { diff } = fullDiff;

  const [pull, setPull] = useState<PullRequest | null>(
    loaderData.detail?.pull ?? null,
  );
  const [comments, setComments] = useState<PRComment[]>(
    loaderData.detail?.comments ?? [],
  );
  const [reviews, setReviews] = useState<PRReview[]>(
    loaderData.detail?.reviews ?? [],
  );
  const [mentionedUsers, addMentionedUsers] = useMentionedUsers(
    loaderData.detail?.mentioned_users,
  );
  const [inlineComments, setInlineComments] = useState<PRInlineComment[]>(
    loaderData.detail?.inline_comments ?? loaderDiff?.inline_comments ?? [],
  );
  const commits = loaderData.detail?.commits ?? [];
  // A file to scroll to once the Files tab shows the diff.
  const [pendingJump, setPendingJump] = useState<string | null>(null);

  useEffect(() => {
    setPull(loaderData.detail?.pull ?? null);
    setComments(loaderData.detail?.comments ?? []);
    setReviews(loaderData.detail?.reviews ?? []);
    setInlineComments(
      loaderData.detail?.inline_comments ??
        loaderData.diff?.inline_comments ??
        [],
    );
    setEditingTitle(false);
    setNewComment("");
    setCommentError(null);
    setActionError(null);
    setReviewNotice(null);
    setPendingJump(null);
  }, [loaderData.detail, loaderData.diff]);

  const [editingTitle, setEditingTitle] = useState(false);
  const [titleDraft, setTitleDraft] = useState("");
  const [savingTitle, setSavingTitle] = useState(false);
  const [togglingState, setTogglingState] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);

  const [newComment, setNewComment] = useState("");
  const [postingComment, setPostingComment] = useState(false);
  const [commentError, setCommentError] = useState<string | null>(null);
  const [reviewNotice, setReviewNotice] = useState<string | null>(null);
  const [copiedSha, setCopiedSha] = useState<string | null>(null);

  const reviewSummary = useMemo(() => {
    if (reviews.length === 0 && pull?.reviews_summary) {
      return pull.reviews_summary;
    }
    const latestByAuthor = new Map<number, PRReviewState>();
    for (const r of reviews) {
      if (r.state === "approved" || r.state === "changes_requested") {
        latestByAuthor.set(r.author.id, r.state);
      }
    }
    let approved = 0;
    let changes_requested = 0;
    for (const st of latestByAuthor.values()) {
      if (st === "approved") approved++;
      if (st === "changes_requested") changes_requested++;
    }
    return { approved, changes_requested };
  }, [reviews, pull?.reviews_summary]);

  const timeline = useMemo<TimelineItem[]>(() => {
    const items: TimelineItem[] = [
      ...comments.map((comment) => ({
        kind: "comment" as const,
        createdAt: comment.created_at,
        id: `comment-${comment.id}`,
        comment,
      })),
      ...reviews.map((review) => ({
        kind: "review" as const,
        createdAt: review.created_at,
        id: `review-${review.id}`,
        review,
      })),
    ];
    items.sort((a, b) => {
      const diffMs =
        new Date(a.createdAt).getTime() - new Date(b.createdAt).getTime();
      if (diffMs !== 0) return diffMs;
      return a.id.localeCompare(b.id);
    });
    return items;
  }, [comments, reviews]);

  const inlineByReviewId = useMemo(() => {
    const map = new Map<number, PRInlineComment[]>();
    for (const ic of inlineComments) {
      if (ic.review_id != null) {
        const list = map.get(ic.review_id) ?? [];
        list.push(ic);
        map.set(ic.review_id, list);
      }
    }
    return map;
  }, [inlineComments]);

  const diffFiles = diff?.files ?? [];
  const diffStats = useMemo(() => {
    let additions = 0;
    let deletions = 0;
    for (const f of diffFiles) {
      additions += f.additions;
      deletions += f.deletions;
    }
    return { additions, deletions };
  }, [diffFiles]);

  const unresolvedInlineCount = useMemo(
    () =>
      inlineComments.filter((c) => c.reply_to_id == null && !c.resolved).length,
    [inlineComments],
  );

  // Runs only when the tab changes, so it keeps a jump that was requested
  // while the switch to the Files tab is still on its way.
  useEffect(() => {
    if (activeTab !== "files") setPendingJump(null);
  }, [activeTab]);

  const diffShown =
    activeTab === "files" && !fullDiff.loading && !fullDiff.error;

  useEffect(() => {
    if (pendingJump === null || !diffShown) return;
    // Give the viewer time to lay out before scrolling.
    const timer = window.setTimeout(() => {
      // Take the path and index from the parsed patch, as DiffViewer does for
      // its anchors. A renamed file may be requested by its old path.
      const files = parseUnifiedPatch(diff?.patch ?? "");
      const idx = files.findIndex(
        (f) => f.name === pendingJump || f.prevName === pendingJump,
      );
      if (idx >= 0) {
        const path = files[idx].name || files[idx].prevName || "";
        const el = document.getElementById(getFileDiffAnchorId(path, idx));
        el?.scrollIntoView({ behavior: "smooth", block: "start" });
      }
      setPendingJump(null);
    }, 120);
    return () => window.clearTimeout(timer);
  }, [pendingJump, diffShown, diff]);

  if (!pull) {
    return (
      <NotFoundCard
        title={`Pull request #${number} not found`}
        description="This pull request does not exist or may have been removed."
        backHref={`/${owner}/${repo}/pulls`}
        backLabel="Back to pull requests"
      />
    );
  }

  const isAuthor = Boolean(currentUser && currentUser.id === pull.author.id);
  const canEditPull = Boolean(
    currentUser && (repoData.viewer_can_write || isAuthor),
  );
  const reviewerCandidates = (() => {
    const map = new Map<number, User>();
    map.set(repoData.owner.id, repoData.owner);
    for (const c of collaborators) {
      if (c.permission === "write") map.set(c.user.id, c.user);
    }
    if (repoData.allow_author_review) map.set(pull.author.id, pull.author);
    else map.delete(pull.author.id);
    return Array.from(map.values());
  })();
  // Only the owner and active write collaborators other than the PR author
  // can be requested. The author may still review when the repo allows it.
  const requestableReviewers = reviewerCandidates.filter(
    (u) => u.id !== pull.author.id && u.is_active !== false,
  );
  // On a public repo the author, commenters, and reviewers may be assigned
  // too. On a private repo only the owner and collaborators can be assigned.
  const assigneeParticipants = repoData.is_private
    ? []
    : [
        pull.author,
        ...comments.map((c) => c.author),
        ...reviews.map((r) => r.author),
        ...inlineComments.map((c) => c.author),
      ];
  const viewerIsEligibleReviewer = Boolean(
    currentUser && reviewerCandidates.some((u) => u.id === currentUser.id),
  );
  const isCrossFork =
    pull.head_repo_owner !== owner || pull.head_repo_name !== repo;
  const headLabel = isCrossFork
    ? `${pull.head_repo_owner}:${pull.head_branch}`
    : pull.head_branch;
  const mergeable = diff?.mergeable ?? pull.mergeable;
  // Stays undefined when the diff did not load.
  const conflictFiles = diff?.conflict_files;

  const setTab = (nextTab: PullTab) => {
    void navigate({
      search: {
        tab: nextTab === "conversation" ? undefined : nextTab,
      },
      replace: true,
    });
  };

  const jumpToFileDiff = (filePath: string) => {
    setPendingJump(filePath);
    setTab("files");
  };

  const handleStartEditTitle = () => {
    setTitleDraft(pull.title);
    setActionError(null);
    setEditingTitle(true);
  };

  const handleSaveTitle = async () => {
    const trimmed = titleDraft.trim();
    if (!trimmed || savingTitle) return;
    setSavingTitle(true);
    setActionError(null);
    try {
      const res = await api.pulls.update(owner, repo, pull.number, {
        title: trimmed,
      });
      setPull(res.pull);
      setEditingTitle(false);
    } catch (err) {
      setActionError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : "Failed to update pull request title",
      );
    } finally {
      setSavingTitle(false);
    }
  };

  const handleSaveBody = async (nextBody: string) => {
    const res = await api.pulls.update(owner, repo, pull.number, {
      body: nextBody,
    });
    setPull(res.pull);
    addMentionedUsers(res.mentioned_users);
  };

  const handleToggleState = async () => {
    if (!canEditPull || pull.state === "merged" || togglingState) return;
    setTogglingState(true);
    setActionError(null);
    const nextState = pull.state === "open" ? "closed" : "open";
    try {
      if (newComment.trim()) {
        const created = await api.pulls.addComment(owner, repo, pull.number, {
          body: newComment.trim(),
        });
        setComments((prev) => [...prev, created.comment]);
        addMentionedUsers(created.mentioned_users);
        setNewComment("");
      }
      const res = await api.pulls.update(owner, repo, pull.number, {
        state: nextState,
      });
      setPull(res.pull);
    } catch (err) {
      setActionError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : `Failed to ${nextState === "closed" ? "close" : "reopen"} pull request`,
      );
    } finally {
      setTogglingState(false);
    }
  };

  const handleAddComment = async () => {
    const trimmed = newComment.trim();
    if (!trimmed || postingComment) return;
    setPostingComment(true);
    setCommentError(null);
    try {
      const res = await api.pulls.addComment(owner, repo, pull.number, {
        body: trimmed,
      });
      setComments((prev) => [...prev, res.comment]);
      addMentionedUsers(res.mentioned_users);
      setNewComment("");
      setPull((prev) =>
        prev ? { ...prev, comments_count: prev.comments_count + 1 } : prev,
      );
    } catch (err) {
      setCommentError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : "Failed to post comment",
      );
    } finally {
      setPostingComment(false);
    }
  };

  const handleUpdateComment = async (commentId: number, body: string) => {
    const res = await api.pulls.updateComment(
      owner,
      repo,
      pull.number,
      commentId,
      { body },
    );
    setComments((prev) =>
      prev.map((c) => (c.id === commentId ? res.comment : c)),
    );
    addMentionedUsers(res.mentioned_users);
  };

  const handleDeleteComment = async (commentId: number) => {
    await api.pulls.deleteComment(owner, repo, pull.number, commentId);
    setComments((prev) => prev.filter((c) => c.id !== commentId));
    setPull((prev) =>
      prev
        ? { ...prev, comments_count: Math.max(0, prev.comments_count - 1) }
        : prev,
    );
  };

  const handleUpdateLabels = async (labelIds: number[]) => {
    const res = await api.pulls.setLabels(owner, repo, pull.number, labelIds);
    setPull((prev) => (prev ? { ...prev, labels: res.labels ?? [] } : prev));
  };

  const handleUpdateAssignees = async (userIds: number[]) => {
    const res = await api.pulls.setAssignees(owner, repo, pull.number, userIds);
    setPull((prev) =>
      prev ? { ...prev, assignees: res.assignees ?? [] } : prev,
    );
  };

  const handleUpdateReviewers = async (userIds: number[]) => {
    const res = await api.pulls.setReviewers(owner, repo, pull.number, userIds);
    setPull((prev) =>
      prev ? { ...prev, reviewers: res.reviewers ?? [] } : prev,
    );
    // Approval status depends on the reviewer set, so reload it.
    try {
      const fresh = await api.pulls.get(owner, repo, pull.number);
      setPull((prev) =>
        prev ? { ...prev, approval_status: fresh.pull.approval_status } : prev,
      );
    } catch {
      // Keep the previous status if the refresh fails.
    }
  };

  const handleSubmitReview = async (input: {
    state: PRReviewState;
    body: string;
  }) => {
    const res = await api.pulls.createReview(owner, repo, pull.number, {
      state: input.state,
      body: input.body || undefined,
    });
    setReviews((prev) => [...prev, res.review]);
    addMentionedUsers(res.mentioned_users);
    if (res.inline_comments && res.inline_comments.length > 0) {
      setInlineComments((prev) => [...prev, ...res.inline_comments]);
    }
    // The backend may add the reviewer and change the approval status.
    try {
      const fresh = await api.pulls.get(owner, repo, pull.number);
      setPull((prev) =>
        prev
          ? {
              ...prev,
              reviewers: fresh.pull.reviewers,
              approval_status: fresh.pull.approval_status,
              reviews_summary: fresh.pull.reviews_summary,
            }
          : prev,
      );
    } catch {
      // Keep the previous merge state if the refresh fails.
    }
    const label = reviewStateMeta(res.review.state).label;
    setReviewNotice(`Review submitted (${label}).`);
    window.setTimeout(() => setReviewNotice(null), 4000);
  };

  const handleCreateInlineComment = async (input: CreateInlineCommentInput) => {
    const res = await api.pulls.createInlineComment(owner, repo, pull.number, {
      path: input.path,
      side: input.side,
      line: input.line,
      body: input.body,
      // The head of the diff the user is commenting on.
      commit_sha: diff?.head_sha || pull.head_sha,
      reply_to_id: input.reply_to_id,
    });
    setInlineComments((prev) => [...prev, res.inline_comment]);
  };

  const handleToggleResolveInline = async (
    commentId: number,
    resolved: boolean,
  ) => {
    const res = await api.pulls.updateInlineComment(
      owner,
      repo,
      pull.number,
      commentId,
      { resolved },
    );
    setInlineComments((prev) =>
      prev.map((c) => (c.id === commentId ? res.inline_comment : c)),
    );
  };

  const handleDeleteInlineComment = async (commentId: number) => {
    await api.pulls.deleteInlineComment(owner, repo, pull.number, commentId);
    setInlineComments((prev) => prev.filter((c) => c.id !== commentId));
  };

  const handleCopySha = async (sha: string) => {
    try {
      await navigator.clipboard.writeText(sha);
      setCopiedSha(sha);
      window.setTimeout(() => setCopiedSha(null), 1500);
    } catch {
      // Clipboard unavailable
    }
  };

  const subTabClass = (active: boolean) =>
    [
      "inline-flex items-center gap-1.5 border-b-2 px-3 py-2 text-xs font-medium transition-colors cursor-pointer whitespace-nowrap",
      active
        ? "border-foreground-default text-foreground-default"
        : "border-transparent text-foreground-muted hover:border-border-strong hover:text-foreground-default",
    ].join(" ");

  return (
    <MentionsProvider value={mentionedUsers}>
      <div className="space-y-4">
        {/* PR Header Card + Sub-tabs */}
        <div className="tngl-card overflow-hidden">
          <div className="p-4">
            <div className="mb-2.5 flex items-center justify-between gap-2">
              <AppLink
                href={`/${owner}/${repo}/pulls`}
                className="inline-flex items-center gap-1 text-xs font-medium text-foreground-muted hover:text-foreground-default"
              >
                <ArrowLeft className="size-3.5" />
                Pull requests
              </AppLink>

              {canEditPull ? (
                <div className="flex items-center gap-2">
                  {!editingTitle ? (
                    <Button
                      size="xs"
                      variant="default"
                      onClick={handleStartEditTitle}
                    >
                      <Pencil className="size-3" />
                      Edit title
                    </Button>
                  ) : null}
                  {pull.state !== "merged" ? (
                    <Button
                      size="xs"
                      variant="default"
                      disabled={togglingState}
                      onClick={() => void handleToggleState()}
                    >
                      {togglingState ? (
                        <Loader2 className="size-3 animate-spin" />
                      ) : pull.state === "open" ? (
                        <GitPullRequestClosed className="size-3 text-foreground-danger" />
                      ) : (
                        <RotateCcw className="size-3 text-foreground-success" />
                      )}
                      <span>
                        {pull.state === "open"
                          ? "Close pull request"
                          : "Reopen pull request"}
                      </span>
                    </Button>
                  ) : null}
                </div>
              ) : null}
            </div>

            {editingTitle ? (
              <div className="flex flex-wrap items-center gap-2">
                <Input
                  value={titleDraft}
                  onChange={(e) => setTitleDraft(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") {
                      e.preventDefault();
                      void handleSaveTitle();
                    } else if (e.key === "Escape") {
                      setEditingTitle(false);
                    }
                  }}
                  disabled={savingTitle}
                  autoFocus
                  className="min-w-52 flex-1 font-semibold"
                />
                <Button
                  size="sm"
                  variant="primary"
                  disabled={savingTitle || !titleDraft.trim()}
                  onClick={() => void handleSaveTitle()}
                >
                  {savingTitle ? "Saving…" : "Save"}
                </Button>
                <Button
                  size="sm"
                  variant="default"
                  disabled={savingTitle}
                  onClick={() => setEditingTitle(false)}
                >
                  Cancel
                </Button>
              </div>
            ) : (
              <h1 className="text-lg font-semibold tracking-tight text-foreground-default">
                <span>{pull.title}</span>{" "}
                <span className="font-mono font-normal text-foreground-subtle">
                  #{pull.number}
                </span>
              </h1>
            )}

            {/* Status, branch flow pill, author & review summary pills */}
            <div className="mt-2.5 flex flex-wrap items-center gap-2 text-xs text-foreground-muted">
              {pull.state === "merged" ? (
                <Badge variant="merged">
                  <GitMerge className="size-3" />
                  Merged
                </Badge>
              ) : pull.state === "closed" ? (
                <Badge variant="closed">
                  <GitPullRequestClosed className="size-3" />
                  Closed
                </Badge>
              ) : (
                <Badge variant="open">
                  <GitPullRequest className="size-3" />
                  Open
                </Badge>
              )}

              {/* Colored Tangled branch flow pill: violet head -> teal base */}
              <span className="inline-flex max-w-full flex-wrap items-center gap-1.5 rounded-md border border-border-default bg-background-subtle px-2 py-0.5 font-mono text-[11px]">
                <span className="rounded border border-foreground-pull-branch/25 bg-foreground-pull-branch/10 px-1.5 py-0.2 text-foreground-pull-branch">
                  {headLabel}
                </span>
                <ArrowRight className="size-3 shrink-0 text-foreground-subtle" />
                <span className="rounded border border-foreground-target-branch/25 bg-foreground-target-branch/10 px-1.5 py-0.2 text-foreground-target-branch">
                  {pull.base_branch}
                </span>
              </span>

              {reviewSummary.approved > 0 ? (
                <Badge variant="open">
                  <CheckCircle2 className="size-3" />
                  Approved
                  {reviewSummary.approved > 1
                    ? ` (${reviewSummary.approved})`
                    : ""}
                </Badge>
              ) : null}

              {reviewSummary.changes_requested > 0 ? (
                <Badge variant="danger">
                  <FileWarning className="size-3" />
                  Changes requested
                  {reviewSummary.changes_requested > 1
                    ? ` (${reviewSummary.changes_requested})`
                    : ""}
                </Badge>
              ) : null}

              <span className="inline-flex items-center gap-1.5 text-foreground-subtle">
                <AppLink
                  href={`/${pull.author.username}`}
                  className="inline-flex items-center gap-1 font-medium text-foreground-default hover:text-foreground-info"
                >
                  <Avatar
                    username={pull.author.username}
                    src={pull.author.avatar_url}
                    name={pull.author.display_name}
                    size="xs"
                  />
                  <span>
                    {pull.author.display_name || pull.author.username}
                  </span>
                </AppLink>
                <span>
                  opened <RelativeTime date={pull.created_at} />
                </span>
              </span>
            </div>

            {actionError ? (
              <div className="mt-3 flex items-start gap-2 rounded-md border border-foreground-danger/30 bg-background-danger-subtle px-3 py-2 text-xs text-foreground-danger">
                <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
                <span>{actionError}</span>
              </div>
            ) : null}
          </div>

          {/* Sub-tabs bar */}
          <div
            className="flex items-center gap-1 overflow-x-auto border-t border-border-default bg-background-subtle/50 px-3"
            role="tablist"
          >
            <button
              type="button"
              role="tab"
              aria-selected={activeTab === "conversation"}
              onClick={() => setTab("conversation")}
              className={subTabClass(activeTab === "conversation")}
            >
              <MessageSquare className="size-3.5" />
              <span>Conversation</span>
              <span className="rounded-full bg-background-inset leading-none px-1.5 py-0.2 font-mono text-[11px] text-foreground-subtle">
                {comments.length + reviews.length}
              </span>
            </button>

            <button
              type="button"
              role="tab"
              aria-selected={activeTab === "commits"}
              onClick={() => setTab("commits")}
              className={subTabClass(activeTab === "commits")}
            >
              <GitCommitHorizontal className="size-3.5" />
              <span>Commits</span>
              <span className="rounded-full bg-background-inset leading-none px-1.5 py-0.2 font-mono text-[11px] text-foreground-subtle">
                {commits.length}
              </span>
            </button>

            <button
              type="button"
              role="tab"
              aria-selected={activeTab === "files"}
              onClick={() => setTab("files")}
              className={subTabClass(activeTab === "files")}
            >
              <FileDiff className="size-3.5" />
              <span>Files changed</span>
              {diff?.files_truncated ? null : (
                <span className="rounded-full bg-background-inset leading-none px-1.5 py-0.2 font-mono text-[11px] text-foreground-subtle">
                  {diffFiles.length}
                </span>
              )}
            </button>
          </div>
        </div>

        {/* CONVERSATION TAB */}
        {activeTab === "conversation" ? (
          <div className="grid grid-cols-1 items-start gap-4 lg:grid-cols-[minmax(0,1fr)_16rem]">
            <div className="min-w-0 space-y-4">
              {/* PR Description */}
              <CommentCard
                author={pull.author}
                body={pull.body}
                createdAt={pull.created_at}
                updatedAt={pull.updated_at}
                owner={owner}
                repo={repo}
                isRepoOwner={pull.author.id === repoData.owner.id}
                isDescription
                canEdit={canEditPull}
                onSave={handleSaveBody}
              />

              {/* Unified chronological timeline: comments & reviews */}
              {timeline.map((item) => {
                if (item.kind === "comment") {
                  const comment = item.comment;
                  const canModifyComment = Boolean(
                    currentUser &&
                    (repoData.viewer_can_write ||
                      currentUser.id === comment.author.id),
                  );
                  return (
                    <CommentCard
                      key={item.id}
                      id={item.id}
                      author={comment.author}
                      body={comment.body}
                      createdAt={comment.created_at}
                      updatedAt={comment.updated_at}
                      owner={owner}
                      repo={repo}
                      isRepoOwner={comment.author.id === repoData.owner.id}
                      isItemAuthor={comment.author.id === pull.author.id}
                      canEdit={canModifyComment}
                      canDelete={canModifyComment}
                      onSave={(body) => handleUpdateComment(comment.id, body)}
                      onDelete={() => handleDeleteComment(comment.id)}
                    />
                  );
                }

                const review = item.review;
                const meta = reviewStateMeta(review.state);
                const ReviewIcon = meta.Icon;
                const linkedInline = inlineByReviewId.get(review.id) ?? [];

                return (
                  <article
                    key={item.id}
                    id={item.id}
                    className="tngl-card overflow-hidden"
                  >
                    <header className="flex flex-wrap items-center justify-between gap-2 border-b border-border-default bg-background-subtle px-3.5 py-2">
                      <div className="flex min-w-0 flex-wrap items-center gap-2 text-xs">
                        <AppLink
                          href={`/${review.author.username}`}
                          className="inline-flex items-center gap-2 font-semibold text-foreground-default hover:text-foreground-info"
                        >
                          <Avatar
                            username={review.author.username}
                            src={review.author.avatar_url}
                            name={review.author.display_name}
                            size="sm"
                          />
                          <span>
                            {review.author.display_name ||
                              review.author.username}
                          </span>
                        </AppLink>

                        <Badge variant={meta.variant}>
                          <ReviewIcon className="size-3" />
                          {meta.label}
                        </Badge>

                        <span className="text-foreground-subtle">
                          <RelativeTime date={review.created_at} />
                        </span>
                      </div>

                      {review.commit_sha ? (
                        <AppLink
                          href={`/${owner}/${repo}/commit/${review.commit_sha}`}
                          className="rounded border border-border-default bg-background-default px-1.5 py-0.5 font-mono text-[11px] text-foreground-muted hover:text-foreground-info"
                        >
                          {review.commit_sha.slice(0, 7)}
                        </AppLink>
                      ) : null}
                    </header>

                    {review.body.trim() || linkedInline.length > 0 ? (
                      <div className="space-y-3 px-4 py-3">
                        {review.body.trim() ? (
                          <MarkdownView content={review.body} />
                        ) : null}

                        {linkedInline.length > 0 ? (
                          <div className="space-y-2">
                            {linkedInline.map((ic) => (
                              <div
                                key={ic.id}
                                className="rounded-md border border-border-default bg-background-subtle p-2.5 text-xs"
                              >
                                <div className="mb-1 flex items-center justify-between gap-2">
                                  <button
                                    type="button"
                                    onClick={() => jumpToFileDiff(ic.path)}
                                    className="inline-flex min-w-0 items-center gap-1.5 font-mono text-[11px] font-medium text-foreground-info hover:underline cursor-pointer"
                                  >
                                    <FileCode2 className="size-3.5 shrink-0" />
                                    <span className="truncate">
                                      {ic.path}:{ic.line}
                                    </span>
                                  </button>
                                  {ic.resolved ? (
                                    <Badge
                                      variant="open"
                                      className="text-[10px]"
                                    >
                                      Resolved
                                    </Badge>
                                  ) : null}
                                </div>
                                <p className="whitespace-pre-wrap text-foreground-default">
                                  {ic.body}
                                </p>
                              </div>
                            ))}
                          </div>
                        ) : null}
                      </div>
                    ) : null}
                  </article>
                );
              })}

              {/* Merge Box */}
              <PRMergeBox
                owner={owner}
                repo={repo}
                pull={pull}
                mergeable={mergeable}
                conflictFiles={conflictFiles}
                mergeBlockedReason={diff?.merge_blocked_reason}
                canWrite={repoData.viewer_can_write}
                viewerIsOwner={repoData.viewer_is_owner}
                baseBranchRules={loaderData.detail?.base_branch_rules}
                onMerged={(updated) => setPull(updated)}
              />

              {/* New comment composer */}
              {currentUser ? (
                <div className="tngl-card space-y-3 p-3.5">
                  <div className="flex items-center gap-2 text-xs font-semibold text-foreground-default">
                    <Avatar
                      username={currentUser.username}
                      src={currentUser.avatar_url}
                      name={currentUser.display_name}
                      size="xs"
                    />
                    <span>Add a comment</span>
                  </div>

                  <MarkdownEditor
                    value={newComment}
                    onChange={setNewComment}
                    owner={owner}
                    repo={repo}
                    disabled={postingComment || togglingState}
                    rows={4}
                    placeholder="Leave a comment on this pull request… (Markdown supported)"
                    onSubmitShortcut={() => void handleAddComment()}
                  />

                  {commentError ? (
                    <div className="flex items-start gap-2 text-xs text-foreground-danger">
                      <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
                      <span>{commentError}</span>
                    </div>
                  ) : null}

                  <div className="flex flex-wrap items-center justify-end gap-2">
                    {canEditPull && pull.state !== "merged" ? (
                      <Button
                        size="sm"
                        variant="default"
                        disabled={togglingState || postingComment}
                        onClick={() => void handleToggleState()}
                      >
                        {togglingState ? (
                          <Loader2 className="size-3.5 animate-spin" />
                        ) : pull.state === "open" ? (
                          <GitPullRequestClosed className="size-3.5 text-foreground-danger" />
                        ) : (
                          <RotateCcw className="size-3.5 text-foreground-success" />
                        )}
                        <span>
                          {pull.state === "open"
                            ? newComment.trim()
                              ? "Close with comment"
                              : "Close pull request"
                            : newComment.trim()
                              ? "Reopen with comment"
                              : "Reopen pull request"}
                        </span>
                      </Button>
                    ) : null}

                    <Button
                      size="sm"
                      variant="primary"
                      disabled={postingComment || !newComment.trim()}
                      onClick={() => void handleAddComment()}
                    >
                      {postingComment ? (
                        <>
                          <Loader2 className="size-3.5 animate-spin" />
                          <span>Commenting…</span>
                        </>
                      ) : (
                        "Comment"
                      )}
                    </Button>
                  </div>
                </div>
              ) : (
                <div className="tngl-card flex flex-wrap items-center justify-between gap-3 bg-background-subtle px-4 py-3 text-xs text-foreground-muted">
                  <span>Sign in to comment or review this pull request.</span>
                  <AppLink
                    href={`/login?return_url=${encodeURIComponent(`/${owner}/${repo}/pulls/${pull.number}`)}`}
                    className={buttonVariants({
                      variant: "emphasis",
                      size: "sm",
                    })}
                  >
                    Sign in to comment
                  </AppLink>
                </div>
              )}
            </div>

            {/* Right Metadata Sidebar */}
            <MetadataSidebar
              availableLabels={availableLabels}
              selectedLabels={pull.labels}
              onChangeLabels={canEditPull ? handleUpdateLabels : undefined}
              selectedAssignees={pull.assignees}
              onChangeAssignees={
                repoData.viewer_can_write ? handleUpdateAssignees : undefined
              }
              reviewers={pull.reviewers ?? []}
              reviewerCandidates={requestableReviewers}
              onChangeReviewers={
                repoData.viewer_can_write && pull.state === "open"
                  ? handleUpdateReviewers
                  : undefined
              }
              repoOwner={repoData.owner}
              collaborators={collaborators}
              participants={assigneeParticipants}
              currentUser={currentUser}
              viewerCanWrite={repoData.viewer_can_write}
              canEdit={canEditPull}
              className="lg:sticky lg:top-14"
            />
          </div>
        ) : null}

        {/* COMMITS TAB */}
        {activeTab === "commits" ? (
          <div className="tngl-card overflow-hidden">
            {commits.length === 0 ? (
              <div className="px-6 py-12 text-center text-xs text-foreground-subtle">
                No commits found for this pull request.
              </div>
            ) : (
              <div className="divide-y divide-border-subtle">
                {commits.map((commit) => {
                  const shortSha = commit.short_sha || commit.sha.slice(0, 7);
                  return (
                    <div
                      key={commit.sha}
                      className="flex flex-wrap items-center justify-between gap-3 px-4 py-3 transition-colors hover:bg-background-subtle/60"
                    >
                      <div className="min-w-0 flex-1">
                        <AppLink
                          href={`/${owner}/${repo}/commit/${commit.sha}`}
                          className="block truncate text-[13px] font-semibold text-foreground-default hover:text-foreground-info"
                        >
                          {commit.subject}
                        </AppLink>
                        <div className="mt-1 flex flex-wrap items-center gap-1.5 text-xs text-foreground-muted">
                          <Avatar
                            username={
                              commit.author_username || commit.author_name
                            }
                            name={commit.author_name}
                            size="xs"
                          />
                          {commit.author_username ? (
                            <AppLink
                              href={`/${commit.author_username}`}
                              className="font-medium text-foreground-default hover:text-foreground-info"
                            >
                              {commit.author_username}
                            </AppLink>
                          ) : (
                            <span className="font-medium text-foreground-default">
                              {commit.author_name}
                            </span>
                          )}
                          <span className="text-foreground-subtle">
                            committed <RelativeTime date={commit.authored_at} />
                          </span>
                        </div>
                      </div>

                      <div className="flex shrink-0 items-center gap-1">
                        <AppLink
                          href={`/${owner}/${repo}/commit/${commit.sha}`}
                          className="inline-flex items-center gap-1 rounded-md border border-border-default bg-background-subtle px-2 py-1 font-mono text-xs text-foreground-default hover:border-border-strong hover:text-foreground-info"
                        >
                          <GitCommitHorizontal className="size-3.5 text-foreground-subtle" />
                          {shortSha}
                        </AppLink>
                        <button
                          type="button"
                          onClick={() => void handleCopySha(commit.sha)}
                          title="Copy full SHA"
                          aria-label="Copy full commit SHA"
                          className="inline-flex size-7 items-center justify-center rounded-md border border-border-default bg-background-default text-foreground-muted hover:bg-background-subtle hover:text-foreground-default cursor-pointer"
                        >
                          {copiedSha === commit.sha ? (
                            <Check className="size-3.5 text-foreground-success" />
                          ) : (
                            <Copy className="size-3.5" />
                          )}
                        </button>
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        ) : null}

        {/* FILES CHANGED TAB */}
        {activeTab === "files" ? (
          <div className="space-y-3">
            {/* Top review action bar */}
            <div className="tngl-card flex flex-wrap items-center justify-between gap-3 px-4 py-2.5">
              <div className="flex flex-wrap items-center gap-3 text-xs">
                {diff?.files_truncated ? (
                  <span className="font-semibold text-foreground-default">
                    {TOO_MANY_FILES_LABEL}
                  </span>
                ) : (
                  <>
                    <span className="font-semibold text-foreground-default">
                      {diffFiles.length}{" "}
                      {diffFiles.length === 1 ? "file" : "files"} changed
                    </span>
                    <span className="font-mono">
                      <span className="font-medium text-foreground-success">
                        +{diffStats.additions}
                      </span>{" "}
                      <span className="font-medium text-foreground-danger">
                        -{diffStats.deletions}
                      </span>
                    </span>
                  </>
                )}
                {inlineComments.length > 0 ? (
                  <span className="inline-flex items-center gap-1 rounded-full bg-background-inset px-2 py-0.5 text-[11px] font-medium text-foreground-muted">
                    <MessageSquare className="size-3" />
                    {unresolvedInlineCount} unresolved · {inlineComments.length}{" "}
                    inline
                  </span>
                ) : null}
                {reviewNotice ? (
                  <span className="inline-flex items-center gap-1 text-foreground-success font-medium">
                    <CheckCircle2 className="size-3.5" />
                    {reviewNotice}
                  </span>
                ) : null}
              </div>

              {currentUser ? (
                <PRReviewPopover
                  onSubmitReview={handleSubmitReview}
                  isAuthor={
                    isAuthor &&
                    !(
                      repoData.require_approvals && repoData.allow_author_review
                    )
                  }
                  approvalsRestricted={
                    repoData.require_approvals && !viewerIsEligibleReviewer
                  }
                />
              ) : (
                <AppLink
                  href={`/login?return_url=${encodeURIComponent(`/${owner}/${repo}/pulls/${pull.number}?tab=files`)}`}
                  className={buttonVariants({ variant: "default", size: "sm" })}
                >
                  Sign in to review
                </AppLink>
              )}
            </div>

            {fullDiff.loading || fullDiff.error ? (
              <DiffLoadCard error={fullDiff.error} onRetry={fullDiff.retry} />
            ) : (
              <DiffWorkerProvider>
                <DiffViewer
                  patch={diff?.patch ?? ""}
                  theme={themeMode}
                  showFileTree
                  prerenderedByFile={prerenderedByFile}
                  inlineComments={inlineComments}
                  canComment={Boolean(currentUser)}
                  currentUserId={currentUser?.id}
                  onCreateInlineComment={handleCreateInlineComment}
                  onToggleResolve={handleToggleResolveInline}
                  onDeleteInlineComment={handleDeleteInlineComment}
                  emptyMessage={
                    getTruncatedDiffMessage(diff) ??
                    "No file changes in this pull request."
                  }
                />
              </DiffWorkerProvider>
            )}
          </div>
        ) : null}
      </div>
    </MentionsProvider>
  );
}
