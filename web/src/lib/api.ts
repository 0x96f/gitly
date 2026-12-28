import type {
  AdminCreateUserResponse,
  AdminResetUserResponse,
  AssigneesResponse,
  AuthSetupClaimResponse,
  BranchesResponse,
  CollaboratorResponse,
  CollaboratorsResponse,
  CommitDetail,
  CommitsResponse,
  CompareResponse,
  ForgotPasswordResponse,
  ForksResponse,
  InlineCommentResponse,
  IssueCommentResponse,
  IssueCreatedResponse,
  IssueDetailResponse,
  IssuesListResponse,
  IssueUpdatedResponse,
  LabelResponse,
  LabelsResponse,
  OKResponse,
  PinnedReposResponse,
  PRCommentResponse,
  PRDiffResponse,
  PresentUserResponse,
  ProfileReadmeResponse,
  PRReviewResponse,
  PullDetailResponse,
  PullResponse,
  PullsListResponse,
  PullUpdatedResponse,
  RecoveryCodesResponse,
  RepoOverview,
  RepoResponse,
  ReviewersResponse,
  SSHKeyResponse,
  SSHKeysResponse,
  StarResponse,
  TagsResponse,
  TokenCreatedResponse,
  TokensResponse,
  TOTPSetup,
  TreeResponse,
  TwoFactorChallengeResponse,
  TwoFactorStatus,
  UploadedAttachment,
  UserDashboardResponse,
  UserProfileResponse,
  UserResponse,
  UsersResponse,
  WatchResponse,
} from "./types/api";
import type { LoginReply, TwoFactorMethod } from "./types/auth";
import type { BlobResponse } from "./types/git";
import type { IssueState } from "./types/issue";
import type {
  MergeStrategy,
  PRInlineSide,
  PRReviewState,
  PullRequestState,
} from "./types/pull";
import type { CollaboratorPermission } from "./types/repo";
import type { UserRole } from "./types/user";

export class ApiError extends Error {
  readonly status: number;

  constructor(status: number, message: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

export interface ApiFetchOptions extends RequestInit {
  cookie?: string;
}

export interface ApiRequestOptions {
  cookie?: string;
  signal?: AbortSignal;
}

function getApiBaseUrl(): string {
  if (typeof window !== "undefined") {
    return "";
  }
  const nodeProcess = (
    globalThis as { process?: { env?: Record<string, string | undefined> } }
  ).process;
  const raw = nodeProcess?.env?.GITLY_API_URL || "http://127.0.0.1:8080";
  return raw.replace(/\/+$/, "");
}

function normalizeApiPath(path: string): string {
  if (path.startsWith("http://") || path.startsWith("https://")) {
    return path;
  }
  if (path.startsWith("/api/v1/") || path === "/api/v1") {
    return path;
  }
  if (path.startsWith("/")) {
    return `/api/v1${path}`;
  }
  return `/api/v1/${path}`;
}

function buildQuery(
  params: Record<string, string | number | boolean | undefined | null>,
): string {
  const sp = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value !== undefined && value !== null && value !== "") {
      sp.set(key, String(value));
    }
  }
  const qs = sp.toString();
  return qs ? `?${qs}` : "";
}

function encodeSeg(value: string): string {
  return encodeURIComponent(value);
}

export async function apiFetch<T>(
  path: string,
  opts: ApiFetchOptions = {},
): Promise<T> {
  const {
    cookie,
    headers: initHeaders,
    method: rawMethod,
    body,
    ...rest
  } = opts;
  const method = (rawMethod || "GET").toUpperCase();
  const isServer = typeof window === "undefined";

  const normalized = normalizeApiPath(path);
  const url =
    normalized.startsWith("http://") || normalized.startsWith("https://")
      ? normalized
      : `${getApiBaseUrl()}${normalized}`;

  const headers = new Headers(initHeaders);
  if (!headers.has("Accept")) {
    headers.set("Accept", "application/json");
  }

  const isFormData =
    typeof FormData !== "undefined" && body instanceof FormData;
  if (
    body !== undefined &&
    body !== null &&
    !isFormData &&
    !headers.has("Content-Type")
  ) {
    headers.set("Content-Type", "application/json");
  }

  if (isServer) {
    if (cookie) {
      headers.set("Cookie", cookie);
    }
  } else {
    if (method !== "GET" && method !== "HEAD") {
      headers.set("X-Gitly-CSRF", "1");
    }
  }

  const response = await fetch(url, {
    ...rest,
    method,
    body,
    headers,
    ...(isServer ? {} : { credentials: "include" as RequestCredentials }),
  });

  if (response.status === 204) {
    return undefined as T;
  }

  const contentType = response.headers.get("content-type") || "";
  let payload: unknown = null;
  if (contentType.includes("application/json")) {
    try {
      payload = await response.json();
    } catch {
      payload = null;
    }
  } else {
    try {
      payload = await response.text();
    } catch {
      payload = null;
    }
  }

  if (!response.ok) {
    const errorMessage =
      payload &&
      typeof payload === "object" &&
      "error" in payload &&
      typeof (payload as { error: unknown }).error === "string"
        ? (payload as { error: string }).error
        : typeof payload === "string" && payload.trim().length > 0
          ? payload.trim()
          : response.statusText || `Request failed (${response.status})`;
    throw new ApiError(response.status, errorMessage);
  }

  return payload as T;
}

