import { createServerFn } from "@tanstack/react-start";
import { getRequestHeader } from "@tanstack/react-start/server";
import { api } from "./api";
import { ApiError } from "./api/client";
import {
  MAX_SSR_PRELOAD_BYTES,
  preloadHighlightedFile,
  preloadHighlightedPatch,
} from "./diffs";
import { getThemeMode } from "./theme";
import type { CommitDetail, CommitsResponse, RepoOverview, TreeResponse } from "./types/api";
import type { BlobResponse, BranchInfo, TagInfo } from "./types/git";
import type { Label } from "./types/issue";
import type { BranchProtection, Collaborator, Repo } from "./types/repo";
import type { User } from "./types/user";

function getCookieHeader(): string | undefined {
  return getRequestHeader("cookie") ?? undefined;
}

function cleanSplat(raw?: string): string {
  if (!raw) return "";
  return raw
    .replace(/^\/+/, "")
    .replace(/\/+$/, "")
    .split("/")
    .map((segment) => {
      try {
        return decodeURIComponent(segment);
      } catch {
        return segment;
      }
    })
    .join("/");
}

function resolveRefAndPathFromSplat(
  rawSplat: string | undefined,
  branches: BranchInfo[],
  tags: TagInfo[],
): { ref?: string; path: string } {
  const splat = cleanSplat(rawSplat);
  if (!splat) {
    return { ref: undefined, path: "" };
  }

  const refNames = [
    ...branches.map((b) => b.name),
    ...tags.map((t) => t.name),
  ].sort((a, b) => b.length - a.length);

  for (const name of refNames) {
    if (splat === name) {
      return { ref: name, path: "" };
    }
    if (splat.startsWith(`${name}/`)) {
      return { ref: name, path: splat.slice(name.length + 1) };
    }
  }

  const slashIndex = splat.indexOf("/");
  if (slashIndex === -1) {
    return { ref: splat, path: "" };
  }
  return {
    ref: splat.slice(0, slashIndex),
    path: splat.slice(slashIndex + 1),
  };
}

export const getRepoFn = createServerFn({ method: "GET" })
  .validator((input: { owner: string; repo: string }) => input)
  .handler(async ({ data }): Promise<Repo | null> => {
    const cookie = getCookieHeader();
    try {
      const res = await api.repos.get(data.owner, data.repo, { cookie });
      return res.repo;
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) {
        return null;
      }
      throw err;
    }
  });

export interface RepoOverviewLoaderData {
  overview: RepoOverview | null;
  notFound: boolean;
  error?: string;
}

export const getRepoOverviewFn = createServerFn({ method: "GET" })
  .validator((input: { owner: string; repo: string; ref?: string }) => input)
  .handler(async ({ data }): Promise<RepoOverviewLoaderData> => {
    const cookie = getCookieHeader();
    try {
      const overview = await api.git.overview(data.owner, data.repo, data.ref, {
        cookie,
      });
      return { overview, notFound: false };
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) {
        return { overview: null, notFound: true, error: err.message };
      }
      return {
        overview: null,
        notFound: false,
        error:
          err instanceof Error
            ? err.message
            : "Failed to load repository overview",
      };
    }
  });

export interface RepoTreeLoaderData {
  tree: TreeResponse | null;
  branches: BranchInfo[];
  tags: TagInfo[];
  resolvedRef: string;
  resolvedPath: string;
  notFound: boolean;
  error?: string;
}

export const getRepoTreeFn = createServerFn({ method: "GET" })
  .validator(
    (input: {
      owner: string;
      repo: string;
      splat?: string;
      ref?: string;
      path?: string;
    }) => input,
  )
  .handler(async ({ data }): Promise<RepoTreeLoaderData> => {
    const cookie = getCookieHeader();

    const [branchesRes, tagsRes] = await Promise.all([
      api.git
        .branches(data.owner, data.repo, { cookie })
        .catch(() => ({ branches: [] })),
      api.git
        .tags(data.owner, data.repo, { cookie })
        .catch(() => ({ tags: [] })),
    ]);
    const branches = branchesRes.branches ?? [];
    const tags = tagsRes.tags ?? [];

    let ref = data.ref;
    let path = data.path ?? "";
    if (!ref && data.splat) {
      const resolved = resolveRefAndPathFromSplat(data.splat, branches, tags);
      ref = resolved.ref;
      path = data.path ?? resolved.path;
    } else if (ref && data.splat && !data.path) {
      path = cleanSplat(data.splat);
    }

    try {
      const tree = await api.git.tree(
        data.owner,
        data.repo,
        { ref, path },
        { cookie },
      );
      return {
        tree,
        branches,
        tags,
        resolvedRef: tree.ref || ref || "",
        resolvedPath: tree.path ?? path,
        notFound: false,
      };
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) {
        return {
          tree: null,
          branches,
          tags,
          resolvedRef: ref || "",
          resolvedPath: path,
          notFound: true,
          error: err.message,
        };
      }
      return {
        tree: null,
        branches,
        tags,
        resolvedRef: ref || "",
        resolvedPath: path,
        notFound: false,
        error:
          err instanceof Error ? err.message : "Failed to load directory tree",
      };
    }
  });

