package githttp

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"gitly/internal/auth"
	"gitly/internal/git"
	"gitly/internal/limit"
	"gitly/internal/protect"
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
	// PushLimit is the largest pack, in bytes, this push may send to this
	// repo. 0 means only the handler's own limit applies. The backend uses
	// it to enforce per-repo and per-user size limits.
	PushLimit int64
	// PushRules are the protected branch rules that apply to this pusher.
	// When it is not empty, receive-pack runs the pre-receive hook in
	// HooksDir with these rules. Empty means no hook runs.
	PushRules []protect.Rule
	// HooksDir is the absolute directory that holds the pre-receive hook.
	// A push with PushRules but no HooksDir is refused, so protection is
	// never skipped.
	HooksDir string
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

	// maxPushSize is the largest pack one push may send. It is passed to
	// git as receive.maxInputSize and also caps the request body.
	maxPushSize int64
	// uploadPackLimit caps the (decoded) request body of a fetch or clone,
	// which holds only "want" and "have" negotiation lines.
	uploadPackLimit int64
	// idleTimeout is how long a request may go without reading request
	// body data or writing response data before the connection is cut.
	idleTimeout time.Duration
	// maxDuration caps a whole request, however much data flows.
	maxDuration time.Duration
	// pushGrace is how long receive-pack may keep running after its client
	// disconnected or maxDuration passed.
	pushGrace time.Duration
	// shutdownGrace is how long receive-pack may keep running after
	// BeginShutdown was called.
	shutdownGrace time.Duration

	// userCommands caps the git processes running at once per signed-in
	// user.
	userCommands *limit.Limiter
	// anonCommands caps the git processes running at once for anonymous
	// requests, per client address and in total. It is separate from
	// userCommands, so anonymous traffic cannot use up the slots of
	// signed-in users.
	anonCommands *limit.Limiter

	// shutdownCtx is canceled by BeginShutdown.
	shutdownCtx context.Context
	shutdown    context.CancelFunc
}

const (
	// DefaultMaxPushSize is the push size limit when WithMaxPushSize is not
	// used: 1 GiB, the same as the config default.
	DefaultMaxPushSize int64 = 1 << 30

	// pushBodySlack is added to the push size limit to get the receive-pack
	// request body cap. The body holds the ref update commands and push
	// options before the pack, and 16 MiB fits well over 100,000 of them.
	pushBodySlack int64 = 16 << 20

	// defaultUploadPackLimit caps the body of a fetch or clone request.
	// 64 MiB of "have" lines is over a million commits of negotiation in
	// one round, far more than any real client sends.
	defaultUploadPackLimit int64 = 64 << 20

	// defaultIdleTimeout is how long a Git HTTP request may stall. Git
	// sends side-band keepalives every 5 seconds while it works, so a
	// healthy transfer never comes close.
	defaultIdleTimeout = 60 * time.Second

	// defaultMaxDuration caps one Git HTTP request, even one that keeps
	// making progress.
	defaultMaxDuration = time.Hour

	// defaultPushGrace is how long a push may keep running once its request
	// is over. Stopping git at once could leave the push half done. The
	// request body has ended by then, so git only has its hooks and ref
	// updates left.
	defaultPushGrace = 5 * time.Minute

	// defaultShutdownGrace replaces defaultPushGrace when the server shuts
	// down. Git then gets up to 5 more seconds to clean up, so a push ends
	// within the time the server waits for its requests.
	defaultShutdownGrace = 5 * time.Second

	// defaultMaxCallerCommands caps the git processes one caller may run at
	// once. A caller is a signed-in user, or a client address (one /64 for
	// IPv6) for anonymous requests.
	defaultMaxCallerCommands = 32

	// defaultMaxAnonCommands caps the git processes running at once for all
	// anonymous requests together.
	defaultMaxAnonCommands = 128

	// retryAfterSeconds is the Retry-After value sent when a cap is reached.
	retryAfterSeconds = 10

	// onPushTimeout bounds the post-push work. It does not depend on the
	// request, so a client that hangs up cannot cut it short.
	onPushTimeout = time.Minute
)

