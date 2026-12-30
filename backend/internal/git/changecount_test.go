package git

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// ccDeadline bounds every call that could reach git with a tree bomb. It is
// short, so that git cannot use much memory when a check is missing.
const ccDeadline = 8 * time.Second

// ccMeasure is bombMeasure with the shorter ccDeadline.
func ccMeasure(t *testing.T, name string, fn func(ctx context.Context)) {
	t.Helper()
	bombMeasure(t, name, func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, ccDeadline)
		defer cancel()
		fn(ctx)
	})
}

// ccLowerLimit sets a limit variable for one test.
func ccLowerLimit[T any](t *testing.T, limit *T, value T) {
	t.Helper()
	old := *limit
	*limit = value
	t.Cleanup(func() { *limit = old })
}

// ccTree writes a tree from path to "<mode> <content>". The content of a
// submodule (mode 160000) is ignored.
func ccTree(t *testing.T, e *Engine, files map[string]string) string {
	t.Helper()
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(t.TempDir(), "index")}
	rbGit(t, e, "", env, "read-tree", "--empty")
	var info strings.Builder
	blobs := map[string]string{}
	for path, spec := range files {
		mode, content, _ := strings.Cut(spec, " ")
		id := strings.Repeat("1", 40)
		if mode != "160000" {
			if blobs[content] == "" {
				blobs[content] = ccBlob(t, e, content)
			}
			id = blobs[content]
		}
		fmt.Fprintf(&info, "%s %s\t%s\n", mode, id, path)
	}
	rbGit(t, e, info.String(), env, "update-index", "--index-info")
	return rbGit(t, e, "", env, "write-tree")
}

// ccRawTree writes a tree object without any checks. Each entry is
// "<mode> <object ID> <name>".
func ccRawTree(t *testing.T, e *Engine, entries ...string) string {
	t.Helper()
	var b strings.Builder
	for _, entry := range entries {
		f := strings.SplitN(entry, " ", 3)
		id, err := hex.DecodeString(f[1])
		if err != nil {
			t.Fatal(err)
		}
		b.WriteString(f[0] + " " + f[2] + "\x00" + string(id))
	}
	return rbGit(t, e, b.String(), nil, "hash-object", "-t", "tree", "-w", "--stdin", "--literally")
}

func ccCommit(t *testing.T, e *Engine, tree, msg string, parents ...string) string {
	t.Helper()
	return rbCommitTree(t, e, tree, rbAlice, msg+"\n", parents...)
}

func ccBlob(t *testing.T, e *Engine, content string) string {
	t.Helper()
	return rbGit(t, e, content, nil, "hash-object", "-w", "--stdin")
}

func ccCount(t *testing.T, e *Engine, oldTree, newTree string, limit int) (int, bool) {
	t.Helper()
	n, tooMany, err := e.countChangedFiles(context.Background(), e.RepoPath(1), oldTree, newTree, limit)
	if err != nil {
		t.Fatalf("countChangedFiles: %v", err)
	}
	return n, tooMany
}

// ccPrepare runs PrepareMerge of feat into main.
func ccPrepare(ctx context.Context, e *Engine, strategy string) (string, error) {
	newSHA, _, err := e.PrepareMerge(ctx, 1, "main", "feat", strategy, "Merge", "", "Merger", "merger@example.com", 1, "feat")
	return newSHA, err
}

// ccBombBranches puts a 10^10-file bomb on feat and one new file on main,
// both on top of the README commit.
func ccBombBranches(t *testing.T) (e *Engine, mainSHA, featSHA string) {
	t.Helper()
	e, base := rbSetup(t)
	readme := rbGit(t, e, "", nil, "ls-tree", base)
	featSHA = ccCommit(t, e, bombTree(t, e.RepoPath(1), 10, 9, readme), "bomb", base)
	mainSHA = rbCommit(t, e, base, map[string][]byte{"other.txt": []byte("main\n")}, rbAlice, "Advance main\n")
	rbBranch(t, e, "feat", featSHA)
	rbBranch(t, e, "main", mainSHA)
	return e, mainSHA, featSHA
}

