// Hand-written mirror of the Go response structs in backend/internal/api/types.
// Each type has the same name as its Go struct and the same JSON field names.
// When a Go struct changes, update the matching type here in the same change.
// Rules: `omitempty` becomes `?`. A pointer that can be nil on the wire becomes
// `T | null`. A pointer that is never nil on success is a plain `T`.
import type { AuthLinkKind, TwoFactorMethod } from "./auth";
import type {
  BranchInfo,
  CommitSummary,
  DiffFileStat,
  LanguageStat,
  ReadmeFile,
  TagInfo,
  TreeEntry,
} from "./git";
import type { DashboardIssue, Issue, IssueComment, Label } from "./issue";
import type { DashboardPR, PRComment, PRInlineComment, PRReview, PRReviewer, PullRequest } from "./pull";
import type { BranchProtection, Collaborator, Repo } from "./repo";
import type { PersonalAccessToken, SSHKey, User } from "./user";

// types.go

export interface OKResponse {
  ok: boolean;
}

export interface ErrorResponse {
  error: string;
  /** Set only for errors the client must react to. See ErrorCode. */
  code?: string;
}

/** Values of ErrorResponse.code. */
export type ErrorCode = "confirmation_required" | "two_factor_setup_required";

/** Reply of GET /auth/me. `user` is null when nobody is signed in. */
export interface AuthMeResponse {
  user: User | null;
  /** The user must set up an authenticator app before doing anything else. */
  two_factor_setup_required?: boolean;
}

export interface UserResponse {
  user: User | null;
}

/**
 * Web-only. The same wire shape as UserResponse for endpoints where the
 * user is always present.
 */
export interface PresentUserResponse {
  user: User;
}

export interface UsersResponse {
  users: User[];
}

// repos.go

export interface RepoResponse {
  repo: Repo;
}

export interface CollaboratorsResponse {
  collaborators: Collaborator[];
}

export interface BranchProtectionsResponse {
  branch_protections: BranchProtection[];
}

export interface BranchProtectionResponse {
  branch_protection: BranchProtection;
}

export interface CollaboratorResponse {
  collaborator: Collaborator;
}

export interface WatchResponse {
  watching: boolean;
}

export interface StarResponse {
  starred: boolean;
  stars_count: number;
}

export interface ForksResponse {
  forks: Repo[];
}

export interface UploadedAttachment {
  id: string;
  filename: string;
  url: string;
  content_type: string;
  size_bytes: number;
}

// git.go

export interface RepoCounts {
  commits: number;
  branches: number;
  tags: number;
}

export interface RepoOverview {
  ref: string;
  default_branch: string;
  is_empty: boolean;
  entries: TreeEntry[];
  commits: CommitSummary[];
  branches: BranchInfo[];
  tags: TagInfo[];
  counts: RepoCounts;
  languages: LanguageStat[];
  /** Null when the repository has no readme. */
  readme: ReadmeFile | null;
}

export interface TreeResponse {
  ref: string;
  path: string;
  entries: TreeEntry[];
  /** Null when the directory has no readme. */
  readme: ReadmeFile | null;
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
  /**
   * True when the diff changes more files than the server's limit. files is
   * then [], patch is "", and patch_truncated is also true.
   */
  files_truncated: boolean;
  files: DiffFileStat[];
}

export interface BranchesResponse {
  branches: BranchInfo[];
}

export interface TagsResponse {
  tags: TagInfo[];
}

export interface CompareResponse {
  base_sha: string;
  head_sha: string;
  mergeable: boolean;
  conflict_files: string[];
  commits: CommitSummary[];
  patch: string;
  /** True when the patch was over the server's size cap; patch is then "". */
  patch_truncated: boolean;
  /**
   * True when the diff changes more files than the server's limit. files is
   * then [], patch is "", and patch_truncated is also true.
   */
  files_truncated: boolean;
  files: DiffFileStat[];
}

// issues.go

export interface LabelsResponse {
  labels: Label[];
}

export interface LabelResponse {
  label: Label;
}

export interface AssigneesResponse {
  assignees: User[];
}

export interface IssueCounts {
  open: number;
  closed: number;
}

export interface IssuesListResponse {
  issues: Issue[];
  counts: IssueCounts;
  total: number;
}

export interface IssueCreatedResponse {
  issue: Issue;
}

export interface IssueDetailResponse {
  issue: Issue;
  comments: IssueComment[];
  /** Active users mentioned in the issue and its comments. Only these are linked. */
  mentioned_users: string[];
}

