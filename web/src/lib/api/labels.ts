import type { LabelResponse, LabelsResponse, OKResponse } from "../types/api";
import type { ApiRequestOptions } from "./client";
import { apiFetch, encodeSeg, jsonRequest } from "./client";

export const labels = {
  list(owner: string, repo: string, opts?: ApiRequestOptions) {
    return apiFetch<LabelsResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/labels`,
      opts,
    );
  },
  create(
    owner: string,
    repo: string,
    body: { name: string; color: string; description?: string },
  ) {
    return apiFetch<LabelResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/labels`,
      jsonRequest("POST", body),
    );
  },
  update(
    owner: string,
    repo: string,
    id: number,
    body: { name?: string; color?: string; description?: string },
  ) {
    return apiFetch<LabelResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/labels/${id}`,
      jsonRequest("PATCH", body),
    );
  },
  delete(owner: string, repo: string, id: number) {
    return apiFetch<OKResponse>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/labels/${id}`,
      jsonRequest("DELETE"),
    );
  },
};
