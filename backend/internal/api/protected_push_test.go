package api_test

import (
	"context"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gitly/internal/db"
	"gitly/internal/githttp"
	"gitly/internal/protect"
)

// protectedPushEnv is a test server where boss owns "app" (with a README,
// cloned into dir) and alice is a write collaborator. The pre-receive hook
// is installed (the test binary, see TestMain) unless noHooks was set.
type protectedPushEnv struct {
	env      *testEnv
	boss     *apiClient
	bossID   int64
	aliceID  int64
	appID    int64
	hooksDir string
	dir      string
	// bossToken is boss's token for Git, which refuses admin passwords.
	bossToken string
}

const (
	bossPass  = "AdminPass123!"
	alicePass = "AlicePass123!"
)

func newProtectedPushEnv(t *testing.T, noHooks bool) *protectedPushEnv {
	t.Helper()
	env := newTestEnvCfg(t, true, nil)
	p := &protectedPushEnv{env: env}
	if !noHooks {
		// Set before the first request, as main does before serving.
		p.hooksDir = t.TempDir()
		if err := protect.InstallHook(p.hooksDir); err != nil {
			t.Fatalf("InstallHook: %v", err)
		}
		env.apiSrv.Transport().SetHooksDir(p.hooksDir)
	}
	p.bossID = env.createAdmin("boss", "boss@example.com", bossPass).ID
	p.boss = env.newClient()
	p.boss.loginAdmin("boss", bossPass)
	p.bossToken = p.boss.gitToken()
	p.appID = createRepoForPush(t, env, p.boss, "app", true)
	p.aliceID = createUserViaAdmin(t, p.boss, "alice", "alice@example.com", alicePass, "user")
	resp, data := p.boss.do(http.MethodPost, "/api/v1/repos/boss/app/collaborators",
		map[string]string{"username": "alice", "permission": "write"}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("add collaborator: %d %s", resp.StatusCode, data)
	}
	p.dir = filepath.Join(t.TempDir(), "app")
	runGitCmd(t, filepath.Dir(p.dir), "clone", gitURL(env, "boss", p.bossToken, "boss/app"), "app")
	return p
}

// rule adds a protected branch rule to app and returns its ID. It goes
// through the store, so the branch does not have to exist yet.
func (p *protectedPushEnv) rule(t *testing.T, r protect.Rule) int64 {
	t.Helper()
	bp, err := p.env.store.CreateBranchProtection(context.Background(), p.appID, r)
	if err != nil {
		t.Fatalf("CreateBranchProtection(%+v): %v", r, err)
	}
	return bp.ID
}

// mergeCommit makes a merge commit on top of the local main: it commits
// name on a side branch and on main, then merges side with --no-ff.
func (p *protectedPushEnv) mergeCommit(t *testing.T, name string) {
	t.Helper()
	runGitCmd(t, p.dir, "checkout", "-q", "-b", "side-"+name)
	commitFile(t, p.dir, name+"-side.txt", 0)
	runGitCmd(t, p.dir, "checkout", "-q", "main")
	commitFile(t, p.dir, name+"-main.txt", 0)
	runGitCmd(t, p.dir, "merge", "-q", "--no-ff", "-m", "Merge "+name, "side-"+name)
}

func (p *protectedPushEnv) bypass(t *testing.T, ruleID, userID int64) {
	t.Helper()
	if _, err := p.env.store.AddBranchProtectionBypass(context.Background(), p.appID, ruleID, userID); err != nil {
		t.Fatalf("AddBranchProtectionBypass: %v", err)
	}
}

// ref returns the SHA of ref in app on the server, or "" if it is missing.
func (p *protectedPushEnv) ref(t *testing.T, ref string) string {
	t.Helper()
	sha, err := p.env.engine.ResolveRef(context.Background(), p.appID, ref)
	if err != nil {
		return ""
	}
	return sha
}