func TestTreeBombDiffIsTruncated(t *testing.T) {
	e, mainSHA, featSHA := ccBombBranches(t)
	ccMeasure(t, "GetCommitDiff", func(ctx context.Context) {
		d, err := e.GetCommitDiff(ctx, 1, featSHA)
		if err != nil {
			t.Fatalf("GetCommitDiff: %v", err)
		}
		if !d.FilesTruncated || !d.PatchTruncated || d.Files == nil || len(d.Files) != 0 || d.Patch != "" || d.Commit.SHA != featSHA {
			t.Fatalf("GetCommitDiff = %+v", d)
		}
	})
	ccMeasure(t, "Compare", func(ctx context.Context) {
		c, err := e.Compare(ctx, 1, "main", 1, "feat")
		if err != nil {
			t.Fatalf("Compare: %v", err)
		}
		if !c.FilesTruncated || !c.PatchTruncated || c.Files == nil || len(c.Files) != 0 || c.Patch != "" || c.Mergeable {
			t.Fatalf("Compare = %+v", c)
		}
		if len(c.Commits) != 1 || c.Commits[0].SHA != featSHA || c.BaseSHA != mainSHA || c.HeadSHA != featSHA {
			t.Fatalf("Compare commits = %+v", c.Commits)
		}
	})

	// A bomb in a root commit is counted against the empty tree.
	e2, root, top := bombRepo(t)
	ccMeasure(t, "GetCommitDiff(root)", func(ctx context.Context) {
		if d, err := e2.GetCommitDiff(ctx, 1, root); err != nil || !d.FilesTruncated {
			t.Fatalf("GetCommitDiff(root) = %+v, %v", d, err)
		}
	})
	// A small change next to an unchanged bomb is shown.
	ccMeasure(t, "GetCommitDiff(top)", func(ctx context.Context) {
		if d, err := e2.GetCommitDiff(ctx, 1, top); err != nil || d.FilesTruncated || len(d.Files) != 1 {
			t.Fatalf("GetCommitDiff(top) = %+v, %v", d, err)
		}
	})
}

// A merge commit is diffed against its first parent only. The other parent
// may hold a bomb that the merge dropped, and git must not list it.
func TestMergeCommitDiffIgnoresOtherParents(t *testing.T) {
	e, mainSHA, featSHA := ccBombBranches(t)
	merge := rbCommit(t, e, mainSHA, map[string][]byte{"new": []byte("n\n")}, rbAlice, "drop the bomb\n", featSHA)
	ccMeasure(t, "GetCommitDiff", func(ctx context.Context) {
		d, err := e.GetCommitDiff(ctx, 1, merge)
		if err != nil || d.FilesTruncated || len(d.Files) != 1 || d.Files[0].Path != "new" {
			t.Fatalf("GetCommitDiff = %+v, %v; want only new", d, err)
		}
	})
}

func TestTreeBombMergeIsRefused(t *testing.T) {
	e, mainSHA, _ := ccBombBranches(t)
	ccMeasure(t, "CheckMergeable", func(ctx context.Context) {
		if ok, _, err := e.CheckMergeable(ctx, 1, "main", "feat"); ok || !errors.Is(err, ErrMergeTooLarge) || !errors.Is(err, ErrOutputTooLarge) {
			t.Errorf("CheckMergeable = %v, %v; want ErrMergeTooLarge", ok, err)
		}
	})
	for _, strategy := range []string{"merge", "squash", "rebase"} {
		ccMeasure(t, "PrepareMerge "+strategy, func(ctx context.Context) {
			if sha, err := ccPrepare(ctx, e, strategy); sha != "" || !errors.Is(err, ErrMergeTooLarge) {
				t.Errorf("PrepareMerge(%s) = %q, %v; want ErrMergeTooLarge", strategy, sha, err)
			}
		})
	}
	if got := rbResolve(t, e, "refs/heads/main"); got != mainSHA {
		t.Fatalf("main moved to %s", got)
	}
}

// ccCheckAgainstGit compares the count with git diff-tree, and checks that a
// limit of exactly that count passes and one less does not.
func ccCheckAgainstGit(t *testing.T, e *Engine, name, oldTree, newTree string) int {
	t.Helper()
	from := oldTree
	if from == "" {
		from = rbGit(t, e, "", nil, "hash-object", "-t", "tree", "-w", "--stdin")
	}
	want := strings.Count(rbGit(t, e, "", nil, "diff-tree", "-r", "--name-only", "--no-renames", "-z", from, newTree), "\x00")
	got, tooMany := ccCount(t, e, oldTree, newTree, want)
	if got != want || tooMany {
		t.Errorf("%s: count = %d, tooMany %v; git lists %d files", name, got, tooMany, want)
	}
	if want > 0 {
		if _, tooMany := ccCount(t, e, oldTree, newTree, want-1); !tooMany {
			t.Errorf("%s: %d files pass a limit of %d", name, want, want-1)
		}
	}
	return want
}

