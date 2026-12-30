import type {
  AssigneesResponse,
  InlineCommentResponse,
  LabelsResponse,
  OKResponse,
  PRCommentResponse,
  PRDiffResponse,
  PRReviewResponse,
  PullDetailResponse,
  PullResponse,
  PullsListResponse,
  PullUpdatedResponse,
  ReviewersResponse,
} from "../types/api";
import type {
  MergeStrategy,
  PRInlineSide,
  PRReviewState,
  PullRequestState,
} from "../types/pull";
import type { ApiRequestOptions } from "./client";
import { apiFetch, buildQuery, encodeSeg, jsonRequest } from "./client";

export const pulls = {
  list(
    owner: string,
    repo: string,
    params?: { q?: string; page?: number },
    opts?: ApiRequestOptions,
  ) {
    return apiFetch<PullsListResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/pulls${buildQuery({
        q: params?.q,
        page: params?.page,
      })}`,
      opts,
    );
  },
  create(
    owner: string,
    repo: string,
    body: {
      title: string;
      body?: string;
      base_branch: string;
      head_branch: string;
      head_repo?: string;
      label_ids?: number[];
      assignee_ids?: number[];
    },
  ) {
    return apiFetch<PullResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/pulls`,
      jsonRequest("POST", body),
    );
  },
  get(owner: string, repo: string, number: number, opts?: ApiRequestOptions) {
    return apiFetch<PullDetailResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/pulls/${number}`,
      opts,
    );
  },
  diff(
    owner: string,
    repo: string,
    number: number,
    params?: { maxPatchBytes?: number },
    opts?: ApiRequestOptions,
  ) {
    return apiFetch<PRDiffResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/pulls/${number}/diff${buildQuery({
        max_patch_bytes: params?.maxPatchBytes,
      })}`,
      opts,
    );
  },
  update(
    owner: string,
    repo: string,
    number: number,
    body: {
      title?: string;
      body?: string;
      state?: Exclude<PullRequestState, "merged">;
    },
  ) {
    return apiFetch<PullUpdatedResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/pulls/${number}`,
      jsonRequest("PATCH", body),
    );
  },
  addComment(
    owner: string,
    repo: string,
    number: number,
    body: { body: string },
  ) {
    return apiFetch<PRCommentResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/pulls/${number}/comments`,
      jsonRequest("POST", body),
    );
  },
  updateComment(
    owner: string,
    repo: string,
    number: number,
    commentId: number,
    body: { body: string },
  ) {
    return apiFetch<PRCommentResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/pulls/${number}/comments/${commentId}`,
      jsonRequest("PATCH", body),
    );
  },
  deleteComment(
    owner: string,
    repo: string,
    number: number,
    commentId: number,
  ) {
    return apiFetch<OKResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/pulls/${number}/comments/${commentId}`,
      jsonRequest("DELETE"),
    );
  },
  createReview(
    owner: string,
    repo: string,
    number: number,
    body: {
      state: PRReviewState;
      body?: string;
      inline_comments?: Array<{
        path: string;
        side: PRInlineSide;
        line: number;
        start_line?: number;
        body: string;
      }>;
    },
  ) {
    return apiFetch<PRReviewResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/pulls/${number}/reviews`,
      jsonRequest("POST", body),
    );
  },
  createInlineComment(
    owner: string,
    repo: string,
    number: number,
    body: {
      path: string;
      side: PRInlineSide;
      line: number;
      start_line?: number;
      commit_sha?: string;
      body: string;
      reply_to_id?: number;
    },
  ) {
    return apiFetch<InlineCommentResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/pulls/${number}/inline-comments`,
      jsonRequest("POST", body),
    );
  },
  updateInlineComment(
    owner: string,
    repo: string,
    number: number,
    commentId: number,
    body: { body?: string; resolved?: boolean },
  ) {
    return apiFetch<InlineCommentResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/pulls/${number}/inline-comments/${commentId}`,
      jsonRequest("PATCH", body),
    );
  },
  deleteInlineComment(
    owner: string,
    repo: string,
    number: number,
    commentId: number,
  ) {
    return apiFetch<OKResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/pulls/${number}/inline-comments/${commentId}`,
      jsonRequest("DELETE"),
    );
  },
  merge(
    owner: string,
    repo: string,
    number: number,
    body: {
      strategy: MergeStrategy;
      commit_title?: string;
      commit_message?: string;
      delete_branch?: boolean;
      bypass_approvals?: boolean;
    },
  ) {
    return apiFetch<PullResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/pulls/${number}/merge`,
      jsonRequest("POST", body),
    );
  },
  setLabels(owner: string, repo: string, number: number, label_ids: number[]) {
    return apiFetch<LabelsResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/pulls/${number}/labels`,
      jsonRequest("PUT", { label_ids }),
    );
  },
  setAssignees(
    owner: string,
    repo: string,
    number: number,
    user_ids: number[],
  ) {
    return apiFetch<AssigneesResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/pulls/${number}/assignees`,
      jsonRequest("PUT", { user_ids }),
    );
  },
  setReviewers(
    owner: string,
    repo: string,
    number: number,
    user_ids: number[],
  ) {
    return apiFetch<ReviewersResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/pulls/${number}/reviewers`,
      jsonRequest("PUT", { user_ids }),
    );
  },
};