export interface IssueUpdatedResponse {
  issue: Issue;
  mentioned_users: string[];
}

export interface IssueCommentResponse {
  comment: IssueComment;
  mentioned_users: string[];
}

// pulls.go

export interface PullCounts {
  open: number;
  merged: number;
  closed: number;
}

export interface PullsListResponse {
  pulls: PullRequest[];
  counts: PullCounts;
  total: number;
}

export interface PullResponse {
  pull: PullRequest;
}

/** Rules on the PR's base branch that affect merging. Present only when the viewer can write. */
export interface BaseBranchRules {
  restrict_updates: boolean;
  require_linear_history: boolean;
}

export interface PullDetailResponse {
  pull: PullRequest;
  comments: PRComment[];
  reviews: PRReview[];
  inline_comments: PRInlineComment[];
  commits: CommitSummary[];
  /** Active users mentioned in the PR, its comments, and its reviews. Only these are linked. */
  mentioned_users: string[];
  base_branch_rules?: BaseBranchRules;
}

export interface PRDiffResponse {
  base_sha: string;
  head_sha: string;
  mergeable: boolean;
  conflict_files: string[];
  patch: string;
  /** True when the patch was over the server's size cap; patch is then "". */
  patch_truncated: boolean;
  /**
   * True when the diff changes more files than the server's limit. files is
   * then [], patch is "", and patch_truncated is also true.
   */
  files_truncated: boolean;
  files: DiffFileStat[];
  inline_comments: PRInlineComment[];
  /** "" when there is no reason, and for viewers without write access. */
  merge_blocked_reason: "" | "author_access_lost";
}

export interface PullUpdatedResponse {
  pull: PullRequest;
  mentioned_users: string[];
}

export interface PRCommentResponse {
  comment: PRComment;
  mentioned_users: string[];
}

export interface PRReviewResponse {
  review: PRReview;
  inline_comments: PRInlineComment[];
  mentioned_users: string[];
}

export interface InlineCommentResponse {
  inline_comment: PRInlineComment;
}

export interface ReviewersResponse {
  reviewers: PRReviewer[];
}

// users.go

export interface UserDashboardResponse {
  repos: Repo[];
  starred: Repo[];
  recent_issues: DashboardIssue[];
  recent_prs: DashboardPR[];
}

export interface SSHKeysResponse {
  keys: SSHKey[];
}

export interface SSHKeyResponse {
  key: SSHKey;
}

export interface TokensResponse {
  tokens: PersonalAccessToken[];
}

export interface TokenCreatedResponse {
  token: PersonalAccessToken;
  /** Shown only once. */
  plaintext_token: string;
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

/** Returned when a setup or reset link is opened (claimed). */
export interface AuthSetupClaimResponse {
  /** The backend sends a string. In practice it is always "invite" or "reset". */
  kind: AuthLinkKind;
  username: string;
  email: string;
  display_name: string;
  /** One-time ticket for completeSetup. Keep it in memory only. */
  ticket: string;
  expires_at: string;
}

export interface ForgotPasswordResponse {
  ok: boolean;
  message: string;
}

/** Reply from login or setup when the user must pass a second step. */
export interface TwoFactorChallengeReply {
  two_factor_required: true;
  /** Keep in memory only. */
  challenge: string;
  /** The backend sends strings. In practice they are always TwoFactorMethod values. */
  methods: TwoFactorMethod[];
  expires_at: string;
  /** Present only when the server tried to email a code. */
  email_sent?: boolean;
}

export interface TwoFactorChallengeResponse {
  challenge: string;
}

export interface TwoFactorStatus {
  totp_enabled: boolean;
  email_enabled: boolean;
  recovery_codes_left: number;
  totp_available: boolean;
  email_available: boolean;
  /** The user may not turn the last method off. */
  required: boolean;
  /** The user must set up an authenticator app, as email codes are not available. */
  setup_required: boolean;
}

export interface TOTPSetup {
  secret: string;
  uri: string;
  /** PNG data URI. */
  qr_code: string;
}

export interface RecoveryCodesResponse {
  /** Shown only once. */
  recovery_codes: string[];
}

export interface AdminConfirmResponse {
  /** RFC 3339. Until then the session may change users. */
  confirmed_until: string;
}

export interface AdminCreateUserResponse {
  user: User;
  email_sent: boolean;
  /** Present only when the invite email could not be sent. */
  setup_url?: string;
}

export interface AdminResetUserResponse {
  ok: boolean;
  email_sent: boolean;
  /** Present only when the email could not be sent. */
  setup_url?: string;
}