func TestCountChangedFilesMatchesGit(t *testing.T) {
	e, _ := rbSetup(t)
	base := map[string]string{
		"a":         "100644 a",
		"a.b":       "100644 ab",
		"dir/x":     "100644 x",
		"dir/y":     "100644 y",
		"dir/sub/z": "100644 z",
		"keep/k":    "100644 k",
		"sub":       "160000",
	}
	baseTree := ccTree(t, e, base)
	for _, tc := range []struct {
		name string
		edit map[string]string // "" deletes the path
		want int
	}{
		{"nothing", nil, 0},
		{"add", map[string]string{"new": "100644 n"}, 1},
		{"delete", map[string]string{"a": ""}, 1},
		{"modify", map[string]string{"dir/sub/z": "100644 z2"}, 1},
		{"mode change", map[string]string{"dir/x": "100755 x"}, 1},
		{"file to symlink", map[string]string{"a": "120000 a"}, 1},
		{"file to folder", map[string]string{"a": "", "a/1": "100644 1", "a/2": "100644 2"}, 3},
		{"folder to file", map[string]string{"dir/x": "", "dir/y": "", "dir/sub/z": "", "dir": "100644 d"}, 4},
		{"new nested folders", map[string]string{"n/1/2/3": "100644 3", "n/1/b": "100644 b"}, 2},
		{"delete folder", map[string]string{"dir/x": "", "dir/y": "", "dir/sub/z": ""}, 3},
		{"submodule to folder", map[string]string{"sub": "", "sub/f": "100644 f"}, 2},
		{"add submodule", map[string]string{"dir/mod": "160000"}, 1},
	} {
		files := map[string]string{}
		for p, spec := range base {
			files[p] = spec
		}
		for p, spec := range tc.edit {
			if files[p] = spec; spec == "" {
				delete(files, p)
			}
		}
		tree := ccTree(t, e, files)
		if got := ccCheckAgainstGit(t, e, tc.name, baseTree, tree); got != tc.want {
			t.Errorf("%s: git lists %d files, want %d", tc.name, got, tc.want)
		}
		ccCheckAgainstGit(t, e, tc.name+" (reversed)", tree, baseTree)
	}
	ccCheckAgainstGit(t, e, "empty tree", "", baseTree)

	// Random trees with names that sort differently as files and folders.
	rng := rand.New(rand.NewSource(1))
	random := func() string {
		files := map[string]string{}
		var fill func(prefix string, depth int)
		fill = func(prefix string, depth int) {
			for _, name := range []string{"a", "a-", "a.b", "a0", "ab", "b"} {
				switch k := rng.Intn(8); {
				case k < 3:
					files[prefix+name] = []string{"100644", "100755", "120000"}[k] + " " + fmt.Sprint(rng.Intn(2))
				case k < 6 && depth < 3:
					fill(prefix+name+"/", depth+1)
				}
			}
		}
		fill("", 0)
		files["always"] = "100644 1"
		return ccTree(t, e, files)
	}
	prev := random()
	for i := 0; i < 25; i++ {
		next := random()
		ccCheckAgainstGit(t, e, fmt.Sprintf("random %d", i), prev, next)
		prev = next
	}
}

// Old git versions wrote file modes such as 100664. Git reads them as
// 100644, so they are not a change.
func TestCountIgnoresLegacyFileModes(t *testing.T) {
	e, _ := rbSetup(t)
	blob := ccBlob(t, e, "x\n")
	oldTree := ccRawTree(t, e, "100664 "+blob+" f")
	newTree := ccRawTree(t, e, "100644 "+blob+" f")
	if n := ccCheckAgainstGit(t, e, "legacy mode", oldTree, newTree); n != 0 {
		t.Fatalf("git lists %d files", n)
	}
}

