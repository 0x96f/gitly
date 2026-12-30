package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"gitly/internal/api/types"
	"gitly/internal/auth"
	"gitly/internal/config"
	"gitly/internal/git"
	"gitly/internal/githttp"
	"gitly/internal/mail"
	"gitly/internal/storage"
	"gitly/internal/store"
)

const (
	// insecureSessionCookieName is the session cookie name when cookies are
	// not Secure, such as local development over plain http.
	insecureSessionCookieName = "gitly_session"
	// secureSessionCookieName is the session cookie name when cookies are
	// Secure. Browsers accept a __Host- cookie only if it is Secure, has
	// Path=/ and has no Domain, so a sibling subdomain cannot plant one.
	secureSessionCookieName = "__Host-gitly_session"
	sessionDuration         = 30 * 24 * time.Hour
	// setupSessionDuration is the life of a session made with a password
	// alone for an admin who must still set up TOTP. It is short, so it does
	// not outlast the setup and turn into a full session once email is on.
	setupSessionDuration = time.Hour
	inviteDuration       = 7 * 24 * time.Hour
	resetDuration        = time.Hour
	setupTicketTTL       = 30 * time.Minute
	resetCooldown        = 5 * time.Minute
	maxJSONBodyBytes     = 1 << 20  // 1 MiB
	maxUploadBody        = 12 << 20 // 12 MiB
	maxAttachmentSize    = 10 << 20 // 10 MiB

	// maxBackgroundJobs caps the background jobs that may run at once.
	// More are dropped, so a flood of requests cannot pile up goroutines.
	maxBackgroundJobs = 8
	// backgroundJobTimeout bounds each background job.
	backgroundJobTimeout = 30 * time.Second
)

// Server serves Gitly's REST API and Git Smart HTTP endpoints.
type Server struct {
	cfg       config.Config
	store     *store.Store
	git       *git.Engine
	transport *TransportAdapter
	gitHTTP   *githttp.Handler
	mux       *http.ServeMux
	mailer    *mail.Mailer
	notifier  *notifier
	storage   storage.Storage

	loginLimiter      *auth.RateLimiter
	setupLimiter      *auth.RateLimiter
	tokenLimiter      *auth.RateLimiter
	attachmentLimiter *auth.RateLimiter
	avatarLimiter     *auth.RateLimiter
	forgotLimiter     *auth.RateLimiter

	// twoFactorLimiter guards the second sign-in step. twoFactorSettingsLimiter
	// guards the settings that check a password or code.
	twoFactorLimiter         *auth.RateLimiter
	twoFactorSettingsLimiter *auth.RateLimiter

	// passwords holds the failed-password limits shared with the Git HTTP
	// transport. changePasswordLimiter limits POST /auth/password per user.
	passwords             *passwordLimits
	changePasswordLimiter *auth.RateLimiter

	// secretBox encrypts TOTP secrets. It is nil when GITLY_SECRET_KEY is
	// unset, and then authenticator apps cannot be set up.
	secretBox *auth.SecretBox

	// restDeadlines applies to every /api/v1 route not in routeDeadlines,
	// which is keyed by the route's mux pattern.
	restDeadlines  deadlinePolicy
	routeDeadlines map[string]deadlinePolicy

	// bgSlots and bgJobs track work that handlers start and do not wait
	// for. See runInBackground and WaitBackground.
	bgSlots chan struct{}
	bgJobs  sync.WaitGroup
	// bgHook, when set, runs at the start of every background job. Tests
	// set it to hold jobs back.
	bgHook func()
	// mergeHook, when set, runs in handleMergePull after PrepareMerge and before
	// MarkPullRequestMergedThen. Tests set it to land concurrent reviews or
	// settings changes during the merge window.
	mergeHook func()
}

// Option configures optional Server dependencies.
type Option func(*Server)

// WithMailer makes the server send email through m. Without it, email is off.
func WithMailer(m *mail.Mailer) Option {
	return func(s *Server) {
		if m != nil {
			s.mailer = m
		}
	}
}

