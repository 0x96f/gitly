package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// rbAuthor is the author of a commit made by rbCommit.
type rbAuthor struct {
	name, email, date string
}

var rbAlice = rbAuthor{"Alice", "alice@example.com", "1600000000 +0200"}

// rbSetup makes repo 1 with a README on main and returns the engine and the
// main SHA.
func rbSetup(t *testing.T) (*Engine, string) {
	t.Helper()
	e := NewEngine(t.TempDir())
	if err := e.InitWithReadme(context.Background(), 1, "main", "demo", "", "Alice", "alice@example.com"); err != nil {
		t.Fatalf("InitWithReadme: %v", err)
	}
	return e, rbResolve(t, e, "refs/heads/main")
}

// rbGit runs git against repo 1 and fails the test on error.
func rbGit(t *testing.T, e *Engine, stdin string, env []string, args ...string) string {
	t.Helper()
	out, err := runGit(context.Background(), "", strings.NewReader(stdin), env, append([]string{"--git-dir=" + e.RepoPath(1)}, args...)...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

func rbResolve(t *testing.T, e *Engine, ref string) string {
	t.Helper()
	return rbGit(t, e, "", nil, "rev-parse", "--verify", ref)
}

// rbCommit writes a commit on top of parent ("" for a root commit) without a
// checkout. A nil file content deletes the path. extraParents makes a merge
// commit.
func rbCommit(t *testing.T, e *Engine, parent string, files map[string][]byte, a rbAuthor, msg string, extraParents ...string) string {
	t.Helper()
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(t.TempDir(), "index")}
	if parent == "" {
		rbGit(t, e, "", env, "read-tree", "--empty")
	} else {
		rbGit(t, e, "", env, "read-tree", parent)
	}
	var info strings.Builder
	for path, content := range files {
		if content == nil {
			fmt.Fprintf(&info, "0 %s\t%s\n", strings.Repeat("0", 40), path)
			continue
		}
		blob := rbGit(t, e, string(content), nil, "hash-object", "-w", "--stdin")
		fmt.Fprintf(&info, "100644 %s\t%s\n", blob, path)
	}
	rbGit(t, e, info.String(), env, "update-index", "--index-info")
	tree := rbGit(t, e, "", env, "write-tree")
	return rbCommitTree(t, e, tree, a, msg, append([]string{parent}, extraParents...)...)
}

// rbCommitTree writes a commit of tree with the given parents ("" entries
// are skipped).
func rbCommitTree(t *testing.T, e *Engine, tree string, a rbAuthor, msg string, parents ...string) string {
	t.Helper()
	env := []string{
		"GIT_AUTHOR_NAME=" + a.name, "GIT_AUTHOR_EMAIL=" + a.email, "GIT_AUTHOR_DATE=" + a.date,
		"GIT_COMMITTER_NAME=Pusher", "GIT_COMMITTER_EMAIL=pusher@example.com", "GIT_COMMITTER_DATE=1600000500 +0000",
	}
	args := []string{"commit-tree", tree}
	for _, p := range parents {
		if p != "" {
			args = append(args, "-p", p)
		}
	}
	return rbGit(t, e, msg, env, append(args, "-F", "-")...)
}

func rbBranch(t *testing.T, e *Engine, branch, sha string) {
	t.Helper()
	rbGit(t, e, "", nil, "update-ref", "refs/heads/"+branch, sha)
}

// rbRebase runs a rebase merge of feat into main as the user Merger.
func rbRebase(t *testing.T, e *Engine) (string, error) {
	t.Helper()
	newSHA, _, err := e.PrepareMerge(context.Background(), 1, "main", "feat", "rebase", "ignored title", "", "Merger", "merger@example.com", 1, "feat")
	return newSHA, err
}

// rbInfo is what the tests check on a commit.
type rbInfo struct {
	parents                             []string
	authorName, authorEmail, authorDate string
	committerName, committerEmail       string
	subject, message                    string
}

func rbRead(t *testing.T, e *Engine, sha string) rbInfo {
	t.Helper()
	meta := strings.Split(rbGit(t, e, "", nil, "log", "-1", "--date=raw", "--format=%P%x00%an%x00%ae%x00%ad%x00%cn%x00%ce%x00%s", sha), "\x00")
	raw, err := runGit(context.Background(), "", nil, nil, "--git-dir="+e.RepoPath(1), "cat-file", "commit", sha)
	if err != nil {
		t.Fatalf("cat-file %s: %v", sha, err)
	}
	_, msg, _ := strings.Cut(string(raw), "\n\n")
	return rbInfo{
		parents:    strings.Fields(meta[0]),
		authorName: meta[1], authorEmail: meta[2], authorDate: meta[3],
		committerName: meta[4], committerEmail: meta[5],
		subject: meta[6], message: msg,
	}
}

// rbChain walks first parents from tip down to stop and returns the commits
// oldest first. It fails if stop is not reached within 50 steps.
func rbChain(t *testing.T, e *Engine, tip, stop string) []string {
	t.Helper()
	var chain []string
	for sha := tip; sha != stop; {
		if len(chain) > 50 {
			t.Fatalf("%s is not an ancestor of %s", stop, tip)
		}
		chain = append([]string{sha}, chain...)
		info := rbRead(t, e, sha)
		if len(info.parents) != 1 {
			t.Fatalf("commit %s has %d parents, want 1", sha, len(info.parents))
		}
		sha = info.parents[0]
	}
	return chain
}

// rbFiles lists the paths in the tree of sha.
func rbFiles(t *testing.T, e *Engine, sha string) []string {
	t.Helper()
	files := strings.Fields(rbGit(t, e, "", nil, "ls-tree", "-r", "--name-only", sha))
	sort.Strings(files)
	return files
}

// A pushed commit whose tree names one blob thousands of times expands to
// a huge checkout. A rebase merge of it must not write anything to the temp
// dir, where the old rebase made a git worktree.
func TestRebaseMergeHostileTreeWritesNoFiles(t *testing.T) {
	e, base := rbSetup(t)

	blob := rbGit(t, e, strings.Repeat("x", 4096), nil, "hash-object", "-w", "--stdin")
	var entries strings.Builder
	entries.WriteString(rbGit(t, e, "", nil, "ls-tree", base) + "\n")
	for i := 0; i < 10000; i++ {
		fmt.Fprintf(&entries, "100644 blob %s\tbomb%05d.txt\n", blob, i)
	}
	tree := rbGit(t, e, entries.String(), nil, "mktree")
	rbBranch(t, e, "feat", rbCommitTree(t, e, tree, rbAlice, "Add bomb\n", base))
	mainSHA := rbCommit(t, e, base, map[string][]byte{"other.txt": []byte("main\n")}, rbAlice, "Advance main\n")
	rbBranch(t, e, "main", mainSHA)

	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)

	// Poll the temp dir while the rebase runs, because the old code removed
	// its worktree before returning.
	var (
		mu   sync.Mutex
		seen = map[string]bool{}
		stop = make(chan struct{})
		done = make(chan struct{})
	)
	go func() {
		defer close(done)
		for {
			if ents, err := os.ReadDir(tmp); err == nil {
				mu.Lock()
				for _, ent := range ents {
					seen[ent.Name()] = true
				}
				mu.Unlock()
			}
			select {
			case <-stop:
				return
			case <-time.After(200 * time.Microsecond):
			}
		}
	}()
	newSHA, err := rbRebase(t, e)
	close(stop)
	<-done
	if err != nil {
		t.Fatalf("rebase: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seen) > 0 {
		names := make([]string, 0, len(seen))
		for n := range seen {
			names = append(names, n)
		}
		t.Fatalf("rebase wrote to the temp dir: %v", names)
	}
	if ents, _ := os.ReadDir(tmp); len(ents) != 0 {
		t.Fatalf("temp dir not empty after rebase: %d entries", len(ents))
	}
	if matches, _ := filepath.Glob(filepath.Join(tmp, "gitly-rebase-*")); len(matches) != 0 {
		t.Fatalf("gitly-rebase dirs left: %v", matches)
	}
	if _, err := os.Stat(filepath.Join(e.RepoPath(1), "worktrees")); !os.IsNotExist(err) {
		t.Fatalf("repo has a worktrees dir: %v", err)
	}

	chain := rbChain(t, e, newSHA, mainSHA)
	if len(chain) != 1 {
		t.Fatalf("rebased %d commits, want 1", len(chain))
	}
	if n := len(rbFiles(t, e, newSHA)); n != 10002 {
		t.Fatalf("rebased tree has %d files, want 10002", n)
	}
}

func TestRebaseMergePreservesAuthorAndMessage(t *testing.T) {
	e, base := rbSetup(t)
	bob := rbAuthor{"Bob Builder", "bob@example.com", "1600000000 +0200"}
	carol := rbAuthor{"Carol", "carol@example.com", "1600001000 -0500"}
	msg1 := "Add a\n\nA body line.\n\n  indented line kept\n\nSigned-off-by: Bob <bob@example.com>\n"
	msg2 := "Add b\n"
	c1 := rbCommit(t, e, base, map[string][]byte{"a.txt": []byte("a\n")}, bob, msg1)
	c2 := rbCommit(t, e, c1, map[string][]byte{"dir/b.txt": []byte("b\n")}, carol, msg2)
	rbBranch(t, e, "feat", c2)
	mainSHA := rbCommit(t, e, base, map[string][]byte{"other.txt": []byte("main\n")}, rbAlice, "Advance main\n")
	rbBranch(t, e, "main", mainSHA)

	newSHA, err := rbRebase(t, e)
	if err != nil {
		t.Fatalf("rebase: %v", err)
	}
	chain := rbChain(t, e, newSHA, mainSHA)
	if len(chain) != 2 {
		t.Fatalf("rebased %d commits, want 2", len(chain))
	}
	for i, want := range []struct {
		a   rbAuthor
		msg string
	}{{bob, msg1}, {carol, msg2}} {
		got := rbRead(t, e, chain[i])
		if got.authorName != want.a.name || got.authorEmail != want.a.email || got.authorDate != want.a.date {
			t.Errorf("commit %d author = %q <%q> %q, want %+v", i, got.authorName, got.authorEmail, got.authorDate, want.a)
		}
		if got.committerName != "Merger" || got.committerEmail != "merger@example.com" {
			t.Errorf("commit %d committer = %q <%q>, want Merger", i, got.committerName, got.committerEmail)
		}
		if got.message != want.msg {
			t.Errorf("commit %d message = %q, want %q", i, got.message, want.msg)
		}
	}
	files := strings.Join(rbFiles(t, e, newSHA), " ")
	for _, f := range []string{"a.txt", "dir/b.txt", "other.txt"} {
		if !strings.Contains(files, f) {
			t.Errorf("rebased tree %q lacks %s", files, f)
		}
	}
	if cur := rbResolve(t, e, "refs/heads/main"); cur != mainSHA {
		t.Fatalf("PrepareMerge moved main to %s", cur)
	}
}

func TestRebaseMergeFastForwardsWhenBaseIsAncestor(t *testing.T) {
	e, base := rbSetup(t)
	head := rbCommit(t, e, base, map[string][]byte{"a.txt": []byte("a\n")}, rbAlice, "Add a\n")
	rbBranch(t, e, "feat", head)
	newSHA, err := rbRebase(t, e)
	if err != nil || newSHA != head {
		t.Fatalf("rebase = %q, %v; want head %q", newSHA, err, head)
	}
}

func TestRebaseMergeConflict(t *testing.T) {
	e, base := rbSetup(t)
	c1 := rbCommit(t, e, base, map[string][]byte{"a.txt": []byte("a\n")}, rbAlice, "Add a\n")
	rbBranch(t, e, "feat", rbCommit(t, e, c1, map[string][]byte{"shared.txt": []byte("feat\n")}, rbAlice, "Feat edit\n"))
	mainSHA := rbCommit(t, e, base, map[string][]byte{"shared.txt": []byte("main\n")}, rbAlice, "Main edit\n")
	rbBranch(t, e, "main", mainSHA)

	if _, err := rbRebase(t, e); !errors.Is(err, ErrConflict) {
		t.Fatalf("rebase err = %v, want ErrConflict", err)
	}
	if cur := rbResolve(t, e, "refs/heads/main"); cur != mainSHA {
		t.Fatalf("main moved to %s", cur)
	}
}

func TestRebaseMergeDropsCommitsThatBecomeEmpty(t *testing.T) {
	e, base := rbSetup(t)
	// c1 makes the same change main already has, so it becomes empty.
	c1 := rbCommit(t, e, base, map[string][]byte{"same.txt": []byte("same\n")}, rbAlice, "Same change\n")
	// c2 changes nothing to begin with. git rebase keeps such a commit.
	c2 := rbCommitTree(t, e, rbGit(t, e, "", nil, "rev-parse", c1+"^{tree}"), rbAlice, "Started empty\n", c1)
	c3 := rbCommit(t, e, c2, map[string][]byte{"new.txt": []byte("new\n")}, rbAlice, "Add new\n")
	rbBranch(t, e, "feat", c3)
	mainSHA := rbCommit(t, e, base, map[string][]byte{"same.txt": []byte("same\n"), "other.txt": []byte("o\n")}, rbAlice, "Main\n")
	rbBranch(t, e, "main", mainSHA)

	newSHA, err := rbRebase(t, e)
	if err != nil {
		t.Fatalf("rebase: %v", err)
	}
	var subjects []string
	for _, sha := range rbChain(t, e, newSHA, mainSHA) {
		subjects = append(subjects, rbRead(t, e, sha).subject)
	}
	if got := strings.Join(subjects, ","); got != "Started empty,Add new" {
		t.Fatalf("rebased subjects = %q, want \"Started empty,Add new\"", got)
	}

	// When every commit becomes empty, the result is the base itself.
	rbBranch(t, e, "feat", c1)
	newSHA, err = rbRebase(t, e)
	if err != nil || newSHA != mainSHA {
		t.Fatalf("all-empty rebase = %q, %v; want base %q", newSHA, err, mainSHA)
	}
}

func TestRebaseMergeLinearizesMergeCommits(t *testing.T) {
	e, base := rbSetup(t)
	c1 := rbCommit(t, e, base, map[string][]byte{"a.txt": []byte("a\n")}, rbAlice, "Add a\n")
	s1 := rbCommit(t, e, base, map[string][]byte{"s.txt": []byte("s\n")}, rbAlice, "Add s\n")
	m := rbCommit(t, e, c1, map[string][]byte{"s.txt": []byte("s\n")}, rbAlice, "Merge side\n", s1)
	c2 := rbCommit(t, e, m, map[string][]byte{"b.txt": []byte("b\n")}, rbAlice, "Add b\n")
	rbBranch(t, e, "feat", c2)
	mainSHA := rbCommit(t, e, base, map[string][]byte{"other.txt": []byte("o\n")}, rbAlice, "Main\n")
	rbBranch(t, e, "main", mainSHA)

	newSHA, err := rbRebase(t, e)
	if err != nil {
		t.Fatalf("rebase: %v", err)
	}
	chain := rbChain(t, e, newSHA, mainSHA) // fails on a commit with 2 parents
	var subjects []string
	for _, sha := range chain {
		subjects = append(subjects, rbRead(t, e, sha).subject)
	}
	sort.Strings(subjects)
	if got := strings.Join(subjects, ","); got != "Add a,Add b,Add s" {
		t.Fatalf("rebased subjects = %q, want the 3 non-merge commits", got)
	}
	if rbRead(t, e, newSHA).subject != "Add b" {
		t.Fatalf("top commit is not the last commit")
	}
	files := strings.Join(rbFiles(t, e, newSHA), " ")
	for _, f := range []string{"a.txt", "b.txt", "s.txt", "other.txt"} {
		if !strings.Contains(files, f) {
			t.Errorf("rebased tree %q lacks %s", files, f)
		}
	}
}

func TestRebaseMergeUnrelatedHistories(t *testing.T) {
	e, mainSHA := rbSetup(t)
	r1 := rbCommit(t, e, "", map[string][]byte{"u.txt": []byte("u\n")}, rbAlice, "Root\n")
	r2 := rbCommit(t, e, r1, map[string][]byte{"v.txt": []byte("v\n")}, rbAlice, "Second\n")
	rbBranch(t, e, "feat", r2)

	newSHA, err := rbRebase(t, e)
	if err != nil {
		t.Fatalf("rebase: %v", err)
	}
	if n := len(rbChain(t, e, newSHA, mainSHA)); n != 2 {
		t.Fatalf("rebased %d commits, want 2", n)
	}
	got := rbFiles(t, e, newSHA)
	want := append(rbFiles(t, e, mainSHA), "u.txt", "v.txt")
	sort.Strings(want)
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("rebased files = %v, want %v", got, want)
	}
}