export interface RepoBlobLoaderData {
  blob: BlobResponse | null;
  prerenderedHTML?: string;
  branches: BranchInfo[];
  tags: TagInfo[];
  resolvedRef: string;
  resolvedPath: string;
  notFound: boolean;
  error?: string;
}

export const getRepoBlobFn = createServerFn({ method: "GET" })
  .validator(
    (input: {
      owner: string;
      repo: string;
      splat?: string;
      ref?: string;
      path?: string;
    }) => input,
  )
  .handler(async ({ data }): Promise<RepoBlobLoaderData> => {
    const cookie = getCookieHeader();
    const theme = getThemeMode(cookie);

    const [branchesRes, tagsRes] = await Promise.all([
      api.git
        .branches(data.owner, data.repo, { cookie })
        .catch(() => ({ branches: [] })),
      api.git
        .tags(data.owner, data.repo, { cookie })
        .catch(() => ({ tags: [] })),
    ]);
    const branches = branchesRes.branches ?? [];
    const tags = tagsRes.tags ?? [];

    let ref = data.ref;
    let path = data.path ?? "";
    if (!ref && data.splat) {
      const resolved = resolveRefAndPathFromSplat(data.splat, branches, tags);
      ref = resolved.ref;
      path = data.path ?? resolved.path;
    } else if (ref && data.splat && !data.path) {
      path = cleanSplat(data.splat);
    }

    if (!path) {
      return {
        blob: null,
        branches,
        tags,
        resolvedRef: ref || "",
        resolvedPath: "",
        notFound: true,
        error: "File path is required",
      };
    }

    try {
      const blob = await api.git.blob(
        data.owner,
        data.repo,
        { ref, path },
        { cookie },
      );
      let prerenderedHTML: string | undefined;
      if (!blob.is_binary && blob.content) {
        prerenderedHTML = await preloadHighlightedFile({
          name: blob.path || blob.name,
          contents: blob.content,
          theme,
          disableFileHeader: true,
        });
      }
      return {
        blob,
        prerenderedHTML,
        branches,
        tags,
        resolvedRef: blob.ref || ref || "",
        resolvedPath: blob.path || path,
        notFound: false,
      };
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) {
        return {
          blob: null,
          branches,
          tags,
          resolvedRef: ref || "",
          resolvedPath: path,
          notFound: true,
          error: err.message,
        };
      }
      return {
        blob: null,
        branches,
        tags,
        resolvedRef: ref || "",
        resolvedPath: path,
        notFound: false,
        error: err instanceof Error ? err.message : "Failed to load file",
      };
    }
  });

export interface RepoCommitsLoaderData {
  data: CommitsResponse | null;
  branches: BranchInfo[];
  tags: TagInfo[];
  resolvedRef: string;
  resolvedPath: string;
  page: number;
  notFound: boolean;
  error?: string;
}

export const getRepoCommitsFn = createServerFn({ method: "GET" })
  .validator(
    (input: {
      owner: string;
      repo: string;
      splat?: string;
      ref?: string;
      path?: string;
      page?: number;
      per_page?: number;
    }) => input,
  )
  .handler(async ({ data }): Promise<RepoCommitsLoaderData> => {
    const cookie = getCookieHeader();
    const page = Math.max(1, data.page ?? 1);
    const per_page = data.per_page ?? 30;

    const [branchesRes, tagsRes] = await Promise.all([
      api.git
        .branches(data.owner, data.repo, { cookie })
        .catch(() => ({ branches: [] })),
      api.git
        .tags(data.owner, data.repo, { cookie })
        .catch(() => ({ tags: [] })),
    ]);
    const branches = branchesRes.branches ?? [];
    const tags = tagsRes.tags ?? [];

    let ref = data.ref;
    let path = data.path ?? "";
    if (!ref && data.splat) {
      const resolved = resolveRefAndPathFromSplat(data.splat, branches, tags);
      ref = resolved.ref;
      if (!path) {
        path = resolved.path;
      }
    }

    try {
      const res = await api.git.commits(
        data.owner,
        data.repo,
        {
          ref: ref || undefined,
          path: path || undefined,
          page,
          per_page,
        },
        { cookie },
      );
      return {
        data: res,
        branches,
        tags,
        resolvedRef: res.ref || ref || "",
        resolvedPath: path,
        page,
        notFound: false,
      };
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) {
        return {
          data: null,
          branches,
          tags,
          resolvedRef: ref || "",
          resolvedPath: path,
          page,
          notFound: true,
          error: err.message,
        };
      }
      return {
        data: null,
        branches,
        tags,
        resolvedRef: ref || "",
        resolvedPath: path,
        page,
        notFound: false,
        error: err instanceof Error ? err.message : "Failed to load commits",
      };
    }
  });

