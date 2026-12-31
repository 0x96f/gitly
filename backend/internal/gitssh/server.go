package gitssh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	"gitly/internal/git"
	"gitly/internal/limit"
	"gitly/internal/protect"
)

const (
	cmdUploadPack  = "git-upload-pack"
	cmdReceivePack = "git-receive-pack"

	shellRejectMessage = "Gitly SSH only supports Git operations.\n"
	handshakeTimeout   = 15 * time.Second
	authTimeout        = 10 * time.Second

	// DefaultMaxPushSize is the push size limit when WithMaxPushSize is not
	// used: 1 GiB, the same as the config default.
	DefaultMaxPushSize int64 = 1 << 30

	// defaultIdleTimeout closes a connection after this long with no data
	// read or written. Git sends side-band keepalives every 5 seconds while
	// it works, and clients with ServerAliveInterval count as traffic too.
	defaultIdleTimeout = 5 * time.Minute

	// defaultMaxSessions caps the session channels open at once on one
	// connection. Git uses one per command.
	defaultMaxSessions = 10

	// defaultMaxConns caps the open connections, counted from accept, so
	// clients that never sign in count too.
	defaultMaxConns = 512

	// defaultMaxConnsPerIP caps the open connections of one client address
	// (one /64 for IPv6). It leaves room for many users behind one address.
	defaultMaxConnsPerIP = 64

	// defaultMaxUserCommands caps the git commands one user may run at once,
	// over all their connections.
	defaultMaxUserCommands = 32

	// refusedLogInterval is the shortest time between two log lines about
	// refused connections, so a flood cannot fill the log.
	refusedLogInterval = time.Minute

	// minAcceptDelay and maxAcceptDelay bound the wait before accepting
	// again after a temporary error. The wait doubles on each error in a row.
	minAcceptDelay = 5 * time.Millisecond
	maxAcceptDelay = time.Second

	// defaultCommandTimeout stops a git command that runs longer than this,
	// even one that keeps making progress.
	defaultCommandTimeout = time.Hour

	// defaultPushGrace is how long a push may keep running once its
	// connection is gone or the command timeout passed. Stopping git at once
	// could leave the push half done.
	defaultPushGrace = 5 * time.Minute

	// defaultShutdownGrace replaces defaultPushGrace when the server shuts
	// down, so Shutdown and Close do not wait minutes for a push.
	defaultShutdownGrace = 5 * time.Second

	// onPushTimeout bounds the post-push work. It does not depend on the
	// connection, so a client that hangs up cannot cut it short.
	onPushTimeout = time.Minute
)

