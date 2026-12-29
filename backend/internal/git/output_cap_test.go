package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

// These tests put hostile objects straight into a bare repo: a tree bomb
// (nested trees that point at the same subtree many times) and commits
// with huge, highly compressible messages. Each browse call must finish in
// a few seconds and keep its memory bounded. Every call runs under a
// deadline, so a regression fails instead of hanging CI.

const (
	// bombDeadline bounds each call. Without the caps the calls run until
	// it expires.
	bombDeadline = 30 * time.Second
	// bombMaxDuration is how long a capped call may take.
	bombMaxDuration = 10 * time.Second
	// bombMaxAlloc is how much a capped call may allocate in total.
	bombMaxAlloc = 512 << 20
)

// bombGit runs git against the bare repo at dir with stdin and returns
// trimmed stdout.
func bombGit(t *testing.T, dir, stdin string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"--git-dir=" + dir}, args...)...)
	cmd.Env = baseGitEnv(
		"GIT_AUTHOR_NAME=Mallory", "GIT_AUTHOR_EMAIL=mallory@example.com",
		"GIT_COMMITTER_NAME=Mallory", "GIT_COMMITTER_EMAIL=mallory@example.com",
	)
	cmd.Stdin = strings.NewReader(stdin)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

// bombTree writes a tree bomb into the repo at dir and returns its root
// tree. The bottom tree has width .go files that all point at one blob.
// Each of the levels above has width subtrees that all point at the tree
// below, so the root names width^(levels+1) files with levels+2 objects.
// extra entries ("<mode> <type> <id>\t<name>" lines) are added to the root.
func bombTree(t *testing.T, dir string, width, levels int, extra ...string) string {
	t.Helper()
	blob := bombGit(t, dir, "package bomb\n", "hash-object", "-w", "--stdin")
	var b strings.Builder
	for i := 0; i < width; i++ {
		fmt.Fprintf(&b, "100644 blob %s\tf%d.go\n", blob, i)
	}
	tree := bombGit(t, dir, b.String(), "mktree")
	for l := 0; l < levels; l++ {
		b.Reset()
		for i := 0; i < width; i++ {
			fmt.Fprintf(&b, "040000 tree %s\td%d\n", tree, i)
		}
		if l == levels-1 {
			for _, line := range extra {
				b.WriteString(line + "\n")
			}
		}
		tree = bombGit(t, dir, b.String(), "mktree")
	}
	return tree
}

// bombRepo creates repo 1 whose main branch has two commits: a root commit
// with a 10^10-file tree bomb, then a commit that adds README.md next to it.
// It returns the engine and both commit SHAs.
func bombRepo(t *testing.T) (e *Engine, root, top string) {
	t.Helper()
	e = NewEngine(t.TempDir())
	if err := e.InitBare(context.Background(), 1, "main"); err != nil {
		t.Fatalf("InitBare: %v", err)
	}
	dir := e.RepoPath(1)
	root = bombGit(t, dir, "bomb\n", "commit-tree", bombTree(t, dir, 10, 9))
	readme := bombGit(t, dir, "# bomb\n", "hash-object", "-w", "--stdin")
	tree := bombTree(t, dir, 10, 9, "100644 blob "+readme+"\tREADME.md")
	top = bombGit(t, dir, "add readme\n", "commit-tree", tree, "-p", root)
	bombGit(t, dir, "", "update-ref", "refs/heads/main", top)
	return e, root, top
}

// bombMeasure runs fn under bombDeadline and fails the test when it takes
// longer than bombMaxDuration or allocates more than bombMaxAlloc.
func bombMeasure(t *testing.T, name string, fn func(ctx context.Context)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), bombDeadline)
	defer cancel()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	fn(ctx)
	elapsed := time.Since(start)
	runtime.ReadMemStats(&after)
	if elapsed > bombMaxDuration {
		t.Errorf("%s took %v, want under %v", name, elapsed, bombMaxDuration)
	}
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc > bombMaxAlloc {
		t.Errorf("%s allocated %d MiB, want under %d MiB", name, alloc>>20, bombMaxAlloc>>20)
	}
}

