package githttp

import (
	"bytes"
	"net/http"
	"path/filepath"
	"testing"
)

// setRepoPushLimit changes the PushLimit the mock backend returns for
// alice/demo.
func setRepoPushLimit(b *mockBackend, limit int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.repos["alice/demo"].pushLimit = limit
}

func TestHandlerPushLimit(t *testing.T) {
	h := NewHandler(nil, nil, WithMaxPushSize(1000))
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
		{&RepoAccess{PushLimit: 1 << 40}, 1000}, // the handler's limit still applies
	}
	for _, c := range cases {
		if got := h.pushLimit(c.access); got != c.want {
			t.Errorf("pushLimit(%+v) = %d, want %d", c.access, got, c.want)
		}
	}
}

// TestRepoPushLimit pushes with a small PushLimit from the backend, while
// the handler's own limit stays at its 1 GiB default.
func TestRepoPushLimit(t *testing.T) {
	srv, _, engine, backend := newLimitsTestServer(t, nil)
	remote := authURL(t, srv.URL, "alice", "pw", "/alice/demo.git")
	work := filepath.Join(t.TempDir(), "work")
	if out, err := runGitCmd(t, "", "clone", remote, work); err != nil {
		t.Fatalf("clone: %v\n%s", err, out)
	}
	setRepoPushLimit(backend, 64<<10)

	t.Run("push under the repo limit works", func(t *testing.T) {
		if out, err := runGitCmd(t, work, "checkout", "-q", "-b", "small", "main"); err != nil {
			t.Fatalf("checkout: %v\n%s", err, out)
		}
		commitFile(t, work, "small.txt", "small\n", "small change")
		if out, err := runGitCmd(t, work, "push", "origin", "small"); err != nil {
			t.Fatalf("push under the limit failed: %v\n%s", err, out)
		}
		if !refExists(t, engine, "refs/heads/small") {
			t.Fatal("refs/heads/small was not created")
		}
	})

	t.Run("push over the repo limit is rejected and changes no ref", func(t *testing.T) {
		mainBefore, _ := runGitCmd(t, "", "--git-dir", engine.RepoPath(1), "rev-parse", "refs/heads/main")
		if out, err := runGitCmd(t, work, "checkout", "-q", "main"); err != nil {
			t.Fatalf("checkout: %v\n%s", err, out)
		}
		// Random bytes do not compress, so the pack is about 512 KiB.
		writeRandomFile(t, filepath.Join(work, "big.bin"), 512<<10)
		if out, err := runGitCmd(t, work, "add", "big.bin"); err != nil {
			t.Fatalf("add: %v\n%s", err, out)
		}
		if out, err := runGitCmd(t, work, "commit", "-m", "big"); err != nil {
			t.Fatalf("commit: %v\n%s", err, out)
		}
		out, err := runGitCmd(t, work, "push", "origin", "main", "main:refs/heads/big")
		if err == nil {
			t.Fatalf("push over the repo limit succeeded:\n%s", out)
		}
		if refExists(t, engine, "refs/heads/big") {
			t.Fatalf("refs/heads/big was created by a rejected push:\n%s", out)
		}
		mainAfter, _ := runGitCmd(t, "", "--git-dir", engine.RepoPath(1), "rev-parse", "refs/heads/main")
		if mainAfter != mainBefore {
			t.Fatalf("refs/heads/main moved from %s to %s on a rejected push", mainBefore, mainAfter)
		}
		// git receive-pack reports the oversized pack in its status
		// output and still exits 0, so OnPush may run here. It changes
		// no refs.
	})

	t.Run("PushLimit 1 still allows a delete-only push", func(t *testing.T) {
		setRepoPushLimit(backend, 1)
		out, err := runGitCmd(t, work, "push", "origin", ":small")
		if err != nil {
			t.Fatalf("delete-only push failed: %v\n%s", err, out)
		}
		if refExists(t, engine, "refs/heads/small") {
			t.Fatal("refs/heads/small still exists after a delete push")
		}
	})

	t.Run("PushLimit 1 rejects a new branch at a commit the server has", func(t *testing.T) {
		// git still sends a pack, empty but with a header and trailer, for
		// any push that is not delete-only, so a full repo cannot even
		// gain a branch.
		setRepoPushLimit(backend, 1)
		out, err := runGitCmd(t, work, "push", "origin", "origin/main:refs/heads/copy")
		if err == nil {
			t.Fatalf("push with PushLimit 1 succeeded:\n%s", out)
		}
		if refExists(t, engine, "refs/heads/copy") {
			t.Fatal("refs/heads/copy was created")
		}
	})
}

// TestRepoPushLimitCapsBody checks that the request body cap follows the
// repo's PushLimit, so a body over it is refused before git runs.
func TestRepoPushLimitCapsBody(t *testing.T) {
	srv, _, _, backend := newLimitsTestServer(t, nil)
	setRepoPushLimit(backend, 1<<10)
	body := bytes.Repeat([]byte("x"), int(receivePackBodyLimit(1<<10))+1)
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/alice/demo.git/git-receive-pack", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth("alice", "pw")
	req.Header.Set("Content-Type", "application/x-git-receive-pack-request")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", resp.StatusCode)
	}
	if len(backend.pushes()) != 0 {
		t.Fatal("OnPush ran for a refused push")
	}
}
