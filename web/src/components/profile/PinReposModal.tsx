import { useEffect, useMemo, useState } from "react";
import { useRouter } from "@tanstack/react-router";
import { AlertCircle, Lock, Search } from "lucide-react";
import { Badge, Button, Input, Modal } from "~/components/ui";
import { api } from "~/lib/api";
import { ApiError } from "~/lib/api/client";
import type { Repo } from "~/lib/types/repo";

export const MAX_PINNED_REPOS = 6;

export interface PinReposModalProps {
  open: boolean;
  onClose: () => void;
  repos: Repo[];
  pinned: Repo[];
}

// Lets the profile owner choose which repositories to pin. The order of the
// selected IDs is the display order: newly checked repos go to the end.
export function PinReposModal({
  open,
  onClose,
  repos,
  pinned,
}: PinReposModalProps) {
  const router = useRouter();
  const [selected, setSelected] = useState<number[]>([]);
  const [query, setQuery] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  // Start from the current pins each time the modal opens.
  useEffect(() => {
    if (!open) return;
    setSelected(pinned.map((repo) => repo.id));
    setQuery("");
    setError(null);
    setSaving(false);
    // Only reset when the modal opens, not when the pins change underneath.
  }, [open]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return repos;
    return repos.filter(
      (repo) =>
        repo.name.toLowerCase().includes(q) ||
        repo.description.toLowerCase().includes(q),
    );
  }, [repos, query]);

  const atLimit = selected.length >= MAX_PINNED_REPOS;

  const toggle = (id: number) => {
    setSelected((current) =>
      current.includes(id)
        ? current.filter((value) => value !== id)
        : [...current, id],
    );
  };

  const handleSave = async () => {
    setSaving(true);
    setError(null);
    try {
      await api.user.setPinnedRepos(selected);
      await router.invalidate();
      onClose();
    } catch (err) {
      setError(
        err instanceof ApiError ? err.message : "Failed to save pinned repos.",
      );
    } finally {
      setSaving(false);
    }
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      title="Customize your pins"
      description={`Choose up to ${MAX_PINNED_REPOS} repositories to show on your profile.`}
      footer={
        <>
          <Button variant="default" size="md" onClick={onClose}>
            Cancel
          </Button>
          <Button
            variant="primary"
            size="md"
            onClick={handleSave}
            disabled={saving}
          >
            {saving ? "Saving…" : "Save"}
          </Button>
        </>
      }
    >
      <div className="space-y-3">
        {error ? (
          <div
            role="status"
            className="flex items-center gap-2 rounded-md border border-foreground-danger/25 bg-background-danger-subtle px-3 py-2 text-xs text-foreground-danger"
          >
            <AlertCircle className="size-3.5 shrink-0" />
            <span>{error}</span>
          </div>
        ) : null}

        <div className="relative">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-foreground-placeholder" />
          <Input
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Filter repositories…"
            aria-label="Filter repositories"
            className="pl-8"
          />
        </div>

        <div className="text-xs text-foreground-muted">
          {MAX_PINNED_REPOS - selected.length} of {MAX_PINNED_REPOS} remaining
        </div>

        <ul className="max-h-72 divide-y divide-border-subtle overflow-y-auto rounded-md border border-border-subtle">
          {filtered.length === 0 ? (
            <li className="px-3 py-6 text-center text-xs text-foreground-muted">
              No matching repositories
            </li>
          ) : (
            filtered.map((repo) => {
              const checked = selected.includes(repo.id);
              const disabled = !checked && atLimit;
              return (
                <li key={repo.id}>
                  <label
                    className={[
                      "flex items-center gap-2.5 px-3 py-2 text-[13px]",
                      disabled
                        ? "cursor-not-allowed opacity-50"
                        : "cursor-pointer hover:bg-background-subtle/70",
                    ].join(" ")}
                  >
                    <input
                      type="checkbox"
                      checked={checked}
                      disabled={disabled}
                      onChange={() => toggle(repo.id)}
                      className="size-3.5 cursor-pointer disabled:cursor-not-allowed"
                    />
                    <span className="min-w-0 truncate font-medium text-foreground-default">
                      {repo.name}
                    </span>
                    {repo.is_private ? (
                      <Badge variant="default">
                        <Lock className="size-2.5" />
                        <span>Private</span>
                      </Badge>
                    ) : null}
                  </label>
                </li>
              );
            })
          )}
        </ul>
      </div>
    </Modal>
  );
}