// push runs git push as user (boss or alice) with the given arguments.
func (p *protectedPushEnv) push(t *testing.T, user string, args ...string) (string, error) {
	t.Helper()
	pass := p.bossToken
	if user == "alice" {
		pass = alicePass
	}
	return tryGit(t, p.dir, append([]string{"push", gitURL(p.env, user, pass, "boss/app")}, args...)...)
}

// head returns the SHA of rev in the local clone.
func (p *protectedPushEnv) head(t *testing.T, rev string) string {
	t.Helper()
	return strings.TrimSpace(runGitCmd(t, p.dir, "rev-parse", rev))
}

// amend rewrites the last local commit, so pushing it is a force push.
func (p *protectedPushEnv) amend(t *testing.T, msg string) {
	t.Helper()
	runGitCmd(t, p.dir, "commit", "--amend", "-m", msg)
}

// wantRejected checks that a push failed and its output holds every
// message in want.
func wantRejected(t *testing.T, out string, err error, want ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("push succeeded, want it rejected:\n%s", out)
	}
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Fatalf("push output lacks %q:\n%s", w, out)
		}
	}
}

// wantUnchanged checks that ref on the server is still before.
func wantUnchanged(t *testing.T, p *protectedPushEnv, ref, before string) {
	t.Helper()
	if got := p.ref(t, ref); got != before {
		t.Fatalf("%s changed from %q to %q after a rejected push", ref, before, got)
	}
}

