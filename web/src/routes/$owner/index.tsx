import { useMemo, useRef, useState } from "react";
import { pageTitle } from "~/lib/instance";
import { createFileRoute, Link, useRouter } from "@tanstack/react-router";
import {
  BookMarked,
  Calendar,
  Plus,
  Search,
  Settings,
  Shield,
} from "lucide-react";
import {
  PinnedRepoCard,
  PinReposModal,
  ProfileReadmeCard,
} from "~/components/profile";
import { PaginationBar } from "~/components/issues-prs";
import { PageContainer } from "~/components/shell";
import {
  Avatar,
  Badge,
  Button,
  buttonVariants,
  Input,
  RelativeTime,
} from "~/components/ui";
import { getUserProfileFn } from "~/lib/auth-server";

const PROFILE_REPOS_PAGE_SIZE = 20;

export const Route = createFileRoute("/$owner/")({
  loader: async ({ params }) => {
    return getUserProfileFn({ data: { username: params.owner } });
  },
  head: ({ loaderData, params, matches }) => ({
    meta: [
      {
        title: loaderData
          ? pageTitle(
              matches,
              `${loaderData.user.display_name || loaderData.user.username} (@${loaderData.user.username})`,
            )
          : pageTitle(matches, `@${params.owner} not found`),
      },
    ],
  }),
  component: UserProfilePage,
});