func TestTreeBombLanguagesAreUnavailableAndCached(t *testing.T) {
	e, _, top := bombRepo(t)

	bombMeasure(t, "ComputeLanguages", func(ctx context.Context) {
		stats, err := e.ComputeLanguages(ctx, 1, "main")
		if !errors.Is(err, ErrOutputTooLarge) || stats != nil {
			t.Errorf("ComputeLanguages = %v, %v; want nil and ErrOutputTooLarge", stats, err)
		}
	})

	// The outcome is cached, so a repeat request does not list the tree again.
	e.langMu.RLock()
	cached, ok := e.langCache[langCacheKey{repoID: 1, sha: top}]
	e.langMu.RUnlock()
	if !ok || !cached.tooLarge {
		t.Fatalf("cache entry = %+v, %v; want tooLarge", cached, ok)
	}
	bombMeasure(t, "ComputeLanguages (cached)", func(ctx context.Context) {
		if _, err := e.ComputeLanguages(ctx, 1, "main"); !errors.Is(err, ErrOutputTooLarge) {
			t.Errorf("cached ComputeLanguages err = %v, want ErrOutputTooLarge", err)
		}
	})
}

// Language stats still work for a normal tree, and one blob used by many
// files counts once per file.
func TestLanguagesCountSharedBlobsPerFile(t *testing.T) {
	e := NewEngine(t.TempDir())
	if err := e.InitBare(context.Background(), 1, "main"); err != nil {
		t.Fatalf("InitBare: %v", err)
	}
	dir := e.RepoPath(1)
	goBlob := bombGit(t, dir, "package x\n", "hash-object", "-w", "--stdin") // 10 bytes
	pyBlob := bombGit(t, dir, "print(1)\n", "hash-object", "-w", "--stdin")  // 9 bytes
	tree := bombGit(t, dir, fmt.Sprintf("100644 blob %[1]s\ta.go\n100644 blob %[1]s\tb.go\n100644 blob %[1]s\tc.go\n100644 blob %[2]s\tx.py\n", goBlob, pyBlob), "mktree")
	commit := bombGit(t, dir, "langs\n", "commit-tree", tree)
	bombGit(t, dir, "", "update-ref", "refs/heads/main", commit)

	stats, err := e.ComputeLanguages(context.Background(), 1, "main")
	if err != nil || len(stats) != 2 {
		t.Fatalf("ComputeLanguages = %+v, %v", stats, err)
	}
	if stats[0].Name != "Go" || stats[0].Bytes != 30 || stats[1].Name != "Python" || stats[1].Bytes != 9 {
		t.Fatalf("ComputeLanguages = %+v, want Go 30 bytes and Python 9 bytes", stats)
	}
}

func TestTreeBombListTreeHasLastCommits(t *testing.T) {
	e, root, top := bombRepo(t)

	bombMeasure(t, "ListTree", func(ctx context.Context) {
		entries, err := e.ListTree(ctx, 1, "main", "")
		if err != nil {
			t.Fatalf("ListTree: %v", err)
		}
		if len(entries) != 11 {
			t.Fatalf("ListTree returned %d entries, want 11", len(entries))
		}
		for _, entry := range entries {
			want := root
			if entry.Name == "README.md" {
				want = top
			}
			if entry.LastCommit == nil || entry.LastCommit.SHA != want {
				t.Errorf("%s LastCommit = %+v, want %s", entry.Name, entry.LastCommit, want)
			}
		}
	})

	bombMeasure(t, "ListTree(d3/d7)", func(ctx context.Context) {
		entries, err := e.ListTree(ctx, 1, "main", "d3/d7")
		if err != nil {
			t.Fatalf("ListTree(d3/d7): %v", err)
		}
		if len(entries) != 10 || entries[0].LastCommit == nil || entries[0].LastCommit.SHA != root {
			t.Fatalf("ListTree(d3/d7) = %d entries, first LastCommit %+v", len(entries), entries[0].LastCommit)
		}
	})

	bombMeasure(t, "ListCommits", func(ctx context.Context) {
		commits, hasMore, err := e.ListCommits(ctx, 1, "main", "", 1, 30)
		if err != nil || hasMore || len(commits) != 2 || commits[0].SHA != top {
			t.Fatalf("ListCommits = %d commits, hasMore %v, err %v", len(commits), hasMore, err)
		}
	})

	bombMeasure(t, "FindReadme", func(ctx context.Context) {
		readme, err := e.FindReadme(ctx, 1, "main", "")
		if err != nil || readme == nil || readme.Content != "# bomb\n" {
			t.Fatalf("FindReadme = %+v, %v", readme, err)
		}
	})
}

// An archive of a tree bomb is refused before anything is written.
func TestTreeBombArchiveIsRefused(t *testing.T) {
	e, _, _ := bombRepo(t)
	for _, format := range []string{"zip", "tar.gz"} {
		bombMeasure(t, "WriteArchive "+format, func(ctx context.Context) {
			var out bytes.Buffer
			err := e.WriteArchive(ctx, 1, "main", format, "bomb", &out)
			if !errors.Is(err, ErrOutputTooLarge) || out.Len() != 0 {
				t.Errorf("WriteArchive(%s) wrote %d bytes, err %v; want 0 and ErrOutputTooLarge", format, out.Len(), err)
			}
		})
	}
}

