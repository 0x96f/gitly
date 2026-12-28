import { CodeNode } from "@lexical/code";
import { AutoLinkNode, LinkNode } from "@lexical/link";
import { ListItemNode, ListNode } from "@lexical/list";
import {
  $convertFromMarkdownString,
  $convertToMarkdownString,
} from "@lexical/markdown";
import { CheckListPlugin } from "@lexical/react/LexicalCheckListPlugin";
import { LexicalComposer } from "@lexical/react/LexicalComposer";
import { ContentEditable } from "@lexical/react/LexicalContentEditable";
import { LexicalErrorBoundary } from "@lexical/react/LexicalErrorBoundary";
import { HistoryPlugin } from "@lexical/react/LexicalHistoryPlugin";
import { LinkPlugin } from "@lexical/react/LexicalLinkPlugin";
import { ListPlugin } from "@lexical/react/LexicalListPlugin";
import { MarkdownShortcutPlugin } from "@lexical/react/LexicalMarkdownShortcutPlugin";
import { OnChangePlugin } from "@lexical/react/LexicalOnChangePlugin";
import { RichTextPlugin } from "@lexical/react/LexicalRichTextPlugin";
import { HeadingNode, QuoteNode } from "@lexical/rich-text";
import { createEditor, type Klass, type LexicalNode } from "lexical";
import { AlertCircle, Info } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { MarkdownEditor } from "~/components/markdown/MarkdownEditor";
import { Button } from "~/components/ui";
import { api } from "~/lib/api";
import { ApiError } from "~/lib/api/client";
import { renderMarkdownToHtml } from "~/lib/markdown";
import type { ProfileReadmeResponse } from "~/lib/types/api";
import { ImageNode } from "./lexical/ImageNode";
import { editorTheme } from "./lexical/theme";
import { Toolbar } from "./lexical/Toolbar";
import {
  isSafeLinkUrl,
  PROFILE_README_MAX_CHARS,
  TRANSFORMERS_LIST,
} from "./lexical/transformers";

export { PROFILE_README_MAX_CHARS };

export interface ProfileReadmeEditorProps {
  initialValue: string;
  onSaved: (res: ProfileReadmeResponse) => void;
  onCancel: () => void;
}

const NODES: Klass<LexicalNode>[] = [
  HeadingNode,
  QuoteNode,
  ListNode,
  ListItemNode,
  LinkNode,
  AutoLinkNode,
  CodeNode,
  ImageNode,
];

const LOSSY_NOTICE =
  "Parts of this README can't be shown in the rich editor. Edit it in Markdown mode to keep them.";

// Compares rendered HTML, ignoring whitespace between tags.
function renderForCompare(md: string): string {
  return renderMarkdownToHtml(md).replace(/>\s+</g, "><").trim();
}

// Runs Markdown through a detached Lexical editor and returns the result.
function roundTrip(md: string): string {
  const editor = createEditor({
    namespace: "profile-readme-check",
    nodes: NODES,
    onError: (error) => {
      throw error;
    },
  });
  editor.update(
    () => {
      $convertFromMarkdownString(md, TRANSFORMERS_LIST, undefined, true);
    },
    { discrete: true },
  );
  return editor
    .getEditorState()
    .read(() => $convertToMarkdownString(TRANSFORMERS_LIST, undefined, true));
}

function isLossy(md: string): boolean {
  if (md.trim() === "") return false;
  try {
    return renderForCompare(roundTrip(md)) !== renderForCompare(md);
  } catch {
    return true;
  }
}

// The backend counts runes, so count code points rather than UTF-16 units.
function countChars(md: string): number {
  return [...md].length;
}

type Mode = "rich" | "markdown";

