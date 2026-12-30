package api_test

import (
	"context"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// repoGit returns a function that runs git with some stdin against the bare
// repo olivia/proj and returns its trimmed output.
func repoGit(t *testing.T, f *approvalFixture) func(stdin string, args ...string) string {
	t.Helper()
	repo, err := f.env.store.GetRepoByOwnerAndName(context.Background(), "olivia", "proj", nil)
	if err != nil {
		t.Fatal(err)
	}
	prefix := []string{"--git-dir=" + f.env.engine.RepoPath(repo.ID), "-c", "user.name=Mallory", "-c", "user.email=mallory@example.com"}
	return func(stdin string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append(append([]string{}, prefix...), args...)...)
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
}

// A pushed tree bomb must not make git list its paths. The diff routes
// answer 200 with files_truncated and no files. The merge route answers 422,
// moves no branch, and leaves the pull request open.
func TestTreeBombPullRequest(t *testing.T) {
	f := newApprovalFixture(t, false, 1)
	olivia := f.clients["olivia"]
	gitIn := repoGit(t, f)

	// The bomb branch starts at the first commit of main. main moves on, so
	// that a rebase cannot fast-forward.
	base := gitIn("", "rev-parse", "main")
	line := "100644 blob " + gitIn("bomb\n", "hash-object", "-w", "--stdin") + "\tf"
	for level := 0; level < 10; level++ {
		var entries strings.Builder
		for i := 0; i < 10; i++ {
			fmt.Fprintf(&entries, "%s%d\n", line, i)
		}
		line = "040000 tree " + gitIn(entries.String(), "mktree") + "\td"
	}
	bombTree := strings.Fields(line)[2]
	bomb := gitIn("bomb\n", "commit-tree", bombTree, "-p", base)
	gitIn("", "update-ref", "refs/heads/bomb", bomb)
	gitIn("", "update-ref", "refs/heads/main", gitIn("", "rev-parse", "feat1"))

	start := time.Now()
	number := f.openPR(t, "olivia", "bomb", "Bomb")
	for name, path := range map[string]string{
		"commit":  "/api/v1/repos/olivia/proj/commits/" + bomb,
		"compare": "/api/v1/repos/olivia/proj/compare?base=main&head=bomb",
		"pr diff": fmt.Sprintf("/api/v1/repos/olivia/proj/pulls/%d/diff", number),
	} {
		resp, data := olivia.do(http.MethodGet, path, nil, nil)
		expectStatus(t, name, resp, data, http.StatusOK, "")
		body := decodeMap(t, data)
		files, isList := body["files"].([]any)
		if body["files_truncated"] != true || body["patch_truncated"] != true || body["patch"] != "" || !isList || len(files) != 0 {
			t.Errorf("%s: %s", name, data)
		}
		if name != "commit" && body["mergeable"] != false {
			t.Errorf("%s: mergeable = %v, want false", name, body["mergeable"])
		}
	}

	mainSHA := gitIn("", "rev-parse", "main")
	for _, strategy := range []string{"merge", "squash", "rebase"} {
		resp, data := mergeAs(f, "olivia", number, strategy)
		expectStatus(t, strategy, resp, data, http.StatusUnprocessableEntity, "this pull request has too many changed files to merge here; merge it locally and push the result")
	}
	if elapsed := time.Since(start); elapsed > 20*time.Second {
		t.Errorf("the requests took %v", elapsed)
	}
	if got := gitIn("", "rev-parse", "main"); got != mainSHA {
		t.Errorf("main moved to %s", got)
	}
	if got := gitIn("", "rev-parse", "bomb"); got != bomb {
		t.Errorf("bomb moved to %s", got)
	}
	if pr := f.getPull(t, number); pr["state"] != "open" {
		t.Errorf("PR state = %v, want open", pr["state"])
	}
}

// A pull request over the diff limit but under the merge limit still merges.
func TestPullRequestOverDiffFileLimitMerges(t *testing.T) {
	f := newApprovalFixture(t, false, 1)
	olivia := f.clients["olivia"]
	gitIn := repoGit(t, f)
	entry := "100644 blob " + gitIn("x\n", "hash-object", "-w", "--stdin") + "\t"
	tree := gitIn(gitIn("", "ls-tree", "main")+"\n"+entry+"one\n"+entry+"two\n", "mktree")
	gitIn("", "update-ref", "refs/heads/two", gitIn("two files\n", "commit-tree", tree, "-p", "main"))
	gitIn("", "update-ref", "refs/heads/main", gitIn("", "rev-parse", "feat1"))
	number := f.openPR(t, "olivia", "two", "Two files")

	diff := func(limit int) map[string]any {
		t.Helper()
		f.env.engine.SetMaxDiffFiles(limit)
		resp, data := olivia.do(http.MethodGet, fmt.Sprintf("/api/v1/repos/olivia/proj/pulls/%d/diff", number), nil, nil)
		expectStatus(t, "diff", resp, data, http.StatusOK, "")
		return decodeMap(t, data)
	}
	if body := diff(2); body["files_truncated"] != false || len(body["files"].([]any)) != 2 || body["mergeable"] != true {
		t.Errorf("diff at the limit = %v", body)
	}
	if body := diff(1); body["files_truncated"] != true || len(body["files"].([]any)) != 0 || body["mergeable"] != true {
		t.Errorf("diff over the limit = %v", body)
	}
	resp, data := mergeAs(f, "olivia", number, "merge")
	expectStatus(t, "merge", resp, data, http.StatusOK, "")
	if pr := f.getPull(t, number); pr["state"] != "merged" {
		t.Errorf("PR state = %v, want merged", pr["state"])
	}
}
