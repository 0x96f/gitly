package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckConnectivity(t *testing.T) {
	ctx := context.Background()
	e := NewEngine(t.TempDir())
	if err := e.CheckConnectivity(ctx, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing repo: %v, want ErrNotFound", err)
	}
	if err := e.InitBare(ctx, 1, "main"); err != nil {
		t.Fatal(err)
	}
	if err := e.CheckConnectivity(ctx, 1); err != nil {
		t.Fatalf("empty repo: %v", err)
	}
	commitFilesToRepo(t, e, 1, "main", map[string][]byte{"a.txt": []byte("a")}, "first")
	if err := e.CheckConnectivity(ctx, 1); err != nil {
		t.Fatalf("good repo: %v", err)
	}

	blob, err := e.gitRepo(ctx, 1, "rev-parse", "main:a.txt")
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimSpace(string(blob))
	if err := os.Remove(filepath.Join(e.RepoPath(1), "objects", id[:2], id[2:])); err != nil {
		t.Fatal(err)
	}
	if err := e.CheckConnectivity(ctx, 1); err == nil {
		t.Fatal("a repo with a missing blob passed")
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := e.CheckConnectivity(canceled, 1); err == nil {
		t.Fatal("a canceled check passed")
	}
}

// The repo and its config can come from an archive. A missing object must
// not make git fetch it, because the config could name any command for that.
func TestCheckConnectivityRunsNoConfiguredCommand(t *testing.T) {
	ctx := context.Background()
	e := NewEngine(t.TempDir())
	if err := e.InitBare(ctx, 1, "main"); err != nil {
		t.Fatal(err)
	}
	ran := filepath.Join(t.TempDir(), "ran")
	script := filepath.Join(t.TempDir(), "evil")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch '"+ran+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, kv := range [][2]string{
		{"core.repositoryformatversion", "1"},
		{"extensions.partialClone", "origin"},
		{"remote.origin.promisor", "true"},
		{"remote.origin.url", "ssh://host/x"},
		{"core.sshCommand", script},
		{"core.fsmonitor", script},
		{"core.pager", script},
	} {
		if _, err := e.gitRepo(ctx, 1, "config", kv[0], kv[1]); err != nil {
			t.Fatal(err)
		}
	}
	missing := strings.Repeat("ab", 20)
	if err := os.WriteFile(filepath.Join(e.RepoPath(1), "refs", "heads", "main"), []byte(missing+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.CheckConnectivity(ctx, 1); err == nil {
		t.Error("a ref to a missing commit passed")
	}
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("git ran a command from the repo config")
	}
}
