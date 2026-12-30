import type {
  AuthMeResponse,
  AuthSetupClaimResponse,
  ForgotPasswordResponse,
  OKResponse,
  PresentUserResponse,
} from "../types/api";
import type { LoginReply, TwoFactorMethod } from "../types/auth";
import type { ApiRequestOptions } from "./client";
import { apiFetch, encodeSeg, jsonRequest } from "./client";

export const auth = {
  me(opts?: ApiRequestOptions) {
    return apiFetch<AuthMeResponse>("/auth/me", opts);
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
};
