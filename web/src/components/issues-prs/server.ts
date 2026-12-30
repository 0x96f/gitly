import { createServerFn } from "@tanstack/react-start";
import { getRequestHeader } from "@tanstack/react-start/server";
import { api } from "~/lib/api";
import { ApiError } from "~/lib/api/client";
import { MAX_SSR_PRELOAD_BYTES, preloadHighlightedPatch } from "~/lib/diffs";
import { getThemeMode } from "~/lib/theme";
import type { BranchesResponse, ForksResponse, IssueDetailResponse, IssuesListResponse, PRDiffResponse, PullDetailResponse, PullsListResponse } from "~/lib/types/api";
import type { BranchInfo } from "~/lib/types/git";
import type { Label } from "~/lib/types/issue";
import type { Collaborator, Repo } from "~/lib/types/repo";

function getCookie(): string | undefined {
  return getRequestHeader("cookie") ?? undefined;
}

async function fetchLabelsSafe(
  owner: string,
  repo: string,
  cookie?: string,
): Promise<Label[]> {
  try {
    const res = await api.labels.list(owner, repo, { cookie });
    return res.labels ?? [];
  } catch {
    return [];
  }
}

async function fetchCollaboratorsSafe(
  owner: string,
  repo: string,
  cookie?: string,
): Promise<Collaborator[]> {
  try {
    const res = await api.repos.listCollaborators(owner, repo, { cookie });
    return res.collaborators ?? [];
  } catch {
    return [];
  }
}

export interface IssuesListLoaderData {
  list: IssuesListResponse;
  labels: Label[];
}

export const loadIssuesListFn = createServerFn({ method: "GET" })
  .validator(
    (input: { owner: string; repo: string; q?: string; page?: number }) =>
      input,
  )
  .handler(async ({ data }): Promise<IssuesListLoaderData> => {
    const cookie = getCookie();

    try {
      const [list, labels] = await Promise.all([
        api.issues.list(
          data.owner,
          data.repo,
          { q: data.q, page: data.page },
          { cookie },
        ),
        fetchLabelsSafe(data.owner, data.repo, cookie),
      ]);

      return {
        list: {
          issues: list.issues ?? [],
          counts: list.counts ?? { open: 0, closed: 0 },
          total: list.total ?? 0,
        },
        labels,
      };
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) {
        return {
          list: { issues: [], counts: { open: 0, closed: 0 }, total: 0 },
          labels: [],
        };
      }
      throw err;
    }
  });

export interface NewIssueLoaderData {
  labels: Label[];
  collaborators: Collaborator[];
}

export const loadNewIssueDataFn = createServerFn({ method: "GET" })
  .validator((input: { owner: string; repo: string }) => input)
  .handler(async ({ data }): Promise<NewIssueLoaderData> => {
    const cookie = getCookie();
    const [labels, collaborators] = await Promise.all([
      fetchLabelsSafe(data.owner, data.repo, cookie),
      fetchCollaboratorsSafe(data.owner, data.repo, cookie),
    ]);

    return { labels, collaborators };
  });

export interface IssueDetailLoaderData {
  detail: IssueDetailResponse | null;
  labels: Label[];
  collaborators: Collaborator[];
}

export const loadIssueDetailFn = createServerFn({ method: "GET" })
  .validator((input: { owner: string; repo: string; number: number }) => input)
  .handler(async ({ data }): Promise<IssueDetailLoaderData> => {
    const cookie = getCookie();

    if (!Number.isFinite(data.number) || data.number <= 0) {
      return {
        detail: null,
        labels: [],
        collaborators: [],
      };
    }

    let detail: IssueDetailResponse | null = null;
    try {
      const res = await api.issues.get(data.owner, data.repo, data.number, {
        cookie,
      });
      detail = {
        issue: res.issue,
        comments: res.comments ?? [],
        mentioned_users: res.mentioned_users ?? [],
      };
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) {
        detail = null;
      } else {
        throw err;
      }
    }

    const [labels, collaborators] = detail
      ? await Promise.all([
          fetchLabelsSafe(data.owner, data.repo, cookie),
          fetchCollaboratorsSafe(data.owner, data.repo, cookie),
        ])
      : [[], []];

    return { detail, labels, collaborators };
  });

