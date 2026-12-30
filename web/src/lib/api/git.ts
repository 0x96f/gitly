import type {
  BranchesResponse,
  CommitDetail,
  CommitsResponse,
  CompareResponse,
  RepoOverview,
  TagsResponse,
  TreeResponse,
} from "../types/api";
import type { BlobResponse } from "../types/git";
import type { ApiRequestOptions } from "./client";
import { apiFetch, buildQuery, encodeSeg } from "./client";

export const git = {
  overview(
    owner: string,
    repo: string,
    ref?: string,
    opts?: ApiRequestOptions,
  ) {
    return apiFetch<RepoOverview>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/overview${buildQuery({ ref })}`,
      opts,
    );
  },
  tree(
    owner: string,
    repo: string,
    params?: { ref?: string; path?: string },
    opts?: ApiRequestOptions,
  ) {
    return apiFetch<TreeResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/tree${buildQuery({
        ref: params?.ref,
        path: params?.path,
      })}`,
      opts,
    );
  },
  blob(
    owner: string,
    repo: string,
    params: { ref?: string; path: string },
    opts?: ApiRequestOptions,
  ) {
    return apiFetch<BlobResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/blob${buildQuery({
        ref: params.ref,
        path: params.path,
      })}`,
      opts,
    );
  },
  rawUrl(
    owner: string,
    repo: string,
    params: { ref?: string; path: string },
  ): string {
    return `/api/v1/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/raw${buildQuery(
      {
        ref: params.ref,
        path: params.path,
      },
    )}`;
  },
  archiveUrl(
    owner: string,
    repo: string,
    ref: string,
    format: "tar.gz" | "zip" = "tar.gz",
  ): string {
    return `/api/v1/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/archive/${encodeSeg(ref)}${buildQuery({ format })}`;
  },
  commits(
    owner: string,
    repo: string,
    params?: {
      ref?: string;
      path?: string;
      page?: number;
      per_page?: number;
    },
    opts?: ApiRequestOptions,
  ) {
    return apiFetch<CommitsResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/commits${buildQuery({
        ref: params?.ref,
        path: params?.path,
        page: params?.page,
        per_page: params?.per_page,
      })}`,
      opts,
    );
  },
  commit(
    owner: string,
    repo: string,
    sha: string,
    params?: { maxPatchBytes?: number },
    opts?: ApiRequestOptions,
  ) {
    return apiFetch<CommitDetail>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/commits/${encodeSeg(sha)}${buildQuery({
        max_patch_bytes: params?.maxPatchBytes,
      })}`,
      opts,
    );
  },
  branches(owner: string, repo: string, opts?: ApiRequestOptions) {
    return apiFetch<BranchesResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/branches`,
      opts,
    );
  },
  tags(owner: string, repo: string, opts?: ApiRequestOptions) {
    return apiFetch<TagsResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/tags`,
      opts,
    );
  },
  compare(
    owner: string,
    repo: string,
    params: { base: string; head: string; head_repo?: string },
    opts?: ApiRequestOptions,
  ) {
    return apiFetch<CompareResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/compare${buildQuery({
        base: params.base,
        head: params.head,
        head_repo: params.head_repo,
      })}`,
      opts,
    );
  },
};
