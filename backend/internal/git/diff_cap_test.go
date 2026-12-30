package git

import (
	"context"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// bigText returns n lines of text, roughly 40 bytes per line.
func bigText(n int) []byte {
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString("this line makes the patch large enough\n")
	}
	return []byte(b.String())
}

func TestDiffPatchCapTruncatesPatchButKeepsFiles(t *testing.T) {
	ctx := context.Background()
	e := NewEngine(t.TempDir())
	if err := e.InitWithReadme(ctx, 1, "main", "cap", "", "Alice", "alice@example.com"); err != nil {
		t.Fatalf("InitWithReadme: %v", err)
	}
	smallSHA := commitFilesToRepo(t, e, 1, "main", map[string][]byte{
		"small.txt": []byte("tiny\n"),
	}, "Add small file")
	commitFilesToRepo(t, e, 1, "small", map[string][]byte{
		"small2.txt": []byte("tiny too\n"),
	}, "Add another small file")
	bigSHA := commitFilesToRepo(t, e, 1, "big", map[string][]byte{
		"big.txt": bigText(200), // about 8 KB of patch
	}, "Add big file")

	e.SetDiffLimits(4096, 1<<20)

	// Over the cap: files and stats as usual, empty patch, PatchTruncated.
	detail, err := e.GetCommitDiff(ctx, 1, bigSHA)
	if err != nil {
		t.Fatalf("GetCommitDiff(big): %v", err)
	}
	if !detail.PatchTruncated || detail.Patch != "" {
		t.Fatalf("big commit: PatchTruncated=%v len(Patch)=%d, want true and 0", detail.PatchTruncated, len(detail.Patch))
	}
	if len(detail.Files) != 1 || detail.Files[0].Path != "big.txt" || detail.Files[0].Additions != 200 {
		t.Fatalf("big commit files = %+v", detail.Files)
	}

	cmp, err := e.Compare(ctx, 1, "main", 1, "big")
	if err != nil {
		t.Fatalf("Compare(big): %v", err)
	}
	if !cmp.PatchTruncated || cmp.Patch != "" {
		t.Fatalf("big compare: PatchTruncated=%v len(Patch)=%d, want true and 0", cmp.PatchTruncated, len(cmp.Patch))
	}
	if len(cmp.Files) != 1 || cmp.Files[0].Additions != 200 || len(cmp.Commits) != 1 || !cmp.Mergeable {
		t.Fatalf("big compare result = %+v", cmp)
	}

	// Under the cap: full patch, PatchTruncated false.
	detail, err = e.GetCommitDiff(ctx, 1, smallSHA)
	if err != nil {
		t.Fatalf("GetCommitDiff(small): %v", err)
	}
	if detail.PatchTruncated || !strings.Contains(detail.Patch, "+tiny") {
		t.Fatalf("small commit: PatchTruncated=%v patch=%q", detail.PatchTruncated, detail.Patch)
	}
	cmp, err = e.Compare(ctx, 1, "main", 1, "small")
	if err != nil {
		t.Fatalf("Compare(small): %v", err)
	}
	if cmp.PatchTruncated || !strings.Contains(cmp.Patch, "+tiny too") || len(cmp.Files) != 1 {
		t.Fatalf("small compare: PatchTruncated=%v patch=%q", cmp.PatchTruncated, cmp.Patch)
	}
}

func TestWithPatchLimitOnlyLowersTheCap(t *testing.T) {
	ctx := context.Background()
	e := NewEngine(t.TempDir())
	if err := e.InitWithReadme(ctx, 1, "main", "cap", "", "Alice", "alice@example.com"); err != nil {
		t.Fatalf("InitWithReadme: %v", err)
	}
	sha := commitFilesToRepo(t, e, 1, "big", map[string][]byte{
		"big.txt": bigText(200), // about 8 KB of patch
	}, "Add big file")

	check := func(name string, limit int64, wantTruncated bool) {
		t.Helper()
		detail, err := e.GetCommitDiff(ctx, 1, sha, WithPatchLimit(limit))
		if err != nil {
			t.Fatalf("%s: GetCommitDiff: %v", name, err)
		}
		cmp, err := e.Compare(ctx, 1, "main", 1, "big", WithPatchLimit(limit))
		if err != nil {
			t.Fatalf("%s: Compare: %v", name, err)
		}
		for _, got := range []struct {
			patch     string
			truncated bool
			files     []DiffFile
		}{
			{detail.Patch, detail.PatchTruncated, detail.Files},
			{cmp.Patch, cmp.PatchTruncated, cmp.Files},
		} {
			if got.truncated != wantTruncated || (got.patch == "") != wantTruncated {
				t.Fatalf("%s: PatchTruncated=%v len(Patch)=%d, want truncated %v", name, got.truncated, len(got.patch), wantTruncated)
			}
			if len(got.files) != 1 || got.files[0].Path != "big.txt" || got.files[0].Additions != 200 {
				t.Fatalf("%s: files = %+v", name, got.files)
			}
		}
		if len(cmp.Commits) != 1 || !cmp.Mergeable {
			t.Fatalf("%s: commits=%d mergeable=%v", name, len(cmp.Commits), cmp.Mergeable)
		}
	}

	check("over the requested limit", 4096, true)
	check("under the requested limit", 1<<20, false)
	check("zero keeps the engine cap", 0, false)
	check("negative keeps the engine cap", -1, false)

	e.SetDiffLimits(4096, 0)
	check("cannot raise the engine cap", math.MaxInt64, true)
	check("zero cannot raise the engine cap", 0, true)
}

