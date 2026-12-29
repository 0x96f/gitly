import { useState, type FormEvent } from "react";
import { Link } from "@tanstack/react-router";
import { Pencil, ShieldCheck, Trash2, UserPlus, X } from "lucide-react";
import { Avatar, Button, Input, Modal } from "~/components/ui";
import { api } from "~/lib/api";
import { ApiError } from "~/lib/api/client";
import type { BranchInfo } from "~/lib/types/git";
import type { BranchProtection, BranchProtectionRules } from "~/lib/types/repo";

function errorMessage(err: unknown, fallback: string): string {
  return err instanceof ApiError || err instanceof Error
    ? err.message
    : fallback;
}

type RuleKey = keyof BranchProtectionRules;

const RULE_GROUPS: Array<{
  title: string;
  rules: Array<{
    key: RuleKey;
    label: string;
    badge: string;
    description: string;
  }>;
}> = [
  {
    title: "Branch lifecycle",
    rules: [
      {
        key: "restrict_creations",
        label: "Restrict creations",
        badge: "No creation",
        description:
          "Only allow users with bypass permission to create this branch.",
      },
      {
        key: "restrict_updates",
        label: "Restrict updates",
        badge: "No updates",
        description:
          "Only allow users with bypass permission to update this branch, including by merging pull requests.",
      },
      {
        key: "restrict_deletions",
        label: "Restrict deletions",
        badge: "No deletion",
        description:
          "Only allow users with bypass permission to delete this branch.",
      },
      {
        key: "require_linear_history",
        label: "Require linear history",
        badge: "Linear history",
        description:
          "Prevent merge commits from being pushed to this branch. Pull requests must be merged with squash or rebase.",
      },
      {
        key: "block_force_pushes",
        label: "Block force pushes",
        badge: "No force push",
        description:
          "Prevent users with push access from force pushing to this branch. Also blocks deleting it.",
      },
    ],
  },
  {
    title: "Peer review",
    rules: [
      {
        key: "require_pull_request",
        label: "Require a pull request before merging",
        badge: "PR required",
        description:
          "Require all commits to be made to a non-target branch and submitted via a pull request before they can be merged. Also blocks deleting this branch.",
      },
    ],
  },
];

const DEFAULT_RULES: BranchProtectionRules = {
  restrict_creations: false,
  restrict_updates: false,
  restrict_deletions: true,
  require_linear_history: false,
  block_force_pushes: true,
  require_pull_request: true,
};

