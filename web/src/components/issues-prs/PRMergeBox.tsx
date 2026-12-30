import { useState } from "react";
import {
  AlertTriangle,
  CheckCircle2,
  GitCommitHorizontal,
  GitMerge,
  GitPullRequestClosed,
  Loader2,
  ShieldAlert,
} from "lucide-react";
import {
  Avatar,
  Button,
  Input,
  Modal,
  RelativeTime,
  Textarea,
} from "~/components/ui";
import { api } from "~/lib/api";
import { ApiError } from "~/lib/api/client";
import type { BaseBranchRules, PRDiffResponse } from "~/lib/types/api";
import type { MergeStrategy, PullRequest } from "~/lib/types/pull";
import { AppLink } from "./AppLink";

export interface PRMergeBoxProps {
  owner: string;
  repo: string;
  pull: PullRequest;
  mergeable: boolean;
  /** Undefined when the diff did not load, so the list is unknown. */
  conflictFiles?: string[];
  mergeBlockedReason?: PRDiffResponse["merge_blocked_reason"];
  canWrite: boolean;
  viewerIsOwner?: boolean;
  baseBranchRules?: BaseBranchRules;
  onMerged: (updated: PullRequest) => void;
}

const STRATEGIES: Array<{
  value: MergeStrategy;
  label: string;
  description: string;
}> = [
  {
    value: "merge",
    label: "Merge commit",
    description:
      "Create a merge commit preserving all commits from the head branch.",
  },
  {
    value: "squash",
    label: "Squash and merge",
    description: "Combine all commits into a single commit on the base branch.",
  },
  {
    value: "rebase",
    label: "Rebase and merge",
    description: "Replay commits from the head branch onto the base branch.",
  },
];

