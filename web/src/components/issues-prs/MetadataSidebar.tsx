import { useEffect, useMemo, useRef, useState } from "react";
import {
  AlertCircle,
  Check,
  Loader2,
  Search,
  Settings2,
  Tag,
  UserCheck,
  Users,
  X,
} from "lucide-react";
import { Avatar, LabelChip } from "~/components/ui";
import { api, ApiError } from "~/lib/api";
import type { Collaborator, Label, PRReviewer, User } from "~/lib/types";
import { AppLink } from "./AppLink";

export interface MetadataSidebarProps {
  availableLabels: Label[];
  selectedLabels: Label[];
  onChangeLabels?: (labelIds: number[]) => Promise<void> | void;
  selectedAssignees: User[];
  onChangeAssignees?: (
    userIds: number[],
    users: User[],
  ) => Promise<void> | void;
  reviewers?: PRReviewer[];
  reviewerCandidates?: User[];
  onChangeReviewers?: (userIds: number[]) => Promise<void> | void;
  repoOwner?: User;
  collaborators?: Collaborator[];
  currentUser?: User | null;
  viewerCanWrite?: boolean;
  canEdit?: boolean;
  className?: string;
}

const REVIEWER_STATE: Record<
  PRReviewer["state"],
  { label: string; className: string }
> = {
  approved: {
    label: "Approved",
    className: "bg-background-success-subtle text-foreground-success",
  },
  changes_requested: {
    label: "Changes requested",
    className: "bg-background-danger-subtle text-foreground-danger",
  },
  pending: {
    label: "Pending",
    className: "bg-background-inset text-foreground-muted",
  },
};