// Modal to add a protected branch (editing === null) or edit a rule's options.
function RuleModal({
  owner,
  repo,
  open,
  editing,
  branches,
  onClose,
  onSaved,
}: {
  owner: string;
  repo: string;
  open: boolean;
  editing: BranchProtection | null;
  branches: string[];
  onClose: () => void;
  onSaved: (rule: BranchProtection, isNew: boolean) => void;
}) {
  const [branch, setBranch] = useState(editing?.branch ?? "");
  const [rules, setRules] = useState<BranchProtectionRules>(
    editing ? pickRules(editing) : DEFAULT_RULES,
  );
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const anyRule = Object.values(rules).some(Boolean);
  const canSubmit = !busy && anyRule && (editing !== null || branch !== "");

  const submit = async () => {
    if (!canSubmit) return;
    setBusy(true);
    setError(null);
    try {
      if (editing) {
        const res = await api.repos.updateBranchProtection(
          owner,
          repo,
          editing.id,
          rules,
        );
        onSaved(res.branch_protection, false);
      } else {
        const res = await api.repos.createBranchProtection(owner, repo, {
          branch,
          ...rules,
        });
        onSaved(res.branch_protection, true);
      }
    } catch (err) {
      setError(errorMessage(err, "Failed to save rule"));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={editing ? "Edit protected branch" : "Add protected branch"}
      size="lg"
      footer={
        <>
          <Button size="sm" variant="default" disabled={busy} onClick={onClose}>
            Cancel
          </Button>
          <Button
            size="sm"
            variant="default"
            disabled={!canSubmit}
            onClick={() => void submit()}
          >
            {busy ? "Saving…" : editing ? "Save" : "Add"}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        <div>
          <label
            htmlFor="protected-branch-select"
            className="mb-1 block text-xs font-medium text-foreground-muted"
          >
            Branch
          </label>
          {editing ? (
            <code className="font-mono text-xs font-semibold text-foreground-default">
              {editing.branch}
            </code>
          ) : (
            <select
              id="protected-branch-select"
              value={branch}
              onChange={(e) => setBranch(e.target.value)}
              className="h-8 w-full rounded-md border border-border-default bg-background-default px-2.5 font-mono text-xs text-foreground-default focus:border-border-focus focus:outline-none focus:ring-2 focus:ring-border-focus/25"
            >
              <option value="">Select a branch…</option>
              {branches.map((name) => (
                <option key={name} value={name}>
                  {name}
                </option>
              ))}
            </select>
          )}
        </div>

        <div>
          <div className="text-sm font-semibold text-foreground-default">
            Rules
          </div>
          <p className="mb-2 text-xs text-foreground-muted">
            Which rules should be applied?
          </p>
          <div className="space-y-3">
            {RULE_GROUPS.map((group) => (
              <div key={group.title}>
                <div className="mb-1 text-[11px] font-semibold uppercase tracking-wide text-foreground-muted">
                  {group.title}
                </div>
                <div className="divide-y divide-border-subtle rounded-md border border-border-default">
                  {group.rules.map((rule) => (
                    <label
                      key={rule.key}
                      className="flex cursor-pointer items-start gap-2.5 px-3 py-2.5"
                    >
                      <input
                        type="checkbox"
                        checked={rules[rule.key]}
                        onChange={(e) =>
                          setRules((prev) => ({
                            ...prev,
                            [rule.key]: e.target.checked,
                          }))
                        }
                        disabled={busy}
                        className="mt-0.5 size-3.5 rounded border-border-strong accent-background-info-emphasis"
                      />
                      <span className="min-w-0">
                        <span className="block text-[13px] font-medium text-foreground-default">
                          {rule.label}
                        </span>
                        <span className="block text-xs text-foreground-muted">
                          {rule.description}
                        </span>
                      </span>
                    </label>
                  ))}
                </div>
              </div>
            ))}
          </div>
        </div>

        {error ? (
          <p className="rounded-md border border-foreground-danger/30 bg-background-danger-subtle px-3 py-2 text-xs text-foreground-danger">
            {error}
          </p>
        ) : null}
      </div>
    </Modal>
  );
}

function pickRules(r: BranchProtectionRules): BranchProtectionRules {
  return {
    restrict_creations: r.restrict_creations,
    restrict_updates: r.restrict_updates,
    restrict_deletions: r.restrict_deletions,
    require_linear_history: r.require_linear_history,
    block_force_pushes: r.block_force_pushes,
    require_pull_request: r.require_pull_request,
  };
}

// Settings card for managing protected branch rules and their bypass lists.
export function ProtectedBranchesCard({
  owner,
  repo,
  initialRules,
  branches,
}: {
  owner: string;
  repo: string;
  initialRules: BranchProtection[];
  branches: BranchInfo[];
}) {
  const [rules, setRules] = useState<BranchProtection[]>(initialRules);
  const [modal, setModal] = useState<
    { mode: "add" } | { mode: "edit"; rule: BranchProtection } | null
  >(null);
  const [error, setError] = useState<string | null>(null);
  // Bypass username input per rule id.
  const [bypassInputs, setBypassInputs] = useState<Record<number, string>>({});

  const replaceRule = (updated: BranchProtection) =>
    setRules((prev) => prev.map((r) => (r.id === updated.id ? updated : r)));

  const protectedNames = new Set(rules.map((r) => r.branch));
  const available = branches
    .map((b) => b.name)
    .filter((name) => !protectedNames.has(name));

  const handleSaved = (rule: BranchProtection, isNew: boolean) => {
    if (isNew) setRules((prev) => [...prev, rule]);
    else replaceRule(rule);
    setModal(null);
  };

  const handleDelete = async (rule: BranchProtection) => {
    if (!window.confirm(`Remove protection for "${rule.branch}"?`)) return;
    setError(null);
    try {
      await api.repos.deleteBranchProtection(owner, repo, rule.id);
      setRules((prev) => prev.filter((r) => r.id !== rule.id));
    } catch (err) {
      setError(errorMessage(err, "Failed to delete rule"));
    }
  };

  const handleAddBypass = async (e: FormEvent, rule: BranchProtection) => {
    e.preventDefault();
    const username = (bypassInputs[rule.id] ?? "").trim();
    if (!username) return;
    setError(null);
    try {
      const res = await api.repos.addBranchProtectionBypass(
        owner,
        repo,
        rule.id,
        { username },
      );
      replaceRule(res.branch_protection);
      setBypassInputs((prev) => ({ ...prev, [rule.id]: "" }));
    } catch (err) {
      setError(errorMessage(err, "Failed to add bypass user"));
    }
  };

  const handleRemoveBypass = async (
    rule: BranchProtection,
    username: string,
  ) => {
    setError(null);
    try {
      const res = await api.repos.removeBranchProtectionBypass(
        owner,
        repo,
        rule.id,
        username,
      );
      replaceRule(res.branch_protection);
    } catch (err) {
      setError(errorMessage(err, "Failed to remove bypass user"));
    }
  };

  return (
    <section className="tngl-card overflow-hidden">
      <div className="flex items-center justify-between gap-3 border-b border-border-default bg-background-subtle px-5 py-3">
        <div>
          <h2 className="flex items-center gap-1.5 text-sm font-semibold text-foreground-default">
            <ShieldCheck className="size-4 text-foreground-muted" />
            <span>Protected branches</span>
            <span className="rounded-full bg-background-inset px-2 py-0.5 text-xs font-medium text-foreground-muted tabular-nums">
              {rules.length}
            </span>
          </h2>
          <p className="mt-0.5 text-xs text-foreground-muted">
            Protect an existing branch and choose which rules apply to it. Users
            on a rule&apos;s bypass list skip the rules for that branch.
          </p>
        </div>
        <Button
          variant="default"
          size="md"
          onClick={() => setModal({ mode: "add" })}
          disabled={available.length === 0}
        >
          <ShieldCheck className="size-3.5" />
          <span>Add branch</span>
        </Button>
      </div>

      <div className="p-5 space-y-4">
        {error ? (
          <p className="rounded-md border border-foreground-danger/30 bg-background-danger-subtle px-3 py-2 text-xs text-foreground-danger">
            {error}
          </p>
        ) : null}

        {rules.length === 0 ? (
          <div className="rounded-md border border-dashed border-border-default py-6 text-center text-xs text-foreground-subtle">
            No protected branches yet.
          </div>
        ) : (
          <div className="divide-y divide-border-subtle rounded-md border border-border-default">
            {rules.map((rule) => (
              <div key={rule.id} className="space-y-3 px-3.5 py-3">
                <div className="flex items-start justify-between gap-3">
                  <div className="min-w-0 space-y-1.5">
                    <code className="block truncate font-mono text-xs font-semibold text-foreground-default">
                      {rule.branch}
                    </code>
                    <div className="flex flex-wrap gap-1.5">
                      {RULE_GROUPS.flatMap((g) => g.rules)
                        .filter((r) => rule[r.key])
                        .map((r) => (
                          <span
                            key={r.key}
                            className="rounded-full bg-background-inset px-2 py-0.5 text-[11px] font-medium text-foreground-muted"
                          >
                            {r.badge}
                          </span>
                        ))}
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-1">
                    <Button
                      variant="ghost"
                      size="xs"
                      onClick={() => setModal({ mode: "edit", rule })}
                      aria-label={`Edit rule ${rule.branch}`}
                    >
                      <Pencil className="size-3.5" />
                      <span>Edit</span>
                    </Button>
                    <Button
                      variant="ghost"
                      size="xs"
                      onClick={() => void handleDelete(rule)}
                      aria-label={`Delete rule ${rule.branch}`}
                    >
                      <Trash2 className="size-3.5 text-foreground-danger" />
                      <span>Delete</span>
                    </Button>
                  </div>
                </div>

                <div className="space-y-2">
                  <div className="text-[11px] font-semibold uppercase tracking-wide text-foreground-muted">
                    Bypass list
                  </div>
                  {rule.bypass_users.length === 0 ? (
                    <div className="text-xs text-foreground-subtle">
                      No one bypasses this rule.
                    </div>
                  ) : (
                    <div className="flex flex-wrap gap-2">
                      {rule.bypass_users.map((user) => (
                        <span
                          key={user.id}
                          className="flex items-center gap-1.5 rounded-full border border-border-default bg-background-subtle py-0.5 pl-1 pr-1.5"
                        >
                          <Avatar
                            username={user.username}
                            src={user.avatar_url}
                            name={user.display_name || user.username}
                            size="sm"
                          />
                          <Link
                            to="/$owner"
                            params={{ owner: user.username }}
                            className="text-xs font-medium text-foreground-default hover:underline"
                          >
                            {user.username}
                          </Link>
                          <button
                            type="button"
                            onClick={() =>
                              void handleRemoveBypass(rule, user.username)
                            }
                            aria-label={`Remove ${user.username} from bypass list`}
                            className="cursor-pointer text-foreground-muted hover:text-foreground-danger"
                          >
                            <X className="size-3" />
                          </button>
                        </span>
                      ))}
                    </div>
                  )}
                  <form
                    onSubmit={(e) => void handleAddBypass(e, rule)}
                    className="flex gap-2"
                  >
                    <Input
                      value={bypassInputs[rule.id] ?? ""}
                      onChange={(e) =>
                        setBypassInputs((prev) => ({
                          ...prev,
                          [rule.id]: e.target.value,
                        }))
                      }
                      placeholder="Username with write access"
                      aria-label={`Add bypass user for ${rule.branch}`}
                      className="flex-1"
                    />
                    <Button
                      type="submit"
                      variant="default"
                      size="md"
                      disabled={!(bypassInputs[rule.id] ?? "").trim()}
                    >
                      <UserPlus className="size-3.5" />
                      <span>Add</span>
                    </Button>
                  </form>
                </div>
              </div>
            ))}
          </div>
        )}
      </div>

      {modal ? (
        <RuleModal
          key={modal.mode === "edit" ? modal.rule.id : "add"}
          owner={owner}
          repo={repo}
          open
          editing={modal.mode === "edit" ? modal.rule : null}
          branches={available}
          onClose={() => setModal(null)}
          onSaved={handleSaved}
        />
      ) : null}
    </section>
  );
}