// WithStorage sets where attachment bytes are kept. Without it, the server
// uses local storage in cfg.AttachmentsDir().
func WithStorage(st storage.Storage) Option {
	return func(s *Server) {
		if st != nil {
			s.storage = st
		}
	}
}

// unavailableStorage is the fallback when the default local storage cannot be
// created. Every call returns the original error, so uploads and downloads
// fail with 500 while the rest of the server keeps working.
type unavailableStorage struct{ err error }

func (u unavailableStorage) Put(context.Context, string, []byte, string) error { return u.err }
func (u unavailableStorage) Open(context.Context, string) (io.ReadCloser, error) {
	return nil, u.err
}
func (u unavailableStorage) Delete(context.Context, string) error { return u.err }
func (u unavailableStorage) List(context.Context, func(string) error) error {
	return u.err
}

// NewServer constructs a configured API and Git HTTP server. It panics if
// cfg.SecretKey is set but shorter than auth.MinSecretKeyLength; the serve
// command checks this first and reports it as a startup error.
func NewServer(cfg config.Config, st *store.Store, engine *git.Engine, opts ...Option) *Server {
	// A Config built by hand may leave the branding empty.
	if cfg.InstanceName == "" {
		cfg.InstanceName = config.DefaultInstanceName
	}
	if cfg.InstanceDescription == "" {
		cfg.InstanceDescription = config.DefaultInstanceDescription
	}
	transport := NewTransportAdapter(st, engine)
	transport.maxRepoSize = cfg.MaxRepoSize
	transport.repoQuota = cfg.RepoQuota
	s := &Server{
		cfg:               cfg,
		store:             st,
		git:               engine,
		transport:         transport,
		gitHTTP:           githttp.NewHandler(engine, transport.HTTPBackend(), githttp.WithTrustedProxies(cfg.TrustedProxies), githttp.WithMaxPushSize(cfg.MaxPushSize)),
		mux:               http.NewServeMux(),
		loginLimiter:      auth.NewRateLimiter(30, 5*time.Minute),
		setupLimiter:      auth.NewRateLimiter(30, 5*time.Minute),
		tokenLimiter:      auth.NewRateLimiter(30, time.Minute),
		attachmentLimiter: auth.NewRateLimiter(60, time.Minute),
		avatarLimiter:     auth.NewRateLimiter(20, time.Minute),
		forgotLimiter:     auth.NewRateLimiter(10, 15*time.Minute),
		mailer:            mail.Disabled(),

		twoFactorLimiter:         auth.NewRateLimiter(30, 5*time.Minute),
		twoFactorSettingsLimiter: auth.NewRateLimiter(30, 5*time.Minute),

		passwords:             transport.passwords,
		changePasswordLimiter: auth.NewRateLimiter(changePasswordLimit, changePasswordWindow),

		restDeadlines:  restDeadlines,
		routeDeadlines: make(map[string]deadlinePolicy),

		bgSlots: make(chan struct{}, maxBackgroundJobs),
	}
	if cfg.SecretKey != "" {
		box, err := auth.NewSecretBox(cfg.SecretKey)
		if err != nil {
			panic(fmt.Sprintf("GITLY_SECRET_KEY: %v", err))
		}
		s.secretBox = box
	}
	for _, opt := range opts {
		opt(s)
	}
	if s.storage == nil {
		local, err := storage.NewLocal(cfg.AttachmentsDir())
		if err != nil {
			s.storage = unavailableStorage{err: err}
		} else {
			s.storage = local
		}
	}
	s.notifier = &notifier{store: st, mailer: s.mailer, baseURL: strings.TrimRight(cfg.PublicBaseURL, "/"), brand: s.brand()}
	transport.notifier = s.notifier
	transport.mailer = s.mailer
	s.registerRoutes()
	return s
}