export default function ProfileReadmeEditor({
  initialValue,
  onSaved,
  onCancel,
}: ProfileReadmeEditorProps) {
  const initialLossy = useMemo(() => isLossy(initialValue), [initialValue]);
  const [mode, setMode] = useState<Mode>(initialLossy ? "markdown" : "rich");
  const [markdown, setMarkdown] = useState(initialValue);
  // Bumped on each switch into Rich mode so the composer remounts and reloads.
  const [richKey, setRichKey] = useState(0);
  const [notice, setNotice] = useState<string | null>(
    initialLossy ? LOSSY_NOTICE : null,
  );
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const markdownRef = useRef(markdown);
  markdownRef.current = markdown;

  const count = countChars(markdown);
  const overLimit = count > PROFILE_README_MAX_CHARS;
  const dirty = markdown !== initialValue;

  const handleChange = useCallback((value: string) => {
    markdownRef.current = value;
    setMarkdown(value);
  }, []);

  const switchMode = (next: Mode) => {
    if (next === mode) return;
    if (next === "rich") {
      if (
        isLossy(markdown) &&
        !window.confirm(
          "The rich editor will change some of this README's formatting. Switch anyway?",
        )
      ) {
        return;
      }
      setNotice(null);
      setRichKey((k) => k + 1);
    }
    setMode(next);
  };

  const save = useCallback(async () => {
    if (saving || countChars(markdownRef.current) > PROFILE_README_MAX_CHARS) {
      return;
    }
    setSaving(true);
    setError(null);
    try {
      const res = await api.user.setProfileReadme(markdownRef.current);
      onSaved(res);
    } catch (err) {
      setError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : "Failed to save README.",
      );
      setSaving(false);
    }
  }, [saving, onSaved]);

  const cancel = useCallback(() => {
    if (
      dirty &&
      !window.confirm("Discard your unsaved changes to this README?")
    ) {
      return;
    }
    onCancel();
  }, [dirty, onCancel]);

  // Warn before leaving the page while there are unsaved changes.
  useEffect(() => {
    if (!dirty) return;
    const handler = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = "";
    };
    window.addEventListener("beforeunload", handler);
    return () => window.removeEventListener("beforeunload", handler);
  }, [dirty]);

  const tabClass = (active: boolean) =>
    [
      "px-3 py-1.5 text-xs font-medium transition-colors cursor-pointer rounded-t-md border-b-2",
      active
        ? "border-foreground-default text-foreground-default bg-background-default"
        : "border-transparent text-foreground-muted hover:text-foreground-default",
    ].join(" ");

  const initialConfig = useMemo(
    () => ({
      namespace: "profile-readme",
      nodes: NODES,
      theme: editorTheme,
      onError: (error: Error) => {
        throw error;
      },
      editorState: () => {
        $convertFromMarkdownString(
          markdownRef.current,
          TRANSFORMERS_LIST,
          undefined,
          true,
        );
      },
    }),
    // Rebuilt only when the composer remounts, so it loads the latest Markdown.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [richKey],
  );

  return (
    <div
      className="space-y-2"
      onKeyDown={(e) => {
        if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
          e.preventDefault();
          void save();
        } else if (e.key === "Escape" && !e.defaultPrevented) {
          e.preventDefault();
          cancel();
        }
      }}
    >
      <div className="rounded-md border border-border-default bg-background-default overflow-hidden focus-within:border-border-focus">
        <div className="flex items-center border-b border-border-default bg-background-subtle px-2 pt-1">
          <div className="flex items-center gap-0.5" role="tablist">
            <button
              type="button"
              role="tab"
              aria-selected={mode === "rich"}
              onClick={() => switchMode("rich")}
              className={tabClass(mode === "rich")}
            >
              Rich
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={mode === "markdown"}
              onClick={() => switchMode("markdown")}
              className={tabClass(mode === "markdown")}
            >
              Markdown
            </button>
          </div>
        </div>

        {mode === "rich" ? (
          <div className="profile-readme-editor">
            <LexicalComposer key={richKey} initialConfig={initialConfig}>
              <Toolbar />
              <div className="relative">
                <RichTextPlugin
                  contentEditable={
                    <ContentEditable
                      className="markup profile-readme-editor-input"
                      aria-label="Profile README"
                      aria-placeholder="Introduce yourself…"
                      placeholder={
                        <div className="profile-readme-editor-placeholder">
                          Introduce yourself…
                        </div>
                      }
                    />
                  }
                  ErrorBoundary={LexicalErrorBoundary}
                />
              </div>
              <HistoryPlugin />
              <ListPlugin />
              <CheckListPlugin />
              <LinkPlugin validateUrl={isSafeLinkUrl} />
              <MarkdownShortcutPlugin transformers={TRANSFORMERS_LIST} />
              <OnChangePlugin
                ignoreSelectionChange
                onChange={(editorState) => {
                  const value = editorState.read(() =>
                    $convertToMarkdownString(
                      TRANSFORMERS_LIST,
                      undefined,
                      true,
                    ),
                  );
                  handleChange(value);
                }}
              />
            </LexicalComposer>
          </div>
        ) : (
          <MarkdownEditor
            value={markdown}
            onChange={handleChange}
            placeholder="Introduce yourself… (Markdown supported)"
            rows={12}
            minHeight="260px"
            className="rounded-none border-0"
            onSubmitShortcut={() => void save()}
          />
        )}
      </div>

      <p className="flex items-center gap-1.5 text-[11px] text-foreground-muted">
        <Info className="size-3 shrink-0" />
        Images can only be added by URL (https://). Uploading images isn&apos;t
        supported yet.
      </p>

      {notice ? (
        <div
          role="status"
          className="flex items-center gap-2 rounded-md border border-border-default bg-background-subtle px-3 py-2 text-xs text-foreground-muted"
        >
          <Info className="size-3.5 shrink-0" />
          <span>{notice}</span>
        </div>
      ) : null}

      {error ? (
        <div
          role="status"
          className="flex items-center gap-2 rounded-md border border-foreground-danger/25 bg-background-danger-subtle px-3 py-2 text-xs text-foreground-danger"
        >
          <AlertCircle className="size-3.5 shrink-0" />
          <span>{error}</span>
        </div>
      ) : null}

      <div className="flex items-center justify-between gap-3">
        <span
          className={[
            "text-xs tabular-nums",
            overLimit ? "text-foreground-danger" : "text-foreground-muted",
          ].join(" ")}
        >
          {count.toLocaleString("en-US")} /{" "}
          {PROFILE_README_MAX_CHARS.toLocaleString("en-US")}
        </span>
        <div className="flex items-center gap-2">
          <Button variant="default" size="md" onClick={cancel} disabled={saving}>
            Cancel
          </Button>
          <Button
            variant="primary"
            size="md"
            onClick={() => void save()}
            disabled={saving || overLimit}
          >
            {saving ? "Saving…" : "Save"}
          </Button>
        </div>
      </div>
    </div>
  );
}