// GetCommitDiff must count the same pair of trees that it diffs. For a root
// commit, a normal commit, and a merge commit, the diff is shown when the
// limit is exactly the number of files and truncated when it is one less.
func TestDiffFileLimitIsExact(t *testing.T) {
	ctx := context.Background()
	e, base := rbSetup(t)
	root := rbCommit(t, e, "", map[string][]byte{"1": []byte("1"), "d/2": []byte("2"), "d/3": []byte("3")}, rbAlice, "root\n")
	side := rbCommit(t, e, root, map[string][]byte{"s1": []byte("a"), "s2": []byte("b"), "s3": []byte("c"), "s4": []byte("d")}, rbAlice, "side\n")
	first := rbCommit(t, e, root, map[string][]byte{"f1": []byte("a"), "f2": []byte("b")}, rbAlice, "first\n")
	merge := rbCommit(t, e, first, map[string][]byte{"s1": []byte("a"), "s2": []byte("b"), "s3": []byte("c"), "s4": []byte("d")}, rbAlice, "merge\n", side)
	for _, tc := range []struct {
		name, sha string
		files     int
	}{{"root", root, 3}, {"normal", first, 2}, {"merge", merge, 4}} {
		e.SetMaxDiffFiles(tc.files)
		d, err := e.GetCommitDiff(ctx, 1, tc.sha)
		if err != nil || d.FilesTruncated || len(d.Files) != tc.files || d.Patch == "" {
			t.Fatalf("%s at the limit = %+v, %v", tc.name, d, err)
		}
		e.SetMaxDiffFiles(tc.files - 1)
		d, err = e.GetCommitDiff(ctx, 1, tc.sha)
		if err != nil || !d.FilesTruncated || !d.PatchTruncated || len(d.Files) != 0 {
			t.Errorf("%s over the limit = %+v, %v", tc.name, d, err)
		}
	}

	// Compare counts from the merge base. The base branch moved on by more
	// files than the limit, and that does not matter.
	rbBranch(t, e, "main", rbCommit(t, e, base, map[string][]byte{"m1": []byte("m1"), "m2": []byte("m2"), "m3": []byte("m3"), "m4": []byte("m4")}, rbAlice, "main\n"))
	rbBranch(t, e, "feat", rbCommit(t, e, base, map[string][]byte{"x1": []byte("1"), "x2": []byte("2"), "x3": []byte("3")}, rbAlice, "feat\n"))
	e.SetMaxDiffFiles(3)
	if c, err := e.Compare(ctx, 1, "main", 1, "feat"); err != nil || c.FilesTruncated || len(c.Files) != 3 || !strings.Contains(c.Patch, "x1") || !c.Mergeable {
		t.Errorf("Compare at the limit = %+v, %v", c, err)
	}

	// Over the diff limit but under the merge limit, the commits are listed
	// and every strategy still merges.
	e.SetMaxDiffFiles(2)
	c, err := e.Compare(ctx, 1, "main", 1, "feat")
	if err != nil || !c.FilesTruncated || len(c.Files) != 0 || c.Patch != "" || !c.Mergeable || len(c.Commits) != 1 {
		t.Errorf("Compare over the limit = %+v, %v", c, err)
	}
	for _, strategy := range []string{"merge", "squash", "rebase"} {
		sha, err := ccPrepare(ctx, e, strategy)
		if err != nil {
			t.Fatalf("PrepareMerge(%s): %v", strategy, err)
		}
		if got := len(rbFiles(t, e, sha)); got != 8 {
			t.Errorf("PrepareMerge(%s) has %d files, want 8", strategy, got)
		}
	}

	// Unrelated histories have no merge base, so base is compared with head.
	rbBranch(t, e, "other", root)
	e.SetMaxDiffFiles(8)
	if c, err := e.Compare(ctx, 1, "main", 1, "other"); err != nil || c.FilesTruncated || len(c.Files) != 8 || c.Mergeable {
		t.Errorf("Compare(unrelated) = %+v, %v", c, err)
	}
	e.SetMaxDiffFiles(7)
	if c, err := e.Compare(ctx, 1, "main", 1, "other"); err != nil || !c.FilesTruncated {
		t.Errorf("Compare(unrelated, over the limit) = %+v, %v", c, err)
	}
}

// A commit record that was cut by the log cap has no parents. Its diff must
// still be counted against its real parent.
func TestDiffCountOfCutCommitUsesItsParent(t *testing.T) {
	bombLowerLogCaps(t, 1<<20, 64<<10)
	e, base := rbSetup(t)
	parent := rbCommit(t, e, base, map[string][]byte{"1": []byte("1"), "2": []byte("2"), "3": []byte("3")}, rbAlice, "three\n")
	head := rbCommit(t, e, parent, map[string][]byte{"4": []byte("4")}, rbAlice, strings.Repeat("S", 2<<20)+"\n")
	e.SetMaxDiffFiles(1)
	d, err := e.GetCommitDiff(context.Background(), 1, head)
	if err != nil || d.FilesTruncated || len(d.Files) != 1 || d.Files[0].Path != "4" {
		t.Fatalf("GetCommitDiff = %+v, %v", d, err)
	}

	// Compare reads the log with the same caps.
	c, err := e.Compare(context.Background(), 1, parent, 1, head)
	if err != nil || len(c.Commits) != 1 || c.Commits[0].SHA != head || len(c.Files) != 1 || !c.Mergeable {
		t.Fatalf("Compare = %+v, %v", c, err)
	}
}

// Each side of a merge may change exactly maxMergeFiles files.
func TestMergeFileLimitIsExact(t *testing.T) {
	ctx := context.Background()
	three := map[string][]byte{"x1": []byte("1"), "x2": []byte("2"), "x3": []byte("3")}
	one := map[string][]byte{"m1": []byte("1")}
	for _, tc := range []struct {
		name       string
		main, feat map[string][]byte
	}{{"head side", one, three}, {"base side", three, one}} {
		e, base := rbSetup(t)
		rbBranch(t, e, "main", rbCommit(t, e, base, tc.main, rbAlice, "main\n"))
		rbBranch(t, e, "feat", rbCommit(t, e, base, tc.feat, rbAlice, "feat\n"))
		for limit, want := range map[int]error{3: nil, 2: ErrMergeTooLarge} {
			ccLowerLimit(t, &maxMergeFiles, limit)
			if ok, _, err := e.CheckMergeable(ctx, 1, "main", "feat"); !errors.Is(err, want) || ok != (want == nil) {
				t.Errorf("%s, limit %d: CheckMergeable = %v, %v", tc.name, limit, ok, err)
			}
			for _, strategy := range []string{"merge", "squash", "rebase"} {
				if _, err := ccPrepare(ctx, e, strategy); !errors.Is(err, want) {
					t.Errorf("%s, limit %d: PrepareMerge(%s) err = %v, want %v", tc.name, limit, strategy, err, want)
				}
			}
		}
	}
}