// runInBackground runs job in a new goroutine, so the reply does not wait
// for it. The job's context keeps the request's values but not its
// cancellation, and ends after backgroundJobTimeout. When maxBackgroundJobs
// are already running, the job is logged and dropped. name labels the log
// line.
func (s *Server) runInBackground(r *http.Request, name string, job func(ctx context.Context)) {
	select {
	case s.bgSlots <- struct{}{}:
	default:
		log.Printf("%s: too many background jobs, dropped", name)
		return
	}
	base := context.WithoutCancel(r.Context())
	s.bgJobs.Go(func() {
		defer func() { <-s.bgSlots }()
		if s.bgHook != nil {
			s.bgHook()
		}
		ctx, cancel := context.WithTimeout(base, backgroundJobTimeout)
		defer cancel()
		job(ctx)
	})
}

// WaitBackground waits until every background job started by a request
// handler has finished, or until ctx ends, and then returns ctx.Err().
// Background jobs include forgot-password lookups. Call it at shutdown after
// the HTTP server has stopped taking requests, so no new jobs start while it
// waits.
func (s *Server) WaitBackground(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		s.bgJobs.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// BeginShutdown gives running and new Git HTTP pushes a few seconds to
// finish before they are stopped. The work after a push (OnPush) gets its own
// few seconds, also for SSH pushes and merges. It returns at once. Register
// it with http.Server.RegisterOnShutdown, because Shutdown waits for a slow
// push but does not stop it.
func (s *Server) BeginShutdown() {
	s.gitHTTP.BeginShutdown()
	s.transport.beginShutdown()
}

// Transport returns the shared Git HTTP/SSH backend adapter.
func (s *Server) Transport() *TransportAdapter {
	return s.transport
}

// Handler returns the root HTTP handler for the server.
func (s *Server) Handler() http.Handler {
	return s
}

// ServeHTTP dispatches REST API requests and Git Smart HTTP requests.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setSecurityHeaders(w)

	if r.URL.Path == "/healthz" {
		writeJSON(w, http.StatusOK, types.OKResponse{OK: true})
		return
	}

	if strings.HasPrefix(r.URL.Path, "/api/v1/") {
		s.serveAPI(w, r)
		return
	}

	if isGitSmartHTTPPath(r.URL.Path) {
		s.gitHTTP.ServeHTTP(w, r)
		return
	}

	writeError(w, http.StatusNotFound, "not found")
}