func TestRebaseMergeCommitCap(t *testing.T) {
	e, base := rbSetup(t)
	// fast-import writes the long branch in one process.
	var stream strings.Builder
	for i := 0; i <= maxRebaseCommits; i++ {
		msg := fmt.Sprintf("Commit %d\n", i)
		content := fmt.Sprintf("%d\n", i)
		fmt.Fprintf(&stream, "commit refs/heads/feat\ncommitter A <a@example.com> 1600000000 +0000\ndata %d\n%s", len(msg), msg)
		if i == 0 {
			fmt.Fprintf(&stream, "from %s\n", base)
		}
		fmt.Fprintf(&stream, "M 100644 inline count.txt\ndata %d\n%s\n", len(content), content)
	}
	rbGit(t, e, stream.String(), nil, "fast-import", "--quiet")
	mainSHA := rbCommit(t, e, base, map[string][]byte{"other.txt": []byte("o\n")}, rbAlice, "Main\n")
	rbBranch(t, e, "main", mainSHA)

	_, err := rbRebase(t, e)
	if !errors.Is(err, ErrTooManyRebaseCommits) || !errors.Is(err, ErrInvalidArg) {
		t.Fatalf("rebase err = %v, want ErrTooManyRebaseCommits wrapping ErrInvalidArg", err)
	}
	// Squash is not capped.
	if _, _, err := e.PrepareMerge(context.Background(), 1, "main", "feat", "squash", "Squash", "", "Merger", "merger@example.com", 1, "feat"); err != nil {
		t.Fatalf("squash: %v", err)
	}
}
