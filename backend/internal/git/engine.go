package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

type langCacheKey struct {
	repoID int64
	sha    string
}

// Engine manages bare Git repositories on disk and executes Git commands safely.
type Engine struct {
	reposDir string

	// tmpDir is where temporary compare repos are created. Empty means the
	// OS temp dir. Tests point it at a directory they can inspect.
	tmpDir string

	// patchLimit caps the patch output of a diff. listLimit caps the
	// name-status and numstat outputs. See SetDiffLimits.
	patchLimit int64
	listLimit  int64

	mu    sync.Mutex
	locks map[int64]*sync.Mutex

	langMu    sync.RWMutex
	langCache map[langCacheKey][]LanguageStat
}

// NewEngine creates a new Git Engine rooted at reposDir.
func NewEngine(reposDir string) *Engine {
	return &Engine{
		reposDir:   reposDir,
		patchLimit: DefaultPatchLimit,
		listLimit:  DefaultDiffListLimit,
		locks:      make(map[int64]*sync.Mutex),
		langCache:  make(map[langCacheKey][]LanguageStat),
	}
}

const (
	// DefaultPatchLimit is the largest patch, in bytes, that a commit,
	// compare, or PR diff returns. A larger patch is dropped and the result
	// reports PatchTruncated.
	DefaultPatchLimit = 10 << 20
	// DefaultDiffListLimit is a backstop for the name-status and numstat
	// outputs of the same diffs. Going over it is an ErrOutputTooLarge error.
	DefaultDiffListLimit = 64 << 20
)

// SetDiffLimits changes the patch cap and the file list cap, in bytes.
// Values of zero or less keep the current cap. It is meant for tests and
// must be called before the engine is used concurrently.
func (e *Engine) SetDiffLimits(patchBytes, listBytes int64) {
	if patchBytes > 0 {
		e.patchLimit = patchBytes
	}
	if listBytes > 0 {
		e.listLimit = listBytes
	}
}

// RepoPath returns the on-disk bare repository path for repoID.
// Repository IDs are always numeric so untrusted names never touch the filesystem.
func (e *Engine) RepoPath(repoID int64) string {
	return filepath.Join(e.reposDir, fmt.Sprintf("%d.git", repoID))
}

func (e *Engine) repoLock(repoID int64) *sync.Mutex {
	e.mu.Lock()
	defer e.mu.Unlock()
	m, ok := e.locks[repoID]
	if !ok {
		m = &sync.Mutex{}
		e.locks[repoID] = m
	}
	return m
}

func (e *Engine) lockTwo(id1, id2 int64) func() {
	if id1 == id2 {
		m := e.repoLock(id1)
		m.Lock()
		return m.Unlock
	}
	first, second := id1, id2
	if first > second {
		first, second = second, first
	}
	m1 := e.repoLock(first)
	m2 := e.repoLock(second)
	m1.Lock()
	m2.Lock()
	return func() {
		m2.Unlock()
		m1.Unlock()
	}
}

// ValidateRef checks that ref is a safe Git ref/branch/tag/SHA argument.
func ValidateRef(ref string) error {
	if ref == "" {
		return fmt.Errorf("%w: ref is empty", ErrInvalidRef)
	}
	if len(ref) > 256 {
		return fmt.Errorf("%w: ref too long", ErrInvalidRef)
	}
	if strings.HasPrefix(ref, "-") || strings.HasPrefix(ref, ".") || strings.HasPrefix(ref, "/") || strings.HasSuffix(ref, "/") || strings.HasSuffix(ref, ".") {
		return fmt.Errorf("%w: illegal leading or trailing character", ErrInvalidRef)
	}
	if strings.HasSuffix(ref, ".lock") {
		return fmt.Errorf("%w: ref cannot end with .lock", ErrInvalidRef)
	}
	if strings.Contains(ref, "..") || strings.Contains(ref, "@{") || strings.Contains(ref, "//") || strings.Contains(ref, "/.") {
		return fmt.Errorf("%w: illegal sequence in ref", ErrInvalidRef)
	}
	for i := 0; i < len(ref); i++ {
		c := ref[i]
		if c <= 0x20 || c == 0x7f {
			return fmt.Errorf("%w: control or whitespace character", ErrInvalidRef)
		}
		switch c {
		case '~', '^', ':', '?', '*', '[', '\\', ';', '$', '`', '|', '&', '(', ')', '<', '>':
			return fmt.Errorf("%w: illegal character %q", ErrInvalidRef, c)
		}
	}
	if isRootPseudoRef(ref) {
		return fmt.Errorf("%w: pseudo-ref %q is not allowed", ErrInvalidRef, ref)
	}
	return nil
}