func (s *Server) serveAPI(w http.ResponseWriter, r *http.Request) {
	w, r = s.setDeadlines(w, r)

	// CSRF protection on all mutating /api/v1/ requests unless authenticated purely via Bearer PAT.
	if isMutatingMethod(r.Method) {
		hasBearer := strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ")
		_, cookieErr := r.Cookie(s.sessionCookieName())
		hasCookie := cookieErr == nil
		if !hasBearer || hasCookie {
			if !auth.CheckCSRF(r, s.cfg.PublicBaseURL) {
				writeError(w, http.StatusForbidden, "CSRF validation failed")
				return
			}
		}
	}

	// Authenticate request via session cookie or Bearer PAT.
	r = s.withAuth(r)

	// An admin with no second factor may only set one up.
	needsSetup, err := s.sessionNeedsSetup(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	if needsSetup {
		if _, pattern := s.mux.Handler(r); !setupSessionRoutes[pattern] {
			writeErrorCode(w, http.StatusForbidden, types.ErrorCodeTwoFactorSetupRequired, setupRequiredMessage)
			return
		}
	}

	// Enforce PAT write scope across all mutating API endpoints so a read-only
	// PAT (repo:read) cannot mutate repos, issues, PRs, attachments, SSH keys,
	// or mint new tokens.
	if isMutatingMethod(r.Method) {
		if scopes, isPAT := currentPATScopes(r); isPAT && !hasPATScope(scopes, "repo:write") {
			writeError(w, http.StatusForbidden, "token lacks repo:write scope")
			return
		}
	}

	s.mux.ServeHTTP(w, r)
}

const setupRequiredMessage = "set up two-factor sign-in to continue"

// setupSessionRoutes are the only routes, by mux pattern, that a session of
// an admin who still needs a second factor may use. Everything else is
// refused, including routes added later. The list holds what is needed to set
// up TOTP, and routes that need no sign-in.
var setupSessionRoutes = map[string]bool{
	"GET /api/v1/auth/me":               true,
	"POST /api/v1/auth/logout":          true,
	"GET /api/v1/user/2fa":              true,
	"POST /api/v1/user/2fa/totp/setup":  true,
	"POST /api/v1/user/2fa/totp/enable": true,

	"POST /api/v1/auth/login":               true,
	"POST /api/v1/auth/setup":               true,
	"POST /api/v1/auth/setup/{token}/claim": true,
	"POST /api/v1/auth/forgot-password":     true,
	"POST /api/v1/auth/2fa/email":           true,
	"POST /api/v1/auth/2fa/verify":          true,
	"GET /api/v1/avatars/{key}":             true,
}

func (s *Server) registerRoutes() {

	// Auth
	s.mux.HandleFunc("GET /api/v1/auth/me", s.handleAuthMe)
	s.mux.HandleFunc("POST /api/v1/auth/login", s.rateLimit(s.loginLimiter, s.handleAuthLogin))
	s.mux.HandleFunc("POST /api/v1/auth/logout", s.handleAuthLogout)
	s.mux.HandleFunc("POST /api/v1/auth/setup/{token}/claim", s.rateLimit(s.setupLimiter, s.handleAuthSetupClaim))
	s.mux.HandleFunc("POST /api/v1/auth/setup", s.rateLimit(s.setupLimiter, s.handleAuthSetupComplete))
	s.mux.HandleFunc("POST /api/v1/auth/forgot-password", s.rateLimit(s.forgotLimiter, s.handleAuthForgotPassword))
	s.mux.HandleFunc("POST /api/v1/auth/password", s.handleAuthChangePassword)
	s.mux.HandleFunc("POST /api/v1/auth/2fa/email", s.rateLimit(s.twoFactorLimiter, s.handleTwoFactorEmail))
	s.mux.HandleFunc("POST /api/v1/auth/2fa/verify", s.rateLimit(s.twoFactorLimiter, s.handleTwoFactorVerify))

	// Admin
	s.mux.HandleFunc("POST /api/v1/admin/confirm", s.rateLimit(s.twoFactorSettingsLimiter, s.handleAdminConfirm))
	s.mux.HandleFunc("GET /api/v1/admin/users", s.handleAdminListUsers)
	s.mux.HandleFunc("POST /api/v1/admin/users", s.handleAdminCreateUser)
	s.mux.HandleFunc("PATCH /api/v1/admin/users/{id}", s.handleAdminUpdateUser)
	s.mux.HandleFunc("POST /api/v1/admin/users/{id}/reset", s.handleAdminResetUser)
	s.mux.HandleFunc("POST /api/v1/admin/users/{id}/2fa/reset", s.handleAdminResetTwoFactor)

	// User settings & profiles
	s.mux.HandleFunc("PATCH /api/v1/user/profile", s.handleUpdateProfile)
	s.mux.HandleFunc("PUT /api/v1/user/pinned-repos", s.handleSetPinnedRepos)
	s.mux.HandleFunc("PUT /api/v1/user/profile-readme", s.handleSetProfileReadme)
	s.handleWithDeadlines("PUT /api/v1/user/avatar", uploadDeadlines, s.rateLimit(s.avatarLimiter, s.handleUploadAvatar))
	s.mux.HandleFunc("DELETE /api/v1/user/avatar", s.rateLimit(s.avatarLimiter, s.handleDeleteAvatar))
	s.handleWithDeadlines("GET /api/v1/avatars/{key}", downloadDeadlines, s.handleGetAvatar)
	s.mux.HandleFunc("GET /api/v1/user/dashboard", s.handleUserDashboard)
	s.mux.HandleFunc("GET /api/v1/user/ssh-keys", s.handleListSSHKeys)
	s.mux.HandleFunc("POST /api/v1/user/ssh-keys", s.handleCreateSSHKey)
	s.mux.HandleFunc("DELETE /api/v1/user/ssh-keys/{id}", s.handleDeleteSSHKey)
	s.mux.HandleFunc("GET /api/v1/user/tokens", s.handleListTokens)
	s.mux.HandleFunc("POST /api/v1/user/tokens", s.rateLimit(s.tokenLimiter, s.handleCreateToken))
	s.mux.HandleFunc("DELETE /api/v1/user/tokens/{id}", s.handleDeleteToken)
	s.mux.HandleFunc("GET /api/v1/users/search", s.handleSearchUsers)

	// Two-factor settings (session only)
	s.mux.HandleFunc("GET /api/v1/user/2fa", s.handleGetTwoFactor)
	s.mux.HandleFunc("POST /api/v1/user/2fa/totp/setup", s.rateLimit(s.twoFactorSettingsLimiter, s.handleTOTPSetup))
	s.mux.HandleFunc("POST /api/v1/user/2fa/totp/enable", s.rateLimit(s.twoFactorSettingsLimiter, s.handleTOTPEnable))
	s.mux.HandleFunc("POST /api/v1/user/2fa/totp/disable", s.rateLimit(s.twoFactorSettingsLimiter, s.handleTOTPDisable))
	s.mux.HandleFunc("POST /api/v1/user/2fa/recovery-codes", s.rateLimit(s.twoFactorSettingsLimiter, s.handleRegenerateRecoveryCodes))
	s.mux.HandleFunc("POST /api/v1/user/2fa/email/setup", s.rateLimit(s.twoFactorSettingsLimiter, s.handleEmailTwoFactorSetup))
	s.mux.HandleFunc("POST /api/v1/user/2fa/email/enable", s.rateLimit(s.twoFactorSettingsLimiter, s.handleEmailTwoFactorEnable))
	s.mux.HandleFunc("POST /api/v1/user/2fa/email/disable", s.rateLimit(s.twoFactorSettingsLimiter, s.handleEmailTwoFactorDisable))
	s.mux.HandleFunc("POST /api/v1/user/2fa/email/step-up", s.rateLimit(s.twoFactorSettingsLimiter, s.handleStepUpEmail))
	s.mux.HandleFunc("GET /api/v1/users/{username}", s.handleGetUserProfile)

	// Repositories & Collaborators
	s.mux.HandleFunc("POST /api/v1/repos", s.handleCreateRepo)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}", s.handleGetRepo)
	s.mux.HandleFunc("PATCH /api/v1/repos/{owner}/{repo}", s.handleUpdateRepo)
	s.mux.HandleFunc("DELETE /api/v1/repos/{owner}/{repo}", s.handleDeleteRepo)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/collaborators", s.handleListCollaborators)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/collaborators", s.handleAddCollaborator)
	s.mux.HandleFunc("DELETE /api/v1/repos/{owner}/{repo}/collaborators/{username}", s.handleRemoveCollaborator)

	// Protected branches (owner only)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/branch-protections", s.handleListBranchProtections)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/branch-protections", s.handleCreateBranchProtection)
	s.mux.HandleFunc("PATCH /api/v1/repos/{owner}/{repo}/branch-protections/{id}", s.handleUpdateBranchProtection)
	s.mux.HandleFunc("DELETE /api/v1/repos/{owner}/{repo}/branch-protections/{id}", s.handleDeleteBranchProtection)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/branch-protections/{id}/bypass", s.handleAddBranchProtectionBypass)
	s.mux.HandleFunc("DELETE /api/v1/repos/{owner}/{repo}/branch-protections/{id}/bypass/{username}", s.handleRemoveBranchProtectionBypass)

	// Watch, Star & Fork
	s.mux.HandleFunc("PUT /api/v1/repos/{owner}/{repo}/watch", s.handleWatchRepo)
	s.mux.HandleFunc("DELETE /api/v1/repos/{owner}/{repo}/watch", s.handleUnwatchRepo)
	s.mux.HandleFunc("PUT /api/v1/repos/{owner}/{repo}/star", s.handleStarRepo)
	s.mux.HandleFunc("DELETE /api/v1/repos/{owner}/{repo}/star", s.handleUnstarRepo)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/stars", s.handleListStargazers)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/fork", s.handleForkRepo)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/forks", s.handleListForks)

	// Git browsing
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/overview", s.handleRepoOverview)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/tree", s.handleRepoTree)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/blob", s.handleRepoBlob)
	s.handleWithDeadlines("GET /api/v1/repos/{owner}/{repo}/raw", downloadDeadlines, s.handleRepoRaw)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/commits", s.handleRepoCommits)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/commits/{sha}", s.handleRepoCommitDetail)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/branches", s.handleRepoBranches)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/tags", s.handleRepoTags)
	s.handleWithDeadlines("GET /api/v1/repos/{owner}/{repo}/archive/{ref...}", downloadDeadlines, s.handleRepoArchive)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/compare", s.handleRepoCompare)

	// Labels
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/labels", s.handleListLabels)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/labels", s.handleCreateLabel)
	s.mux.HandleFunc("PATCH /api/v1/repos/{owner}/{repo}/labels/{id}", s.handleUpdateLabel)
	s.mux.HandleFunc("DELETE /api/v1/repos/{owner}/{repo}/labels/{id}", s.handleDeleteLabel)

	// Issues
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/issues", s.handleListIssues)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/issues", s.handleCreateIssue)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/issues/{number}", s.handleGetIssue)
	s.mux.HandleFunc("PATCH /api/v1/repos/{owner}/{repo}/issues/{number}", s.handleUpdateIssue)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/issues/{number}/comments", s.handleCreateIssueComment)
	s.mux.HandleFunc("PATCH /api/v1/repos/{owner}/{repo}/issues/{number}/comments/{commentId}", s.handleUpdateIssueComment)
	s.mux.HandleFunc("DELETE /api/v1/repos/{owner}/{repo}/issues/{number}/comments/{commentId}", s.handleDeleteIssueComment)
	s.mux.HandleFunc("PUT /api/v1/repos/{owner}/{repo}/issues/{number}/labels", s.handleSetIssueLabels)
	s.mux.HandleFunc("PUT /api/v1/repos/{owner}/{repo}/issues/{number}/assignees", s.handleSetIssueAssignees)

	// Pull Requests
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/pulls", s.handleListPulls)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/pulls", s.handleCreatePull)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/pulls/{number}", s.handleGetPull)
	s.mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/pulls/{number}/diff", s.handleGetPullDiff)
	s.mux.HandleFunc("PATCH /api/v1/repos/{owner}/{repo}/pulls/{number}", s.handleUpdatePull)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/pulls/{number}/comments", s.handleCreatePRComment)
	s.mux.HandleFunc("PATCH /api/v1/repos/{owner}/{repo}/pulls/{number}/comments/{commentId}", s.handleUpdatePRComment)
	s.mux.HandleFunc("DELETE /api/v1/repos/{owner}/{repo}/pulls/{number}/comments/{commentId}", s.handleDeletePRComment)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/pulls/{number}/reviews", s.handleCreatePRReview)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/pulls/{number}/inline-comments", s.handleCreatePRInlineComment)
	s.mux.HandleFunc("PATCH /api/v1/repos/{owner}/{repo}/pulls/{number}/inline-comments/{commentId}", s.handleUpdatePRInlineComment)
	s.mux.HandleFunc("DELETE /api/v1/repos/{owner}/{repo}/pulls/{number}/inline-comments/{commentId}", s.handleDeletePRInlineComment)
	s.mux.HandleFunc("POST /api/v1/repos/{owner}/{repo}/pulls/{number}/merge", s.handleMergePull)
	s.mux.HandleFunc("PUT /api/v1/repos/{owner}/{repo}/pulls/{number}/labels", s.handleSetPRLabels)
	s.mux.HandleFunc("PUT /api/v1/repos/{owner}/{repo}/pulls/{number}/assignees", s.handleSetPRAssignees)
	s.mux.HandleFunc("PUT /api/v1/repos/{owner}/{repo}/pulls/{number}/reviewers", s.handleSetPRReviewers)

	// Attachments
	s.handleWithDeadlines("POST /api/v1/repos/{owner}/{repo}/attachments", uploadDeadlines, s.rateLimit(s.attachmentLimiter, s.handleUploadAttachment))
	s.handleWithDeadlines("GET /api/v1/attachments/{id}", downloadDeadlines, s.handleGetAttachment)
}

