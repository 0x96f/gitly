import { Link } from "@tanstack/react-router";
import { BookOpen } from "lucide-react";
import { MarkdownView } from "~/components/markdown";
import type { ReadmeFile } from "~/lib/types/git";
import { encodeRefSplat } from "./utils";

export interface ReadmeCardProps {
  owner: string;
  repo: string;
  activeRef: string;
  readme: ReadmeFile;
  className?: string;
}

export function ReadmeCard({
  owner,
  repo,
  activeRef,
  readme,
  className = "",
}: ReadmeCardProps) {
  return (
    <section className={`tngl-layered-card ${className}`.trim()}>
      <div className="flex items-center justify-between gap-2 px-3 py-1.5 text-xs font-medium text-foreground-muted">
        <div className="flex min-w-0 items-center gap-1.5">
          <BookOpen className="size-3.5 shrink-0 text-foreground-subtle" />
          <Link
            to="/$owner/$repo/blob/$"
            params={{
              owner,
              repo,
              _splat: encodeRefSplat(activeRef, readme.path || readme.name),
            }}
            className="truncate font-mono text-xs text-foreground-default hover:underline"
          >
            {readme.name}
          </Link>
        </div>
      </div>
      <div className="tngl-card p-5 sm:p-6">
        <MarkdownView
          content={readme.content}
          repoContext={{
            owner,
            repo,
            ref: activeRef,
            filePath: readme.path || readme.name,
          }}
        />
      </div>
    </section>
  );
}
