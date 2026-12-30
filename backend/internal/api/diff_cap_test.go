package api_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The commit, compare, and PR diff routes report patch_truncated. A patch
// over the engine's patch cap comes back empty with patch_truncated true,
// while files still lists every file. A file list over its backstop cap is
// a 422.
func TestDiffRoutesReportPatchTruncated(t *testing.T) {
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")

	resp, data := boss.do(http.MethodPost, "/api/v1/repos", map[string]any{
		"name":        "huge",
		"is_private":  false,
		"init_readme": true,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create repo: %d %s", resp.StatusCode, data)
	}

	workDir := t.TempDir()
	remote := strings.Replace(env.srv.URL, "http://", "http://boss:"+boss.gitToken()+"@", 1) + "/boss/huge.git"
	runGitCmd(t, workDir, "clone", remote, "repo")
	repoDir := filepath.Join(workDir, "repo")

	// main gets a small commit; the "big" branch adds about 8 KB of text.
	if err := os.WriteFile(filepath.Join(repoDir, "small.txt"), []byte("tiny\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repoDir, "add", "small.txt")
	runGitCmd(t, repoDir, "commit", "-m", "Add small.txt")
	runGitCmd(t, repoDir, "push", "origin", "main")
	runGitCmd(t, repoDir, "checkout", "-b", "big")
	big := strings.Repeat("this line makes the patch large enough\n", 200)
	if err := os.WriteFile(filepath.Join(repoDir, "big.txt"), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repoDir, "add", "big.txt")
	runGitCmd(t, repoDir, "commit", "-m", "Add big.txt")
	runGitCmd(t, repoDir, "push", "origin", "big")

	resp, data = boss.do(http.MethodPost, "/api/v1/repos/boss/huge/pulls", map[string]any{
		"title": "Big change", "base_branch": "main", "head_branch": "big",
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create PR: %d %s", resp.StatusCode, data)
	}

	get := func(path string) map[string]any {
		t.Helper()
		resp, data := boss.do(http.MethodGet, path, nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: %d %s", path, resp.StatusCode, data)
		}
		return decodeMap(t, data)
	}
	check := func(name string, body map[string]any, wantTruncated bool, wantPatch string) {
		t.Helper()
		truncated, ok := body["patch_truncated"].(bool)
		if !ok {
			t.Fatalf("%s: patch_truncated missing or not a bool: %v", name, body["patch_truncated"])
		}
		patch, _ := body["patch"].(string)
		files, _ := body["files"].([]any)
		if truncated != wantTruncated || len(files) != 1 {
			t.Fatalf("%s: patch_truncated=%v files=%d, want %v and 1", name, truncated, len(files), wantTruncated)
		}
		if wantTruncated && patch != "" {
			t.Fatalf("%s: truncated patch has %d bytes, want 0", name, len(patch))
		}
		if !wantTruncated && !strings.Contains(patch, wantPatch) {
			t.Fatalf("%s: patch %q does not contain %q", name, patch, wantPatch)
		}
	}

	// Default caps: every route returns the full patch.
	check("commit main", get("/api/v1/repos/boss/huge/commits/main"), false, "+tiny")
	check("commit big", get("/api/v1/repos/boss/huge/commits/big"), false, "+this line")
	check("compare", get("/api/v1/repos/boss/huge/compare?base=main&head=big"), false, "+this line")
	check("pr diff", get("/api/v1/repos/boss/huge/pulls/1/diff"), false, "+this line")

	// A 4 KiB patch cap: the big diff is dropped, the small one is not.
	env.engine.SetDiffLimits(4096, 0)
	check("capped commit main", get("/api/v1/repos/boss/huge/commits/main"), false, "+tiny")
	check("capped commit big", get("/api/v1/repos/boss/huge/commits/big"), true, "")
	check("capped compare", get("/api/v1/repos/boss/huge/compare?base=main&head=big"), true, "")
	check("capped pr diff", get("/api/v1/repos/boss/huge/pulls/1/diff"), true, "")

	// A file list over its backstop cap is a 422, not a 500.
	env.engine.SetDiffLimits(0, 8)
	resp, data = boss.do(http.MethodGet, "/api/v1/repos/boss/huge/commits/big", nil, nil)
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(data), "too large") {
		t.Fatalf("file list over cap: %d %s, want 422", resp.StatusCode, data)
	}
}
