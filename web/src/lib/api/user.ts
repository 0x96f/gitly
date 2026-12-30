import type {
  OKResponse,
  PinnedReposResponse,
  PresentUserResponse,
  ProfileReadmeResponse,
  RecoveryCodesResponse,
  SSHKeyResponse,
  SSHKeysResponse,
  TokenCreatedResponse,
  TokensResponse,
  TOTPSetup,
  TwoFactorChallengeResponse,
  TwoFactorStatus,
  UserDashboardResponse,
  UserProfileResponse,
  UsersResponse,
} from "../types/api";
import type { FactorProof } from "../types/auth";
import type { ApiRequestOptions } from "./client";
import { apiFetch, buildQuery, encodeSeg, jsonRequest } from "./client";

export const user = {
  twoFactorStatus(opts?: ApiRequestOptions) {
    return apiFetch<TwoFactorStatus>("/user/2fa", opts);
  },
  /** Emails a code that proves the email factor. */
  stepUpEmail(body: { password: string }) {
    return apiFetch<TwoFactorChallengeResponse>(
      "/user/2fa/email/step-up",
      jsonRequest("POST", body),
    );
  },
  totpSetup(body: FactorProof) {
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
  totpDisable(body: FactorProof) {
    return apiFetch<OKResponse>(
      "/user/2fa/totp/disable",
      jsonRequest("POST", body),
    );
  },
  regenerateRecoveryCodes(body: FactorProof) {
    return apiFetch<RecoveryCodesResponse>(
      "/user/2fa/recovery-codes",
      jsonRequest("POST", body),
    );
  },
  emailTwoFactorSetup(body: FactorProof) {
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
  emailTwoFactorDisable(body: FactorProof) {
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
    return apiFetch<PresentUserResponse>("/user/avatar", jsonRequest("DELETE"));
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
    return apiFetch<OKResponse>(`/user/ssh-keys/${id}`, jsonRequest("DELETE"));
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
    return apiFetch<UserProfileResponse>(`/users/${encodeSeg(username)}`, opts);
  },
  searchUsers(q: string, opts?: ApiRequestOptions) {
    return apiFetch<UsersResponse>(`/users/search${buildQuery({ q })}`, opts);
  },
};
