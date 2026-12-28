// Web-only sign-in and two-factor types. No single Go struct backs them.

import type { TwoFactorChallengeReply } from "./api";
import type { User } from "./user";

export type AuthLinkKind = "invite" | "reset";

export type TwoFactorMethod = "totp" | "email" | "recovery";

export type LoginReply = { user: User } | TwoFactorChallengeReply;
