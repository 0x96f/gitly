import { useMemo } from "react";
import { renderMarkdownToHtml } from "~/lib/markdown";
import { useMentions } from "./MentionsContext";

export interface MarkdownViewProps {
  content: string;
  className?: string;
  emptyText?: string;
}

export function MarkdownView({
  content,
  className = "",
  emptyText,
}: MarkdownViewProps) {
  const mentions = useMentions();
  const html = useMemo(
    () => renderMarkdownToHtml(content, mentions),
    [content, mentions],
  );

  if (!content.trim()) {
    if (!emptyText) return null;
    return (
      <p
        className={["text-xs italic text-foreground-subtle", className]
          .filter(Boolean)
          .join(" ")}
      >
        {emptyText}
      </p>
    );
  }

  return (
    <article
      className={["markup", className].filter(Boolean).join(" ")}
      dangerouslySetInnerHTML={{ __html: html }}
    />
  );
}