// The one-level tree walk in populateLastCommits must agree with a
// per-path git log for edits, deletes, re-adds, subdirectories, and merges.
func TestLastCommitWalkMatchesPerPathLog(t *testing.T) {
	ctx := context.Background()
	e := NewEngine(t.TempDir())
	if err := e.InitWithReadme(ctx, 1, "main", "walk", "", "Alice", "alice@example.com"); err != nil {
		t.Fatalf("InitWithReadme: %v", err)
	}
	commitFilesToRepo(t, e, 1, "main", map[string][]byte{"a.txt": []byte("1\n"), "dir/x.go": []byte("x\n")}, "add a and x")
	commitFilesToRepo(t, e, 1, "main", map[string][]byte{"b.txt": []byte("1\n"), "dir/y.go": []byte("y\n")}, "add b and y")
	commitFilesToRepo(t, e, 1, "main", map[string][]byte{"a.txt": []byte("2\n"), "b.txt": nil}, "edit a, delete b")
	commitFilesToRepo(t, e, 1, "side", map[string][]byte{"c.txt": []byte("side\n")}, "add c on side")
	commitFilesToRepo(t, e, 1, "main", map[string][]byte{"dir/x.go": []byte("x2\n"), "b.txt": []byte("back\n")}, "edit x, re-add b")

	// Merge side into main by hand, so the merge commit has two parents.
	dir := e.RepoPath(1)
	mergedTree := strings.Fields(bombGit(t, dir, "", "merge-tree", "--write-tree", "main", "side"))[0]
	merge := bombGit(t, dir, "merge side\n", "commit-tree", mergedTree, "-p", "main", "-p", "side")
	bombGit(t, dir, "", "update-ref", "refs/heads/main", merge)
	sha := mustResolve(t, e, "main")

	for _, relPath := range []string{"", "dir"} {
		entries, err := e.listTreeRaw(ctx, 1, sha, relPath)
		if err != nil {
			t.Fatalf("listTreeRaw(%q): %v", relPath, err)
		}
		remaining := make(map[string]int, len(entries))
		for i := range entries {
			remaining[entries[i].Name] = i
		}
		args := []string{"-n", "250", "--format=" + commitSummaryFormat, sha}
		if relPath != "" {
			args = append(args, "--", relPath)
		}
		commits, _, err := e.logCommits(ctx, 1, maxLogOutput, false, args...)
		if err != nil {
			t.Fatalf("logCommits: %v", err)
		}
		e.attributeChangedEntries(ctx, 1, relPath, commits, entries, remaining)
		if len(remaining) != 0 {
			t.Fatalf("walk at %q left %d entries for the fallback", relPath, len(remaining))
		}
		for _, entry := range entries {
			want, err := e.lastCommitForPath(ctx, 1, sha, entry.Path)
			if err != nil || want == nil {
				t.Fatalf("lastCommitForPath(%s): %v", entry.Path, err)
			}
			if entry.LastCommit == nil || entry.LastCommit.SHA != want.SHA {
				t.Errorf("%s: walk says %+v, git log says %s (%s)", entry.Path, entry.LastCommit, want.SHA, want.Subject)
			}
		}
	}
}

func mustResolve(t *testing.T, e *Engine, ref string) string {
	t.Helper()
	sha, err := e.ResolveRef(context.Background(), 1, ref)
	if err != nil {
		t.Fatalf("ResolveRef(%s): %v", ref, err)
	}
	return sha
}

// bombMessageRepo creates repo 1 with a README commit, then a commit whose
// subject and body are huge runs of one byte, and points main at it.
func bombMessageRepo(t *testing.T, subjectBytes, bodyBytes int) (e *Engine, bomb string) {
	t.Helper()
	e = NewEngine(t.TempDir())
	if err := e.InitWithReadme(context.Background(), 1, "main", "msg", "", "Alice", "alice@example.com"); err != nil {
		t.Fatalf("InitWithReadme: %v", err)
	}
	dir := e.RepoPath(1)
	parent := mustResolve(t, e, "main")
	msg := strings.Repeat("S", subjectBytes) + "\n\n" + strings.Repeat("B", bodyBytes) + "\n"
	bomb = bombGit(t, dir, msg, "commit-tree", parent+"^{tree}", "-p", parent)
	bombGit(t, dir, "", "update-ref", "refs/heads/main", bomb)
	return e, bomb
}

