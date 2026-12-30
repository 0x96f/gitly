package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gitly/internal/api/types"
	"gitly/internal/auth"
	"gitly/internal/store"
)

type ctxKey int

const (
	ctxKeyUser ctxKey = iota + 1
	ctxKeyPATScopes
	ctxKeySessionHash
)

func setSecurityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "same-origin")
}

func (s *Server) withAuth(r *http.Request) *http.Request {
	// 1. Session cookie
	if c, err := r.Cookie(s.sessionCookieName()); err == nil && strings.TrimSpace(c.Value) != "" {
		tokenHash := auth.HashToken(strings.TrimSpace(c.Value))
		if user, err := s.store.GetSessionUser(r.Context(), tokenHash); err == nil && user != nil {
			ctx := context.WithValue(r.Context(), ctxKeyUser, user)
			ctx = context.WithValue(ctx, ctxKeySessionHash, tokenHash)
			return r.WithContext(ctx)
		}
	}

	// 2. Optional Bearer PAT
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	if after, ok := strings.CutPrefix(authHeader, "Bearer "); ok {
		rawToken := strings.TrimSpace(after)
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

// currentSessionHash returns the token hash of the cookie session that
// signed this request in, or "" for a PAT or an anonymous request.
func currentSessionHash(r *http.Request) string {
	h, _ := r.Context().Value(ctxKeySessionHash).(string)
	return h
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

// requireAdmin returns the signed-in admin of a cookie session. Admin routes
// refuse personal access tokens (403), whatever their scopes, so a leaked
// admin token cannot manage users, create admins, or reset accounts.
func requireAdmin(w http.ResponseWriter, r *http.Request) (*store.User, bool) {
	u, ok := requireSession(w, r)
	if !ok {
		return nil, false
	}
	if u.Role != "admin" {
		writeError(w, http.StatusForbidden, "admin access required")
		return nil, false
	}
	return u, true
}

const confirmationRequiredMessage = "confirm your identity to continue"

// requireConfirmedAdmin is requireAdmin for routes that change users. This
// session must also have passed POST /admin/confirm a short time ago, so a
// stolen cookie alone cannot take over other accounts. Call it before the
// handler reads or changes anything.
func (s *Server) requireConfirmedAdmin(w http.ResponseWriter, r *http.Request) (*store.User, bool) {
	u, ok := requireAdmin(w, r)
	if !ok {
		return nil, false
	}
	confirmed, err := s.store.SessionConfirmed(r.Context(), currentSessionHash(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal server error")
		return nil, false
	}
	if !confirmed {
		writeErrorCode(w, http.StatusForbidden, types.ErrorCodeConfirmationRequired, confirmationRequiredMessage)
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
		if slices.Contains(allowed, s) {
			return true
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

	// dummy is an Argon2id hash of a random secret, made on first use by
	// dummyHash. Sign-ins for a login with no usable password check
	// against it, so they take as long as a wrong password.
	dummyOnce sync.Once
	dummy     string
}

// dummyHash returns a hash with the same Argon2id cost as real password
// hashes. It is made once, the first time a login has no usable password,
// because hashing at construction would slow every server start.
func (p *passwordLimits) dummyHash() string {
	p.dummyOnce.Do(func() {
		secret := make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			log.Printf("password check: make dummy hash: %v", err)
			return
		}
		hash, err := auth.HashPassword(hex.EncodeToString(secret))
		if err != nil {
			log.Printf("password check: make dummy hash: %v", err)
			return
		}
		p.dummy = hash
	})
	return p.dummy
}

// verifyNoAccount runs one password check that always fails. Callers use it
// when the login matches no active user with a password, so the reply takes
// as long as for a wrong password and does not reveal which accounts exist.
func (p *passwordLimits) verifyNoAccount(password string) {
	p.verify(password, p.dummyHash())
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

// Deadlines for REST API requests. They replace server-wide ReadTimeout and
// WriteTimeout, which would also cut off long Git HTTP transfers. Git HTTP
// sets its own deadlines in the githttp package.
const (
	// restReadTimeout is the time to read an ordinary request body. JSON
	// bodies are at most 1 MiB, which needs only about 35 KB/s.
	restReadTimeout = 30 * time.Second
	// restWriteTimeout is the time from the start of an ordinary request
	// until its response is written.
	restWriteTimeout = 60 * time.Second

	// uploadReadTimeout is the time to read an attachment or avatar
	// upload, at most 12 MiB, which needs about 42 KB/s.
	uploadReadTimeout = 5 * time.Minute
	// uploadWriteTimeout leaves a minute after the upload deadline to
	// store the file and answer.
	uploadWriteTimeout = uploadReadTimeout + time.Minute

	// downloadIdleTimeout cuts off a raw file, archive, attachment, or
	// avatar download that writes nothing for this long. A download that
	// keeps writing may run up to downloadMaxDuration.
	downloadIdleTimeout = 60 * time.Second
	downloadMaxDuration = time.Hour
)

// deadlinePolicy sets how long a REST request may take. When idle is zero,
// the request body must arrive within read of the start and the response
// must be written within write of the start. When idle is set, each read
// or write moves both deadlines idle ahead, up to max from the start.
type deadlinePolicy struct {
	read, write time.Duration
	idle, max   time.Duration
}

var (
	restDeadlines     = deadlinePolicy{read: restReadTimeout, write: restWriteTimeout}
	uploadDeadlines   = deadlinePolicy{read: uploadReadTimeout, write: uploadWriteTimeout}
	downloadDeadlines = deadlinePolicy{idle: downloadIdleTimeout, max: downloadMaxDuration}
)

// handleWithDeadlines registers h for pattern with its own deadlines
// instead of the REST default.
func (s *Server) handleWithDeadlines(pattern string, d deadlinePolicy, h http.HandlerFunc) {
	s.mux.HandleFunc(pattern, h)
	s.routeDeadlines[pattern] = d
}

// setDeadlines applies the matched route's deadlines to the connection. It
// may wrap the request body and the response writer to track progress.
func (s *Server) setDeadlines(w http.ResponseWriter, r *http.Request) (http.ResponseWriter, *http.Request) {
	d := s.restDeadlines
	if _, pattern := s.mux.Handler(r); pattern != "" {
		if rd, ok := s.routeDeadlines[pattern]; ok {
			d = rd
		}
	}
	rc := http.NewResponseController(w)
	now := time.Now()
	hasBody := r.Body != nil && r.Body != http.NoBody

	if d.idle > 0 {
		pd := &progressDeadline{rc: rc, idle: d.idle, end: now.Add(d.max)}
		pd.extend()
		if hasBody {
			r.Body = &progressBody{ReadCloser: r.Body, pd: pd}
		}
		return &progressWriter{ResponseWriter: w, pd: pd}, r
	}

	// Errors mean the connection does not support deadlines, such as a
	// test recorder.
	writeBy := now.Add(d.write)
	_ = rc.SetWriteDeadline(writeBy)
	if !hasBody {
		// Once the body is read, net/http keeps a background read pending
		// to notice a client that goes away. If that read times out, the
		// request context is canceled, so it gets the write deadline.
		_ = rc.SetReadDeadline(writeBy)
		return w, r
	}
	_ = rc.SetReadDeadline(now.Add(d.read))
	r.Body = &eofHookBody{ReadCloser: r.Body, onEOF: func() { _ = rc.SetReadDeadline(writeBy) }}
	return w, r
}

// eofHookBody calls onEOF once, when the body has been read to the end.
type eofHookBody struct {
	io.ReadCloser
	onEOF func()
	done  bool
}

func (b *eofHookBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF && !b.done {
		b.done = true
		b.onEOF()
	}
	return n, err
}

// progressDeadline keeps a connection's read and write deadlines idle ahead
// of the last progress, but never past end.
type progressDeadline struct {
	rc   *http.ResponseController
	idle time.Duration
	end  time.Time
}

func (p *progressDeadline) extend() {
	d := time.Now().Add(p.idle)
	if d.After(p.end) {
		d = p.end
	}
	_ = p.rc.SetReadDeadline(d)
	_ = p.rc.SetWriteDeadline(d)
}

// progressBody extends the deadlines before each read of the request body.
type progressBody struct {
	io.ReadCloser
	pd *progressDeadline
}

func (b *progressBody) Read(p []byte) (int, error) {
	b.pd.extend()
	return b.ReadCloser.Read(p)
}

// progressWriter extends the deadlines before each response write.
type progressWriter struct {
	http.ResponseWriter
	pd *progressDeadline
}

func (w *progressWriter) Write(p []byte) (int, error) {
	w.pd.extend()
	return w.ResponseWriter.Write(p)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *progressWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