// RepoAccess describes the resolved repository and permissions for an SSH user.
type RepoAccess struct {
	RepoID    int64
	IsPrivate bool
	CanRead   bool
	CanWrite  bool
	// PushLimit is the largest pack, in bytes, this push may send to this
	// repo. 0 means only the server's own limit applies. The backend uses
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

// Backend decouples the Git SSH server from storage internals.
type Backend interface {
	AuthenticateSSHKey(ctx context.Context, fingerprint string) (userID int64, err error)
	ResolveRepoAccess(ctx context.Context, owner, repo string, userID int64) (*RepoAccess, error)
	// OnPush runs after a successful receive-pack. pusherID is the
	// authenticated user who pushed.
	OnPush(ctx context.Context, repoID, pusherID int64)
}

// Server is a built-in Go SSH server serving Git upload-pack and receive-pack.
type Server struct {
	addr      string
	engine    *git.Engine
	backend   Backend
	sshConfig *ssh.ServerConfig

	ctx    context.Context
	cancel context.CancelFunc

	mu     sync.Mutex
	ln     net.Listener
	conns  map[net.Conn]struct{}
	closed bool

	wg sync.WaitGroup

	// maxPushSize is the largest pack one push may send, passed to git as
	// receive.maxInputSize.
	maxPushSize int64
	// maxSessions caps the open session channels per connection.
	maxSessions int
	// connLimit caps the open connections, in total and per client address.
	connLimit *limit.Limiter
	// userCommands caps the git commands running at once per user ID.
	userCommands *limit.Limiter
	// idleTimeout closes a connection with no traffic, after the handshake.
	idleTimeout time.Duration
	// commandTimeout caps how long one git command may run. A push gets
	// pushGrace on top.
	commandTimeout time.Duration
	// pushGrace is how long receive-pack may keep running after its
	// connection ended or commandTimeout passed.
	pushGrace time.Duration
	// shutdownGrace is how long receive-pack may keep running after
	// Shutdown or Close was called.
	shutdownGrace time.Duration
}

// Option configures a Server.
type Option func(*Server)

// WithMaxPushSize sets the largest pack, in bytes, one push may send. Zero
// or a negative value keeps DefaultMaxPushSize.
func WithMaxPushSize(n int64) Option {
	return func(s *Server) {
		if n > 0 {
			s.maxPushSize = n
		}
	}
}

// pushLimit returns the largest pack, in bytes, a push to the repo in access
// may send: the server's own limit, lowered to access.PushLimit when that is
// set and smaller. It is never below 1, because git treats
// receive.maxInputSize=0 as no limit.
func (s *Server) pushLimit(access *RepoAccess) int64 {
	limit := s.maxPushSize
	if access != nil && access.PushLimit > 0 && access.PushLimit < limit {
		limit = access.PushLimit
	}
	return max(limit, 1)
}

// LoadOrGenerateHostKey loads an SSH host private key from path, or generates a new
// Ed25519 key and persists it with mode 0600 (creating parent dirs with 0700).
func LoadOrGenerateHostKey(path string) (ssh.Signer, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("host key path is required")
	}

	data, err := os.ReadFile(path)
	if err == nil {
		signer, parseErr := ssh.ParsePrivateKey(data)
		if parseErr != nil {
			return nil, fmt.Errorf("parse ssh host key %q: %w", path, parseErr)
		}
		return signer, nil
	}
	if !os.IsNotExist(err) {
		return nil, fmt.Errorf("read ssh host key %q: %w", path, err)
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create host key directory: %w", err)
	}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate ed25519 host key: %w", err)
	}

	pemBlock, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		return nil, fmt.Errorf("marshal ed25519 host key: %w", err)
	}
	pemBytes := pem.EncodeToMemory(pemBlock)

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create ssh host key %q: %w", path, err)
	}
	if _, err := f.Write(pemBytes); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("write ssh host key %q: %w", path, err)
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("chmod ssh host key %q: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("close ssh host key %q: %w", path, err)
	}

	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, fmt.Errorf("create ssh signer: %w", err)
	}
	return signer, nil
}

// NewServer constructs a Git SSH server bound to addr using the host key at hostKeyPath.
func NewServer(addr, hostKeyPath string, engine *git.Engine, backend Backend, opts ...Option) (*Server, error) {
	if engine == nil {
		return nil, errors.New("git engine is required")
	}
	if backend == nil {
		return nil, errors.New("ssh backend is required")
	}

	signer, err := LoadOrGenerateHostKey(hostKeyPath)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(context.Background())

	s := &Server{
		addr:    addr,
		engine:  engine,
		backend: backend,
		ctx:     ctx,
		cancel:  cancel,
		conns:   make(map[net.Conn]struct{}),

		maxPushSize:    DefaultMaxPushSize,
		maxSessions:    defaultMaxSessions,
		connLimit:      limit.New(defaultMaxConns, defaultMaxConnsPerIP),
		userCommands:   limit.New(0, defaultMaxUserCommands),
		idleTimeout:    defaultIdleTimeout,
		commandTimeout: defaultCommandTimeout,
		pushGrace:      defaultPushGrace,
		shutdownGrace:  defaultShutdownGrace,
	}
	for _, opt := range opts {
		opt(s)
	}

	cfg := &ssh.ServerConfig{
		ServerVersion: "SSH-2.0-Gitly",
		PublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			fp := ssh.FingerprintSHA256(key)
			authCtx, authCancel := context.WithTimeout(s.ctx, authTimeout)
			defer authCancel()

			userID, err := s.backend.AuthenticateSSHKey(authCtx, fp)
			if err != nil || userID <= 0 {
				return nil, errors.New("permission denied")
			}
			// Keep the fingerprint so every command can re-check that the
			// key still exists and still belongs to this user.
			return &ssh.Permissions{
				Extensions: map[string]string{
					"user_id": strconv.FormatInt(userID, 10),
					"fp":      fp,
				},
			}, nil
		},
	}
	cfg.AddHostKey(signer)
	s.sshConfig = cfg

	return s, nil
}

