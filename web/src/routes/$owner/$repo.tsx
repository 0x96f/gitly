import { useCallback, useEffect, useState } from "react";
import { pageTitle } from "~/lib/instance";
import { createFileRoute, Outlet, useRouter } from "@tanstack/react-router";
import { RepoFrame, RepoNotFound } from "~/components/repo";
import { getRepoFn } from "~/lib/repo-server";
import type { Repo } from "~/lib/types/repo";

export const Route = createFileRoute("/$owner/$repo")({
  loader: async ({ params }) => {
    const repo = await getRepoFn({
      data: { owner: params.owner, repo: params.repo },
    });
    return { repo };
  },
  head: ({ params, matches }) => ({
    meta: [{ title: pageTitle(matches, `${params.owner}/${params.repo}`) }],
  }),
  component: RepoLayoutRoute,
});

function RepoLayoutRoute() {
  const { owner, repo: repoParam } = Route.useParams();
  const { repo: loadedRepo } = Route.useLoaderData();
  const routeContext = Route.useRouteContext();
  const currentUser = routeContext.currentUser ?? null;
  const router = useRouter();

  const [repoState, setRepoState] = useState<Repo | null>(loadedRepo);

  useEffect(() => {
    setRepoState(loadedRepo);
  }, [loadedRepo]);

  const refreshRepo = useCallback(async () => {
    await router.invalidate();
  }, [router]);

  const updateRepoLocal = useCallback((updater: (prev: Repo) => Repo) => {
    setRepoState((prev) => (prev ? updater(prev) : prev));
  }, []);

  if (!repoState) {
    return (
      <RepoNotFound
        owner={owner}
        repo={repoParam}
        signedIn={Boolean(currentUser)}
      />
    );
  }

  return (
    <RepoFrame
      repo={repoState}
      currentUser={currentUser}
      refreshRepo={refreshRepo}
      updateRepoLocal={updateRepoLocal}
    >
      <Outlet />
    </RepoFrame>
  );
}
