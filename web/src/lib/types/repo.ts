// Mirrors backend/internal/store/repos.go.

import type { User } from "./user";

export interface RepoForkSource {
  id: number;
  owner_username: string;
  name: string;
}

export interface Repo {
  id: number;
  owner: User;
  name: string;
  description: string;
  website: string;
  is_private: boolean;
  default_branch: string;
  forked_from?: RepoForkSource | null;
  stars_count: number;
  forks_count: number;
  open_issues_count: number;
  open_prs_count: number;
  viewer_starred: boolean;
  viewer_watching: boolean;
  viewer_can_write: boolean;
  viewer_is_owner: boolean;
  require_approvals: boolean;
  required_approval_pct: number;
  allow_author_review: boolean;
  record_approval_bypass: boolean;
  clone_https_url: string;
  clone_ssh_url: string;
  created_at: string;
  updated_at: string;
}

export interface Collaborator {
  user: User;
  permission: CollaboratorPermission;
  created_at: string;
}

export type CollaboratorPermission = "read" | "write";

export interface BranchProtection {
  id: number;
  pattern: string;
  require_pull_request: boolean;
  bypass_users: User[];
  created_at: string;
  updated_at: string;
}
