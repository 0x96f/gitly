// Mirrors backend/internal/store/issues.go. DashboardIssue is web-only.

import type { User } from "./user";

export interface Label {
  id: number;
  repo_id: number;
  name: string;
  color: string; // hex without #, e.g. "5750f1"
  description: string;
}

export type IssueState = "open" | "closed";

export interface Issue {
  id: number;
  repo_id: number;
  number: number;
  author: User;
  title: string;
  body: string;
  state: IssueState;
  labels: Label[];
  assignees: User[];
  comments_count: number;
  closed_by?: User | null;
  closed_at?: string | null;
  created_at: string;
  updated_at: string;
}

export interface IssueComment {
  id: number;
  issue_id: number;
  author: User;
  body: string;
  created_at: string;
  updated_at: string;
}

export type DashboardIssue = Issue & {
  repo_owner: string;
  repo_name: string;
};
