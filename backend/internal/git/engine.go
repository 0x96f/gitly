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
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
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

	// maxDiffFiles is the most changed files a diff may list. See
	// SetMaxDiffFiles.
	maxDiffFiles int

	mu    sync.Mutex
	locks map[int64]*sync.Mutex

	langMu    sync.RWMutex
	langCache map[langCacheKey]langCacheEntry

	// trashInUse holds trash paths from TrashRepo that are not yet purged
	// or restored. SweepTrash skips them.
	trashMu    sync.Mutex
	trashInUse map[string]bool
}

// NewEngine creates a new Git Engine rooted at reposDir.
func NewEngine(reposDir string) *Engine {
	return &Engine{
		reposDir:     reposDir,
		patchLimit:   DefaultPatchLimit,
		listLimit:    DefaultDiffListLimit,
		maxDiffFiles: DefaultMaxDiffFiles,
		locks:        make(map[int64]*sync.Mutex),
		langCache:    make(map[langCacheKey]langCacheEntry),
		trashInUse:   make(map[string]bool),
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
	// DefaultMaxDiffFiles is the most files a commit, compare, or PR diff may
	// change by default. A diff over it comes back without files or patch,
	// and the result reports FilesTruncated.
	DefaultMaxDiffFiles = 5000
	// MaxDiffFilesCeiling is the highest value SetMaxDiffFiles accepts.
	MaxDiffFilesCeiling = 10000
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

// SetMaxDiffFiles changes how many changed files a diff may have. Zero or
// less keeps the current value, and a value above MaxDiffFilesCeiling is
// lowered to it. It must be called before the engine is used concurrently.
func (e *Engine) SetMaxDiffFiles(n int) {
	if n <= 0 {
		return
	}
	e.maxDiffFiles = min(n, MaxDiffFilesCeiling)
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

// baseGitEnv is the environment of every git command the engine runs. extra
// is added to it.
func baseGitEnv(extra ...string) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.TempDir(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		// Anyone who can push can push refs/replace/*, which makes git read
		// another object in place of the real one. Ignore those refs.
		// Otherwise a page could show content that is not in the commit, and
		// a push between a size check and the diff or merge after it could
		// swap in a tree that was never checked.
		"GIT_NO_REPLACE_OBJECTS=1",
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

// maxGitOutput is a hard ceiling on the stdout that runGit keeps in
// memory. No legitimate buffered git call comes close to it. Calls whose
// output size a push controls use a much smaller cap (runGitCapped) or
// stream the output (streamGit). The ceiling makes sure that no buffered
// call is fully unbounded.
const maxGitOutput = 256 << 20

// runGit runs git and returns its stdout. Output over maxGitOutput stops git
// and returns an error that wraps ErrOutputTooLarge.
func runGit(ctx context.Context, dir string, stdin io.Reader, extraEnv []string, args ...string) ([]byte, error) {
	return runGitLimited(ctx, dir, stdin, extraEnv, maxGitOutput, args...)
}

// maxStderr caps the stderr kept from a git command.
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
// writes more, it stops git and returns an error that wraps
// ErrOutputTooLarge, so one huge diff cannot exhaust the server's memory.
func runGitCapped(ctx context.Context, limit int64, args ...string) ([]byte, error) {
	return runGitLimited(ctx, "", nil, nil, limit, args...)
}

// runGitLimited runs git in dir and keeps at most limit bytes of stdout and
// maxStderr bytes of stderr. When git exits with an error, the stdout read
// so far is returned with the *gitError, because some callers read it
// (merge-tree exit 1 lists the conflicts).
func runGitLimited(ctx context.Context, dir string, stdin io.Reader, extraEnv []string, limit int64, args ...string) ([]byte, error) {
	var stdout bytes.Buffer
	err := streamGit(ctx, dir, stdin, extraEnv, limit, func(r io.Reader) error {
		_, err := io.Copy(&stdout, r)
		return err
	}, args...)
	if errors.Is(err, ErrOutputTooLarge) {
		return nil, err
	}
	return stdout.Bytes(), err
}

// errStopReading is returned by a streamGit read function that has all it
// needs. streamGit then stops git and reports success.
var errStopReading = errors.New("stop reading git output")

// streamGit runs git and passes its stdout to read as it arrives, so the
// caller can parse records without holding the whole output in memory.
// The reader returns an error that wraps ErrOutputTooLarge once git has
// written more than limit bytes. If read returns an error, git is stopped
// and the error is returned, except errStopReading, which means success.
// If read returns nil, it must have read to EOF. Git is stopped with SIGTERM,
// also when ctx is canceled, so it can remove its lock files.
func streamGit(ctx context.Context, dir string, stdin io.Reader, extraEnv []string, limit int64, read func(io.Reader) error, args ...string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = baseGitEnv(extraEnv...)
	if stdin != nil {
		cmd.Stdin = stdin
	}
	stderr := &cappedWriter{max: maxStderr}
	cmd.Stderr = stderr
	release := StopGracefully(cmd)
	defer release()
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return &gitError{args: args, exitCode: -1, err: err}
	}

	readErr := read(&capReader{r: pipe, left: limit, limit: limit, args: args})
	if readErr != nil {
		// Stop git now instead of letting it run to the end. Nobody reads
		// the pipe anymore, so close it too: a process that is blocked on
		// writing to it then fails right away.
		cancel()
		_ = pipe.Close()
		_ = cmd.Wait()
		switch {
		case errors.Is(readErr, errStopReading):
			return nil
		case errors.Is(readErr, ErrOutputTooLarge):
			return readErr
		}
		return &gitError{args: args, stderr: stderr.buf.String(), exitCode: -1, err: readErr}
	}
	if err := cmd.Wait(); err != nil {
		exitCode := -1
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			exitCode = ee.ExitCode()
		}
		return &gitError{
			args:     args,
			stderr:   stderr.buf.String(),
			exitCode: exitCode,
			err:      err,
		}
	}
	return nil
}

// capReader passes through at most limit bytes. If more data follows, it
// returns an error that wraps ErrOutputTooLarge instead.
type capReader struct {
	r     io.Reader
	left  int64
	limit int64
	args  []string
}

func (c *capReader) Read(p []byte) (int, error) {
	if c.left <= 0 {
		var one [1]byte
		n, err := c.r.Read(one[:])
		if n > 0 {
			return 0, fmt.Errorf("git %v: output over %d bytes: %w", c.args, c.limit, ErrOutputTooLarge)
		}
		return 0, err
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	return n, err
}

// gitDir runs git against the bare repository at dir.
func gitDir(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return runGit(ctx, "", nil, nil, append([]string{"--git-dir=" + dir}, args...)...)
}

// gitDirCapped is gitDir with runGitCapped's output cap.
func gitDirCapped(ctx context.Context, dir string, limit int64, args ...string) ([]byte, error) {
	return runGitCapped(ctx, limit, append([]string{"--git-dir=" + dir}, args...)...)
}

// gitRepoCapped is gitRepo with runGitCapped's output cap. Use it for any
// command whose output size a push controls.
func (e *Engine) gitRepoCapped(ctx context.Context, repoID int64, limit int64, args ...string) ([]byte, error) {
	return gitDirCapped(ctx, e.RepoPath(repoID), limit, args...)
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

// trashSuffix separates "<id>.git" from the random part of a trash directory name.
const trashSuffix = ".git.deleting-"

// trashNamePattern matches only trash directory names made by TrashRepo:
// "<id>.git.deleting-<hex>". Plain "<id>.git" repositories never match.
var trashNamePattern = regexp.MustCompile(`^[0-9]+\.git\.deleting-[0-9a-f]+$`)

// TrashRepo renames the repository directory "<id>.git" to
// "<id>.git.deleting-<random hex>" in the same directory, so the repository is
// gone from its path in one atomic step. It returns the trash path. Pass it to
// PurgeTrash to remove the data, or to RestoreRepo to undo. When the repository
// directory does not exist, it returns an empty path and no error, and
// PurgeTrash and RestoreRepo treat the empty path as nothing to do.
func (e *Engine) TrashRepo(repoID int64) (string, error) {
	lock := e.repoLock(repoID)
	lock.Lock()
	defer lock.Unlock()

	e.invalidateLangCache(repoID)
	src := e.RepoPath(repoID)
	if _, err := os.Lstat(src); err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", fmt.Errorf("stat repo dir: %w", err)
	}
	trashPath := filepath.Join(e.reposDir, fmt.Sprintf("%d%s%s", repoID, trashSuffix, randomHex(8)))

	// Mark the path as in use before it exists, so a concurrent SweepTrash
	// never removes a repository that may still be restored.
	e.trashMu.Lock()
	e.trashInUse[trashPath] = true
	e.trashMu.Unlock()

	if err := os.Rename(src, trashPath); err != nil {
		e.releaseTrash(trashPath)
		return "", fmt.Errorf("move repo dir to trash: %w", err)
	}
	return trashPath, nil
}

// RestoreRepo moves a directory made by TrashRepo for repoID back to the
// repository path. It fails if the repository path already exists.
func (e *Engine) RestoreRepo(repoID int64, trashPath string) error {
	if trashPath == "" {
		return nil
	}
	if err := e.checkTrashPath(trashPath); err != nil {
		return err
	}
	if !strings.HasPrefix(filepath.Base(trashPath), fmt.Sprintf("%d%s", repoID, trashSuffix)) {
		return fmt.Errorf("%w: trash path does not belong to repository %d", ErrInvalidArg, repoID)
	}

	lock := e.repoLock(repoID)
	lock.Lock()
	defer lock.Unlock()

	dst := e.RepoPath(repoID)
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("restore repo dir: %s already exists", dst)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat repo dir: %w", err)
	}
	if err := os.Rename(trashPath, dst); err != nil {
		return fmt.Errorf("restore repo dir: %w", err)
	}
	e.releaseTrash(trashPath)
	e.invalidateLangCache(repoID)
	return nil
}

// PurgeTrash removes a directory made by TrashRepo. If it fails, the directory
// stays and a later SweepTrash removes it.
func (e *Engine) PurgeTrash(trashPath string) error {
	if trashPath == "" {
		return nil
	}
	if err := e.checkTrashPath(trashPath); err != nil {
		return err
	}
	// Release first: even if RemoveAll fails, SweepTrash may retry it.
	e.releaseTrash(trashPath)
	if err := os.RemoveAll(trashPath); err != nil {
		return fmt.Errorf("purge trash: %w", err)
	}
	return nil
}

// RepoExistsFunc reports whether the database still has a row for repoID.
// SweepTrash calls it to tell a deleted repository from a live one.
type RepoExistsFunc func(ctx context.Context, repoID int64) (bool, error)

// TrashSweepResult lists what SweepTrash did. Paths are full trash paths.
type TrashSweepResult struct {
	// Removed holds trash whose repository row is gone.
	Removed []string
	// Restored holds trash moved back to "<id>.git" because the repository
	// row still exists and its directory was missing.
	Restored []string
	// Left holds trash kept for a live repository: its "<id>.git" exists,
	// or a newer trash entry for the same repository was restored instead.
	Left []string
}

// trashEntry is one trash directory found by SweepTrash.
type trashEntry struct {
	path    string
	modTime time.Time
}

// SweepTrash cleans up "<id>.git.deleting-<hex>" directories in the repos
// directory, such as those left by a crash during a repository delete. It
// skips trash that a TrashRepo call in this process still holds (not yet
// purged or restored), and never touches plain "<id>.git" directories.
//
// For each repository ID found in trash names it asks repoExists:
//
//   - Lookup error: the trash is left alone and the error is returned.
//   - Row gone: the trash is removed.
//   - Row exists and "<id>.git" is missing: a delete crashed after moving
//     the files aside but before deleting the row. The newest trash entry
//     (by modification time) is restored with RestoreRepo. Any other trash
//     for that ID is left alone.
//   - Row exists and "<id>.git" exists: the trash is left alone.
//
// It is safe to call at any time, including at startup and when the repos
// directory does not exist yet. It keeps going after a failure and returns
// all errors joined.
func (e *Engine) SweepTrash(ctx context.Context, repoExists RepoExistsFunc) (TrashSweepResult, error) {
	var res TrashSweepResult
	if repoExists == nil {
		return res, fmt.Errorf("%w: SweepTrash needs a repo lookup", ErrInvalidArg)
	}
	entries, err := os.ReadDir(e.reposDir)
	if err != nil {
		if os.IsNotExist(err) {
			return res, nil
		}
		return res, fmt.Errorf("read repos dir: %w", err)
	}

	var errs []error
	byRepo := make(map[int64][]trashEntry)
	var ids []int64
	for _, entry := range entries {
		name := entry.Name()
		if !trashNamePattern.MatchString(name) {
			continue
		}
		p := filepath.Join(e.reposDir, name)
		if e.trashHeld(p) {
			continue
		}
		id, err := strconv.ParseInt(name[:strings.IndexByte(name, '.')], 10, 64)
		if err != nil || id <= 0 {
			errs = append(errs, fmt.Errorf("sweep trash: %s: bad repository ID", name))
			continue
		}
		info, err := entry.Info()
		if err != nil {
			if !os.IsNotExist(err) {
				errs = append(errs, fmt.Errorf("sweep trash: stat %s: %w", name, err))
			}
			continue
		}
		if _, seen := byRepo[id]; !seen {
			ids = append(ids, id)
		}
		byRepo[id] = append(byRepo[id], trashEntry{path: p, modTime: info.ModTime()})
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		trash := byRepo[id]
		exists, err := repoExists(ctx, id)
		if err != nil {
			errs = append(errs, fmt.Errorf("sweep trash: look up repository %d: %w", id, err))
			continue
		}
		if !exists {
			for _, t := range trash {
				if e.trashHeld(t.path) {
					continue
				}
				if err := os.RemoveAll(t.path); err != nil {
					errs = append(errs, fmt.Errorf("sweep trash: %w", err))
					continue
				}
				res.Removed = append(res.Removed, t.path)
			}
			continue
		}

		if _, err := os.Lstat(e.RepoPath(id)); err == nil {
			for _, t := range trash {
				res.Left = append(res.Left, t.path)
			}
			continue
		} else if !os.IsNotExist(err) {
			errs = append(errs, fmt.Errorf("sweep trash: stat repository %d: %w", id, err))
			continue
		}

		// Restore the newest entry. Ties go to the larger name so the
		// choice is the same on every run.
		sort.Slice(trash, func(i, j int) bool {
			if !trash[i].modTime.Equal(trash[j].modTime) {
				return trash[i].modTime.After(trash[j].modTime)
			}
			return trash[i].path > trash[j].path
		})
		if err := e.RestoreRepo(id, trash[0].path); err != nil {
			errs = append(errs, fmt.Errorf("sweep trash: restore repository %d: %w", id, err))
			continue
		}
		res.Restored = append(res.Restored, trash[0].path)
		for _, t := range trash[1:] {
			res.Left = append(res.Left, t.path)
		}
	}
	return res, errors.Join(errs...)
}

// trashHeld reports whether a TrashRepo call in this process still holds
// trashPath.
func (e *Engine) trashHeld(trashPath string) bool {
	e.trashMu.Lock()
	defer e.trashMu.Unlock()
	return e.trashInUse[trashPath]
}

// checkTrashPath accepts only trash directory names directly inside the repos directory.
func (e *Engine) checkTrashPath(trashPath string) error {
	if filepath.Dir(trashPath) != filepath.Clean(e.reposDir) || !trashNamePattern.MatchString(filepath.Base(trashPath)) {
		return fmt.Errorf("%w: not a trash path", ErrInvalidArg)
	}
	return nil
}

func (e *Engine) releaseTrash(trashPath string) {
	e.trashMu.Lock()
	delete(e.trashInUse, trashPath)
	e.trashMu.Unlock()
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

// BranchExists reports whether the repository has a branch with exactly
// this short name. It lists refs instead of resolving one, so the match is
// exact even on a case-insensitive file system and a tag with the same name
// does not count. The caller validates name first.
func (e *Engine) BranchExists(ctx context.Context, repoID int64, name string) (bool, error) {
	if name == "" || strings.HasPrefix(name, "-") {
		return false, ErrInvalidRef
	}
	want := "refs/heads/" + name
	out, err := e.gitRepo(ctx, repoID, "for-each-ref", "--format=%(refname)", want)
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(string(out), "\n") {
		if line == want {
			return true, nil
		}
	}
	return false, nil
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
