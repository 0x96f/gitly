package git

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// SyncPRHead fetches refs/heads/<headBranch> from headRepoID into
// refs/pull/<prNumber>/head in baseRepoID and returns the resulting commit SHA.
func (e *Engine) SyncPRHead(ctx context.Context, baseRepoID, headRepoID int64, prNumber int, headBranch string) (string, error) {
	if prNumber <= 0 {
		return "", fmt.Errorf("%w: invalid PR number", ErrInvalidArg)
	}
	if err := ValidateRef(headBranch); err != nil {
		return "", err
	}

	lock := e.repoLock(baseRepoID)
	lock.Lock()
	defer lock.Unlock()

	prRef := fmt.Sprintf("refs/pull/%d/head", prNumber)
	headPath := e.RepoPath(headRepoID)
	refspec := fmt.Sprintf("+refs/heads/%s:%s", headBranch, prRef)
	if _, err := e.gitRepo(ctx, baseRepoID, "fetch", "--no-tags", "--force", "--no-write-fetch-head", headPath, refspec); err != nil {
		return "", fmt.Errorf("sync PR head: %w", err)
	}

	sha, err := e.ResolveRef(ctx, baseRepoID, prRef)
	if err != nil {
		return "", fmt.Errorf("resolve synced PR head: %w", err)
	}
	return sha, nil
}

// CheckMergeable checks whether baseSHA and headSHA merge cleanly using git merge-tree --write-tree.
func (e *Engine) CheckMergeable(ctx context.Context, repoID int64, baseSHA, headSHA string) (bool, []string, error) {
	if err := ValidateRef(baseSHA); err != nil {
		return false, nil, err
	}
	if err := ValidateRef(headSHA); err != nil {
		return false, nil, err
	}

	// Resolve refs once, so the merge that runs is the merge that was
	// checked, even when a push moves the ref in between.
	base, err := e.ResolveRef(ctx, repoID, baseSHA)
	if err != nil {
		return false, nil, err
	}
	head, err := e.ResolveRef(ctx, repoID, headSHA)
	if err != nil {
		return false, nil, err
	}
	return e.checkMergeableIn(ctx, e.RepoPath(repoID), base, head)
}

// checkMergeableIn runs the CheckMergeable test against the bare repo at
// dir. Both commits must be full SHAs. merge-tree --write-tree writes the
// merged trees and blobs into dir.
func (e *Engine) checkMergeableIn(ctx context.Context, dir, baseSHA, headSHA string) (bool, []string, error) {
	if err := e.checkMergeSize(ctx, dir, baseSHA, headSHA); err != nil {
		return false, []string{}, err
	}
	_, conflicts, err := mergeTree(ctx, dir, baseSHA, headSHA)
	if errors.Is(err, ErrConflict) {
		return false, conflicts, nil
	}
	if err != nil {
		return false, []string{}, err
	}
	return true, []string{}, nil
}

// maxMergeTreeOutput caps the output of one git merge-tree, which lists the
// conflicting files.
const maxMergeTreeOutput = 64 << 20

// mergeTree runs git merge-tree --write-tree in the bare repo at dir and
// returns the merged tree. On a conflict it returns ErrConflict and the
// conflicting files. Git holds every changed path of the merge in memory, so
// the caller must first check the size with checkMergeSize or
// checkMergeSides.
func mergeTree(ctx context.Context, dir string, args ...string) (tree string, conflicts []string, err error) {
	args = append([]string{"merge-tree", "--write-tree", "--name-only", "--no-messages"}, args...)
	out, err := gitDirCapped(ctx, dir, maxMergeTreeOutput, args...)
	if errors.Is(err, ErrOutputTooLarge) {
		return "", nil, ErrMergeTooLarge
	}
	var ge *gitError
	if errors.As(err, &ge) && ge.exitCode == 1 {
		return "", parseMergeTreeConflicts(out), ErrConflict
	}
	if err != nil {
		return "", nil, fmt.Errorf("merge-tree: %w", err)
	}
	tree = strings.TrimSpace(string(out))
	if !isFullSHA(tree) {
		return "", nil, errors.New("merge-tree returned invalid tree SHA")
	}
	return tree, nil, nil
}

