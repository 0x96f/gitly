import { useState, type FormEvent } from "react";
import { pageTitle } from "~/lib/instance";
import {
  createFileRoute,
  Link,
  redirect,
  useRouter,
} from "@tanstack/react-router";
import { AlertCircle, Globe, Lock } from "lucide-react";
import { PageContainer } from "~/components/shell";
import { Avatar, Button, buttonVariants, Input } from "~/components/ui";
import { api } from "~/lib/api";
import { ApiError } from "~/lib/api/client";

export const Route = createFileRoute("/new")({
  beforeLoad: ({ context }) => {
    if (!context.currentUser) {
      throw redirect({ to: "/login", search: { return_url: "/new" } });
    }
  },
  head: ({ matches }) => ({
    meta: [{ title: pageTitle(matches, "New repository") }],
  }),
  component: NewRepositoryPage,
});

function NewRepositoryPage() {
  const { currentUser } = Route.useRouteContext();
  const router = useRouter();

  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [website, setWebsite] = useState("");
  const [isPrivate, setIsPrivate] = useState(false);
  const [initReadme, setInitReadme] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  if (!currentUser) {
    return null;
  }

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (submitting) return;

    const trimmedName = name.trim();
    if (!trimmedName) {
      setError("Repository name is required.");
      return;
    }
    if (!/^[a-zA-Z0-9._-]+$/.test(trimmedName)) {
      setError(
        "Repository name may only contain letters, numbers, dots, hyphens, and underscores.",
      );
      return;
    }

    setError(null);
    setSubmitting(true);

    try {
      const { repo } = await api.repos.create({
        name: trimmedName,
        description: description.trim() || undefined,
        website: website.trim() || undefined,
        is_private: isPrivate,
        init_readme: initReadme,
      });
      router.history.push(`/${repo.owner.username}/${repo.name}`);
    } catch (err) {
      setError(
        err instanceof ApiError ? err.message : "Failed to create repository.",
      );
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <PageContainer className="max-w-2xl">
      <div className="mb-5">
        <h1 className="text-lg font-semibold tracking-tight text-foreground-default">
          Create a new repository
        </h1>
        <p className="mt-0.5 text-xs text-foreground-muted">
          A repository hosts your Git history, branches, issues, and pull
          requests.
        </p>
      </div>

      <div className="tngl-card overflow-hidden">
        <form onSubmit={handleSubmit}>
          <div className="space-y-5 p-5 sm:p-6">
            {error ? (
              <div
                role="alert"
                className="flex items-start gap-2 rounded-md border border-foreground-danger/25 bg-background-danger-subtle px-3 py-2.5 text-xs text-foreground-danger"
              >
                <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
                <span>{error}</span>
              </div>
            ) : null}

            <div>
              <label
                htmlFor="repo-name"
                className="mb-1.5 block text-xs font-medium text-foreground-default"
              >
                Repository name
              </label>
              <div className="flex items-center gap-2">
                <div className="inline-flex h-8 shrink-0 items-center gap-1.5 rounded-md border border-border-default bg-background-subtle px-2.5 text-[13px] text-foreground-muted">
                  <Avatar
                    username={currentUser.username}
                    src={currentUser.avatar_url}
                    name={currentUser.display_name}
                    size="xs"
                  />
                  <span className="font-mono text-xs text-foreground-default">
                    {currentUser.username}
                  </span>
                </div>
                <span className="text-foreground-subtle font-mono">/</span>
                <Input
                  id="repo-name"
                  required
                  autoFocus
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder="my-project"
                  className="font-mono"
                  disabled={submitting}
                />
              </div>
            </div>

            <div>
              <label
                htmlFor="repo-description"
                className="mb-1.5 block text-xs font-medium text-foreground-default"
              >
                Description{" "}
                <span className="font-normal text-foreground-subtle">
                  (optional)
                </span>
              </label>
              <Input
                id="repo-description"
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                placeholder="A short summary of this repository"
                disabled={submitting}
              />
            </div>

            <div>
              <label
                htmlFor="repo-website"
                className="mb-1.5 block text-xs font-medium text-foreground-default"
              >
                Website{" "}
                <span className="font-normal text-foreground-subtle">
                  (optional)
                </span>
              </label>
              <Input
                id="repo-website"
                type="url"
                value={website}
                onChange={(e) => setWebsite(e.target.value)}
                placeholder="https://example.com"
                disabled={submitting}
              />
            </div>

            <div>
              <span className="mb-1.5 block text-xs font-medium text-foreground-default">
                Visibility
              </span>
              <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                <label
                  className={[
                    "flex cursor-pointer items-start gap-2.5 rounded-md border p-3.5 transition-colors",
                    !isPrivate
                      ? "border-border-focus bg-background-info-subtle/60"
                      : "border-border-default bg-background-subtle/40 hover:border-border-strong",
                  ].join(" ")}
                >
                  <input
                    type="radio"
                    name="repo-visibility"
                    value="public"
                    checked={!isPrivate}
                    onChange={() => setIsPrivate(false)}
                    disabled={submitting}
                    className="mt-0.5 accent-[var(--color-background-info-emphasis)]"
                  />
                  <div className="min-w-0">
                    <div className="flex items-center gap-1.5 text-xs font-semibold text-foreground-default">
                      <Globe className="size-3.5 text-foreground-muted" />
                      <span>Public</span>
                    </div>
                    <p className="mt-0.5 text-[11px] text-foreground-muted">
                      Anyone on this server or with the URL can view and clone.
                    </p>
                  </div>
                </label>

                <label
                  className={[
                    "flex cursor-pointer items-start gap-2.5 rounded-md border p-3.5 transition-colors",
                    isPrivate
                      ? "border-border-focus bg-background-info-subtle/60"
                      : "border-border-default bg-background-subtle/40 hover:border-border-strong",
                  ].join(" ")}
                >
                  <input
                    type="radio"
                    name="repo-visibility"
                    value="private"
                    checked={isPrivate}
                    onChange={() => setIsPrivate(true)}
                    disabled={submitting}
                    className="mt-0.5 accent-[var(--color-background-info-emphasis)]"
                  />
                  <div className="min-w-0">
                    <div className="flex items-center gap-1.5 text-xs font-semibold text-foreground-default">
                      <Lock className="size-3.5 text-foreground-muted" />
                      <span>Private</span>
                    </div>
                    <p className="mt-0.5 text-[11px] text-foreground-muted">
                      Only you and collaborators you invite can access it.
                    </p>
                  </div>
                </label>
              </div>
            </div>

            <div className="rounded-md border border-border-default bg-background-subtle/50 p-3.5">
              <label className="flex cursor-pointer items-start gap-2.5">
                <input
                  type="checkbox"
                  checked={initReadme}
                  onChange={(e) => setInitReadme(e.target.checked)}
                  disabled={submitting}
                  className="mt-0.5 accent-[var(--color-background-info-emphasis)]"
                />
                <div>
                  <div className="text-xs font-medium text-foreground-default">
                    Initialize with a{" "}
                    <code className="font-mono">README.md</code>
                  </div>
                  <div className="mt-0.5 text-[11px] text-foreground-muted">
                    Creates an initial commit so you can clone or browse
                    immediately.
                  </div>
                </div>
              </label>
            </div>
          </div>

          <div className="flex items-center justify-end gap-2 border-t border-border-default bg-background-subtle px-5 py-3">
            <Link
              to="/"
              className={buttonVariants({ variant: "default", size: "md" })}
            >
              Cancel
            </Link>
            <Button
              type="submit"
              variant="primary"
              size="md"
              disabled={submitting}
            >
              {submitting ? "Creating repository…" : "Create repository"}
            </Button>
          </div>
        </form>
      </div>
    </PageContainer>
  );
}
