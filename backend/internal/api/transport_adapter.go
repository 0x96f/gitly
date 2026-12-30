package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"gitly/internal/auth"
	"gitly/internal/git"
	"gitly/internal/githttp"
	"gitly/internal/gitssh"
	"gitly/internal/mail"
	"gitly/internal/protect"
	"gitly/internal/store"
)

// TransportAdapter connects Git Smart HTTP and Git SSH transports to Store and Git Engine.
type TransportAdapter struct {
	store     *store.Store
	git       *git.Engine
	notifier  *notifier
	passwords *passwordLimits
	// mailer decides whether admins can get email codes. NewServer sets it.
	mailer *mail.Mailer

	// maxRepoSize caps the size of one repository and repoQuota the total
	// size of all repositories one user owns, in bytes. 0 turns a limit
	// off. NewServer sets them from the config.
	maxRepoSize int64
	repoQuota   int64

	// hooksDir is the absolute directory that holds the pre-receive hook
	// symlink. SetHooksDir sets it before serving. While it is empty, a
	// push that protected branch rules apply to is refused.
	hooksDir string
}

// SetHooksDir sets the absolute directory that holds the pre-receive hook
// (see protect.InstallHook). Call it before the transports serve requests:
// it is not safe to call while requests run.
func (t *TransportAdapter) SetHooksDir(dir string) {
	t.hooksDir = dir
}

// PushRules returns the protected branch rules of repoID that apply to
// userID, that is, every rule whose bypass list does not include userID.
func (t *TransportAdapter) PushRules(ctx context.Context, repoID, userID int64) ([]protect.Rule, error) {
	rules, err := t.store.PushRulesForUser(ctx, repoID, userID)
	if err != nil {
		return nil, fmt.Errorf("load push rules: %w", err)
	}
	return rules, nil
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

	if err := t.store.TouchRepoUpdatedAt(ctx, repoID); err != nil {
		log.Printf("post-push: repo %d: touch updated_at: %v", repoID, err)
	}

	// Record the new size, which later pushes and forks check against
	// the size limits.
	if err := t.recordRepoSize(ctx, repoID); err != nil {
		log.Printf("post-push: repo %d: %v", repoID, err)
	}

	t.adoptPushedDefaultBranch(ctx, repoID)

	// Sync all open PRs whose head branch lives in this repository.
	openPRs, err := t.store.ListOpenPRsForHeadRepo(ctx, repoID)
	if err != nil {
		log.Printf("post-push: repo %d: list open PRs: %v", repoID, err)
		return
	}
	for _, pr := range openPRs {
		// Skip PRs whose author can no longer read this repo, so the
		// base repo stops receiving commits the author may not share.
		if !t.prHeadAccessible(ctx, &pr) {
			continue
		}
		newHeadSHA, err := t.git.SyncPRHead(ctx, pr.RepoID, pr.HeadRepoID, pr.Number, pr.HeadBranch)
		if err != nil {
			// A deleted head branch is expected and not logged. The
			// fetch error does not say why it failed, so check the
			// branch only on this error path.
			if _, rErr := t.git.ResolveRef(ctx, pr.HeadRepoID, "refs/heads/"+pr.HeadBranch); rErr != nil {
				continue
			}
			log.Printf("post-push: repo %d: PR %d: sync head: %v", repoID, pr.ID, err)
			continue
		}
		if newHeadSHA == "" {
			continue
		}
		baseSHA := pr.BaseSHA
		if resolvedBase, err := t.git.ResolveRef(ctx, pr.RepoID, "refs/heads/"+pr.BaseBranch); err == nil && resolvedBase != "" {
			baseSHA = resolvedBase
		}
		if err := t.store.UpdatePRSHAs(ctx, pr.ID, baseSHA, newHeadSHA); err != nil {
			log.Printf("post-push: repo %d: PR %d: update SHAs: %v", repoID, pr.ID, err)
		}
		if newHeadSHA != pr.HeadSHA && t.notifier != nil {
			pr.HeadSHA = newHeadSHA
			t.notifier.prPushed(ctx, pr, pusherID)
		}
	}
}

// adoptPushedDefaultBranch makes the first pushed branch the default branch
// when the configured default branch does not exist yet, for example when the
// first push used a different branch name. Git HEAD and the database must
// agree, so if the database update fails, HEAD is pointed back.
func (t *TransportAdapter) adoptPushedDefaultBranch(ctx context.Context, repoID int64) {
	repo, err := t.store.GetRepoByID(ctx, repoID, nil)
	if err != nil {
		log.Printf("post-push: repo %d: load repo: %v", repoID, err)
		return
	}
	if repo == nil {
		return
	}
	if _, err := t.git.ResolveRef(ctx, repoID, "refs/heads/"+repo.DefaultBranch); err == nil {
		return
	}
	branches, err := t.git.ListBranches(ctx, repoID)
	if err != nil {
		log.Printf("post-push: repo %d: list branches: %v", repoID, err)
		return
	}
	if len(branches) == 0 {
		return
	}
	newDefault := branches[0].Name
	if err := t.git.SetDefaultBranch(ctx, repoID, newDefault); err != nil {
		log.Printf("post-push: repo %d: set default branch %q: %v", repoID, newDefault, err)
		return
	}
	if _, err := t.store.UpdateRepo(ctx, repoID, nil, nil, nil, nil, &newDefault, store.ApprovalSettingsUpdate{}); err != nil {
		log.Printf("post-push: repo %d: save default branch %q: %v", repoID, newDefault, err)
		if rErr := t.git.SetDefaultBranch(ctx, repoID, repo.DefaultBranch); rErr != nil {
			log.Printf("post-push: repo %d: restore default branch %q: %v", repoID, repo.DefaultBranch, rErr)
		}
	}
}