// Start listens on the server's configured address and serves SSH connections.
func (s *Server) Start() error {
	ln, err := net.Listen("tcp", s.addr)
	if err != nil {
		return fmt.Errorf("listen ssh %s: %w", s.addr, err)
	}
	return s.Serve(ln)
}

// Serve accepts and serves SSH connections on ln until Shutdown or Close is
// called or ln fails. Temporary accept errors, such as running out of file
// descriptors, are retried, because returning would stop the whole process.
func (s *Server) Serve(ln net.Listener) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = ln.Close()
		return nil
	}
	s.ln = ln
	s.mu.Unlock()

	var acceptDelay time.Duration
	var lastRefusedLog time.Time
	for {
		rawConn, err := ln.Accept()
		if err != nil {
			if s.isClosed() {
				return nil
			}
			var ne net.Error
			// Temporary is deprecated, but net/http uses it here too, and
			// nothing else reports "too many open files" on every platform.
			if errors.As(err, &ne) && ne.Temporary() {
				acceptDelay = min(max(acceptDelay*2, minAcceptDelay), maxAcceptDelay)
				log.Printf("git ssh: accept: %v; retrying in %v", err, acceptDelay)
				select {
				case <-time.After(acceptDelay):
					continue
				case <-s.ctx.Done():
					return nil
				}
			}
			return err
		}
		acceptDelay = 0

		release, err := s.connLimit.Acquire(limit.IPKey(rawConn.RemoteAddr().String()))
		if err != nil {
			// Close without a message, so a slow client cannot block this
			// loop.
			_ = rawConn.Close()
			if now := time.Now(); now.Sub(lastRefusedLog) >= refusedLogInterval {
				lastRefusedLog = now
				log.Printf("git ssh: refused connection from %s: %v (logged at most once per %v)", rawConn.RemoteAddr(), err, refusedLogInterval)
			}
			continue
		}

		s.trackConn(rawConn, true)
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			defer release()
			defer s.trackConn(c, false)
			s.handleConn(c)
		}(rawConn)
	}
}

// Close is Shutdown without a deadline: it waits until every handler has
// finished.
func (s *Server) Close() error {
	return s.Shutdown(context.Background())
}

// Shutdown shuts down the listener and active SSH connections and waits for
// handlers to finish. A push that is still running gets shutdownGrace before
// it is stopped. If ctx ends first, Shutdown returns ctx.Err() and the
// remaining handlers keep running. It returns nil if the server was already
// closed.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	ln := s.ln
	active := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		active = append(active, c)
	}
	s.mu.Unlock()

	s.cancel()

	var err error
	if ln != nil {
		err = ln.Close()
	}
	for _, c := range active {
		_ = c.Close()
	}

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Addr returns the listener's bound network address, or the configured address if not yet listening.
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln != nil {
		return s.ln.Addr().String()
	}
	return s.addr
}

func (s *Server) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *Server) trackConn(c net.Conn, add bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if add {
		if s.closed {
			_ = c.Close()
			return
		}
		s.conns[c] = struct{}{}
	} else {
		delete(s.conns, c)
	}
}

