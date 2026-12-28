// Mirrors backend/internal/git/types.go. DiffFileStat mirrors git.DiffFile.
// BlobResponse is the blob shape the REST API returns.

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

export interface BlobResponse {
  ref: string;
  path: string;
  name: string;
  size: number;
  lines: number;
  is_binary: boolean;
  content: string;
  /** Present only when the content was cut at the server's size cap. */
  truncated?: boolean;
  last_commit: CommitSummary | null;
}
