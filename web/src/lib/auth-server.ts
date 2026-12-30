import { createServerFn } from "@tanstack/react-start";
import { getRequestHeader } from "@tanstack/react-start/server";
import { api } from "./api";
import { ApiError } from "./api/client";
import type { UserDashboardResponse, UserProfileResponse } from "./types/api";
import type { PersonalAccessToken, SSHKey, User } from "./types/user";

function getServerCookieHeader(): string | undefined {
  return getRequestHeader("cookie") ?? undefined;
}

export const getCurrentUserFn = createServerFn({ method: "GET" }).handler(
  async (): Promise<{
    user: User | null;
    twoFactorSetupRequired: boolean;
  }> => {
    const cookie = getServerCookieHeader();
    try {
      const res = await api.auth.me({ cookie });
      return {
        user: res.user ?? null,
        twoFactorSetupRequired: res.two_factor_setup_required ?? false,
      };
    } catch {
      return { user: null, twoFactorSetupRequired: false };
    }
  },
);

export const getDashboardFn = createServerFn({ method: "GET" }).handler(
  async (): Promise<UserDashboardResponse> => {
    const cookie = getServerCookieHeader();
    try {
      return await api.user.dashboard({ cookie });
    } catch (err) {
      if (
        err instanceof ApiError &&
        (err.status === 401 || err.status === 403)
      ) {
        return {
          repos: [],
          starred: [],
          recent_issues: [],
          recent_prs: [],
        };
      }
      throw err;
    }
  },
);

export const getAdminUsersFn = createServerFn({ method: "GET" }).handler(
  async (): Promise<{ users: User[] }> => {
    const cookie = getServerCookieHeader();
    return api.admin.listUsers({ cookie });
  },
);

export const getSettingsDataFn = createServerFn({ method: "GET" }).handler(
  async (): Promise<{ keys: SSHKey[]; tokens: PersonalAccessToken[] }> => {
    const cookie = getServerCookieHeader();
    const [keysRes, tokensRes] = await Promise.all([
      api.user.listSSHKeys({ cookie }),
      api.user.listTokens({ cookie }),
    ]);
    return {
      keys: keysRes.keys ?? [],
      tokens: tokensRes.tokens ?? [],
    };
  },
);

export const getUserProfileFn = createServerFn({ method: "GET" })
  .validator((input: { username: string }) => input)
  .handler(async ({ data }): Promise<UserProfileResponse | null> => {
    const cookie = getServerCookieHeader();
    try {
      return await api.user.getProfile(data.username, { cookie });
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) {
        return null;
      }
      throw err;
    }
  });
