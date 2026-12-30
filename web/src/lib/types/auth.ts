// Web-only sign-in and two-factor types. No single Go struct backs them.

import type { TwoFactorChallengeReply } from "./api";
import type { User } from "./user";

export type AuthLinkKind = "invite" | "reset";

export type TwoFactorMethod = "totp" | "email" | "recovery";

/**
 * Proof of identity for two-factor changes and admin confirmation. Send only
 * the password when no method is on. With an authenticator app, `code` is an
 * app or recovery code. With email codes only, send the step-up `challenge`
 * and the emailed `code`.
 */
export interface FactorProof {
  password: string;
  code?: string;
  challenge?: string;
}

export type LoginReply = { user: User } | TwoFactorChallengeReply;
