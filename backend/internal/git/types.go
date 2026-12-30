package git

import "errors"

var (
	ErrNotFound       = errors.New("git object or ref not found")
	ErrEmptyRepo      = errors.New("repository is empty")
	ErrInvalidRef     = errors.New("invalid git ref")
	ErrInvalidPath    = errors.New("invalid repository path")
	ErrConflict       = errors.New("merge conflict")
	ErrNonFastForward = errors.New("ref changed concurrently")
	ErrInvalidArg     = errors.New("invalid argument")
	// ErrOutputTooLarge means a git command wrote more output than its cap.
	ErrOutputTooLarge = errors.New("git output too large")
)

// TreeEntry represents a single file or directory in a Git tree.
type TreeEntry struct {
	Name       string         `json:"name"`
	Path       string         `json:"path"`
	Kind       string         `json:"kind"` // "tree" or "blob"
	Mode       string         `json:"mode"`
	Size       int64          `json:"size"`
	LastCommit *CommitSummary `json:"last_commit"`
}

// CommitSummary holds metadata for a single Git commit.
type CommitSummary struct {
	SHA            string   `json:"sha"`
	ShortSHA       string   `json:"short_sha"`
	Subject        string   `json:"subject"`
	Body           string   `json:"body,omitempty"`
	AuthorName     string   `json:"author_name"`
	AuthorEmail    string   `json:"author_email"`
	AuthorUsername string   `json:"author_username,omitempty"`
	AuthoredAt     string   `json:"authored_at"`
	Parents        []string `json:"parents,omitempty"`
}

// BranchInfo describes a repository branch.
type BranchInfo struct {
	Name      string `json:"name"`
	SHA       string `json:"sha"`
	IsDefault bool   `json:"is_default"`
	UpdatedAt string `json:"updated_at"`
	Subject   string `json:"subject"`
}

// TagInfo describes a repository tag.
type TagInfo struct {
	Name      string `json:"name"`
	SHA       string `json:"sha"`
	Message   string `json:"message"`
	CreatedAt string `json:"created_at"`
}

// LanguageStat describes byte share of a programming language in a repository.
type LanguageStat struct {
	Name       string  `json:"name"`
	Color      string  `json:"color"`
	Bytes      int64   `json:"bytes"`
	Percentage float64 `json:"percentage"`
}

// BlobContent represents a blob inspected via ReadBlob.
type BlobContent struct {
	Ref        string         `json:"ref"`
	Path       string         `json:"path"`
	Name       string         `json:"name"`
	Size       int64          `json:"size"`
	Lines      int            `json:"lines"`
	IsBinary   bool           `json:"is_binary"`
	Content    string         `json:"content"`
	Truncated  bool           `json:"truncated,omitempty"`
	LastCommit *CommitSummary `json:"last_commit"`
}

// ReadmeFile holds a discovered README file's metadata and text content.
type ReadmeFile struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Content string `json:"content"`
}

// DiffFile summarizes per-file diff statistics.
type DiffFile struct {
	Path      string `json:"path"`
	OldPath   string `json:"old_path"`
	Status    string `json:"status"` // "added", "modified", "deleted", "renamed", "copied"
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

// CommitDetail holds a commit's metadata, unified diff patch, and file stats.
type CommitDetail struct {
	Commit CommitSummary `json:"commit"`
	Patch  string        `json:"patch"`
	// PatchTruncated is true when the patch was over the patch cap. Patch is
	// then empty, but Files still lists every file with its stats, unless
	// FilesTruncated is also true.
	PatchTruncated bool `json:"patch_truncated"`
	// FilesTruncated is true when the diff changed more files than the
	// server's limit. Files and Patch are then empty, and PatchTruncated is
	// also true.
	FilesTruncated bool       `json:"files_truncated"`
	Files          []DiffFile `json:"files"`
}

// CompareResult holds the result of comparing two refs (same repo or cross-fork).
type CompareResult struct {
	BaseSHA       string          `json:"base_sha"`
	HeadSHA       string          `json:"head_sha"`
	Mergeable     bool            `json:"mergeable"`
	ConflictFiles []string        `json:"conflict_files"`
	Commits       []CommitSummary `json:"commits"`
	Patch         string          `json:"patch"`
	// PatchTruncated is true when the patch was over the patch cap. Patch is
	// then empty, but Files still lists every file with its stats, unless
	// FilesTruncated is also true.
	PatchTruncated bool `json:"patch_truncated"`
	// FilesTruncated is true when the diff changed more files than the
	// server's limit. Files and Patch are then empty, and PatchTruncated is
	// also true.
	FilesTruncated bool       `json:"files_truncated"`
	Files          []DiffFile `json:"files"`
}
