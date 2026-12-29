package githttp

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gitly/internal/git"
	"gitly/internal/protect"
)

// setRepoPushRules changes the rules and hooks dir the mock backend returns
// to writers of alice/demo.
func setRepoPushRules(b *mockBackend, rules []protect.Rule, hooksDir string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.repos["alice/demo"].pushRules = rules
	b.repos["alice/demo"].hooksDir = hooksDir
}

// installTestHook installs the pre-receive hook (this test binary, see
// TestMain) in a new temp dir and returns the dir.
func installTestHook(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := protect.InstallHook(dir); err != nil {
		t.Fatalf("InstallHook: %v", err)
	}
	return dir
}

// serverRef returns the SHA of ref in alice/demo, or "" if it is missing.
func serverRef(t *testing.T, engine *git.Engine, ref string) string {
	t.Helper()
	out, err := runGitCmd(t, "", "--git-dir", engine.RepoPath(1), "rev-parse", "--verify", "--quiet", ref)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// cloneDemo clones alice/demo as alice and returns the work dir.
func cloneDemo(t *testing.T, srvURL string) string {
	t.Helper()
	work := filepath.Join(t.TempDir(), "work")
	if out, err := runGitCmd(t, "", "clone", authURL(t, srvURL, "alice", "pw", "/alice/demo.git"), work); err != nil {
		t.Fatalf("clone: %v\n%s", err, out)
	}
	return work
}

// amendHead rewrites the last commit of the work dir, so pushing it is a
// force push.
func amendHead(t *testing.T, work string) {
	t.Helper()
	if out, err := runGitCmd(t, work, "commit", "--amend", "-m", "rewritten history"); err != nil {
		t.Fatalf("amend: %v\n%s", err, out)
	}
}

// TestProtectedBranchPushHTTP pushes over Smart HTTP with real git to a
// repo whose main branch is protected.
func TestProtectedBranchPushHTTP(t *testing.T) {
	srv, _, engine, backend := newLimitsTestServer(t, nil)
	setRepoPushRules(backend, []protect.Rule{{Branch: "main", RestrictDeletions: true, BlockForcePushes: true}, {Branch: "stable", RestrictDeletions: true, BlockForcePushes: true}}, installTestHook(t))
	work := cloneDemo(t, srv.URL)

	t.Run("force push is rejected", func(t *testing.T) {
		before := serverRef(t, engine, "refs/heads/main")
		amendHead(t, work)
		out, err := runGitCmd(t, work, "push", "--force", "origin", "main")
		if err == nil {
			t.Fatalf("force push to protected main succeeded:\n%s", out)
		}
		for _, want := range []string{
			`gitly: branch "main" is protected: force pushes are not allowed`,
			"pre-receive hook declined",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("push output lacks %q:\n%s", want, out)
			}
		}
		if got := serverRef(t, engine, "refs/heads/main"); got != before {
			t.Fatalf("main moved from %s to %s after a rejected push", before, got)
		}
		if out, err := runGitCmd(t, work, "reset", "-q", "--hard", "origin/main"); err != nil {
			t.Fatalf("reset: %v\n%s", err, out)
		}
	})

	t.Run("fast-forward push works", func(t *testing.T) {
		commitFile(t, work, "ff.txt", "ff\n", "fast-forward")
		if out, err := runGitCmd(t, work, "push", "origin", "main"); err != nil {
			t.Fatalf("fast-forward push failed: %v\n%s", err, out)
		}
		head, _ := runGitCmd(t, work, "rev-parse", "HEAD")
		if got := serverRef(t, engine, "refs/heads/main"); got != strings.TrimSpace(head) {
			t.Fatalf("main = %s after fast-forward, want %s", got, head)
		}
	})

	t.Run("delete is rejected", func(t *testing.T) {
		// Git itself refuses to delete the default branch, so use another
		// protected branch. Creating it is allowed.
		if out, err := runGitCmd(t, work, "push", "origin", "main:refs/heads/stable"); err != nil {
			t.Fatalf("create stable: %v\n%s", err, out)
		}
		before := serverRef(t, engine, "refs/heads/stable")
		out, err := runGitCmd(t, work, "push", "origin", ":stable")
		if err == nil {
			t.Fatalf("delete of protected stable succeeded:\n%s", out)
		}
		if !strings.Contains(out, `gitly: branch "stable" is protected: deleting this branch is not allowed`) {
			t.Fatalf("push output lacks the delete violation:\n%s", out)
		}
		if got := serverRef(t, engine, "refs/heads/stable"); got != before {
			t.Fatalf("stable changed from %s to %q after a rejected delete", before, got)
		}
	})

	t.Run("unprotected branch can be force pushed", func(t *testing.T) {
		if out, err := runGitCmd(t, work, "push", "origin", "main:refs/heads/feature"); err != nil {
			t.Fatalf("create feature: %v\n%s", err, out)
		}
		if out, err := runGitCmd(t, work, "push", "--force", "origin", "main~1:refs/heads/feature"); err != nil {
			t.Fatalf("force push to unprotected feature failed: %v\n%s", err, out)
		}
	})
}

