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

// repoCommits are the commits bareRepoCommits creates.
type repoCommits struct {
	base, child, unrelated string
	// merge has parents child and unrelated. afterMerge is a plain commit
	// on top of merge.
	merge, afterMerge string
	// linear is a plain commit on top of child.
	linear string
}

// bareRepoCommits creates a bare repo with commits base -> child -> linear,
// an unrelated commit, and a merge of child and unrelated, and points
// GIT_DIR at it for the test, the way git does when it runs a hook. Only
// refs/heads/existing exists; it points at base.
func bareRepoCommits(t *testing.T) repoCommits {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "repo.git")
	runGit(t, dir, "", "init", "--bare", "-q", dir)
	tree := runGit(t, dir, "", "hash-object", "-t", "tree", "-w", "--stdin")
	var c repoCommits
	c.base = runGit(t, dir, "", "commit-tree", tree, "-m", "base")
	c.child = runGit(t, dir, "", "commit-tree", tree, "-p", c.base, "-m", "child")
	c.linear = runGit(t, dir, "", "commit-tree", tree, "-p", c.child, "-m", "linear")
	c.unrelated = runGit(t, dir, "", "commit-tree", tree, "-m", "unrelated")
	c.merge = runGit(t, dir, "", "commit-tree", tree, "-p", c.child, "-p", c.unrelated, "-m", "merge")
	c.afterMerge = runGit(t, dir, "", "commit-tree", tree, "-p", c.merge, "-m", "after merge")
	runGit(t, dir, "", "update-ref", "refs/heads/existing", c.base)
	t.Setenv("GIT_DIR", dir)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	return c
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
	c := bareRepoCommits(t)
	rules, err := EncodeRules([]Rule{
		{Branch: "main", RestrictDeletions: true, BlockForcePushes: true},
		{Branch: "release/1", RequirePullRequest: true},
		{Branch: "linear", RequireLinearHistory: true},
		{Branch: "locked", RestrictCreations: true, RestrictUpdates: true},
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("fast-forward accepted", func(t *testing.T) {
		code, out := runHook(t, rules, c.base+" "+c.child+" refs/heads/main\n")
		if code != 0 || out != "" {
			t.Fatalf("code=%d stderr=%q", code, out)
		}
	})

	t.Run("force push rejected", func(t *testing.T) {
		code, out := runHook(t, rules, c.child+" "+c.unrelated+" refs/heads/main\n")
		if code != 1 || !strings.Contains(out, `gitly: branch "main" is protected: force pushes are not allowed`) {
			t.Fatalf("code=%d stderr=%q", code, out)
		}
	})

	t.Run("rewind rejected", func(t *testing.T) {
		code, _ := runHook(t, rules, c.child+" "+c.base+" refs/heads/main\n")
		if code != 1 {
			t.Fatalf("code=%d, want 1", code)
		}
	})

	t.Run("linear history", func(t *testing.T) {
		ok := []string{
			c.base + " " + c.linear + " refs/heads/linear\n",
			// Merges already on the branch are not new.
			c.merge + " " + c.afterMerge + " refs/heads/linear\n",
			// A creation from a commit an existing ref already has.
			zero1 + " " + c.base + " refs/heads/linear\n",
			zero1 + " " + c.linear + " refs/heads/linear\n",
		}
		for _, in := range ok {
			if code, out := runHook(t, rules, in); code != 0 || out != "" {
				t.Fatalf("%q: code=%d stderr=%q", in, code, out)
			}
		}
		bad := []string{
			c.base + " " + c.merge + " refs/heads/linear\n",
			c.child + " " + c.afterMerge + " refs/heads/linear\n",
			zero1 + " " + c.afterMerge + " refs/heads/linear\n",
		}
		for _, in := range bad {
			code, out := runHook(t, rules, in)
			if code != 1 || !strings.Contains(out, reasonLinear) {
				t.Fatalf("%q: code=%d stderr=%q", in, code, out)
			}
		}
	})

	t.Run("restricted creation and update", func(t *testing.T) {
		for _, in := range []string{zero1 + " " + c.base + " refs/heads/locked\n", c.base + " " + c.child + " refs/heads/locked\n"} {
			if code, _ := runHook(t, rules, in); code != 1 {
				t.Fatalf("%q: code=%d, want 1", in, code)
			}
		}
		// Deletion is not restricted for this rule.
		if code, out := runHook(t, rules, c.base+" "+zero1+" refs/heads/locked\n"); code != 0 {
			t.Fatalf("delete: code=%d stderr=%q", code, out)
		}
	})

	t.Run("unprotected and tag refs accepted", func(t *testing.T) {
		in := c.child + " " + c.unrelated + " refs/heads/feature\n" +
			c.child + " " + zero1 + " refs/tags/v1\n" +
			zero1 + " " + c.base + " refs/heads/release/2\n" +
			zero1 + " " + c.base + " refs/heads/release/1\n"
		code, out := runHook(t, rules, in)
		if code != 0 || out != "" {
			t.Fatalf("code=%d stderr=%q", code, out)
		}
	})

	t.Run("all violations reported", func(t *testing.T) {
		in := c.child + " " + c.unrelated + " refs/heads/main\n" +
			c.base + " " + zero1 + " refs/heads/main\n" +
			c.base + " " + c.child + " refs/heads/release/1\n"
		code, out := runHook(t, rules, in)
		if code != 1 {
			t.Fatalf("code=%d, want 1", code)
		}
		for _, want := range []string{reasonForcePush, reasonDelete, reasonPullRequest} {
			if !strings.Contains(out, want) {
				t.Fatalf("stderr %q missing %q", out, want)
			}
		}
		if n := strings.Count(out, "gitly: "); n != 3 {
			t.Fatalf("stderr has %d lines, want 3: %q", n, out)
		}
	})

	t.Run("missing object fails closed", func(t *testing.T) {
		missing := strings.Repeat("ab", 20)
		for _, in := range []string{
			c.base + " " + missing + " refs/heads/main\n",
			c.base + " " + missing + " refs/heads/linear\n",
			zero1 + " " + missing + " refs/heads/linear\n",
		} {
			code, out := runHook(t, rules, in)
			if code != 1 || !strings.Contains(out, msgCheckFailed) {
				t.Fatalf("%q: code=%d stderr=%q", in, code, out)
			}
		}
	})
}

// TestRunPreReceiveIgnoresReplaceRefs: anyone who can push can push
// refs/replace/*, and git then reads another commit in place of the real
// one. The checks must look at the real commits.
func TestRunPreReceiveIgnoresReplaceRefs(t *testing.T) {
	const rules = `[{"branch":"main","block_force_pushes":true},{"branch":"linear","require_linear_history":true}]`
	tests := []struct {
		name string
		// commits returns the pushed commit and the one that replaces it.
		commits func(c repoCommits) (pushed, fake string)
		old     func(c repoCommits) string
		ref     string
		want    string
	}{
		{
			name:    "force push disguised as a fast-forward",
			commits: func(c repoCommits) (string, string) { return c.unrelated, c.linear },
			old:     func(c repoCommits) string { return c.child },
			ref:     "refs/heads/main",
			want:    reasonForcePush,
		},
		{
			name:    "update that hides a merge commit",
			commits: func(c repoCommits) (string, string) { return c.merge, c.linear },
			old:     func(c repoCommits) string { return c.child },
			ref:     "refs/heads/linear",
			want:    reasonLinear,
		},
		{
			name:    "creation that hides a merge commit",
			commits: func(c repoCommits) (string, string) { return c.merge, c.linear },
			old:     func(repoCommits) string { return zero1 },
			ref:     "refs/heads/linear",
			want:    reasonLinear,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := bareRepoCommits(t)
			pushed, fake := tt.commits(c)
			runGit(t, os.Getenv("GIT_DIR"), "", "update-ref", "refs/replace/"+pushed, fake)
			code, out := runHook(t, rules, tt.old(c)+" "+pushed+" "+tt.ref+"\n")
			if code != 1 || !strings.Contains(out, tt.want) {
				t.Fatalf("code=%d stderr=%q, want 1 and %q", code, out, tt.want)
			}
		})
	}
}

