package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTrashRestoreAndPurgeRepo(t *testing.T) {
	ctx := context.Background()
	e := NewEngine(t.TempDir())
	if err := e.InitWithReadme(ctx, 1, "main", "demo", "", "Alice", "alice@example.com"); err != nil {
		t.Fatalf("InitWithReadme: %v", err)
	}
	headBefore, err := e.ResolveRef(ctx, 1, "main")
	if err != nil {
		t.Fatalf("ResolveRef: %v", err)
	}

	trash, err := e.TrashRepo(1)
	if err != nil {
		t.Fatalf("TrashRepo: %v", err)
	}
	if !strings.HasPrefix(filepath.Base(trash), "1.git.deleting-") || filepath.Dir(trash) != filepath.Clean(e.reposDir) {
		t.Fatalf("unexpected trash path %q", trash)
	}
	if _, err := os.Stat(e.RepoPath(1)); !os.IsNotExist(err) {
		t.Fatalf("repo dir still at its path after TrashRepo: %v", err)
	}

	// Trash still held by this process survives a sweep, even when the
	// repository row looks gone.
	if _, err := e.SweepTrash(ctx, noRepoExists); err != nil {
		t.Fatalf("SweepTrash: %v", err)
	}
	if _, err := os.Stat(trash); err != nil {
		t.Fatalf("SweepTrash removed in-use trash: %v", err)
	}

	// Restoring to another repo's ID is refused.
	if err := e.RestoreRepo(2, trash); !errors.Is(err, ErrInvalidArg) {
		t.Fatalf("RestoreRepo with wrong ID: got %v, want ErrInvalidArg", err)
	}
	if err := e.RestoreRepo(1, trash); err != nil {
		t.Fatalf("RestoreRepo: %v", err)
	}
	if got, err := e.ResolveRef(ctx, 1, "main"); err != nil || got != headBefore {
		t.Fatalf("after restore main = %q, %v; want %q", got, err, headBefore)
	}

	trash, err = e.TrashRepo(1)
	if err != nil {
		t.Fatalf("TrashRepo again: %v", err)
	}
	if err := e.PurgeTrash(trash); err != nil {
		t.Fatalf("PurgeTrash: %v", err)
	}
	if _, err := os.Stat(trash); !os.IsNotExist(err) {
		t.Fatalf("trash still exists after PurgeTrash: %v", err)
	}

	// A missing repo has nothing to trash.
	if p, err := e.TrashRepo(1); err != nil || p != "" {
		t.Fatalf("TrashRepo on missing repo = %q, %v; want empty, nil", p, err)
	}
	if err := e.PurgeTrash(""); err != nil {
		t.Fatalf("PurgeTrash(\"\"): %v", err)
	}
	if err := e.RestoreRepo(1, ""); err != nil {
		t.Fatalf("RestoreRepo(\"\"): %v", err)
	}
}

