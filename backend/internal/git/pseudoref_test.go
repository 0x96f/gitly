package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestValidateRefRejectsRootPseudoRefs checks that root pseudo-refs such as
// FETCH_HEAD cannot be passed in as a ref. They can point at objects that came
// from another repository, so readers of this repo must not resolve them.
func TestValidateRefRejectsRootPseudoRefs(t *testing.T) {
	hostile := []string{
		"FETCH_HEAD", "ORIG_HEAD", "MERGE_HEAD", "CHERRY_PICK_HEAD",
		"REVERT_HEAD", "BISECT_HEAD", "REBASE_HEAD", "AUTO_MERGE", "SOME_FUTURE_HEAD",
	}
	for _, ref := range hostile {
		if err := ValidateRef(ref); !errors.Is(err, ErrInvalidRef) {
			t.Errorf("ValidateRef(%q) = %v, want ErrInvalidRef", ref, err)
		}
	}

	allowed := []string{
		"HEAD", "main", "feature/x", "refs/heads/main", "refs/tags/v1",
		"refs/heads/FETCH_HEAD", "fetch_head", "0123456789abcdef0123456789abcdef01234567",
	}
	for _, ref := range allowed {
		if err := ValidateRef(ref); err != nil {
			t.Errorf("ValidateRef(%q) unexpected error: %v", ref, err)
		}
	}
}

// TestResolveRefRejectsRootPseudoRefs checks ResolveRef end to end: pseudo-refs
// fail with ErrInvalidRef even when the file exists in the repo, and normal
// refs and SHAs still resolve.
func TestResolveRefRejectsRootPseudoRefs(t *testing.T) {
	ctx := context.Background()
	e := NewEngine(t.TempDir())
	if err := e.InitWithReadme(ctx, 1, "main", "r", "", "Alice", "alice@example.com"); err != nil {
		t.Fatalf("InitWithReadme: %v", err)
	}
	sha := commitFilesToRepo(t, e, 1, "feature/x", map[string][]byte{"x.txt": []byte("x\n")}, "x")
	if _, err := e.gitRepo(ctx, 1, "tag", "v1", sha); err != nil {
		t.Fatalf("tag: %v", err)
	}

	// Plant pseudo-ref files that point at a real commit.
	for _, name := range []string{"FETCH_HEAD", "ORIG_HEAD", "MERGE_HEAD", "CHERRY_PICK_HEAD", "AUTO_MERGE", "REBASE_HEAD"} {
		if err := os.WriteFile(filepath.Join(e.RepoPath(1), name), []byte(sha+"\n"), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		if got, err := e.ResolveRef(ctx, 1, name); !errors.Is(err, ErrInvalidRef) {
			t.Errorf("ResolveRef(%q) = %q, %v, want ErrInvalidRef", name, got, err)
		}
	}

	for _, ref := range []string{"HEAD", "main", "feature/x", "refs/heads/main", "refs/tags/v1", sha} {
		if _, err := e.ResolveRef(ctx, 1, ref); err != nil {
			t.Errorf("ResolveRef(%q) unexpected error: %v", ref, err)
		}
	}
}

// TestCrossRepoFetchLeavesNoFetchHead checks that Compare and SyncPRHead,
// which fetch from another repo into the base repo, do not leave a FETCH_HEAD
// in the base repo that points at the other repo's commit.
func TestCrossRepoFetchLeavesNoFetchHead(t *testing.T) {
	ctx := context.Background()

	setup := func(t *testing.T) (*Engine, string) {
		t.Helper()
		e := NewEngine(t.TempDir())
		// Public base repo 1 and a fork 2 with a commit only on its own branch.
		if err := e.InitWithReadme(ctx, 1, "main", "base", "", "Alice", "alice@example.com"); err != nil {
			t.Fatalf("InitWithReadme: %v", err)
		}
		if err := e.CloneBare(ctx, 1, 2); err != nil {
			t.Fatalf("CloneBare: %v", err)
		}
		secret := commitFilesToRepo(t, e, 2, "secret", map[string][]byte{"secret.txt": []byte("private\n")}, "Private commit")
		return e, secret
	}

	assertNoFetchHead := func(t *testing.T, e *Engine, secret string) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(e.RepoPath(1), "FETCH_HEAD")); !os.IsNotExist(err) {
			t.Errorf("base repo has FETCH_HEAD after cross-repo fetch (stat err=%v)", err)
		}
		if got, err := e.ResolveRef(ctx, 1, "FETCH_HEAD"); err == nil {
			t.Errorf("ResolveRef(base, FETCH_HEAD) = %q, want error (secret commit %s)", got, secret)
		}
	}

	t.Run("Compare", func(t *testing.T) {
		e, secret := setup(t)
		if _, err := e.Compare(ctx, 1, "main", 2, "secret"); err != nil {
			t.Fatalf("Compare: %v", err)
		}
		assertNoFetchHead(t, e, secret)
	})

	t.Run("SyncPRHead", func(t *testing.T) {
		e, secret := setup(t)
		got, err := e.SyncPRHead(ctx, 1, 2, 1, "secret")
		if err != nil {
			t.Fatalf("SyncPRHead: %v", err)
		}
		if got != secret {
			t.Fatalf("SyncPRHead = %q, want %q", got, secret)
		}
		assertNoFetchHead(t, e, secret)
	})
}
