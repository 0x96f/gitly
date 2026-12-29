package githttp

import (
	"strings"
	"testing"

	"gitly/internal/protect"
)

// TestProtectedBranchDeleteThenRecreateHTTP: with restrict_deletions off,
// require_pull_request or block_force_pushes alone must still refuse a
// delete push. Otherwise a writer could delete the branch and push it again
// with any history, which skips the pull request and the fast-forward check.
func TestProtectedBranchDeleteThenRecreateHTTP(t *testing.T) {
	srv, _, engine, backend := newLimitsTestServer(t, nil)
	setRepoPushRules(backend, []protect.Rule{
		{Branch: "stable", RequirePullRequest: true},
		{Branch: "release", BlockForcePushes: true},
	}, installTestHook(t))
	work := cloneDemo(t, srv.URL)

	// Creating a protected branch is still allowed, so a first push into a
	// repo that already has rules works.
	for _, b := range []string{"stable", "release"} {
		if out, err := runGitCmd(t, work, "push", "origin", "main:refs/heads/"+b); err != nil {
			t.Fatalf("create %s: %v\n%s", b, err, out)
		}
	}
	amendHead(t, work)

	for _, b := range []string{"stable", "release"} {
		t.Run(b, func(t *testing.T) {
			before := serverRef(t, engine, "refs/heads/"+b)
			if before == "" {
				t.Fatalf("%s was not created", b)
			}

			// Push 1: the delete. It must be refused.
			out, err := runGitCmd(t, work, "push", "origin", ":"+b)
			if err == nil {
				t.Fatalf("delete of protected %s succeeded:\n%s", b, out)
			}
			want := `gitly: branch "` + b + `" is protected: deleting this branch is not allowed`
			if !strings.Contains(out, want) {
				t.Fatalf("push output lacks %q:\n%s", want, out)
			}
			if got := serverRef(t, engine, "refs/heads/"+b); got != before {
				t.Fatalf("%s changed from %s to %q after a rejected delete", b, before, got)
			}

			// Push 2: the rewritten history. The branch still exists, so
			// this is an update and is refused too.
			if out, err := runGitCmd(t, work, "push", "--force", "origin", "main:refs/heads/"+b); err == nil {
				t.Fatalf("rewritten push to protected %s succeeded:\n%s", b, out)
			}
			if got := serverRef(t, engine, "refs/heads/"+b); got != before {
				t.Fatalf("%s moved from %s to %s", b, before, got)
			}
		})
	}
}