func parseMergeTreeConflicts(stdout []byte) []string {
	lines := strings.Split(strings.TrimRight(string(stdout), "\n"), "\n")
	if len(lines) <= 1 {
		return []string{}
	}
	// Line 0 is the resulting tree OID; subsequent non-empty lines up to the first
	// blank line are the conflicting filenames (with --name-only).
	conflicts := []string{}
	seen := make(map[string]bool)
	for _, line := range lines[1:] {
		if line == "" {
			break
		}
		if !seen[line] {
			seen[line] = true
			conflicts = append(conflicts, line)
		}
	}
	return conflicts
}

// Compare compares baseRef in baseRepoID against headRef in headRepoID (same repo or cross-fork).
func (e *Engine) Compare(ctx context.Context, baseRepoID int64, baseRef string, headRepoID int64, headRef string, opts ...DiffOption) (*CompareResult, error) {
	if err := ValidateRef(baseRef); err != nil {
		return nil, err
	}
	if err := ValidateRef(headRef); err != nil {
		return nil, err
	}

	baseSHA, err := e.ResolveRef(ctx, baseRepoID, baseRef)
	if err != nil {
		return nil, err
	}

	if headRepoID == baseRepoID {
		headSHA, err := e.ResolveRef(ctx, baseRepoID, headRef)
		if err != nil {
			return nil, err
		}
		return e.compareIn(ctx, e.RepoPath(baseRepoID), baseSHA, headSHA, opts...)
	}

	// Cross-repo: never fetch into the base repo. A fetch would copy the head
	// repo's objects into the base repo's object store, where its readers
	// could read them by SHA until the next gc. Instead, run the compare in a
	// throwaway repo that borrows both object stores through alternates.
	headSHA, err := e.ResolveRef(ctx, headRepoID, headRef)
	if err != nil {
		return nil, err
	}
	tmpRepo, cleanup, err := e.tempCompareRepo(ctx, baseRepoID, headRepoID)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	return e.compareIn(ctx, tmpRepo, baseSHA, headSHA, opts...)
}

// compareIn does the work of Compare in the bare repo at dir, which must
// contain both commits.
func (e *Engine) compareIn(ctx context.Context, dir, baseSHA, headSHA string, opts ...DiffOption) (*CompareResult, error) {
	// List commits in baseSHA..headSHA (up to 250 commits).
	// A push controls the messages, so the log is streamed and capped. Over
	// the cap, the result has the commits read so far.
	commits, _, err := logCommitsIn(ctx, dir, maxLogOutput, true, "-n250", "--format="+commitLogFormat, baseSHA+".."+headSHA)
	if err != nil {
		return nil, fmt.Errorf("compare log: %w", err)
	}

	// Diff the head against the merge base, as git diff base...head does.
	// Naming the merge base makes sure that the trees that are counted are
	// the trees that are diffed. Unrelated histories have no merge base, so
	// they are diffed against the base itself.
	diffBase := baseSHA
	if out, mbErr := gitDir(ctx, dir, "merge-base", baseSHA, headSHA); mbErr == nil {
		if diffBase = strings.TrimSpace(string(out)); !isFullSHA(diffBase) {
			return nil, fmt.Errorf("compare: invalid merge base %q", diffBase)
		}
	}
	trees, err := commitTrees(ctx, dir, diffBase, headSHA)
	if err != nil {
		return nil, fmt.Errorf("compare: %w", err)
	}
	diff, err := e.cappedDiff(ctx, dir, trees[diffBase], trees[headSHA], []string{"diff", "-M"}, []string{diffBase, headSHA}, opts...)
	if err != nil {
		return nil, fmt.Errorf("compare: %w", err)
	}

	mergeable, conflictFiles, mergeErr := e.checkMergeableIn(ctx, dir, baseSHA, headSHA)
	if mergeErr != nil {
		// Unrelated histories, too many changed files (ErrMergeTooLarge), or
		// another case that cannot be merged here.
		mergeable = false
		conflictFiles = []string{}
	}

	return &CompareResult{
		BaseSHA:        baseSHA,
		HeadSHA:        headSHA,
		Mergeable:      mergeable,
		ConflictFiles:  conflictFiles,
		Commits:        commits,
		Patch:          diff.patch,
		PatchTruncated: diff.patchTruncated,
		FilesTruncated: diff.filesTruncated,
		Files:          diff.files,
	}, nil
}

