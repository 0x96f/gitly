package types

import "gitly/internal/store"

// RepoResponse wraps a single repository. Create, get, update, and fork all return it.
type RepoResponse struct {
	Repo *store.Repo `json:"repo"`
}

// CollaboratorsResponse wraps the collaborators of a repository.
type CollaboratorsResponse struct {
	Collaborators []store.Collaborator `json:"collaborators"`
}

// CollaboratorResponse wraps one collaborator.
type CollaboratorResponse struct {
	Collaborator *store.Collaborator `json:"collaborator"`
}

// BranchProtectionsResponse wraps the protected branch rules of a repository.
type BranchProtectionsResponse struct {
	BranchProtections []store.BranchProtection `json:"branch_protections"`
}

// BranchProtectionResponse wraps one protected branch rule.
type BranchProtectionResponse struct {
	BranchProtection *store.BranchProtection `json:"branch_protection"`
}

// WatchResponse reports whether the viewer now watches a repository.
type WatchResponse struct {
	Watching bool `json:"watching"`
}

// StarResponse reports the viewer's star state and the new star count.
type StarResponse struct {
	Starred    bool `json:"starred"`
	StarsCount int  `json:"stars_count"`
}

// ForksResponse wraps the forks of a repository.
type ForksResponse struct {
	Forks []store.Repo `json:"forks"`
}

// UploadedAttachment is the reply to an attachment upload.
type UploadedAttachment struct {
	ID          string `json:"id"`
	Filename    string `json:"filename"`
	URL         string `json:"url"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
}
