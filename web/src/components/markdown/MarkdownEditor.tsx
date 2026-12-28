import {
  useRef,
  useState,
  type ClipboardEvent,
  type DragEvent,
  type KeyboardEvent,
} from "react";
import { AlertCircle, Loader2, Paperclip, X } from "lucide-react";
import { api } from "~/lib/api";
import { ApiError } from "~/lib/api/client";
import { MarkdownView } from "./MarkdownView";

export interface MarkdownEditorProps {
  value: string;
  onChange: (value: string) => void;
  placeholder?: string;
  rows?: number;
  minHeight?: string;
  owner?: string;
  repo?: string;
  disabled?: boolean;
  autoFocus?: boolean;
  onSubmitShortcut?: () => void;
  className?: string;
  id?: string;
  name?: string;
}

function escapeMarkdownLabel(label: string): string {
  return label.replace(/[\[\]]/g, "\\$&");
}

export function MarkdownEditor({
  value,
  onChange,
  placeholder = "Write a comment… (Markdown supported)",
  rows = 6,
  minHeight = "140px",
  owner,
  repo,
  disabled = false,
  autoFocus = false,
  onSubmitShortcut,
  className = "",
  id,
  name,
}: MarkdownEditorProps) {
  const [tab, setTab] = useState<"write" | "preview">("write");
  const [isDragging, setIsDragging] = useState(false);
  const [uploadingCount, setUploadingCount] = useState(0);
  const [uploadError, setUploadError] = useState<string | null>(null);

  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const valueRef = useRef(value);
  valueRef.current = value;

  const canUpload = Boolean(owner && repo && !disabled);

  const insertAtCursor = (snippet: string) => {
    const el = textareaRef.current;
    const current = valueRef.current;
    if (!el) {
      const next = current ? `${current}\n${snippet}` : snippet;
      valueRef.current = next;
      onChange(next);
      return;
    }

    const start = el.selectionStart ?? current.length;
    const end = el.selectionEnd ?? current.length;
    const before = current.slice(0, start);
    const after = current.slice(end);
    const prefix =
      before.length > 0 && !before.endsWith("\n") && !before.endsWith(" ")
        ? " "
        : "";
    const next = `${before}${prefix}${snippet}${after}`;
    valueRef.current = next;
    onChange(next);

    const nextCursor = start + prefix.length + snippet.length;
    requestAnimationFrame(() => {
      if (textareaRef.current) {
        textareaRef.current.focus();
        textareaRef.current.setSelectionRange(nextCursor, nextCursor);
      }
    });
  };

  const replaceSnippet = (target: string, replacement: string) => {
    const current = valueRef.current;
    const next = current.includes(target)
      ? current.replace(target, replacement)
      : current
        ? `${current}\n${replacement}`
        : replacement;
    valueRef.current = next;
    onChange(next);
  };

  const uploadFiles = async (files: FileList | File[]) => {
    if (!owner || !repo || disabled) return;
    const list = Array.from(files);
    if (list.length === 0) return;

    setUploadError(null);
    setTab("write");

    for (const file of list) {
      const placeholderToken = `![Uploading ${escapeMarkdownLabel(file.name)}...]()`;
      insertAtCursor(placeholderToken);
      setUploadingCount((c) => c + 1);

      try {
        const attachment = await api.attachments.upload(owner, repo, file);
        const safeName = escapeMarkdownLabel(attachment.filename || file.name);
        const isImage =
          attachment.content_type?.startsWith("image/") ||
          file.type.startsWith("image/");
        const markdown = isImage
          ? `![${safeName}](${attachment.url})`
          : `[${safeName}](${attachment.url})`;
        replaceSnippet(placeholderToken, markdown);
      } catch (err) {
        replaceSnippet(placeholderToken, "");
        const msg =
          err instanceof ApiError
            ? err.message
            : err instanceof Error
              ? err.message
              : `Failed to upload ${file.name}`;
        setUploadError(msg);
      } finally {
        setUploadingCount((c) => Math.max(0, c - 1));
      }
    }
  };

  const handleDragOver = (event: DragEvent<HTMLDivElement>) => {
    if (!canUpload) return;
    if (event.dataTransfer.types.includes("Files")) {
      event.preventDefault();
      event.dataTransfer.dropEffect = "copy";
      setIsDragging(true);
    }
  };

  const handleDragLeave = (event: DragEvent<HTMLDivElement>) => {
    if (!event.currentTarget.contains(event.relatedTarget as Node | null)) {
      setIsDragging(false);
    }
  };

  const handleDrop = (event: DragEvent<HTMLDivElement>) => {
    setIsDragging(false);
    if (!canUpload) return;
    const files = event.dataTransfer.files;
    if (files && files.length > 0) {
      event.preventDefault();
      void uploadFiles(files);
    }
  };

  const handlePaste = (event: ClipboardEvent<HTMLTextAreaElement>) => {
    if (!canUpload) return;
    const files: File[] = [];
    if (event.clipboardData.files && event.clipboardData.files.length > 0) {
      for (const file of Array.from(event.clipboardData.files)) {
        files.push(file);
      }
    } else if (event.clipboardData.items) {
      for (const item of Array.from(event.clipboardData.items)) {
        if (item.kind === "file") {
          const file = item.getAsFile();
          if (file) files.push(file);
        }
      }
    }

    if (files.length > 0) {
      event.preventDefault();
      void uploadFiles(files);
    }
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (
      (event.metaKey || event.ctrlKey) &&
      event.key === "Enter" &&
      onSubmitShortcut
    ) {
      event.preventDefault();
      onSubmitShortcut();
    }
  };

  const tabClass = (active: boolean) =>
    [
      "px-3 py-1.5 text-xs font-medium transition-colors cursor-pointer rounded-t-md border-b-2",
      active
        ? "border-foreground-default text-foreground-default bg-background-default"
        : "border-transparent text-foreground-muted hover:text-foreground-default",
    ].join(" ");

  return (
    <div
      onDragOver={handleDragOver}
      onDragLeave={handleDragLeave}
      onDrop={handleDrop}
      className={[
        "rounded-md border bg-background-default overflow-hidden transition-colors",
        isDragging
          ? "border-border-focus ring-2 ring-border-focus/25"
          : "border-border-default",
        className,
      ]
        .filter(Boolean)
        .join(" ")}
    >
      <div className="flex items-center justify-between gap-2 border-b border-border-default bg-background-subtle px-2 pt-1">
        <div className="flex items-center gap-0.5" role="tablist">
          <button
            type="button"
            role="tab"
            aria-selected={tab === "write"}
            onClick={() => setTab("write")}
            className={tabClass(tab === "write")}
          >
            Write
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={tab === "preview"}
            onClick={() => setTab("preview")}
            className={tabClass(tab === "preview")}
          >
            Preview
          </button>
        </div>

        <div className="flex items-center gap-2 pb-1">
          {uploadingCount > 0 ? (
            <span className="inline-flex items-center gap-1 text-[11px] text-foreground-muted">
              <Loader2 className="size-3 animate-spin" />
              Uploading…
            </span>
          ) : null}

          {canUpload ? (
            <>
              <input
                ref={fileInputRef}
                type="file"
                multiple
                className="hidden"
                onChange={(e) => {
                  if (e.target.files && e.target.files.length > 0) {
                    void uploadFiles(e.target.files);
                    e.target.value = "";
                  }
                }}
              />
              <button
                type="button"
                onClick={() => fileInputRef.current?.click()}
                title="Attach files or paste / drop images"
                className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-foreground-muted hover:bg-background-inset hover:text-foreground-default transition-colors cursor-pointer"
              >
                <Paperclip className="size-3" />
                <span>Attach</span>
              </button>
            </>
          ) : null}
        </div>
      </div>

      {tab === "write" ? (
        <div className="relative">
          <textarea
            ref={textareaRef}
            id={id}
            name={name}
            rows={rows}
            style={{ minHeight }}
            value={value}
            disabled={disabled}
            autoFocus={autoFocus}
            placeholder={placeholder}
            onChange={(e) => onChange(e.target.value)}
            onPaste={handlePaste}
            onKeyDown={handleKeyDown}
            className="block w-full resize-y bg-background-default px-3 py-2.5 text-[13px] leading-relaxed text-foreground-default placeholder:text-foreground-placeholder focus:outline-none disabled:opacity-55"
          />
          {isDragging ? (
            <div className="pointer-events-none absolute inset-0 flex items-center justify-center bg-background-info-subtle/75 text-xs font-medium text-foreground-info">
              Drop files to upload and insert
            </div>
          ) : null}
        </div>
      ) : (
        <div
          style={{ minHeight }}
          className="px-3.5 py-3 bg-background-default"
        >
          <MarkdownView content={value} emptyText="Nothing to preview." />
        </div>
      )}

      {uploadError ? (
        <div className="flex items-center justify-between gap-2 border-t border-border-default bg-background-danger-subtle px-3 py-1.5 text-xs text-foreground-danger">
          <span className="inline-flex items-center gap-1.5 min-w-0">
            <AlertCircle className="size-3.5 shrink-0" />
            <span className="truncate">{uploadError}</span>
          </span>
          <button
            type="button"
            onClick={() => setUploadError(null)}
            aria-label="Dismiss upload error"
            className="shrink-0 rounded p-0.5 hover:bg-black/10 dark:hover:bg-white/10 cursor-pointer"
          >
            <X className="size-3" />
          </button>
        </div>
      ) : canUpload && tab === "write" ? (
        <div className="border-t border-border-subtle bg-background-subtle/60 px-3 py-1 text-[11px] text-foreground-subtle">
          Paste, drop, or click Attach to add files and images.
        </div>
      ) : null}
    </div>
  );
}