// A rebase that fast-forwards runs no merge, so it has no limit.
func TestFastForwardRebaseHasNoFileLimit(t *testing.T) {
	ccLowerLimit(t, &maxMergeFiles, 1)
	e, base := rbSetup(t)
	head := rbCommit(t, e, base, map[string][]byte{"1": []byte("1"), "2": []byte("2")}, rbAlice, "two\n")
	rbBranch(t, e, "feat", head)
	if sha, err := ccPrepare(context.Background(), e, "rebase"); err != nil || sha != head {
		t.Fatalf("PrepareMerge(rebase) = %q, %v", sha, err)
	}
}

func TestMalformedTreesCountAsTooMany(t *testing.T) {
	ctx := context.Background()
	e, base := rbSetup(t)
	x, y := ccBlob(t, e, "x\n"), ccBlob(t, e, "y\n")
	sub := ccTree(t, e, map[string]string{"f": "100644 f"})
	good := ccTree(t, e, map[string]string{"a": "100644 a"})
	mainSHA := rbCommit(t, e, base, map[string][]byte{"m": []byte("m\n")}, rbAlice, "main\n")
	for name, entries := range map[string][]string{
		"same name twice":                    {"100644 " + x + " a", "100644 " + y + " a"},
		"file and folder with the same name": {"100644 " + x + " a", "100644 " + x + " a.b", "40000 " + sub + " a"},
		"unsorted":                           {"100644 " + x + " b", "100644 " + x + " a"},
		"folder sorted as a file":            {"40000 " + sub + " a", "100644 " + x + " a.b"},
		"empty name":                         {"100644 " + x + " "},
		"slash in name":                      {"100644 " + x + " a/b"},
		"bad mode":                           {"10x644 " + x + " a"},
		"huge mode":                          {"7777777777 " + x + " a"},
	} {
		tree := ccRawTree(t, e, entries...)
		nested := ccRawTree(t, e, "40000 "+tree+" d")
		for _, pair := range [][2]string{{"", tree}, {good, tree}, {tree, good}, {good, nested}} {
			if _, tooMany := ccCount(t, e, pair[0], pair[1], 1000); !tooMany {
				t.Errorf("%s: count of %v is not over the limit", name, pair)
			}
		}
		head := ccCommit(t, e, tree, name, base)
		if d, err := e.GetCommitDiff(ctx, 1, head); err != nil || !d.FilesTruncated {
			t.Errorf("%s: GetCommitDiff = %+v, %v; want truncated files", name, d, err)
		}
		if _, _, err := e.CheckMergeable(ctx, 1, mainSHA, head); !errors.Is(err, ErrMergeTooLarge) {
			t.Errorf("%s: CheckMergeable err = %v, want ErrMergeTooLarge", name, err)
		}
	}
}

// Nested empty folders have no files, so the limit on folders stops them.
func TestEmptyFolderBombIsTooMany(t *testing.T) {
	e, base := rbSetup(t)
	tree := rbGit(t, e, "", nil, "mktree")
	for level := 0; level < 10; level++ {
		var entries []string
		for i := 0; i < 10; i++ {
			entries = append(entries, fmt.Sprintf("40000 %s d%d", tree, i))
		}
		tree = ccRawTree(t, e, entries...)
	}
	head := ccCommit(t, e, tree, "empty folders", base)
	mainSHA := rbCommit(t, e, base, map[string][]byte{"m": []byte("m\n")}, rbAlice, "main\n")
	ccMeasure(t, "GetCommitDiff", func(ctx context.Context) {
		if d, err := e.GetCommitDiff(ctx, 1, head); err != nil || !d.FilesTruncated {
			t.Errorf("GetCommitDiff = %+v, %v", d, err)
		}
	})
	ccMeasure(t, "CheckMergeable", func(ctx context.Context) {
		if _, _, err := e.CheckMergeable(ctx, 1, mainSHA, head); !errors.Is(err, ErrMergeTooLarge) {
			t.Errorf("CheckMergeable err = %v", err)
		}
	})
}