func TestSweepTrashRemovesOnlyTrashEntries(t *testing.T) {
	ctx := context.Background()
	reposDir := t.TempDir()
	e := NewEngine(reposDir)

	// Sweeping a repos dir that does not exist yet is fine.
	if _, err := NewEngine(filepath.Join(reposDir, "missing")).SweepTrash(ctx, noRepoExists); err != nil {
		t.Fatalf("SweepTrash on missing dir: %v", err)
	}

	if err := e.InitBare(ctx, 7, "main"); err != nil {
		t.Fatalf("InitBare: %v", err)
	}
	keep := []string{
		"7.git",                   // a live repository
		"8.git.deleting",          // no random part
		"9.git.deleting-XYZ",      // not lowercase hex
		"x.git.deleting-abcd",     // not a numeric ID
		"10.git.deleting-ab/../x", // never produced, but must not match
		"notes.txt",
	}
	trash := []string{"3.git.deleting-0123456789abcdef", "4.git.deleting-ff"}
	for _, name := range append([]string{"8.git.deleting", "9.git.deleting-XYZ", "x.git.deleting-abcd"}, trash...) {
		if err := os.MkdirAll(filepath.Join(reposDir, name, "objects"), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", name, err)
		}
	}
	if err := os.WriteFile(filepath.Join(reposDir, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write notes.txt: %v", err)
	}

	res, err := e.SweepTrash(ctx, noRepoExists)
	if err != nil {
		t.Fatalf("SweepTrash: %v", err)
	}
	if len(res.Removed) != len(trash) || len(res.Restored) != 0 || len(res.Left) != 0 {
		t.Fatalf("SweepTrash result = %+v, want %d removed", res, len(trash))
	}
	for _, name := range trash {
		if _, err := os.Stat(filepath.Join(reposDir, name)); !os.IsNotExist(err) {
			t.Fatalf("trash %s not removed: %v", name, err)
		}
	}
	for _, name := range keep {
		if strings.Contains(name, "/") {
			continue
		}
		if _, err := os.Stat(filepath.Join(reposDir, name)); err != nil {
			t.Fatalf("SweepTrash removed %s: %v", name, err)
		}
	}
	if empty, err := e.IsEmpty(ctx, 7); err != nil || !empty {
		t.Fatalf("live repo damaged by SweepTrash: empty=%v err=%v", empty, err)
	}
}

// noRepoExists is a SweepTrash lookup for a database with no repositories.
func noRepoExists(context.Context, int64) (bool, error) { return false, nil }

// A crash between moving "<id>.git" to trash and deleting the row leaves a
// live row whose files sit in trash. A sweep after restart must restore the
// files, not delete them.
func TestSweepTrashRestoresLiveRepos(t *testing.T) {
	ctx := context.Background()
	reposDir := t.TempDir()
	before := NewEngine(reposDir)

	// Repo 1: row survives the crash; one trash entry.
	if err := before.InitWithReadme(ctx, 1, "main", "one", "", "Alice", "alice@example.com"); err != nil {
		t.Fatalf("InitWithReadme 1: %v", err)
	}
	head1, _ := before.ResolveRef(ctx, 1, "main")
	trash1, err := before.TrashRepo(1)
	if err != nil {
		t.Fatalf("TrashRepo 1: %v", err)
	}

	// Repo 2: row survives; two trash entries. Only the newest is restored.
	if err := before.InitWithReadme(ctx, 2, "main", "old", "", "Alice", "alice@example.com"); err != nil {
		t.Fatalf("InitWithReadme 2 old: %v", err)
	}
	trash2Old, err := before.TrashRepo(2)
	if err != nil {
		t.Fatalf("TrashRepo 2 old: %v", err)
	}
	if err := before.InitWithReadme(ctx, 2, "main", "new", "", "Bob", "bob@example.com"); err != nil {
		t.Fatalf("InitWithReadme 2 new: %v", err)
	}
	head2New, _ := before.ResolveRef(ctx, 2, "main")
	trash2New, err := before.TrashRepo(2)
	if err != nil {
		t.Fatalf("TrashRepo 2 new: %v", err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(trash2Old, old, old); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	now := time.Now()
	if err := os.Chtimes(trash2New, now, now); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	// Repo 3: row exists and "3.git" is present. Its trash is left alone.
	if err := before.InitBare(ctx, 3, "main"); err != nil {
		t.Fatalf("InitBare 3: %v", err)
	}
	trash3 := filepath.Join(reposDir, "3.git.deleting-aa")
	// Repo 4: the lookup fails. Its trash is left alone.
	trash4 := filepath.Join(reposDir, "4.git.deleting-bb")
	// Repo 5: the row is gone. Its trash is removed.
	trash5 := filepath.Join(reposDir, "5.git.deleting-cc")
	for _, p := range []string{trash3, trash4, trash5} {
		if err := os.MkdirAll(filepath.Join(p, "objects"), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
	}

	// A new engine stands in for the restarted process: it holds no trash.
	e := NewEngine(reposDir)
	lookupErr := errors.New("database is locked")
	res, err := e.SweepTrash(ctx, func(_ context.Context, id int64) (bool, error) {
		switch id {
		case 1, 2, 3:
			return true, nil
		case 4:
			return false, lookupErr
		}
		return false, nil
	})
	if !errors.Is(err, lookupErr) {
		t.Fatalf("SweepTrash error = %v, want the lookup error", err)
	}

	if got, err := e.ResolveRef(ctx, 1, "main"); err != nil || got != head1 {
		t.Fatalf("repo 1 main after sweep = %q, %v; want %q", got, err, head1)
	}
	if _, err := os.Stat(trash1); !os.IsNotExist(err) {
		t.Fatalf("restored trash %s still exists: %v", trash1, err)
	}
	if got, err := e.ResolveRef(ctx, 2, "main"); err != nil || got != head2New {
		t.Fatalf("repo 2 main after sweep = %q, %v; want newest %q", got, err, head2New)
	}
	for _, p := range []string{trash2Old, trash3, trash4} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("SweepTrash removed %s: %v", p, err)
		}
	}
	if empty, err := e.IsEmpty(ctx, 3); err != nil || !empty {
		t.Fatalf("repo 3 damaged: empty=%v err=%v", empty, err)
	}
	if _, err := os.Stat(trash5); !os.IsNotExist(err) {
		t.Fatalf("trash of deleted repo not removed: %v", err)
	}

	wantRestored := []string{trash1, trash2New}
	wantLeft := []string{trash2Old, trash3}
	if !slices.Equal(res.Restored, wantRestored) || !slices.Equal(res.Left, wantLeft) || !slices.Equal(res.Removed, []string{trash5}) {
		t.Fatalf("SweepTrash result = %+v; want restored %v, left %v, removed [%s]", res, wantRestored, wantLeft, trash5)
	}

	if _, err := e.SweepTrash(ctx, nil); !errors.Is(err, ErrInvalidArg) {
		t.Fatalf("SweepTrash(nil) = %v, want ErrInvalidArg", err)
	}
}

// PurgeTrash and RestoreRepo take a path. They must refuse anything that is
// not a trash directory directly inside the repos directory.
func TestTrashPathsRejectHostileInput(t *testing.T) {
	ctx := context.Background()
	parent := t.TempDir()
	reposDir := filepath.Join(parent, "repos")
	e := NewEngine(reposDir)
	if err := e.InitBare(ctx, 1, "main"); err != nil {
		t.Fatalf("InitBare: %v", err)
	}
	victim := filepath.Join(parent, "1.git.deleting-abc")
	if err := os.MkdirAll(victim, 0o700); err != nil {
		t.Fatalf("mkdir victim: %v", err)
	}

	for _, p := range []string{
		e.RepoPath(1),
		victim,
		filepath.Join(reposDir, "..", "1.git.deleting-abc"),
		reposDir + "/1.git.deleting-abc/../1.git",
		reposDir,
		"/",
		"1.git.deleting-abc",
	} {
		if err := e.PurgeTrash(p); !errors.Is(err, ErrInvalidArg) {
			t.Fatalf("PurgeTrash(%q) = %v, want ErrInvalidArg", p, err)
		}
		if err := e.RestoreRepo(1, p); !errors.Is(err, ErrInvalidArg) {
			t.Fatalf("RestoreRepo(%q) = %v, want ErrInvalidArg", p, err)
		}
	}
	if _, err := os.Stat(e.RepoPath(1)); err != nil {
		t.Fatalf("live repo removed: %v", err)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("directory outside repos dir removed: %v", err)
	}
}

func TestPrepareMergeDoesNotMoveBranchAndUpdateBranchIsCAS(t *testing.T) {
	ctx := context.Background()
	e := NewEngine(t.TempDir())
	if err := e.InitWithReadme(ctx, 1, "main", "demo", "", "Alice", "alice@example.com"); err != nil {
		t.Fatalf("InitWithReadme: %v", err)
	}
	commitFilesToRepo(t, e, 1, "feat", map[string][]byte{"f.txt": []byte("f\n")}, "Add f")
	mainBefore, _ := e.ResolveRef(ctx, 1, "refs/heads/main")

	for _, strategy := range []string{"merge", "squash", "rebase"} {
		newSHA, baseSHA, err := e.PrepareMerge(ctx, 1, "main", "feat", strategy, "Merge feat", "", "Alice", "alice@example.com", 1, "feat")
		if err != nil {
			t.Fatalf("PrepareMerge(%s): %v", strategy, err)
		}
		if baseSHA != mainBefore || !isFullSHA(newSHA) || newSHA == baseSHA {
			t.Fatalf("PrepareMerge(%s) = %q, %q; base before %q", strategy, newSHA, baseSHA, mainBefore)
		}
		if cur, _ := e.ResolveRef(ctx, 1, "refs/heads/main"); cur != mainBefore {
			t.Fatalf("PrepareMerge(%s) moved main to %s", strategy, cur)
		}
	}

	newSHA, baseSHA, err := e.PrepareMerge(ctx, 1, "main", "feat", "merge", "Merge feat", "", "Alice", "alice@example.com", 1, "feat")
	if err != nil {
		t.Fatalf("PrepareMerge: %v", err)
	}
	if err := e.UpdateBranch(ctx, 1, "main", newSHA, baseSHA); err != nil {
		t.Fatalf("UpdateBranch: %v", err)
	}
	if cur, _ := e.ResolveRef(ctx, 1, "refs/heads/main"); cur != newSHA {
		t.Fatalf("main = %s, want %s", cur, newSHA)
	}
	// A second move from the stale SHA fails as a concurrent change.
	if err := e.UpdateBranch(ctx, 1, "main", newSHA, baseSHA); !errors.Is(err, ErrNonFastForward) {
		t.Fatalf("stale UpdateBranch = %v, want ErrNonFastForward", err)
	}
	// Swapping the SHAs undoes the move.
	if err := e.UpdateBranch(ctx, 1, "main", baseSHA, newSHA); err != nil {
		t.Fatalf("undo UpdateBranch: %v", err)
	}
	if cur, _ := e.ResolveRef(ctx, 1, "refs/heads/main"); cur != baseSHA {
		t.Fatalf("main after undo = %s, want %s", cur, baseSHA)
	}
	if err := e.UpdateBranch(ctx, 1, "main", "HEAD", baseSHA); !errors.Is(err, ErrInvalidArg) {
		t.Fatalf("UpdateBranch with non-SHA = %v, want ErrInvalidArg", err)
	}

	// DeleteHeadBranch never deletes the base branch of a same-repo PR.
	e.DeleteHeadBranch(ctx, 1, "main", 1, "main")
	if _, err := e.ResolveRef(ctx, 1, "refs/heads/main"); err != nil {
		t.Fatalf("DeleteHeadBranch deleted the base branch: %v", err)
	}
	e.DeleteHeadBranch(ctx, 1, "main", 1, "feat")
	if _, err := e.ResolveRef(ctx, 1, "refs/heads/feat"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteHeadBranch kept feat: %v", err)
	}
}
