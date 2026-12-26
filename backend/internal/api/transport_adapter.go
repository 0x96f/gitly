package api

import (
	"context"
	"errors"
	"strings"
	"time"

	"gitly/internal/auth"
	"gitly/internal/git"
	"gitly/internal/githttp"
	"gitly/internal/gitssh"
	"gitly/internal/store"
)

// TransportAdapter connects Git Smart HTTP and Git SSH transports to Store and Git Engine.
type TransportAdapter struct {
	store     *store.Store
	git       *git.Engine
	notifier  *notifier
	passwords *passwordLimits
}

// NewTransportAdapter constructs a TransportAdapter.
func NewTransportAdapter(st *store.Store, engine *git.Engine) *TransportAdapter {
	return &TransportAdapter{
		store:     st,
		git:       engine,
		passwords: newPasswordLimits(),
	}
}

// HTTPBackend returns a githttp.Backend implementation backed by this adapter.
func (t *TransportAdapter) HTTPBackend() githttp.Backend {
	return &httpTransportBackend{t: t}
}

// SSHBackend returns a gitssh.Backend implementation backed by this adapter.
func (t *TransportAdapter) SSHBackend() gitssh.Backend {
	return &sshTransportBackend{t: t}
}

// OnPush runs post-push synchronization for repoID after pusherID pushed:
//   - updates repository updated_at
//   - syncs default_branch if the configured default branch does not yet exist
//   - syncs refs/pull/<n>/head and head_sha for all open PRs whose head repo is repoID
//   - emails a PR's watchers and participants when its head commit moved
func (t *TransportAdapter) OnPush(_ context.Context, repoID, pusherID int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_ = t.store.TouchRepoUpdatedAt(ctx, repoID)

	// If the repo's default branch ref does not exist yet (e.g., first push used a different branch),
	// adopt the pushed branch as default_branch.
	if repo, err := t.store.GetRepoByID(ctx, repoID, nil); err == nil && repo != nil {
		if _, err := t.git.ResolveRef(ctx, repoID, "refs/heads/"+repo.DefaultBranch); err != nil {
			if branches, bErr := t.git.ListBranches(ctx, repoID); bErr == nil && len(branches) > 0 {
				newDefault := branches[0].Name
				if err := t.git.SetDefaultBranch(ctx, repoID, newDefault); err == nil {
					_, _ = t.store.UpdateRepo(ctx, repoID, nil, nil, nil, nil, &newDefault, store.ApprovalSettingsUpdate{})
				}
			}
		}
	}

	// Sync all open PRs whose head branch lives in this repository.
	openPRs, err := t.store.ListOpenPRsForHeadRepo(ctx, repoID)
	if err != nil {
		return
	}
	for _, pr := range openPRs {
		// Skip PRs whose author can no longer read this repo, so the
		// base repo stops receiving commits the author may not share.
		if !t.prHeadAccessible(ctx, &pr) {
			continue
		}
		newHeadSHA, err := t.git.SyncPRHead(ctx, pr.RepoID, pr.HeadRepoID, pr.Number, pr.HeadBranch)
		if err != nil || newHeadSHA == "" {
			continue
		}
		baseSHA := pr.BaseSHA
		if resolvedBase, err := t.git.ResolveRef(ctx, pr.RepoID, "refs/heads/"+pr.BaseBranch); err == nil && resolvedBase != "" {
			baseSHA = resolvedBase
		}
		_ = t.store.UpdatePRSHAs(ctx, pr.ID, baseSHA, newHeadSHA)
		if newHeadSHA != pr.HeadSHA && t.notifier != nil {
			pr.HeadSHA = newHeadSHA
			t.notifier.prPushed(ctx, pr, pusherID)
		}
	}
}

// prHeadAccessible reports whether the PR may copy commits from its head repo.
// A same-repo PR always may. A cross-fork PR may only while its author is an
// active user who can still read the head repo. Access is checked at creation
// only, so this stops a PR from copying commits pushed after the author was
// removed as a collaborator or the head repo was made private.
func (t *TransportAdapter) prHeadAccessible(ctx context.Context, pr *store.PullRequest) bool {
	if pr.HeadRepoID == pr.RepoID {
		return true
	}
	author, err := t.store.GetUserByID(ctx, pr.AuthorID, false)
	if err != nil || author == nil || !author.IsActive {
		return false
	}
	authorID := pr.AuthorID
	canRead, err := t.store.CanReadRepo(ctx, pr.HeadRepoID, &authorID)
	return err == nil && canRead
}

type httpTransportBackend struct {
	t *TransportAdapter
}