// errBodyTooLarge is returned by a capped request body once it passes its
// limit.
var errBodyTooLarge = errors.New("request body too large")

// WithMaxPushSize sets the largest pack, in bytes, one push may send. Zero
// or a negative value keeps DefaultMaxPushSize.
func WithMaxPushSize(n int64) Option {
	return func(h *Handler) {
		if n > 0 {
			h.maxPushSize = n
		}
	}
}

// pushLimit returns the largest pack, in bytes, a push to the repo in access
// may send: the handler's own limit, lowered to access.PushLimit when that
// is set and smaller. It is never below 1, because git treats
// receive.maxInputSize=0 as no limit.
func (h *Handler) pushLimit(access *RepoAccess) int64 {
	limit := h.maxPushSize
	if access != nil && access.PushLimit > 0 && access.PushLimit < limit {
		limit = access.PushLimit
	}
	return max(limit, 1)
}

// receivePackBodyLimit is the cap on a push request body: the push size
// limit plus room for the ref update commands.
func receivePackBodyLimit(pushLimit int64) int64 {
	return pushLimit + pushBodySlack
}

// bodyLimit returns the request body cap for service. pushLimit is the
// pack size limit for a push.
func (h *Handler) bodyLimit(service string, pushLimit int64) int64 {
	if service == serviceReceivePack {
		return receivePackBodyLimit(pushLimit)
	}
	return h.uploadPackLimit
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
	shutdownCtx, shutdown := context.WithCancel(context.Background())
	h := &Handler{
		engine:          engine,
		backend:         backend,
		maxPushSize:     DefaultMaxPushSize,
		uploadPackLimit: defaultUploadPackLimit,
		idleTimeout:     defaultIdleTimeout,
		maxDuration:     defaultMaxDuration,
		pushGrace:       defaultPushGrace,
		shutdownGrace:   defaultShutdownGrace,
		userCommands:    limit.New(0, defaultMaxCallerCommands),
		anonCommands:    limit.New(defaultMaxAnonCommands, defaultMaxCallerCommands),
		shutdownCtx:     shutdownCtx,
		shutdown:        shutdown,
	}
	for _, opt := range opts {
		opt(h)
	}
	return h
}

// BeginShutdown tells the handler that the server is shutting down. Pushes
// that are running, and pushes that start later, are stopped after
// shutdownGrace. It returns at once and does not wait for them. It is safe to
// call more than once and while requests are served.
//
// http.Server.Shutdown waits for running requests but does not cancel them,
// so without this call a slow push could still run when the process exits.
func (h *Handler) BeginShutdown() { h.shutdown() }

// pushContext returns the context receive-pack runs under. It ends pushGrace
// after ctx does, or shutdownGrace after BeginShutdown was called, whichever
// comes first. The caller must call the CancelFunc.
func (h *Handler) pushContext(ctx context.Context) (context.Context, context.CancelFunc) {
	pushCtx, cancelPush := git.GraceContext(ctx, h.pushGrace)
	shutdownCtx, cancelShutdown := git.GraceContext(h.shutdownCtx, h.shutdownGrace)
	stop := context.AfterFunc(shutdownCtx, cancelPush)
	return pushCtx, func() {
		stop()
		cancelShutdown()
		cancelPush()
	}
}

