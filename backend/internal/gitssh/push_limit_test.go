package gitssh

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// setSSHRepoPushLimit changes the PushLimit the mock backend returns for
// alice/demo.
func setSSHRepoPushLimit(b *mockSSHBackend, limit int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.repos["alice/demo"].pushLimit = limit
}

func TestSSHServerPushLimit(t *testing.T) {
	s := &Server{maxPushSize: 1000}
	cases := []struct {
		access *RepoAccess
		want   int64
	}{
		{nil, 1000},
		{&RepoAccess{}, 1000},
		{&RepoAccess{PushLimit: -5}, 1000},
		{&RepoAccess{PushLimit: 1}, 1},
		{&RepoAccess{PushLimit: 999}, 999},
		{&RepoAccess{PushLimit: 1000}, 1000},
		{&RepoAccess{PushLimit: 1 << 40}, 1000}, // the server's limit still applies
	}
	for _, c := range cases {
		if got := s.pushLimit(c.access); got != c.want {
			t.Errorf("pushLimit(%+v) = %d, want %d", c.access, got, c.want)
		}
	}
}

// TestSSHRepoPushLimit pushes with a small PushLimit from the backend, while
// the server's own limit stays at its 1 GiB default.
func TestSSHRepoPushLimit(t *testing.T) {
	keyPath, _, fp := generateTestClientKey(t)
	backend := newMockSSHBackend()
	backend.addKey(fp, 1)
	addr := startRevocationTestServer(t, backend, nil)
	_, portStr, _ := net.SplitHostPort(addr)
	port, _ := strconv.Atoi(portStr)
	remote := "ssh://git@" + addr + "/alice/demo.git"

	work := filepath.Join(t.TempDir(), "work")
	if out, err := runGitWithSSH(t, "", keyPath, port, "clone", remote, work); err != nil {
		t.Fatalf("clone: %v\n%s", err, out)
	}
	git := func(args ...string) (string, error) {
		return runGitWithSSH(t, work, keyPath, port, args...)
	}
	remoteRefs := func() string {
		t.Helper()
		refs, err := git("ls-remote", "origin")
		if err != nil {
			t.Fatalf("ls-remote: %v\n%s", err, refs)
		}
		return refs
	}
	setSSHRepoPushLimit(backend, 64<<10)

	// Push under the repo limit works.
	if out, err := git("checkout", "-q", "-b", "small", "main"); err != nil {
		t.Fatalf("checkout: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(work, "small.txt"), []byte("small\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := git("add", "small.txt"); err != nil {
		t.Fatalf("add: %v\n%s", err, out)
	}
	if out, err := git("commit", "-m", "small"); err != nil {
		t.Fatalf("commit: %v\n%s", err, out)
	}
	if out, err := git("push", "origin", "small"); err != nil {
		t.Fatalf("push under the limit failed: %v\n%s", err, out)
	}

	// Push over the repo limit, to an existing and a new branch, is
	// rejected and changes no ref. Random bytes do not compress, so the
	// pack is about 512 KiB.
	before := remoteRefs()
	if out, err := git("checkout", "-q", "main"); err != nil {
		t.Fatalf("checkout: %v\n%s", err, out)
	}
	writeRandom(t, filepath.Join(work, "big.bin"), 512<<10)
	if out, err := git("add", "big.bin"); err != nil {
		t.Fatalf("add: %v\n%s", err, out)
	}
	if out, err := git("commit", "-m", "big"); err != nil {
		t.Fatalf("commit: %v\n%s", err, out)
	}
	out, err := git("push", "origin", "main", "main:refs/heads/big")
	if err == nil {
		t.Fatalf("push over the repo limit succeeded:\n%s", out)
	}
	if !strings.Contains(out, "pack exceeds maximum allowed size") {
		t.Fatalf("expected git's size error, got:\n%s", out)
	}
	if after := remoteRefs(); after != before {
		t.Fatalf("rejected push changed refs:\nbefore:\n%s\nafter:\n%s", before, after)
	}

	// With PushLimit 1 a delete-only push still works, because git sends
	// no pack when every command is a delete.
	setSSHRepoPushLimit(backend, 1)
	if out, err := git("push", "origin", ":small"); err != nil {
		t.Fatalf("delete-only push failed: %v\n%s", err, out)
	}
	if refs := remoteRefs(); strings.Contains(refs, "refs/heads/small") {
		t.Fatalf("refs/heads/small still exists after a delete push:\n%s", refs)
	}

	// Any other push sends a pack, even an empty one, so it is rejected.
	before = remoteRefs()
	if out, err := git("push", "origin", "origin/main:refs/heads/copy"); err == nil {
		t.Fatalf("push with PushLimit 1 succeeded:\n%s", out)
	}
	if after := remoteRefs(); after != before {
		t.Fatalf("rejected push changed refs:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}