// isRootPseudoRef reports whether ref is a root-level pseudo-ref other than
// HEAD, such as FETCH_HEAD, ORIG_HEAD, MERGE_HEAD, or AUTO_MERGE. These files
// can point at objects fetched from another repository, so callers must not
// be able to resolve them. Lowercase names are left alone: git treats them as
// branch or tag names, not root refs.
func isRootPseudoRef(ref string) bool {
	if ref == "HEAD" || strings.Contains(ref, "/") {
		return false
	}
	if ref == "AUTO_MERGE" {
		return true
	}
	name, ok := strings.CutSuffix(ref, "_HEAD")
	if !ok || name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		if c := name[i]; (c < 'A' || c > 'Z') && c != '_' {
			return false
		}
	}
	return true
}

// ValidateRelPath checks that p is a clean repository-relative path with no traversal,
// no leading slash, no backslashes, and no NUL bytes. An empty string represents repo root.
func ValidateRelPath(p string) error {
	if p == "" {
		return nil
	}
	if strings.ContainsRune(p, 0) {
		return fmt.Errorf("%w: contains NUL byte", ErrInvalidPath)
	}
	if strings.HasPrefix(p, "/") {
		return fmt.Errorf("%w: leading slash not allowed", ErrInvalidPath)
	}
	if strings.Contains(p, "\\") {
		return fmt.Errorf("%w: backslash not allowed", ErrInvalidPath)
	}
	trimmed := strings.TrimSuffix(p, "/")
	if trimmed == "" {
		return fmt.Errorf("%w: invalid path", ErrInvalidPath)
	}
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("%w: invalid path segment %q", ErrInvalidPath, seg)
		}
	}
	return nil
}

func cleanRelPath(p string) (string, error) {
	if err := ValidateRelPath(p); err != nil {
		return "", err
	}
	return strings.TrimSuffix(p, "/"), nil
}

func baseGitEnv(extra ...string) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.TempDir(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"LC_ALL=C",
	}
	return append(env, extra...)
}

type gitError struct {
	args     []string
	stderr   string
	exitCode int
	err      error
}

func (g *gitError) Error() string {
	msg := strings.TrimSpace(g.stderr)
	if msg == "" {
		return fmt.Sprintf("git %v failed: %v", g.args, g.err)
	}
	return fmt.Sprintf("git %v failed (exit %d): %s", g.args, g.exitCode, msg)
}

func (g *gitError) Unwrap() error {
	return g.err
}

func runGit(ctx context.Context, dir string, stdin io.Reader, extraEnv []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = baseGitEnv(extraEnv...)
	if stdin != nil {
		cmd.Stdin = stdin
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		exitCode := -1
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			exitCode = ee.ExitCode()
		}
		return stdout.Bytes(), &gitError{
			args:     args,
			stderr:   stderr.String(),
			exitCode: exitCode,
			err:      err,
		}
	}
	return stdout.Bytes(), nil
}

// maxStderr caps the stderr kept from a capped git command.
const maxStderr = 64 << 10

// cappedWriter keeps the first max bytes written to it and drops the rest.
type cappedWriter struct {
	buf bytes.Buffer
	max int
}

func (w *cappedWriter) Write(p []byte) (int, error) {
	if room := w.max - w.buf.Len(); room > 0 {
		if len(p) > room {
			w.buf.Write(p[:room])
		} else {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}

// runGitCapped is runGit for commands whose output size an untrusted push
// controls, such as diffs. It reads at most limit bytes of stdout. If git
// writes more, it kills git and returns an error that wraps
// ErrOutputTooLarge, so one huge diff cannot exhaust the server's memory.
func runGitCapped(ctx context.Context, limit int64, args ...string) ([]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = baseGitEnv()
	stderr := &cappedWriter{max: maxStderr}
	cmd.Stderr = stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, &gitError{args: args, exitCode: -1, err: err}
	}

	var stdout bytes.Buffer
	n, readErr := io.Copy(&stdout, io.LimitReader(pipe, limit+1))
	if n > limit {
		// Stop git now instead of letting it run to the end.
		cancel()
		_ = cmd.Wait()
		return nil, fmt.Errorf("git %v: output over %d bytes: %w", args, limit, ErrOutputTooLarge)
	}
	if readErr != nil {
		cancel()
		_ = cmd.Wait()
		return nil, &gitError{args: args, stderr: stderr.buf.String(), exitCode: -1, err: readErr}
	}
	if err := cmd.Wait(); err != nil {
		exitCode := -1
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			exitCode = ee.ExitCode()
		}
		return stdout.Bytes(), &gitError{
			args:     args,
			stderr:   stderr.buf.String(),
			exitCode: exitCode,
			err:      err,
		}
	}
	return stdout.Bytes(), nil
}

