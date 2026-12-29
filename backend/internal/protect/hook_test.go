package protect

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// testGitEnv keeps the user's git config out of test git commands.
func testGitEnv(gitDir string) []string {
	return append(os.Environ(),
		"GIT_DIR="+gitDir,
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
}

func runGit(t *testing.T, gitDir, stdin string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Env = testGitEnv(gitDir)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// bareRepoCommits creates a bare repo with commits base -> child, plus an
// unrelated commit, and points GIT_DIR at it for the test, the way git does
// when it runs a hook.
func bareRepoCommits(t *testing.T) (base, child, unrelated string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "repo.git")
	runGit(t, dir, "", "init", "--bare", "-q", dir)
	tree := runGit(t, dir, "", "hash-object", "-t", "tree", "-w", "--stdin")
	base = runGit(t, dir, "", "commit-tree", tree, "-m", "base")
	child = runGit(t, dir, "", "commit-tree", tree, "-p", base, "-m", "child")
	unrelated = runGit(t, dir, "", "commit-tree", tree, "-m", "unrelated")
	t.Setenv("GIT_DIR", dir)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	return base, child, unrelated
}

func envWith(rules string) func(string) string {
	return func(k string) string {
		if k == EnvRules {
			return rules
		}
		return ""
	}
}

func runHook(t *testing.T, rules, stdin string) (int, string) {
	t.Helper()
	var stderr bytes.Buffer
	code := RunPreReceive(context.Background(), strings.NewReader(stdin), &stderr, envWith(rules))
	return code, stderr.String()
}

func TestRunPreReceiveRealRepo(t *testing.T) {
	base, child, unrelated := bareRepoCommits(t)
	rules, err := EncodeRules([]Rule{{Pattern: "main"}, {Pattern: "release/*", RequirePullRequest: true}})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("fast-forward accepted", func(t *testing.T) {
		code, out := runHook(t, rules, base+" "+child+" refs/heads/main\n")
		if code != 0 || out != "" {
			t.Fatalf("code=%d stderr=%q", code, out)
		}
	})

	t.Run("force push rejected", func(t *testing.T) {
		code, out := runHook(t, rules, child+" "+unrelated+" refs/heads/main\n")
		if code != 1 || !strings.Contains(out, "gitly: branch \"main\" is protected by rule \"main\": force pushes are not allowed") {
			t.Fatalf("code=%d stderr=%q", code, out)
		}
	})

	t.Run("rewind rejected", func(t *testing.T) {
		code, _ := runHook(t, rules, child+" "+base+" refs/heads/main\n")
		if code != 1 {
			t.Fatalf("code=%d, want 1", code)
		}
	})

	t.Run("unprotected and tag refs accepted", func(t *testing.T) {
		in := child + " " + unrelated + " refs/heads/feature\n" +
			child + " " + zero1 + " refs/tags/v1\n" +
			zero1 + " " + base + " refs/heads/release/2\n"
		code, out := runHook(t, rules, in)
		if code != 0 || out != "" {
			t.Fatalf("code=%d stderr=%q", code, out)
		}
	})

	t.Run("all violations reported", func(t *testing.T) {
		in := base + " " + child + " refs/heads/main\n" +
			base + " " + zero1 + " refs/heads/main\n" +
			base + " " + child + " refs/heads/release/1\n"
		code, out := runHook(t, rules, in)
		if code != 1 {
			t.Fatalf("code=%d, want 1", code)
		}
		for _, want := range []string{reasonDelete, reasonPullRequest} {
			if !strings.Contains(out, want) {
				t.Fatalf("stderr %q missing %q", out, want)
			}
		}
		if n := strings.Count(out, "gitly: "); n != 2 {
			t.Fatalf("stderr has %d lines, want 2: %q", n, out)
		}
	})

	t.Run("missing object fails closed", func(t *testing.T) {
		missing := strings.Repeat("ab", 20)
		code, out := runHook(t, rules, base+" "+missing+" refs/heads/main\n")
		if code != 1 || !strings.Contains(out, msgCheckFailed) {
			t.Fatalf("code=%d stderr=%q", code, out)
		}
	})
}

func TestRunPreReceiveEnv(t *testing.T) {
	line := sha1A + " " + zero1 + " refs/heads/main\n"

	if code, out := runHook(t, "", line); code != 0 || out != "" {
		t.Fatalf("unset env: code=%d stderr=%q", code, out)
	}
	for _, bad := range []string{"not json", "null", `[{"pattern":"refs/heads/main"}]`, `[{"pattern":"main"}]x`} {
		code, out := runHook(t, bad, line)
		if code != 1 || strings.TrimSpace(out) != msgRulesUnreadable {
			t.Fatalf("env %q: code=%d stderr=%q", bad, code, out)
		}
	}
	// An empty rule list protects nothing.
	if code, out := runHook(t, "[]", line); code != 0 || out != "" {
		t.Fatalf("empty rules: code=%d stderr=%q", code, out)
	}
}

func TestRunPreReceiveMalformedStdin(t *testing.T) {
	rules := `[{"pattern":"main"}]`
	bad := map[string]string{
		"two fields":       sha1A + " refs/heads/main\n",
		"four fields":      sha1A + " " + sha1B + " refs/heads/main extra\n",
		"double space":     sha1A + "  " + sha1B + " refs/heads/main\n",
		"empty line":       "\n",
		"empty ref":        sha1A + " " + sha1B + " \n",
		"short id":         "abc " + sha1B + " refs/heads/main\n",
		"option injection": "--output=/tmp/x " + sha1B + " refs/heads/main\n",
		"uppercase hex":    strings.ToUpper(sha1A[:39]) + "A " + sha1B + " refs/heads/main\n",
		"non hex":          strings.Repeat("g", 40) + " " + sha1B + " refs/heads/main\n",
		"long line":        sha1A + " " + sha1B + " refs/heads/" + strings.Repeat("a", 5000) + "\n",
		"too many lines":   strings.Repeat(sha1A+" "+sha1B+" refs/tags/x\n", maxHookLines+1),
	}
	for name, in := range bad {
		code, out := runHook(t, rules, in)
		if code != 1 || strings.TrimSpace(out) != msgCheckFailed {
			t.Errorf("%s: code=%d stderr=%q", name, code, out)
		}
	}

	// Empty stdin is a push with nothing to check.
	if code, out := runHook(t, rules, ""); code != 0 || out != "" {
		t.Fatalf("empty stdin: code=%d stderr=%q", code, out)
	}
	// Exactly the line limit is still fine. Tag refs never reach git.
	if code, out := runHook(t, rules, strings.Repeat(sha1A+" "+sha1B+" refs/tags/x\n", maxHookLines)); code != 0 {
		t.Fatalf("line limit: code=%d stderr=%q", code, out)
	}
}

func TestGitIsAncestorRejectsNonHex(t *testing.T) {
	for _, id := range []string{"", "--help", "HEAD", strings.Repeat("A", 40)} {
		if _, err := gitIsAncestor(context.Background(), id, sha1B); err == nil {
			t.Errorf("gitIsAncestor(%q) = nil error", id)
		}
	}
}

func TestInstallHook(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(exe)
	if err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(t.TempDir(), "hooks", "nested")
	hook := filepath.Join(dir, HookName)
	checkLink := func() {
		t.Helper()
		got, err := os.Readlink(hook)
		if err != nil {
			t.Fatalf("readlink: %v", err)
		}
		if got != want {
			t.Fatalf("hook -> %q, want %q", got, want)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 {
			t.Fatalf("hook dir has %d entries, want 1 (temp link left behind?)", len(entries))
		}
	}

	if err := InstallHook(dir); err != nil {
		t.Fatalf("install: %v", err)
	}
	checkLink()

	// Installing again replaces the existing link.
	if err := InstallHook(dir); err != nil {
		t.Fatalf("reinstall: %v", err)
	}
	checkLink()

	// A regular file in the way is replaced.
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := InstallHook(dir); err != nil {
		t.Fatalf("install over file: %v", err)
	}
	checkLink()

	// A symlink to somewhere else is replaced.
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/bin/sh", hook); err != nil {
		t.Fatal(err)
	}
	if err := InstallHook(dir); err != nil {
		t.Fatalf("install over other link: %v", err)
	}
	checkLink()

	// A non-empty directory in the way is replaced.
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(hook, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := InstallHook(dir); err != nil {
		t.Fatalf("install over dir: %v", err)
	}
	checkLink()
}

func TestIsHookInvocation(t *testing.T) {
	cases := map[string]bool{
		"pre-receive":                    true,
		"/data/hooks/pre-receive":        true,
		"hooks/pre-receive":              true,
		"gitly":                          false,
		"/usr/local/bin/gitly":           false,
		"/data/hooks/pre-receive.sample": false,
		"/data/pre-receive/gitly":        false,
		"":                               false,
	}
	for argv0, want := range cases {
		if got := IsHookInvocation(argv0); got != want {
			t.Errorf("IsHookInvocation(%q) = %v, want %v", argv0, got, want)
		}
	}
}