func (s *Server) handleConn(rawConn net.Conn) {
	defer rawConn.Close()

	conn := &idleConn{Conn: rawConn, idle: s.idleTimeout}
	_ = rawConn.SetDeadline(time.Now().Add(handshakeTimeout))
	sshConn, chans, reqs, err := ssh.NewServerConn(conn, s.sshConfig)
	if err != nil {
		return
	}
	// From here on, each read or write pushes the deadline idleTimeout
	// ahead, so only a connection with no traffic at all is closed.
	conn.start()
	defer sshConn.Close()

	if sshConn.Permissions == nil {
		return
	}
	userID, err := strconv.ParseInt(sshConn.Permissions.Extensions["user_id"], 10, 64)
	if err != nil || userID <= 0 {
		return
	}
	fingerprint := sshConn.Permissions.Extensions["fp"]
	if fingerprint == "" {
		return
	}

	go ssh.DiscardRequests(reqs)

	// connCtx is canceled when the connection ends. That stops a fetch at
	// once, while a push gets some time to finish (see pushContext).
	connCtx, cancelConn := context.WithCancel(s.ctx)
	defer cancelConn()

	var chWG sync.WaitGroup
	var open atomic.Int32
	for newChannel := range chans {
		if newChannel.ChannelType() != "session" {
			_ = newChannel.Reject(ssh.UnknownChannelType, "unknown channel type")
			continue
		}
		if int(open.Load()) >= s.maxSessions {
			_ = newChannel.Reject(ssh.ResourceShortage, "too many open sessions")
			continue
		}

		ch, requests, err := newChannel.Accept()
		if err != nil {
			continue
		}

		open.Add(1)
		chWG.Add(1)
		go func(channel ssh.Channel, reqCh <-chan *ssh.Request) {
			defer chWG.Done()
			defer open.Add(-1)
			s.handleSession(connCtx, channel, reqCh, userID, fingerprint)
		}(ch, requests)
	}
	cancelConn()
	chWG.Wait()
}

// idleConn closes the connection after idle without a read or write, once
// start is called. Before that, the handshake deadline set by the caller
// applies unchanged.
type idleConn struct {
	net.Conn
	idle   time.Duration
	active atomic.Bool
}

func (c *idleConn) start() {
	c.active.Store(true)
	c.extend()
}

func (c *idleConn) extend() {
	if c.active.Load() {
		// Moves the deadline of a read or write already waiting too.
		_ = c.Conn.SetDeadline(time.Now().Add(c.idle))
	}
}

func (c *idleConn) Read(p []byte) (int, error) {
	c.extend()
	return c.Conn.Read(p)
}

func (c *idleConn) Write(p []byte) (int, error) {
	c.extend()
	return c.Conn.Write(p)
}

