package git

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// helper to clone a bare repo into a temp workdir, run a mutator, commit and push.
func commitFilesToRepo(t *testing.T, e *Engine, repoID int64, branch string, files map[string][]byte, message string) string {
	t.Helper()
	ctx := context.Background()
	workDir := t.TempDir()
	env := []string{
		"GIT_AUTHOR_NAME=Tester",
		"GIT_AUTHOR_EMAIL=tester@example.com",
		"GIT_COMMITTER_NAME=Tester",
		"GIT_COMMITTER_EMAIL=tester@example.com",
	}

	if _, err := runGit(ctx, "", nil, env, "clone", e.RepoPath(repoID), workDir); err != nil {
		t.Fatalf("clone workdir: %v", err)
	}

	// Checkout existing branch or create new branch.
	if _, err := runGit(ctx, workDir, nil, env, "checkout", branch); err != nil {
		if _, err := runGit(ctx, workDir, nil, env, "checkout", "-b", branch); err != nil {
			t.Fatalf("checkout -b %s: %v", branch, err)
		}
	}

	for rel, content := range files {
		full := filepath.Join(workDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if content == nil {
			_ = os.Remove(full)
		} else {
			if err := os.WriteFile(full, content, 0o644); err != nil {
				t.Fatalf("write %s: %v", rel, err)
			}
		}
	}

	if _, err := runGit(ctx, workDir, nil, env, "add", "-A"); err != nil {
		t.Fatalf("git add: %v", err)
	}
	if _, err := runGit(ctx, workDir, nil, env, "commit", "-m", message); err != nil {
		t.Fatalf("git commit: %v", err)
	}
	if _, err := runGit(ctx, workDir, nil, env, "push", "origin", "HEAD:refs/heads/"+branch); err != nil {
		t.Fatalf("git push: %v", err)
	}
	shaOut, err := runGit(ctx, workDir, nil, env, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v", err)
	}
	return strings.TrimSpace(string(shaOut))
}

func TestValidators(t *testing.T) {
	for _, ref := range []string{"main", "feature/login-1", "v1.2.3", "refs/pull/4/head", "a1b2c3d4"} {
		if err := ValidateRef(ref); err != nil {
			t.Errorf("ValidateRef(%q) unexpected error: %v", ref, err)
		}
	}
	for _, ref := range []string{"", "-flag", "a..b", "a b", "foo\x00bar", "foo~1", "foo^2", "bad.lock", "/leading", "trailing/", "a//b"} {
		if err := ValidateRef(ref); err == nil {
			t.Errorf("ValidateRef(%q) expected error", ref)
		}
	}

	for _, p := range []string{"", "README.md", "src/main.go", "a/b/c/", "dir/file.txt"} {
		if err := ValidateRelPath(p); err != nil {
			t.Errorf("ValidateRelPath(%q) unexpected error: %v", p, err)
		}
	}
	for _, p := range []string{"/abs", "../up", "a/../b", "a/./b", "a//b", "bad\x00file", `win\path`} {
		if err := ValidateRelPath(p); err == nil {
			t.Errorf("ValidateRelPath(%q) expected error", p)
		}
	}
}

func TestInitBrowseAndArchive(t *testing.T) {
	ctx := context.Background()
	e := NewEngine(t.TempDir())

	// Empty bare repo.
	if err := e.InitBare(ctx, 1, "main"); err != nil {
		t.Fatalf("InitBare: %v", err)
	}
	empty, err := e.IsEmpty(ctx, 1)
	if err != nil || !empty {
		t.Fatalf("IsEmpty(1) = %v, %v; want true, nil", empty, err)
	}

	// Repo with README.
	if err := e.InitWithReadme(ctx, 2, "main", "gitly-demo", "A demo repo", "Alice", "alice@example.com"); err != nil {
		t.Fatalf("InitWithReadme: %v", err)
	}
	empty, err = e.IsEmpty(ctx, 2)
	if err != nil || empty {
		t.Fatalf("IsEmpty(2) = %v, %v; want false, nil", empty, err)
	}

	def, err := e.DefaultBranch(ctx, 2)
	if err != nil || def != "main" {
		t.Fatalf("DefaultBranch = %q, %v; want main", def, err)
	}

	// Add nested files + binary file + tag.
	sha2 := commitFilesToRepo(t, e, 2, "main", map[string][]byte{
		"src/main.go":    []byte("package main\n\nfunc main() {}\n"),
		"web/app.ts":     []byte("export const x = 1\n"),
		"assets/bin.dat": {0x89, 0x50, 0x4e, 0x47, 0x00, 0x01, 0x02},
	}, "Add source and assets")

	if _, err := e.gitRepo(ctx, 2, "tag", "-a", "v0.1.0", "-m", "First release", sha2); err != nil {
		t.Fatalf("create tag: %v", err)
	}

	// CountCommits & ListCommits.
	count, err := e.CountCommits(ctx, 2, "")
	if err != nil || count != 2 {
		t.Fatalf("CountCommits = %d, %v; want 2", count, err)
	}
	commits, hasMore, err := e.ListCommits(ctx, 2, "main", "", 1, 1)
	if err != nil || len(commits) != 1 || !hasMore {
		t.Fatalf("ListCommits page 1 = len %d hasMore=%v err=%v", len(commits), hasMore, err)
	}
	if commits[0].Subject != "Add source and assets" {
		t.Fatalf("unexpected top commit subject: %q", commits[0].Subject)
	}

	// ListBranches & ListTags.
	branches, err := e.ListBranches(ctx, 2)
	if err != nil || len(branches) != 1 || !branches[0].IsDefault {
		t.Fatalf("ListBranches = %+v, %v", branches, err)
	}
	tags, err := e.ListTags(ctx, 2)
	if err != nil || len(tags) != 1 || tags[0].Name != "v0.1.0" || tags[0].Message != "First release" {
		t.Fatalf("ListTags = %+v, %v", tags, err)
	}

	// ListTree: dirs first, then files, with LastCommit populated.
	entries, err := e.ListTree(ctx, 2, "main", "")
	if err != nil {
		t.Fatalf("ListTree root: %v", err)
	}
	if len(entries) != 4 {
		t.Fatalf("ListTree root len = %d, want 4: %+v", len(entries), entries)
	}
	if entries[0].Kind != "tree" || entries[0].Name != "assets" || entries[3].Kind != "blob" || entries[3].Name != "README.md" {
		t.Fatalf("unexpected tree ordering: %+v", entries)
	}
	if entries[3].LastCommit == nil || entries[3].LastCommit.Subject != "Initial commit" {
		t.Fatalf("README.md LastCommit = %+v, want Initial commit", entries[3].LastCommit)
	}
	if entries[1].LastCommit == nil || entries[1].LastCommit.Subject != "Add source and assets" {
		t.Fatalf("src LastCommit = %+v, want Add source and assets", entries[1].LastCommit)
	}

	// FindReadme.
	readme, err := e.FindReadme(ctx, 2, "main", "")
	if err != nil || readme == nil || !strings.Contains(readme.Content, "# gitly-demo") {
		t.Fatalf("FindReadme = %+v, %v", readme, err)
	}

	// ReadBlob text & binary.
	goBlob, err := e.ReadBlob(ctx, 2, "main", "src/main.go", 0)
	if err != nil {
		t.Fatalf("ReadBlob text: %v", err)
	}
	if goBlob.IsBinary || goBlob.Lines != 3 || goBlob.Name != "main.go" || goBlob.LastCommit == nil {
		t.Fatalf("unexpected goBlob: %+v", goBlob)
	}

	binBlob, err := e.ReadBlob(ctx, 2, "main", "assets/bin.dat", 0)
	if err != nil {
		t.Fatalf("ReadBlob binary: %v", err)
	}
	if !binBlob.IsBinary || binBlob.Content != "" || binBlob.Size != 7 {
		t.Fatalf("unexpected binBlob: %+v", binBlob)
	}

	// ReadRawBlob.
	rc, size, err := e.ReadRawBlob(ctx, 2, "main", "assets/bin.dat")
	if err != nil {
		t.Fatalf("ReadRawBlob: %v", err)
	}
	rawBytes, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || size != 7 || len(rawBytes) != 7 {
		t.Fatalf("ReadRawBlob got size=%d len=%d err=%v", size, len(rawBytes), err)
	}

	// GetCommitDiff.
	detail, err := e.GetCommitDiff(ctx, 2, sha2)
	if err != nil {
		t.Fatalf("GetCommitDiff: %v", err)
	}
	if len(detail.Files) != 3 || !strings.Contains(detail.Patch, "package main") {
		t.Fatalf("GetCommitDiff files=%+v", detail.Files)
	}

	// ComputeLanguages (and verify cache hit returns identical result).
	langs1, err := e.ComputeLanguages(ctx, 2, "main")
	if err != nil || len(langs1) < 2 {
		t.Fatalf("ComputeLanguages = %+v, %v", langs1, err)
	}
	langs2, err := e.ComputeLanguages(ctx, 2, "main")
	if err != nil || len(langs2) != len(langs1) {
		t.Fatalf("ComputeLanguages cached = %+v, %v", langs2, err)
	}

	// WriteArchive tar.gz & zip.
	var tgzBuf bytes.Buffer
	if err := e.WriteArchive(ctx, 2, "main", "tar.gz", "demo-main", &tgzBuf); err != nil {
		t.Fatalf("WriteArchive tar.gz: %v", err)
	}
	gzr, err := gzip.NewReader(&tgzBuf)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	tr := tar.NewReader(gzr)
	foundReadme := false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar next: %v", err)
		}
		if hdr.Name == "demo-main/README.md" {
			foundReadme = true
		}
	}
	_ = gzr.Close()
	if !foundReadme {
		t.Fatalf("tar.gz missing demo-main/README.md")
	}

	var zipBuf bytes.Buffer
	if err := e.WriteArchive(ctx, 2, "main", "zip", "demo-main", &zipBuf); err != nil {
		t.Fatalf("WriteArchive zip: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBuf.Bytes()), int64(zipBuf.Len()))
	if err != nil {
		t.Fatalf("zip reader: %v", err)
	}
	if len(zr.File) == 0 {
		t.Fatalf("zip archive empty")
	}

	// SetDefaultBranch & DeleteRepo.
	commitFilesToRepo(t, e, 2, "develop", map[string][]byte{"dev.txt": []byte("dev\n")}, "Dev branch")
	if err := e.SetDefaultBranch(ctx, 2, "develop"); err != nil {
		t.Fatalf("SetDefaultBranch: %v", err)
	}
	if def, _ := e.DefaultBranch(ctx, 2); def != "develop" {
		t.Fatalf("DefaultBranch after set = %q, want develop", def)
	}
	if err := e.DeleteRepo(2); err != nil {
		t.Fatalf("DeleteRepo: %v", err)
	}
	if _, err := os.Stat(e.RepoPath(2)); !os.IsNotExist(err) {
		t.Fatalf("expected repo dir deleted")
	}
}

func TestForkSyncCompareAndMergeStrategies(t *testing.T) {
	ctx := context.Background()
	e := NewEngine(t.TempDir())

	// Base repo 10.
	if err := e.InitWithReadme(ctx, 10, "main", "upstream", "", "Alice", "alice@example.com"); err != nil {
		t.Fatalf("InitWithReadme: %v", err)
	}
	commitFilesToRepo(t, e, 10, "main", map[string][]byte{
		"shared.txt": []byte("line1\nline2\n"),
	}, "Add shared.txt")

	// Fork to repo 11.
	if err := e.CloneBare(ctx, 10, 11); err != nil {
		t.Fatalf("CloneBare: %v", err)
	}

	// Cross-fork feature branch on repo 11.
	forkHeadSHA := commitFilesToRepo(t, e, 11, "feat-fork", map[string][]byte{
		"fork_feature.txt": []byte("hello from fork\n"),
	}, "Add fork feature")

	// SyncPRHead into base repo 10.
	syncedSHA, err := e.SyncPRHead(ctx, 10, 11, 1, "feat-fork")
	if err != nil {
		t.Fatalf("SyncPRHead: %v", err)
	}
	if syncedSHA != forkHeadSHA {
		t.Fatalf("SyncPRHead sha = %q, want %q", syncedSHA, forkHeadSHA)
	}

	// Cross-fork Compare.
	cmp, err := e.Compare(ctx, 10, "main", 11, "feat-fork")
	if err != nil {
		t.Fatalf("Compare cross-fork: %v", err)
	}
	if !cmp.Mergeable || len(cmp.Commits) != 1 || len(cmp.Files) != 1 || cmp.Files[0].Path != "fork_feature.txt" {
		t.Fatalf("unexpected Compare result: %+v", cmp)
	}

	// 1. Merge strategy = "merge" (from refs/pull/1/head) and delete fork branch.
	mergeSHA, err := e.MergePR(ctx, 10, "main", "refs/pull/1/head", "merge", "Merge PR #1", "Cross-fork merge", "Alice", "alice@example.com", true, 11, "feat-fork")
	if err != nil {
		t.Fatalf("MergePR(merge): %v", err)
	}
	mergeDetail, err := e.GetCommitDiff(ctx, 10, mergeSHA)
	if err != nil || len(mergeDetail.Commit.Parents) != 2 {
		t.Fatalf("expected 2 parents on merge commit, got %+v (err=%v)", mergeDetail, err)
	}
	// Verify fork branch was deleted.
	if _, err := e.ResolveRef(ctx, 11, "refs/heads/feat-fork"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected fork branch deleted, got err=%v", err)
	}

	// 2. Merge strategy = "squash" (same-repo branch with 2 commits).
	commitFilesToRepo(t, e, 10, "feat-squash", map[string][]byte{"s1.txt": []byte("one\n")}, "Squash commit 1")
	commitFilesToRepo(t, e, 10, "feat-squash", map[string][]byte{"s2.txt": []byte("two\n")}, "Squash commit 2")
	squashSHA, err := e.MergePR(ctx, 10, "main", "feat-squash", "squash", "Squash PR #2", "", "Alice", "alice@example.com", true, 10, "feat-squash")
	if err != nil {
		t.Fatalf("MergePR(squash): %v", err)
	}
	squashDetail, err := e.GetCommitDiff(ctx, 10, squashSHA)
	if err != nil || len(squashDetail.Commit.Parents) != 1 || len(squashDetail.Files) != 2 {
		t.Fatalf("unexpected squash commit: %+v (err=%v)", squashDetail, err)
	}

	// 3. Merge strategy = "rebase" (diverged main + feature branch with 2 commits).
	commitFilesToRepo(t, e, 10, "feat-rebase", map[string][]byte{"r1.txt": []byte("r1\n")}, "Rebase commit 1")
	commitFilesToRepo(t, e, 10, "feat-rebase", map[string][]byte{"r2.txt": []byte("r2\n")}, "Rebase commit 2")
	// Advance main on a non-conflicting file so rebase actually replays commits.
	mainBeforeRebase := commitFilesToRepo(t, e, 10, "main", map[string][]byte{"other.txt": []byte("main moved\n")}, "Advance main")

	rebasedSHA, err := e.MergePR(ctx, 10, "main", "feat-rebase", "rebase", "", "", "Alice", "alice@example.com", true, 10, "feat-rebase")
	if err != nil {
		t.Fatalf("MergePR(rebase): %v", err)
	}
	// Verify linear history: rebasedSHA has 1 parent, whose parent is mainBeforeRebase.
	cTop, err := e.GetCommitDiff(ctx, 10, rebasedSHA)
	if err != nil || len(cTop.Commit.Parents) != 1 || cTop.Commit.Subject != "Rebase commit 2" {
		t.Fatalf("unexpected rebased top commit: %+v (err=%v)", cTop, err)
	}
	cMid, err := e.GetCommitDiff(ctx, 10, cTop.Commit.Parents[0])
	if err != nil || len(cMid.Commit.Parents) != 1 || cMid.Commit.Parents[0] != mainBeforeRebase {
		t.Fatalf("expected linear parent %s, got %+v (err=%v)", mainBeforeRebase, cMid, err)
	}

	// 4. Conflict detection in CheckMergeable, Compare, and MergePR.
	commitFilesToRepo(t, e, 10, "conflict-branch", map[string][]byte{"shared.txt": []byte("branch version\n")}, "Edit shared on branch")
	commitFilesToRepo(t, e, 10, "main", map[string][]byte{"shared.txt": []byte("main version\n")}, "Edit shared on main")

	baseSHA, _ := e.ResolveRef(ctx, 10, "main")
	conflictHeadSHA, _ := e.ResolveRef(ctx, 10, "conflict-branch")
	mergeable, conflictFiles, err := e.CheckMergeable(ctx, 10, baseSHA, conflictHeadSHA)
	if err != nil {
		t.Fatalf("CheckMergeable: %v", err)
	}
	if mergeable {
		t.Fatalf("expected conflict, got mergeable=true")
	}
	if len(conflictFiles) != 1 || conflictFiles[0] != "shared.txt" {
		t.Fatalf("conflictFiles = %v, want [shared.txt]", conflictFiles)
	}

	if _, err := e.MergePR(ctx, 10, "main", "conflict-branch", "merge", "Should fail", "", "Alice", "alice@example.com", false, 10, "conflict-branch"); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict from MergePR(merge), got %v", err)
	}
	if _, err := e.MergePR(ctx, 10, "main", "conflict-branch", "rebase", "Should fail", "", "Alice", "alice@example.com", false, 10, "conflict-branch"); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict from MergePR(rebase), got %v", err)
	}
}

