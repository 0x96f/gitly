package gitssh

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gitly/internal/protect"
)

// setSSHRepoPushRules changes the rules and hooks dir the mock backend
// returns to writers of alice/demo.
func setSSHRepoPushRules(b *mockSSHBackend, rules []protect.Rule, hooksDir string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.repos["alice/demo"].pushRules = rules
	b.repos["alice/demo"].hooksDir = hooksDir
}

// sshPushEnv is a test server with alice/demo cloned into work by user 1.
type sshPushEnv struct {
	backend *mockSSHBackend
	addr    string
	keyPath string
	port    int
	work    string
}

// newSSHPushEnv starts the server and clones the repo. A tweak can change the
// server before it serves.
func newSSHPushEnv(t *testing.T, rules []protect.Rule, hooksDir string, tweak ...func(*Server)) *sshPushEnv {
	t.Helper()
	keyPath, _, fp := generateTestClientKey(t)
	backend := newMockSSHBackend()
	backend.addKey(fp, 1)
	addr := startRevocationTestServer(t, backend, func(s *Server) {
		for _, f := range tweak {
			f(s)
		}
	})
	setSSHRepoPushRules(backend, rules, hooksDir)
	_, portStr, _ := net.SplitHostPort(addr)
	port, _ := strconv.Atoi(portStr)
	e := &sshPushEnv{backend: backend, addr: addr, keyPath: keyPath, port: port, work: filepath.Join(t.TempDir(), "work")}
	if out, err := runGitWithSSH(t, "", keyPath, port, "clone", "ssh://git@"+addr+"/alice/demo.git", e.work); err != nil {
		t.Fatalf("clone: %v\n%s", err, out)
	}
	return e
}

func (e *sshPushEnv) git(t *testing.T, args ...string) (string, error) {
	t.Helper()
	return runGitWithSSH(t, e.work, e.keyPath, e.port, args...)
}

// remoteRef returns the SHA of ref on the server, or "" if it is missing.
func (e *sshPushEnv) remoteRef(t *testing.T, ref string) string {
	t.Helper()
	out, err := e.git(t, "ls-remote", "origin", ref)
	if err != nil {
		t.Fatalf("ls-remote: %v\n%s", err, out)
	}
	// The output also holds ssh's warnings, so look for the ref's line.
	for _, line := range strings.Split(out, "\n") {
		if sha, name, ok := strings.Cut(line, "\t"); ok && name == ref {
			return sha
		}
	}
	return ""
}

// amend rewrites the last commit, so pushing it is a force push.
func (e *sshPushEnv) amend(t *testing.T) {
	t.Helper()
	if out, err := e.git(t, "commit", "--amend", "-m", "rewritten history"); err != nil {
		t.Fatalf("amend: %v\n%s", err, out)
	}
}

func installTestHook(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := protect.InstallHook(dir); err != nil {
		t.Fatalf("InstallHook: %v", err)
	}
	return dir
}