// TestProtectedBranchPushHTTP runs real pushes over Smart HTTP against a
// main branch with block_force_pushes and restrict_deletions.
func TestProtectedBranchPushHTTP(t *testing.T) {
	p := newProtectedPushEnv(t, false)
	p.rule(t, protect.Rule{Branch: "main", BlockForcePushes: true, RestrictDeletions: true})
	const declined = "pre-receive hook declined"

	t.Run("owner force push is rejected", func(t *testing.T) {
		before := p.ref(t, "refs/heads/main")
		p.amend(t, "rewritten")
		out, err := p.push(t, "boss", "--force", "main")
		wantRejected(t, out, err,
			`gitly: branch "main" is protected: force pushes are not allowed`, declined)
		wantUnchanged(t, p, "refs/heads/main", before)
		runGitCmd(t, p.dir, "reset", "-q", "--hard", before)
	})

	t.Run("fast-forward push works", func(t *testing.T) {
		commitFile(t, p.dir, "ff.txt", 0)
		if out, err := p.push(t, "boss", "main"); err != nil {
			t.Fatalf("fast-forward push failed: %v\n%s", err, out)
		}
		if got, want := p.ref(t, "refs/heads/main"), p.head(t, "HEAD"); got != want {
			t.Fatalf("main = %s, want %s", got, want)
		}
	})

	t.Run("delete is rejected", func(t *testing.T) {
		// Git itself refuses to delete the default branch, so use another
		// protected branch. Creating it is allowed.
		p.rule(t, protect.Rule{Branch: "stable", RestrictDeletions: true})
		if out, err := p.push(t, "boss", "main:refs/heads/stable"); err != nil {
			t.Fatalf("create stable: %v\n%s", err, out)
		}
		before := p.ref(t, "refs/heads/stable")
		out, err := p.push(t, "boss", ":stable")
		wantRejected(t, out, err,
			`gitly: branch "stable" is protected: deleting this branch is not allowed`, declined)
		wantUnchanged(t, p, "refs/heads/stable", before)
	})

	t.Run("one blocked ref rejects the whole push", func(t *testing.T) {
		if out, err := p.push(t, "boss", "main:refs/heads/feature"); err != nil {
			t.Fatalf("create feature: %v\n%s", err, out)
		}
		mainBefore := p.ref(t, "refs/heads/main")
		featureBefore := p.ref(t, "refs/heads/feature")
		commitFile(t, p.dir, "both.txt", 0)
		out, err := p.push(t, "boss", "--force", "HEAD:refs/heads/feature", "HEAD~2:refs/heads/main")
		wantRejected(t, out, err, "force pushes are not allowed", declined)
		wantUnchanged(t, p, "refs/heads/main", mainBefore)
		wantUnchanged(t, p, "refs/heads/feature", featureBefore)
	})

	t.Run("unprotected branch can be force pushed and deleted", func(t *testing.T) {
		if out, err := p.push(t, "boss", "--force", "HEAD~2:refs/heads/feature"); err != nil {
			t.Fatalf("force push to feature failed: %v\n%s", err, out)
		}
		if got, want := p.ref(t, "refs/heads/feature"), p.head(t, "HEAD~2"); got != want {
			t.Fatalf("feature = %s, want %s", got, want)
		}
		if out, err := p.push(t, "boss", ":feature"); err != nil {
			t.Fatalf("delete feature failed: %v\n%s", err, out)
		}
		if got := p.ref(t, "refs/heads/feature"); got != "" {
			t.Fatalf("feature still exists: %s", got)
		}
	})

	t.Run("similar names are not protected", func(t *testing.T) {
		// Rules match the exact branch name only.
		// Case variants are left out: on a case-insensitive file system
		// they would share a loose ref file with main.
		for _, b := range []string{"main2", "xmain", "stable2"} {
			if out, err := p.push(t, "boss", "main:refs/heads/"+b); err != nil {
				t.Fatalf("create %s: %v\n%s", b, err, out)
			}
			if out, err := p.push(t, "boss", ":"+b); err != nil {
				t.Fatalf("delete %s: %v\n%s", b, err, out)
			}
		}
	})

	t.Run("tags are never protected", func(t *testing.T) {
		// This rule has the tag's name, but rules only cover branches.
		p.rule(t, protect.Rule{Branch: "v1", RestrictCreations: true, RestrictUpdates: true, RestrictDeletions: true})
		runGitCmd(t, p.dir, "tag", "v1", "HEAD")
		if out, err := p.push(t, "boss", "refs/tags/v1"); err != nil {
			t.Fatalf("push tag: %v\n%s", err, out)
		}
		runGitCmd(t, p.dir, "tag", "-f", "v1", "HEAD~1")
		if out, err := p.push(t, "boss", "--force", "refs/tags/v1"); err != nil {
			t.Fatalf("force push tag: %v\n%s", err, out)
		}
		if out, err := p.push(t, "boss", ":refs/tags/v1"); err != nil {
			t.Fatalf("delete tag: %v\n%s", err, out)
		}
		if got := p.ref(t, "refs/tags/v1"); got != "" {
			t.Fatalf("tag v1 still exists: %s", got)
		}
	})
}

// TestProtectedBranchRequirePullRequestHTTP: a require-PR rule rejects any
// update of an existing branch, but a new branch may still be created.
func TestProtectedBranchRequirePullRequestHTTP(t *testing.T) {
	p := newProtectedPushEnv(t, false)
	p.rule(t, protect.Rule{Branch: "release/1", RequirePullRequest: true, RestrictDeletions: true})

	if out, err := p.push(t, "boss", "main:refs/heads/release/1"); err != nil {
		t.Fatalf("creating release/1 failed: %v\n%s", err, out)
	}
	before := p.ref(t, "refs/heads/release/1")
	if before == "" {
		t.Fatal("release/1 was not created")
	}

	commitFile(t, p.dir, "fix.txt", 0)
	out, err := p.push(t, "boss", "HEAD:refs/heads/release/1")
	wantRejected(t, out, err,
		`gitly: branch "release/1" is protected: changes must be made through a pull request`,
		"pre-receive hook declined")
	wantUnchanged(t, p, "refs/heads/release/1", before)

	out, err = p.push(t, "boss", ":release/1")
	wantRejected(t, out, err, "deleting this branch is not allowed")
	wantUnchanged(t, p, "refs/heads/release/1", before)

	// main is not covered by the rule.
	if out, err := p.push(t, "boss", "HEAD:main"); err != nil {
		t.Fatalf("push to unprotected main failed: %v\n%s", err, out)
	}
}

