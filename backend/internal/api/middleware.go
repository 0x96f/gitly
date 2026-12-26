package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gitly/internal/auth"
	"gitly/internal/store"
)

type ctxKey int

const (
	ctxKeyUser ctxKey = iota + 1
	ctxKeyPATScopes
)

func setSecurityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "same-origin")
}

func (s *Server) withAuth(r *http.Request) *http.Request {
	// 1. Session cookie
	if c, err := r.Cookie(sessionCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
		tokenHash := auth.HashToken(strings.TrimSpace(c.Value))
		if user, err := s.store.GetSessionUser(r.Context(), tokenHash); err == nil && user != nil {
			ctx := context.WithValue(r.Context(), ctxKeyUser, user)
			return r.WithContext(ctx)
		}
	}

	// 2. Optional Bearer PAT
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(authHeader, "Bearer ") {
		rawToken := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
		if rawToken != "" {
			tokenHash := auth.HashToken(rawToken)
			if user, scopes, err := s.store.AuthenticatePAT(r.Context(), "", tokenHash); err == nil && user != nil {
				ctx := context.WithValue(r.Context(), ctxKeyUser, user)
				ctx = context.WithValue(ctx, ctxKeyPATScopes, scopes)
				return r.WithContext(ctx)
			}
		}
	}

	return r
}

func currentUser(r *http.Request) *store.User {
	u, _ := r.Context().Value(ctxKeyUser).(*store.User)
	return u
}

func currentPATScopes(r *http.Request) ([]string, bool) {
	scopes, ok := r.Context().Value(ctxKeyPATScopes).([]string)
	return scopes, ok
}

func viewerIDPtr(u *store.User) *int64 {
	if u == nil {
		return nil
	}
	id := u.ID
	return &id
}

func requireUser(w http.ResponseWriter, r *http.Request) (*store.User, bool) {
	u := currentUser(r)
	if u == nil {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return nil, false
	}
	return u, true
}

func requireAdmin(w http.ResponseWriter, r *http.Request) (*store.User, bool) {
	u, ok := requireUser(w, r)
	if !ok {
		return nil, false
	}
	if u.Role != "admin" {
		writeError(w, http.StatusForbidden, "admin access required")
		return nil, false
	}
	return u, true
}

// resolveRepo resolves {owner}/{repo} from the request path and enforces repository visibility
// and optional write/owner permission requirements.
// CRITICAL: Unauthorized reads on private repositories ALWAYS return 404 (never 403).
func (s *Server) resolveRepo(w http.ResponseWriter, r *http.Request, requireWrite, requireOwner bool) (*store.Repo, bool) {
	owner := r.PathValue("owner")
	repoName := r.PathValue("repo")
	viewer := currentUser(r)
	vid := viewerIDPtr(viewer)

	repo, err := s.store.GetRepoByOwnerAndName(r.Context(), owner, repoName, vid)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not found")
			return nil, false
		}
		writeError(w, http.StatusInternalServerError, "internal server error")
		return nil, false
	}

	canRead, err := s.store.CanReadRepo(r.Context(), repo.ID, vid)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not found")
			return nil, false
		}
		writeError(w, http.StatusInternalServerError, "internal server error")
		return nil, false
	}
	if !canRead {
		writeError(w, http.StatusNotFound, "not found")
		return nil, false
	}

	// Enforce PAT scopes if request is authenticated via Bearer PAT.
	if scopes, isPAT := currentPATScopes(r); isPAT {
		if repo.IsPrivate && !hasPATScope(scopes, "repo:read", "repo:write") {
			writeError(w, http.StatusNotFound, "not found")
			return nil, false
		}
	}

	s.populateRepoCloneURLs(repo)

	if requireOwner {
		if viewer == nil {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return nil, false
		}
		if !repo.ViewerIsOwner {
			writeError(w, http.StatusForbidden, "repository owner permission required")
			return nil, false
		}
		if scopes, isPAT := currentPATScopes(r); isPAT && !hasPATScope(scopes, "repo:write") {
			writeError(w, http.StatusForbidden, "token lacks repo:write scope")
			return nil, false
		}
	}

	if requireWrite {
		if viewer == nil {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return nil, false
		}
		if !repo.ViewerCanWrite {
			writeError(w, http.StatusForbidden, "repository write permission required")
			return nil, false
		}
		if scopes, isPAT := currentPATScopes(r); isPAT && !hasPATScope(scopes, "repo:write") {
			writeError(w, http.StatusForbidden, "token lacks repo:write scope")
			return nil, false
		}
	}

	return repo, true
}

func hasPATScope(scopes []string, allowed ...string) bool {
	for _, s := range scopes {
		for _, want := range allowed {
			if s == want {
				return true
			}
		}
	}
	return false
}

const tooManyRequestsMessage = "too many requests, please try again later"

func (s *Server) rateLimit(rl *auth.RateLimiter, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !rl.Allow(s.clientIP(r)) {
			writeError(w, http.StatusTooManyRequests, tooManyRequestsMessage)
			return
		}
		next(w, r)
	}
}

// clientIP returns the caller's IP, believing X-Forwarded-For only from the
// proxies in GITLY_TRUSTED_PROXIES.
func (s *Server) clientIP(r *http.Request) string {
	return auth.ClientIP(r, s.cfg.TrustedProxies)
}

// Failed-password limits. Every password check (Argon2id) for login, change
// password, and Git HTTP Basic auth takes a slot first and gives it back when
// the password is right, so only failures count. A refused attempt never runs
// Argon2id.
const (
	// accountPasswordFailureLimit failed password checks per account per
	// window, across login, change password, and Git HTTP Basic auth.
	accountPasswordFailureLimit  = 20
	accountPasswordFailureWindow = 15 * time.Minute

	// gitPasswordIPFailureLimit failed Git HTTP Basic password checks per
	// client IP per window. It stops one IP from spreading guesses over
	// many accounts.
	gitPasswordIPFailureLimit  = 30
	gitPasswordIPFailureWindow = 15 * time.Minute

	// changePasswordLimit requests to POST /auth/password per user per window.
	changePasswordLimit  = 10
	changePasswordWindow = 15 * time.Minute
)

// passwordLimits is shared by the API server and the Git HTTP transport, so
// failures on one count on the other.
type passwordLimits struct {
	// accountFailures is keyed by accountKeyForUser or accountKeyForLogin.
	accountFailures *auth.RateLimiter
	// gitIPFailures is keyed by client IP.
	gitIPFailures *auth.RateLimiter
	// verify checks a password against a stored hash. Tests wrap it to
	// count calls.
	verify func(password, hash string) bool
}

func newPasswordLimits() *passwordLimits {
	return &passwordLimits{
		accountFailures: auth.NewRateLimiter(accountPasswordFailureLimit, accountPasswordFailureWindow),
		gitIPFailures:   auth.NewRateLimiter(gitPasswordIPFailureLimit, gitPasswordIPFailureWindow),
		verify:          auth.VerifyPassword,
	}
}

// accountKeyForUser is the failure key for a known account, so its username
// and email share one count.
func accountKeyForUser(id int64) string {
	return "user:" + strconv.FormatInt(id, 10)
}

// accountKeyForLogin is the failure key for a login that matches no user.
// Unknown logins are limited too, so a 429 does not reveal which accounts
// exist.
func accountKeyForLogin(login string) string {
	return "login:" + strings.ToLower(strings.TrimSpace(login))
}

// accountKey picks the failure key for a login and the user it found, if any.
func accountKey(login string, user *store.User) string {
	if user != nil {
		return accountKeyForUser(user.ID)
	}
	return accountKeyForLogin(login)
}