function UserProfilePage() {
  const { owner } = Route.useParams();
  const { currentUser } = Route.useRouteContext();
  const profile = Route.useLoaderData();
  const router = useRouter();

  const [pinModalOpen, setPinModalOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [visibility, setVisibility] = useState<"all" | "public" | "private">(
    "all",
  );
  const [page, setPage] = useState(1);
  const headingRef = useRef<HTMLDivElement>(null);

  const isSelf = Boolean(
    profile && currentUser && currentUser.id === profile.user.id,
  );

  const filteredRepos = useMemo(() => {
    if (!profile) return [];
    const q = query.trim().toLowerCase();
    return profile.repos.filter((repo) => {
      if (isSelf) {
        if (visibility === "public" && repo.is_private) return false;
        if (visibility === "private" && !repo.is_private) return false;
      }
      if (!q) return true;
      return (
        repo.name.toLowerCase().includes(q) ||
        repo.description.toLowerCase().includes(q)
      );
    });
  }, [profile, query, visibility, isSelf]);

  const lastPage = Math.max(
    1,
    Math.ceil(filteredRepos.length / PROFILE_REPOS_PAGE_SIZE),
  );
  const currentPage = Math.min(page, lastPage);
  const pageRepos = filteredRepos.slice(
    (currentPage - 1) * PROFILE_REPOS_PAGE_SIZE,
    currentPage * PROFILE_REPOS_PAGE_SIZE,
  );

  // Scroll the heading into view only when a page change left it above the viewport.
  const changePage = (next: number) => {
    setPage(next);
    const top = headingRef.current?.getBoundingClientRect().top ?? 0;
    if (top < 0) headingRef.current?.scrollIntoView({ block: "start" });
  };

  if (!profile) {
    return (
      <PageContainer className="py-16">
        <div className="tngl-card mx-auto max-w-md p-8 text-center">
          <div className="font-mono text-xs font-medium uppercase tracking-wider text-foreground-subtle">
            404
          </div>
          <h1 className="mt-2 text-lg font-semibold text-foreground-default">
            User not found
          </h1>
          <p className="mt-1.5 text-[13px] text-foreground-muted">
            No account matching{" "}
            <span className="font-mono text-foreground-default">@{owner}</span>{" "}
            exists on this server.
          </p>
          <div className="mt-5 flex items-center justify-center gap-2">
            <Link
              to={currentUser ? "/" : "/login"}
              className={buttonVariants({ variant: "primary", size: "md" })}
            >
              {currentUser ? "Back to repositories" : "Sign in"}
            </Link>
          </div>
        </div>
      </PageContainer>
    );
  }

  const { user, repos } = profile;
  const pinnedRepos = profile.pinned_repos ?? [];
  // Visitors only see the section when something is pinned. The owner also
  // sees a prompt, but only if they have a repo to pin.
  const showPinned = pinnedRepos.length > 0 || (isSelf && repos.length > 0);

  return (
    <PageContainer wide>
      <div className="grid grid-cols-1 gap-6 md:grid-cols-[260px_1fr] items-start">
        <aside className="tngl-card p-5">
          <div className="flex flex-row items-center gap-3.5 md:flex-col md:items-start">
            <Avatar
              username={user.username}
              src={user.avatar_url}
              name={user.display_name}
              size="xxl"
            />
            <div className="min-w-0">
              <h1 className="truncate text-base font-semibold tracking-tight text-foreground-default">
                {user.display_name || user.username}
              </h1>
              <div className="mt-0.5 flex flex-wrap items-center gap-1.5">
                <span className="font-mono text-xs text-foreground-muted">
                  @{user.username}
                </span>
                {user.role === "admin" ? (
                  <Badge variant="info">
                    <Shield className="size-2.5" />
                    <span>Admin</span>
                  </Badge>
                ) : null}
              </div>
            </div>
          </div>

          <div className="mt-4 space-y-2 border-t border-border-subtle pt-4 text-xs text-foreground-muted">
            <div className="flex items-center gap-2">
              <BookMarked className="size-3.5 shrink-0 text-foreground-subtle" />
              <span>
                <strong className="font-mono font-medium text-foreground-default">
                  {repos.length}
                </strong>{" "}
                {repos.length === 1 ? "repository" : "repositories"}
              </span>
            </div>
            <div className="flex items-center gap-2">
              <Calendar className="size-3.5 shrink-0 text-foreground-subtle" />
              <span>
                Joined <RelativeTime date={user.created_at} />
              </span>
            </div>
          </div>

          {isSelf ? (
            <div className="mt-4 pt-4 border-t border-border-subtle">
              <Link
                to="/settings"
                className={buttonVariants({
                  variant: "default",
                  size: "sm",
                  className: "w-full",
                })}
              >
                <Settings className="size-3.5" />
                <span>Edit profile</span>
              </Link>
            </div>
          ) : null}
        </aside>

        <section className="min-w-0">
          <ProfileReadmeCard
            username={user.username}
            readme={profile.readme ?? ""}
            mentionedUsers={profile.readme_mentioned_users ?? []}
            isSelf={isSelf}
            onSaved={() => void router.invalidate()}
          />

          {showPinned ? (
            <div className="mb-6">
              <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
                <h2 className="text-sm font-semibold text-foreground-default">
                  Pinned
                </h2>
                {isSelf ? (
                  <Button
                    variant="default"
                    size="sm"
                    onClick={() => setPinModalOpen(true)}
                  >
                    Customize your pins
                  </Button>
                ) : null}
              </div>

              {pinnedRepos.length > 0 ? (
                <ul className="grid auto-rows-fr grid-cols-1 gap-3 sm:grid-cols-2">
                  {pinnedRepos.map((repo) => (
                    <li key={repo.id}>
                      <PinnedRepoCard repo={repo} />
                    </li>
                  ))}
                </ul>
              ) : (
                <div className="rounded-md border border-dashed border-border-default px-4 py-6 text-center text-[13px] text-foreground-muted">
                  Pin up to 6 repositories to show them here.
                </div>
              )}

              {isSelf ? (
                <PinReposModal
                  open={pinModalOpen}
                  onClose={() => setPinModalOpen(false)}
                  repos={repos}
                  pinned={pinnedRepos}
                />
              ) : null}
            </div>
          ) : null}

          <div
            ref={headingRef}
            className="mb-3 flex flex-wrap items-center justify-between gap-2"
          >
            <div className="flex items-center gap-2">
              <h2 className="text-sm font-semibold text-foreground-default">
                Repositories
              </h2>
              <span className="rounded-full bg-background-inset leading-none px-1.5 py-0 text-[11px] font-mono text-foreground-muted">
                {repos.length}
              </span>
            </div>

            {isSelf ? (
              <Link
                to="/new"
                className={buttonVariants({ variant: "primary", size: "sm" })}
              >
                <Plus className="size-3.5" />
                <span>New repository</span>
              </Link>
            ) : null}
          </div>

          <div className="mb-3 flex flex-wrap items-center gap-2">
            <div className="relative flex-1 min-w-[12rem]">
              <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-foreground-placeholder" />
              <Input
                value={query}
                onChange={(e) => {
                  setQuery(e.target.value);
                  setPage(1);
                }}
                placeholder="Find a repository…"
                aria-label="Filter repositories"
                className="pl-8"
              />
            </div>

            {isSelf ? (
              <div
                role="group"
                aria-label="Filter by visibility"
                className="inline-flex items-center rounded-md border border-border-default bg-background-default p-0.5 text-xs"
              >
                {(["all", "public", "private"] as const).map((option) => (
                  <button
                    key={option}
                    type="button"
                    onClick={() => {
                      setVisibility(option);
                      setPage(1);
                    }}
                    className={[
                      "rounded px-2 py-1 font-medium capitalize transition-colors cursor-pointer",
                      visibility === option
                        ? "bg-background-inset text-foreground-default"
                        : "text-foreground-muted hover:text-foreground-default",
                    ].join(" ")}
                  >
                    {option}
                  </button>
                ))}
              </div>
            ) : null}
          </div>

          {filteredRepos.length === 0 ? (
            <div className="tngl-card px-6 py-12 text-center">
              <BookMarked className="mx-auto size-7 text-foreground-subtle/70" />
              <p className="mt-2.5 text-sm font-medium text-foreground-default">
                {query || visibility !== "all"
                  ? "No matching repositories"
                  : isSelf
                    ? "You have no repositories yet"
                    : `@${user.username} has no public repositories`}
              </p>
              {isSelf && !query && visibility === "all" ? (
                <div className="mt-4">
                  <Link
                    to="/new"
                    className={buttonVariants({
                      variant: "primary",
                      size: "sm",
                    })}
                  >
                    <Plus className="size-3.5" />
                    <span>Create repository</span>
                  </Link>
                </div>
              ) : null}
            </div>
          ) : (
            <>
              <ul className="grid auto-rows-fr grid-cols-1 gap-3 sm:grid-cols-2">
                {pageRepos.map((repo) => (
                  <li key={repo.id}>
                    <PinnedRepoCard repo={repo} showActivity />
                  </li>
                ))}
              </ul>
              {filteredRepos.length > PROFILE_REPOS_PAGE_SIZE ? (
                <div className="tngl-card mt-3 overflow-hidden">
                  <PaginationBar
                    page={currentPage}
                    itemCount={pageRepos.length}
                    total={filteredRepos.length}
                    pageSize={PROFILE_REPOS_PAGE_SIZE}
                    onPageChange={changePage}
                    bordered={false}
                  />
                </div>
              ) : null}
            </>
          )}
        </section>
      </div>
    </PageContainer>
  );
}