// TestProtectedBranchRestrictCreationsHTTP: once a bypass user deletes a
// branch with restrict_creations, only bypass users may create it again.
func TestProtectedBranchRestrictCreationsHTTP(t *testing.T) {
	p := newProtectedPushEnv(t, false)
	if out, err := p.push(t, "boss", "main:refs/heads/stable"); err != nil {
		t.Fatalf("create stable: %v\n%s", err, out)
	}
	ruleID := p.rule(t, protect.Rule{Branch: "stable", RestrictCreations: true, RestrictDeletions: true})
	p.bypass(t, ruleID, p.aliceID)

	// boss is not on the bypass list and cannot delete it.
	out, err := p.push(t, "boss", ":stable")
	wantRejected(t, out, err, `gitly: branch "stable" is protected: deleting this branch is not allowed`)

	if out, err := p.push(t, "alice", ":stable"); err != nil {
		t.Fatalf("bypass user delete failed: %v\n%s", err, out)
	}
	wantUnchanged(t, p, "refs/heads/stable", "")

	out, err = p.push(t, "boss", "main:refs/heads/stable")
	wantRejected(t, out, err,
		`gitly: branch "stable" is protected: creating this branch is not allowed`, "pre-receive hook declined")
	wantUnchanged(t, p, "refs/heads/stable", "")

	if out, err := p.push(t, "alice", "main:refs/heads/stable"); err != nil {
		t.Fatalf("bypass user create failed: %v\n%s", err, out)
	}
	if got, want := p.ref(t, "refs/heads/stable"), p.head(t, "main"); got != want {
		t.Fatalf("stable = %s, want %s", got, want)
	}

	// Updates are not restricted by this rule.
	commitFile(t, p.dir, "update.txt", 0)
	if out, err := p.push(t, "boss", "HEAD:refs/heads/stable"); err != nil {
		t.Fatalf("update stable: %v\n%s", err, out)
	}
}

// TestProtectedBranchRestrictUpdatesHTTP: restrict_updates rejects every
// update, even a fast-forward, for users not on the bypass list.
func TestProtectedBranchRestrictUpdatesHTTP(t *testing.T) {
	p := newProtectedPushEnv(t, false)
	ruleID := p.rule(t, protect.Rule{Branch: "main", RestrictUpdates: true})
	p.bypass(t, ruleID, p.aliceID)

	before := p.ref(t, "refs/heads/main")
	commitFile(t, p.dir, "ff.txt", 0)
	out, err := p.push(t, "boss", "main")
	wantRejected(t, out, err,
		`gitly: branch "main" is protected: updating this branch is not allowed`, "pre-receive hook declined")
	wantUnchanged(t, p, "refs/heads/main", before)

	if out, err := p.push(t, "alice", "main"); err != nil {
		t.Fatalf("bypass user update failed: %v\n%s", err, out)
	}
	if got, want := p.ref(t, "refs/heads/main"), p.head(t, "HEAD"); got != want {
		t.Fatalf("main = %s, want %s", got, want)
	}

	// Creation and deletion are not restricted by an updates-only rule.
	p.rule(t, protect.Rule{Branch: "frozen", RestrictUpdates: true})
	if out, err := p.push(t, "boss", "main:refs/heads/frozen"); err != nil {
		t.Fatalf("create frozen: %v\n%s", err, out)
	}
	if out, err := p.push(t, "boss", ":frozen"); err != nil {
		t.Fatalf("delete frozen: %v\n%s", err, out)
	}
}

