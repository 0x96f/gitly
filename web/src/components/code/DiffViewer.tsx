import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from "react";
import type { OnDiffLineClickProps } from "@pierre/diffs";
import {
  FileDiff as PierreFileDiff,
  type DiffLineAnnotation,
  type FileDiffMetadata,
  type SelectedLineRange,
} from "@pierre/diffs/react";
import {
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Columns2,
  Copy,
  FileCode2,
  FileDiff as FileDiffIcon,
  FileMinus2,
  FilePlus2,
  MessageSquare,
  PanelLeft,
  Reply,
  RotateCcw,
  Rows2,
  Search,
  Trash2,
  WrapText,
  X,
} from "lucide-react";
import {
  annotationSideToSide,
  buildDiffOptions,
  DIFFS_CONTAINER_STYLE,
  getFileDiffAnchorId,
  getFileDiffStats,
  parseUnifiedPatch,
  sideToAnnotationSide,
  type DiffCommentSide,
  type DiffTheme,
} from "~/lib/diffs";

export interface InlineCommentAuthor {
  id: number;
  username: string;
  display_name: string;
}

export interface PRInlineComment {
  id: number;
  pr_id: number;
  review_id?: number | null;
  author: InlineCommentAuthor;
  path: string;
  side: DiffCommentSide;
  line: number;
  start_line?: number | null;
  commit_sha: string;
  body: string;
  resolved: boolean;
  reply_to_id?: number | null;
  created_at: string;
  updated_at: string;
}

export interface CreateInlineCommentInput {
  path: string;
  side: DiffCommentSide;
  line: number;
  body: string;
  reply_to_id?: number;
}

export interface DiffViewerProps {
  patch: string;
  theme: DiffTheme;
  initialDiffStyle?: "unified" | "split";
  showFileTree?: boolean;
  prerenderedByFile?: Record<string, string>;
  inlineComments?: PRInlineComment[];
  canComment?: boolean;
  currentUserId?: number;
  onCreateInlineComment?: (input: CreateInlineCommentInput) => Promise<void>;
  onToggleResolve?: (commentId: number, resolved: boolean) => Promise<void>;
  onDeleteInlineComment?: (commentId: number) => Promise<void>;
  emptyMessage?: string;
  className?: string;
}

interface InlineCommentThread {
  root: PRInlineComment;
  replies: PRInlineComment[];
}

interface LineAnnotationPayload {
  path: string;
  side: DiffCommentSide;
  line: number;
  threads: InlineCommentThread[];
  composerOpen: boolean;
}

interface ActiveComposerTarget {
  path: string;
  side: DiffCommentSide;
  line: number;
}