export interface RepoCommitDetailLoaderData {
  detail: CommitDetail | null;
  prerenderedByFile: Record<string, string>;
  notFound: boolean;
  error?: string;
}

export const getRepoCommitDetailFn = createServerFn({ method: "GET" })
  .validator((input: { owner: string; repo: string; sha: string }) => input)
  .handler(async ({ data }): Promise<RepoCommitDetailLoaderData> => {
    const cookie = getCookieHeader();
    const theme = getThemeMode(cookie);
    try {
      // A larger patch comes back empty, and the browser fetches it.
      const detail = await api.git.commit(
        data.owner,
        data.repo,
        data.sha,
        { maxPatchBytes: MAX_SSR_PRELOAD_BYTES },
        { cookie },
      );
      const preloaded = detail.patch
        ? await preloadHighlightedPatch({
            patch: detail.patch,
            theme,
            diffStyle: "unified",
            disableFileHeader: true,
          })
        : { prerenderedByFile: {} };

      return {
        detail,
        prerenderedByFile: preloaded.prerenderedByFile,
        notFound: false,
      };
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) {
        return {
          detail: null,
          prerenderedByFile: {},
          notFound: true,
          error: err.message,
        };
      }
      return {
        detail: null,
        prerenderedByFile: {},
        notFound: false,
        error: err instanceof Error ? err.message : "Failed to load commit",
      };
    }
  });

export const getRepoBranchesFn = createServerFn({ method: "GET" })
  .validator((input: { owner: string; repo: string }) => input)
  .handler(async ({ data }): Promise<{ branches: BranchInfo[] }> => {
    const cookie = getCookieHeader();
    try {
      const res = await api.git.branches(data.owner, data.repo, { cookie });
      return { branches: res.branches ?? [] };
    } catch {
      return { branches: [] };
    }
  });

export const getRepoTagsFn = createServerFn({ method: "GET" })
  .validator((input: { owner: string; repo: string }) => input)
  .handler(async ({ data }): Promise<{ tags: TagInfo[] }> => {
    const cookie = getCookieHeader();
    try {
      const res = await api.git.tags(data.owner, data.repo, { cookie });
      return { tags: res.tags ?? [] };
    } catch {
      return { tags: [] };
    }
  });

export const getRepoStarsFn = createServerFn({ method: "GET" })
  .validator((input: { owner: string; repo: string }) => input)
  .handler(async ({ data }): Promise<{ users: User[] }> => {
    const cookie = getCookieHeader();
    try {
      const res = await api.repos.listStars(data.owner, data.repo, { cookie });
      return { users: res.users ?? [] };
    } catch {
      return { users: [] };
    }
  });

export const getRepoForksFn = createServerFn({ method: "GET" })
  .validator((input: { owner: string; repo: string }) => input)
  .handler(async ({ data }): Promise<{ forks: Repo[] }> => {
    const cookie = getCookieHeader();
    try {
      const res = await api.repos.listForks(data.owner, data.repo, { cookie });
      return { forks: res.forks ?? [] };
    } catch {
      return { forks: [] };
    }
  });

export interface RepoSettingsLoaderData {
  collaborators: Collaborator[];
  branchProtections: BranchProtection[];
  labels: Label[];
  branches: BranchInfo[];
}

export const getRepoSettingsDataFn = createServerFn({ method: "GET" })
  .validator((input: { owner: string; repo: string }) => input)
  .handler(async ({ data }): Promise<RepoSettingsLoaderData> => {
    const cookie = getCookieHeader();
    const [collabRes, protectionsRes, labelsRes, branchesRes] = await Promise.all([
      api.repos
        .listCollaborators(data.owner, data.repo, { cookie })
        .catch(() => ({ collaborators: [] })),
      api.repos
        .listBranchProtections(data.owner, data.repo, { cookie })
        .catch(() => ({ branch_protections: [] })),
      api.labels
        .list(data.owner, data.repo, { cookie })
        .catch(() => ({ labels: [] })),
      api.git
        .branches(data.owner, data.repo, { cookie })
        .catch(() => ({ branches: [] })),
    ]);
    return {
      collaborators: collabRes.collaborators ?? [],
      branchProtections: protectionsRes.branch_protections ?? [],
      labels: labelsRes.labels ?? [],
      branches: branchesRes.branches ?? [],
    };
  });