func (h *httpTransportBackend) AuthenticateBasic(ctx context.Context, username, secret, clientIP string) (*githttp.AuthUser, error) {
	username = strings.TrimSpace(username)
	if secret == "" {
		return nil, errors.New("credentials required")
	}

	// 1. Try Personal Access Token authentication.
	tokenHash := auth.HashToken(secret)
	if user, scopes, err := h.t.store.AuthenticatePAT(ctx, username, tokenHash); err == nil && user != nil {
		return &githttp.AuthUser{
			UserID: user.ID,
			Scopes: scopes,
		}, nil
	}
	// Allow standard Git PAT placeholder usernames (e.g. x-access-token, token, git, or empty).
	lowerUser := strings.ToLower(username)
	if strings.HasPrefix(secret, "glp_") && (lowerUser == "" || lowerUser == "x-access-token" || lowerUser == "token" || lowerUser == "oauth2" || lowerUser == "git") {
		if user, scopes, err := h.t.store.AuthenticatePAT(ctx, "", tokenHash); err == nil && user != nil {
			return &githttp.AuthUser{
				UserID: user.ID,
				Scopes: scopes,
			}, nil
		}
	}

	// 2. Fallback to username/email + password authentication.
	if username == "" {
		return nil, errors.New("invalid credentials")
	}
	// Failed passwords are limited per client IP and per account. Each
	// limiter takes a slot before the check and gives it back when the
	// password is right, so successful sign-ins and PATs above are never
	// limited. Over a limit, refuse without running Argon2id.
	limits := h.t.passwords
	releaseIP, ok := limits.gitIPFailures.Reserve(clientIP)
	if !ok {
		return nil, githttp.ErrTooManyAttempts
	}
	user, err := h.t.store.GetUserByIdentifier(ctx, username)
	if err != nil {
		user = nil
	}
	releaseAccount, ok := limits.accountFailures.Reserve(accountKey(username, user))
	if !ok {
		// No password was checked, so this is not a failure for the IP.
		releaseIP()
		return nil, githttp.ErrTooManyAttempts
	}
	if user == nil || !user.IsActive || user.PasswordHash == "" {
		return nil, errors.New("invalid credentials")
	}
	if !limits.verify(secret, user.PasswordHash) {
		return nil, errors.New("invalid credentials")
	}
	releaseIP()
	releaseAccount()
	// A password alone is not enough for a user with two-factor on. They
	// must use a personal access token or an SSH key instead.
	st, err := h.t.store.GetTwoFactorStatus(ctx, user.ID)
	if err != nil || st.Enabled() {
		return nil, errors.New("invalid credentials")
	}
	return &githttp.AuthUser{
		UserID: user.ID,
		Scopes: nil, // Password auth grants full user access.
	}, nil
}

func (h *httpTransportBackend) ResolveRepoAccess(ctx context.Context, owner, repoName string, user *githttp.AuthUser) (*githttp.RepoAccess, error) {
	var viewerID *int64
	if user != nil {
		id := user.UserID
		viewerID = &id
	}
	repo, err := h.t.store.GetRepoByOwnerAndName(ctx, owner, repoName, viewerID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, git.ErrNotFound
		}
		return nil, err
	}
	canRead, err := h.t.store.CanReadRepo(ctx, repo.ID, viewerID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, git.ErrNotFound
		}
		return nil, err
	}
	canWrite := false
	if viewerID != nil {
		canWrite, err = h.t.store.CanWriteRepo(ctx, repo.ID, *viewerID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
	}
	return &githttp.RepoAccess{
		RepoID:    repo.ID,
		IsPrivate: repo.IsPrivate,
		CanRead:   canRead,
		CanWrite:  canWrite,
	}, nil
}

func (h *httpTransportBackend) OnPush(ctx context.Context, repoID, pusherID int64) {
	h.t.OnPush(ctx, repoID, pusherID)
}

type sshTransportBackend struct {
	t *TransportAdapter
}

func (s *sshTransportBackend) AuthenticateSSHKey(ctx context.Context, fingerprint string) (int64, error) {
	user, err := s.t.store.GetUserBySSHFingerprint(ctx, fingerprint)
	if err != nil || user == nil {
		return 0, errors.New("permission denied")
	}
	return user.ID, nil
}

func (s *sshTransportBackend) ResolveRepoAccess(ctx context.Context, owner, repoName string, userID int64) (*gitssh.RepoAccess, error) {
	u, err := s.t.store.GetUserByID(ctx, userID, false)
	if err != nil || u == nil || !u.IsActive {
		return nil, git.ErrNotFound
	}
	vid := &userID
	repo, err := s.t.store.GetRepoByOwnerAndName(ctx, owner, repoName, vid)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, git.ErrNotFound
		}
		return nil, err
	}
	canRead, err := s.t.store.CanReadRepo(ctx, repo.ID, vid)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, git.ErrNotFound
		}
		return nil, err
	}
	canWrite, err := s.t.store.CanWriteRepo(ctx, repo.ID, userID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	return &gitssh.RepoAccess{
		RepoID:    repo.ID,
		IsPrivate: repo.IsPrivate,
		CanRead:   canRead,
		CanWrite:  canWrite,
	}, nil
}

func (s *sshTransportBackend) OnPush(ctx context.Context, repoID, pusherID int64) {
	s.t.OnPush(ctx, repoID, pusherID)
}