// TestProtectedPushWithoutHooksDirFailsClosed: when rules apply but the
// backend gave no usable hooks dir, the push is refused before git runs,
// rather than run without protection.
func TestProtectedPushWithoutHooksDirFailsClosed(t *testing.T) {
	for _, hooksDir := range []string{"", "relative/hooks"} {
		t.Run("hooks dir "+hooksDir, func(t *testing.T) {
			srv, _, engine, backend := newLimitsTestServer(t, nil)
			setRepoPushRules(backend, []protect.Rule{{Branch: "main", RestrictDeletions: true, BlockForcePushes: true}}, hooksDir)
			// A fetch does not run the hook, so it still works.
			work := cloneDemo(t, srv.URL)

			before := serverRef(t, engine, "refs/heads/main")
			amendHead(t, work)
			out, err := runGitCmd(t, work, "push", "--force", "origin", "main", "main:refs/heads/other")
			if err == nil {
				t.Fatalf("push with rules and no hooks dir succeeded:\n%s", out)
			}
			if !strings.Contains(out, "500") {
				t.Fatalf("push output lacks HTTP 500:\n%s", out)
			}
			if got := serverRef(t, engine, "refs/heads/main"); got != before {
				t.Fatalf("main moved from %s to %s", before, got)
			}
			if got := serverRef(t, engine, "refs/heads/other"); got != "" {
				t.Fatalf("refs/heads/other was created: %s", got)
			}
			if p := backend.pushes(); len(p) != 0 {
				t.Fatalf("OnPush ran for a refused push: %v", p)
			}
		})
	}
}

// TestGitEnvIgnoresServerEnv: the git child's environment is built from
// scratch, so a GITLYHOOK_RULES or GIT_DIR in the server's own environment
// never reaches git or the hook. Only the rules of the push are added.
func TestGitEnvIgnoresServerEnv(t *testing.T) {
	t.Setenv(protect.EnvRules, "[]")
	t.Setenv("GIT_DIR", "/nonexistent")

	env := gitEnv("version=2")
	for _, kv := range env {
		if strings.HasPrefix(kv, protect.EnvRules+"=") || strings.HasPrefix(kv, "GIT_DIR=") {
			t.Fatalf("gitEnv leaked %q from the server env: %v", kv, env)
		}
	}

	args, out, err := preReceiveHook(nil, "/hooks", env)
	if err != nil || args != nil || !slices.Equal(out, env) {
		t.Fatalf("no rules: args %v, env %v, err %v; want no change", args, out, err)
	}

	rules := []protect.Rule{{Branch: "main", RequirePullRequest: true}}
	args, out, err = preReceiveHook(rules, "/hooks", env)
	if err != nil {
		t.Fatalf("preReceiveHook: %v", err)
	}
	if !slices.Equal(args, []string{"-c", "core.hooksPath=/hooks"}) {
		t.Fatalf("args = %v", args)
	}
	want, _ := protect.EncodeRules(rules)
	var got []string
	for _, kv := range out {
		if v, ok := strings.CutPrefix(kv, protect.EnvRules+"="); ok {
			got = append(got, v)
		}
	}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("%s entries = %q, want exactly [%q]", protect.EnvRules, got, want)
	}
	if len(env) != len(out)-1 {
		t.Fatalf("preReceiveHook changed the input env: %v", env)
	}
}

// TestServerEnvRulesDoNotWeakenProtection: an empty rule list in the
// server's environment does not replace the pusher's rules.
func TestServerEnvRulesDoNotWeakenProtection(t *testing.T) {
	t.Setenv(protect.EnvRules, "[]")
	srv, _, engine, backend := newLimitsTestServer(t, nil)
	setRepoPushRules(backend, []protect.Rule{{Branch: "main", RestrictDeletions: true, BlockForcePushes: true}}, installTestHook(t))
	work := cloneDemo(t, srv.URL)

	before := serverRef(t, engine, "refs/heads/main")
	amendHead(t, work)
	out, err := runGitCmd(t, work, "push", "--force", "origin", "main")
	if err == nil || !strings.Contains(out, "force pushes are not allowed") {
		t.Fatalf("force push was not rejected by the hook (err %v):\n%s", err, out)
	}
	if got := serverRef(t, engine, "refs/heads/main"); got != before {
		t.Fatalf("main moved from %s to %s", before, got)
	}
}