function jsonRequest(
  method: string,
  body?: unknown,
  opts?: ApiRequestOptions,
): ApiFetchOptions {
  return {
    method,
    body: body === undefined ? undefined : JSON.stringify(body),
    cookie: opts?.cookie,
    signal: opts?.signal,
  };
}

export const api = {
  auth: {
    me(opts?: ApiRequestOptions) {
      return apiFetch<UserResponse>("/auth/me", opts);
    },
    login(body: { identifier: string; password: string }) {
      return apiFetch<LoginReply>("/auth/login", jsonRequest("POST", body));
    },
    /** Emails a new code for a login challenge. */
    sendTwoFactorEmail(challenge: string) {
      return apiFetch<OKResponse>(
        "/auth/2fa/email",
        jsonRequest("POST", { challenge }),
      );
    },
    verifyTwoFactor(body: {
      challenge: string;
      method: TwoFactorMethod;
      code: string;
    }) {
      return apiFetch<PresentUserResponse>(
        "/auth/2fa/verify",
        jsonRequest("POST", body),
      );
    },
    logout() {
      return apiFetch<OKResponse>("/auth/logout", jsonRequest("POST"));
    },
    /** Opens a setup or reset link. This spends the link, so call it once, from the browser. */
    claimSetup(token: string) {
      return apiFetch<AuthSetupClaimResponse>(
        `/auth/setup/${encodeSeg(token)}/claim`,
        jsonRequest("POST"),
      );
    },
    completeSetup(body: {
      ticket: string;
      password: string;
      display_name?: string;
    }) {
      return apiFetch<LoginReply>("/auth/setup", jsonRequest("POST", body));
    },
    forgotPassword(body: { login: string }) {
      return apiFetch<ForgotPasswordResponse>(
        "/auth/forgot-password",
        jsonRequest("POST", body),
      );
    },
    changePassword(body: { current_password: string; new_password: string }) {
      return apiFetch<OKResponse>("/auth/password", jsonRequest("POST", body));
    },
  },

  admin: {
    listUsers(opts?: ApiRequestOptions) {
      return apiFetch<UsersResponse>("/admin/users", opts);
    },
    createUser(body: {
      username: string;
      email: string;
      display_name: string;
      role: UserRole;
    }) {
      return apiFetch<AdminCreateUserResponse>(
        "/admin/users",
        jsonRequest("POST", body),
      );
    },
    updateUser(
      id: number,
      body: { role?: UserRole; is_active?: boolean; display_name?: string },
    ) {
      return apiFetch<PresentUserResponse>(
        `/admin/users/${id}`,
        jsonRequest("PATCH", body),
      );
    },
    resetUser(id: number) {
      return apiFetch<AdminResetUserResponse>(
        `/admin/users/${id}/reset`,
        jsonRequest("POST"),
      );
    },
    resetTwoFactor(id: number) {
      return apiFetch<OKResponse>(
        `/admin/users/${id}/2fa/reset`,
        jsonRequest("POST"),
      );
    },
  },

  user: {
    twoFactorStatus(opts?: ApiRequestOptions) {
      return apiFetch<TwoFactorStatus>("/user/2fa", opts);
    },
    totpSetup(body: { password: string }) {
      return apiFetch<TOTPSetup>(
        "/user/2fa/totp/setup",
        jsonRequest("POST", body),
      );
    },
    totpEnable(body: { code: string }) {
      return apiFetch<RecoveryCodesResponse>(
        "/user/2fa/totp/enable",
        jsonRequest("POST", body),
      );
    },
    totpDisable(body: { password: string; code: string }) {
      return apiFetch<OKResponse>(
        "/user/2fa/totp/disable",
        jsonRequest("POST", body),
      );
    },
    regenerateRecoveryCodes(body: { password: string; code: string }) {
      return apiFetch<RecoveryCodesResponse>(
        "/user/2fa/recovery-codes",
        jsonRequest("POST", body),
      );
    },
    emailTwoFactorSetup(body: { password: string }) {
      return apiFetch<TwoFactorChallengeResponse>(
        "/user/2fa/email/setup",
        jsonRequest("POST", body),
      );
    },
    emailTwoFactorEnable(body: { challenge: string; code: string }) {
      return apiFetch<OKResponse>(
        "/user/2fa/email/enable",
        jsonRequest("POST", body),
      );
    },
    emailTwoFactorDisable(body: { password: string }) {
      return apiFetch<OKResponse>(
        "/user/2fa/email/disable",
        jsonRequest("POST", body),
      );
    },
    updateProfile(body: { display_name: string }) {
      return apiFetch<PresentUserResponse>(
        "/user/profile",
        jsonRequest("PATCH", body),
      );
    },
    setPinnedRepos(repoIds: number[]) {
      return apiFetch<PinnedReposResponse>(
        "/user/pinned-repos",
        jsonRequest("PUT", { repo_ids: repoIds }),
      );
    },
    setProfileReadme(readme: string) {
      return apiFetch<ProfileReadmeResponse>(
        "/user/profile-readme",
        jsonRequest("PUT", { readme }),
      );
    },
    uploadAvatar(file: File) {
      const formData = new FormData();
      formData.append("file", file);
      return apiFetch<PresentUserResponse>("/user/avatar", {
        method: "PUT",
        body: formData,
      });
    },
    deleteAvatar() {
      return apiFetch<PresentUserResponse>(
        "/user/avatar",
        jsonRequest("DELETE"),
      );
    },
    dashboard(opts?: ApiRequestOptions) {
      return apiFetch<UserDashboardResponse>("/user/dashboard", opts);
    },
    listSSHKeys(opts?: ApiRequestOptions) {
      return apiFetch<SSHKeysResponse>("/user/ssh-keys", opts);
    },
    addSSHKey(body: { title: string; public_key: string }) {
      return apiFetch<SSHKeyResponse>(
        "/user/ssh-keys",
        jsonRequest("POST", body),
      );
    },
    deleteSSHKey(id: number) {
      return apiFetch<OKResponse>(
        `/user/ssh-keys/${id}`,
        jsonRequest("DELETE"),
      );
    },
    listTokens(opts?: ApiRequestOptions) {
      return apiFetch<TokensResponse>("/user/tokens", opts);
    },
    createToken(body: {
      name: string;
      scopes: string[];
      expires_in_days?: number;
    }) {
      return apiFetch<TokenCreatedResponse>(
        "/user/tokens",
        jsonRequest("POST", body),
      );
    },
    deleteToken(id: number) {
      return apiFetch<OKResponse>(`/user/tokens/${id}`, jsonRequest("DELETE"));
    },
    getProfile(username: string, opts?: ApiRequestOptions) {
      return apiFetch<UserProfileResponse>(
        `/users/${encodeSeg(username)}`,
        opts,
      );
    },
    searchUsers(q: string, opts?: ApiRequestOptions) {
      return apiFetch<UsersResponse>(`/users/search${buildQuery({ q })}`, opts);
    },
  },

  repos: {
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
  },

  git: {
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
    commit(owner: string, repo: string, sha: string, opts?: ApiRequestOptions) {
      return apiFetch<CommitDetail>(
        `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/commits/${encodeSeg(sha)}`,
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
  },

  labels: {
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
  },

  issues: {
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
    setLabels(
      owner: string,
      repo: string,
      number: number,
      label_ids: number[],
    ) {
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
  },

  pulls: {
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
      opts?: ApiRequestOptions,
    ) {
      return apiFetch<PRDiffResponse>(
        `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/pulls/${number}/diff`,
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
    setLabels(
      owner: string,
      repo: string,
      number: number,
      label_ids: number[],
    ) {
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
  },

  attachments: {
    upload(owner: string, repo: string, file: File) {
      const formData = new FormData();
      formData.append("file", file);
      return apiFetch<UploadedAttachment>(
        `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/attachments`,
        {
          method: "POST",
          body: formData,
        },
      );
    },
    url(id: string | number): string {
      return `/api/v1/attachments/${encodeSeg(String(id))}`;
    },
  },
};