func TestTreeDataAndPathCaps(t *testing.T) {
	ctx := context.Background()
	e, base := rbSetup(t)
	files := map[string][]byte{}
	for i := 0; i < 100; i++ {
		files[fmt.Sprintf("file%03d", i)] = []byte("x\n")
	}
	big := rbCommit(t, e, base, files, rbAlice, "big tree\n")
	small := rbCommit(t, e, big, map[string][]byte{"file000": []byte("y\n")}, rbAlice, "small change\n")
	mainSHA := rbCommit(t, e, base, map[string][]byte{"m": []byte("m\n")}, rbAlice, "main\n")

	// One changed file, but its tree is over the tree data cap.
	ccLowerLimit(t, &maxCountTreeBytes, 2048)
	if d, err := e.GetCommitDiff(ctx, 1, small); err != nil || !d.FilesTruncated {
		t.Errorf("GetCommitDiff over the tree data cap = %+v, %v", d, err)
	}
	if _, _, err := e.CheckMergeable(ctx, 1, mainSHA, big); !errors.Is(err, ErrMergeTooLarge) {
		t.Errorf("CheckMergeable over the tree data cap: %v", err)
	}

	// Changed paths over listLimit are an error for diffs, and too large for
	// merges.
	maxCountTreeBytes = 1 << 20
	e.SetDiffLimits(0, 100)
	if _, err := e.GetCommitDiff(ctx, 1, big); !errors.Is(err, ErrOutputTooLarge) {
		t.Errorf("GetCommitDiff over the path cap: %v", err)
	}
	if _, _, err := e.CheckMergeable(ctx, 1, mainSHA, big); !errors.Is(err, ErrMergeTooLarge) {
		t.Errorf("CheckMergeable over the path cap: %v", err)
	}
}

// A tree that is missing, or is not a tree, is an error and never an empty
// diff.
func TestMissingTreeIsAnError(t *testing.T) {
	ctx := context.Background()
	e, base := rbSetup(t)
	mainSHA := rbCommit(t, e, base, map[string][]byte{"m": []byte("m\n")}, rbAlice, "main\n")
	for name, id := range map[string]string{
		"missing": strings.Repeat("ab", 20),
		"blob":    ccBlob(t, e, "not a tree\n"),
	} {
		head := ccCommit(t, e, ccRawTree(t, e, "40000 "+id+" d"), name, base)
		if d, err := e.GetCommitDiff(ctx, 1, head); err == nil {
			t.Errorf("%s: GetCommitDiff = %+v, want an error", name, d)
		}
		if ok, _, err := e.CheckMergeable(ctx, 1, mainSHA, head); ok || err == nil {
			t.Errorf("%s: CheckMergeable = %v, %v; want an error", name, ok, err)
		}
	}
}

// ccCrissCross makes main and feat two merge commits of the same parents,
// so that they have all of those parents as merge bases.
func ccCrissCross(t *testing.T, e *Engine, mainTree, featTree string, bases ...string) {
	t.Helper()
	rbBranch(t, e, "main", ccCommit(t, e, mainTree, "main tip", bases...))
	rbBranch(t, e, "feat", ccCommit(t, e, featTree, "feat tip", bases...))
	got := strings.Fields(rbGit(t, e, "", nil, "merge-base", "--all", "main", "feat"))
	want := append([]string{}, bases...)
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("merge bases = %v, want %v", got, want)
	}
}

// Git merges several merge bases into one before it merges the tips. A bomb
// that only the bases, or the bases of the bases, hold must be found too.
func TestCrissCrossBombInMergeBasesIsRefused(t *testing.T) {
	ccLowerLimit(t, &maxMergeFiles, 1000)
	setup := func(t *testing.T) (e *Engine, bomb, small string) {
		e, _ = rbSetup(t)
		return e, bombTree(t, e.RepoPath(1), 10, 9), ccTree(t, e, map[string]string{"a": "100644 a", "b": "100644 b"})
	}
	mainTree := func(t *testing.T, e *Engine) string {
		return ccTree(t, e, map[string]string{"a": "100644 a2", "b": "100644 b"})
	}
	featTree := func(t *testing.T, e *Engine) string {
		return ccTree(t, e, map[string]string{"a": "100644 a", "b": "100644 b2"})
	}
	check := func(t *testing.T, e *Engine) {
		t.Helper()
		ccMeasure(t, "CheckMergeable", func(ctx context.Context) {
			if ok, _, err := e.CheckMergeable(ctx, 1, "main", "feat"); ok || !errors.Is(err, ErrMergeTooLarge) {
				t.Errorf("CheckMergeable = %v, %v; want ErrMergeTooLarge", ok, err)
			}
		})
		for _, strategy := range []string{"merge", "squash"} {
			ccMeasure(t, strategy, func(ctx context.Context) {
				if _, err := ccPrepare(ctx, e, strategy); !errors.Is(err, ErrMergeTooLarge) {
					t.Errorf("PrepareMerge(%s) err = %v, want ErrMergeTooLarge", strategy, err)
				}
			})
		}
		ccMeasure(t, "Compare", func(ctx context.Context) {
			if c, err := e.Compare(ctx, 1, "main", 1, "feat"); err != nil || c.Mergeable {
				t.Errorf("Compare = %+v, %v; want not mergeable", c, err)
			}
		})
	}

	t.Run("bases", func(t *testing.T) {
		e, bomb, small := setup(t)
		root := ccCommit(t, e, small, "root")
		b1 := ccCommit(t, e, bomb, "b1", root)
		b2 := ccCommit(t, e, bomb, "b2", root)
		ccCrissCross(t, e, mainTree(t, e), featTree(t, e), b1, b2)
		check(t, e)
	})
	t.Run("base of the bases", func(t *testing.T) {
		e, bomb, small := setup(t)
		root := ccCommit(t, e, bomb, "root")
		b1 := ccCommit(t, e, small, "b1", root)
		b2 := ccCommit(t, e, mainTree(t, e), "b2", root)
		ccCrissCross(t, e, mainTree(t, e), featTree(t, e), b1, b2)
		check(t, e)
	})
	// The bases have no common ancestor, so git merges them on top of the
	// empty tree. Every other pair of commits barely differs.
	t.Run("unrelated bases", func(t *testing.T) {
		e, bomb, _ := setup(t)
		with := func(name string) string {
			return rbGit(t, e, rbGit(t, e, "", nil, "ls-tree", bomb)+"\n100644 blob "+ccBlob(t, e, name)+"\t"+name+"\n", nil, "mktree")
		}
		b1 := ccCommit(t, e, with("b1"), "b1")
		b2 := ccCommit(t, e, with("b2"), "b2")
		ccCrissCross(t, e, with("main"), with("feat"), b1, b2)
		check(t, e)
	})
}