func TestDiffFileListCapReturnsError(t *testing.T) {
	ctx := context.Background()
	e := NewEngine(t.TempDir())
	if err := e.InitWithReadme(ctx, 1, "main", "cap", "", "Alice", "alice@example.com"); err != nil {
		t.Fatalf("InitWithReadme: %v", err)
	}
	files := map[string][]byte{}
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		files["a-rather-long-directory-name/"+name+"-with-a-long-file-name.txt"] = []byte(name + "\n")
	}
	sha := commitFilesToRepo(t, e, 1, "many", files, "Add many files")

	e.SetDiffLimits(1<<20, 64)
	if _, err := e.GetCommitDiff(ctx, 1, sha); !errors.Is(err, ErrOutputTooLarge) {
		t.Fatalf("GetCommitDiff err = %v, want ErrOutputTooLarge", err)
	}
	if _, err := e.Compare(ctx, 1, "main", 1, "many"); !errors.Is(err, ErrOutputTooLarge) {
		t.Fatalf("Compare err = %v, want ErrOutputTooLarge", err)
	}
}

// listFiles returns every file path under dir, relative to dir.
func listFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}
	sort.Strings(out)
	return out
}

// A cross-repo compare must not copy the head repo's objects into the base
// repo. Otherwise readers of the base repo could read the head repo's
// private commits by SHA until the next gc.
func TestCrossRepoCompareLeavesNoObjectsInBase(t *testing.T) {
	ctx := context.Background()
	e := NewEngine(t.TempDir())
	e.tmpDir = t.TempDir()

	const base, head = int64(20), int64(21)
	if err := e.InitWithReadme(ctx, base, "main", "base", "", "Alice", "alice@example.com"); err != nil {
		t.Fatalf("InitWithReadme: %v", err)
	}
	if err := e.CloneBare(ctx, base, head); err != nil {
		t.Fatalf("CloneBare: %v", err)
	}
	// The base moves on after the fork, so merge-tree has to write a new tree.
	commitFilesToRepo(t, e, base, "main", map[string][]byte{
		"base_only.txt": []byte("base\n"),
	}, "Base change")
	secretSHA := commitFilesToRepo(t, e, head, "secret", map[string][]byte{
		"secret/plan.txt": []byte("top secret plan\n"),
	}, "Secret commit")

	basePath := e.RepoPath(base)
	refsBefore, err := runGit(ctx, "", nil, nil, "--git-dir="+basePath, "for-each-ref", "--format=%(refname) %(objectname)")
	if err != nil {
		t.Fatalf("for-each-ref: %v", err)
	}
	objectsBefore := listFiles(t, filepath.Join(basePath, "objects"))

	cmp, err := e.Compare(ctx, base, "main", head, "secret")
	if err != nil {
		t.Fatalf("Compare: %v", err)
	}
	if cmp.HeadSHA != secretSHA || len(cmp.Commits) != 1 || cmp.Commits[0].SHA != secretSHA {
		t.Fatalf("compare commits = %+v, head %s, want %s", cmp.Commits, cmp.HeadSHA, secretSHA)
	}
	if len(cmp.Files) != 1 || cmp.Files[0].Path != "secret/plan.txt" || !strings.Contains(cmp.Patch, "+top secret plan") {
		t.Fatalf("compare files = %+v patch = %q", cmp.Files, cmp.Patch)
	}
	if !cmp.Mergeable || cmp.PatchTruncated {
		t.Fatalf("compare mergeable=%v truncated=%v", cmp.Mergeable, cmp.PatchTruncated)
	}

	if _, err := runGit(ctx, "", nil, nil, "--git-dir="+basePath, "cat-file", "-e", secretSHA); err == nil {
		t.Fatalf("head commit %s is readable in the base repo after Compare", secretSHA)
	}
	if _, err := e.ResolveRef(ctx, base, secretSHA); err == nil {
		t.Fatalf("ResolveRef resolves the head commit in the base repo after Compare")
	}
	refsAfter, err := runGit(ctx, "", nil, nil, "--git-dir="+basePath, "for-each-ref", "--format=%(refname) %(objectname)")
	if err != nil {
		t.Fatalf("for-each-ref: %v", err)
	}
	if string(refsBefore) != string(refsAfter) {
		t.Fatalf("base refs changed:\nbefore:\n%s\nafter:\n%s", refsBefore, refsAfter)
	}
	if objectsAfter := listFiles(t, filepath.Join(basePath, "objects")); strings.Join(objectsBefore, "\n") != strings.Join(objectsAfter, "\n") {
		t.Fatalf("base object store changed:\nbefore: %v\nafter: %v", objectsBefore, objectsAfter)
	}
	if entries, err := os.ReadDir(e.tmpDir); err != nil || len(entries) != 0 {
		t.Fatalf("temp compare repo not removed: %v (err=%v)", entries, err)
	}
}