export function MetadataSidebar({
  availableLabels,
  selectedLabels,
  onChangeLabels,
  selectedAssignees,
  onChangeAssignees,
  reviewers,
  reviewerCandidates = [],
  onChangeReviewers,
  repoOwner,
  collaborators = [],
  currentUser,
  viewerCanWrite = false,
  canEdit = false,
  className = "",
}: MetadataSidebarProps) {
  const [openPopover, setOpenPopover] = useState<
    "labels" | "assignees" | "reviewers" | null
  >(null);
  const [labelSearch, setLabelSearch] = useState("");
  const [assigneeSearch, setAssigneeSearch] = useState("");
  const [searchedUsers, setSearchedUsers] = useState<User[]>([]);
  const [searchingUsers, setSearchingUsers] = useState(false);
  const [savingLabels, setSavingLabels] = useState(false);
  const [savingAssignees, setSavingAssignees] = useState(false);
  const [savingReviewers, setSavingReviewers] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const labelsRef = useRef<HTMLDivElement>(null);
  const assigneesRef = useRef<HTMLDivElement>(null);
  const reviewersRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!openPopover) return;

    const handlePointerDown = (event: MouseEvent) => {
      const target = event.target as Node;
      if (
        openPopover === "labels" &&
        labelsRef.current &&
        !labelsRef.current.contains(target)
      ) {
        setOpenPopover(null);
      }
      if (
        openPopover === "assignees" &&
        assigneesRef.current &&
        !assigneesRef.current.contains(target)
      ) {
        setOpenPopover(null);
      }
      if (
        openPopover === "reviewers" &&
        reviewersRef.current &&
        !reviewersRef.current.contains(target)
      ) {
        setOpenPopover(null);
      }
    };

    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        setOpenPopover(null);
      }
    };

    document.addEventListener("mousedown", handlePointerDown);
    document.addEventListener("keydown", handleKeyDown);
    return () => {
      document.removeEventListener("mousedown", handlePointerDown);
      document.removeEventListener("keydown", handleKeyDown);
    };
  }, [openPopover]);

  useEffect(() => {
    if (openPopover !== "assignees" || !canEdit || !currentUser) return;
    const q = assigneeSearch.trim();
    if (!q) {
      setSearchedUsers([]);
      setSearchingUsers(false);
      return;
    }

    let cancelled = false;
    const controller = new AbortController();
    setSearchingUsers(true);

    const timer = window.setTimeout(async () => {
      try {
        const res = await api.user.searchUsers(q, {
          signal: controller.signal,
        });
        if (!cancelled) {
          setSearchedUsers(res.users ?? []);
        }
      } catch {
        if (!cancelled) {
          setSearchedUsers([]);
        }
      } finally {
        if (!cancelled) {
          setSearchingUsers(false);
        }
      }
    }, 180);

    return () => {
      cancelled = true;
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [assigneeSearch, openPopover, canEdit, currentUser]);

  const selectedLabelIds = useMemo(
    () => new Set(selectedLabels.map((l) => l.id)),
    [selectedLabels],
  );

  const selectedAssigneeIds = useMemo(
    () => new Set(selectedAssignees.map((u) => u.id)),
    [selectedAssignees],
  );

  const filteredLabels = useMemo(() => {
    const q = labelSearch.trim().toLowerCase();
    if (!q) return availableLabels;
    return availableLabels.filter(
      (label) =>
        label.name.toLowerCase().includes(q) ||
        label.description.toLowerCase().includes(q),
    );
  }, [availableLabels, labelSearch]);

  const candidateAssignees = useMemo(() => {
    const map = new Map<number, User>();
    for (const user of selectedAssignees) {
      map.set(user.id, user);
    }
    if (repoOwner) {
      map.set(repoOwner.id, repoOwner);
    }
    if (currentUser) {
      map.set(currentUser.id, currentUser);
    }
    for (const collab of collaborators) {
      map.set(collab.user.id, collab.user);
    }
    for (const user of searchedUsers) {
      map.set(user.id, user);
    }

    const q = assigneeSearch.trim().toLowerCase();
    const list = Array.from(map.values());
    if (!q) return list;
    return list.filter(
      (u) =>
        u.username.toLowerCase().includes(q) ||
        u.display_name.toLowerCase().includes(q),
    );
  }, [
    selectedAssignees,
    repoOwner,
    currentUser,
    collaborators,
    searchedUsers,
    assigneeSearch,
  ]);

  const handleToggleLabel = async (labelId: number) => {
    if (!onChangeLabels || savingLabels) return;
    const nextIds = selectedLabelIds.has(labelId)
      ? selectedLabels.filter((l) => l.id !== labelId).map((l) => l.id)
      : [...selectedLabels.map((l) => l.id), labelId];

    setSavingLabels(true);
    setError(null);
    try {
      await onChangeLabels(nextIds);
    } catch (err) {
      setError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : "Failed to update labels",
      );
    } finally {
      setSavingLabels(false);
    }
  };

  const handleToggleAssignee = async (user: User) => {
    if (!onChangeAssignees || savingAssignees) return;
    const nextUsers = selectedAssigneeIds.has(user.id)
      ? selectedAssignees.filter((u) => u.id !== user.id)
      : [...selectedAssignees, user];
    const nextIds = nextUsers.map((u) => u.id);

    setSavingAssignees(true);
    setError(null);
    try {
      await onChangeAssignees(nextIds, nextUsers);
    } catch (err) {
      setError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : "Failed to update assignees",
      );
    } finally {
      setSavingAssignees(false);
    }
  };

  // Current reviewers stay in the picker so ineligible ones can be removed.
  const pickerReviewers = (() => {
    const map = new Map<number, User>();
    for (const u of reviewerCandidates) map.set(u.id, u);
    for (const r of reviewers ?? []) {
      if (!map.has(r.user.id)) map.set(r.user.id, r.user);
    }
    return Array.from(map.values());
  })();
  const REVIEWED_LOCK_HINT =
    "Only users with write access can remove a reviewer who has already reviewed";
  const isLockedReviewer = (userId: number) => {
    const r = reviewers?.find((x) => x.user.id === userId);
    return Boolean(
      r &&
      !viewerCanWrite &&
      (r.state === "approved" || r.state === "changes_requested"),
    );
  };

  const handleToggleReviewer = async (user: User) => {
    if (!onChangeReviewers || savingReviewers || !reviewers) return;
    if (isLockedReviewer(user.id)) return;
    const currentIds = reviewers.map((r) => r.user.id);
    const nextIds = currentIds.includes(user.id)
      ? currentIds.filter((id) => id !== user.id)
      : [...currentIds, user.id];

    setSavingReviewers(true);
    setError(null);
    try {
      await onChangeReviewers(nextIds);
    } catch (err) {
      setError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : "Failed to update reviewers",
      );
    } finally {
      setSavingReviewers(false);
    }
  };

  return (
    <aside
      className={["tngl-card divide-y divide-border-default", className]
        .filter(Boolean)
        .join(" ")}
    >
      {/* Labels Section */}
      <div ref={labelsRef} className="relative p-3.5">
        <div className="mb-2.5 flex items-center justify-between gap-2">
          <span className="inline-flex items-center gap-1.5 text-xs font-semibold text-foreground-default">
            <Tag className="size-3.5 text-foreground-subtle" />
            Labels
          </span>
          {canEdit && onChangeLabels ? (
            <button
              type="button"
              onClick={() => {
                setLabelSearch("");
                setOpenPopover((prev) => (prev === "labels" ? null : "labels"));
              }}
              aria-expanded={openPopover === "labels"}
              aria-label="Edit labels"
              className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] font-medium text-foreground-muted transition-colors hover:bg-background-inset hover:text-foreground-default cursor-pointer"
            >
              {savingLabels ? (
                <Loader2 className="size-3 animate-spin" />
              ) : (
                <Settings2 className="size-3" />
              )}
              <span>Edit</span>
            </button>
          ) : null}
        </div>

        {selectedLabels.length > 0 ? (
          <div className="flex flex-wrap gap-1.5">
            {selectedLabels.map((label) => (
              <LabelChip
                key={label.id}
                name={label.name}
                color={label.color}
                description={label.description}
                onRemove={
                  canEdit && onChangeLabels
                    ? () => void handleToggleLabel(label.id)
                    : undefined
                }
              />
            ))}
          </div>
        ) : (
          <p className="text-xs text-foreground-subtle">None yet</p>
        )}

        {openPopover === "labels" && canEdit && onChangeLabels ? (
          <div className="tngl-card absolute left-0 right-0 top-full z-30 mt-1.5 shadow-lg overflow-hidden">
            <div className="flex items-center justify-between border-b border-border-default bg-background-subtle px-2.5 py-1.5">
              <span className="text-[11px] font-semibold text-foreground-muted">
                Apply labels
              </span>
              <button
                type="button"
                onClick={() => setOpenPopover(null)}
                className="rounded p-0.5 text-foreground-subtle hover:bg-background-inset hover:text-foreground-default cursor-pointer"
                aria-label="Close label picker"
              >
                <X className="size-3" />
              </button>
            </div>
            <div className="border-b border-border-default p-2">
              <div className="relative">
                <Search className="pointer-events-none absolute left-2 top-1/2 size-3 -translate-y-1/2 text-foreground-subtle" />
                <input
                  type="text"
                  value={labelSearch}
                  onChange={(e) => setLabelSearch(e.target.value)}
                  placeholder="Filter labels..."
                  autoFocus
                  className="h-7 w-full rounded border border-border-default bg-background-subtle pl-7 pr-2 text-xs text-foreground-default placeholder:text-foreground-placeholder focus:border-border-focus focus:bg-background-default focus:outline-none"
                />
              </div>
            </div>
            <div className="max-h-56 overflow-y-auto p-1">
              {filteredLabels.length === 0 ? (
                <div className="px-2.5 py-3 text-center text-xs text-foreground-subtle">
                  {availableLabels.length === 0
                    ? "No labels configured for this repository."
                    : "No matching labels."}
                </div>
              ) : (
                filteredLabels.map((label) => {
                  const active = selectedLabelIds.has(label.id);
                  const hex = label.color.replace(/^#/, "");
                  return (
                    <button
                      key={label.id}
                      type="button"
                      disabled={savingLabels}
                      onClick={() => void handleToggleLabel(label.id)}
                      className="flex w-full items-start gap-2 rounded px-2 py-1.5 text-left text-xs transition-colors hover:bg-background-subtle disabled:opacity-50 cursor-pointer"
                    >
                      <span className="mt-0.5 flex size-3.5 shrink-0 items-center justify-center">
                        {active ? (
                          <Check className="size-3.5 text-foreground-info" />
                        ) : null}
                      </span>
                      <span
                        className="mt-1 size-2.5 shrink-0 rounded-full ring-1 ring-inset ring-black/15"
                        style={{ backgroundColor: `#${hex}` }}
                      />
                      <span className="min-w-0 flex-1">
                        <span className="block truncate font-medium text-foreground-default">
                          {label.name}
                        </span>
                        {label.description ? (
                          <span className="block truncate text-[11px] text-foreground-subtle">
                            {label.description}
                          </span>
                        ) : null}
                      </span>
                    </button>
                  );
                })
              )}
            </div>
          </div>
        ) : null}
      </div>

      {/* Assignees Section */}
      <div ref={assigneesRef} className="relative p-3.5">
        <div className="mb-2.5 flex items-center justify-between gap-2">
          <span className="inline-flex items-center gap-1.5 text-xs font-semibold text-foreground-default">
            <Users className="size-3.5 text-foreground-subtle" />
            Assignees
          </span>
          {canEdit && onChangeAssignees ? (
            <button
              type="button"
              onClick={() => {
                setAssigneeSearch("");
                setOpenPopover((prev) =>
                  prev === "assignees" ? null : "assignees",
                );
              }}
              aria-expanded={openPopover === "assignees"}
              aria-label="Edit assignees"
              className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] font-medium text-foreground-muted transition-colors hover:bg-background-inset hover:text-foreground-default cursor-pointer"
            >
              {savingAssignees ? (
                <Loader2 className="size-3 animate-spin" />
              ) : (
                <Settings2 className="size-3" />
              )}
              <span>Edit</span>
            </button>
          ) : null}
        </div>

        {selectedAssignees.length > 0 ? (
          <ul className="space-y-2">
            {selectedAssignees.map((user) => (
              <li
                key={user.id}
                className="flex items-center justify-between gap-2 text-xs"
              >
                <AppLink
                  href={`/${user.username}`}
                  className="flex min-w-0 items-center gap-2 text-foreground-default hover:text-foreground-info"
                >
                  <Avatar
                    username={user.username}
                    src={user.avatar_url}
                    name={user.display_name}
                    size="sm"
                  />
                  <span className="truncate font-medium">
                    {user.display_name || user.username}
                  </span>
                </AppLink>
                {canEdit && onChangeAssignees ? (
                  <button
                    type="button"
                    disabled={savingAssignees}
                    onClick={() => void handleToggleAssignee(user)}
                    aria-label={`Unassign ${user.username}`}
                    className="rounded p-0.5 text-foreground-subtle hover:bg-background-inset hover:text-foreground-default cursor-pointer"
                  >
                    <X className="size-3" />
                  </button>
                ) : null}
              </li>
            ))}
          </ul>
        ) : (
          <div className="flex items-center justify-between gap-2">
            <p className="text-xs text-foreground-subtle">No one assigned</p>
            {canEdit && onChangeAssignees && currentUser ? (
              <button
                type="button"
                disabled={savingAssignees}
                onClick={() => void handleToggleAssignee(currentUser)}
                className="text-[11px] font-medium text-foreground-info hover:underline cursor-pointer"
              >
                Assign yourself
              </button>
            ) : null}
          </div>
        )}

        {openPopover === "assignees" && canEdit && onChangeAssignees ? (
          <div className="tngl-card absolute left-0 right-0 top-full z-30 mt-1.5 shadow-lg overflow-hidden">
            <div className="flex items-center justify-between border-b border-border-default bg-background-subtle px-2.5 py-1.5">
              <span className="text-[11px] font-semibold text-foreground-muted">
                Assign people
              </span>
              <button
                type="button"
                onClick={() => setOpenPopover(null)}
                className="rounded p-0.5 text-foreground-subtle hover:bg-background-inset hover:text-foreground-default cursor-pointer"
                aria-label="Close assignee picker"
              >
                <X className="size-3" />
              </button>
            </div>
            <div className="border-b border-border-default p-2">
              <div className="relative">
                <Search className="pointer-events-none absolute left-2 top-1/2 size-3 -translate-y-1/2 text-foreground-subtle" />
                <input
                  type="text"
                  value={assigneeSearch}
                  onChange={(e) => setAssigneeSearch(e.target.value)}
                  placeholder="Search users..."
                  autoFocus
                  className="h-7 w-full rounded border border-border-default bg-background-subtle pl-7 pr-6 text-xs text-foreground-default placeholder:text-foreground-placeholder focus:border-border-focus focus:bg-background-default focus:outline-none"
                />
                {searchingUsers ? (
                  <Loader2 className="absolute right-2 top-1/2 size-3 -translate-y-1/2 animate-spin text-foreground-subtle" />
                ) : null}
              </div>
            </div>
            <div className="max-h-56 overflow-y-auto p-1">
              {candidateAssignees.length === 0 ? (
                <div className="px-2.5 py-3 text-center text-xs text-foreground-subtle">
                  {searchingUsers ? "Searching..." : "No matching users."}
                </div>
              ) : (
                candidateAssignees.map((user) => {
                  const active = selectedAssigneeIds.has(user.id);
                  return (
                    <button
                      key={user.id}
                      type="button"
                      disabled={savingAssignees}
                      onClick={() => void handleToggleAssignee(user)}
                      className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs transition-colors hover:bg-background-subtle disabled:opacity-50 cursor-pointer"
                    >
                      <span className="flex size-3.5 shrink-0 items-center justify-center">
                        {active ? (
                          <Check className="size-3.5 text-foreground-info" />
                        ) : null}
                      </span>
                      <Avatar
                        username={user.username}
                        src={user.avatar_url}
                        name={user.display_name}
                        size="xs"
                      />
                      <span className="min-w-0 flex-1 truncate">
                        <span className="font-medium text-foreground-default">
                          {user.display_name || user.username}
                        </span>{" "}
                        <span className="font-mono text-[11px] text-foreground-subtle">
                          @{user.username}
                        </span>
                      </span>
                    </button>
                  );
                })
              )}
            </div>
          </div>
        ) : null}
      </div>

      {/* Reviewers Section */}
      {reviewers ? (
        <div ref={reviewersRef} className="relative p-3.5">
          <div className="mb-2.5 flex items-center justify-between gap-2">
            <span className="inline-flex items-center gap-1.5 text-xs font-semibold text-foreground-default">
              <UserCheck className="size-3.5 text-foreground-subtle" />
              Reviewers
            </span>
            {canEdit && onChangeReviewers ? (
              <button
                type="button"
                onClick={() =>
                  setOpenPopover((prev) =>
                    prev === "reviewers" ? null : "reviewers",
                  )
                }
                aria-expanded={openPopover === "reviewers"}
                aria-label="Edit reviewers"
                className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] font-medium text-foreground-muted transition-colors hover:bg-background-inset hover:text-foreground-default cursor-pointer"
              >
                {savingReviewers ? (
                  <Loader2 className="size-3 animate-spin" />
                ) : (
                  <Settings2 className="size-3" />
                )}
                <span>Edit</span>
              </button>
            ) : null}
          </div>

          {reviewers.length > 0 ? (
            <ul className="space-y-2">
              {reviewers.map((reviewer) => {
                const { user } = reviewer;
                const stateMeta = REVIEWER_STATE[reviewer.state];
                return (
                  <li
                    key={user.id}
                    title={
                      reviewer.eligible
                        ? undefined
                        : "No longer counts toward required approvals"
                    }
                    className="flex items-center justify-between gap-2 text-xs"
                  >
                    <AppLink
                      href={`/${user.username}`}
                      className={[
                        "flex min-w-0 items-center gap-2 hover:text-foreground-info",
                        reviewer.eligible
                          ? "text-foreground-default"
                          : "text-foreground-subtle line-through opacity-70",
                      ].join(" ")}
                    >
                      <Avatar
                        username={user.username}
                        src={user.avatar_url}
                        name={user.display_name}
                        size="sm"
                      />
                      <span className="min-w-0">
                        <span className="block truncate font-medium">
                          {user.display_name || user.username}
                        </span>
                        {reviewer.auto_added ? (
                          <span className="block text-[10px] font-normal text-foreground-subtle no-underline">
                            auto-added
                          </span>
                        ) : null}
                      </span>
                    </AppLink>
                    <span
                      className={`shrink-0 rounded-full px-1.5 py-0.5 text-[10px] font-medium ${stateMeta.className}`}
                    >
                      {stateMeta.label}
                    </span>
                  </li>
                );
              })}
            </ul>
          ) : (
            <p className="text-xs text-foreground-subtle">No reviewers</p>
          )}

          {openPopover === "reviewers" && canEdit && onChangeReviewers ? (
            <div className="tngl-card absolute left-0 right-0 top-full z-30 mt-1.5 shadow-lg overflow-hidden">
              <div className="flex items-center justify-between border-b border-border-default bg-background-subtle px-2.5 py-1.5">
                <span className="text-[11px] font-semibold text-foreground-muted">
                  Request reviews
                </span>
                <button
                  type="button"
                  onClick={() => setOpenPopover(null)}
                  className="rounded p-0.5 text-foreground-subtle hover:bg-background-inset hover:text-foreground-default cursor-pointer"
                  aria-label="Close reviewer picker"
                >
                  <X className="size-3" />
                </button>
              </div>
              <div className="max-h-56 overflow-y-auto p-1">
                {pickerReviewers.length === 0 ? (
                  <div className="px-2.5 py-3 text-center text-xs text-foreground-subtle">
                    No eligible reviewers.
                  </div>
                ) : (
                  pickerReviewers.map((user) => {
                    const active = reviewers.some((r) => r.user.id === user.id);
                    const locked = active && isLockedReviewer(user.id);
                    return (
                      <button
                        key={user.id}
                        type="button"
                        disabled={savingReviewers || locked}
                        title={locked ? REVIEWED_LOCK_HINT : undefined}
                        onClick={() => void handleToggleReviewer(user)}
                        className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs transition-colors hover:bg-background-subtle disabled:opacity-50 cursor-pointer"
                      >
                        <span className="flex size-3.5 shrink-0 items-center justify-center">
                          {active ? (
                            <Check className="size-3.5 text-foreground-info" />
                          ) : null}
                        </span>
                        <Avatar
                          username={user.username}
                          src={user.avatar_url}
                          name={user.display_name}
                          size="xs"
                        />
                        <span className="min-w-0 flex-1 truncate">
                          <span className="font-medium text-foreground-default">
                            {user.display_name || user.username}
                          </span>{" "}
                          <span className="font-mono text-[11px] text-foreground-subtle">
                            @{user.username}
                          </span>
                        </span>
                      </button>
                    );
                  })
                )}
              </div>
            </div>
          ) : null}
        </div>
      ) : null}

      {error ? (
        <div className="flex items-start gap-2 bg-background-danger-subtle px-3.5 py-2 text-xs text-foreground-danger">
          <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
          <span>{error}</span>
        </div>
      ) : null}
    </aside>
  );
}