// gitDir runs git against the bare repository at dir.
func gitDir(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return runGit(ctx, "", nil, nil, append([]string{"--git-dir=" + dir}, args...)...)
}

// gitDirCapped is gitDir with runGitCapped's output cap.
func gitDirCapped(ctx context.Context, dir string, limit int64, args ...string) ([]byte, error) {
	return runGitCapped(ctx, limit, append([]string{"--git-dir=" + dir}, args...)...)
}

func (e *Engine) gitRepo(ctx context.Context, repoID int64, args ...string) ([]byte, error) {
	fullArgs := append([]string{"--git-dir=" + e.RepoPath(repoID)}, args...)
	return runGit(ctx, "", nil, nil, fullArgs...)
}

func (e *Engine) gitRepoWithInput(ctx context.Context, repoID int64, stdin io.Reader, extraEnv []string, args ...string) ([]byte, error) {
	fullArgs := append([]string{"--git-dir=" + e.RepoPath(repoID)}, args...)
	return runGit(ctx, "", stdin, extraEnv, fullArgs...)
}

// InitBare creates a new bare repository on disk with the given default branch.
func (e *Engine) InitBare(ctx context.Context, repoID int64, defaultBranch string) error {
	lock := e.repoLock(repoID)
	lock.Lock()
	defer lock.Unlock()

	return e.initBareLocked(ctx, repoID, defaultBranch)
}

func (e *Engine) initBareLocked(ctx context.Context, repoID int64, defaultBranch string) error {
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	if err := ValidateRef(defaultBranch); err != nil {
		return err
	}
	if err := os.MkdirAll(e.reposDir, 0o700); err != nil {
		return fmt.Errorf("create repos dir: %w", err)
	}
	repoPath := e.RepoPath(repoID)
	if _, err := runGit(ctx, "", nil, nil, "init", "--bare", "--initial-branch="+defaultBranch, repoPath); err != nil {
		return fmt.Errorf("init bare repo: %w", err)
	}
	return nil
}