// bombLowerLogCaps lowers the commit log caps for one test.
func bombLowerLogCaps(t *testing.T, output int64, field int) {
	t.Helper()
	oldOutput, oldField := maxLogOutput, maxLogField
	maxLogOutput, maxLogField = output, field
	t.Cleanup(func() { maxLogOutput, maxLogField = oldOutput, oldField })
}

// A message under the log cap but over the field cap keeps the whole
// record, with the subject and body cut to the field cap.
func TestHugeCommitMessageFieldsAreCut(t *testing.T) {
	bombLowerLogCaps(t, 4<<20, 64<<10)
	e, bomb := bombMessageRepo(t, 512<<10, 1<<20)

	ctx := context.Background()
	commits, hasMore, err := e.ListCommits(ctx, 1, "main", "", 1, 30)
	if err != nil || hasMore || len(commits) != 2 {
		t.Fatalf("ListCommits = %d commits, hasMore %v, err %v", len(commits), hasMore, err)
	}
	c := commits[0]
	if c.SHA != bomb || len(c.Subject) != 64<<10 || len(c.Body) != 64<<10 || c.AuthorName != "Mallory" || len(c.Parents) != 1 {
		t.Fatalf("bomb commit: sha %s subject %d body %d author %q parents %v", c.SHA, len(c.Subject), len(c.Body), c.AuthorName, c.Parents)
	}

	branches, err := e.ListBranches(ctx, 1)
	if err != nil || len(branches) != 1 || len(branches[0].Subject) != 64<<10 {
		t.Fatalf("ListBranches = %d branches, err %v", len(branches), err)
	}
}

// A message over the log cap cuts the record. The commit is still listed
// with what was read, and no call fails.
func TestHugeCommitMessageOverLogCapDegrades(t *testing.T) {
	bombLowerLogCaps(t, 1<<20, 64<<10)
	e, bomb := bombMessageRepo(t, 16, 4<<20)
	ctx := context.Background()

	commits, hasMore, err := e.ListCommits(ctx, 1, "main", "", 1, 30)
	if err != nil || !hasMore || len(commits) != 1 {
		t.Fatalf("ListCommits = %d commits, hasMore %v, err %v; want 1, true, nil", len(commits), hasMore, err)
	}
	if c := commits[0]; c.SHA != bomb || c.Subject != strings.Repeat("S", 16) || len(c.Body) != 64<<10 || c.AuthorName != "" {
		t.Fatalf("cut commit: sha %s subject %q body %d author %q", c.SHA, c.Subject, len(c.Body), c.AuthorName)
	}

	detail, err := e.GetCommitDiff(ctx, 1, bomb)
	if err != nil || detail.Commit.SHA != bomb || len(detail.Commit.Body) > 64<<10 {
		t.Fatalf("GetCommitDiff: %v", err)
	}

	// The tree listing reads no bodies, and the message bomb changed no
	// files, so README.md keeps its own commit.
	entries, err := e.ListTree(ctx, 1, "main", "")
	if err != nil || len(entries) != 1 || entries[0].LastCommit == nil || entries[0].LastCommit.SHA == bomb {
		t.Fatalf("ListTree = %+v, %v", entries, err)
	}

	blob, err := e.ReadBlob(ctx, 1, "main", "README.md", 0)
	if err != nil || blob.LastCommit == nil {
		t.Fatalf("ReadBlob = %+v, %v", blob, err)
	}
}

// A commit cut by the log cap has no parents. The last-commit pass must not
// take it for a root commit and give it every entry.
func TestCutCommitIsNotTakenForRoot(t *testing.T) {
	bombLowerLogCaps(t, 1<<20, 64<<10)
	ctx := context.Background()
	e := NewEngine(t.TempDir())
	if err := e.InitWithReadme(ctx, 1, "main", "cut", "", "Alice", "alice@example.com"); err != nil {
		t.Fatalf("InitWithReadme: %v", err)
	}
	addA := commitFilesToRepo(t, e, 1, "main", map[string][]byte{"a.txt": []byte("a\n")}, "add a")

	// The newest commit adds b.txt and has a subject over the log cap.
	dir := e.RepoPath(1)
	blob := bombGit(t, dir, "b\n", "hash-object", "-w", "--stdin")
	tree := bombGit(t, dir, bombGit(t, dir, "", "ls-tree", "main")+"\n100644 blob "+blob+"\tb.txt\n", "mktree")
	bomb := bombGit(t, dir, strings.Repeat("S", 2<<20)+"\n", "commit-tree", tree, "-p", addA)
	bombGit(t, dir, "", "update-ref", "refs/heads/main", bomb)

	entries, err := e.ListTree(ctx, 1, "main", "")
	if err != nil || len(entries) != 3 {
		t.Fatalf("ListTree = %+v, %v", entries, err)
	}
	for _, entry := range entries {
		if entry.LastCommit == nil {
			t.Fatalf("%s has no last commit", entry.Name)
		}
		gotBomb := entry.LastCommit.SHA == bomb
		if gotBomb != (entry.Name == "b.txt") {
			t.Errorf("%s last commit = %s, bomb is %s", entry.Name, entry.LastCommit.SHA, bomb)
		}
	}
}

