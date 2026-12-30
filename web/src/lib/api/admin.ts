import type {
  AdminConfirmResponse,
  AdminCreateUserResponse,
  AdminResetUserResponse,
  OKResponse,
  PresentUserResponse,
  UsersResponse,
} from "../types/api";
import type { FactorProof } from "../types/auth";
import type { UserRole } from "../types/user";
import type { ApiRequestOptions } from "./client";
import { apiFetch, jsonRequest } from "./client";

export const admin = {
  listUsers(opts?: ApiRequestOptions) {
    return apiFetch<UsersResponse>("/admin/users", opts);
  },
  /** Lets this session change users for a short time. */
  confirm(body: FactorProof) {
    return apiFetch<AdminConfirmResponse>(
      "/admin/confirm",
      jsonRequest("POST", body),
    );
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
};
