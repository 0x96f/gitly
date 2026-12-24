import { useMemo } from "react";
import { renderMarkdownToHtml, type MarkdownRepoContext } from "~/lib/markdown";
import { useMentions } from "./MentionsContext";

export interface MarkdownViewProps {
  content: string;
  className?: string;
  emptyText?: string;
  repoContext?: MarkdownRepoContext;
}

export function MarkdownView({
  content,
  className = "",
  emptyText,
  repoContext,
}: MarkdownViewProps) {
  const mentions = useMentions();
  const hasRepoContext = Boolean(repoContext);
  const repoOwner = repoContext?.owner ?? "";
  const repoName = repoContext?.repo ?? "";
  const repoRef = repoContext?.ref ?? "";
  const repoFilePath = repoContext?.filePath;

  const html = useMemo(
    () =>
      renderMarkdownToHtml(
        content,
        mentions,
        hasRepoContext
          ? {
              owner: repoOwner,
              repo: repoName,
              ref: repoRef,
              filePath: repoFilePath,
            }
          : undefined,
      ),
    [
      content,
      mentions,
      hasRepoContext,
      repoOwner,
      repoName,
      repoRef,
      repoFilePath,
    ],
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