export interface PullsListLoaderData {
  list: PullsListResponse;
  labels: Label[];
}

export const loadPullsListFn = createServerFn({ method: "GET" })
  .validator(
    (input: { owner: string; repo: string; q?: string; page?: number }) =>
      input,
  )
  .handler(async ({ data }): Promise<PullsListLoaderData> => {
    const cookie = getCookie();

    try {
      const [list, labels] = await Promise.all([
        api.pulls.list(
          data.owner,
          data.repo,
          { q: data.q, page: data.page },
          { cookie },
        ),
        fetchLabelsSafe(data.owner, data.repo, cookie),
      ]);

      return {
        list: {
          pulls: list.pulls ?? [],
          counts: list.counts ?? { open: 0, merged: 0, closed: 0 },
          total: list.total ?? 0,
        },
        labels,
      };
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) {
        return {
          list: {
            pulls: [],
            counts: { open: 0, merged: 0, closed: 0 },
            total: 0,
          },
          labels: [],
        };
      }
      throw err;
    }
  });

export interface NewPullLoaderData {
  branches: BranchInfo[];
  forks: Repo[];
  labels: Label[];
  collaborators: Collaborator[];
}

export const loadNewPullDataFn = createServerFn({ method: "GET" })
  .validator((input: { owner: string; repo: string }) => input)
  .handler(async ({ data }): Promise<NewPullLoaderData> => {
    const cookie = getCookie();
    const [branchesRes, forksRes, labels, collaborators] = await Promise.all([
      api.git.branches(data.owner, data.repo, { cookie }).catch((): BranchesResponse => ({ branches: [] })),
      api.repos.listForks(data.owner, data.repo, { cookie }).catch((): ForksResponse => ({ forks: [] })),
      fetchLabelsSafe(data.owner, data.repo, cookie),
      fetchCollaboratorsSafe(data.owner, data.repo, cookie),
    ]);

    return {
      branches: branchesRes.branches ?? [],
      forks: forksRes.forks ?? [],
      labels,
      collaborators,
    };
  });

export interface PullDetailLoaderData {
  detail: PullDetailResponse | null;
  diff: PRDiffResponse | null;
  prerenderedByFile: Record<string, string>;
  labels: Label[];
  collaborators: Collaborator[];
}

export const loadPullDetailFn = createServerFn({ method: "GET" })
  .validator((input: { owner: string; repo: string; number: number }) => input)
  .handler(async ({ data }): Promise<PullDetailLoaderData> => {
    const cookie = getCookie();

    if (!Number.isFinite(data.number) || data.number <= 0) {
      return {
        detail: null,
        diff: null,
        prerenderedByFile: {},
        labels: [],
        collaborators: [],
      };
    }

    let detail: PullDetailResponse | null = null;
    try {
      const res = await api.pulls.get(data.owner, data.repo, data.number, {
        cookie,
      });
      detail = {
        pull: res.pull,
        comments: res.comments ?? [],
        reviews: res.reviews ?? [],
        inline_comments: res.inline_comments ?? [],
        commits: res.commits ?? [],
        mentioned_users: res.mentioned_users ?? [],
      };
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) {
        detail = null;
      } else {
        throw err;
      }
    }

    if (!detail) {
      return {
        detail: null,
        diff: null,
        prerenderedByFile: {},
        labels: [],
        collaborators: [],
      };
    }

    const [diff, labels, collaborators] = await Promise.all([
      // A larger patch comes back empty, and the browser fetches it.
      api.pulls
        .diff(
          data.owner,
          data.repo,
          data.number,
          { maxPatchBytes: MAX_SSR_PRELOAD_BYTES },
          { cookie },
        )
        .catch(() => null),
      fetchLabelsSafe(data.owner, data.repo, cookie),
      fetchCollaboratorsSafe(data.owner, data.repo, cookie),
    ]);

    let prerenderedByFile: Record<string, string> = {};
    if (diff?.patch) {
      const preloaded = await preloadHighlightedPatch({
        patch: diff.patch,
        theme: getThemeMode(cookie),
        diffStyle: "unified",
      });
      prerenderedByFile = preloaded.prerenderedByFile;
    }

    return {
      detail,
      diff,
      prerenderedByFile,
      labels,
      collaborators,
    };
  });