// TestProtectedBranchLinearHistoryHTTP: require_linear_history rejects a
// pushed merge commit, on update and on creation, and accepts linear
// history.
func TestProtectedBranchLinearHistoryHTTP(t *testing.T) {
	p := newProtectedPushEnv(t, false)
	p.rule(t, protect.Rule{Branch: "main", RequireLinearHistory: true})
	p.rule(t, protect.Rule{Branch: "next", RequireLinearHistory: true})
	const reason = "merge commits are not allowed; the history must be linear"

	before := p.ref(t, "refs/heads/main")
	p.mergeCommit(t, "m1")
	out, err := p.push(t, "boss", "main")
	wantRejected(t, out, err, `gitly: branch "main" is protected: `+reason, "pre-receive hook declined")
	wantUnchanged(t, p, "refs/heads/main", before)

	// Creating a protected branch from the merge is rejected too.
	out, err = p.push(t, "boss", "main:refs/heads/next")
	wantRejected(t, out, err, `gitly: branch "next" is protected: `+reason)
	wantUnchanged(t, p, "refs/heads/next", "")

	// A linear fast-forward is accepted.
	runGitCmd(t, p.dir, "reset", "-q", "--hard", before)
	commitFile(t, p.dir, "linear.txt", 0)
	if out, err := p.push(t, "boss", "main"); err != nil {
		t.Fatalf("linear push failed: %v\n%s", err, out)
	}
	if out, err := p.push(t, "boss", "main:refs/heads/next"); err != nil {
		t.Fatalf("linear create failed: %v\n%s", err, out)
	}

	// Without block_force_pushes, a force push with no merge commit is
	// accepted.
	p.amend(t, "rewritten")
	if out, err := p.push(t, "boss", "--force", "main"); err != nil {
		t.Fatalf("linear force push failed: %v\n%s", err, out)
	}
	if got, want := p.ref(t, "refs/heads/main"), p.head(t, "HEAD"); got != want {
		t.Fatalf("main = %s, want %s", got, want)
	}

	// The same merge pushed to an unprotected branch is fine.
	p.mergeCommit(t, "m2")
	if out, err := p.push(t, "boss", "main:refs/heads/feature"); err != nil {
		t.Fatalf("merge to unprotected branch failed: %v\n%s", err, out)
	}
}

// TestProtectedBranchBypassHTTP: a user on a rule's bypass list may force
// push. The repo owner is not exempt unless listed.
func TestProtectedBranchBypassHTTP(t *testing.T) {
	p := newProtectedPushEnv(t, false)
	ruleID := p.rule(t, protect.Rule{Branch: "main", BlockForcePushes: true})
	p.bypass(t, ruleID, p.aliceID)

	p.amend(t, "rewritten by alice")
	if out, err := p.push(t, "alice", "--force", "main"); err != nil {
		t.Fatalf("bypass user force push failed: %v\n%s", err, out)
	}
	if got, want := p.ref(t, "refs/heads/main"), p.head(t, "HEAD"); got != want {
		t.Fatalf("main = %s after bypass force push, want %s", got, want)
	}

	before := p.ref(t, "refs/heads/main")
	p.amend(t, "rewritten by boss")
	out, err := p.push(t, "boss", "--force", "main")
	wantRejected(t, out, err, "force pushes are not allowed", "pre-receive hook declined")
	wantUnchanged(t, p, "refs/heads/main", before)
}

// TestProtectedPushWithoutHooksDirFailsClosed: when the server never set a
// hooks dir, every push that a rule applies to is refused, even to a branch
// the rule does not match, so protection is never silently skipped. Pushes
// with no rules still work.
func TestProtectedPushWithoutHooksDirFailsClosed(t *testing.T) {
	p := newProtectedPushEnv(t, true)

	if out, err := p.push(t, "boss", "main:refs/heads/before-rules"); err != nil {
		t.Fatalf("push with no rules failed: %v\n%s", err, out)
	}

	p.rule(t, protect.Rule{Branch: "main", RestrictDeletions: true})
	out, err := p.push(t, "boss", "main:refs/heads/feature")
	wantRejected(t, out, err, "500")
	wantUnchanged(t, p, "refs/heads/feature", "")
}

