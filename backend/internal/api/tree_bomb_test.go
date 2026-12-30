package api_test

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// bombGitIn runs git in dir with stdin and returns trimmed stdout.
func bombGitIn(t *testing.T, dir, stdin string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.TempDir(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=Mallory",
		"GIT_AUTHOR_EMAIL=mallory@example.com",
		"GIT_COMMITTER_NAME=Mallory",
		"GIT_COMMITTER_EMAIL=mallory@example.com",
	}
	cmd.Stdin = strings.NewReader(stdin)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

// A user pushes a tree bomb: 10 levels of trees that each point 10 times at
// the tree below, so the commit names 10^10 files with a dozen small
// objects. The repo pages must still load quickly, with language stats left
// out, and without the server buffering the expanded listing.
func TestTreeBombPushKeepsRepoPagesWorking(t *testing.T) {
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")
	// A capped request finishes in well under a second. Without the caps it
	// would run until this timeout, which also cancels git on the server.
	boss.client.Timeout = 30 * time.Second

	resp, data := boss.do(http.MethodPost, "/api/v1/repos", map[string]any{
		"name": "bomb", "is_private": false, "init_readme": false,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create repo: %d %s", resp.StatusCode, data)
	}

	work := t.TempDir()
	bombGitIn(t, work, "", "init", "-q", "--initial-branch=main")
	blob := bombGitIn(t, work, "package bomb\n", "hash-object", "-w", "--stdin")
	readme := bombGitIn(t, work, "# bomb\n", "hash-object", "-w", "--stdin")
	var b strings.Builder
	for i := 0; i < 10; i++ {
		fmt.Fprintf(&b, "100644 blob %s\tf%d.go\n", blob, i)
	}
	tree := bombGitIn(t, work, b.String(), "mktree")
	for level := 0; level < 9; level++ {
		b.Reset()
		for i := 0; i < 10; i++ {
			fmt.Fprintf(&b, "040000 tree %s\td%d\n", tree, i)
		}
		if level == 8 {
			fmt.Fprintf(&b, "100644 blob %s\tREADME.md\n", readme)
		}
		tree = bombGitIn(t, work, b.String(), "mktree")
	}
	commit := bombGitIn(t, work, "bomb\n", "commit-tree", tree)
	remote := strings.Replace(env.srv.URL, "http://", "http://boss:"+boss.gitToken()+"@", 1) + "/boss/bomb.git"
	bombGitIn(t, work, "", "push", remote, commit+":refs/heads/main")

	get := func(path string) map[string]any {
		t.Helper()
		start := time.Now()
		resp, data := boss.do(http.MethodGet, path, nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: %d %s", path, resp.StatusCode, data)
		}
		if elapsed := time.Since(start); elapsed > 10*time.Second {
			t.Errorf("GET %s took %v", path, elapsed)
		}
		return decodeMap(t, data)
	}

	// The overview is the page that lists languages. Run it twice: the
	// second request uses the cached "too large" outcome.
	for i := 0; i < 2; i++ {
		overview := get("/api/v1/repos/boss/bomb/overview")
		if langs, _ := overview["languages"].([]any); len(langs) != 0 {
			t.Fatalf("languages = %v, want empty", langs)
		}
		entries, _ := overview["entries"].([]any)
		if len(entries) != 11 {
			t.Fatalf("overview has %d entries, want 11", len(entries))
		}
		for _, raw := range entries {
			entry, _ := raw.(map[string]any)
			lc, _ := entry["last_commit"].(map[string]any)
			if lc == nil || lc["sha"] != commit {
				t.Fatalf("entry %v last_commit = %v, want %s", entry["name"], lc, commit)
			}
		}
		if readme, _ := overview["readme"].(map[string]any); readme == nil || readme["content"] != "# bomb\n" {
			t.Fatalf("readme = %v", overview["readme"])
		}
	}

	if tree := get("/api/v1/repos/boss/bomb/tree?ref=main&path=d4/d2"); len(tree["entries"].([]any)) != 10 {
		t.Fatalf("tree d4/d2 = %v", tree["entries"])
	}
	if commits := get("/api/v1/repos/boss/bomb/commits?ref=main"); len(commits["commits"].([]any)) != 1 {
		t.Fatalf("commits = %v", commits["commits"])
	}

	// An archive would never end, so it is refused before it starts.
	resp, data = boss.do(http.MethodGet, "/api/v1/repos/boss/bomb/archive/main?format=zip", nil, nil)
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(data), "too many files") {
		t.Fatalf("archive: %d %s, want 422", resp.StatusCode, data)
	}
}