// prHeadAccessible reports whether the PR may copy commits from its head repo.
// A same-repo PR always may. A cross-fork PR may only while its author is an
// active user who can still read both the head repo and the base repo. Access
// is checked at creation only, so this stops a PR from copying commits pushed
// after the author was removed as a collaborator of either repo, or after the
// head repo was made private. Without the base check, an author removed from a
// private base repo could keep pushing to their fork and have the commits
// synced into the base repo, mailed to watchers, and merged.
func (t *TransportAdapter) prHeadAccessible(ctx context.Context, pr *store.PullRequest) bool {
	if pr.HeadRepoID == pr.RepoID {
		return true
	}
	author, err := t.store.GetUserByID(ctx, pr.AuthorID, false)
	if err != nil || author == nil || !author.IsActive {
		return false
	}
	authorID := pr.AuthorID
	for _, repoID := range []int64{pr.HeadRepoID, pr.RepoID} {
		canRead, err := t.store.CanReadRepo(ctx, repoID, &authorID)
		if err != nil || !canRead {
			return false
		}
	}
	return true
}

// recordRepoSize measures a repository on disk and saves the size in the
// database, where the size limits read it.
func (t *TransportAdapter) recordRepoSize(ctx context.Context, repoID int64) error {
	size, err := t.git.RepoSize(ctx, repoID)
	if err != nil {
		return fmt.Errorf("measure size: %w", err)
	}
	if err := t.store.SetRepoDiskSize(ctx, repoID, size); err != nil {
		return fmt.Errorf("save size: %w", err)
	}
	return nil
}

// currentRepoSize returns the size of a repository on disk, in bytes. It
// measures the repository and falls back to the size recorded in the
// database when measuring fails.
func (t *TransportAdapter) currentRepoSize(ctx context.Context, repoID int64) (int64, error) {
	size, err := t.git.RepoSize(ctx, repoID)
	if err == nil {
		return size, nil
	}
	log.Printf("repo size: repo %d: measure: %v; using recorded size", repoID, err)
	size, err = t.store.RepoDiskSize(ctx, repoID)
	if err != nil {
		return 0, fmt.Errorf("recorded size: %w", err)
	}
	return size, nil
}

// pushLimit returns the largest pack, in bytes, a push to repo may send
// under the size limits: the room left below maxRepoSize, and below
// repoQuota for everything the repo's owner owns. Pushes by collaborators
// count against the owner. The result is at least 1, so a push that only
// deletes refs still works when the repo is already over a limit. It
// returns 0, meaning only the transport's own limit applies, when no size
// limit is on or the repo size cannot be found.
func (t *TransportAdapter) pushLimit(ctx context.Context, repo *store.Repo) int64 {
	if t.maxRepoSize <= 0 && t.repoQuota <= 0 {
		return 0
	}
	cur, err := t.currentRepoSize(ctx, repo.ID)
	if err != nil {
		log.Printf("push limit: repo %d: %v; size limits not applied", repo.ID, err)
		return 0
	}
	room := int64(-1) // -1 means no limit applies yet.
	if t.maxRepoSize > 0 {
		room = t.maxRepoSize - cur
	}
	if t.repoQuota > 0 {
		others, err := t.store.OwnerRepoDiskUsage(ctx, repo.OwnerID, repo.ID)
		if err != nil {
			log.Printf("push limit: repo %d: owner usage: %v; quota not applied", repo.ID, err)
		} else if q := t.repoQuota - others - cur; room == -1 || q < room {
			room = q
		}
	}
	if room == -1 {
		return 0
	}
	return max(room, 1)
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
		// Run Argon2id anyway, so this reply takes as long as a wrong
		// password. Both slots are kept, as for a wrong password.
		limits.verifyNoAccount(secret)
		return nil, errors.New("invalid credentials")
	}
	if !limits.verify(secret, user.PasswordHash) {
		return nil, errors.New("invalid credentials")
	}
	releaseIP()
	releaseAccount()
	// A password alone is not enough for a user with two-factor on. They
	// must use a personal access token or an SSH key instead. That includes
	// admins, who always need a second factor, even before they have one.
	st, err := effectiveTwoFactor(ctx, h.t.store, h.t.mailer, user)
	if err != nil || st.Enabled() || st.SetupRequired {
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
	access := &githttp.RepoAccess{
		RepoID:    repo.ID,
		IsPrivate: repo.IsPrivate,
		CanRead:   canRead,
		CanWrite:  canWrite,
	}
	if canWrite {
		access.PushLimit = h.t.pushLimit(ctx, repo)
		// Fail closed: without the rules a push could skip protection.
		access.PushRules, err = h.t.PushRules(ctx, repo.ID, *viewerID)
		if err != nil {
			return nil, err
		}
		access.HooksDir = h.t.hooksDir
	}
	return access, nil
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
	access := &gitssh.RepoAccess{
		RepoID:    repo.ID,
		IsPrivate: repo.IsPrivate,
		CanRead:   canRead,
		CanWrite:  canWrite,
	}
	if canWrite {
		access.PushLimit = s.t.pushLimit(ctx, repo)
		// Fail closed: without the rules a push could skip protection.
		access.PushRules, err = s.t.PushRules(ctx, repo.ID, userID)
		if err != nil {
			return nil, err
		}
		access.HooksDir = s.t.hooksDir
	}
	return access, nil
}

func (s *sshTransportBackend) OnPush(ctx context.Context, repoID, pusherID int64) {
	s.t.OnPush(ctx, repoID, pusherID)
}
