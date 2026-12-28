import { useEffect, useState } from "react";
import { pageTitle } from "~/lib/instance";
import { createFileRoute } from "@tanstack/react-router";
import {
  AlertCircle,
  ArrowLeft,
  CheckCircle2,
  CircleDot,
  Loader2,
  Pencil,
  RotateCcw,
} from "lucide-react";
import {
  AppLink,
  CommentCard,
  loadIssueDetailFn,
  MetadataSidebar,
  NotFoundCard,
} from "~/components/issues-prs";
import {
  MarkdownEditor,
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
import type { Issue, IssueComment } from "~/lib/types/issue";

export const Route = createFileRoute("/$owner/$repo/issues/$number")({
  loader: async ({ params }) => {
    const num = Number.parseInt(params.number, 10);
    return loadIssueDetailFn({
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
        title: loaderData?.detail?.issue
          ? pageTitle(
              matches,
              `${loaderData.detail.issue.title} · #${loaderData.detail.issue.number} · ${params.owner}/${params.repo}`,
            )
          : pageTitle(
              matches,
              `Issue #${params.number} · ${params.owner}/${params.repo}`,
            ),
      },
    ],
  }),
  component: IssueDetailPage,
});

function IssueDetailPage() {
  const { owner, repo, number } = Route.useParams();
  const { currentUser = null } = Route.useRouteContext();
  const repoData = useRepo();
  const loaderData = Route.useLoaderData();
  const { labels: availableLabels, collaborators } = loaderData;

  const [issue, setIssue] = useState<Issue | null>(
    loaderData.detail?.issue ?? null,
  );
  const [comments, setComments] = useState<IssueComment[]>(
    loaderData.detail?.comments ?? [],
  );
  const [mentionedUsers, addMentionedUsers] = useMentionedUsers(
    loaderData.detail?.mentioned_users,
  );

  // Keep local state in sync when navigating between issues
  useEffect(() => {
    setIssue(loaderData.detail?.issue ?? null);
    setComments(loaderData.detail?.comments ?? []);
    setEditingTitle(false);
    setNewComment("");
    setCommentError(null);
    setActionError(null);
  }, [loaderData.detail]);

  const [editingTitle, setEditingTitle] = useState(false);
  const [titleDraft, setTitleDraft] = useState("");
  const [savingTitle, setSavingTitle] = useState(false);
  const [togglingState, setTogglingState] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);

  const [newComment, setNewComment] = useState("");
  const [postingComment, setPostingComment] = useState(false);
  const [commentError, setCommentError] = useState<string | null>(null);

  if (!issue) {
    return (
      <NotFoundCard
        title={`Issue #${number} not found`}
        description="This issue does not exist or may have been removed."
        backHref={`/${owner}/${repo}/issues`}
        backLabel="Back to issues"
      />
    );
  }

  const isAuthor = Boolean(currentUser && currentUser.id === issue.author.id);
  const canEditIssue = Boolean(
    currentUser && (repoData.viewer_can_write || isAuthor),
  );
  // On a public repo the author and commenters may be assigned too. On a
  // private repo only the owner and collaborators can be assigned.
  const assigneeParticipants = repoData.is_private
    ? []
    : [issue.author, ...comments.map((c) => c.author)];

  const handleStartEditTitle = () => {
    setTitleDraft(issue.title);
    setActionError(null);
    setEditingTitle(true);
  };

  const handleSaveTitle = async () => {
    const trimmed = titleDraft.trim();
    if (!trimmed || savingTitle) return;
    setSavingTitle(true);
    setActionError(null);
    try {
      const res = await api.issues.update(owner, repo, issue.number, {
        title: trimmed,
      });
      setIssue(res.issue);
      setEditingTitle(false);
    } catch (err) {
      setActionError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : "Failed to update issue title",
      );
    } finally {
      setSavingTitle(false);
    }
  };

  const handleSaveBody = async (nextBody: string) => {
    const res = await api.issues.update(owner, repo, issue.number, {
      body: nextBody,
    });
    setIssue(res.issue);
    addMentionedUsers(res.mentioned_users);
  };

  const handleToggleState = async () => {
    if (!canEditIssue || togglingState) return;
    setTogglingState(true);
    setActionError(null);
    const nextState = issue.state === "open" ? "closed" : "open";
    try {
      // If user typed a comment before clicking Close/Reopen in composer, post it first
      if (newComment.trim()) {
        const created = await api.issues.addComment(owner, repo, issue.number, {
          body: newComment.trim(),
        });
        setComments((prev) => [...prev, created.comment]);
        addMentionedUsers(created.mentioned_users);
        setNewComment("");
      }
      const res = await api.issues.update(owner, repo, issue.number, {
        state: nextState,
      });
      setIssue(res.issue);
    } catch (err) {
      setActionError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : `Failed to ${nextState === "closed" ? "close" : "reopen"} issue`,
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
      const res = await api.issues.addComment(owner, repo, issue.number, {
        body: trimmed,
      });
      setComments((prev) => [...prev, res.comment]);
      addMentionedUsers(res.mentioned_users);
      setNewComment("");
      setIssue((prev) =>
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
    const res = await api.issues.updateComment(
      owner,
      repo,
      issue.number,
      commentId,
      { body },
    );
    setComments((prev) =>
      prev.map((c) => (c.id === commentId ? res.comment : c)),
    );
    addMentionedUsers(res.mentioned_users);
  };

  const handleDeleteComment = async (commentId: number) => {
    await api.issues.deleteComment(owner, repo, issue.number, commentId);
    setComments((prev) => prev.filter((c) => c.id !== commentId));
    setIssue((prev) =>
      prev
        ? { ...prev, comments_count: Math.max(0, prev.comments_count - 1) }
        : prev,
    );
  };

  const handleUpdateLabels = async (labelIds: number[]) => {
    const res = await api.issues.setLabels(owner, repo, issue.number, labelIds);
    setIssue((prev) => (prev ? { ...prev, labels: res.labels ?? [] } : prev));
  };

  const handleUpdateAssignees = async (userIds: number[]) => {
    const res = await api.issues.setAssignees(
      owner,
      repo,
      issue.number,
      userIds,
    );
    setIssue((prev) =>
      prev ? { ...prev, assignees: res.assignees ?? [] } : prev,
    );
  };

  return (
    <MentionsProvider value={mentionedUsers}>
      <div className="space-y-4">
        {/* Issue Header Card */}
        <div className="tngl-card p-4">
          <div className="mb-2.5 flex items-center justify-between gap-2">
            <AppLink
              href={`/${owner}/${repo}/issues`}
              className="inline-flex items-center gap-1 text-xs font-medium text-foreground-muted hover:text-foreground-default"
            >
              <ArrowLeft className="size-3.5" />
              Issues
            </AppLink>

            {canEditIssue ? (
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
                <Button
                  size="xs"
                  variant="default"
                  disabled={togglingState}
                  onClick={() => void handleToggleState()}
                >
                  {togglingState ? (
                    <Loader2 className="size-3 animate-spin" />
                  ) : issue.state === "open" ? (
                    <CheckCircle2 className="size-3 text-foreground-danger" />
                  ) : (
                    <RotateCcw className="size-3 text-foreground-success" />
                  )}
                  <span>
                    {issue.state === "open" ? "Close issue" : "Reopen issue"}
                  </span>
                </Button>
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
                className="flex-1 min-w-52 font-semibold"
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
              <span>{issue.title}</span>{" "}
              <span className="font-mono font-normal text-foreground-subtle">
                #{issue.number}
              </span>
            </h1>
          )}

          <div className="mt-2.5 flex flex-wrap items-center gap-2 text-xs text-foreground-muted">
            <Badge variant={issue.state === "open" ? "open" : "closed"}>
              {issue.state === "open" ? (
                <CircleDot className="size-3" />
              ) : (
                <CheckCircle2 className="size-3" />
              )}
              {issue.state === "open" ? "Open" : "Closed"}
            </Badge>

            <AppLink
              href={`/${issue.author.username}`}
              className="inline-flex items-center gap-1.5 font-medium text-foreground-default hover:text-foreground-info"
            >
              <Avatar
                username={issue.author.username}
                src={issue.author.avatar_url}
                name={issue.author.display_name}
                size="xs"
              />
              <span>{issue.author.display_name || issue.author.username}</span>
            </AppLink>

            <span className="text-foreground-subtle">
              opened this issue <RelativeTime date={issue.created_at} /> ·{" "}
              {comments.length} {comments.length === 1 ? "comment" : "comments"}
            </span>

            {issue.state === "closed" && issue.closed_at ? (
              <span className="text-foreground-subtle">
                · closed{" "}
                {issue.closed_by ? `by @${issue.closed_by.username} ` : ""}
                <RelativeTime date={issue.closed_at} />
              </span>
            ) : null}
          </div>

          {actionError ? (
            <div className="mt-3 flex items-start gap-2 rounded-md border border-foreground-danger/30 bg-background-danger-subtle px-3 py-2 text-xs text-foreground-danger">
              <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
              <span>{actionError}</span>
            </div>
          ) : null}
        </div>

        {/* 2-Column Body + Metadata Sidebar */}
        <div className="grid grid-cols-1 items-start gap-4 lg:grid-cols-[minmax(0,1fr)_16rem]">
          <div className="min-w-0 space-y-4">
            {/* Issue description card */}
            <CommentCard
              author={issue.author}
              body={issue.body}
              createdAt={issue.created_at}
              updatedAt={issue.updated_at}
              owner={owner}
              repo={repo}
              isRepoOwner={issue.author.id === repoData.owner.id}
              isDescription
              canEdit={canEditIssue}
              onSave={handleSaveBody}
            />

            {/* Comments timeline */}
            {comments.map((comment) => {
              const canModifyComment = Boolean(
                currentUser &&
                (repoData.viewer_can_write ||
                  currentUser.id === comment.author.id),
              );
              return (
                <CommentCard
                  key={comment.id}
                  id={`comment-${comment.id}`}
                  author={comment.author}
                  body={comment.body}
                  createdAt={comment.created_at}
                  updatedAt={comment.updated_at}
                  owner={owner}
                  repo={repo}
                  isRepoOwner={comment.author.id === repoData.owner.id}
                  isItemAuthor={comment.author.id === issue.author.id}
                  canEdit={canModifyComment}
                  canDelete={canModifyComment}
                  onSave={(body) => handleUpdateComment(comment.id, body)}
                  onDelete={() => handleDeleteComment(comment.id)}
                />
              );
            })}

            {/* New comment composer */}
            {currentUser ? (
              <div className="tngl-card p-3.5 space-y-3">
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
                  placeholder="Write a comment… (Markdown supported)"
                  onSubmitShortcut={() => void handleAddComment()}
                />

                {commentError ? (
                  <div className="flex items-start gap-2 text-xs text-foreground-danger">
                    <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
                    <span>{commentError}</span>
                  </div>
                ) : null}

                <div className="flex flex-wrap items-center justify-end gap-2">
                  {canEditIssue ? (
                    <Button
                      size="sm"
                      variant="default"
                      disabled={togglingState || postingComment}
                      onClick={() => void handleToggleState()}
                    >
                      {togglingState ? (
                        <Loader2 className="size-3.5 animate-spin" />
                      ) : issue.state === "open" ? (
                        <CheckCircle2 className="size-3.5 text-foreground-danger" />
                      ) : (
                        <RotateCcw className="size-3.5 text-foreground-success" />
                      )}
                      <span>
                        {issue.state === "open"
                          ? newComment.trim()
                            ? "Close with comment"
                            : "Close issue"
                          : newComment.trim()
                            ? "Reopen with comment"
                            : "Reopen issue"}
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
                <span>Sign in to join the conversation on this issue.</span>
                <AppLink
                  href={`/login?return_url=${encodeURIComponent(`/${owner}/${repo}/issues/${issue.number}`)}`}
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
            selectedLabels={issue.labels}
            onChangeLabels={canEditIssue ? handleUpdateLabels : undefined}
            selectedAssignees={issue.assignees}
            onChangeAssignees={
              repoData.viewer_can_write ? handleUpdateAssignees : undefined
            }
            repoOwner={repoData.owner}
            collaborators={collaborators}
            participants={assigneeParticipants}
            currentUser={currentUser}
            viewerCanWrite={repoData.viewer_can_write}
            canEdit={canEditIssue}
            className="lg:sticky lg:top-14"
          />
        </div>
      </div>
    </MentionsProvider>
  );
}
