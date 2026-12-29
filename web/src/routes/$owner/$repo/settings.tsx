import { useEffect, useState, type FormEvent } from "react";
import { createFileRoute, Link, useRouter } from "@tanstack/react-router";
import {
  AlertTriangle,
  Check,
  Globe,
  Lock,
  Pencil,
  Plus,
  Search,
  ShieldAlert,
  Tag,
  Trash2,
  UserPlus,
  Users,
  X,
} from "lucide-react";
import { useRepoContext } from "~/components/repo";
import {
  Avatar,
  Badge,
  Button,
  buttonVariants,
  Input,
  LabelChip,
  Modal,
  Textarea,
} from "~/components/ui";
import { api } from "~/lib/api";
import { ApiError } from "~/lib/api/client";
import { ProtectedBranchesCard } from "~/components/repo-settings/ProtectedBranchesCard";
import { getRepoSettingsDataFn } from "~/lib/repo-server";
import type { Label } from "~/lib/types/issue";
import type { Collaborator, CollaboratorPermission } from "~/lib/types/repo";
import type { User } from "~/lib/types/user";

const LABEL_COLOR_PRESETS = [
  "5750f1",
  "0f766e",
  "008931",
  "d97706",
  "d4003e",
  "7c3aed",
  "0284c7",
  "525252",
];