// ServeHTTP handles Git Smart HTTP discovery (GET /info/refs) and RPC (POST /git-*-pack).
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Bound the request in time: it is cut off after idleTimeout without
	// progress, and after maxDuration in any case. Git runs under the same
	// overall deadline, except that a push gets pushGrace on top.
	end := time.Now().Add(h.maxDuration)
	ctx, cancel := context.WithDeadline(r.Context(), end)
	defer cancel()
	r = r.WithContext(ctx)
	pd := &progressDeadline{rc: http.NewResponseController(w), idle: h.idleTimeout, end: end}
	pd.extend()
	if r.Body != nil && r.Body != http.NoBody {
		r.Body = &progressBody{ReadCloser: r.Body, pd: pd}
	}
	w = &progressWriter{ResponseWriter: w, pd: pd}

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

	// Held until the handler returns, so git and OnPush are both covered.
	release, ok := h.acquireSlot(w, r, user)
	if !ok {
		return
	}
	defer release()

	switch action {
	case "info/refs":
		h.serveInfoRefs(w, r, service, repoPath)
	case "rpc":
		var pusherID int64
		if user != nil {
			pusherID = user.UserID
		}
		// access comes from this request, so a receive-pack POST uses the
		// PushLimit and PushRules the backend worked out for this push.
		h.serveRPC(w, r, pd, service, repoPath, pusherID, access)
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

// acquireSlot takes a git process slot for the caller. When a cap is reached
// it writes the error response and returns false. The response has no
// WWW-Authenticate header, so git does not treat the credentials as wrong.
func (h *Handler) acquireSlot(w http.ResponseWriter, r *http.Request, user *AuthUser) (release func(), ok bool) {
	var err error
	if user != nil {
		release, err = h.userCommands.Acquire("user:" + strconv.FormatInt(user.UserID, 10))
	} else {
		release, err = h.anonCommands.Acquire("ip:" + limit.IPKey(auth.ClientIP(r, h.trusted)))
	}
	if err == nil {
		return release, true
	}
	w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds))
	if errors.Is(err, limit.ErrTotal) {
		http.Error(w, "the server is busy, try again later", http.StatusServiceUnavailable)
	} else {
		http.Error(w, "too many git requests running, try again later", http.StatusTooManyRequests)
	}
	return nil, false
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

