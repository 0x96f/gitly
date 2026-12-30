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

	// max_patch_bytes lowers the cap for one request.
	routes := map[string]string{
		"commit":  "/api/v1/repos/boss/huge/commits/big",
		"pr diff": "/api/v1/repos/boss/huge/pulls/1/diff",
	}
	checkStats := func(name string, body map[string]any) {
		t.Helper()
		file, _ := body["files"].([]any)[0].(map[string]any)
		if file["path"] != "big.txt" || file["additions"] != float64(200) {
			t.Fatalf("%s: file = %v, want big.txt with 200 additions", name, file)
		}
	}
	for name, path := range routes {
		over := get(path + "?max_patch_bytes=4096")
		check(name+" over max_patch_bytes", over, true, "")
		checkStats(name, over)
		check(name+" under max_patch_bytes", get(path+"?max_patch_bytes=1048576"), false, "+this line")
	}

	// The PR detail and update routes ask git for no patch. They still
	// report the commits and mergeability.
	detail := get("/api/v1/repos/boss/huge/pulls/1")
	commits, _ := detail["commits"].([]any)
	pull, _ := detail["pull"].(map[string]any)
	if len(commits) != 1 || pull["mergeable"] != true {
		t.Fatalf("pr detail: commits=%d mergeable=%v, want 1 and true", len(commits), pull["mergeable"])
	}
	if commit, _ := commits[0].(map[string]any); commit["subject"] != "Add big.txt" {
		t.Fatalf("pr detail: commit = %v", commit)
	}
	resp, data = boss.do(http.MethodPatch, "/api/v1/repos/boss/huge/pulls/1", map[string]any{"title": "Bigger change"}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update PR: %d %s", resp.StatusCode, data)
	}
	if updated, _ := decodeMap(t, data)["pull"].(map[string]any); updated["mergeable"] != true {
		t.Fatalf("update PR: mergeable=%v, want true", updated["mergeable"])
	}

	// A 4 KiB patch cap: the big diff is dropped, the small one is not.
	env.engine.SetDiffLimits(4096, 0)
	check("capped commit main", get("/api/v1/repos/boss/huge/commits/main"), false, "+tiny")
	check("capped commit big", get("/api/v1/repos/boss/huge/commits/big"), true, "")
	check("capped compare", get("/api/v1/repos/boss/huge/compare?base=main&head=big"), true, "")
	check("capped pr diff", get("/api/v1/repos/boss/huge/pulls/1/diff"), true, "")

	// No value of max_patch_bytes raises the engine's cap, and none is an error.
	for _, value := range []string{
		"1073741824", "9223372036854775807", "9223372036854775808",
		"99999999999999999999999999", "-1", "0", "abc", "1e9", "",
	} {
		for name, path := range routes {
			check(name+" max_patch_bytes="+value, get(path+"?max_patch_bytes="+value), true, "")
		}
	}

	// The parameter does not reveal a private repo.
	resp, data = boss.do(http.MethodPatch, "/api/v1/repos/boss/huge", map[string]any{"is_private": true}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("make repo private: %d %s", resp.StatusCode, data)
	}
	env.createUser("eve", "eve@example.com", "EvePass123!")
	eve := env.newClient()
	eve.login("eve", "EvePass123!")
	for name, path := range routes {
		for who, client := range map[string]*apiClient{"anonymous": env.newClient(), "outsider": eve} {
			resp, data := client.do(http.MethodGet, path+"?max_patch_bytes=4096", nil, nil)
			if resp.StatusCode != http.StatusNotFound {
				t.Fatalf("%s %s on private repo: %d %s, want 404", who, name, resp.StatusCode, data)
			}
		}
	}

	// A file list over its backstop cap is a 422, not a 500.
	env.engine.SetDiffLimits(0, 8)
	resp, data = boss.do(http.MethodGet, "/api/v1/repos/boss/huge/commits/big", nil, nil)
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(data), "too large") {
		t.Fatalf("file list over cap: %d %s, want 422", resp.StatusCode, data)
	}
}