func TestBranchExists(t *testing.T) {
	ctx := context.Background()
	e := NewEngine(t.TempDir())
	if err := e.InitWithReadme(ctx, 1, "main", "demo", "", "Alice", "alice@example.com"); err != nil {
		t.Fatalf("InitWithReadme: %v", err)
	}
	commitFilesToRepo(t, e, 1, "release/1", map[string][]byte{"a.txt": []byte("a\n")}, "release")
	if _, err := runGit(ctx, e.RepoPath(1), nil, nil, "tag", "v1", "main"); err != nil {
		t.Fatalf("tag: %v", err)
	}
	if _, err := runGit(ctx, e.RepoPath(1), nil, nil, "tag", "release/1-tag", "main"); err != nil {
		t.Fatalf("tag: %v", err)
	}

	cases := map[string]bool{
		"main":      true,
		"release/1": true,
		"release":   false, // a prefix directory is not a branch
		"Main":      false,
		"mai":       false,
		"v1":        false, // a tag is not a branch
		"main/x":    false,
	}
	for name, want := range cases {
		got, err := e.BranchExists(ctx, 1, name)
		if err != nil || got != want {
			t.Errorf("BranchExists(%q) = %v, %v; want %v", name, got, err, want)
		}
	}
	for _, bad := range []string{"", "-x", "--all"} {
		if _, err := e.BranchExists(ctx, 1, bad); err == nil {
			t.Errorf("BranchExists(%q) = nil error", bad)
		}
	}
}
