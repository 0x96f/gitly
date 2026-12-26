package githttp

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"

	"gitly/internal/auth"
	"gitly/internal/git"
)

const (
	serviceUploadPack  = "git-upload-pack"
	serviceReceivePack = "git-receive-pack"
	authRealmHeader    = `Basic realm="Gitly"`
)

// RepoAccess describes the resolved repository and effective permissions for a request.
type RepoAccess struct {
	RepoID    int64
	IsPrivate bool
	CanRead   bool
	CanWrite  bool
}

// AuthUser represents an authenticated Git HTTP user.
// Empty/nil Scopes means password auth (full access); non-empty means PAT scopes
// such as "repo:read" or "repo:write".
type AuthUser struct {
	UserID int64
	Scopes []string
}

// ErrTooManyAttempts is returned by Backend.AuthenticateBasic when a rate
// limit refuses the attempt before the credentials are checked. The handler
// answers 429 without a WWW-Authenticate challenge, so git reports the error
// and does not treat the stored credentials as wrong.
var ErrTooManyAttempts = errors.New("too many failed sign-in attempts")

// Backend decouples Git Smart HTTP transport from storage and auth internals.
type Backend interface {
	// AuthenticateBasic checks HTTP Basic credentials. clientIP is the
	// caller's address, worked out with the handler's trusted proxies, for
	// rate limiting failed attempts.
	AuthenticateBasic(ctx context.Context, username, secret, clientIP string) (*AuthUser, error)
	ResolveRepoAccess(ctx context.Context, owner, repo string, user *AuthUser) (*RepoAccess, error)
	// OnPush runs after a successful receive-pack. pusherID is the
	// authenticated user who pushed.
	OnPush(ctx context.Context, repoID, pusherID int64)
}

// Handler serves Git Smart HTTP endpoints.
type Handler struct {
	engine  *git.Engine
	backend Backend
	trusted auth.TrustedProxies
}

// Option configures a Handler.
type Option func(*Handler)

// WithTrustedProxies sets the proxies whose X-Forwarded-For entries are
// believed when working out the client IP. Without it, the client IP is the
// direct peer's address.
func WithTrustedProxies(tp auth.TrustedProxies) Option {
	return func(h *Handler) { h.trusted = tp }
}

// NewHandler creates a new Git Smart HTTP handler.
func NewHandler(engine *git.Engine, backend Backend, opts ...Option) *Handler {
	h := &Handler{
		engine:  engine,
		backend: backend,
	}
	for _, opt := range opts {
		opt(h)
	}
	return h
}

// ServeHTTP handles Git Smart HTTP discovery (GET /info/refs) and RPC (POST /git-*-pack).
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	owner, repo, action, service, status := parseSmartHTTPPath(r)
	if status != 0 {
		http.Error(w, http.StatusText(status), status)
		return
	}

	if service != serviceUploadPack && service != serviceReceivePack {
		http.Error(w, "service not allowed", http.StatusForbidden)
		return
	}

	user, ok := h.authenticate(w, r)
	if !ok {
		return
	}

	access, err := h.backend.ResolveRepoAccess(r.Context(), owner, repo, user)
	if err != nil {
		if errors.Is(err, git.ErrNotFound) {
			access = nil
		} else {
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
	}

	if !authorize(w, service, user, access) {
		return
	}

	repoPath := h.engine.RepoPath(access.RepoID)
	if _, err := os.Stat(repoPath); err != nil {
		if os.IsNotExist(err) {
			http.Error(w, "repository not found", http.StatusNotFound)
			return
		}
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	switch action {
	case "info/refs":
		h.serveInfoRefs(w, r, service, repoPath)
	case "rpc":
		var pusherID int64
		if user != nil {
			pusherID = user.UserID
		}
		h.serveRPC(w, r, service, repoPath, access.RepoID, pusherID)
	default:
		http.Error(w, "not found", http.StatusNotFound)
	}
}

func parseSmartHTTPPath(r *http.Request) (owner, repo, action, service string, errStatus int) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/")
	parts := strings.Split(trimmed, "/")

	switch {
	case len(parts) == 4 && parts[2] == "info" && parts[3] == "refs":
		if r.Method != http.MethodGet {
			return "", "", "", "", http.StatusMethodNotAllowed
		}
		owner = parts[0]
		repo = strings.TrimSuffix(parts[1], ".git")
		if !isSafePathSegment(owner) || !isSafePathSegment(repo) {
			return "", "", "", "", http.StatusNotFound
		}
		service = r.URL.Query().Get("service")
		return owner, repo, "info/refs", service, 0

	case len(parts) == 3 && strings.HasPrefix(parts[2], "git-"):
		if r.Method != http.MethodPost {
			return "", "", "", "", http.StatusMethodNotAllowed
		}
		owner = parts[0]
		repo = strings.TrimSuffix(parts[1], ".git")
		if !isSafePathSegment(owner) || !isSafePathSegment(repo) {
			return "", "", "", "", http.StatusNotFound
		}
		service = parts[2]
		return owner, repo, "rpc", service, 0

	default:
		return "", "", "", "", http.StatusNotFound
	}
}