// InitWithReadme initializes a bare repository and creates an initial commit containing README.md.
func (e *Engine) InitWithReadme(ctx context.Context, repoID int64, defaultBranch, repoName, description, authorName, authorEmail string) error {
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	if err := ValidateRef(defaultBranch); err != nil {
		return err
	}
	if authorName == "" {
		authorName = "Gitly"
	}
	if authorEmail == "" {
		authorEmail = "noreply@gitly.local"
	}

	lock := e.repoLock(repoID)
	lock.Lock()
	defer lock.Unlock()

	if err := e.initBareLocked(ctx, repoID, defaultBranch); err != nil {
		return err
	}

	tmpDir, err := os.MkdirTemp("", "gitly-init-*")
	if err != nil {
		return fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	var readme strings.Builder
	readme.WriteString("# ")
	readme.WriteString(repoName)
	readme.WriteString("\n")
	if strings.TrimSpace(description) != "" {
		readme.WriteString("\n")
		readme.WriteString(strings.TrimSpace(description))
		readme.WriteString("\n")
	}

	if err := os.WriteFile(filepath.Join(tmpDir, "README.md"), []byte(readme.String()), 0o600); err != nil {
		return fmt.Errorf("write README.md: %w", err)
	}

	authorEnv := []string{
		"GIT_AUTHOR_NAME=" + authorName,
		"GIT_AUTHOR_EMAIL=" + authorEmail,
		"GIT_COMMITTER_NAME=" + authorName,
		"GIT_COMMITTER_EMAIL=" + authorEmail,
	}

	if _, err := runGit(ctx, tmpDir, nil, authorEnv, "init", "--initial-branch="+defaultBranch); err != nil {
		return fmt.Errorf("init workdir: %w", err)
	}
	if _, err := runGit(ctx, tmpDir, nil, authorEnv, "add", "--", "README.md"); err != nil {
		return fmt.Errorf("stage README.md: %w", err)
	}
	if _, err := runGit(ctx, tmpDir, nil, authorEnv, "commit", "-m", "Initial commit"); err != nil {
		return fmt.Errorf("initial commit: %w", err)
	}
	repoPath := e.RepoPath(repoID)
	if _, err := runGit(ctx, tmpDir, nil, authorEnv, "push", repoPath, "HEAD:refs/heads/"+defaultBranch); err != nil {
		return fmt.Errorf("push initial commit: %w", err)
	}
	if _, err := e.gitRepo(ctx, repoID, "symbolic-ref", "HEAD", "refs/heads/"+defaultBranch); err != nil {
		return fmt.Errorf("set HEAD: %w", err)
	}
	return nil
}

// CloneBare forks srcRepoID into dstRepoID as an independent bare repository (no hardlinks).
func (e *Engine) CloneBare(ctx context.Context, srcRepoID, dstRepoID int64) error {
	if srcRepoID == dstRepoID {
		return fmt.Errorf("%w: source and destination repo IDs must differ", ErrInvalidArg)
	}
	unlock := e.lockTwo(srcRepoID, dstRepoID)
	defer unlock()

	if err := os.MkdirAll(e.reposDir, 0o700); err != nil {
		return fmt.Errorf("create repos dir: %w", err)
	}

	srcPath := e.RepoPath(srcRepoID)
	dstPath := e.RepoPath(dstRepoID)
	if _, err := os.Stat(srcPath); err != nil {
		if os.IsNotExist(err) {
			return ErrNotFound
		}
		return err
	}

	if _, err := runGit(ctx, "", nil, nil, "clone", "--bare", "--no-hardlinks", srcPath, dstPath); err != nil {
		return fmt.Errorf("clone bare: %w", err)
	}
	return nil
}

// DeleteRepo removes the bare repository directory from disk and clears cached metadata.
func (e *Engine) DeleteRepo(repoID int64) error {
	lock := e.repoLock(repoID)
	lock.Lock()
	defer lock.Unlock()

	e.invalidateLangCache(repoID)
	if err := os.RemoveAll(e.RepoPath(repoID)); err != nil {
		return fmt.Errorf("remove repo dir: %w", err)
	}
	return nil
}

// IsEmpty reports whether the repository has no branch refs yet.
func (e *Engine) IsEmpty(ctx context.Context, repoID int64) (bool, error) {
	if _, err := os.Stat(e.RepoPath(repoID)); err != nil {
		if os.IsNotExist(err) {
			return false, ErrNotFound
		}
		return false, err
	}
	out, err := e.gitRepo(ctx, repoID, "for-each-ref", "--count=1", "refs/heads/")
	if err != nil {
		return false, err
	}
	return len(bytes.TrimSpace(out)) == 0, nil
}

// ResolveRef resolves ref (branch, tag, SHA, or HEAD when empty) to a full 40-character commit SHA.
func (e *Engine) ResolveRef(ctx context.Context, repoID int64, ref string) (string, error) {
	target := "HEAD"
	if ref != "" {
		if err := ValidateRef(ref); err != nil {
			return "", err
		}
		target = ref
	}

	out, err := e.gitRepo(ctx, repoID, "rev-parse", "--verify", "--quiet", target+"^{commit}")
	if err != nil {
		return "", ErrNotFound
	}
	sha := strings.TrimSpace(string(out))
	if len(sha) != 40 {
		return "", ErrNotFound
	}
	return sha, nil
}

// DefaultBranch returns the repository's current default branch name (from symbolic HEAD).
func (e *Engine) DefaultBranch(ctx context.Context, repoID int64) (string, error) {
	out, err := e.gitRepo(ctx, repoID, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return "", fmt.Errorf("read default branch: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// SetDefaultBranch updates symbolic HEAD to point at refs/heads/<branch>.
func (e *Engine) SetDefaultBranch(ctx context.Context, repoID int64, branch string) error {
	if err := ValidateRef(branch); err != nil {
		return err
	}
	lock := e.repoLock(repoID)
	lock.Lock()
	defer lock.Unlock()

	if _, err := e.gitRepo(ctx, repoID, "symbolic-ref", "HEAD", "refs/heads/"+branch); err != nil {
		return fmt.Errorf("set default branch: %w", err)
	}
	return nil
}