function formatCommentTimestamp(iso: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return iso;
  const diffMs = Date.now() - date.getTime();
  const diffSec = Math.floor(diffMs / 1000);
  if (diffSec < 60) return "just now";
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin}m ago`;
  const diffHour = Math.floor(diffMin / 60);
  if (diffHour < 24) return `${diffHour}h ago`;
  const diffDay = Math.floor(diffHour / 24);
  if (diffDay < 30) return `${diffDay}d ago`;
  return date.toLocaleDateString(undefined, {
    month: "short",
    day: "numeric",
    year: "numeric",
  });
}

function groupThreads(comments: PRInlineComment[]): InlineCommentThread[] {
  if (comments.length === 0) return [];
  const byId = new Map<number, PRInlineComment>();
  for (const comment of comments) {
    byId.set(comment.id, comment);
  }

  const rootByCommentId = new Map<number, number>();
  const resolveRootId = (comment: PRInlineComment): number => {
    const cached = rootByCommentId.get(comment.id);
    if (cached !== undefined) return cached;
    let curr = comment;
    const visited = new Set<number>([curr.id]);
    while (curr.reply_to_id != null && byId.has(curr.reply_to_id)) {
      const parent = byId.get(curr.reply_to_id)!;
      if (visited.has(parent.id)) break;
      visited.add(parent.id);
      curr = parent;
    }
    rootByCommentId.set(comment.id, curr.id);
    return curr.id;
  };

  const threadMap = new Map<number, InlineCommentThread>();
  const sorted = [...comments].sort((a, b) => {
    const timeDiff =
      new Date(a.created_at).getTime() - new Date(b.created_at).getTime();
    return timeDiff !== 0 ? timeDiff : a.id - b.id;
  });

  for (const comment of sorted) {
    const rootId = resolveRootId(comment);
    const rootComment = byId.get(rootId) ?? comment;
    let thread = threadMap.get(rootId);
    if (!thread) {
      thread = { root: rootComment, replies: [] };
      threadMap.set(rootId, thread);
    }
    if (comment.id !== rootId) {
      thread.replies.push(comment);
    }
  }

  return Array.from(threadMap.values());
}

function getChangeBadge(type: FileDiffMetadata["type"]) {
  switch (type) {
    case "new":
      return {
        short: "A",
        label: "Added",
        className:
          "border-border-default bg-background-success-subtle text-foreground-success",
        Icon: FilePlus2,
      };
    case "deleted":
      return {
        short: "D",
        label: "Deleted",
        className:
          "border-border-default bg-background-danger-subtle text-foreground-danger",
        Icon: FileMinus2,
      };
    case "rename-pure":
    case "rename-changed":
      return {
        short: "R",
        label: "Renamed",
        className:
          "border-border-default bg-background-warning-subtle text-foreground-warning",
        Icon: FileDiffIcon,
      };
    default:
      return {
        short: "M",
        label: "Modified",
        className:
          "border-border-default bg-background-inset text-foreground-muted",
        Icon: FileCode2,
      };
  }
}

interface InlineCommentComposerProps {
  path: string;
  side: DiffCommentSide;
  line: number;
  placeholder?: string;
  submitLabel?: string;
  autoFocus?: boolean;
  onCancel: () => void;
  onSubmit: (body: string) => Promise<void>;
}

function InlineCommentComposer({
  path,
  side,
  line,
  placeholder = "Write a review comment...",
  submitLabel = "Add comment",
  autoFocus = true,
  onCancel,
  onSubmit,
}: InlineCommentComposerProps) {
  const [body, setBody] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);

  useEffect(() => {
    if (autoFocus) {
      textareaRef.current?.focus();
    }
  }, [autoFocus]);

  const handleSubmit = async () => {
    const trimmed = body.trim();
    if (!trimmed || submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      await onSubmit(trimmed);
      setBody("");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to post comment");
    } finally {
      setSubmitting(false);
    }
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (event.key === "Escape") {
      event.preventDefault();
      onCancel();
    } else if ((event.metaKey || event.ctrlKey) && event.key === "Enter") {
      event.preventDefault();
      void handleSubmit();
    }
  };

  return (
    <div className="tngl-card p-3 shadow-xs">
      <div className="mb-2 flex items-center justify-between gap-2 text-xs text-foreground-subtle">
        <span className="truncate font-mono">
          {path}:{line} ({side === "left" ? "old" : "new"})
        </span>
        <button
          type="button"
          onClick={onCancel}
          className="rounded p-0.5 text-foreground-subtle transition-colors hover:bg-background-inset hover:text-foreground-default"
          aria-label="Close comment composer"
        >
          <X className="h-3.5 w-3.5" />
        </button>
      </div>
      <textarea
        ref={textareaRef}
        value={body}
        onChange={(e) => setBody(e.target.value)}
        onKeyDown={handleKeyDown}
        rows={3}
        placeholder={placeholder}
        disabled={submitting}
        className="w-full resize-y rounded-md border border-border-default bg-background-subtle px-3 py-2 text-sm text-foreground-default placeholder:text-foreground-placeholder focus:border-border-focus focus:bg-background-default focus:outline-none"
      />
      {error && (
        <p className="mt-1.5 text-xs text-foreground-danger">{error}</p>
      )}
      <div className="mt-2.5 flex items-center justify-between gap-2">
        <span className="text-[11px] text-foreground-subtle">
          Cmd/Ctrl + Enter to submit
        </span>
        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={onCancel}
            disabled={submitting}
            className="rounded-md border border-border-default bg-background-default px-2.5 py-1 text-xs font-medium text-foreground-muted transition-colors hover:bg-background-subtle hover:text-foreground-default disabled:opacity-50"
          >
            Cancel
          </button>
          <button
            type="button"
            onClick={() => void handleSubmit()}
            disabled={submitting || !body.trim()}
            className="rounded-md bg-background-emphasis px-3 py-1 text-xs font-medium text-foreground-on-emphasis transition-opacity hover:opacity-90 disabled:cursor-not-allowed disabled:opacity-50"
          >
            {submitting ? "Posting..." : submitLabel}
          </button>
        </div>
      </div>
    </div>
  );
}

interface InlineThreadCardProps {
  thread: InlineCommentThread;
  canComment: boolean;
  currentUserId?: number;
  onReply?: (rootId: number, body: string) => Promise<void>;
  onToggleResolve?: (commentId: number, resolved: boolean) => Promise<void>;
  onDelete?: (commentId: number) => Promise<void>;
}

function InlineThreadCard({
  thread,
  canComment,
  currentUserId,
  onReply,
  onToggleResolve,
  onDelete,
}: InlineThreadCardProps) {
  const { root, replies } = thread;
  const [expanded, setExpanded] = useState(!root.resolved);
  const [replyOpen, setReplyOpen] = useState(false);
  const [busyAction, setBusyAction] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  useEffect(() => {
    setExpanded(!root.resolved);
  }, [root.resolved]);

  const allComments = useMemo(() => [root, ...replies], [root, replies]);

  const handleToggleResolve = async () => {
    if (!onToggleResolve || busyAction) return;
    setBusyAction("resolve");
    setActionError(null);
    try {
      await onToggleResolve(root.id, !root.resolved);
    } catch (err) {
      setActionError(
        err instanceof Error ? err.message : "Failed to update thread status",
      );
    } finally {
      setBusyAction(null);
    }
  };

  const handleDelete = async (commentId: number) => {
    if (!onDelete || busyAction) return;
    setBusyAction(`delete-${commentId}`);
    setActionError(null);
    try {
      await onDelete(commentId);
    } catch (err) {
      setActionError(
        err instanceof Error ? err.message : "Failed to delete comment",
      );
    } finally {
      setBusyAction(null);
    }
  };

  if (root.resolved && !expanded) {
    return (
      <div className="flex items-center justify-between gap-3 rounded-md border border-border-default bg-background-subtle px-3 py-2 text-xs text-foreground-muted">
        <button
          type="button"
          onClick={() => setExpanded(true)}
          className="flex min-w-0 items-center gap-2 text-left hover:text-foreground-default"
        >
          <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-foreground-success" />
          <span className="truncate font-medium">
            Resolved conversation by @{root.author.username}
          </span>
          <span className="shrink-0 text-foreground-subtle">
            · {allComments.length}{" "}
            {allComments.length === 1 ? "comment" : "comments"}
          </span>
        </button>
        <div className="flex shrink-0 items-center gap-2">
          <button
            type="button"
            onClick={() => setExpanded(true)}
            className="text-xs font-medium text-foreground-muted hover:text-foreground-default"
          >
            Show
          </button>
          {canComment && onToggleResolve && (
            <button
              type="button"
              onClick={() => void handleToggleResolve()}
              disabled={busyAction !== null}
              className="inline-flex items-center gap-1 rounded border border-border-default bg-background-default px-2 py-0.5 text-[11px] font-medium text-foreground-muted hover:bg-background-inset hover:text-foreground-default disabled:opacity-50"
            >
              <RotateCcw className="h-3 w-3" />
              Unresolve
            </button>
          )}
        </div>
      </div>
    );
  }

  return (
    <div className="tngl-card overflow-hidden shadow-xs">
      <div className="flex items-center justify-between gap-2 border-b border-border-default bg-background-subtle px-3 py-1.5 text-xs">
        <div className="flex min-w-0 items-center gap-2 text-foreground-subtle">
          <span className="rounded bg-background-inset px-1.5 py-0.5 font-mono text-[11px] font-medium text-foreground-muted">
            {root.side === "left" ? "L" : "R"}
            {root.line}
          </span>
          {root.resolved && (
            <span className="inline-flex items-center gap-1 rounded-full bg-background-success-subtle px-2 py-0.5 text-[11px] font-medium text-foreground-success">
              <CheckCircle2 className="h-3 w-3" />
              Resolved
            </span>
          )}
        </div>
        <div className="flex items-center gap-1.5">
          {root.resolved && (
            <button
              type="button"
              onClick={() => setExpanded(false)}
              className="rounded px-2 py-0.5 text-[11px] font-medium text-foreground-subtle hover:bg-background-inset hover:text-foreground-default"
            >
              Hide
            </button>
          )}
          {canComment && onToggleResolve && (
            <button
              type="button"
              onClick={() => void handleToggleResolve()}
              disabled={busyAction !== null}
              className="inline-flex items-center gap-1 rounded border border-border-default bg-background-default px-2 py-0.5 text-[11px] font-medium text-foreground-muted transition-colors hover:bg-background-inset hover:text-foreground-default disabled:opacity-50"
            >
              {root.resolved ? (
                <>
                  <RotateCcw className="h-3 w-3" />
                  Unresolve
                </>
              ) : (
                <>
                  <CheckCircle2 className="h-3 w-3" />
                  Resolve
                </>
              )}
            </button>
          )}
        </div>
      </div>

      <div className="divide-y divide-border-subtle">
        {allComments.map((comment) => {
          const isAuthor =
            currentUserId !== undefined && comment.author.id === currentUserId;
          const isDeleting = busyAction === `delete-${comment.id}`;
          return (
            <div key={comment.id} className="px-3.5 py-2.5">
              <div className="mb-1 flex items-center justify-between gap-2">
                <div className="flex min-w-0 items-baseline gap-1.5 text-xs">
                  <span className="truncate font-semibold text-foreground-default">
                    {comment.author.display_name || comment.author.username}
                  </span>
                  <span className="truncate text-foreground-muted">
                    @{comment.author.username}
                  </span>
                  <span className="shrink-0 text-foreground-subtle">
                    · {formatCommentTimestamp(comment.created_at)}
                  </span>
                </div>
                {isAuthor && onDelete && (
                  <button
                    type="button"
                    onClick={() => void handleDelete(comment.id)}
                    disabled={busyAction !== null}
                    className="rounded p-1 text-foreground-subtle transition-colors hover:bg-background-danger-subtle hover:text-foreground-danger disabled:opacity-50"
                    title="Delete comment"
                    aria-label="Delete comment"
                  >
                    <Trash2
                      className={`h-3.5 w-3.5 ${isDeleting ? "animate-pulse" : ""}`}
                    />
                  </button>
                )}
              </div>
              <div className="whitespace-pre-wrap break-words text-sm leading-relaxed text-foreground-default">
                {comment.body}
              </div>
            </div>
          );
        })}
      </div>

      {actionError && (
        <div className="border-t border-border-default bg-background-danger-subtle px-3.5 py-1.5 text-xs text-foreground-danger">
          {actionError}
        </div>
      )}

      {canComment && onReply && (
        <div className="border-t border-border-subtle bg-background-subtle px-3 py-2">
          {replyOpen ? (
            <InlineCommentComposer
              path={root.path}
              side={root.side}
              line={root.line}
              placeholder="Write a reply..."
              submitLabel="Reply"
              onCancel={() => setReplyOpen(false)}
              onSubmit={async (body) => {
                await onReply(root.id, body);
                setReplyOpen(false);
              }}
            />
          ) : (
            <button
              type="button"
              onClick={() => setReplyOpen(true)}
              className="inline-flex items-center gap-1.5 rounded-md border border-border-default bg-background-default px-2.5 py-1 text-xs font-medium text-foreground-muted transition-colors hover:border-border-strong hover:text-foreground-default"
            >
              <Reply className="h-3 w-3" />
              Reply
            </button>
          )}
        </div>
      )}
    </div>
  );
}

interface DiffFileCardProps {
  fileDiff: FileDiffMetadata;
  anchorId: string;
  theme: DiffTheme;
  diffStyle: "unified" | "split";
  wrapLines: boolean;
  collapsed: boolean;
  onToggleCollapse: () => void;
  prerenderedHTML?: string;
  hydrated: boolean;
  comments: PRInlineComment[];
  canComment: boolean;
  currentUserId?: number;
  activeComposer: ActiveComposerTarget | null;
  onOpenComposer: (target: ActiveComposerTarget) => void;
  onCloseComposer: () => void;
  onCreateInlineComment?: (input: CreateInlineCommentInput) => Promise<void>;
  onToggleResolve?: (commentId: number, resolved: boolean) => Promise<void>;
  onDeleteInlineComment?: (commentId: number) => Promise<void>;
}

function DiffFileCard({
  fileDiff,
  anchorId,
  theme,
  diffStyle,
  wrapLines,
  collapsed,
  onToggleCollapse,
  prerenderedHTML,
  hydrated,
  comments,
  canComment,
  currentUserId,
  activeComposer,
  onOpenComposer,
  onCloseComposer,
  onCreateInlineComment,
  onToggleResolve,
  onDeleteInlineComment,
}: DiffFileCardProps) {
  const [copiedPath, setCopiedPath] = useState(false);
  const filePath = fileDiff.name || fileDiff.prevName || "";
  const stats = useMemo(() => getFileDiffStats(fileDiff), [fileDiff]);
  const badge = useMemo(() => getChangeBadge(fileDiff.type), [fileDiff.type]);

  const composerForThisFile =
    activeComposer && activeComposer.path === filePath ? activeComposer : null;

  const lineAnnotations = useMemo<
    DiffLineAnnotation<LineAnnotationPayload>[]
  >(() => {
    const grouped = new Map<
      string,
      {
        side: DiffCommentSide;
        line: number;
        comments: PRInlineComment[];
        composerOpen: boolean;
      }
    >();

    for (const comment of comments) {
      const key = `${comment.side}:${comment.line}`;
      let bucket = grouped.get(key);
      if (!bucket) {
        bucket = {
          side: comment.side,
          line: comment.line,
          comments: [],
          composerOpen: false,
        };
        grouped.set(key, bucket);
      }
      bucket.comments.push(comment);
    }

    if (canComment && composerForThisFile) {
      const key = `${composerForThisFile.side}:${composerForThisFile.line}`;
      let bucket = grouped.get(key);
      if (!bucket) {
        bucket = {
          side: composerForThisFile.side,
          line: composerForThisFile.line,
          comments: [],
          composerOpen: true,
        };
        grouped.set(key, bucket);
      } else {
        bucket.composerOpen = true;
      }
    }

    const annotations: DiffLineAnnotation<LineAnnotationPayload>[] = [];
    for (const bucket of grouped.values()) {
      annotations.push({
        side: sideToAnnotationSide(bucket.side),
        lineNumber: bucket.line,
        metadata: {
          path: filePath,
          side: bucket.side,
          line: bucket.line,
          threads: groupThreads(bucket.comments),
          composerOpen: bucket.composerOpen,
        },
      });
    }
    return annotations;
  }, [comments, canComment, composerForThisFile, filePath]);

  const handleGutterUtilityClick = useCallback(
    (range: SelectedLineRange) => {
      if (!canComment) return;
      const line = range.end || range.start;
      const annotationSide = range.endSide ?? range.side ?? "additions";
      onOpenComposer({
        path: filePath,
        side: annotationSideToSide(annotationSide),
        line,
      });
    },
    [canComment, filePath, onOpenComposer],
  );

  const handleLineNumberClick = useCallback(
    (props: OnDiffLineClickProps) => {
      if (!canComment) return;
      onOpenComposer({
        path: filePath,
        side: annotationSideToSide(props.annotationSide),
        line: props.lineNumber,
      });
    },
    [canComment, filePath, onOpenComposer],
  );

  const options = useMemo(
    () =>
      buildDiffOptions<LineAnnotationPayload>(theme, {
        diffStyle,
        overflow: wrapLines ? "wrap" : "scroll",
        disableFileHeader: true,
        enableGutterUtility: canComment,
        lineHoverHighlight: canComment ? "both" : "disabled",
        onGutterUtilityClick: canComment ? handleGutterUtilityClick : undefined,
        onLineNumberClick: canComment ? handleLineNumberClick : undefined,
      }),
    [
      theme,
      diffStyle,
      wrapLines,
      canComment,
      handleGutterUtilityClick,
      handleLineNumberClick,
    ],
  );

  const renderAnnotation = useCallback(
    (annotation: DiffLineAnnotation<LineAnnotationPayload>) => {
      const payload = annotation.metadata;
      if (!payload) return null;
      return (
        <div
          className="space-y-2.5 border-y border-border-default bg-background-subtle px-4 py-3 font-sans text-sm leading-normal whitespace-normal text-foreground-default"
          onClick={(e) => e.stopPropagation()}
        >
          {payload.threads.map((thread) => (
            <InlineThreadCard
              key={thread.root.id}
              thread={thread}
              canComment={canComment}
              currentUserId={currentUserId}
              onReply={
                onCreateInlineComment
                  ? async (rootId, body) => {
                      await onCreateInlineComment({
                        path: payload.path,
                        side: payload.side,
                        line: payload.line,
                        body,
                        reply_to_id: rootId,
                      });
                    }
                  : undefined
              }
              onToggleResolve={onToggleResolve}
              onDelete={onDeleteInlineComment}
            />
          ))}
          {payload.composerOpen && canComment && onCreateInlineComment && (
            <InlineCommentComposer
              path={payload.path}
              side={payload.side}
              line={payload.line}
              onCancel={onCloseComposer}
              onSubmit={async (body) => {
                await onCreateInlineComment({
                  path: payload.path,
                  side: payload.side,
                  line: payload.line,
                  body,
                });
                onCloseComposer();
              }}
            />
          )}
        </div>
      );
    },
    [
      canComment,
      currentUserId,
      onCreateInlineComment,
      onToggleResolve,
      onDeleteInlineComment,
      onCloseComposer,
    ],
  );

  const handleCopyPath = async () => {
    try {
      await navigator.clipboard.writeText(filePath);
      setCopiedPath(true);
      window.setTimeout(() => setCopiedPath(false), 1500);
    } catch {
      // Clipboard API may be unavailable in restricted contexts
    }
  };

  const emptyDiffNotice =
    fileDiff.hunks.length === 0
      ? fileDiff.type === "rename-pure"
        ? "File renamed without content changes."
        : fileDiff.type === "new"
          ? "Empty file added."
          : fileDiff.type === "deleted"
            ? "Empty file deleted."
            : "Binary file or no textual diff available."
      : null;

  return (
    <section id={anchorId} className="tngl-card scroll-mt-4 overflow-hidden">
      <header className="flex flex-wrap items-center justify-between gap-2 border-b border-border-default bg-background-subtle px-3 py-2">
        <div className="flex min-w-0 flex-1 items-center gap-2">
          <button
            type="button"
            onClick={onToggleCollapse}
            className="rounded p-1 text-foreground-subtle transition-colors hover:bg-background-inset hover:text-foreground-default"
            aria-label={collapsed ? "Expand file diff" : "Collapse file diff"}
            aria-expanded={!collapsed}
          >
            {collapsed ? (
              <ChevronRight className="h-4 w-4" />
            ) : (
              <ChevronDown className="h-4 w-4" />
            )}
          </button>
          <span
            className={`inline-flex shrink-0 items-center rounded border px-1.5 py-0.5 text-[11px] font-medium ${badge.className}`}
          >
            {badge.label}
          </span>
          <span className="truncate font-mono text-xs font-medium text-foreground-default">
            {fileDiff.prevName && fileDiff.prevName !== fileDiff.name
              ? `${fileDiff.prevName} → ${fileDiff.name}`
              : filePath}
          </span>
          <button
            type="button"
            onClick={() => void handleCopyPath()}
            className="shrink-0 rounded p-1 text-foreground-subtle transition-colors hover:bg-background-inset hover:text-foreground-default"
            title="Copy file path"
            aria-label="Copy file path"
          >
            {copiedPath ? (
              <Check className="h-3.5 w-3.5 text-foreground-success" />
            ) : (
              <Copy className="h-3.5 w-3.5" />
            )}
          </button>
        </div>

        <div className="flex shrink-0 items-center gap-2.5 text-xs">
          {comments.length > 0 && (
            <span className="inline-flex items-center gap-1 rounded-full bg-background-inset px-2 py-0.5 text-[11px] font-medium text-foreground-muted">
              <MessageSquare className="h-3 w-3" />
              {comments.length}
            </span>
          )}
          <div className="flex items-center gap-1.5 font-mono text-xs">
            <span className="font-medium text-foreground-success">
              +{stats.additions}
            </span>
            <span className="font-medium text-foreground-danger">
              -{stats.deletions}
            </span>
          </div>
        </div>
      </header>

      {!collapsed && (
        <div>
          {emptyDiffNotice ? (
            <div className="px-4 py-6 text-center text-xs text-foreground-subtle">
              {emptyDiffNotice}
            </div>
          ) : !prerenderedHTML && !hydrated ? (
            <div className="px-4 py-6 font-mono text-xs text-foreground-subtle">
              Highlighting diff...
            </div>
          ) : (
            <PierreFileDiff<LineAnnotationPayload>
              fileDiff={fileDiff}
              options={options}
              lineAnnotations={
                lineAnnotations.length > 0 ? lineAnnotations : undefined
              }
              renderAnnotation={
                lineAnnotations.length > 0 ? renderAnnotation : undefined
              }
              prerenderedHTML={prerenderedHTML}
              style={DIFFS_CONTAINER_STYLE}
              className="block w-full"
            />
          )}
        </div>
      )}
    </section>
  );
}

export function DiffViewer({
  patch,
  theme,
  initialDiffStyle = "unified",
  showFileTree = false,
  prerenderedByFile,
  inlineComments = [],
  canComment = false,
  currentUserId,
  onCreateInlineComment,
  onToggleResolve,
  onDeleteInlineComment,
  emptyMessage = "No file changes to display.",
  className = "",
}: DiffViewerProps) {
  const [diffStyle, setDiffStyle] = useState<"unified" | "split">(
    initialDiffStyle,
  );
  const [wrapLines, setWrapLines] = useState(false);
  const [sidebarOpen, setSidebarOpen] = useState(showFileTree);
  const [fileFilter, setFileFilter] = useState("");
  const [collapsedFiles, setCollapsedFiles] = useState<Record<string, boolean>>(
    {},
  );
  const [activeComposer, setActiveComposer] =
    useState<ActiveComposerTarget | null>(null);
  const [hydrated, setHydrated] = useState(false);

  useEffect(() => {
    setHydrated(true);
  }, []);

  const files = useMemo(() => parseUnifiedPatch(patch), [patch]);

  const fileItems = useMemo(
    () =>
      files.map((fileDiff, index) => {
        const path = fileDiff.name || fileDiff.prevName || `file-${index}`;
        const stats = getFileDiffStats(fileDiff);
        const anchorId = getFileDiffAnchorId(path, index);
        return { fileDiff, index, path, stats, anchorId };
      }),
    [files],
  );

  const totals = useMemo(() => {
    let additions = 0;
    let deletions = 0;
    for (const item of fileItems) {
      additions += item.stats.additions;
      deletions += item.stats.deletions;
    }
    return { additions, deletions };
  }, [fileItems]);

  const commentsByPath = useMemo(() => {
    const map = new Map<string, PRInlineComment[]>();
    for (const comment of inlineComments) {
      const list = map.get(comment.path);
      if (list) {
        list.push(comment);
      } else {
        map.set(comment.path, [comment]);
      }
    }
    return map;
  }, [inlineComments]);

  const filteredItems = useMemo(() => {
    const query = fileFilter.trim().toLowerCase();
    if (!query) return fileItems;
    return fileItems.filter(
      (item) =>
        item.path.toLowerCase().includes(query) ||
        Boolean(item.fileDiff.prevName?.toLowerCase().includes(query)),
    );
  }, [fileItems, fileFilter]);

  const allCollapsed =
    fileItems.length > 0 &&
    fileItems.every((item) => Boolean(collapsedFiles[item.path]));

  const handleToggleAllCollapsed = () => {
    if (allCollapsed) {
      setCollapsedFiles({});
    } else {
      const next: Record<string, boolean> = {};
      for (const item of fileItems) {
        next[item.path] = true;
      }
      setCollapsedFiles(next);
    }
  };

  const handleToggleFileCollapse = useCallback((path: string) => {
    setCollapsedFiles((prev) => ({
      ...prev,
      [path]: !prev[path],
    }));
  }, []);

  const handleJumpToFile = (path: string, anchorId: string) => {
    setCollapsedFiles((prev) => {
      if (!prev[path]) return prev;
      return { ...prev, [path]: false };
    });
    const el = document.getElementById(anchorId);
    if (el) {
      el.scrollIntoView({ behavior: "smooth", block: "start" });
    }
  };

  if (files.length === 0) {
    return (
      <div
        className={`tngl-card px-6 py-10 text-center text-sm text-foreground-subtle ${className}`.trim()}
      >
        {emptyMessage}
      </div>
    );
  }

  return (
    <div
      className={`space-y-3 ${className}`.trim()}
      data-theme={theme === "system" ? undefined : theme}
    >
      {/* Toolbar */}
      <div className="tngl-card flex flex-wrap items-center justify-between gap-2 px-3.5 py-2">
        <div className="flex flex-wrap items-center gap-3 text-xs">
          {showFileTree && (
            <button
              type="button"
              onClick={() => setSidebarOpen((open) => !open)}
              className={`inline-flex items-center gap-1.5 rounded-md border px-2 py-1 text-xs font-medium transition-colors ${
                sidebarOpen
                  ? "border-border-strong bg-background-inset text-foreground-default"
                  : "border-border-default bg-background-default text-foreground-muted hover:bg-background-subtle hover:text-foreground-default"
              }`}
            >
              <PanelLeft className="h-3.5 w-3.5" />
              Files
            </button>
          )}
          <span className="font-medium text-foreground-default">
            {files.length} {files.length === 1 ? "file" : "files"} changed
          </span>
          <div className="flex items-center gap-1.5 font-mono">
            <span className="font-medium text-foreground-success">
              +{totals.additions}
            </span>
            <span className="font-medium text-foreground-danger">
              -{totals.deletions}
            </span>
          </div>
          {canComment && (
            <span className="hidden text-foreground-subtle sm:inline">
              Click a line number or + to comment
            </span>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <div className="inline-flex overflow-hidden rounded-md border border-border-default bg-background-subtle p-0.5">
            <button
              type="button"
              onClick={() => setDiffStyle("unified")}
              className={`inline-flex items-center gap-1 rounded px-2 py-1 text-xs font-medium transition-colors ${
                diffStyle === "unified"
                  ? "bg-background-default text-foreground-default shadow-2xs"
                  : "text-foreground-muted hover:text-foreground-default"
              }`}
            >
              <Rows2 className="h-3.5 w-3.5" />
              Unified
            </button>
            <button
              type="button"
              onClick={() => setDiffStyle("split")}
              className={`inline-flex items-center gap-1 rounded px-2 py-1 text-xs font-medium transition-colors ${
                diffStyle === "split"
                  ? "bg-background-default text-foreground-default shadow-2xs"
                  : "text-foreground-muted hover:text-foreground-default"
              }`}
            >
              <Columns2 className="h-3.5 w-3.5" />
              Split
            </button>
          </div>

          <button
            type="button"
            onClick={() => setWrapLines((prev) => !prev)}
            className={`inline-flex items-center gap-1 rounded-md border px-2 py-1 text-xs font-medium transition-colors ${
              wrapLines
                ? "border-border-strong bg-background-inset text-foreground-default"
                : "border-border-default bg-background-default text-foreground-muted hover:bg-background-subtle hover:text-foreground-default"
            }`}
            title="Toggle line wrapping"
          >
            <WrapText className="h-3.5 w-3.5" />
            Wrap
          </button>

          {files.length > 1 && (
            <button
              type="button"
              onClick={handleToggleAllCollapsed}
              className="rounded-md border border-border-default bg-background-default px-2.5 py-1 text-xs font-medium text-foreground-muted transition-colors hover:bg-background-subtle hover:text-foreground-default"
            >
              {allCollapsed ? "Expand all" : "Collapse all"}
            </button>
          )}
        </div>
      </div>

      {/* Main layout: optional file sidebar + file diffs */}
      <div
        className={
          showFileTree && sidebarOpen
            ? "grid grid-cols-1 items-start gap-4 lg:grid-cols-[260px_minmax(0,1fr)]"
            : "space-y-4"
        }
      >
        {showFileTree && sidebarOpen && (
          <aside className="tngl-card lg:sticky lg:top-4">
            <div className="border-b border-border-default p-2.5">
              <div className="relative">
                <Search className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2 text-foreground-subtle" />
                <input
                  type="text"
                  value={fileFilter}
                  onChange={(e) => setFileFilter(e.target.value)}
                  placeholder="Filter files..."
                  className="w-full rounded-md border border-border-default bg-background-subtle py-1.5 pr-7 pl-8 text-xs text-foreground-default placeholder:text-foreground-placeholder focus:border-border-focus focus:bg-background-default focus:outline-none"
                />
                {fileFilter && (
                  <button
                    type="button"
                    onClick={() => setFileFilter("")}
                    className="absolute top-1/2 right-2 -translate-y-1/2 text-foreground-subtle hover:text-foreground-default"
                    aria-label="Clear filter"
                  >
                    <X className="h-3.5 w-3.5" />
                  </button>
                )}
              </div>
            </div>
            <ul className="max-h-[70vh] divide-y divide-border-subtle overflow-y-auto p-1">
              {filteredItems.length === 0 ? (
                <li className="px-2.5 py-4 text-center text-xs text-foreground-subtle">
                  No matching files
                </li>
              ) : (
                filteredItems.map((item) => {
                  const badge = getChangeBadge(item.fileDiff.type);
                  const commentCount =
                    commentsByPath.get(item.path)?.length ?? 0;
                  const parts = item.path.split("/");
                  const fileName = parts[parts.length - 1];
                  const dirPath = parts.slice(0, -1).join("/");

                  return (
                    <li key={item.anchorId}>
                      <button
                        type="button"
                        onClick={() =>
                          handleJumpToFile(item.path, item.anchorId)
                        }
                        className="flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left transition-colors hover:bg-background-inset"
                      >
                        <div className="flex min-w-0 items-center gap-2">
                          <span
                            className={`inline-flex h-4 w-4 shrink-0 items-center justify-center rounded border text-[10px] font-semibold ${badge.className}`}
                          >
                            {badge.short}
                          </span>
                          <div className="min-w-0">
                            <div className="truncate font-mono text-xs font-medium text-foreground-default">
                              {fileName}
                            </div>
                            {dirPath && (
                              <div className="truncate font-mono text-[10px] text-foreground-subtle">
                                {dirPath}
                              </div>
                            )}
                          </div>
                        </div>
                        <div className="flex shrink-0 items-center gap-1.5 font-mono text-[11px]">
                          {commentCount > 0 && (
                            <span className="inline-flex items-center gap-0.5 text-foreground-muted">
                              <MessageSquare className="h-2.5 w-2.5" />
                              {commentCount}
                            </span>
                          )}
                          {item.stats.additions > 0 && (
                            <span className="text-foreground-success">
                              +{item.stats.additions}
                            </span>
                          )}
                          {item.stats.deletions > 0 && (
                            <span className="text-foreground-danger">
                              -{item.stats.deletions}
                            </span>
                          )}
                        </div>
                      </button>
                    </li>
                  );
                })
              )}
            </ul>
          </aside>
        )}

        <div className="min-w-0 space-y-4">
          {filteredItems.map((item) => {
            const fileComments = [
              ...(commentsByPath.get(item.path) ?? []),
              ...(item.fileDiff.prevName && item.fileDiff.prevName !== item.path
                ? (commentsByPath.get(item.fileDiff.prevName) ?? [])
                : []),
            ];

            return (
              <DiffFileCard
                key={item.anchorId}
                fileDiff={item.fileDiff}
                anchorId={item.anchorId}
                theme={theme}
                diffStyle={diffStyle}
                wrapLines={wrapLines}
                collapsed={Boolean(collapsedFiles[item.path])}
                onToggleCollapse={() => handleToggleFileCollapse(item.path)}
                prerenderedHTML={
                  diffStyle === initialDiffStyle
                    ? prerenderedByFile?.[item.path]
                    : undefined
                }
                hydrated={hydrated}
                comments={fileComments}
                canComment={canComment}
                currentUserId={currentUserId}
                activeComposer={activeComposer}
                onOpenComposer={setActiveComposer}
                onCloseComposer={() => setActiveComposer(null)}
                onCreateInlineComment={onCreateInlineComment}
                onToggleResolve={onToggleResolve}
                onDeleteInlineComment={onDeleteInlineComment}
              />
            );
          })}
        </div>
      </div>
    </div>
  );
}