// tempCompareRepo creates a temporary bare repo whose
// objects/info/alternates lists the object stores of both repos, so git
// can read every object of both without copying any. Objects that the
// compare writes, such as merge-tree results, go into the temporary repo.
// The caller must call cleanup, which deletes the temporary repo.
func (e *Engine) tempCompareRepo(ctx context.Context, baseRepoID, headRepoID int64) (dir string, cleanup func(), err error) {
	var objectDirs []string
	for _, id := range []int64{baseRepoID, headRepoID} {
		abs, err := filepath.Abs(filepath.Join(e.RepoPath(id), "objects"))
		if err != nil {
			return "", nil, fmt.Errorf("compare repo path: %w", err)
		}
		if strings.ContainsAny(abs, "\n\r") {
			return "", nil, fmt.Errorf("%w: unsupported repo path", ErrInvalidArg)
		}
		objectDirs = append(objectDirs, abs)
	}

	parent, err := os.MkdirTemp(e.tmpDir, "gitly-compare-*")
	if err != nil {
		return "", nil, fmt.Errorf("create compare dir: %w", err)
	}
	cleanup = func() { _ = os.RemoveAll(parent) }

	dir = filepath.Join(parent, "repo.git")
	if _, err := runGit(ctx, "", nil, nil, "init", "--bare", "--quiet", dir); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("init compare repo: %w", err)
	}
	alternates := strings.Join(objectDirs, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "objects", "info", "alternates"), []byte(alternates), 0o600); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("write compare alternates: %w", err)
	}
	return dir, cleanup, nil
}

func (e *Engine) fetchToTempRef(ctx context.Context, baseRepoID, headRepoID int64, headRef string) (headSHA, tmpRef string, err error) {
	resolvedHead, err := e.ResolveRef(ctx, headRepoID, headRef)
	if err != nil {
		return "", "", err
	}

	// Determine the symbolic source ref if headRef resolves to a named ref.
	srcSpec := resolvedHead
	if symOut, symErr := e.gitRepo(ctx, headRepoID, "rev-parse", "--symbolic-full-name", headRef); symErr == nil {
		sym := strings.TrimSpace(string(symOut))
		if strings.HasPrefix(sym, "refs/") {
			srcSpec = sym
		}
	}

	tmpRef = "refs/gitly-tmp/" + randomHex(12)
	refspec := fmt.Sprintf("+%s:%s", srcSpec, tmpRef)
	if _, err := e.gitRepo(ctx, baseRepoID, "fetch", "--no-tags", "--force", "--no-write-fetch-head", e.RepoPath(headRepoID), refspec); err != nil {
		return "", "", fmt.Errorf("fetch cross-fork ref: %w", err)
	}
	return resolvedHead, tmpRef, nil
}

// MergePR merges headRef into baseBranch of repoID using strategy ("merge", "squash", or "rebase").
// It runs PrepareMerge, then UpdateBranch, then DeleteHeadBranch when
// deleteHeadBranch is true. Callers that also record the merge in the database
// should run those steps themselves, so the base branch moves only together
// with the database write.
func (e *Engine) MergePR(
	ctx context.Context,
	repoID int64,
	baseBranch, headRef, strategy, title, message, authorName, authorEmail string,
	deleteHeadBranch bool,
	headRepoID int64,
	headBranch string,
) (string, error) {
	newSHA, baseSHA, err := e.PrepareMerge(ctx, repoID, baseBranch, headRef, strategy, title, message, authorName, authorEmail, headRepoID, headBranch)
	if err != nil {
		return "", err
	}
	if err := e.UpdateBranch(ctx, repoID, baseBranch, newSHA, baseSHA); err != nil {
		return "", err
	}
	if deleteHeadBranch {
		e.DeleteHeadBranch(ctx, repoID, baseBranch, headRepoID, headBranch)
	}
	return newSHA, nil
}

