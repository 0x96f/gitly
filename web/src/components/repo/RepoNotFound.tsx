import { Link } from "@tanstack/react-router";
import { FolderGit2 } from "lucide-react";
import { PageContainer } from "~/components/shell";
import { buttonVariants } from "~/components/ui";

export interface RepoNotFoundProps {
  owner: string;
  repo: string;
  signedIn?: boolean;
}

export function RepoNotFound({
  owner,
  repo,
  signedIn = false,
}: RepoNotFoundProps) {
  return (
    <PageContainer className="py-14">
      <div className="tngl-card mx-auto max-w-md p-8 text-center">
        <div className="mx-auto flex size-10 items-center justify-center rounded-full border border-border-default bg-background-subtle text-foreground-muted">
          <FolderGit2 className="size-5" />
        </div>
        <h1 className="mt-3 text-base font-semibold text-foreground-default">
          Repository not found
        </h1>
        <p className="mt-1.5 text-[13px] text-foreground-muted">
          <span className="font-mono text-foreground-default">
            {owner}/{repo}
          </span>{" "}
          does not exist or you do not have permission to view it.
        </p>
        <div className="mt-5 flex items-center justify-center gap-2">
          <Link
            to={signedIn ? "/" : "/login"}
            className={buttonVariants({ variant: "primary", size: "md" })}
          >
            {signedIn ? "Back to repositories" : "Sign in"}
          </Link>
        </div>
      </div>
    </PageContainer>
  );
}