// With the production caps, a message bigger than the whole log cap is
// read only up to the cap, and the commit is still listed.
func TestHugeCommitMessageWithProductionCaps(t *testing.T) {
	e, bomb := bombMessageRepo(t, 16, int(maxLogOutput)+(16<<20))
	bombMeasure(t, "ListCommits", func(ctx context.Context) {
		commits, hasMore, err := e.ListCommits(ctx, 1, "main", "", 1, 30)
		if err != nil || !hasMore || len(commits) != 1 || commits[0].SHA != bomb {
			t.Fatalf("ListCommits = %d commits, hasMore %v, err %v", len(commits), hasMore, err)
		}
		if len(commits[0].Body) != maxLogField {
			t.Fatalf("body is %d bytes, want %d", len(commits[0].Body), maxLogField)
		}
	})
}

// A directory whose listing is over the cap fails with ErrOutputTooLarge
// instead of being buffered, and a smaller directory still lists.
func TestHugeDirectoryListingIsCapped(t *testing.T) {
	old := maxTreeListOutput
	maxTreeListOutput = 4 << 10
	t.Cleanup(func() { maxTreeListOutput = old })

	e := NewEngine(t.TempDir())
	if err := e.InitBare(context.Background(), 1, "main"); err != nil {
		t.Fatalf("InitBare: %v", err)
	}
	dir := e.RepoPath(1)
	blob := bombGit(t, dir, "x\n", "hash-object", "-w", "--stdin")
	var big, small strings.Builder
	for i := 0; i < 200; i++ {
		fmt.Fprintf(&big, "100644 blob %s\tfile%03d.txt\n", blob, i)
	}
	for i := 0; i < 3; i++ {
		fmt.Fprintf(&small, "100644 blob %s\tf%d.txt\n", blob, i)
	}
	bigTree := bombGit(t, dir, big.String(), "mktree")
	smallTree := bombGit(t, dir, small.String(), "mktree")
	root := bombGit(t, dir, fmt.Sprintf("040000 tree %s\tbig\n040000 tree %s\tsmall\n", bigTree, smallTree), "mktree")
	commit := bombGit(t, dir, "dirs\n", "commit-tree", root)
	bombGit(t, dir, "", "update-ref", "refs/heads/main", commit)

	ctx := context.Background()
	if _, err := e.ListTree(ctx, 1, "main", "big"); !errors.Is(err, ErrOutputTooLarge) {
		t.Fatalf("ListTree(big) err = %v, want ErrOutputTooLarge", err)
	}
	if entries, err := e.ListTree(ctx, 1, "main", "small"); err != nil || len(entries) != 3 {
		t.Fatalf("ListTree(small) = %d entries, %v", len(entries), err)
	}
}

// runGitLimited stops at its cap, and still returns stdout when git exits
// with an error.
func TestRunGitLimitedCapsAndKeepsStdoutOnError(t *testing.T) {
	ctx := context.Background()
	e, _ := bombMessageRepo(t, 16, 2<<20)
	dirArg := "--git-dir=" + e.RepoPath(1)
	if _, err := runGitLimited(ctx, "", nil, nil, 1<<20, dirArg, "log", "--format=%B", "main"); !errors.Is(err, ErrOutputTooLarge) {
		t.Fatalf("runGitLimited over the cap: err = %v, want ErrOutputTooLarge", err)
	}
	out, err := runGitLimited(ctx, "", nil, nil, 1<<20, dirArg, "rev-parse", "main", "no-such-ref")
	var gerr *gitError
	if !errors.As(err, &gerr) || gerr.exitCode == 0 || !bytes.Contains(out, []byte(mustResolve(t, e, "main"))) {
		t.Fatalf("runGitLimited failing command: out %q err %v", out, err)
	}
}