// PrepareMerge builds the commit that merging headRef into baseBranch of repoID
// with strategy ("merge", "squash", or "rebase") produces. It does not move any
// branch. It returns the new commit SHA and the base branch SHA the commit was
// built on; pass both to UpdateBranch to move the base branch. Temporary refs
// are removed before it returns, and no files are checked out. A rebase
// fails with ErrTooManyRebaseCommits over maxRebaseCommits commits, and any
// strategy fails with ErrMergeTooLarge when a merge would change more than
// maxMergeFiles files on one side. The new commit objects stay in the object
// store, unreferenced, until a branch points at them or git gc prunes them.
func (e *Engine) PrepareMerge(
	ctx context.Context,
	repoID int64,
	baseBranch, headRef, strategy, title, message, authorName, authorEmail string,
	headRepoID int64,
	headBranch string,
) (newSHA, baseSHA string, err error) {
	if err := ValidateRef(baseBranch); err != nil {
		return "", "", err
	}
	if err := ValidateRef(headRef); err != nil {
		return "", "", err
	}
	if headBranch != "" {
		if err := ValidateRef(headBranch); err != nil {
			return "", "", err
		}
	}
	switch strategy {
	case "merge", "squash", "rebase":
	default:
		return "", "", fmt.Errorf("%w: unsupported merge strategy %q", ErrInvalidArg, strategy)
	}
	if authorName == "" {
		authorName = "Gitly"
	}
	if authorEmail == "" {
		authorEmail = "noreply@gitly.local"
	}

	return e.prepareMergeLocked(ctx, repoID, baseBranch, headRef, strategy, title, message, authorName, authorEmail, headRepoID, headBranch)
}

// UpdateBranch moves refs/heads/<branch> in repoID from oldSHA to newSHA as a
// compare-and-swap under the repo lock. It returns ErrNonFastForward when the
// branch no longer points at oldSHA. Calling it again with the two SHAs swapped
// undoes the move.
func (e *Engine) UpdateBranch(ctx context.Context, repoID int64, branch, newSHA, oldSHA string) error {
	if err := ValidateRef(branch); err != nil {
		return err
	}
	if !isFullSHA(newSHA) || !isFullSHA(oldSHA) {
		return fmt.Errorf("%w: commit SHAs must be 40 hex characters", ErrInvalidArg)
	}

	lock := e.repoLock(repoID)
	lock.Lock()
	defer lock.Unlock()

	fullRef := "refs/heads/" + branch
	if _, err := e.gitRepo(ctx, repoID, "update-ref", fullRef, newSHA, oldSHA); err != nil {
		// Report a concurrent change only when the branch really moved, so
		// other failures (for example a stale lock file) stay server errors.
		if cur, rErr := e.ResolveRef(ctx, repoID, fullRef); rErr != nil || cur != oldSHA {
			return fmt.Errorf("%w: %v", ErrNonFastForward, err)
		}
		return fmt.Errorf("update branch: %w", err)
	}
	return nil
}

// DeleteHeadBranch deletes refs/heads/<headBranch> in the head repository after
// a merge into baseBranch of baseRepoID. It is best effort and ignores errors.
// headRepoID <= 0 means the base repository. It never deletes the base branch
// of a same-repository pull request, and never deletes the head repository's
// default branch.
func (e *Engine) DeleteHeadBranch(ctx context.Context, baseRepoID int64, baseBranch string, headRepoID int64, headBranch string) {
	if headBranch == "" || ValidateRef(headBranch) != nil {
		return
	}
	targetRepoID := headRepoID
	if targetRepoID <= 0 {
		targetRepoID = baseRepoID
	}
	if targetRepoID == baseRepoID && headBranch == baseBranch {
		return
	}
	e.deleteBranchBestEffort(ctx, targetRepoID, headBranch)
}

