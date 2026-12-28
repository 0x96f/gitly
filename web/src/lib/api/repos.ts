import type {
  CollaboratorResponse,
  CollaboratorsResponse,
  ForksResponse,
  OKResponse,
  RepoResponse,
  StarResponse,
  UsersResponse,
  WatchResponse,
} from "../types/api";
import type { CollaboratorPermission } from "../types/repo";
import type { ApiRequestOptions } from "./client";
import { apiFetch, encodeSeg, jsonRequest } from "./client";

export const repos = {
  create(body: {
    name: string;
    description?: string;
    website?: string;
    is_private?: boolean;
    init_readme?: boolean;
  }) {
    return apiFetch<RepoResponse>("/repos", jsonRequest("POST", body));
  },
  get(owner: string, repo: string, opts?: ApiRequestOptions) {
    return apiFetch<RepoResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}`,
      opts,
    );
  },
  update(
    owner: string,
    repo: string,
    body: {
      name?: string;
      description?: string;
      website?: string;
      is_private?: boolean;
      default_branch?: string;
      require_approvals?: boolean;
      required_approval_pct?: number;
      allow_author_review?: boolean;
      record_approval_bypass?: boolean;
    },
  ) {
    return apiFetch<RepoResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}`,
      jsonRequest("PATCH", body),
    );
  },
  delete(owner: string, repo: string) {
    return apiFetch<OKResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}`,
      jsonRequest("DELETE"),
    );
  },
  listCollaborators(owner: string, repo: string, opts?: ApiRequestOptions) {
    return apiFetch<CollaboratorsResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/collaborators`,
      opts,
    );
  },
  addCollaborator(
    owner: string,
    repo: string,
    body: { username: string; permission: CollaboratorPermission },
  ) {
    return apiFetch<CollaboratorResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/collaborators`,
      jsonRequest("POST", body),
    );
  },
  removeCollaborator(owner: string, repo: string, username: string) {
    return apiFetch<OKResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/collaborators/${encodeSeg(username)}`,
      jsonRequest("DELETE"),
    );
  },
  star(owner: string, repo: string) {
    return apiFetch<StarResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/star`,
      jsonRequest("PUT"),
    );
  },
  unstar(owner: string, repo: string) {
    return apiFetch<StarResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/star`,
      jsonRequest("DELETE"),
    );
  },
  watch(owner: string, repo: string) {
    return apiFetch<WatchResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/watch`,
      jsonRequest("PUT"),
    );
  },
  unwatch(owner: string, repo: string) {
    return apiFetch<WatchResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/watch`,
      jsonRequest("DELETE"),
    );
  },
  listStars(owner: string, repo: string, opts?: ApiRequestOptions) {
    return apiFetch<UsersResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/stars`,
      opts,
    );
  },
  fork(owner: string, repo: string, body?: { name?: string }) {
    return apiFetch<RepoResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/fork`,
      jsonRequest("POST", body ?? {}),
    );
  },
  listForks(owner: string, repo: string, opts?: ApiRequestOptions) {
    return apiFetch<ForksResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/forks`,
      opts,
    );
  },
};
