package types

import (
	"gitly/internal/git"
	"gitly/internal/store"
)

// PullCounts holds the open, merged, and closed pull request totals under the non-state filters.
type PullCounts struct {
	Open   int `json:"open"`
	Merged int `json:"merged"`
	Closed int `json:"closed"`
}

// PullsListResponse is one page of pull requests with the state counts.
type PullsListResponse struct {
	Pulls  []store.PullRequest `json:"pulls"`
	Counts PullCounts          `json:"counts"`
	Total  int                 `json:"total"`
}

// PullResponse wraps a single pull request.
type PullResponse struct {
	Pull *store.PullRequest `json:"pull"`
}

// PullDetailResponse is a pull request with its discussion, commits, and mentioned users.
type PullDetailResponse struct {
	Pull           *store.PullRequest      `json:"pull"`
	Comments       []store.PRComment       `json:"comments"`
	Reviews        []store.PRReview        `json:"reviews"`
	InlineComments []store.PRInlineComment `json:"inline_comments"`
	Commits        []git.CommitSummary     `json:"commits"`
	MentionedUsers []string                `json:"mentioned_users"`
	// BaseBranchRules is set only for viewers who can write to the base
	// repo. It covers the protected branch rules on the base branch that
	// the viewer does not bypass.
	BaseBranchRules *BaseBranchRules `json:"base_branch_rules,omitempty"`
}

// BaseBranchRules are the protected branch options that limit how the
// viewer may merge a pull request into its base branch.
type BaseBranchRules struct {
	// RestrictUpdates means the viewer cannot merge at all.
	RestrictUpdates bool `json:"restrict_updates"`
	// RequireLinearHistory means the viewer must use squash or rebase.
	RequireLinearHistory bool `json:"require_linear_history"`
}

// MergeBlockedAuthorAccessLost is the merge_blocked_reason of an open pull
// request whose author can no longer read the head or base repository.
const MergeBlockedAuthorAccessLost = "author_access_lost"

// PRDiffResponse is the diff, mergeability, and inline comments of a pull request.
type PRDiffResponse struct {
	BaseSHA        string   `json:"base_sha"`
	HeadSHA        string   `json:"head_sha"`
	Mergeable      bool     `json:"mergeable"`
	ConflictFiles  []string `json:"conflict_files"`
	Patch          string   `json:"patch"`
	PatchTruncated bool     `json:"patch_truncated"`
	// FilesTruncated is true when the diff changed more files than the
	// server's limit. Files and Patch are then empty, and PatchTruncated is
	// also true.
	FilesTruncated bool                    `json:"files_truncated"`
	Files          []git.DiffFile          `json:"files"`
	InlineComments []store.PRInlineComment `json:"inline_comments"`
	// MergeBlockedReason says why Gitly refuses to merge. It is "" when there
	// is no such reason, and for viewers without write access.
	MergeBlockedReason string `json:"merge_blocked_reason"`
}

// PullUpdatedResponse is an updated pull request with the users mentioned in its body.
type PullUpdatedResponse struct {
	Pull           *store.PullRequest `json:"pull"`
	MentionedUsers []string           `json:"mentioned_users"`
}

// PRCommentResponse is a pull request comment with the users mentioned in it.
type PRCommentResponse struct {
	Comment        *store.PRComment `json:"comment"`
	MentionedUsers []string         `json:"mentioned_users"`
}

// PRReviewResponse is a new review with its inline comments and mentioned users.
type PRReviewResponse struct {
	Review         *store.PRReview         `json:"review"`
	InlineComments []store.PRInlineComment `json:"inline_comments"`
	MentionedUsers []string                `json:"mentioned_users"`
}

// InlineCommentResponse wraps a single inline comment.
type InlineCommentResponse struct {
	InlineComment *store.PRInlineComment `json:"inline_comment"`
}

// ReviewersResponse lists the requested reviewers of a pull request.
type ReviewersResponse struct {
	Reviewers []store.PRReviewer `json:"reviewers"`
}