// TestProtectedBranchPushSSH pushes over SSH with real git to a repo whose
// main branch is protected.
func TestProtectedBranchPushSSH(t *testing.T) {
	e := newSSHPushEnv(t, []protect.Rule{{Branch: "main", RestrictDeletions: true, BlockForcePushes: true}, {Branch: "stable", RestrictDeletions: true, BlockForcePushes: true}}, installTestHook(t))

	before := e.remoteRef(t, "refs/heads/main")
	e.amend(t)
	out, err := e.git(t, "push", "--force", "origin", "main")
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
	if got := e.remoteRef(t, "refs/heads/main"); got != before {
		t.Fatalf("main moved from %s to %s after a rejected push", before, got)
	}

	// Git itself refuses to delete the default branch, so delete another
	// protected branch. Creating it is allowed.
	if out, err := e.git(t, "push", "origin", "origin/main:refs/heads/stable"); err != nil {
		t.Fatalf("create stable: %v\n%s", err, out)
	}
	stable := e.remoteRef(t, "refs/heads/stable")
	out, err = e.git(t, "push", "origin", ":stable")
	if err == nil || !strings.Contains(out, `gitly: branch "stable" is protected: deleting this branch is not allowed`) {
		t.Fatalf("delete of protected stable was not rejected (err %v):\n%s", err, out)
	}
	if got := e.remoteRef(t, "refs/heads/stable"); got != stable || got == "" {
		t.Fatalf("stable = %q after a rejected delete, want %s", got, stable)
	}

	// A fast-forward is allowed.
	if out, err := e.git(t, "reset", "-q", "--hard", "origin/main"); err != nil {
		t.Fatalf("reset: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(e.work, "ff.txt"), []byte("ff\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := e.git(t, "add", "ff.txt"); err != nil {
		t.Fatalf("add: %v\n%s", err, out)
	}
	if out, err := e.git(t, "commit", "-m", "ff"); err != nil {
		t.Fatalf("commit: %v\n%s", err, out)
	}
	if out, err := e.git(t, "push", "origin", "main"); err != nil {
		t.Fatalf("fast-forward push failed: %v\n%s", err, out)
	}
	if got := e.remoteRef(t, "refs/heads/main"); got == before {
		t.Fatal("main did not move after a fast-forward push")
	}
}

// TestSSHProtectedPushWithoutHooksDirFailsClosed: when rules apply but the
// backend gave no usable hooks dir, the push is refused before git runs.
func TestSSHProtectedPushWithoutHooksDirFailsClosed(t *testing.T) {
	for _, hooksDir := range []string{"", "relative/hooks"} {
		t.Run("hooks dir "+hooksDir, func(t *testing.T) {
			e := newSSHPushEnv(t, []protect.Rule{{Branch: "main", RestrictDeletions: true, BlockForcePushes: true}}, hooksDir)
			before := e.remoteRef(t, "refs/heads/main")
			e.amend(t)
			out, err := e.git(t, "push", "--force", "origin", "main", "main:refs/heads/other")
			if err == nil {
				t.Fatalf("push with rules and no hooks dir succeeded:\n%s", out)
			}
			if !strings.Contains(out, "ERROR: internal server error") {
				t.Fatalf("push output lacks the server error:\n%s", out)
			}
			if got := e.remoteRef(t, "refs/heads/main"); got != before {
				t.Fatalf("main moved from %s to %s", before, got)
			}
			if got := e.remoteRef(t, "refs/heads/other"); got != "" {
				t.Fatalf("refs/heads/other was created: %s", got)
			}
			if p := e.backend.pushes(); len(p) != 0 {
				t.Fatalf("OnPush ran for a refused push: %v", p)
			}
		})
	}
}

// TestSSHEnvCannotOverrideRules: a client cannot set GITLYHOOK_RULES or
// GIT_DIR with an SSH env request. The server refuses the request, and a
// push from a client that sends them is still checked against its rules.
func TestSSHEnvCannotOverrideRules(t *testing.T) {
	e := newSSHPushEnv(t, []protect.Rule{{Branch: "main", RestrictDeletions: true, BlockForcePushes: true}}, installTestHook(t))

	_, signer, fp := generateTestClientKey(t)
	e.backend.addKey(fp, 1)
	client := dialAs(t, e.addr, signer)
	for _, name := range []string{protect.EnvRules, "GIT_DIR", "GIT_CONFIG_PARAMETERS"} {
		sess, err := client.NewSession()
		if err != nil {
			t.Fatalf("new session: %v", err)
		}
		if err := sess.Setenv(name, "[]"); err == nil {
			t.Errorf("env request for %s was accepted", name)
		}
		_ = sess.Close()
	}

	// OpenSSH sends SetEnv values as env requests without asking for a
	// reply, so the push goes ahead and must still be checked.
	before := e.remoteRef(t, "refs/heads/main")
	e.amend(t)
	sshCmd := fmt.Sprintf("ssh -i %s -p %d -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o IdentitiesOnly=yes -o BatchMode=yes"+
		" '-oSetEnv=%s=[]' '-oSetEnv=GIT_DIR=/nonexistent'", e.keyPath, e.port, protect.EnvRules)
	cmd := exec.Command("git", "push", "--force", "origin", "main")
	cmd.Dir = e.work
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + t.TempDir(),
		"GIT_SSH_COMMAND=" + sshCmd,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"LC_ALL=C",
	}
	outB, err := cmd.CombinedOutput()
	out := string(outB)
	if err == nil || !strings.Contains(out, "force pushes are not allowed") {
		t.Fatalf("force push with client env was not rejected by the hook (err %v):\n%s", err, out)
	}
	if got := e.remoteRef(t, "refs/heads/main"); got != before {
		t.Fatalf("main moved from %s to %s", before, got)
	}
}

// TestSSHGitEnvIgnoresServerEnv: the git child's environment is built from
// scratch, so GITLYHOOK_RULES or GIT_DIR in the server's environment never
// reaches git or the hook. Only the rules of the push are added.
func TestSSHGitEnvIgnoresServerEnv(t *testing.T) {
	t.Setenv(protect.EnvRules, "[]")
	t.Setenv("GIT_DIR", "/nonexistent")

	env := gitEnv("version=2")
	for _, kv := range env {
		if strings.HasPrefix(kv, protect.EnvRules+"=") || strings.HasPrefix(kv, "GIT_DIR=") {
			t.Fatalf("gitEnv leaked %q from the server env: %v", kv, env)
		}
	}

	if !slices.Contains(env, "GIT_NO_REPLACE_OBJECTS=1") {
		t.Fatalf("gitEnv does not turn off replace refs: %v", env)
	}

	args, out, err := preReceiveHook(nil, "/hooks", env)
	if err != nil || args != nil || !slices.Equal(out, env) {
		t.Fatalf("no rules: args %v, env %v, err %v; want no change", args, out, err)
	}

	rules := []protect.Rule{{Branch: "release/1", RequireLinearHistory: true, RestrictCreations: true}}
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
}

// TestLinearHistoryPushSSH: the hook finds a pushed merge commit over SSH
// too, where the pushed objects are still in quarantine.
func TestLinearHistoryPushSSH(t *testing.T) {
	e := newSSHPushEnv(t, []protect.Rule{{Branch: "main", RequireLinearHistory: true}}, installTestHook(t))
	run := func(args ...string) {
		t.Helper()
		if out, err := e.git(t, args...); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	commit := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(e.work, name), []byte(name+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		run("add", name)
		run("commit", "-q", "-m", name)
	}

	before := e.remoteRef(t, "refs/heads/main")
	run("checkout", "-q", "-b", "side")
	commit("side.txt")
	run("checkout", "-q", "main")
	commit("main.txt")
	run("merge", "-q", "--no-ff", "-m", "merge side", "side")
	out, err := e.git(t, "push", "origin", "main")
	if err == nil || !strings.Contains(out, `gitly: branch "main" is protected: merge commits are not allowed; the history must be linear`) {
		t.Fatalf("merge commit push was not rejected (err %v):\n%s", err, out)
	}
	if got := e.remoteRef(t, "refs/heads/main"); got != before {
		t.Fatalf("main moved from %s to %s after a rejected push", before, got)
	}

	// A linear fast-forward is accepted.
	run("reset", "-q", "--hard", "HEAD~1")
	if out, err := e.git(t, "push", "origin", "main"); err != nil {
		t.Fatalf("linear push failed: %v\n%s", err, out)
	}
	if got := e.remoteRef(t, "refs/heads/main"); got == before {
		t.Fatal("main did not move after a linear push")
	}
}