function sanitizeHexColor(raw: string): string {
  const cleaned = raw.trim().replace(/^#/, "").toLowerCase();
  if (/^[0-9a-f]{6}$/.test(cleaned)) return cleaned;
  if (/^[0-9a-f]{3}$/.test(cleaned)) {
    return cleaned
      .split("")
      .map((c) => c + c)
      .join("");
  }
  return "5750f1";
}

export const Route = createFileRoute("/$owner/$repo/settings")({
  loader: async ({ params }) => {
    return getRepoSettingsDataFn({
      data: { owner: params.owner, repo: params.repo },
    });
  },
  component: RepoSettingsPage,
});

function RepoSettingsPage() {
  const { owner, repo: repoName } = Route.useParams();
  const { repo, refreshRepo, updateRepoLocal } = useRepoContext();
  const initialData = Route.useLoaderData();
  const router = useRouter();

  // General form state
  const [name, setName] = useState(repo.name);
  const [description, setDescription] = useState(repo.description);
  const [website, setWebsite] = useState(repo.website);
  const [defaultBranch, setDefaultBranch] = useState(repo.default_branch);
  const [isPrivate, setIsPrivate] = useState(repo.is_private);
  const [generalSaving, setGeneralSaving] = useState(false);
  const [generalMessage, setGeneralMessage] = useState<string | null>(null);
  const [generalError, setGeneralError] = useState<string | null>(null);

  // Pull request approvals state
  const [requireApprovals, setRequireApprovals] = useState(
    repo.require_approvals,
  );
  const [approvalPct, setApprovalPct] = useState(
    String(repo.required_approval_pct),
  );
  const [allowAuthorReview, setAllowAuthorReview] = useState(
    repo.allow_author_review,
  );
  const [recordBypass, setRecordBypass] = useState(repo.record_approval_bypass);
  const [approvalsSaving, setApprovalsSaving] = useState(false);
  const [approvalsMessage, setApprovalsMessage] = useState<string | null>(null);
  const [approvalsError, setApprovalsError] = useState<string | null>(null);

  // Collaborators state
  const [collaborators, setCollaborators] = useState<Collaborator[]>(
    initialData.collaborators,
  );
  const [collabQuery, setCollabQuery] = useState("");
  const [collabResults, setCollabResults] = useState<User[]>([]);
  const [collabSearching, setCollabSearching] = useState(false);
  const [selectedUsername, setSelectedUsername] = useState("");
  const [collabPermission, setCollabPermission] =
    useState<CollaboratorPermission>("write");
  const [collabBusy, setCollabBusy] = useState(false);
  const [collabError, setCollabError] = useState<string | null>(null);

  // Labels state
  const [labels, setLabels] = useState<Label[]>(initialData.labels);
  const [newLabelName, setNewLabelName] = useState("");
  const [newLabelColor, setNewLabelColor] = useState("5750f1");
  const [newLabelDesc, setNewLabelDesc] = useState("");
  const [labelBusy, setLabelBusy] = useState(false);
  const [labelError, setLabelError] = useState<string | null>(null);

  const [editingLabelId, setEditingLabelId] = useState<number | null>(null);
  const [editLabelName, setEditLabelName] = useState("");
  const [editLabelColor, setEditLabelColor] = useState("5750f1");
  const [editLabelDesc, setEditLabelDesc] = useState("");

  // Danger Zone delete state
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [deleteConfirm, setDeleteConfirm] = useState("");
  const [deleteBusy, setDeleteBusy] = useState(false);
  const [deleteError, setDeleteError] = useState<string | null>(null);

  useEffect(() => {
    setName(repo.name);
    setDescription(repo.description);
    setWebsite(repo.website);
    setDefaultBranch(repo.default_branch);
    setIsPrivate(repo.is_private);
  }, [repo]);

  useEffect(() => {
    setCollaborators(initialData.collaborators);
    setLabels(initialData.labels);
  }, [initialData.collaborators, initialData.labels]);

  useEffect(() => {
    const q = collabQuery.trim();
    if (q.length < 1 || q === selectedUsername) {
      setCollabResults([]);
      return;
    }
    let cancelled = false;
    const timer = window.setTimeout(async () => {
      setCollabSearching(true);
      try {
        const res = await api.user.searchUsers(q);
        if (!cancelled) {
          const existing = new Set([
            repo.owner.username.toLowerCase(),
            ...collaborators.map((c) => c.user.username.toLowerCase()),
          ]);
          setCollabResults(
            (res.users ?? []).filter(
              (u) => !existing.has(u.username.toLowerCase()),
            ),
          );
        }
      } catch {
        if (!cancelled) setCollabResults([]);
      } finally {
        if (!cancelled) setCollabSearching(false);
      }
    }, 200);

    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [collabQuery, selectedUsername, collaborators, repo.owner.username]);

  if (!repo.viewer_is_owner) {
    return (
      <div className="tngl-card p-10 text-center">
        <div className="mx-auto flex size-10 items-center justify-center rounded-full border border-foreground-danger/30 bg-background-danger-subtle text-foreground-danger">
          <ShieldAlert className="size-5" />
        </div>
        <div className="mt-3 font-mono text-[11px] uppercase tracking-wider text-foreground-subtle">
          403 Forbidden
        </div>
        <h2 className="mt-1 text-base font-semibold text-foreground-default">
          Owner access required
        </h2>
        <p className="mt-1 text-xs text-foreground-muted">
          Only the repository owner can view or modify repository settings.
        </p>
        <div className="mt-5">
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

  const handleSaveGeneral = async (e: FormEvent) => {
    e.preventDefault();
    if (generalSaving) return;
    setGeneralSaving(true);
    setGeneralError(null);
    setGeneralMessage(null);

    try {
      const res = await api.repos.update(owner, repoName, {
        name: name.trim(),
        description: description.trim(),
        website: website.trim(),
        default_branch: defaultBranch || undefined,
        is_private: isPrivate,
      });
      updateRepoLocal(() => res.repo);
      setGeneralMessage("Repository settings saved.");
      if (res.repo.name !== repoName) {
        router.history.push(
          `/${encodeURIComponent(owner)}/${encodeURIComponent(res.repo.name)}/settings`,
        );
      } else {
        await refreshRepo();
      }
    } catch (err) {
      setGeneralError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : "Failed to save repository settings",
      );
    } finally {
      setGeneralSaving(false);
    }
  };

  const pctNumber = Number(approvalPct);
  const pctValid =
    approvalPct.trim() !== "" &&
    Number.isInteger(pctNumber) &&
    pctNumber >= 1 &&
    pctNumber <= 100;

  const handleSaveApprovals = async (e: FormEvent) => {
    e.preventDefault();
    if (approvalsSaving) return;
    if (!pctValid) {
      setApprovalsError(
        "Required approval percentage must be a whole number from 1 to 100.",
      );
      setApprovalsMessage(null);
      return;
    }
    setApprovalsSaving(true);
    setApprovalsError(null);
    setApprovalsMessage(null);
    try {
      const res = await api.repos.update(owner, repoName, {
        require_approvals: requireApprovals,
        required_approval_pct: pctNumber,
        allow_author_review: allowAuthorReview,
        record_approval_bypass: recordBypass,
      });
      updateRepoLocal(() => res.repo);
      setApprovalsMessage("Pull request approval settings saved.");
      await refreshRepo();
    } catch (err) {
      setApprovalsError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : "Failed to save approval settings",
      );
    } finally {
      setApprovalsSaving(false);
    }
  };

  const handleAddCollaborator = async (e: FormEvent) => {
    e.preventDefault();
    const username = (selectedUsername || collabQuery).trim();
    if (!username || collabBusy) return;
    setCollabBusy(true);
    setCollabError(null);
    try {
      const res = await api.repos.addCollaborator(owner, repoName, {
        username,
        permission: collabPermission,
      });
      setCollaborators((prev) => [
        ...prev.filter(
          (c) => c.user.username !== res.collaborator.user.username,
        ),
        res.collaborator,
      ]);
      setCollabQuery("");
      setSelectedUsername("");
      setCollabResults([]);
    } catch (err) {
      setCollabError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : "Failed to add collaborator",
      );
    } finally {
      setCollabBusy(false);
    }
  };

  const handleRemoveCollaborator = async (username: string) => {
    setCollabError(null);
    try {
      await api.repos.removeCollaborator(owner, repoName, username);
      setCollaborators((prev) =>
        prev.filter((c) => c.user.username !== username),
      );
    } catch (err) {
      setCollabError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : "Failed to remove collaborator",
      );
    }
  };

  const handleCreateLabel = async (e: FormEvent) => {
    e.preventDefault();
    const trimmedName = newLabelName.trim();
    if (!trimmedName || labelBusy) return;
    setLabelBusy(true);
    setLabelError(null);
    try {
      const res = await api.labels.create(owner, repoName, {
        name: trimmedName,
        color: sanitizeHexColor(newLabelColor),
        description: newLabelDesc.trim(),
      });
      setLabels((prev) => [...prev, res.label]);
      setNewLabelName("");
      setNewLabelDesc("");
    } catch (err) {
      setLabelError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : "Failed to create label",
      );
    } finally {
      setLabelBusy(false);
    }
  };

  const startEditLabel = (label: Label) => {
    setEditingLabelId(label.id);
    setEditLabelName(label.name);
    setEditLabelColor(label.color);
    setEditLabelDesc(label.description);
    setLabelError(null);
  };

  const handleSaveEditLabel = async (id: number) => {
    const trimmedName = editLabelName.trim();
    if (!trimmedName || labelBusy) return;
    setLabelBusy(true);
    setLabelError(null);
    try {
      const res = await api.labels.update(owner, repoName, id, {
        name: trimmedName,
        color: sanitizeHexColor(editLabelColor),
        description: editLabelDesc.trim(),
      });
      setLabels((prev) => prev.map((l) => (l.id === id ? res.label : l)));
      setEditingLabelId(null);
    } catch (err) {
      setLabelError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : "Failed to update label",
      );
    } finally {
      setLabelBusy(false);
    }
  };

  const handleDeleteLabel = async (id: number) => {
    setLabelError(null);
    try {
      await api.labels.delete(owner, repoName, id);
      setLabels((prev) => prev.filter((l) => l.id !== id));
      if (editingLabelId === id) setEditingLabelId(null);
    } catch (err) {
      setLabelError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : "Failed to delete label",
      );
    }
  };

  const expectedDeleteText = `${owner}/${repoName}`;

  const handleDeleteRepo = async () => {
    if (deleteConfirm !== expectedDeleteText || deleteBusy) return;
    setDeleteBusy(true);
    setDeleteError(null);
    try {
      await api.repos.delete(owner, repoName);
      setDeleteOpen(false);
      router.history.push(`/${encodeURIComponent(owner)}`);
    } catch (err) {
      setDeleteError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : "Failed to delete repository",
      );
    } finally {
      setDeleteBusy(false);
    }
  };

  const branchOptions =
    initialData.branches.length > 0
      ? initialData.branches.map((b) => b.name)
      : defaultBranch
        ? [defaultBranch]
        : ["main"];

  return (
    <div className="space-y-5">
      {/* 1. General Settings Card */}
      <section className="tngl-card overflow-hidden">
        <div className="border-b border-border-default bg-background-subtle px-5 py-3">
          <h2 className="text-sm font-semibold text-foreground-default">
            General
          </h2>
          <p className="mt-0.5 text-xs text-foreground-muted">
            Manage repository details, default branch, and visibility.
          </p>
        </div>

        <form onSubmit={handleSaveGeneral} className="space-y-4 p-5">
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <div>
              <label
                htmlFor="repo-name"
                className="mb-1 block text-xs font-medium text-foreground-default"
              >
                Repository name
              </label>
              <Input
                id="repo-name"
                value={name}
                onChange={(e) => setName(e.target.value)}
                required
              />
            </div>

            <div>
              <label
                htmlFor="repo-default-branch"
                className="mb-1 block text-xs font-medium text-foreground-default"
              >
                Default branch
              </label>
              <select
                id="repo-default-branch"
                value={defaultBranch}
                onChange={(e) => setDefaultBranch(e.target.value)}
                className="h-8 w-full rounded-md border border-border-default bg-background-default px-2.5 font-mono text-xs text-foreground-default focus:border-border-focus focus:outline-none focus:ring-2 focus:ring-border-focus/25"
              >
                {branchOptions.map((branch) => (
                  <option key={branch} value={branch}>
                    {branch}
                  </option>
                ))}
              </select>
            </div>
          </div>

          <div>
            <label
              htmlFor="repo-description"
              className="mb-1 block text-xs font-medium text-foreground-default"
            >
              Description
            </label>
            <Textarea
              id="repo-description"
              rows={2}
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder="Short summary of this repository"
            />
          </div>

          <div>
            <label
              htmlFor="repo-website"
              className="mb-1 block text-xs font-medium text-foreground-default"
            >
              Website
            </label>
            <Input
              id="repo-website"
              type="text"
              value={website}
              onChange={(e) => setWebsite(e.target.value)}
              placeholder="https://example.com"
            />
          </div>

          {/* Visibility Toggle */}
          <div>
            <span className="mb-1.5 block text-xs font-medium text-foreground-default">
              Visibility
            </span>
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
              <button
                type="button"
                onClick={() => setIsPrivate(false)}
                className={[
                  "flex items-start gap-2.5 rounded-md border p-3 text-left transition-colors cursor-pointer",
                  !isPrivate
                    ? "border-border-focus bg-background-info-subtle/40"
                    : "border-border-default bg-background-default hover:bg-background-subtle",
                ].join(" ")}
              >
                <Globe className="mt-0.5 size-4 shrink-0 text-foreground-muted" />
                <div>
                  <div className="text-xs font-semibold text-foreground-default">
                    Public
                  </div>
                  <div className="mt-0.5 text-[11px] text-foreground-muted">
                    Anyone on the internet can view and clone this repository.
                  </div>
                </div>
              </button>

              <button
                type="button"
                onClick={() => setIsPrivate(true)}
                className={[
                  "flex items-start gap-2.5 rounded-md border p-3 text-left transition-colors cursor-pointer",
                  isPrivate
                    ? "border-border-focus bg-background-info-subtle/40"
                    : "border-border-default bg-background-default hover:bg-background-subtle",
                ].join(" ")}
              >
                <Lock className="mt-0.5 size-4 shrink-0 text-foreground-muted" />
                <div>
                  <div className="text-xs font-semibold text-foreground-default">
                    Private
                  </div>
                  <div className="mt-0.5 text-[11px] text-foreground-muted">
                    Only you and invited collaborators can see this repository.
                  </div>
                </div>
              </button>
            </div>
          </div>

          {generalError ? (
            <p className="rounded-md border border-foreground-danger/30 bg-background-danger-subtle px-3 py-2 text-xs text-foreground-danger">
              {generalError}
            </p>
          ) : null}

          {generalMessage ? (
            <p className="flex items-center gap-1.5 rounded-md border border-foreground-success/30 bg-background-success-subtle px-3 py-2 text-xs text-foreground-success">
              <Check className="size-3.5" />
              <span>{generalMessage}</span>
            </p>
          ) : null}

          <div className="flex justify-end border-t border-border-subtle pt-3">
            <Button
              type="submit"
              variant="primary"
              size="sm"
              disabled={generalSaving || !name.trim()}
            >
              {generalSaving ? "Saving..." : "Save changes"}
            </Button>
          </div>
        </form>
      </section>

      {/* Pull request approvals Card */}
      <section className="tngl-card overflow-hidden">
        <div className="border-b border-border-default bg-background-subtle px-5 py-3">
          <h2 className="text-sm font-semibold text-foreground-default">
            Pull request approvals
          </h2>
          <p className="mt-0.5 text-xs text-foreground-muted">
            Require a share of eligible reviewers to approve before a pull
            request can be merged.
          </p>
        </div>

        <form onSubmit={handleSaveApprovals} className="space-y-4 p-5">
          <label className="flex items-start gap-2.5 text-xs cursor-pointer select-none">
            <input
              type="checkbox"
              checked={requireApprovals}
              onChange={(e) => setRequireApprovals(e.target.checked)}
              disabled={approvalsSaving}
              className="mt-0.5 size-3.5 rounded border-border-strong accent-background-info-emphasis"
            />
            <span>
              <span className="font-semibold text-foreground-default">
                Require approvals before merging
              </span>
              <span className="mt-0.5 block text-[11px] text-foreground-muted">
                Reviewers are the owner and collaborators with write access.
              </span>
            </span>
          </label>

          <div>
            <label
              htmlFor="approval-pct"
              className="mb-1 block text-xs font-medium text-foreground-muted"
            >
              Required approvals (% of reviewers)
            </label>
            <Input
              id="approval-pct"
              type="number"
              min={1}
              max={100}
              step={1}
              value={approvalPct}
              onChange={(e) => setApprovalPct(e.target.value)}
              disabled={approvalsSaving || !requireApprovals}
              className="max-w-32"
            />
            {pctValid ? (
              <p className="mt-1.5 text-[11px] text-foreground-subtle">
                {[1, 2, 4, 5]
                  .map((n) => {
                    const needed = Math.max(
                      1,
                      Math.ceil((n * pctNumber) / 100),
                    );
                    return `With ${n} reviewer${n === 1 ? "" : "s"}, ${needed} approval${needed === 1 ? " is" : "s are"} needed`;
                  })
                  .join(". ")}
                .
              </p>
            ) : (
              <p className="mt-1.5 text-[11px] text-foreground-danger">
                Enter a whole number from 1 to 100.
              </p>
            )}
          </div>

          <label className="flex items-start gap-2.5 text-xs cursor-pointer select-none">
            <input
              type="checkbox"
              checked={allowAuthorReview}
              onChange={(e) => setAllowAuthorReview(e.target.checked)}
              disabled={approvalsSaving}
              className="mt-0.5 size-3.5 rounded border-border-strong accent-background-info-emphasis"
            />
            <span className="font-semibold text-foreground-default">
              Allow the PR author to review their own pull request
            </span>
          </label>

          <label className="flex items-start gap-2.5 text-xs cursor-pointer select-none">
            <input
              type="checkbox"
              checked={recordBypass}
              onChange={(e) => setRecordBypass(e.target.checked)}
              disabled={approvalsSaving}
              className="mt-0.5 size-3.5 rounded border-border-strong accent-background-info-emphasis"
            />
            <span className="font-semibold text-foreground-default">
              Record when the owner merges without required approvals
            </span>
          </label>

          {approvalsError ? (
            <p className="rounded-md border border-foreground-danger/30 bg-background-danger-subtle px-3 py-2 text-xs text-foreground-danger">
              {approvalsError}
            </p>
          ) : null}

          {approvalsMessage ? (
            <p className="flex items-center gap-1.5 rounded-md border border-foreground-success/30 bg-background-success-subtle px-3 py-2 text-xs text-foreground-success">
              <Check className="size-3.5" />
              <span>{approvalsMessage}</span>
            </p>
          ) : null}

          <div className="flex justify-end border-t border-border-subtle pt-3">
            <Button
              type="submit"
              variant="primary"
              size="sm"
              disabled={approvalsSaving || !pctValid}
            >
              {approvalsSaving ? "Saving..." : "Save approval settings"}
            </Button>
          </div>
        </form>
      </section>

      {/* 2. Collaborators Card */}
      <section className="tngl-card overflow-hidden">
        <div className="flex items-center justify-between border-b border-border-default bg-background-subtle px-5 py-3">
          <div>
            <h2 className="flex items-center gap-1.5 text-sm font-semibold text-foreground-default">
              <Users className="size-4 text-foreground-muted" />
              <span>Collaborators</span>
            </h2>
            <p className="mt-0.5 text-xs text-foreground-muted">
              Grant read or write access to other users on this instance.
            </p>
          </div>
          <span className="rounded-full bg-background-inset px-2 py-0.5 text-xs font-medium text-foreground-muted tabular-nums">
            {collaborators.length}
          </span>
        </div>

        <div className="p-5 space-y-4">
          {/* Add Collaborator Form */}
          <form
            onSubmit={handleAddCollaborator}
            className="flex flex-col gap-2 sm:flex-row sm:items-start"
          >
            <div className="relative flex-1">
              <Search className="pointer-events-none absolute left-2.5 top-2.5 size-3.5 text-foreground-subtle" />
              <Input
                value={collabQuery}
                onChange={(e) => {
                  setCollabQuery(e.target.value);
                  setSelectedUsername("");
                }}
                placeholder="Search by username..."
                className="pl-8"
              />
              {collabResults.length > 0 ? (
                <div className="tngl-card absolute left-0 right-0 top-full z-20 mt-1 max-h-48 overflow-y-auto py-1 shadow-lg">
                  {collabResults.map((user) => (
                    <button
                      key={user.id}
                      type="button"
                      onClick={() => {
                        setSelectedUsername(user.username);
                        setCollabQuery(user.username);
                        setCollabResults([]);
                      }}
                      className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs hover:bg-background-subtle cursor-pointer"
                    >
                      <Avatar
                        username={user.username}
                        src={user.avatar_url}
                        name={user.display_name || user.username}
                        size="sm"
                      />
                      <span className="font-medium text-foreground-default">
                        {user.username}
                      </span>
                      {user.display_name &&
                      user.display_name !== user.username ? (
                        <span className="truncate text-foreground-muted">
                          {user.display_name}
                        </span>
                      ) : null}
                    </button>
                  ))}
                </div>
              ) : collabSearching ? (
                <div className="tngl-card absolute left-0 right-0 top-full z-20 mt-1 px-3 py-2 text-xs text-foreground-subtle shadow-lg">
                  Searching...
                </div>
              ) : null}
            </div>

            <select
              value={collabPermission}
              onChange={(e) =>
                setCollabPermission(e.target.value as CollaboratorPermission)
              }
              aria-label="Collaborator permission"
              className="h-8 rounded-md border border-border-default bg-background-default px-2.5 text-xs text-foreground-default focus:border-border-focus focus:outline-none"
            >
              <option value="write">Write</option>
              <option value="read">Read</option>
            </select>

            <Button
              type="submit"
              variant="default"
              size="md"
              disabled={collabBusy || !collabQuery.trim()}
            >
              <UserPlus className="size-3.5" />
              <span>Add</span>
            </Button>
          </form>

          {collabError ? (
            <p className="rounded-md border border-foreground-danger/30 bg-background-danger-subtle px-3 py-2 text-xs text-foreground-danger">
              {collabError}
            </p>
          ) : null}

          {/* Collaborators List */}
          {collaborators.length === 0 ? (
            <div className="rounded-md border border-dashed border-border-default py-6 text-center text-xs text-foreground-subtle">
              No collaborators added yet.
            </div>
          ) : (
            <div className="divide-y divide-border-subtle rounded-md border border-border-default">
              {collaborators.map((collab) => (
                <div
                  key={collab.user.id}
                  className="flex items-center justify-between gap-3 px-3.5 py-2.5"
                >
                  <div className="flex min-w-0 items-center gap-2.5">
                    <Avatar
                      username={collab.user.username}
                      src={collab.user.avatar_url}
                      name={collab.user.display_name || collab.user.username}
                      size="md"
                    />
                    <div className="min-w-0">
                      <Link
                        to="/$owner"
                        params={{ owner: collab.user.username }}
                        className="truncate text-xs font-semibold text-foreground-default hover:underline"
                      >
                        {collab.user.display_name || collab.user.username}
                      </Link>
                      <div className="truncate font-mono text-[11px] text-foreground-muted">
                        @{collab.user.username}
                      </div>
                    </div>
                  </div>

                  <div className="flex shrink-0 items-center gap-2">
                    <Badge
                      variant={
                        collab.permission === "write" ? "info" : "default"
                      }
                    >
                      {collab.permission}
                    </Badge>
                    <Button
                      variant="ghost"
                      size="xs"
                      onClick={() =>
                        void handleRemoveCollaborator(collab.user.username)
                      }
                      aria-label={`Remove ${collab.user.username}`}
                    >
                      <Trash2 className="size-3.5 text-foreground-danger" />
                    </Button>
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>
      </section>

      <ProtectedBranchesCard
        owner={owner}
        repo={repoName}
        initialRules={initialData.branchProtections}
        branches={initialData.branches}
      />

      {/* 3. Labels Card */}
      <section className="tngl-card overflow-hidden">
        <div className="flex items-center justify-between border-b border-border-default bg-background-subtle px-5 py-3">
          <div>
            <h2 className="flex items-center gap-1.5 text-sm font-semibold text-foreground-default">
              <Tag className="size-4 text-foreground-muted" />
              <span>Labels</span>
            </h2>
            <p className="mt-0.5 text-xs text-foreground-muted">
              Organize issues and pull requests with color-coded labels.
            </p>
          </div>
          <span className="rounded-full bg-background-inset px-2 py-0.5 text-xs font-medium text-foreground-muted tabular-nums">
            {labels.length}
          </span>
        </div>

        <div className="p-5 space-y-4">
          {/* Create Label Form */}
          <form
            onSubmit={handleCreateLabel}
            className="rounded-md border border-border-default bg-background-subtle p-3.5 space-y-3"
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs font-semibold text-foreground-default">
                New label
              </span>
              <LabelChip
                name={newLabelName.trim() || "Label preview"}
                color={sanitizeHexColor(newLabelColor)}
                size="md"
              />
            </div>

            <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
              <Input
                value={newLabelName}
                onChange={(e) => setNewLabelName(e.target.value)}
                placeholder="Label name"
                required
              />
              <Input
                value={newLabelDesc}
                onChange={(e) => setNewLabelDesc(e.target.value)}
                placeholder="Description (optional)"
              />
              <div className="flex items-center gap-2">
                <input
                  type="color"
                  value={`#${sanitizeHexColor(newLabelColor)}`}
                  onChange={(e) =>
                    setNewLabelColor(e.target.value.replace(/^#/, ""))
                  }
                  aria-label="Pick label color"
                  className="h-8 w-9 shrink-0 cursor-pointer rounded border border-border-default bg-background-default p-0.5"
                />
                <Input
                  value={newLabelColor}
                  onChange={(e) =>
                    setNewLabelColor(e.target.value.replace(/^#/, ""))
                  }
                  placeholder="5750f1"
                  maxLength={7}
                  className="font-mono text-xs"
                />
              </div>
            </div>

            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-1.5">
                {LABEL_COLOR_PRESETS.map((hex) => (
                  <button
                    key={hex}
                    type="button"
                    onClick={() => setNewLabelColor(hex)}
                    aria-label={`Use color #${hex}`}
                    className={[
                      "size-5 rounded-full border transition-transform hover:scale-110 cursor-pointer",
                      sanitizeHexColor(newLabelColor) === hex
                        ? "ring-2 ring-border-focus ring-offset-1 ring-offset-background-subtle border-white"
                        : "border-black/15",
                    ].join(" ")}
                    style={{ backgroundColor: `#${hex}` }}
                  />
                ))}
              </div>

              <Button
                type="submit"
                variant="primary"
                size="sm"
                disabled={labelBusy || !newLabelName.trim()}
              >
                <Plus className="size-3.5" />
                <span>Create label</span>
              </Button>
            </div>
          </form>

          {labelError ? (
            <p className="rounded-md border border-foreground-danger/30 bg-background-danger-subtle px-3 py-2 text-xs text-foreground-danger">
              {labelError}
            </p>
          ) : null}

          {/* Existing Labels */}
          {labels.length === 0 ? (
            <div className="rounded-md border border-dashed border-border-default py-6 text-center text-xs text-foreground-subtle">
              No labels configured yet.
            </div>
          ) : (
            <div className="divide-y divide-border-subtle rounded-md border border-border-default">
              {labels.map((label) => {
                const isEditing = editingLabelId === label.id;
                if (isEditing) {
                  return (
                    <div
                      key={label.id}
                      className="space-y-2.5 bg-background-subtle p-3.5"
                    >
                      <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
                        <Input
                          value={editLabelName}
                          onChange={(e) => setEditLabelName(e.target.value)}
                          placeholder="Label name"
                        />
                        <Input
                          value={editLabelDesc}
                          onChange={(e) => setEditLabelDesc(e.target.value)}
                          placeholder="Description"
                        />
                        <div className="flex items-center gap-2">
                          <input
                            type="color"
                            value={`#${sanitizeHexColor(editLabelColor)}`}
                            onChange={(e) =>
                              setEditLabelColor(
                                e.target.value.replace(/^#/, ""),
                              )
                            }
                            className="h-8 w-9 shrink-0 cursor-pointer rounded border border-border-default bg-background-default p-0.5"
                          />
                          <Input
                            value={editLabelColor}
                            onChange={(e) =>
                              setEditLabelColor(
                                e.target.value.replace(/^#/, ""),
                              )
                            }
                            maxLength={7}
                            className="font-mono text-xs"
                          />
                        </div>
                      </div>
                      <div className="flex items-center justify-between gap-2">
                        <LabelChip
                          name={editLabelName.trim() || label.name}
                          color={sanitizeHexColor(editLabelColor)}
                          size="md"
                        />
                        <div className="flex items-center gap-1.5">
                          <Button
                            variant="default"
                            size="xs"
                            onClick={() => setEditingLabelId(null)}
                          >
                            <X className="size-3" />
                            <span>Cancel</span>
                          </Button>
                          <Button
                            variant="primary"
                            size="xs"
                            disabled={labelBusy || !editLabelName.trim()}
                            onClick={() => void handleSaveEditLabel(label.id)}
                          >
                            <Check className="size-3" />
                            <span>Save</span>
                          </Button>
                        </div>
                      </div>
                    </div>
                  );
                }

                return (
                  <div
                    key={label.id}
                    className="flex flex-wrap items-center justify-between gap-3 px-3.5 py-2.5"
                  >
                    <div className="flex min-w-0 flex-1 flex-wrap items-center gap-3">
                      <LabelChip
                        name={label.name}
                        color={label.color}
                        description={label.description}
                        size="md"
                      />
                      {label.description ? (
                        <span className="truncate text-xs text-foreground-muted">
                          {label.description}
                        </span>
                      ) : null}
                    </div>

                    <div className="flex shrink-0 items-center gap-1">
                      <Button
                        variant="ghost"
                        size="xs"
                        onClick={() => startEditLabel(label)}
                        aria-label={`Edit ${label.name}`}
                      >
                        <Pencil className="size-3.5" />
                      </Button>
                      <Button
                        variant="ghost"
                        size="xs"
                        onClick={() => void handleDeleteLabel(label.id)}
                        aria-label={`Delete ${label.name}`}
                      >
                        <Trash2 className="size-3.5 text-foreground-danger" />
                      </Button>
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </div>
      </section>

      {/* 4. Danger Zone Card */}
      <section className="tngl-card overflow-hidden border-foreground-danger/35">
        <div className="border-b border-foreground-danger/25 bg-background-danger-subtle/50 px-5 py-3">
          <h2 className="flex items-center gap-1.5 text-sm font-semibold text-foreground-danger">
            <AlertTriangle className="size-4" />
            <span>Danger zone</span>
          </h2>
        </div>

        <div className="flex flex-col gap-3 p-5 sm:flex-row sm:items-center sm:justify-between">
          <div>
            <div className="text-xs font-semibold text-foreground-default">
              Delete this repository
            </div>
            <p className="mt-0.5 text-xs text-foreground-muted">
              Permanently delete{" "}
              <span className="font-mono font-medium text-foreground-default">
                {expectedDeleteText}
              </span>
              , its git data, issues, pull requests, and collaborators. This
              cannot be undone.
            </p>
          </div>

          <Button
            variant="danger"
            size="sm"
            className="shrink-0 self-start sm:self-center"
            onClick={() => {
              setDeleteConfirm("");
              setDeleteError(null);
              setDeleteOpen(true);
            }}
          >
            Delete repository
          </Button>
        </div>
      </section>

      {/* Delete Confirmation Modal */}
      <Modal
        open={deleteOpen}
        onClose={() => !deleteBusy && setDeleteOpen(false)}
        title="Delete repository"
        description="This action permanently destroys the repository and all associated data."
        size="sm"
        footer={
          <>
            <Button
              variant="default"
              size="sm"
              disabled={deleteBusy}
              onClick={() => setDeleteOpen(false)}
            >
              Cancel
            </Button>
            <Button
              variant="danger"
              size="sm"
              disabled={deleteBusy || deleteConfirm !== expectedDeleteText}
              onClick={() => void handleDeleteRepo()}
            >
              {deleteBusy ? "Deleting..." : "Delete permanently"}
            </Button>
          </>
        }
      >
        <div className="space-y-3">
          <p className="text-xs text-foreground-muted">
            To confirm, type{" "}
            <code className="rounded border border-border-default bg-background-subtle px-1.5 py-0.5 font-mono text-foreground-default">
              {expectedDeleteText}
            </code>{" "}
            below:
          </p>
          <Input
            value={deleteConfirm}
            onChange={(e) => setDeleteConfirm(e.target.value)}
            placeholder={expectedDeleteText}
            disabled={deleteBusy}
            autoFocus
            className="font-mono text-xs"
          />
          {deleteError ? (
            <p className="rounded-md border border-foreground-danger/30 bg-background-danger-subtle px-2.5 py-1.5 text-xs text-foreground-danger">
              {deleteError}
            </p>
          ) : null}
        </div>
      </Modal>
    </div>
  );
}
