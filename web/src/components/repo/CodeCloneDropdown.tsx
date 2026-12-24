import { useState } from "react";
import {
  Check,
  ChevronDown,
  Code2,
  Copy,
  Download,
  Terminal,
} from "lucide-react";
import { Dropdown } from "~/components/ui";
import { api } from "~/lib/api";

export interface CodeCloneDropdownProps {
  owner: string;
  repo: string;
  activeRef: string;
  cloneHttpsUrl: string;
  cloneSshUrl: string;
}

export function CodeCloneDropdown({
  owner,
  repo,
  activeRef,
  cloneHttpsUrl,
  cloneSshUrl,
}: CodeCloneDropdownProps) {
  const [copiedField, setCopiedField] = useState<"https" | "ssh" | null>(null);

  const handleCopy = async (value: string, field: "https" | "ssh") => {
    try {
      await navigator.clipboard.writeText(value);
      setCopiedField(field);
      window.setTimeout(
        () => setCopiedField((prev) => (prev === field ? null : prev)),
        1600,
      );
    } catch {
      // Clipboard unavailable
    }
  };

  const tarUrl = api.git.archiveUrl(owner, repo, activeRef || "HEAD", "tar.gz");
  const zipUrl = api.git.archiveUrl(owner, repo, activeRef || "HEAD", "zip");

  return (
    <Dropdown
      align="right"
      menuClassName="w-80 p-0 overflow-hidden"
      trigger={
        <button
          type="button"
          className="inline-flex h-8 items-center gap-1.5 rounded-md bg-background-emphasis px-3 text-xs font-medium text-foreground-on-emphasis transition-opacity hover:opacity-90 cursor-pointer"
        >
          <Code2 className="size-3.5" />
          <span>Code</span>
          <ChevronDown className="size-3.5 opacity-80" />
        </button>
      }
    >
      <div
        onClick={(e) => e.stopPropagation()}
        className="divide-y divide-border-default"
      >
        <div className="p-3 space-y-2.5">
          <div className="flex items-center gap-1.5 text-xs font-semibold text-foreground-default">
            <Terminal className="size-3.5 text-foreground-muted" />
            <span>Clone repository</span>
          </div>

          <div className="space-y-1">
            <label className="block text-[11px] font-medium uppercase tracking-wide text-foreground-subtle">
              HTTPS
            </label>
            <div className="flex items-center overflow-hidden rounded-md border border-border-default bg-background-subtle">
              <input
                type="text"
                readOnly
                value={cloneHttpsUrl}
                onFocus={(e) => e.currentTarget.select()}
                className="h-7 min-w-0 flex-1 bg-transparent px-2 font-mono text-[11px] text-foreground-default focus:outline-none"
              />
              <button
                type="button"
                onClick={() => void handleCopy(cloneHttpsUrl, "https")}
                title="Copy HTTPS URL"
                className="inline-flex h-7 items-center justify-center border-l border-border-default bg-background-default px-2 text-foreground-muted hover:bg-background-inset hover:text-foreground-default cursor-pointer"
              >
                {copiedField === "https" ? (
                  <Check className="size-3.5 text-foreground-success" />
                ) : (
                  <Copy className="size-3.5" />
                )}
              </button>
            </div>
          </div>

          {cloneSshUrl ? (
            <div className="space-y-1">
              <label className="block text-[11px] font-medium uppercase tracking-wide text-foreground-subtle">
                SSH
              </label>
              <div className="flex items-center overflow-hidden rounded-md border border-border-default bg-background-subtle">
                <input
                  type="text"
                  readOnly
                  value={cloneSshUrl}
                  onFocus={(e) => e.currentTarget.select()}
                  className="h-7 min-w-0 flex-1 bg-transparent px-2 font-mono text-[11px] text-foreground-default focus:outline-none"
                />
                <button
                  type="button"
                  onClick={() => void handleCopy(cloneSshUrl, "ssh")}
                  title="Copy SSH URL"
                  className="inline-flex h-7 items-center justify-center border-l border-border-default bg-background-default px-2 text-foreground-muted hover:bg-background-inset hover:text-foreground-default cursor-pointer"
                >
                  {copiedField === "ssh" ? (
                    <Check className="size-3.5 text-foreground-success" />
                  ) : (
                    <Copy className="size-3.5" />
                  )}
                </button>
              </div>
            </div>
          ) : null}
        </div>

        <div className="bg-background-subtle p-1.5">
          <div className="px-2 py-1 text-[11px] font-medium text-foreground-subtle">
            Download snapshot ({activeRef || "HEAD"})
          </div>
          <a
            href={tarUrl}
            className="flex items-center gap-2 rounded px-2 py-1.5 text-xs text-foreground-default transition-colors hover:bg-background-inset"
          >
            <Download className="size-3.5 text-foreground-muted" />
            <span>Download .tar.gz</span>
          </a>
          <a
            href={zipUrl}
            className="flex items-center gap-2 rounded px-2 py-1.5 text-xs text-foreground-default transition-colors hover:bg-background-inset"
          >
            <Download className="size-3.5 text-foreground-muted" />
            <span>Download .zip</span>
          </a>
        </div>
      </div>
    </Dropdown>
  );
}