func TestRunPreReceiveEnv(t *testing.T) {
	line := sha1A + " " + zero1 + " refs/heads/main\n"

	if code, out := runHook(t, "", line); code != 0 || out != "" {
		t.Fatalf("unset env: code=%d stderr=%q", code, out)
	}
	for _, bad := range []string{
		"not json",
		"null",
		`[{"branch":"refs/heads/main","restrict_deletions":true}]`,
		`[{"branch":"main","restrict_deletions":true}]x`,
		`[{"branch":"main"}]`,
		`[{"branch":"ma*","restrict_deletions":true}]`,
	} {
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
	rules := `[{"branch":"main","restrict_deletions":true}]`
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

func TestGitHistoryRejectsNonHex(t *testing.T) {
	ctx := context.Background()
	for _, id := range []string{"", "--help", "HEAD", "--all", strings.Repeat("A", 40), sha1A + ".." + sha1B} {
		if _, err := gitIsAncestor(ctx, id, sha1B); err == nil {
			t.Errorf("gitIsAncestor(%q, _) = nil error", id)
		}
		if _, err := gitIsAncestor(ctx, sha1A, id); err == nil {
			t.Errorf("gitIsAncestor(_, %q) = nil error", id)
		}
		if _, err := gitHasMergeCommits(ctx, id, sha1B); err == nil {
			t.Errorf("gitHasMergeCommits(%q, _) = nil error", id)
		}
		if _, err := gitHasMergeCommits(ctx, sha1A, id); err == nil {
			t.Errorf("gitHasMergeCommits(_, %q) = nil error", id)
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
