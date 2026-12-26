import { useMemo, useState, type FormEvent } from "react";
import { createFileRoute, redirect, useRouter } from "@tanstack/react-router";
import { AlertCircle, ArrowLeft, CircleDot, Loader2 } from "lucide-react";
import {
  AppLink,
  loadNewIssueDataFn,
  MetadataSidebar,
  NotFoundCard,
} from "~/components/issues-prs";
import { MarkdownEditor } from "~/components/markdown";
import { Button, buttonVariants, Input } from "~/components/ui";
import { api, ApiError } from "~/lib/api";
import type { User } from "~/lib/types";

export const Route = createFileRoute("/$owner/$repo/issues/new")({
  beforeLoad: ({ context, params }) => {
    if (!context.currentUser) {
      throw redirect({
        to: "/login",
        search: {
          return_url: `/${params.owner}/${params.repo}/issues/new`,
        },
      });
    }
  },
  loader: async ({ params }) => {
    return loadNewIssueDataFn({
      data: {
        owner: params.owner,
        repo: params.repo,
      },
    });
  },
  head: ({ params }) => ({
    meta: [{ title: `New issue · ${params.owner}/${params.repo} — Gitly` }],
  }),
  component: NewIssuePage,
});

function NewIssuePage() {
  const { owner, repo } = Route.useParams();
  const router = useRouter();
  const {
    currentUser,
    repo: repoData,
    labels: availableLabels,
    collaborators,
  } = Route.useLoaderData();

  const [title, setTitle] = useState("");
  const [body, setBody] = useState("");
  const [selectedLabelIds, setSelectedLabelIds] = useState<number[]>([]);
  const [selectedAssignees, setSelectedAssignees] = useState<User[]>([]);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const selectedLabels = useMemo(
    () => availableLabels.filter((l) => selectedLabelIds.includes(l.id)),
    [availableLabels, selectedLabelIds],
  );

  if (!repoData) {
    return (
      <NotFoundCard
        title="Repository not found"
        description={`We couldn't find ${owner}/${repo}, or you don't have permission to view it.`}
        backHref="/"
        backLabel="Back to home"
      />
    );
  }

  const submitIssue = async () => {
    const trimmedTitle = title.trim();
    if (!trimmedTitle) {
      setError("Please enter a title for the issue.");
      return;
    }
    if (submitting) return;

    setSubmitting(true);
    setError(null);
    try {
      const assigneeIds = selectedAssignees.map((u) => u.id);
      const res = await api.issues.create(owner, repo, {
        title: trimmedTitle,
        body: body.trim() ? body : undefined,
        label_ids: selectedLabelIds.length > 0 ? selectedLabelIds : undefined,
        assignee_ids: assigneeIds.length > 0 ? assigneeIds : undefined,
      });
      router.history.push(`/${owner}/${repo}/issues/${res.issue.number}`);
    } catch (err) {
      setError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : "Failed to create issue",
      );
      setSubmitting(false);
    }
  };

  const handleSubmit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    void submitIssue();
  };

  return (
    <div className="tngl-card p-4 sm:p-5">
      <div className="mb-4 flex flex-wrap items-center justify-between gap-2 border-b border-border-default pb-3">
        <div className="flex items-center gap-2">
          <CircleDot className="size-4 text-foreground-success" />
          <h1 className="text-base font-semibold text-foreground-default">
            New issue
          </h1>
        </div>
        <AppLink
          href={`/${owner}/${repo}/issues`}
          className="inline-flex items-center gap-1 text-xs font-medium text-foreground-muted hover:text-foreground-default"
        >
          <ArrowLeft className="size-3.5" />
          Back to issues
        </AppLink>
      </div>

      <form
        onSubmit={handleSubmit}
        className="grid grid-cols-1 items-start gap-4 lg:grid-cols-[minmax(0,1fr)_16rem]"
      >
        <div className="space-y-3.5">
          <div>
            <label
              htmlFor="issue-title"
              className="mb-1.5 block text-xs font-semibold text-foreground-default"
            >
              Title
            </label>
            <Input
              id="issue-title"
              name="title"
              value={title}
              onChange={(e) => setTitle(e.target.value)}
              placeholder="Short, descriptive summary of the issue"
              disabled={submitting}
              autoFocus
              required
            />
          </div>

          <div>
            <label
              htmlFor="issue-body"
              className="mb-1.5 block text-xs font-semibold text-foreground-default"
            >
              Description
            </label>
            <MarkdownEditor
              id="issue-body"
              name="body"
              value={body}
              onChange={setBody}
              owner={owner}
              repo={repo}
              disabled={submitting}
              rows={9}
              minHeight="210px"
              placeholder="Describe the issue, steps to reproduce, or proposal... (Markdown supported)"
              onSubmitShortcut={() => void submitIssue()}
            />
          </div>

          {error ? (
            <div className="flex items-start gap-2 rounded-md border border-foreground-danger/30 bg-background-danger-subtle px-3 py-2 text-xs text-foreground-danger">
              <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
              <span>{error}</span>
            </div>
          ) : null}

          <div className="flex items-center justify-end gap-2 pt-1">
            <AppLink
              href={`/${owner}/${repo}/issues`}
              className={buttonVariants({ variant: "default", size: "md" })}
            >
              Cancel
            </AppLink>
            <Button
              type="submit"
              variant="primary"
              size="md"
              disabled={submitting || !title.trim()}
            >
              {submitting ? (
                <>
                  <Loader2 className="size-3.5 animate-spin" />
                  <span>Creating…</span>
                </>
              ) : (
                "Create issue"
              )}
            </Button>
          </div>
        </div>

        <MetadataSidebar
          availableLabels={availableLabels}
          selectedLabels={selectedLabels}
          onChangeLabels={(ids) => setSelectedLabelIds(ids)}
          selectedAssignees={selectedAssignees}
          onChangeAssignees={(_ids, users) => setSelectedAssignees(users)}
          repoOwner={repoData.owner}
          collaborators={collaborators}
          participants={currentUser ? [currentUser] : []}
          currentUser={currentUser}
          viewerCanWrite={repoData.viewer_can_write}
          canEdit={Boolean(currentUser)}
        />
      </form>
    </div>
  );
}