func (s *Server) handleSession(ctx context.Context, ch ssh.Channel, requests <-chan *ssh.Request, userID int64, fingerprint string) {
	defer ch.Close()

	var gitProtocol string

	for req := range requests {
		switch req.Type {
		case "env":
			var envReq struct {
				Name  string
				Value string
			}
			if err := ssh.Unmarshal(req.Payload, &envReq); err == nil &&
				envReq.Name == "GIT_PROTOCOL" &&
				isSafeGitProtocol(envReq.Value) {
				gitProtocol = envReq.Value
				if req.WantReply {
					_ = req.Reply(true, nil)
				}
			} else if req.WantReply {
				_ = req.Reply(false, nil)
			}

		case "pty-req":
			if req.WantReply {
				_ = req.Reply(false, nil)
			}

		case "shell":
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
			_, _ = io.WriteString(ch.Stderr(), shellRejectMessage)
			sendExitStatus(ch, 1)
			return

		case "exec":
			var execReq struct {
				Command string
			}
			if err := ssh.Unmarshal(req.Payload, &execReq); err != nil {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				return
			}
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
			exitCode := s.handleExec(ctx, ch, execReq.Command, userID, fingerprint, gitProtocol)
			sendExitStatus(ch, exitCode)
			return

		default:
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}
}

func (s *Server) handleExec(connCtx context.Context, ch ssh.Channel, rawCmd string, userID int64, fingerprint, gitProtocol string) uint32 {
	// A connection can stay open and run many commands. Re-check the key on
	// each one, so deleting the key or moving it to another user stops new
	// commands. A command that is already running finishes.
	if !s.keyStillValid(fingerprint, userID) {
		_, _ = io.WriteString(ch.Stderr(), "ERROR: permission denied\n")
		return 1
	}

	cmdName, owner, repo, err := parseGitCommand(rawCmd)
	if err != nil {
		_, _ = io.WriteString(ch.Stderr(), "ERROR: invalid git command\n")
		return 1
	}

	// The slot is held until git and OnPush are done, so a push that
	// outlives its connection still counts.
	releaseSlot, err := s.userCommands.Acquire(strconv.FormatInt(userID, 10))
	if err != nil {
		_, _ = io.WriteString(ch.Stderr(), "ERROR: too many git commands running for your account, try again later\n")
		return 1
	}
	defer releaseSlot()

	ctx, cancel := context.WithTimeout(connCtx, s.commandTimeout)
	defer cancel()
	access, err := s.backend.ResolveRepoAccess(ctx, owner, repo, userID)
	if err != nil || access == nil {
		_, _ = io.WriteString(ch.Stderr(), "ERROR: repository not found\n")
		return 1
	}

	switch cmdName {
	case cmdUploadPack:
		if !access.CanRead {
			_, _ = io.WriteString(ch.Stderr(), "ERROR: repository not found\n")
			return 1
		}
	case cmdReceivePack:
		if !access.CanRead {
			_, _ = io.WriteString(ch.Stderr(), "ERROR: repository not found\n")
			return 1
		}
		if !access.CanWrite {
			_, _ = io.WriteString(ch.Stderr(), "ERROR: permission denied: you do not have write access to this repository\n")
			return 1
		}
	default:
		_, _ = io.WriteString(ch.Stderr(), "ERROR: unsupported command\n")
		return 1
	}

	repoPath := s.engine.RepoPath(access.RepoID)
	if _, err := os.Stat(repoPath); err != nil {
		_, _ = io.WriteString(ch.Stderr(), "ERROR: repository not found\n")
		return 1
	}

	env := gitEnv(gitProtocol)
	subcmd := strings.TrimPrefix(cmdName, "git-")
	args := []string{subcmd, repoPath}
	if cmdName == cmdReceivePack {
		hookArgs, hookEnv, err := preReceiveHook(access.PushRules, access.HooksDir, env)
		if err != nil {
			// Fail closed: never run a push without its protection.
			log.Printf("git ssh: repo %d: %v", access.RepoID, err)
			_, _ = io.WriteString(ch.Stderr(), "ERROR: internal server error\n")
			return 1
		}
		env = hookEnv
		// git stops reading and rejects the push once the pack passes the
		// limit, before any ref is updated.
		args = append([]string{"-c", fmt.Sprintf("receive.maxInputSize=%d", s.pushLimit(access))}, args...)
		args = append(hookArgs, args...)
	}
	runCtx := ctx
	var stdout, stderr io.Writer = ch, ch.Stderr()
	if cmdName == cmdReceivePack {
		pushCtx, cancelPush := s.pushContext(ctx)
		defer cancelPush()
		runCtx = pushCtx
		stdout, stderr = &lossyWriter{w: stdout}, &lossyWriter{w: stderr}
	}
	cmd := exec.CommandContext(runCtx, "git", args...)
	release := func() {}
	if cmdName == cmdReceivePack {
		release = git.StopGracefully(cmd)
	}
	cmd.Env = env
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		_, _ = io.WriteString(ch.Stderr(), "ERROR: internal server error\n")
		return 1
	}

	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		_, _ = io.WriteString(ch.Stderr(), "ERROR: failed to start git\n")
		return 1
	}

	// Copy SSH channel stdin to git asynchronously so cmd.Wait() never deadlocks
	// waiting for the client to close stdin after git has already exited.
	// The read also ends when the connection drops. That closes git's stdin,
	// so a push cut off mid-pack gives up at once and changes no ref.
	go func() {
		_, _ = io.Copy(stdinPipe, ch)
		_ = stdinPipe.Close()
	}()

	err = cmd.Wait()
	release()

	// Once receive-pack has started, refs may have moved even if git failed
	// or was stopped. Run OnPush in every case, under a context that the
	// closed connection cannot cancel. When no ref changed (for example, the
	// pre-receive hook declined the push), OnPush finds nothing to do.
	if cmdName == cmdReceivePack {
		pushCtx, pushCancel := context.WithTimeout(context.WithoutCancel(ctx), onPushTimeout)
		s.backend.OnPush(pushCtx, access.RepoID, userID)
		pushCancel()
	}

	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() > 0 {
			return uint32(ee.ExitCode())
		}
		return 1
	}
	return 0
}

