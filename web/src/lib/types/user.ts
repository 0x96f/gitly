// Mirrors backend/internal/store/users.go.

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
