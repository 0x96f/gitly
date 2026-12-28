// Mirrors backend/internal/store/pulls.go. DashboardPR is web-only.

import type { Label } from "./issue";
import type { User } from "./user";

export type PullRequestState = "open" | "closed" | "merged";

export type MergeStrategy = "merge" | "squash" | "rebase";

export interface PRReviewsSummary {
  approved: number;
  changes_requested: number;
}

export type PRReviewerState = "pending" | "approved" | "changes_requested";

export interface PRReviewer {
  user: User;
  state: PRReviewerState;
  auto_added: boolean;
  eligible: boolean;
}

export interface PRApprovalStatus {
  required: boolean;
  required_pct: number;
  reviewers_count: number;
  approvals: number;
  needed: number;
  changes_requested: number;
  satisfied: boolean;
  reason: string;
}

export interface PullRequest {
  id: number;
  repo_id: number;
  number: number;
  author: User;
  title: string;
  body: string;
  state: PullRequestState;
  base_branch: string;
  head_repo_id: number;
  head_repo_owner: string;
  head_repo_name: string;
  head_branch: string;
  base_sha: string;
  head_sha: string;
  merge_commit_sha?: string | null;
  merge_strategy?: string | null;
  mergeable: boolean;
  merged_by?: User | null;
  merged_at?: string | null;
  closed_at?: string | null;
  labels: Label[];
  assignees: User[];
  reviewers: PRReviewer[];
  approval_status: PRApprovalStatus | null;
  approvals_bypassed_by: User | null;
  comments_count: number;
  reviews_summary?: PRReviewsSummary;
  created_at: string;
  updated_at: string;
}

export interface PRComment {
  id: number;
  pr_id: number;
  author: User;
  body: string;
  created_at: string;
  updated_at: string;
}

export type PRReviewState = "approved" | "changes_requested" | "commented";

export interface PRReview {
  id: number;
  pr_id: number;
  author: User;
  state: PRReviewState;
  body: string;
  commit_sha: string;
  created_at: string;
}

export type PRInlineSide = "left" | "right";

export interface PRInlineComment {
  id: number;
  pr_id: number;
  review_id?: number | null;
  author: User;
  path: string;
  side: PRInlineSide;
  line: number;
  start_line?: number | null;
  commit_sha: string;
  body: string;
  resolved: boolean;
  reply_to_id?: number | null;
  created_at: string;
  updated_at: string;
}

export type DashboardPR = PullRequest & {
  repo_owner: string;
  repo_name: string;
};
