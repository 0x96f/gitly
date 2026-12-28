import type {
  AssigneesResponse,
  IssueCommentResponse,
  IssueCreatedResponse,
  IssueDetailResponse,
  IssuesListResponse,
  IssueUpdatedResponse,
  LabelsResponse,
  OKResponse,
} from "../types/api";
import type { IssueState } from "../types/issue";
import type { ApiRequestOptions } from "./client";
import { apiFetch, buildQuery, encodeSeg, jsonRequest } from "./client";

export const issues = {
  list(
    owner: string,
    repo: string,
    params?: { q?: string; page?: number },
    opts?: ApiRequestOptions,
  ) {
    return apiFetch<IssuesListResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/issues${buildQuery({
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
      label_ids?: number[];
      assignee_ids?: number[];
    },
  ) {
    return apiFetch<IssueCreatedResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/issues`,
      jsonRequest("POST", body),
    );
  },
  get(owner: string, repo: string, number: number, opts?: ApiRequestOptions) {
    return apiFetch<IssueDetailResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/issues/${number}`,
      opts,
    );
  },
  update(
    owner: string,
    repo: string,
    number: number,
    body: { title?: string; body?: string; state?: IssueState },
  ) {
    return apiFetch<IssueUpdatedResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/issues/${number}`,
      jsonRequest("PATCH", body),
    );
  },
  addComment(
    owner: string,
    repo: string,
    number: number,
    body: { body: string },
  ) {
    return apiFetch<IssueCommentResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/issues/${number}/comments`,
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
    return apiFetch<IssueCommentResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/issues/${number}/comments/${commentId}`,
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
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/issues/${number}/comments/${commentId}`,
      jsonRequest("DELETE"),
    );
  },
  setLabels(owner: string, repo: string, number: number, label_ids: number[]) {
    return apiFetch<LabelsResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/issues/${number}/labels`,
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
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/issues/${number}/assignees`,
      jsonRequest("PUT", { user_ids }),
    );
  },
};