func isGitSmartHTTPPath(p string) bool {
	trimmed := strings.TrimPrefix(p, "/")
	parts := strings.Split(trimmed, "/")
	if len(parts) == 4 && parts[2] == "info" && parts[3] == "refs" {
		return true
	}
	if len(parts) == 3 && (parts[2] == "git-upload-pack" || parts[2] == "git-receive-pack") {
		return true
	}
	return false
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	default:
		return true
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, types.ErrorResponse{Error: message})
}

// writeErrorCode is writeError with a code the client can react to.
func writeErrorCode(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, types.ErrorResponse{Error: message, Code: code})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil {
		return true
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return true
		}
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not found")
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, cleanStoreErrMsg(err, "conflict"))
	case errors.Is(err, store.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, cleanStoreErrMsg(err, "invalid input"))
	case errors.Is(err, store.ErrForbidden):
		writeError(w, http.StatusForbidden, cleanStoreErrMsg(err, "forbidden"))
	default:
		writeError(w, http.StatusInternalServerError, "internal server error")
	}
}

func writeGitError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, git.ErrNotFound):
		writeError(w, http.StatusNotFound, "not found")
	case errors.Is(err, git.ErrInvalidRef), errors.Is(err, git.ErrInvalidPath), errors.Is(err, git.ErrInvalidArg):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, git.ErrConflict):
		writeError(w, http.StatusConflict, "merge conflict")
	case errors.Is(err, git.ErrNonFastForward):
		writeError(w, http.StatusConflict, "ref changed concurrently, please retry")
	default:
		writeError(w, http.StatusInternalServerError, "git operation failed")
	}
}

