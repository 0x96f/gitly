import { createServerFn } from "@tanstack/react-start";
import { getRequestHeader } from "@tanstack/react-start/server";
import { api, ApiError } from "~/lib/api";
import { preloadHighlightedPatch } from "~/lib/diffs";
import { getThemeMode } from "~/lib/theme";
import type {
  BranchInfo,
  Collaborator,
  IssueDetailResponse,
  IssuesListResponse,
  Label,
  PRDiffResponse,
  PullDetailResponse,
  PullsListResponse,
  Repo,
  User,
} from "~/lib/types";

function getCookie(): string | undefined {
  return getRequestHeader("cookie") ?? undefined;
}

function getServerTheme(cookie?: string): "light" | "dark" {
  const mode = getThemeMode(cookie ?? "");
  return mode === "dark" ? "dark" : "light";
}

async function fetchCurrentUser(cookie?: string): Promise<User | null> {
  try {
    const res = await api.auth.me({ cookie });
    return res.user ?? null;
  } catch {
    return null;
  }
}

async function fetchRepoSafe(
  owner: string,
  repo: string,
  cookie?: string,
): Promise<Repo | null> {
  try {
    const res = await api.repos.get(owner, repo, { cookie });
    return res.repo;
  } catch (err) {
    if (err instanceof ApiError && err.status === 404) {
      return null;
    }
    throw err;
  }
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
  currentUser: User | null;
  repo: Repo | null;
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
    const [currentUser, repo] = await Promise.all([
      fetchCurrentUser(cookie),
      fetchRepoSafe(data.owner, data.repo, cookie),
    ]);

    if (!repo) {
      return {
        currentUser,
        repo: null,
        list: { issues: [], counts: { open: 0, closed: 0 }, total: 0 },
        labels: [],
      };
    }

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
      currentUser,
      repo,
      list: {
        issues: list.issues ?? [],
        counts: list.counts ?? { open: 0, closed: 0 },
        total: list.total ?? 0,
      },
      labels,
    };
  });

export interface NewIssueLoaderData {
  currentUser: User | null;
  repo: Repo | null;
  labels: Label[];
  collaborators: Collaborator[];
}

export const loadNewIssueDataFn = createServerFn({ method: "GET" })
  .validator((input: { owner: string; repo: string }) => input)
  .handler(async ({ data }): Promise<NewIssueLoaderData> => {
    const cookie = getCookie();
    const [currentUser, repo] = await Promise.all([
      fetchCurrentUser(cookie),
      fetchRepoSafe(data.owner, data.repo, cookie),
    ]);

    if (!repo) {
      return { currentUser, repo: null, labels: [], collaborators: [] };
    }

    const [labels, collaborators] = await Promise.all([
      fetchLabelsSafe(data.owner, data.repo, cookie),
      fetchCollaboratorsSafe(data.owner, data.repo, cookie),
    ]);

    return { currentUser, repo, labels, collaborators };
  });

export interface IssueDetailLoaderData {
  currentUser: User | null;
  repo: Repo | null;
  detail: IssueDetailResponse | null;
  labels: Label[];
  collaborators: Collaborator[];
}

export const loadIssueDetailFn = createServerFn({ method: "GET" })
  .validator((input: { owner: string; repo: string; number: number }) => input)
  .handler(async ({ data }): Promise<IssueDetailLoaderData> => {
    const cookie = getCookie();
    const [currentUser, repo] = await Promise.all([
      fetchCurrentUser(cookie),
      fetchRepoSafe(data.owner, data.repo, cookie),
    ]);

    if (!repo || !Number.isFinite(data.number) || data.number <= 0) {
      return {
        currentUser,
        repo,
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

    return { currentUser, repo, detail, labels, collaborators };
  });

export interface PullsListLoaderData {
  currentUser: User | null;
  repo: Repo | null;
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
    const [currentUser, repo] = await Promise.all([
      fetchCurrentUser(cookie),
      fetchRepoSafe(data.owner, data.repo, cookie),
    ]);

    if (!repo) {
      return {
        currentUser,
        repo: null,
        list: {
          pulls: [],
          counts: { open: 0, merged: 0, closed: 0 },
          total: 0,
        },
        labels: [],
      };
    }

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
      currentUser,
      repo,
      list: {
        pulls: list.pulls ?? [],
        counts: list.counts ?? { open: 0, merged: 0, closed: 0 },
        total: list.total ?? 0,
      },
      labels,
    };
  });

export interface NewPullLoaderData {
  currentUser: User | null;
  repo: Repo | null;
  branches: BranchInfo[];
  forks: Repo[];
  labels: Label[];
  collaborators: Collaborator[];
}

export const loadNewPullDataFn = createServerFn({ method: "GET" })
  .validator((input: { owner: string; repo: string }) => input)
  .handler(async ({ data }): Promise<NewPullLoaderData> => {
    const cookie = getCookie();
    const [currentUser, repo] = await Promise.all([
      fetchCurrentUser(cookie),
      fetchRepoSafe(data.owner, data.repo, cookie),
    ]);

    if (!repo) {
      return {
        currentUser,
        repo: null,
        branches: [],
        forks: [],
        labels: [],
        collaborators: [],
      };
    }

    const [branchesRes, forksRes, labels, collaborators] = await Promise.all([
      api.git.branches(data.owner, data.repo, { cookie }).catch(() => ({
        branches: [] as BranchInfo[],
      })),
      api.repos.listForks(data.owner, data.repo, { cookie }).catch(() => ({
        forks: [] as Repo[],
      })),
      fetchLabelsSafe(data.owner, data.repo, cookie),
      fetchCollaboratorsSafe(data.owner, data.repo, cookie),
    ]);

    return {
      currentUser,
      repo,
      branches: branchesRes.branches ?? [],
      forks: forksRes.forks ?? [],
      labels,
      collaborators,
    };
  });

export interface PullDetailLoaderData {
  currentUser: User | null;
  repo: Repo | null;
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
    const [currentUser, repo] = await Promise.all([
      fetchCurrentUser(cookie),
      fetchRepoSafe(data.owner, data.repo, cookie),
    ]);

    if (!repo || !Number.isFinite(data.number) || data.number <= 0) {
      return {
        currentUser,
        repo,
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
        currentUser,
        repo,
        detail: null,
        diff: null,
        prerenderedByFile: {},
        labels: [],
        collaborators: [],
      };
    }

    const [diff, labels, collaborators] = await Promise.all([
      api.pulls
        .diff(data.owner, data.repo, data.number, { cookie })
        .catch(() => null),
      fetchLabelsSafe(data.owner, data.repo, cookie),
      fetchCollaboratorsSafe(data.owner, data.repo, cookie),
    ]);

    let prerenderedByFile: Record<string, string> = {};
    if (diff?.patch) {
      const preloaded = await preloadHighlightedPatch({
        patch: diff.patch,
        theme: getServerTheme(cookie),
        diffStyle: "unified",
      });
      prerenderedByFile = preloaded.prerenderedByFile;
    }

    return {
      currentUser,
      repo,
      detail,
      diff,
      prerenderedByFile,
      labels,
      collaborators,
    };
  });