func isSafePathSegment(seg string) bool {
	if seg == "" || seg == "." || seg == ".." || len(seg) > 128 {
		return false
	}
	if strings.Contains(seg, "..") || strings.ContainsAny(seg, `/\`) {
		return false
	}
	for i := 0; i < len(seg); i++ {
		if seg[i] <= 0x20 || seg[i] == 0x7f {
			return false
		}
	}
	return true
}

func (h *Handler) authenticate(w http.ResponseWriter, r *http.Request) (*AuthUser, bool) {
	if r.Header.Get("Authorization") == "" {
		return nil, true
	}

	username, secret, ok := r.BasicAuth()
	if !ok {
		writeUnauthorized(w)
		return nil, false
	}

	user, err := h.backend.AuthenticateBasic(r.Context(), username, secret, auth.ClientIP(r, h.trusted))
	if errors.Is(err, ErrTooManyAttempts) {
		http.Error(w, "too many failed sign-in attempts, try again later", http.StatusTooManyRequests)
		return nil, false
	}
	if err != nil || user == nil {
		writeUnauthorized(w)
		return nil, false
	}
	return user, true
}

func authorize(w http.ResponseWriter, service string, user *AuthUser, access *RepoAccess) bool {
	switch service {
	case serviceUploadPack:
		if access == nil || !access.CanRead || (access.IsPrivate && user == nil) {
			if user == nil {
				writeUnauthorized(w)
			} else {
				http.Error(w, "repository not found", http.StatusNotFound)
			}
			return false
		}
		if access.IsPrivate && user != nil && !hasScope(user.Scopes, "repo:read", "repo:write") {
			http.Error(w, "forbidden: token lacks repo:read scope", http.StatusForbidden)
			return false
		}
		return true

	case serviceReceivePack:
		if user == nil {
			writeUnauthorized(w)
			return false
		}
		if access == nil || !access.CanRead {
			http.Error(w, "repository not found", http.StatusNotFound)
			return false
		}
		if !access.CanWrite {
			http.Error(w, "forbidden", http.StatusForbidden)
			return false
		}
		if !hasScope(user.Scopes, "repo:write") {
			http.Error(w, "forbidden: token lacks repo:write scope", http.StatusForbidden)
			return false
		}
		return true

	default:
		http.Error(w, "service not allowed", http.StatusForbidden)
		return false
	}
}

func hasScope(scopes []string, allowed ...string) bool {
	if len(scopes) == 0 {
		return true
	}
	for _, s := range scopes {
		for _, want := range allowed {
			if s == want {
				return true
			}
		}
	}
	return false
}

func writeUnauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", authRealmHeader)
	http.Error(w, "authentication required", http.StatusUnauthorized)
}

func (h *Handler) serveInfoRefs(w http.ResponseWriter, r *http.Request, service, repoPath string) {
	subcmd := strings.TrimPrefix(service, "git-")
	cmd := exec.CommandContext(r.Context(), "git", subcmd, "--stateless-rpc", "--advertise-refs", repoPath)
	cmd.Env = gitEnv(r.Header.Get("Git-Protocol"))

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		http.Error(w, "git error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", fmt.Sprintf("application/x-%s-advertisement", service))
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "Fri, 01 Jan 1980 00:00:00 GMT")
	w.WriteHeader(http.StatusOK)

	_, _ = io.WriteString(w, pktLine("# service="+service+"\n")+"0000")
	_, _ = w.Write(stdout.Bytes())
}

func (h *Handler) serveRPC(w http.ResponseWriter, r *http.Request, service, repoPath string, repoID, pusherID int64) {
	var body io.Reader = r.Body
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Content-Encoding")), "gzip") {
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			http.Error(w, "invalid gzip body", http.StatusBadRequest)
			return
		}
		defer gz.Close()
		body = gz
	}

	subcmd := strings.TrimPrefix(service, "git-")
	cmd := exec.CommandContext(r.Context(), "git", subcmd, "--stateless-rpc", repoPath)
	cmd.Env = gitEnv(r.Header.Get("Git-Protocol"))
	cmd.Stdin = body

	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	if err := cmd.Start(); err != nil {
		http.Error(w, "git error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", fmt.Sprintf("application/x-%s-result", service))
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)

	_, copyErr := io.Copy(w, stdout)
	waitErr := cmd.Wait()

	if copyErr == nil && waitErr == nil && service == serviceReceivePack {
		h.backend.OnPush(r.Context(), repoID, pusherID)
	}
}

func pktLine(s string) string {
	return fmt.Sprintf("%04x%s", len(s)+4, s)
}

func gitEnv(protocol string) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.TempDir(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"LC_ALL=C",
	}
	if isSafeGitProtocol(protocol) {
		env = append(env, "GIT_PROTOCOL="+protocol)
	}
	return env
}

func isSafeGitProtocol(v string) bool {
	if v == "" || len(v) > 128 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		ok := (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '=' || c == ':' || c == '.' || c == '-' || c == '_'
		if !ok {
			return false
		}
	}
	return true
}