// serveRPC runs upload-pack or receive-pack for one POST. access is the
// repo access resolved for this request, and pd holds its deadlines.
func (h *Handler) serveRPC(w http.ResponseWriter, r *http.Request, pd *progressDeadline, service, repoPath string, pusherID int64, access *RepoAccess) {
	pushLimit := h.pushLimit(access)
	env := gitEnv(r.Header.Get("Git-Protocol"))
	var hookArgs []string
	if service == serviceReceivePack {
		var err error
		hookArgs, env, err = preReceiveHook(access.PushRules, access.HooksDir, env)
		if err != nil {
			// Fail closed: never run a push without its protection.
			log.Printf("git http: repo %d: %v", access.RepoID, err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
	}

	// A fetch stops at once when the client goes away. A push gets
	// pushGrace to finish, and then a graceful stop, so it leaves no ref
	// lock behind. A push that was cut off mid-pack does not use the grace:
	// reading the body fails, which closes git's stdin, and git gives up
	// before it changes a ref.
	ctx := r.Context()
	stopCut := func() bool { return true }
	if service == serviceReceivePack {
		pushCtx, cancel := h.pushContext(ctx)
		defer cancel()
		ctx = pushCtx
		// Stopping git is not enough when the client is still connected.
		// Wait also waits for the copy of the body to git's stdin, and that
		// would hang on a silent client until the idle timeout.
		stopCut = context.AfterFunc(pushCtx, pd.cut)
		defer stopCut()
	}

	// Cap the body both as sent and after gzip decoding. The first cap
	// stops a client that streams endless bytes, the second a gzip bomb.
	limit := h.bodyLimit(service, pushLimit)
	if r.ContentLength > limit {
		http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	var body io.Reader = &cappedReader{r: r.Body, left: limit}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Content-Encoding")), "gzip") {
		gz, err := gzip.NewReader(body)
		if err != nil {
			http.Error(w, "invalid gzip body", http.StatusBadRequest)
			return
		}
		defer gz.Close()
		body = &cappedReader{r: gz, left: limit}
	}

	subcmd := strings.TrimPrefix(service, "git-")
	args := []string{subcmd, "--stateless-rpc", repoPath}
	if service == serviceReceivePack {
		// git stops reading and rejects the push once the pack passes
		// the limit, before any ref is updated.
		args = append([]string{"-c", fmt.Sprintf("receive.maxInputSize=%d", pushLimit)}, args...)
		args = append(hookArgs, args...)
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	release := func() {}
	if service == serviceReceivePack {
		release = git.StopGracefully(cmd)
	}
	cmd.Env = env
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

	if _, err := io.Copy(w, stdout); err != nil {
		// The client cannot take the reply. Drain git's output so it does
		// not block on a full pipe and can finish its ref updates.
		_, _ = io.Copy(io.Discard, stdout)
	}
	_ = cmd.Wait()
	release()
	// Git is done, so the reply may still go out while OnPush runs.
	stopCut()

	// Once receive-pack has started, refs may have moved even if the reply
	// could not be written or git failed. Run OnPush in every case, under a
	// context that a client disconnect cannot cancel. When no ref changed
	// (for example, the pre-receive hook declined the push), OnPush finds
	// nothing to do.
	if service == serviceReceivePack {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), onPushTimeout)
		h.backend.OnPush(ctx, access.RepoID, pusherID)
		cancel()
	}
}

// cappedReader reads at most left bytes from r and then fails with
// errBodyTooLarge. Unlike io.LimitReader it does not end in a clean EOF, so
// git sees a broken request rather than a short one.
type cappedReader struct {
	r    io.Reader
	left int64
}

func (c *cappedReader) Read(p []byte) (int, error) {
	if c.left <= 0 {
		return 0, errBodyTooLarge
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	return n, err
}

// progressDeadline keeps a connection's read and write deadlines at idle
// from the last progress, but never past end. Both deadlines move together:
// once the request body is read, net/http keeps a background read pending
// on the connection, and if that read times out the request is canceled.
type progressDeadline struct {
	rc   *http.ResponseController
	idle time.Duration
	end  time.Time

	mu    sync.Mutex
	isCut bool // set by cut
}

func (p *progressDeadline) extend() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.isCut {
		return
	}
	d := time.Now().Add(p.idle)
	if d.After(p.end) {
		d = p.end
	}
	// Errors mean the writer does not support deadlines, such as a test
	// recorder. The context deadline still applies.
	_ = p.rc.SetReadDeadline(d)
	_ = p.rc.SetWriteDeadline(d)
}

// cut makes every read and write on the connection fail from now on, also
// one that is already waiting. Later calls to extend do nothing.
func (p *progressDeadline) cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.isCut = true
	now := time.Now()
	_ = p.rc.SetReadDeadline(now)
	_ = p.rc.SetWriteDeadline(now)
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

func pktLine(s string) string {
	return fmt.Sprintf("%04x%s", len(s)+4, s)
}

// preReceiveHook returns the git arguments and the child environment that
// make receive-pack run the protected branch hook for rules. env is the
// environment gitEnv built; the result is a copy with the rules added. The
// rules are encoded per push, because they depend on the pusher. With no
// rules it returns no arguments and env unchanged. With rules but no
// absolute hooksDir it returns an error, and the caller must refuse the
// push.
func preReceiveHook(rules []protect.Rule, hooksDir string, env []string) ([]string, []string, error) {
	if len(rules) == 0 {
		return nil, env, nil
	}
	if hooksDir == "" || !filepath.IsAbs(hooksDir) {
		return nil, nil, fmt.Errorf("protected branch rules apply but the hooks dir %q is not an absolute path; push refused", hooksDir)
	}
	encoded, err := protect.EncodeRules(rules)
	if err != nil {
		return nil, nil, err
	}
	args := []string{"-c", "core.hooksPath=" + hooksDir}
	out := append(append([]string(nil), env...), protect.EnvRules+"="+encoded)
	return args, out, nil
}

// gitEnv builds the environment of a git child from scratch, so no server
// or client variable leaks into git or its hooks.
func gitEnv(protocol string) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.TempDir(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		// Anyone who can push can push refs/replace/*, which makes git read
		// another object in place of the real one. Ignore those refs.
		// Otherwise receive-pack could accept a commit whose parents are
		// missing, because the replacement looks complete.
		"GIT_NO_REPLACE_OBJECTS=1",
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