// An ordinary criss-cross history still merges, with two bases and with
// three.
func TestOrdinaryCrissCrossMerges(t *testing.T) {
	ctx := context.Background()
	for bases := 2; bases <= 3; bases++ {
		e, base := rbSetup(t)
		all := map[string]string{"README.md": "100644 r"}
		var parents []string
		for i := 0; i < bases; i++ {
			name := fmt.Sprintf("b%d", i)
			all[name] = "100644 " + name
			parents = append(parents, rbCommit(t, e, base, map[string][]byte{name: []byte(name)}, rbAlice, name+"\n"))
		}
		tip := func(name string) string {
			files := map[string]string{name: "100644 " + name}
			for p, spec := range all {
				files[p] = spec
			}
			return ccTree(t, e, files)
		}
		ccCrissCross(t, e, tip("m"), tip("f"), parents...)
		if ok, conflicts, err := e.CheckMergeable(ctx, 1, "main", "feat"); !ok || err != nil {
			t.Fatalf("%d bases: CheckMergeable = %v, %v, %v", bases, ok, conflicts, err)
		}
		sha, err := ccPrepare(ctx, e, "merge")
		if err != nil {
			t.Fatalf("%d bases: PrepareMerge: %v", bases, err)
		}
		if got := len(rbFiles(t, e, sha)); got != bases+3 {
			t.Errorf("%d bases: merged tree has %d files, want %d", bases, got, bases+3)
		}
	}
}

// Too many merge bases need too many checks, so the merge is refused.
func TestTooManyMergeBasesAreRefused(t *testing.T) {
	e, base := rbSetup(t)
	var parents []string
	for i := 0; i < 9; i++ { // 36 pairs, over maxMergeBaseRuns
		name := fmt.Sprintf("b%d", i)
		parents = append(parents, rbCommit(t, e, base, map[string][]byte{name: []byte(name)}, rbAlice, name+"\n"))
	}
	tree := rbGit(t, e, "", nil, "rev-parse", base+"^{tree}")
	ccCrissCross(t, e, tree, ccTree(t, e, map[string]string{"x": "100644 x"}), parents...)
	if _, _, err := e.CheckMergeable(context.Background(), 1, "main", "feat"); !errors.Is(err, ErrMergeTooLarge) {
		t.Fatalf("CheckMergeable err = %v, want ErrMergeTooLarge", err)
	}
}

// The conflict list has each conflicting file once and no message lines.
func TestConflictFilesAreListed(t *testing.T) {
	e, base := rbSetup(t)
	rbBranch(t, e, "main", rbCommit(t, e, base, map[string][]byte{"c1": []byte("m\n"), "d/c2": []byte("m\n"), "m": []byte("m\n")}, rbAlice, "main\n"))
	rbBranch(t, e, "feat", rbCommit(t, e, base, map[string][]byte{"c1": []byte("f\n"), "d/c2": []byte("f\n"), "f": []byte("f\n")}, rbAlice, "feat\n"))
	ok, conflicts, err := e.CheckMergeable(context.Background(), 1, "main", "feat")
	if ok || err != nil || strings.Join(conflicts, " ") != "c1 d/c2" {
		t.Fatalf("CheckMergeable = %v, %q, %v", ok, conflicts, err)
	}
	for _, strategy := range []string{"merge", "squash", "rebase"} {
		if _, err := ccPrepare(context.Background(), e, strategy); !errors.Is(err, ErrConflict) {
			t.Errorf("PrepareMerge(%s) err = %v, want ErrConflict", strategy, err)
		}
	}
}