// TestResolveRepoAccessPushRules: both transports get the pusher's rules
// and the hooks dir. Bypassed rules are left out, readers get none, and a
// store error refuses the request instead of dropping the rules.
func TestResolveRepoAccessPushRules(t *testing.T) {
	p := newProtectedPushEnv(t, false)
	ctx := context.Background()
	mainRule := protect.Rule{Branch: "main", BlockForcePushes: true, RestrictDeletions: true}
	mainID := p.rule(t, mainRule)
	release := protect.Rule{Branch: "release/1", RequirePullRequest: true, RequireLinearHistory: true, RestrictCreations: true}
	p.rule(t, release)
	p.bypass(t, mainID, p.aliceID)
	readerID := createUserViaAdmin(t, p.boss, "reader", "reader@example.com", "ReaderPass123!", "user")
	resp, data := p.boss.do(http.MethodPost, "/api/v1/repos/boss/app/collaborators",
		map[string]string{"username": "reader", "permission": "read"}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("add collaborator: %d %s", resp.StatusCode, data)
	}

	httpBackend := p.env.apiSrv.Transport().HTTPBackend()
	sshBackend := p.env.apiSrv.Transport().SSHBackend()
	check := func(userID int64, wantRules []protect.Rule, wantDir string) {
		t.Helper()
		ha, err := httpBackend.ResolveRepoAccess(ctx, "boss", "app", &githttp.AuthUser{UserID: userID})
		if err != nil {
			t.Fatalf("HTTP ResolveRepoAccess(%d): %v", userID, err)
		}
		sa, err := sshBackend.ResolveRepoAccess(ctx, "boss", "app", userID)
		if err != nil {
			t.Fatalf("SSH ResolveRepoAccess(%d): %v", userID, err)
		}
		if !slices.Equal(ha.PushRules, wantRules) || ha.HooksDir != wantDir {
			t.Fatalf("HTTP user %d: rules %v dir %q; want %v %q", userID, ha.PushRules, ha.HooksDir, wantRules, wantDir)
		}
		if !slices.Equal(sa.PushRules, wantRules) || sa.HooksDir != wantDir {
			t.Fatalf("SSH user %d: rules %v dir %q; want %v %q", userID, sa.PushRules, sa.HooksDir, wantRules, wantDir)
		}
	}
	check(p.bossID, []protect.Rule{mainRule, release}, p.hooksDir)
	check(p.aliceID, []protect.Rule{release}, p.hooksDir)
	check(readerID, nil, "")

	rules, err := p.env.apiSrv.Transport().PushRules(ctx, p.appID, p.aliceID)
	if err != nil || !slices.Equal(rules, []protect.Rule{release}) {
		t.Fatalf("PushRules(alice) = %v, %v", rules, err)
	}

	// Break the rules query through a second connection.
	conn, err := db.Open(p.env.cfg.DBPath())
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Exec(`DROP TABLE protected_branch_bypass`); err != nil {
		t.Fatalf("drop table: %v", err)
	}
	if _, err := httpBackend.ResolveRepoAccess(ctx, "boss", "app", &githttp.AuthUser{UserID: p.bossID}); err == nil {
		t.Fatal("HTTP ResolveRepoAccess succeeded although the rules could not be loaded")
	}
	if _, err := sshBackend.ResolveRepoAccess(ctx, "boss", "app", p.bossID); err == nil {
		t.Fatal("SSH ResolveRepoAccess succeeded although the rules could not be loaded")
	}

	before := p.ref(t, "refs/heads/main")
	p.amend(t, "rewritten")
	out, err := p.push(t, "boss", "--force", "main")
	wantRejected(t, out, err, "500")
	wantUnchanged(t, p, "refs/heads/main", before)
}
