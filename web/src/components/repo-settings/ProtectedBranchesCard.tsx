import { useState, type FormEvent } from "react";
import { Link } from "@tanstack/react-router";
import { ShieldCheck, Trash2, UserPlus, X } from "lucide-react";
import { Avatar, Button, Input } from "~/components/ui";
import { api } from "~/lib/api";
import { ApiError } from "~/lib/api/client";
import type { BranchProtection } from "~/lib/types/repo";

function errorMessage(err: unknown, fallback: string): string {
  return err instanceof ApiError || err instanceof Error
    ? err.message
    : fallback;
}

// Settings card for managing protected branch rules and their bypass lists.
export function ProtectedBranchesCard({
  owner,
  repo,
  initialRules,
}: {
  owner: string;
  repo: string;
  initialRules: BranchProtection[];
}) {
  const [rules, setRules] = useState<BranchProtection[]>(initialRules);
  const [pattern, setPattern] = useState("");
  const [requirePR, setRequirePR] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // Bypass username input per rule id.
  const [bypassInputs, setBypassInputs] = useState<Record<number, string>>({});

  const replaceRule = (updated: BranchProtection) =>
    setRules((prev) => prev.map((r) => (r.id === updated.id ? updated : r)));

  const handleCreate = async (e: FormEvent) => {
    e.preventDefault();
    const trimmed = pattern.trim();
    if (!trimmed || busy) return;
    setBusy(true);
    setError(null);
    try {
      const res = await api.repos.createBranchProtection(owner, repo, {
        pattern: trimmed,
        require_pull_request: requirePR,
      });
      setRules((prev) => [...prev, res.branch_protection]);
      setPattern("");
      setRequirePR(false);
    } catch (err) {
      setError(errorMessage(err, "Failed to add rule"));
    } finally {
      setBusy(false);
    }
  };

  const handleTogglePR = async (rule: BranchProtection, value: boolean) => {
    setError(null);
    try {
      const res = await api.repos.updateBranchProtection(owner, repo, rule.id, {
        require_pull_request: value,
      });
      replaceRule(res.branch_protection);
    } catch (err) {
      setError(errorMessage(err, "Failed to update rule"));
    }
  };

  const handleDelete = async (rule: BranchProtection) => {
    if (!window.confirm(`Remove protection for "${rule.pattern}"?`)) return;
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

  const handleRemoveBypass = async (rule: BranchProtection, username: string) => {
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
      <div className="flex items-center justify-between border-b border-border-default bg-background-subtle px-5 py-3">
        <div>
          <h2 className="flex items-center gap-1.5 text-sm font-semibold text-foreground-default">
            <ShieldCheck className="size-4 text-foreground-muted" />
            <span>Protected branches</span>
          </h2>
          <p className="mt-0.5 text-xs text-foreground-muted">
            Force pushes and deletion are always blocked on protected branches.
            Optionally require a pull request, so direct pushes to existing
            branches are rejected. Users on a rule&apos;s bypass list skip that
            rule. Patterns can be exact names or globs like{" "}
            <code className="font-mono">release/*</code> (
            <code className="font-mono">*</code> does not match{" "}
            <code className="font-mono">/</code>).
          </p>
        </div>
        <span className="rounded-full bg-background-inset px-2 py-0.5 text-xs font-medium text-foreground-muted tabular-nums">
          {rules.length}
        </span>
      </div>

      <div className="p-5 space-y-4">
        <form
          onSubmit={handleCreate}
          className="flex flex-col gap-2 sm:flex-row sm:items-center"
        >
          <Input
            value={pattern}
            onChange={(e) => setPattern(e.target.value)}
            placeholder="main or release/*"
            aria-label="Branch name pattern"
            className="flex-1 font-mono"
          />
          <label className="flex items-center gap-1.5 text-xs text-foreground-default">
            <input
              type="checkbox"
              checked={requirePR}
              onChange={(e) => setRequirePR(e.target.checked)}
              className="size-3.5 rounded border-border-strong accent-background-info-emphasis"
            />
            <span>Require pull request</span>
          </label>
          <Button
            type="submit"
            variant="default"
            size="md"
            disabled={busy || !pattern.trim()}
          >
            <ShieldCheck className="size-3.5" />
            <span>Add</span>
          </Button>
        </form>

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
                <div className="flex items-center justify-between gap-3">
                  <code className="min-w-0 truncate font-mono text-xs font-semibold text-foreground-default">
                    {rule.pattern}
                  </code>
                  <div className="flex shrink-0 items-center gap-3">
                    <label className="flex items-center gap-1.5 text-xs text-foreground-default">
                      <input
                        type="checkbox"
                        checked={rule.require_pull_request}
                        onChange={(e) =>
                          void handleTogglePR(rule, e.target.checked)
                        }
                        className="size-3.5 rounded border-border-strong accent-background-info-emphasis"
                      />
                      <span>Require pull request</span>
                    </label>
                    <Button
                      variant="ghost"
                      size="xs"
                      onClick={() => void handleDelete(rule)}
                      aria-label={`Delete rule ${rule.pattern}`}
                    >
                      <Trash2 className="size-3.5 text-foreground-danger" />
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
                      aria-label={`Add bypass user for ${rule.pattern}`}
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
    </section>
  );
}
