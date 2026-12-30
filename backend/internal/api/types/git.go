package types

import "gitly/internal/git"

// RepoCounts holds the totals shown on the repository overview.
type RepoCounts struct {
	Commits  int `json:"commits"`
	Branches int `json:"branches"`
	Tags     int `json:"tags"`
}

// RepoOverview is the repository home page data. An empty repository gets empty lists and a null readme.
type RepoOverview struct {
	Ref           string              `json:"ref"`
	DefaultBranch string              `json:"default_branch"`
	IsEmpty       bool                `json:"is_empty"`
	Entries       []git.TreeEntry     `json:"entries"`
	Commits       []git.CommitSummary `json:"commits"`
	Branches      []git.BranchInfo    `json:"branches"`
	Tags          []git.TagInfo       `json:"tags"`
	Counts        RepoCounts          `json:"counts"`
	Languages     []git.LanguageStat  `json:"languages"`
	Readme        *git.ReadmeFile     `json:"readme"`
}

// TreeResponse lists one directory of a repository and its readme, which is null when there is none.
type TreeResponse struct {
	Ref     string          `json:"ref"`
	Path    string          `json:"path"`
	Entries []git.TreeEntry `json:"entries"`
	Readme  *git.ReadmeFile `json:"readme"`
}

// CommitsResponse is one page of commit history.
type CommitsResponse struct {
	Ref     string              `json:"ref"`
	Commits []git.CommitSummary `json:"commits"`
	HasMore bool                `json:"has_more"`
}

// CommitDetail is one commit with its patch and changed files.
type CommitDetail struct {
	Commit         git.CommitSummary `json:"commit"`
	Patch          string            `json:"patch"`
	PatchTruncated bool              `json:"patch_truncated"`
	// FilesTruncated is true when the diff changed more files than the
	// server's limit. Files and Patch are then empty, and PatchTruncated is
	// also true.
	FilesTruncated bool           `json:"files_truncated"`
	Files          []git.DiffFile `json:"files"`
}

// BranchesResponse wraps the branches of a repository.
type BranchesResponse struct {
	Branches []git.BranchInfo `json:"branches"`
}

// TagsResponse wraps the tags of a repository.
type TagsResponse struct {
	Tags []git.TagInfo `json:"tags"`
}

// CompareResponse is the diff between two refs.
type CompareResponse struct {
	BaseSHA        string              `json:"base_sha"`
	HeadSHA        string              `json:"head_sha"`
	Mergeable      bool                `json:"mergeable"`
	ConflictFiles  []string            `json:"conflict_files"`
	Commits        []git.CommitSummary `json:"commits"`
	Patch          string              `json:"patch"`
	PatchTruncated bool                `json:"patch_truncated"`
	// FilesTruncated is true when the diff changed more files than the
	// server's limit. Files and Patch are then empty, and PatchTruncated is
	// also true.
	FilesTruncated bool           `json:"files_truncated"`
	Files          []git.DiffFile `json:"files"`
}