func isFullSHA(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func (e *Engine) prepareMergeLocked(
	ctx context.Context,
	repoID int64,
	baseBranch, headRef, strategy, title, message, authorName, authorEmail string,
	headRepoID int64,
	headBranch string,
) (string, string, error) {
	lock := e.repoLock(repoID)
	lock.Lock()
	defer lock.Unlock()

	baseFullRef := "refs/heads/" + baseBranch
	baseSHA, err := e.ResolveRef(ctx, repoID, baseFullRef)
	if err != nil {
		return "", "", fmt.Errorf("resolve base branch: %w", err)
	}

	headSHA, err := e.ResolveRef(ctx, repoID, headRef)
	if err != nil {
		if headRepoID > 0 && headRepoID != repoID && headBranch != "" {
			var tmpRef string
			headSHA, tmpRef, err = e.fetchToTempRef(ctx, repoID, headRepoID, headBranch)
			if err != nil {
				return "", "", fmt.Errorf("resolve head ref: %w", err)
			}
			defer func() {
				_, _ = e.gitRepo(ctx, repoID, "update-ref", "-d", tmpRef)
			}()
		} else {
			return "", "", fmt.Errorf("resolve head ref: %w", err)
		}
	}

	authorEnv := []string{
		"GIT_AUTHOR_NAME=" + authorName,
		"GIT_AUTHOR_EMAIL=" + authorEmail,
		"GIT_COMMITTER_NAME=" + authorName,
		"GIT_COMMITTER_EMAIL=" + authorEmail,
	}

	commitMsg := strings.TrimSpace(title)
	if commitMsg == "" {
		commitMsg = fmt.Sprintf("Merge %s into %s", headRef, baseBranch)
	}
	if body := strings.TrimSpace(message); body != "" {
		commitMsg += "\n\n" + body
	}
	commitMsg += "\n"

	var newSHA string
	switch strategy {
	case "merge", "squash":
		if err := e.checkMergeSize(ctx, e.RepoPath(repoID), baseSHA, headSHA); err != nil {
			return "", "", err
		}
		treeSHA, _, err := mergeTree(ctx, e.RepoPath(repoID), baseSHA, headSHA)
		if err != nil {
			return "", "", err
		}

		commitArgs := []string{"commit-tree", treeSHA, "-p", baseSHA}
		if strategy == "merge" {
			commitArgs = append(commitArgs, "-p", headSHA)
		}
		commitArgs = append(commitArgs, "-F", "-")

		commitOut, err := e.gitRepoWithInput(ctx, repoID, bytes.NewBufferString(commitMsg), authorEnv, commitArgs...)
		if err != nil {
			return "", "", fmt.Errorf("commit-tree: %w", err)
		}
		newSHA = strings.TrimSpace(string(commitOut))

	case "rebase":
		var rebaseErr error
		newSHA, rebaseErr = e.rebaseCommits(ctx, repoID, baseSHA, headSHA, authorEnv)
		if rebaseErr != nil {
			return "", "", rebaseErr
		}
	}

	if !isFullSHA(newSHA) {
		return "", "", fmt.Errorf("invalid resulting commit SHA %q", newSHA)
	}
	return newSHA, baseSHA, nil
}

// maxRebaseCommits is the most commits a rebase merge replays. A longer
// branch fails with ErrTooManyRebaseCommits, so one push cannot make a merge
// run thousands of merge-tree and commit-tree processes.
const maxRebaseCommits = 1000

// maxRebaseCommitBytes caps the raw commit object read for each replayed
// commit. The object holds the headers and the full message.
const maxRebaseCommitBytes = 1 << 20

// ErrTooManyRebaseCommits means the head branch has more than
// maxRebaseCommits commits to replay. It wraps ErrInvalidArg, so the API
// answers 400 with this message.
var ErrTooManyRebaseCommits = fmt.Errorf("%w: too many commits to rebase (at most %d); use merge or squash", ErrInvalidArg, maxRebaseCommits)

// rebaseCommits replays the commits in baseSHA..headSHA on top of baseSHA and
// returns the new tip. It never checks out files: each commit is replayed
// with git merge-tree --merge-base (a three-way merge of trees inside the
// object store) and git commit-tree. Like git rebase, it drops merge commits,
// drops commits that become empty, keeps the original author, and makes the
// committer the merging user. The caller holds the repo lock.
func (e *Engine) rebaseCommits(ctx context.Context, repoID int64, baseSHA, headSHA string, committerEnv []string) (string, error) {
	// If head already has base as ancestor, fast-forward to head.
	if _, err := e.gitRepo(ctx, repoID, "merge-base", "--is-ancestor", baseSHA, headSHA); err == nil {
		return headSHA, nil
	}

	// --max-count stops the list one past the cap, so a huge branch costs
	// no more than that to detect.
	out, err := e.gitRepo(ctx, repoID, "rev-list", "--reverse", "--topo-order", "--no-merges",
		fmt.Sprintf("--max-count=%d", maxRebaseCommits+1), baseSHA+".."+headSHA)
	if err != nil {
		return "", fmt.Errorf("list rebase commits: %w", err)
	}
	commits := strings.Fields(string(out))
	if len(commits) > maxRebaseCommits {
		return "", ErrTooManyRebaseCommits
	}

	// The author comes from each replayed commit, so keep only the
	// committer from committerEnv.
	var committer []string
	for _, kv := range committerEnv {
		if strings.HasPrefix(kv, "GIT_COMMITTER_") {
			committer = append(committer, kv)
		}
	}

	tip := baseSHA
	tipTree, err := e.treeOf(ctx, repoID, tip)
	if err != nil {
		return "", err
	}
	emptyBase := "" // made on first use, for root commits
	for _, c := range commits {
		info, err := e.readRebaseCommit(ctx, repoID, c)
		if err != nil {
			return "", err
		}

		// A root commit (unrelated histories) is replayed against an empty
		// tree. merge-tree --merge-base needs a commit there, so use a
		// parentless commit of the empty tree.
		mergeBase := info.parent
		if mergeBase == "" {
			if emptyBase == "" {
				if emptyBase, err = e.emptyRootCommit(ctx, repoID); err != nil {
					return "", err
				}
			}
			mergeBase = emptyBase
		}
		parentTree, err := e.treeOf(ctx, repoID, mergeBase)
		if err != nil {
			return "", err
		}

		if err := e.checkMergeSides(ctx, e.RepoPath(repoID), parentTree, tipTree, info.tree); err != nil {
			return "", err
		}
		tree, _, err := mergeTree(ctx, e.RepoPath(repoID), "--merge-base="+mergeBase, tip, c)
		if err != nil {
			return "", err
		}

		// git rebase drops a commit that becomes empty, but keeps one that
		// was empty to begin with.
		if tree == tipTree && info.tree != parentTree {
			continue
		}

		env := append([]string{
			"GIT_AUTHOR_NAME=" + info.authorName,
			"GIT_AUTHOR_EMAIL=" + info.authorEmail,
			"GIT_AUTHOR_DATE=" + info.authorDate,
		}, committer...)
		args := []string{"commit-tree", tree, "-p", tip, "-F", "-"}
		if info.encoding != "" {
			args = append([]string{"-c", "i18n.commitEncoding=" + info.encoding}, args...)
		}
		commitOut, err := e.gitRepoWithInput(ctx, repoID, strings.NewReader(info.message), env, args...)
		if err != nil {
			return "", fmt.Errorf("commit-tree: %w", err)
		}
		newSHA := strings.TrimSpace(string(commitOut))
		if !isFullSHA(newSHA) {
			return "", fmt.Errorf("invalid rebased commit SHA %q", newSHA)
		}
		tip, tipTree = newSHA, tree
	}
	return tip, nil
}

// rebaseCommit is the part of a commit that rebaseCommits copies.
type rebaseCommit struct {
	tree, parent                        string
	authorName, authorEmail, authorDate string
	encoding                            string
	message                             string
}

// readRebaseCommit reads the raw commit object of sha, capped at
// maxRebaseCommitBytes, and parses its tree, first parent, author, encoding,
// and message. The message is kept byte for byte.
func (e *Engine) readRebaseCommit(ctx context.Context, repoID int64, sha string) (*rebaseCommit, error) {
	raw, err := gitDirCapped(ctx, e.RepoPath(repoID), maxRebaseCommitBytes, "cat-file", "commit", sha)
	if errors.Is(err, ErrOutputTooLarge) {
		// The API shows this message, so it names no server path.
		return nil, fmt.Errorf("%w: commit %s is larger than %d bytes", ErrInvalidArg, sha, maxRebaseCommitBytes)
	}
	if err != nil {
		return nil, fmt.Errorf("read commit %s: %w", sha, err)
	}
	header, message, ok := strings.Cut(string(raw), "\n\n")
	if !ok {
		header, message = strings.TrimSuffix(string(raw), "\n"), ""
	}
	info := &rebaseCommit{message: message}
	for _, line := range strings.Split(header, "\n") {
		key, val, _ := strings.Cut(line, " ")
		switch key {
		case "tree":
			info.tree = val
		case "parent":
			if info.parent == "" {
				info.parent = val
			}
		case "author":
			// "Name <email> 1600000000 +0200". Git keeps '<' and '>' out
			// of the name, and '>' out of the email.
			lt := strings.Index(val, "<")
			gt := strings.LastIndex(val, ">")
			if lt < 0 || gt < lt {
				return nil, fmt.Errorf("commit %s has a malformed author", sha)
			}
			info.authorName = strings.TrimSpace(val[:lt])
			info.authorEmail = val[lt+1 : gt]
			info.authorDate = strings.TrimSpace(val[gt+1:])
		case "encoding":
			if isEncodingName(val) {
				info.encoding = val
			}
		}
	}
	if !isFullSHA(info.tree) {
		return nil, fmt.Errorf("commit %s has no tree", sha)
	}
	return info, nil
}

// isEncodingName reports whether s looks like a charset name such as
// ISO-8859-1, so it is safe to pass to git as a config value.
func isEncodingName(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' && c != '_' && c != '.' && c != ':' {
			return false
		}
	}
	return true
}