// Anyone who can push can push refs/replace/*, and git then reads another
// object in place of the real one. Diffs and merges must use the real
// objects, whether the replacement is a bomb or hides one.
func TestReplaceRefsAreIgnored(t *testing.T) {
	ccLowerLimit(t, &maxMergeFiles, 1000)
	strategies := []string{"merge", "squash", "rebase"}
	replace := func(t *testing.T, e *Engine, realID, fakeID string) {
		t.Helper()
		rbGit(t, e, "", nil, "update-ref", "refs/replace/"+realID, fakeID)
	}

	// The real change is one small file in the folder d.
	for _, kind := range []string{"tree", "commit"} {
		t.Run(kind+" replaced by a bomb", func(t *testing.T) {
			e, base := rbSetup(t)
			feat := rbCommit(t, e, base, map[string][]byte{"d/real": []byte("real content\n")}, rbAlice, "real change\n")
			rbBranch(t, e, "feat", feat)
			mainSHA := rbCommit(t, e, base, map[string][]byte{"other": []byte("o\n")}, rbAlice, "main\n")
			rbBranch(t, e, "main", mainSHA)
			realFolder := rbGit(t, e, "", nil, "rev-parse", feat+":d")
			bomb := bombTree(t, e.RepoPath(1), 10, 9)
			if kind == "tree" {
				replace(t, e, realFolder, bomb)
			} else {
				replace(t, e, feat, ccCommit(t, e, bomb, "fake change", base))
			}

			ccMeasure(t, "GetCommitDiff", func(ctx context.Context) {
				d, err := e.GetCommitDiff(ctx, 1, feat)
				if err != nil || d.FilesTruncated || len(d.Files) != 1 || !strings.Contains(d.Patch, "+real content") || d.Commit.Subject != "real change" {
					t.Errorf("GetCommitDiff = %+v, %v", d, err)
				}
			})
			ccMeasure(t, "Compare", func(ctx context.Context) {
				c, err := e.Compare(ctx, 1, "main", 1, "feat")
				if err != nil || c.FilesTruncated || len(c.Files) != 1 || !strings.Contains(c.Patch, "+real content") || !c.Mergeable {
					t.Errorf("Compare = %+v, %v", c, err)
				}
			})
			ccMeasure(t, "CheckMergeable", func(ctx context.Context) {
				if ok, _, err := e.CheckMergeable(ctx, 1, "main", "feat"); !ok || err != nil {
					t.Errorf("CheckMergeable = %v, %v", ok, err)
				}
			})
			for _, strategy := range strategies {
				ccMeasure(t, strategy, func(ctx context.Context) {
					sha, err := ccPrepare(ctx, e, strategy)
					if err != nil {
						t.Errorf("PrepareMerge(%s): %v", strategy, err)
						return
					}
					if got := rbGit(t, e, "", nil, "rev-parse", sha+":d"); got != realFolder {
						t.Errorf("PrepareMerge(%s) has folder d = %s, want the real %s", strategy, got, realFolder)
					}
				})
			}
		})
	}

	// The real change is a bomb, and the replacement looks small.
	for _, kind := range []string{"tree", "commit"} {
		t.Run("bomb hidden by a small "+kind, func(t *testing.T) {
			e, base := rbSetup(t)
			bomb := bombTree(t, e.RepoPath(1), 10, 9)
			small := ccTree(t, e, map[string]string{"f": "100644 f"})
			feat := ccCommit(t, e, rbGit(t, e, "040000 tree "+bomb+"\td\n", nil, "mktree"), "bomb", base)
			rbBranch(t, e, "feat", feat)
			rbBranch(t, e, "main", rbCommit(t, e, base, map[string][]byte{"other": []byte("o\n")}, rbAlice, "main\n"))
			if kind == "tree" {
				replace(t, e, bomb, small)
			} else {
				replace(t, e, feat, ccCommit(t, e, small, "small", base))
			}

			ccMeasure(t, "GetCommitDiff", func(ctx context.Context) {
				if d, err := e.GetCommitDiff(ctx, 1, feat); err != nil || !d.FilesTruncated {
					t.Errorf("GetCommitDiff = %+v, %v; want truncated files", d, err)
				}
			})
			ccMeasure(t, "Compare", func(ctx context.Context) {
				if c, err := e.Compare(ctx, 1, "main", 1, "feat"); err != nil || !c.FilesTruncated || c.Mergeable {
					t.Errorf("Compare = %+v, %v; want truncated files", c, err)
				}
			})
			for _, strategy := range strategies {
				ccMeasure(t, strategy, func(ctx context.Context) {
					if _, err := ccPrepare(ctx, e, strategy); !errors.Is(err, ErrMergeTooLarge) {
						t.Errorf("PrepareMerge(%s) err = %v, want ErrMergeTooLarge", strategy, err)
					}
				})
			}
		})
	}
}