// pushContext returns the context receive-pack runs under. It ends pushGrace
// after ctx does, or shutdownGrace after Shutdown or Close was called,
// whichever comes first. The caller must call the CancelFunc.
func (s *Server) pushContext(ctx context.Context) (context.Context, context.CancelFunc) {
	pushCtx, cancelPush := git.GraceContext(ctx, s.pushGrace)
	shutdownCtx, cancelShutdown := git.GraceContext(s.ctx, s.shutdownGrace)
	stop := context.AfterFunc(shutdownCtx, cancelPush)
	return pushCtx, func() {
		stop()
		cancelShutdown()
		cancelPush()
	}
}

// lossyWriter writes to w until a write fails, then drops everything and
// reports success. os/exec stops reading git's output after a write error,
// and git would then die of a broken pipe, maybe before its ref updates.
// Each lossyWriter is used by one goroutine only.
type lossyWriter struct {
	w      io.Writer
	failed bool
}

func (l *lossyWriter) Write(p []byte) (int, error) {
	if !l.failed {
		_, err := l.w.Write(p)
		l.failed = err != nil
	}
	return len(p), nil
}

// keyStillValid reports whether the key with this fingerprint still exists
// and still belongs to userID.
func (s *Server) keyStillValid(fingerprint string, userID int64) bool {
	if fingerprint == "" || userID <= 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(s.ctx, authTimeout)
	defer cancel()
	got, err := s.backend.AuthenticateSSHKey(ctx, fingerprint)
	return err == nil && got == userID
}

// parseGitCommand strictly parses `git-upload-pack '<path>'` or `git-receive-pack '<path>'`
// with optional matching single/double quotes, optional single leading '/', optional '.git'
// suffix, and exact owner/repo segments with no traversal or extra arguments.
func parseGitCommand(raw string) (cmdName, owner, repo string, err error) {
	trimmed := strings.TrimSpace(raw)
	idx := strings.IndexByte(trimmed, ' ')
	if idx <= 0 {
		return "", "", "", errors.New("missing command or path")
	}

	cmdName = trimmed[:idx]
	if cmdName != cmdUploadPack && cmdName != cmdReceivePack {
		return "", "", "", fmt.Errorf("unsupported command %q", cmdName)
	}

	arg := strings.TrimSpace(trimmed[idx+1:])
	if arg == "" {
		return "", "", "", errors.New("missing repository path")
	}

	var repoPath string
	switch arg[0] {
	case '\'':
		if len(arg) < 2 || arg[len(arg)-1] != '\'' {
			return "", "", "", errors.New("unclosed single quote")
		}
		repoPath = arg[1 : len(arg)-1]
		if strings.ContainsRune(repoPath, '\'') {
			return "", "", "", errors.New("unexpected single quote in repository path")
		}
	case '"':
		if len(arg) < 2 || arg[len(arg)-1] != '"' {
			return "", "", "", errors.New("unclosed double quote")
		}
		repoPath = arg[1 : len(arg)-1]
		if strings.ContainsRune(repoPath, '"') {
			return "", "", "", errors.New("unexpected double quote in repository path")
		}
	default:
		if strings.ContainsAny(arg, " \t\r\n'\"") {
			return "", "", "", errors.New("unexpected whitespace or quote in repository path")
		}
		repoPath = arg
	}

	repoPath = strings.TrimPrefix(repoPath, "/")
	if repoPath == "" || strings.HasPrefix(repoPath, "/") {
		return "", "", "", errors.New("invalid repository path")
	}

	parts := strings.Split(repoPath, "/")
	if len(parts) != 2 {
		return "", "", "", errors.New("repository path must be owner/repo")
	}

	owner = parts[0]
	repo = strings.TrimSuffix(parts[1], ".git")
	if !isSafeRepoSegment(owner) || !isSafeRepoSegment(repo) {
		return "", "", "", errors.New("invalid owner or repository name")
	}
	return cmdName, owner, repo, nil
}

func isSafeRepoSegment(seg string) bool {
	if seg == "" || seg == "." || seg == ".." || len(seg) > 128 {
		return false
	}
	if strings.HasPrefix(seg, "-") || strings.Contains(seg, "..") {
		return false
	}
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		ok := (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.'
		if !ok {
			return false
		}
	}
	return true
}

func sendExitStatus(ch ssh.Channel, code uint32) {
	payload := ssh.Marshal(struct {
		Status uint32
	}{Status: code})
	_, _ = ch.SendRequest("exit-status", false, payload)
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