// treeOf returns the tree SHA of commit sha.
func (e *Engine) treeOf(ctx context.Context, repoID int64, sha string) (string, error) {
	trees, err := commitTrees(ctx, e.RepoPath(repoID), sha)
	if err != nil {
		return "", err
	}
	return trees[sha], nil
}

// emptyRootCommit writes a parentless commit of the empty tree and returns
// its SHA. A fixed author, committer, and dates make it the same object
// every time.
func (e *Engine) emptyRootCommit(ctx context.Context, repoID int64) (string, error) {
	treeOut, err := e.gitRepoWithInput(ctx, repoID, strings.NewReader(""), nil, "mktree")
	if err != nil {
		return "", fmt.Errorf("write empty tree: %w", err)
	}
	env := []string{
		"GIT_AUTHOR_NAME=Gitly", "GIT_AUTHOR_EMAIL=noreply@gitly.local", "GIT_AUTHOR_DATE=1000000000 +0000",
		"GIT_COMMITTER_NAME=Gitly", "GIT_COMMITTER_EMAIL=noreply@gitly.local", "GIT_COMMITTER_DATE=1000000000 +0000",
	}
	out, err := e.gitRepoWithInput(ctx, repoID, strings.NewReader("empty rebase base\n"), env,
		"commit-tree", strings.TrimSpace(string(treeOut)), "-F", "-")
	if err != nil {
		return "", fmt.Errorf("write empty root commit: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func (e *Engine) deleteBranchBestEffort(ctx context.Context, repoID int64, branch string) {
	lock := e.repoLock(repoID)
	lock.Lock()
	defer lock.Unlock()

	if def, err := e.DefaultBranch(ctx, repoID); err == nil && def == branch {
		return
	}
	_, _ = e.gitRepo(ctx, repoID, "update-ref", "-d", "refs/heads/"+branch)
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
