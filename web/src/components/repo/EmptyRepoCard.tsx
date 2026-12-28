import { useState } from "react";
import { Check, Copy, GitBranch, Terminal } from "lucide-react";
import type { Repo } from "~/lib/types/repo";

export interface EmptyRepoCardProps {
  repo: Repo;
}

export function EmptyRepoCard({ repo }: EmptyRepoCardProps) {
  const hasSsh = Boolean(repo.clone_ssh_url);
  const [protocol, setProtocol] = useState<"https" | "ssh">("https");
  const [copiedBlock, setCopiedBlock] = useState<string | null>(null);

  const cloneUrl =
    protocol === "ssh" && hasSsh ? repo.clone_ssh_url : repo.clone_https_url;
  const defaultBranch = repo.default_branch || "main";

  const createNewCmd = [
    `echo "# ${repo.name}" >> README.md`,
    "git init",
    "git add README.md",
    'git commit -m "first commit"',
    `git branch -M ${defaultBranch}`,
    `git remote add origin ${cloneUrl}`,
    `git push -u origin ${defaultBranch}`,
  ].join("\n");

  const pushExistingCmd = [
    `git remote add origin ${cloneUrl}`,
    `git branch -M ${defaultBranch}`,
    `git push -u origin ${defaultBranch}`,
  ].join("\n");

  const handleCopy = async (id: string, text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedBlock(id);
      window.setTimeout(
        () => setCopiedBlock((prev) => (prev === id ? null : prev)),
        1600,
      );
    } catch {
      // Clipboard unavailable
    }
  };

  return (
    <div className="tngl-card overflow-hidden">
      <div className="border-b border-border-default bg-background-subtle px-5 py-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-2.5">
            <div className="flex size-8 items-center justify-center rounded-md border border-border-default bg-background-default text-foreground-muted">
              <GitBranch className="size-4" />
            </div>
            <div>
              <h2 className="text-sm font-semibold text-foreground-default">
                Quick setup - this repository is empty
              </h2>
              <p className="text-xs text-foreground-muted">
                Push an existing Git repository or initialize a new one from the
                command line.
              </p>
            </div>
          </div>

          <div className="inline-flex rounded-md border border-border-default bg-background-default p-0.5 text-xs">
            <button
              type="button"
              onClick={() => setProtocol("https")}
              className={[
                "rounded px-2.5 py-1 font-medium transition-colors cursor-pointer",
                protocol === "https"
                  ? "bg-background-inset text-foreground-default"
                  : "text-foreground-muted hover:text-foreground-default",
              ].join(" ")}
            >
              HTTPS
            </button>
            {hasSsh ? (
              <button
                type="button"
                onClick={() => setProtocol("ssh")}
                className={[
                  "rounded px-2.5 py-1 font-medium transition-colors cursor-pointer",
                  protocol === "ssh"
                    ? "bg-background-inset text-foreground-default"
                    : "text-foreground-muted hover:text-foreground-default",
                ].join(" ")}
              >
                SSH
              </button>
            ) : null}
          </div>
        </div>

        <div className="mt-3 flex items-center overflow-hidden rounded-md border border-border-default bg-background-default">
          <input
            type="text"
            readOnly
            value={cloneUrl}
            onFocus={(e) => e.currentTarget.select()}
            className="h-8 min-w-0 flex-1 bg-transparent px-3 font-mono text-xs text-foreground-default focus:outline-none"
          />
          <button
            type="button"
            onClick={() => void handleCopy("url", cloneUrl)}
            className="inline-flex h-8 items-center gap-1.5 border-l border-border-default bg-background-subtle px-3 text-xs font-medium text-foreground-muted hover:bg-background-inset hover:text-foreground-default cursor-pointer"
          >
            {copiedBlock === "url" ? (
              <>
                <Check className="size-3.5 text-foreground-success" />
                <span>Copied</span>
              </>
            ) : (
              <>
                <Copy className="size-3.5" />
                <span>Copy</span>
              </>
            )}
          </button>
        </div>
      </div>

      <div className="divide-y divide-border-default">
        <div className="p-5">
          <div className="mb-2 flex items-center justify-between gap-2">
            <h3 className="flex items-center gap-1.5 text-xs font-semibold text-foreground-default">
              <Terminal className="size-3.5 text-foreground-muted" />
              <span>Create a new repository on the command line</span>
            </h3>
            <button
              type="button"
              onClick={() => void handleCopy("new", createNewCmd)}
              className="inline-flex items-center gap-1 rounded border border-border-default bg-background-default px-2 py-1 text-[11px] font-medium text-foreground-muted hover:bg-background-subtle hover:text-foreground-default cursor-pointer"
            >
              {copiedBlock === "new" ? (
                <>
                  <Check className="size-3 text-foreground-success" />
                  <span>Copied</span>
                </>
              ) : (
                <>
                  <Copy className="size-3" />
                  <span>Copy</span>
                </>
              )}
            </button>
          </div>
          <pre className="overflow-x-auto rounded-md border border-border-default bg-background-subtle p-3.5 font-mono text-xs leading-relaxed text-foreground-default">
            <code>{createNewCmd}</code>
          </pre>
        </div>

        <div className="p-5">
          <div className="mb-2 flex items-center justify-between gap-2">
            <h3 className="flex items-center gap-1.5 text-xs font-semibold text-foreground-default">
              <Terminal className="size-3.5 text-foreground-muted" />
              <span>Push an existing repository from the command line</span>
            </h3>
            <button
              type="button"
              onClick={() => void handleCopy("existing", pushExistingCmd)}
              className="inline-flex items-center gap-1 rounded border border-border-default bg-background-default px-2 py-1 text-[11px] font-medium text-foreground-muted hover:bg-background-subtle hover:text-foreground-default cursor-pointer"
            >
              {copiedBlock === "existing" ? (
                <>
                  <Check className="size-3 text-foreground-success" />
                  <span>Copied</span>
                </>
              ) : (
                <>
                  <Copy className="size-3" />
                  <span>Copy</span>
                </>
              )}
            </button>
          </div>
          <pre className="overflow-x-auto rounded-md border border-border-default bg-background-subtle p-3.5 font-mono text-xs leading-relaxed text-foreground-default">
            <code>{pushExistingCmd}</code>
          </pre>
        </div>
      </div>
    </div>
  );
}