export function PRMergeBox({
  owner,
  repo,
  pull,
  mergeable,
  conflictFiles,
  mergeBlockedReason,
  canWrite,
  viewerIsOwner = false,
  baseBranchRules,
  onMerged,
}: PRMergeBoxProps) {
  const linearOnly = Boolean(baseBranchRules?.require_linear_history);
  const updatesRestricted = Boolean(baseBranchRules?.restrict_updates);
  const [chosenStrategy, setStrategy] = useState<MergeStrategy>("merge");
  // Linear history forbids merge commits, so fall back to squash.
  const strategy: MergeStrategy =
    linearOnly && chosenStrategy === "merge" ? "squash" : chosenStrategy;
  const [commitTitle, setCommitTitle] = useState(
    `${pull.title} (#${pull.number})`,
  );
  const [commitMessage, setCommitMessage] = useState("");
  const [deleteBranch, setDeleteBranch] = useState(false);
  const [showCommitFields, setShowCommitFields] = useState(false);
  const [merging, setMerging] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [confirmBypass, setConfirmBypass] = useState(false);

  const isSameRepo =
    pull.head_repo_owner === owner && pull.head_repo_name === repo;

  if (pull.state === "merged") {
    const shortSha = pull.merge_commit_sha
      ? pull.merge_commit_sha.slice(0, 7)
      : null;
    return (
      <div className="tngl-card border-foreground-pull-branch/30 bg-background-info-subtle/35 p-4">
        <div className="flex flex-wrap items-center gap-2.5 text-[13px]">
          <span className="inline-flex size-7 shrink-0 items-center justify-center rounded-full bg-foreground-pull-branch/15 text-foreground-pull-branch">
            <GitMerge className="size-4" />
          </span>
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-1.5 font-medium text-foreground-default">
              {pull.merged_by ? (
                <AppLink
                  href={`/${pull.merged_by.username}`}
                  className="inline-flex items-center gap-1.5 hover:text-foreground-info"
                >
                  <Avatar
                    username={pull.merged_by.username}
                    name={pull.merged_by.display_name}
                    size="xs"
                  />
                  <span>
                    {pull.merged_by.display_name || pull.merged_by.username}
                  </span>
                </AppLink>
              ) : (
                <span>Pull request</span>
              )}
              <span className="font-normal text-foreground-muted">
                merged into
              </span>
              <span className="rounded border border-foreground-target-branch/25 bg-foreground-target-branch/10 px-1.5 py-0.5 font-mono text-xs text-foreground-target-branch">
                {pull.base_branch}
              </span>
              {pull.merge_strategy ? (
                <span className="font-normal text-foreground-muted">
                  via{" "}
                  <span className="font-mono text-xs text-foreground-default">
                    {pull.merge_strategy}
                  </span>
                </span>
              ) : null}
              {shortSha && pull.merge_commit_sha ? (
                <AppLink
                  href={`/${owner}/${repo}/commit/${pull.merge_commit_sha}`}
                  className="inline-flex items-center gap-1 rounded border border-border-default bg-background-default px-1.5 py-0.5 font-mono text-xs text-foreground-info hover:underline"
                >
                  <GitCommitHorizontal className="size-3" />
                  {shortSha}
                </AppLink>
              ) : null}
              {pull.merged_at ? (
                <span className="font-normal text-foreground-subtle">
                  · <RelativeTime date={pull.merged_at} />
                </span>
              ) : null}
            </div>
            {pull.approvals_bypassed_by ? (
              <p className="mt-1.5 flex items-center gap-1.5 text-xs text-foreground-warning">
                <ShieldAlert className="size-3.5 shrink-0" />
                <span>
                  Merged without required approvals by{" "}
                  <AppLink
                    href={`/${pull.approvals_bypassed_by.username}`}
                    className="font-medium hover:underline"
                  >
                    @{pull.approvals_bypassed_by.username}
                  </AppLink>
                </span>
              </p>
            ) : null}
          </div>
        </div>
      </div>
    );
  }

  if (pull.state === "closed") {
    return (
      <div className="tngl-card bg-background-subtle p-4">
        <div className="flex items-center gap-2.5 text-[13px] text-foreground-muted">
          <span className="inline-flex size-7 shrink-0 items-center justify-center rounded-full bg-background-danger-subtle text-foreground-danger">
            <GitPullRequestClosed className="size-4" />
          </span>
          <div>
            <span className="font-medium text-foreground-default">
              Pull request closed
            </span>{" "}
            without merging
            {pull.closed_at ? (
              <span className="text-foreground-subtle">
                {" "}
                · <RelativeTime date={pull.closed_at} />
              </span>
            ) : null}
          </div>
        </div>
      </div>
    );
  }

  const approval = pull.approval_status;
  const approvalsBlocking = Boolean(approval?.required && !approval.satisfied);
  const canBypass = approvalsBlocking && viewerIsOwner;

  const handleMerge = async (bypass = false) => {
    if (!canWrite || !mergeable || merging || updatesRestricted) return;
    if (approvalsBlocking && !bypass) return;
    setMerging(true);
    setError(null);
    try {
      const res = await api.pulls.merge(owner, repo, pull.number, {
        strategy,
        commit_title:
          strategy !== "rebase" && commitTitle.trim()
            ? commitTitle.trim()
            : undefined,
        commit_message:
          strategy !== "rebase" && commitMessage.trim()
            ? commitMessage.trim()
            : undefined,
        delete_branch: isSameRepo ? deleteBranch : false,
        bypass_approvals: bypass ? true : undefined,
      });
      onMerged(res.pull);
    } catch (err) {
      setError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : "Failed to merge pull request",
      );
    } finally {
      setMerging(false);
      setConfirmBypass(false);
    }
  };

  // No conflict files on a branch that cannot merge means the server cannot
  // merge it at all, for example without shared history.
  const cannotMergeHere = !mergeable && conflictFiles?.length === 0;
  // Gitly refuses this merge on purpose, so resolving conflicts would not help.
  const authorAccessLost =
    !mergeable && mergeBlockedReason === "author_access_lost";

  const baseBranch = (
    <code className="font-mono text-foreground-target-branch">
      {pull.base_branch}
    </code>
  );
  let blockedTitle = "Merge conflicts detected";
  let blockedBody = (
    <>Resolve conflicts in the head branch before merging into {baseBranch}.</>
  );
  if (authorAccessLost) {
    blockedTitle = "Can't be merged here";
    blockedBody = (
      <>
        The pull request author can no longer read the head repository or the
        base repository, so Gitly will not merge it.
      </>
    );
  } else if (cannotMergeHere) {
    blockedTitle = "Can't be merged here";
    blockedBody = (
      <>
        Gitly can't merge this branch into {baseBranch}. The branches may share
        no history, or the change may be too large.
        {canWrite ? " Merge it locally and push the result." : null}
      </>
    );
  }

  const activeStrategy =
    STRATEGIES.find((s) => s.value === strategy) ?? STRATEGIES[0];

  return (
    <div className="tngl-card overflow-hidden">
      {/* Live mergeability status header */}
      <div className="flex items-start gap-3 border-b border-border-default bg-background-subtle px-4 py-3">
        {mergeable ? (
          <>
            <span className="mt-0.5 inline-flex size-6 shrink-0 items-center justify-center rounded-full bg-background-success-subtle text-foreground-success">
              <CheckCircle2 className="size-4" />
            </span>
            <div className="min-w-0 flex-1">
              <div className="text-[13px] font-semibold text-foreground-default">
                Ready to merge
              </div>
              <p className="text-xs text-foreground-muted">
                This branch has no conflicts with{" "}
                <code className="font-mono text-foreground-target-branch">
                  {pull.base_branch}
                </code>
                .
              </p>
            </div>
          </>
        ) : (
          <>
            <span className="mt-0.5 inline-flex size-6 shrink-0 items-center justify-center rounded-full bg-background-danger-subtle text-foreground-danger">
              <AlertTriangle className="size-4" />
            </span>
            <div className="min-w-0 flex-1">
              <div className="text-[13px] font-semibold text-foreground-danger">
                {blockedTitle}
              </div>
              <p className="text-xs text-foreground-muted">{blockedBody}</p>
              {!authorAccessLost && conflictFiles && conflictFiles.length > 0 ? (
                <div className="mt-2 flex flex-wrap gap-1.5">
                  {conflictFiles.map((file) => (
                    <span
                      key={file}
                      className="rounded border border-foreground-danger/25 bg-background-danger-subtle px-2 py-0.5 font-mono text-[11px] text-foreground-danger"
                    >
                      {file}
                    </span>
                  ))}
                </div>
              ) : null}
            </div>
          </>
        )}
      </div>

      {approval?.required ? (
        <div
          className={[
            "flex items-start gap-3 border-b border-border-default px-4 py-2.5 text-xs",
            approval.satisfied
              ? "bg-background-success-subtle/40"
              : "bg-background-warning-subtle/40",
          ].join(" ")}
        >
          {approval.satisfied ? (
            <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-foreground-success" />
          ) : (
            <ShieldAlert className="mt-0.5 size-4 shrink-0 text-foreground-warning" />
          )}
          <div className="min-w-0 flex-1">
            <div className="font-semibold text-foreground-default">
              {approval.approvals} of {approval.needed} approvals needed
              <span className="font-normal text-foreground-muted">
                {" "}
                ({approval.required_pct}% of {approval.reviewers_count}{" "}
                {approval.reviewers_count === 1 ? "reviewer" : "reviewers"})
              </span>
            </div>
            {approval.reason ? (
              <p className="text-foreground-muted">{approval.reason}</p>
            ) : null}
            {approval.changes_requested > 0 ? (
              <p className="text-foreground-danger">
                {approval.changes_requested}{" "}
                {approval.changes_requested === 1
                  ? "reviewer has"
                  : "reviewers have"}{" "}
                requested changes.
              </p>
            ) : null}
          </div>
        </div>
      ) : null}

      {/* Merge controls */}
      <div className="p-4">
        {canWrite ? (
          <div className="space-y-3.5">
            {/* Strategy selector */}
            <div className="flex flex-wrap items-center gap-1.5">
              {STRATEGIES.map((item) => {
                const active = strategy === item.value;
                return (
                  <button
                    key={item.value}
                    type="button"
                    disabled={
                      merging || (linearOnly && item.value === "merge")
                    }
                    onClick={() => setStrategy(item.value)}
                    className={[
                      "rounded-md border px-2.5 py-1.5 text-xs font-medium transition-colors cursor-pointer disabled:cursor-not-allowed disabled:opacity-50",
                      active
                        ? "border-foreground-default bg-background-inset text-foreground-default"
                        : "border-border-default bg-background-default text-foreground-muted hover:border-border-strong hover:text-foreground-default",
                    ].join(" ")}
                  >
                    {item.label}
                  </button>
                );
              })}
            </div>

            <p className="text-xs text-foreground-subtle">
              {activeStrategy.description}
            </p>

            {linearOnly ? (
              <p className="text-xs text-foreground-muted">
                This branch requires linear history, so merge commits are
                disabled. Use squash or rebase.
              </p>
            ) : null}
            {updatesRestricted ? (
              <p className="flex items-start gap-1.5 text-xs text-foreground-warning">
                <ShieldAlert className="mt-0.5 size-3.5 shrink-0" />
                <span>
                  This branch is protected: only users with bypass permission
                  can update it.
                </span>
              </p>
            ) : null}

            {/* Optional commit title/message for merge & squash */}
            {strategy !== "rebase" ? (
              <div>
                <button
                  type="button"
                  onClick={() => setShowCommitFields((v) => !v)}
                  className="text-xs font-medium text-foreground-info hover:underline cursor-pointer"
                >
                  {showCommitFields
                    ? "Hide commit message options"
                    : "Customize commit title & message"}
                </button>
                {showCommitFields ? (
                  <div className="mt-2.5 space-y-2">
                    <div>
                      <label
                        htmlFor="pr-merge-title"
                        className="mb-1 block text-xs font-medium text-foreground-muted"
                      >
                        Commit title
                      </label>
                      <Input
                        id="pr-merge-title"
                        value={commitTitle}
                        onChange={(e) => setCommitTitle(e.target.value)}
                        disabled={merging}
                        placeholder={`${pull.title} (#${pull.number})`}
                      />
                    </div>
                    <div>
                      <label
                        htmlFor="pr-merge-message"
                        className="mb-1 block text-xs font-medium text-foreground-muted"
                      >
                        Extended description (optional)
                      </label>
                      <Textarea
                        id="pr-merge-message"
                        rows={3}
                        value={commitMessage}
                        onChange={(e) => setCommitMessage(e.target.value)}
                        disabled={merging}
                        placeholder="Add an optional extended commit description..."
                      />
                    </div>
                  </div>
                ) : null}
              </div>
            ) : null}

            {error ? (
              <div className="flex items-start gap-2 rounded-md border border-foreground-danger/30 bg-background-danger-subtle px-3 py-2 text-xs text-foreground-danger">
                <ShieldAlert className="mt-0.5 size-3.5 shrink-0" />
                <span>{error}</span>
              </div>
            ) : null}

            <div className="flex flex-wrap items-center justify-between gap-3 pt-1">
              {isSameRepo ? (
                <label className="inline-flex items-center gap-2 text-xs text-foreground-muted cursor-pointer select-none">
                  <input
                    type="checkbox"
                    checked={deleteBranch}
                    onChange={(e) => setDeleteBranch(e.target.checked)}
                    disabled={merging}
                    className="size-3.5 rounded border-border-strong accent-background-info-emphasis"
                  />
                  <span>
                    Delete head branch{" "}
                    <code className="font-mono text-[11px] text-foreground-pull-branch">
                      {pull.head_branch}
                    </code>
                  </span>
                </label>
              ) : (
                <span className="text-xs text-foreground-subtle">
                  Cross-fork branch{" "}
                  <code className="font-mono text-[11px] text-foreground-pull-branch">
                    {pull.head_repo_owner}:{pull.head_branch}
                  </code>
                </span>
              )}

              <Button
                variant="success"
                size="md"
                disabled={
                  !mergeable || merging || approvalsBlocking || updatesRestricted
                }
                onClick={() => void handleMerge()}
              >
                {merging ? (
                  <>
                    <Loader2 className="size-3.5 animate-spin" />
                    <span>Merging…</span>
                  </>
                ) : (
                  <>
                    <GitMerge className="size-3.5" />
                    <span>{activeStrategy.label}</span>
                  </>
                )}
              </Button>
            </div>

            {canBypass ? (
              <div className="flex justify-end">
                <Button
                  variant="danger"
                  size="sm"
                  disabled={!mergeable || merging || updatesRestricted}
                  onClick={() => setConfirmBypass(true)}
                >
                  <ShieldAlert className="size-3.5" />
                  <span>Merge without required approvals</span>
                </Button>
              </div>
            ) : null}
          </div>
        ) : (
          <div className="text-xs text-foreground-muted">
            Only repository maintainers with write access can merge this pull
            request.
          </div>
        )}
      </div>

      <Modal
        open={confirmBypass}
        onClose={() => setConfirmBypass(false)}
        title="Merge without required approvals?"
        description="This pull request does not have enough approvals. As the repository owner you can merge it anyway."
        size="sm"
        footer={
          <>
            <Button
              size="sm"
              variant="default"
              disabled={merging}
              onClick={() => setConfirmBypass(false)}
            >
              Cancel
            </Button>
            <Button
              size="sm"
              variant="danger"
              disabled={merging}
              onClick={() => void handleMerge(true)}
            >
              {merging ? "Merging…" : "Merge anyway"}
            </Button>
          </>
        }
      >
        <p className="text-xs text-foreground-muted">{approval?.reason}</p>
      </Modal>
    </div>
  );
}