func cleanStoreErrMsg(err error, fallback string) string {
	msg := err.Error()
	if idx := strings.Index(msg, ": "); idx >= 0 && idx+2 < len(msg) {
		return msg[idx+2:]
	}
	if msg != "" {
		return msg
	}
	return fallback
}

func parsePathInt64(r *http.Request, name string) (int64, bool) {
	raw := r.PathValue(name)
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}

func parsePathInt(r *http.Request, name string) (int, bool) {
	raw := r.PathValue(name)
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}

func parseQueryInt(r *http.Request, name string, fallback int) int {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return fallback
	}
	return v
}

func (s *Server) populateRepoCloneURLs(repo *store.Repo) {
	if repo == nil {
		return
	}
	repo.PopulateCloneURLs(s.cfg.GitHTTPBaseURL, s.cfg.SSHHost, s.cfg.SSHPort)
}

func (s *Server) populateReposCloneURLs(repos []store.Repo) {
	for i := range repos {
		repos[i].PopulateCloneURLs(s.cfg.GitHTTPBaseURL, s.cfg.SSHHost, s.cfg.SSHPort)
	}
}

// brand is the instance name used in emails.
func (s *Server) brand() mail.Brand {
	return mail.Brand{Name: s.cfg.InstanceName}
}

// userDisplayOrUsername names u, or the instance when u is nil.
func (s *Server) userDisplayOrUsername(u *store.User) string {
	if u == nil {
		return s.cfg.InstanceName
	}
	if strings.TrimSpace(u.DisplayName) != "" {
		return strings.TrimSpace(u.DisplayName)
	}
	return u.Username
}

func (s *Server) buildSetupURL(token string) string {
	return fmt.Sprintf("%s/setup/%s", strings.TrimRight(s.cfg.PublicBaseURL, "/"), token)
}

func (s *Server) buildForgotPasswordURL() string {
	return strings.TrimRight(s.cfg.PublicBaseURL, "/") + "/forgot-password"
}
