import { useState } from "react";
import { AlertCircle, Pencil, Trash2 } from "lucide-react";
import { MarkdownEditor, MarkdownView } from "~/components/markdown";
import { Avatar, Badge, Button, RelativeTime } from "~/components/ui";
import { ApiError } from "~/lib/api/client";
import type { User } from "~/lib/types/user";
import { AppLink } from "./AppLink";

export interface CommentCardProps {
  author: User;
  body: string;
  createdAt: string;
  updatedAt?: string;
  owner: string;
  repo: string;
  isRepoOwner?: boolean;
  isItemAuthor?: boolean;
  isDescription?: boolean;
  canEdit?: boolean;
  canDelete?: boolean;
  onSave?: (nextBody: string) => Promise<void>;
  onDelete?: () => Promise<void>;
  emptyText?: string;
  id?: string;
}

export function CommentCard({
  author,
  body,
  createdAt,
  updatedAt,
  owner,
  repo,
  isRepoOwner = false,
  isItemAuthor = false,
  isDescription = false,
  canEdit = false,
  canDelete = false,
  onSave,
  onDelete,
  emptyText = "No description provided.",
  id,
}: CommentCardProps) {
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState(body);
  const [saving, setSaving] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const wasEdited =
    updatedAt !== undefined &&
    updatedAt !== "" &&
    updatedAt !== createdAt &&
    Math.abs(new Date(updatedAt).getTime() - new Date(createdAt).getTime()) >
      2000;

  const handleStartEdit = () => {
    setDraft(body);
    setError(null);
    setConfirmDelete(false);
    setEditing(true);
  };

  const handleCancelEdit = () => {
    setEditing(false);
    setDraft(body);
    setError(null);
  };

  const handleSave = async () => {
    if (!onSave || saving) return;
    if (!isDescription && !draft.trim()) {
      setError("Comment cannot be empty.");
      return;
    }
    setSaving(true);
    setError(null);
    try {
      await onSave(draft);
      setEditing(false);
    } catch (err) {
      setError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : "Failed to save changes",
      );
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async () => {
    if (!onDelete || deleting) return;
    setDeleting(true);
    setError(null);
    try {
      await onDelete();
    } catch (err) {
      setError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : "Failed to delete comment",
      );
      setDeleting(false);
      setConfirmDelete(false);
    }
  };

  return (
    <article id={id} className="tngl-card overflow-hidden">
      <header className="flex flex-wrap items-center justify-between gap-2 border-b border-border-default bg-background-subtle px-3.5 py-2">
        <div className="flex min-w-0 flex-wrap items-center gap-2 text-xs">
          <AppLink
            href={`/${author.username}`}
            className="inline-flex min-w-0 items-center gap-2 font-semibold text-foreground-default hover:text-foreground-info"
          >
            <Avatar
              username={author.username}
              src={author.avatar_url}
              name={author.display_name}
              size="sm"
            />
            <span className="truncate">
              {author.display_name || author.username}
            </span>
          </AppLink>
          <span className="font-mono text-[11px] text-foreground-subtle">
            @{author.username}
          </span>
          {isRepoOwner ? (
            <Badge variant="default" className="text-[10px]">
              Owner
            </Badge>
          ) : null}
          {isItemAuthor && !isDescription ? (
            <Badge variant="info" className="text-[10px]">
              Author
            </Badge>
          ) : null}
          <span className="text-foreground-subtle">
            {isDescription ? "opened " : "commented "}
            <RelativeTime date={createdAt} />
            {wasEdited ? " · edited" : ""}
          </span>
        </div>

        {(canEdit && onSave) || (canDelete && onDelete) ? (
          <div className="flex items-center gap-1">
            {confirmDelete ? (
              <div className="flex items-center gap-1.5">
                <span className="text-[11px] text-foreground-danger">
                  Delete?
                </span>
                <Button
                  size="xs"
                  variant="danger"
                  disabled={deleting}
                  onClick={() => void handleDelete()}
                >
                  {deleting ? "Deleting…" : "Confirm"}
                </Button>
                <Button
                  size="xs"
                  variant="ghost"
                  disabled={deleting}
                  onClick={() => setConfirmDelete(false)}
                >
                  Cancel
                </Button>
              </div>
            ) : (
              <>
                {canEdit && onSave && !editing ? (
                  <button
                    type="button"
                    onClick={handleStartEdit}
                    title="Edit"
                    aria-label="Edit comment"
                    className="inline-flex items-center gap-1 rounded px-1.5 py-1 text-xs text-foreground-muted transition-colors hover:bg-background-inset hover:text-foreground-default cursor-pointer"
                  >
                    <Pencil className="size-3.5" />
                    <span className="hidden sm:inline">Edit</span>
                  </button>
                ) : null}
                {canDelete && onDelete && !editing ? (
                  <button
                    type="button"
                    onClick={() => setConfirmDelete(true)}
                    title="Delete"
                    aria-label="Delete comment"
                    className="inline-flex items-center gap-1 rounded px-1.5 py-1 text-xs text-foreground-muted transition-colors hover:bg-background-danger-subtle hover:text-foreground-danger cursor-pointer"
                  >
                    <Trash2 className="size-3.5" />
                  </button>
                ) : null}
              </>
            )}
          </div>
        ) : null}
      </header>

      <div className="px-4 py-3.5">
        {editing ? (
          <div className="space-y-2.5">
            <MarkdownEditor
              value={draft}
              onChange={setDraft}
              owner={owner}
              repo={repo}
              disabled={saving}
              autoFocus
              rows={5}
              onSubmitShortcut={() => void handleSave()}
            />
            {error ? (
              <div className="flex items-center gap-1.5 text-xs text-foreground-danger">
                <AlertCircle className="size-3.5 shrink-0" />
                <span>{error}</span>
              </div>
            ) : null}
            <div className="flex items-center justify-end gap-2">
              <Button
                size="sm"
                variant="default"
                disabled={saving}
                onClick={handleCancelEdit}
              >
                Cancel
              </Button>
              <Button
                size="sm"
                variant="primary"
                disabled={saving || (!isDescription && !draft.trim())}
                onClick={() => void handleSave()}
              >
                {saving ? "Saving…" : "Save changes"}
              </Button>
            </div>
          </div>
        ) : (
          <>
            <MarkdownView content={body} emptyText={emptyText} />
            {error ? (
              <div className="mt-2.5 flex items-center gap-1.5 text-xs text-foreground-danger">
                <AlertCircle className="size-3.5 shrink-0" />
                <span>{error}</span>
              </div>
            ) : null}
          </>
        )}
      </div>
    </article>
  );
}
