export type UserRole = "admin" | "user";

export interface User {
  id: number;
  username: string;
  email?: string;
  display_name: string;
  role: UserRole;
  is_active: boolean;
  pending_setup?: boolean;
  avatar_url?: string;
  created_at: string;
}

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

export interface Label {
  id: number;
  repo_id: number;
  name: string;
  color: string; // hex without #, e.g. "5750f1"
  description: string;
}

export interface TreeEntry {
  name: string;
  path: string;
  kind: "tree" | "blob";
  mode: string;
  size: number;
  last_commit?: CommitSummary | null;
}

export interface CommitSummary {
  sha: string;
  short_sha: string;
  subject: string;
  body?: string;
  author_name: string;
  author_email: string;
  author_username?: string;
  authored_at: string;
  parents?: string[];
}

export interface BranchInfo {
  name: string;
  sha: string;
  is_default: boolean;
  updated_at: string;
  subject: string;
}

export interface TagInfo {
  name: string;
  sha: string;
  message: string;
  created_at: string;
}

export interface LanguageStat {
  name: string;
  color: string;
  bytes: number;
  percentage: number;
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

export interface SSHKey {
  id: number;
  title: string;
  fingerprint: string;
  last_used_at: string | null;
  created_at: string;
}

export interface PersonalAccessToken {
  id: number;
  name: string;
  token_prefix: string;
  scopes: string[];
  expires_at: string | null;
  last_used_at: string | null;
  created_at: string;
}

export type CollaboratorPermission = "read" | "write";

export interface Collaborator {
  user: User;
  permission: CollaboratorPermission;
  created_at: string;
}

export interface Attachment {
  id: string | number;
  filename: string;
  url: string;
  content_type: string;
  size_bytes: number;
}

export interface ReadmeFile {
  name: string;
  path: string;
  content: string;
}

export interface DiffFileStat {
  path: string;
  old_path: string;
  status: string;
  additions: number;
  deletions: number;
}

export interface RepoOverview {
  ref: string;
  default_branch: string;
  is_empty: boolean;
  entries: TreeEntry[];
  commits: CommitSummary[];
  branches: BranchInfo[];
  tags: TagInfo[];
  counts: {
    commits: number;
    branches: number;
    tags: number;
  };
  languages: LanguageStat[];
  readme: ReadmeFile | null;
}

export interface TreeResponse {
  ref: string;
  path: string;
  entries: TreeEntry[];
  readme: ReadmeFile | null;
}

export interface BlobResponse {
  ref: string;
  path: string;
  name: string;
  size: number;
  lines: number;
  is_binary: boolean;
  content: string;
  last_commit: CommitSummary | null;
}

export interface CommitsResponse {
  ref: string;
  commits: CommitSummary[];
  has_more: boolean;
}

export interface CommitDetail {
  commit: CommitSummary;
  patch: string;
  /** True when the patch was over the server's size cap; patch is then "". */
  patch_truncated: boolean;
  files: DiffFileStat[];
}

export interface CompareResponse {
  base_sha: string;
  head_sha: string;
  mergeable: boolean;
  commits: CommitSummary[];
  patch: string;
  /** True when the patch was over the server's size cap; patch is then "". */
  patch_truncated: boolean;
  files: DiffFileStat[];
}

export interface PRDiffResponse {
  base_sha: string;
  head_sha: string;
  mergeable: boolean;
  conflict_files: string[];
  patch: string;
  /** True when the patch was over the server's size cap; patch is then "". */
  patch_truncated: boolean;
  files: DiffFileStat[];
  inline_comments: PRInlineComment[];
}

export type AuthLinkKind = "invite" | "reset";

/** Returned when a setup or reset link is opened (claimed). */
export interface AuthSetupClaim {
  kind: AuthLinkKind;
  username: string;
  email: string;
  display_name: string;
  /** One-time ticket for completeSetup. Keep it in memory only. */
  ticket: string;
  expires_at: string;
}

export type TwoFactorMethod = "totp" | "email" | "recovery";

/** Reply from login or setup when the user must pass a second step. */
export interface TwoFactorChallengeReply {
  two_factor_required: true;
  /** Keep in memory only. */
  challenge: string;
  methods: TwoFactorMethod[];
  expires_at: string;
  /** True when the server already emailed a code. */
  email_sent?: boolean;
}

export type LoginReply = { user: User } | TwoFactorChallengeReply;

export interface TwoFactorStatus {
  totp_enabled: boolean;
  email_enabled: boolean;
  recovery_codes_left: number;
  totp_available: boolean;
  email_available: boolean;
}

export interface TOTPSetup {
  secret: string;
  uri: string;
  /** PNG data URI. */
  qr_code: string;
}

export interface AdminCreateUserResponse {
  user: User;
  email_sent: boolean;
  /** Present only when the email could not be sent. */
  setup_url?: string;
}

export interface AdminResetUserResponse {
  ok: boolean;
  email_sent: boolean;
  /** Present only when the email could not be sent. */
  setup_url?: string;
}

export interface WatchResponse {
  watching: boolean;
}

export type DashboardIssue = Issue & {
  repo_owner: string;
  repo_name: string;
};

export type DashboardPR = PullRequest & {
  repo_owner: string;
  repo_name: string;
};

export interface UserDashboardResponse {
  repos: Repo[];
  starred: Repo[];
  recent_issues: DashboardIssue[];
  recent_prs: DashboardPR[];
}

export interface UserProfileResponse {
  user: User;
  repos: Repo[];
  pinned_repos: Repo[];
  readme: string;
  readme_mentioned_users: string[];
}

export interface PinnedReposResponse {
  pinned_repos: Repo[];
}

export interface ProfileReadmeResponse {
  readme: string;
  mentioned_users: string[];
}

export interface StarResponse {
  starred: boolean;
  stars_count: number;
}

export interface IssuesListResponse {
  issues: Issue[];
  counts: {
    open: number;
    closed: number;
  };
  total: number;
}

export interface IssueDetailResponse {
  issue: Issue;
  comments: IssueComment[];
  /** Active users mentioned in the issue and its comments. Only these are linked. */
  mentioned_users: string[];
}

export interface PullsListResponse {
  pulls: PullRequest[];
  counts: {
    open: number;
    merged: number;
    closed: number;
  };
  total: number;
}

export interface PullDetailResponse {
  pull: PullRequest;
  comments: PRComment[];
  reviews: PRReview[];
  inline_comments: PRInlineComment[];
  commits: CommitSummary[];
  /** Active users mentioned in the PR, its comments, and its reviews. Only these are linked. */
  mentioned_users: string[];
}

/** Instance branding from the web server env (GITLY_INSTANCE_NAME and GITLY_INSTANCE_DESCRIPTION). */
export interface InstanceInfo {
  name: string;
  description: string;
}
