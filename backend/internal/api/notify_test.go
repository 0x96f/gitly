package api_test

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"gitly/internal/auth"
	"gitly/internal/store"
)

// recipients waits for queued email and returns who got any, sorted, then
// clears the mailbox.
func (e *testEnv) recipients() []string {
	e.t.Helper()
	e.mailer.Wait()
	seen := map[string]bool{}
	for _, m := range e.mailbox.all() {
		seen[strings.TrimSuffix(m.To, "@example.com")] = true
	}
	e.mailbox.clear()
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func expectRecipients(t *testing.T, env *testEnv, step string, want ...string) {
	t.Helper()
	got := env.recipients()
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("%s: emailed %v, want %v", step, got, want)
	}
}

func expectOneEmail(t *testing.T, env *testEnv, addr, subject, line string) {
	t.Helper()
	env.mailer.Wait()
	msgs := env.mailbox.to(addr)
	if len(msgs) != 1 {
		t.Fatalf("expected 1 email to %s, got %d", addr, len(msgs))
	}
	if msgs[0].Subject != subject || !strings.Contains(msgs[0].Text, line) {
		t.Fatalf("email to %s: subject %q, text:\n%s\nwant subject %q and line %q", addr, msgs[0].Subject, msgs[0].Text, subject, line)
	}
}

func TestIssueAndPullRequestNotificationEmails(t *testing.T) {
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")
	for _, name := range []string{"olivia", "bob", "carl", "dave"} {
		createUserViaAdmin(t, boss, name, name+"@example.com", "Password123!", "user")
	}
	clients := map[string]*apiClient{}
	for _, name := range []string{"olivia", "bob", "carl", "dave"} {
		clients[name] = env.newClient()
		clients[name].login(name, "Password123!")
	}
	olivia, bob, carl, dave := clients["olivia"], clients["bob"], clients["carl"], clients["dave"]

	resp, data := olivia.do(http.MethodPost, "/api/v1/repos", map[string]any{"name": "proj", "init_readme": true}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create repo: %d %s", resp.StatusCode, data)
	}
	if decodeMap(t, data)["repo"].(map[string]any)["viewer_watching"] != true {
		t.Fatalf("creator should watch the new repo: %s", data)
	}
	resp, data = carl.do(http.MethodPut, "/api/v1/repos/olivia/proj/watch", nil, nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["watching"] != true {
		t.Fatalf("watch: %d %s", resp.StatusCode, data)
	}
	resp, data = olivia.do(http.MethodPost, "/api/v1/repos/olivia/proj/collaborators", map[string]string{"username": "bob", "permission": "write"}, nil)
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		t.Fatalf("add collaborator: %d %s", resp.StatusCode, data)
	}
	env.mailer.Wait()
	env.mailbox.clear()

	// Issues
	resp, data = bob.do(http.MethodPost, "/api/v1/repos/olivia/proj/issues", map[string]any{"title": "Crash on start", "body": "It <b>crashes</b>."}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create issue: %d %s", resp.StatusCode, data)
	}
	expectOneEmail(t, env, "olivia@example.com", "[olivia/proj] Crash on start (#1)", "bob opened issue #1.")
	expectRecipients(t, env, "issue opened", "olivia", "carl")

	resp, _ = dave.do(http.MethodPost, "/api/v1/repos/olivia/proj/issues/1/comments", map[string]string{"body": "Same here"}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("comment: %d", resp.StatusCode)
	}
	expectOneEmail(t, env, "bob@example.com", "[olivia/proj] Crash on start (#1)", "Same here")
	expectRecipients(t, env, "issue commented", "olivia", "carl", "bob")

	resp, _ = olivia.do(http.MethodPatch, "/api/v1/repos/olivia/proj/issues/1", map[string]any{"title": "Crash on startup", "body": "edited"}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("edit issue: %d", resp.StatusCode)
	}
	expectRecipients(t, env, "issue title and body edited")

	resp, _ = olivia.do(http.MethodPatch, "/api/v1/repos/olivia/proj/issues/1", map[string]any{"state": "closed"}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("close issue: %d", resp.StatusCode)
	}
	expectOneEmail(t, env, "dave@example.com", "[olivia/proj] Crash on startup (#1)", "olivia closed issue #1.")
	expectRecipients(t, env, "issue closed", "bob", "carl", "dave")

	resp, _ = bob.do(http.MethodPatch, "/api/v1/repos/olivia/proj/issues/1", map[string]any{"state": "open"}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reopen issue: %d", resp.StatusCode)
	}
	expectOneEmail(t, env, "olivia@example.com", "[olivia/proj] Crash on startup (#1)", "bob reopened issue #1.")
	expectRecipients(t, env, "issue reopened", "olivia", "carl", "dave")

	// Pull requests
	workDir := t.TempDir()
	remote := strings.Replace(env.srv.URL, "http://", "http://bob:Password123!@", 1) + "/olivia/proj.git"
	runGitCmd(t, workDir, "clone", remote, "proj")
	repoDir := filepath.Join(workDir, "proj")
	commit := func(content, msg string) {
		if err := os.WriteFile(filepath.Join(repoDir, "feature.txt"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		runGitCmd(t, repoDir, "add", "feature.txt")
		runGitCmd(t, repoDir, "commit", "-m", msg)
	}
	runGitCmd(t, repoDir, "checkout", "-b", "feat")
	commit("one\n", "first")
	runGitCmd(t, repoDir, "push", "origin", "feat")
	expectRecipients(t, env, "push with no open pull request")

	resp, data = bob.do(http.MethodPost, "/api/v1/repos/olivia/proj/pulls", map[string]any{
		"title": "Add feature", "body": "Please review", "base_branch": "main", "head_branch": "feat",
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create PR: %d %s", resp.StatusCode, data)
	}
	expectOneEmail(t, env, "carl@example.com", "[olivia/proj] Add feature (#2)", "bob opened pull request #2 to merge feat into main.")
	expectRecipients(t, env, "PR opened", "olivia", "carl")

	commit("one\ntwo\n", "second")
	runGitCmd(t, repoDir, "push", "origin", "feat")
	expectOneEmail(t, env, "olivia@example.com", "[olivia/proj] Add feature (#2)", "bob pushed to feat.")
	expectRecipients(t, env, "PR pushed", "olivia", "carl")

	resp, _ = olivia.do(http.MethodPatch, "/api/v1/repos/olivia/proj/pulls/2", map[string]any{"title": "Add the feature", "body": "edited"}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("edit PR: %d", resp.StatusCode)
	}
	expectRecipients(t, env, "PR title and body edited")

	resp, _ = dave.do(http.MethodPost, "/api/v1/repos/olivia/proj/pulls/2/comments", map[string]string{"body": "Nice"}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PR comment: %d", resp.StatusCode)
	}
	expectRecipients(t, env, "PR commented", "olivia", "carl", "bob")

	resp, data = carl.do(http.MethodPost, "/api/v1/repos/olivia/proj/pulls/2/reviews", map[string]any{"state": "approved", "body": "lgtm"}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("review: %d %s", resp.StatusCode, data)
	}
	expectOneEmail(t, env, "bob@example.com", "[olivia/proj] Add the feature (#2)", "carl approved pull request #2.")
	expectRecipients(t, env, "PR reviewed", "olivia", "bob", "dave")

	resp, data = olivia.do(http.MethodPost, "/api/v1/repos/olivia/proj/pulls/2/merge", map[string]any{"strategy": "merge"}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("merge: %d %s", resp.StatusCode, data)
	}
	expectOneEmail(t, env, "dave@example.com", "[olivia/proj] Add the feature (#2)", "olivia merged pull request #2 into main.")
	expectRecipients(t, env, "PR merged", "bob", "carl", "dave")

	runGitCmd(t, repoDir, "checkout", "-b", "feat2")
	commit("three\n", "third")
	runGitCmd(t, repoDir, "push", "origin", "feat2")
	resp, data = bob.do(http.MethodPost, "/api/v1/repos/olivia/proj/pulls", map[string]any{
		"title": "Another", "base_branch": "main", "head_branch": "feat2",
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create PR 3: %d %s", resp.StatusCode, data)
	}
	env.recipients()
	resp, _ = olivia.do(http.MethodPatch, "/api/v1/repos/olivia/proj/pulls/3", map[string]any{"state": "closed"}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("close PR: %d", resp.StatusCode)
	}
	expectOneEmail(t, env, "bob@example.com", "[olivia/proj] Another (#3)", "olivia closed pull request #3.")
	expectRecipients(t, env, "PR closed", "bob", "carl")

	// Unwatching stops email; a later event reaches participants only.
	resp, data = carl.do(http.MethodDelete, "/api/v1/repos/olivia/proj/watch", nil, nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["watching"] != false {
		t.Fatalf("unwatch: %d %s", resp.StatusCode, data)
	}
	resp, _ = olivia.do(http.MethodPost, "/api/v1/repos/olivia/proj/issues", map[string]any{"title": "Docs"}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create issue 4: %d", resp.StatusCode)
	}
	expectRecipients(t, env, "issue opened after unwatch")
}

func TestNotificationsRespectPrivateRepoAccess(t *testing.T) {
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")
	for _, name := range []string{"olivia", "eve"} {
		createUserViaAdmin(t, boss, name, name+"@example.com", "Password123!", "user")
	}
	olivia := env.newClient()
	olivia.login("olivia", "Password123!")
	eve := env.newClient()
	eve.login("eve", "Password123!")
	env.mailbox.clear()

	resp, data := olivia.do(http.MethodPost, "/api/v1/repos", map[string]any{"name": "secret", "is_private": true}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create repo: %d %s", resp.StatusCode, data)
	}

	// A stranger cannot watch a private repo, and learns nothing about it.
	resp, _ = eve.do(http.MethodPut, "/api/v1/repos/olivia/secret/watch", nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("stranger watch private repo: expected 404, got %d", resp.StatusCode)
	}
	resp, _ = eve.do(http.MethodPut, "/api/v1/repos/olivia/nope/watch", nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("watch missing repo: expected 404, got %d", resp.StatusCode)
	}
	// A guest must sign in.
	resp, _ = env.newClient().do(http.MethodPut, "/api/v1/repos/olivia/secret/watch", nil, nil)
	if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("guest watch private repo: expected 404 or 401, got %d", resp.StatusCode)
	}

	// Eve is a collaborator, watches, and comments; then she is removed.
	resp, _ = olivia.do(http.MethodPost, "/api/v1/repos/olivia/secret/collaborators", map[string]string{"username": "eve", "permission": "read"}, nil)
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		t.Fatalf("add collaborator: %d", resp.StatusCode)
	}
	resp, _ = eve.do(http.MethodPut, "/api/v1/repos/olivia/secret/watch", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("collaborator watch: %d", resp.StatusCode)
	}
	resp, _ = olivia.do(http.MethodPost, "/api/v1/repos/olivia/secret/issues", map[string]any{"title": "Private plans"}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create issue: %d", resp.StatusCode)
	}
	expectRecipients(t, env, "collaborator watching private repo", "eve")
	resp, _ = eve.do(http.MethodPost, "/api/v1/repos/olivia/secret/issues/1/comments", map[string]string{"body": "ok"}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("comment: %d", resp.StatusCode)
	}
	env.recipients()

	resp, _ = olivia.do(http.MethodDelete, "/api/v1/repos/olivia/secret/collaborators/eve", nil, nil)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		t.Fatalf("remove collaborator: %d", resp.StatusCode)
	}
	resp, _ = olivia.do(http.MethodPost, "/api/v1/repos/olivia/secret/issues/1/comments", map[string]string{"body": "secret follow-up"}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("comment after removal: %d", resp.StatusCode)
	}
	expectRecipients(t, env, "after collaborator removed")
}

func TestAdminCreateUserWithMailOff(t *testing.T) {
	env := newTestEnvWithMail(t, false)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")

	// Admins can no longer set passwords.
	resp, data := boss.do(http.MethodPost, "/api/v1/admin/users", map[string]any{
		"username": "pat", "email": "pat@example.com", "mode": "password", "password": "Password123!",
	}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("password mode: expected 400, got %d %s", resp.StatusCode, data)
	}

	// With email off, the admin gets the link to share by hand.
	resp, data = boss.do(http.MethodPost, "/api/v1/admin/users", map[string]any{"username": "pat", "email": "pat@example.com"}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create user: %d %s", resp.StatusCode, data)
	}
	m := decodeMap(t, data)
	setupURL, _ := m["setup_url"].(string)
	if m["email_sent"] != false || !strings.HasPrefix(setupURL, "http://localhost:3000/setup/gli_") {
		t.Fatalf("expected email_sent=false and a setup_url: %s", data)
	}
	pat := env.newClient()
	ticket := pat.claimLink(strings.TrimPrefix(setupURL, "http://localhost:3000/setup/"))
	if resp, data := pat.completeSetup(ticket, "Password123!"); resp.StatusCode != http.StatusOK {
		t.Fatalf("complete setup: %d %s", resp.StatusCode, data)
	}

	// Forgot password still answers the same way, but sends nothing.
	resp, _ = env.newClient().do(http.MethodPost, "/api/v1/auth/forgot-password", map[string]string{"login": "pat"}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("forgot password with mail off: %d", resp.StatusCode)
	}
	if len(env.mailbox.all()) != 0 {
		t.Fatal("no email should be recorded when mail is off")
	}
}

func TestForgotPasswordFlow(t *testing.T) {
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")
	frankID := createUserViaAdmin(t, boss, "frank", "frank@example.com", "OldPassword123!", "user")
	ginaID := createUserViaAdmin(t, boss, "gina", "gina@example.com", "Password123!", "user")
	env.mailbox.clear()

	// Frank is signed in somewhere before the reset.
	oldSession := env.newClient()
	oldSession.login("frank", "OldPassword123!")

	forgot := func(login string) []byte {
		t.Helper()
		resp, data := env.newClient().do(http.MethodPost, "/api/v1/auth/forgot-password", map[string]string{"login": login}, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("forgot %q: %d %s", login, resp.StatusCode, data)
		}
		// The reset link is made by a background job after the reply.
		waitBackground(t, env)
		return data
	}

	// Hostile: known and unknown accounts get the same reply.
	known := forgot("frank@example.com")
	unknown := forgot("nobody@example.com")
	if string(known) != string(unknown) {
		t.Fatalf("replies differ:\nknown:   %s\nunknown: %s", known, unknown)
	}
	env.mailer.Wait()
	if got := env.mailbox.to("frank@example.com"); len(got) != 1 || got[0].Subject != "Reset your Gitly password" {
		t.Fatalf("expected one reset email to frank, got %+v", got)
	}
	if len(env.mailbox.all()) != 1 {
		t.Fatalf("unknown account must not cause email, got %d messages", len(env.mailbox.all()))
	}
	firstToken := env.linkToken("frank@example.com")
	if !strings.HasPrefix(firstToken, "glr_") {
		t.Fatalf("reset token should use the glr_ prefix: %s", firstToken)
	}

	// A second request inside the cooldown sends nothing.
	forgot("frank")
	env.mailer.Wait()
	if got := env.mailbox.to("frank@example.com"); len(got) != 1 {
		t.Fatalf("cooldown: expected still 1 email, got %d", len(got))
	}

	// An admin reset issues a newer link, which cancels the first one.
	resp, data := boss.do(http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/reset", frankID), nil, nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["email_sent"] != true {
		t.Fatalf("admin reset: %d %s", resp.StatusCode, data)
	}
	if _, ok := decodeMap(t, data)["setup_url"]; ok {
		t.Fatalf("admin reset must not return the link when emailed: %s", data)
	}
	secondToken := env.linkToken("frank@example.com")
	if secondToken == firstToken {
		t.Fatal("admin reset did not issue a new link")
	}
	resp, _ = env.newClient().do(http.MethodPost, "/api/v1/auth/setup/"+firstToken+"/claim", nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("older reset link: expected 404, got %d", resp.StatusCode)
	}
	if msgs := env.mailbox.to("frank@example.com"); !strings.Contains(msgs[len(msgs)-1].Text, "An administrator reset") {
		t.Fatalf("admin reset email text:\n%s", msgs[len(msgs)-1].Text)
	}

	// The old password still works until the reset is completed.
	stillOld := env.newClient()
	stillOld.login("frank", "OldPassword123!")

	frank := env.newClient()
	resp, data = frank.do(http.MethodPost, "/api/v1/auth/setup/"+secondToken+"/claim", nil, nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["kind"] != "reset" {
		t.Fatalf("claim reset: %d %s", resp.StatusCode, data)
	}
	ticket := decodeMap(t, data)["ticket"].(string)
	resp, _ = frank.do(http.MethodPost, "/api/v1/auth/setup/"+secondToken+"/claim", nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("second claim of reset link: expected 404, got %d", resp.StatusCode)
	}
	if resp, data := frank.completeSetup(ticket, "NewPassword123!"); resp.StatusCode != http.StatusOK {
		t.Fatalf("complete reset: %d %s", resp.StatusCode, data)
	}

	// Sessions from before the reset are signed out; the new password works.
	_, data = oldSession.do(http.MethodGet, "/api/v1/auth/me", nil, nil)
	if decodeMap(t, data)["user"] != nil {
		t.Fatalf("old session should be signed out after reset: %s", data)
	}
	_, data = frank.do(http.MethodGet, "/api/v1/auth/me", nil, nil)
	if u, _ := decodeMap(t, data)["user"].(map[string]any); u == nil || u["username"] != "frank" {
		t.Fatalf("new session after reset: %s", data)
	}
	resp, _ = env.newClient().do(http.MethodPost, "/api/v1/auth/login", map[string]string{"identifier": "frank", "password": "OldPassword123!"}, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old password after reset: expected 401, got %d", resp.StatusCode)
	}
	env.newClient().login("frank", "NewPassword123!")

	// An expired reset link fails.
	expPlain, expHash, err := auth.GenerateToken("glr_")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateAuthToken(context.Background(), ginaID, store.AuthTokenReset, expHash, time.Now().UTC().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	resp, _ = env.newClient().do(http.MethodPost, "/api/v1/auth/setup/"+expPlain+"/claim", nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expired reset link: expected 404, got %d", resp.StatusCode)
	}

	// Hostile: a deactivated account gets no reset email.
	env.mailbox.clear()
	resp, _ = boss.do(http.MethodPatch, fmt.Sprintf("/api/v1/admin/users/%d", ginaID), map[string]any{"is_active": false}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("deactivate gina: %d", resp.StatusCode)
	}
	forgot("gina")
	env.mailer.Wait()
	if len(env.mailbox.all()) != 0 {
		t.Fatal("deactivated user must not get a reset email")
	}

	// An empty login is a client error.
	resp, _ = env.newClient().do(http.MethodPost, "/api/v1/auth/forgot-password", map[string]string{"login": "  "}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty login: expected 400, got %d", resp.StatusCode)
	}
}

func TestReviewRequestedEmails(t *testing.T) {
	f := newApprovalFixture(t, false, 1)
	pr := f.openPR(t, "alice", "feat1", "Add <b>feature</b>")
	f.env.mailer.Wait()
	f.env.mailbox.clear()
	subject := "[olivia/proj] Add <b>feature</b> (#1)"

	// A newly requested reviewer gets one email, with the thread headers and
	// the title escaped in HTML.
	resp, data := f.setReviewers(t, "olivia", pr, "wanda")
	expectStatus(t, "request wanda", resp, data, http.StatusOK, "")
	expectOneEmail(t, f.env, "wanda@example.com", subject, "olivia requested your review on pull request #1.")
	msg := f.env.mailbox.to("wanda@example.com")[0]
	if msg.Headers["In-Reply-To"] == "" || msg.Headers["References"] != msg.Headers["In-Reply-To"] {
		t.Fatalf("missing thread headers: %v", msg.Headers)
	}
	if strings.Contains(msg.HTML, "<b>feature</b>") || !strings.Contains(msg.HTML, "&lt;b&gt;feature&lt;/b&gt;") {
		t.Fatalf("title not escaped in HTML:\n%s", msg.HTML)
	}
	if !strings.Contains(msg.Text, "/olivia/proj/pulls/1") {
		t.Fatalf("missing PR link:\n%s", msg.Text)
	}
	expectRecipients(t, f.env, "request wanda", "wanda")

	// Saving the same list again sends nothing.
	resp, data = f.setReviewers(t, "olivia", pr, "wanda")
	expectStatus(t, "same list", resp, data, http.StatusOK, "")
	expectRecipients(t, f.env, "same list saved again")

	// Only the newly added reviewer is emailed.
	resp, data = f.setReviewers(t, "olivia", pr, "wanda", "wes")
	expectStatus(t, "add wes", resp, data, http.StatusOK, "")
	expectRecipients(t, f.env, "add wes", "wes")

	// A requested reviewer who does not watch the repo hears about comments.
	resp, data = f.clients["alice"].do(http.MethodPost, "/api/v1/repos/olivia/proj/pulls/1/comments", map[string]string{"body": "ping"}, nil)
	expectStatus(t, "comment", resp, data, http.StatusCreated, "")
	expectRecipients(t, f.env, "comment reaches reviewers", "olivia", "wanda", "wes")

	// Requesting yourself sends no email.
	resp, data = f.setReviewers(t, "wes", pr, "wanda")
	expectStatus(t, "wes removes himself", resp, data, http.StatusOK, "")
	resp, data = f.setReviewers(t, "wes", pr, "wanda", "wes")
	expectStatus(t, "wes requests himself", resp, data, http.StatusOK, "")
	expectRecipients(t, f.env, "self request")

	// An auto-added reviewer never gets the review-requested email, not even
	// when the list is saved again with them on it.
	resp, data = f.review(t, "olivia", pr, "approved")
	expectStatus(t, "olivia approves", resp, data, http.StatusCreated, "")
	reviewers := f.getPull(t, pr)["reviewers"].([]any)
	autoAdded := false
	for _, rv := range reviewers {
		m := rv.(map[string]any)
		if m["user"].(map[string]any)["username"] == "olivia" && m["auto_added"] == true {
			autoAdded = true
		}
	}
	if !autoAdded {
		t.Fatalf("expected olivia to be auto-added: %v", reviewers)
	}
	resp, data = f.setReviewers(t, "olivia", pr, "wanda", "wes", "olivia")
	expectStatus(t, "save list with auto-added reviewer", resp, data, http.StatusOK, "")
	f.env.mailer.Wait()
	for _, m := range f.env.mailbox.all() {
		if strings.Contains(m.Text, "requested your review") {
			t.Fatalf("unexpected review-requested email to %s", m.To)
		}
	}
	f.env.mailbox.clear()
}

func TestReviewRequestedEmailSkipsInactiveUsers(t *testing.T) {
	f := newApprovalFixture(t, false, 1)
	pr := f.openPR(t, "alice", "feat1", "Feature")
	resp, data := f.clients["boss"].do(http.MethodPatch, fmt.Sprintf("/api/v1/admin/users/%d", f.ids["wes"]), map[string]any{"is_active": false}, nil)
	expectStatus(t, "disable wes", resp, data, http.StatusOK, "")
	f.env.mailer.Wait()
	f.env.mailbox.clear()

	// An inactive user cannot be requested, so no email goes out.
	resp, data = f.setReviewers(t, "olivia", pr, "wanda", "wes")
	expectStatus(t, "request inactive reviewer", resp, data, http.StatusBadRequest, reviewerRuleMsg)
	expectRecipients(t, f.env, "inactive reviewer refused")
	resp, data = f.setReviewers(t, "olivia", pr, "wanda")
	expectStatus(t, "request active reviewer", resp, data, http.StatusOK, "")
	expectRecipients(t, f.env, "active reviewer emailed", "wanda")
}

// mentionEnv signs in boss plus the named users, each with an email address.
func mentionEnv(t *testing.T, names ...string) (*testEnv, map[string]*apiClient) {
	t.Helper()
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")
	clients := map[string]*apiClient{}
	for _, name := range names {
		createUserViaAdmin(t, boss, name, name+"@example.com", "Password123!", "user")
		clients[name] = env.newClient()
		clients[name].login(name, "Password123!")
	}
	return env, clients
}

// mustDo sends a request and fails the test unless the status is want.
func mustDo(t *testing.T, c *apiClient, want int, method, path string, body any) map[string]any {
	t.Helper()
	resp, data := c.do(method, path, body, nil)
	if resp.StatusCode != want {
		t.Fatalf("%s %s: got %d, want %d: %s", method, path, resp.StatusCode, want, data)
	}
	if len(data) == 0 {
		return nil
	}
	return decodeMap(t, data)
}

func TestIssueMentionEmails(t *testing.T) {
	env, c := mentionEnv(t, "olivia", "bob", "carl", "mia", "dave", "zed")
	olivia, bob := c["olivia"], c["bob"]
	mustDo(t, olivia, http.StatusCreated, http.MethodPost, "/api/v1/repos", map[string]any{"name": "proj"})
	mustDo(t, c["carl"], http.StatusOK, http.MethodPut, "/api/v1/repos/olivia/proj/watch", nil)
	env.recipients()

	// Mia is only mentioned. Carl watches and is mentioned: he gets one email,
	// the mention version. Zed is mentioned only inside code.
	mustDo(t, bob, http.StatusCreated, http.MethodPost, "/api/v1/repos/olivia/proj/issues",
		map[string]any{"title": "Crash", "body": "cc @mia and @Carl, not `@zed`"})
	expectOneEmail(t, env, "mia@example.com", "[olivia/proj] Crash (#1)", "bob mentioned you in issue #1.")
	expectOneEmail(t, env, "carl@example.com", "[olivia/proj] Crash (#1)", "bob mentioned you in issue #1.")
	expectOneEmail(t, env, "olivia@example.com", "[olivia/proj] Crash (#1)", "bob opened issue #1.")
	if msgs := env.mailbox.to("mia@example.com"); !strings.Contains(msgs[0].Text, "because you were mentioned") {
		t.Fatalf("mention footer missing:\n%s", msgs[0].Text)
	}
	expectRecipients(t, env, "issue opened with mentions", "olivia", "carl", "mia")

	// Mentioning yourself or an unknown user sends nothing extra. Mia is not
	// a participant, so she does not hear about later events.
	mustDo(t, bob, http.StatusCreated, http.MethodPost, "/api/v1/repos/olivia/proj/issues/1/comments",
		map[string]string{"body": "@bob @nobody ping"})
	expectRecipients(t, env, "self and unknown mention", "olivia", "carl")

	// Editing the issue body emails only newly mentioned users.
	mustDo(t, bob, http.StatusOK, http.MethodPatch, "/api/v1/repos/olivia/proj/issues/1",
		map[string]any{"body": "cc @mia and @Carl, also @dave"})
	expectOneEmail(t, env, "dave@example.com", "[olivia/proj] Crash (#1)", "bob mentioned you in issue #1.")
	expectRecipients(t, env, "issue body edit adds mention", "dave")
	mustDo(t, bob, http.StatusOK, http.MethodPatch, "/api/v1/repos/olivia/proj/issues/1",
		map[string]any{"body": "cc @mia and @Carl, also @dave", "title": "Crash!"})
	expectRecipients(t, env, "issue saved again")
	mustDo(t, bob, http.StatusOK, http.MethodPatch, "/api/v1/repos/olivia/proj/issues/1",
		map[string]any{"title": "Crash on start"})
	expectRecipients(t, env, "issue title edit")

	// Editing a comment works the same way. Olivia can write, so she may
	// edit bob's comment; the email names her, the editor.
	comment := mustDo(t, bob, http.StatusCreated, http.MethodPost, "/api/v1/repos/olivia/proj/issues/1/comments",
		map[string]string{"body": "first draft"})
	env.recipients()
	commentPath := fmt.Sprintf("/api/v1/repos/olivia/proj/issues/1/comments/%.0f", comment["comment"].(map[string]any)["id"].(float64))
	mustDo(t, olivia, http.StatusOK, http.MethodPatch, commentPath, map[string]string{"body": "asking @zed"})
	expectOneEmail(t, env, "zed@example.com", "[olivia/proj] Crash on start (#1)", "olivia mentioned you in issue #1.")
	expectRecipients(t, env, "comment edit adds mention", "zed")
	mustDo(t, olivia, http.StatusOK, http.MethodPatch, commentPath, map[string]string{"body": "asking @ZED again"})
	expectRecipients(t, env, "comment edit keeps mention")
}

func TestPullRequestMentionEmails(t *testing.T) {
	env, c := mentionEnv(t, "olivia", "bob", "mia", "dave", "zed", "kim")
	olivia, bob := c["olivia"], c["bob"]
	mustDo(t, olivia, http.StatusCreated, http.MethodPost, "/api/v1/repos", map[string]any{"name": "proj", "init_readme": true})
	mustDo(t, olivia, http.StatusOK, http.MethodPost, "/api/v1/repos/olivia/proj/collaborators", map[string]string{"username": "bob", "permission": "write"})

	workDir := t.TempDir()
	remote := strings.Replace(env.srv.URL, "http://", "http://bob:Password123!@", 1) + "/olivia/proj.git"
	runGitCmd(t, workDir, "clone", remote, "proj")
	repoDir := filepath.Join(workDir, "proj")
	runGitCmd(t, repoDir, "checkout", "-b", "feat")
	if err := os.WriteFile(filepath.Join(repoDir, "feature.txt"), []byte("one\ntwo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repoDir, "add", "feature.txt")
	runGitCmd(t, repoDir, "commit", "-m", "feature")
	runGitCmd(t, repoDir, "push", "origin", "feat")
	env.recipients()

	mustDo(t, bob, http.StatusCreated, http.MethodPost, "/api/v1/repos/olivia/proj/pulls", map[string]any{
		"title": "Add feature", "body": "@mia please look", "base_branch": "main", "head_branch": "feat",
	})
	expectOneEmail(t, env, "mia@example.com", "[olivia/proj] Add feature (#1)", "bob mentioned you in pull request #1.")
	expectRecipients(t, env, "PR opened with mention", "olivia", "mia")

	comment := mustDo(t, olivia, http.StatusCreated, http.MethodPost, "/api/v1/repos/olivia/proj/pulls/1/comments",
		map[string]string{"body": "thanks @dave."})
	expectOneEmail(t, env, "dave@example.com", "[olivia/proj] Add feature (#1)", "olivia mentioned you in pull request #1.")
	expectRecipients(t, env, "PR comment with mention", "bob", "dave")

	// A mention in a review's inline comment counts as a mention in the
	// review. Zed still gets only one email.
	review := mustDo(t, olivia, http.StatusCreated, http.MethodPost, "/api/v1/repos/olivia/proj/pulls/1/reviews", map[string]any{
		"state": "commented", "body": "some notes for @zed",
		"inline_comments": []map[string]any{{"path": "feature.txt", "side": "right", "line": 2, "body": "@zed and @kim: why?"}},
	})
	expectOneEmail(t, env, "zed@example.com", "[olivia/proj] Add feature (#1)", "olivia mentioned you in pull request #1.")
	expectRecipients(t, env, "review with mentions", "bob", "zed", "kim")

	// Edits email only newly mentioned users: PR body, PR comment, and
	// inline comment.
	mustDo(t, bob, http.StatusOK, http.MethodPatch, "/api/v1/repos/olivia/proj/pulls/1", map[string]any{"body": "@mia please look, @zed too"})
	expectRecipients(t, env, "PR body edit adds zed", "zed")
	mustDo(t, bob, http.StatusOK, http.MethodPatch, "/api/v1/repos/olivia/proj/pulls/1", map[string]any{"title": "Add the feature"})
	expectRecipients(t, env, "PR title edit")

	commentPath := fmt.Sprintf("/api/v1/repos/olivia/proj/pulls/1/comments/%.0f", comment["comment"].(map[string]any)["id"].(float64))
	mustDo(t, olivia, http.StatusOK, http.MethodPatch, commentPath, map[string]string{"body": "thanks @dave and @mia"})
	expectOneEmail(t, env, "mia@example.com", "[olivia/proj] Add the feature (#1)", "olivia mentioned you in pull request #1.")
	expectRecipients(t, env, "PR comment edit adds mia", "mia")

	icID := review["inline_comments"].([]any)[0].(map[string]any)["id"].(float64)
	icPath := fmt.Sprintf("/api/v1/repos/olivia/proj/pulls/1/inline-comments/%.0f", icID)
	mustDo(t, bob, http.StatusOK, http.MethodPatch, icPath, map[string]any{"resolved": true})
	expectRecipients(t, env, "inline comment resolved")
	mustDo(t, olivia, http.StatusOK, http.MethodPatch, icPath, map[string]any{"body": "@zed and @kim and @dave: why?"})
	expectRecipients(t, env, "inline comment edit adds dave", "dave")
}

// Hostile: a mention must never tell someone about a private repo they cannot
// read, whether in a new comment or an edit.
func TestMentionsRespectPrivateRepoAccess(t *testing.T) {
	env, c := mentionEnv(t, "olivia", "eve")
	olivia := c["olivia"]
	mustDo(t, olivia, http.StatusCreated, http.MethodPost, "/api/v1/repos", map[string]any{"name": "secret", "is_private": true})
	env.recipients()

	mustDo(t, olivia, http.StatusCreated, http.MethodPost, "/api/v1/repos/olivia/secret/issues",
		map[string]any{"title": "Private plans", "body": "@eve look"})
	expectRecipients(t, env, "stranger mentioned in new issue")
	mustDo(t, olivia, http.StatusOK, http.MethodPatch, "/api/v1/repos/olivia/secret/issues/1", map[string]any{"body": "hey @eve"})
	expectRecipients(t, env, "stranger mentioned in edit")

	// As a collaborator, Eve gets the mention.
	mustDo(t, olivia, http.StatusOK, http.MethodPost, "/api/v1/repos/olivia/secret/collaborators", map[string]string{"username": "eve", "permission": "read"})
	comment := mustDo(t, olivia, http.StatusCreated, http.MethodPost, "/api/v1/repos/olivia/secret/issues/1/comments",
		map[string]string{"body": "@eve welcome"})
	expectRecipients(t, env, "collaborator mentioned", "eve")

	// Once removed, she gets nothing again, even from an edit that mentions
	// her anew.
	resp, _ := olivia.do(http.MethodDelete, "/api/v1/repos/olivia/secret/collaborators/eve", nil, nil)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		t.Fatalf("remove collaborator: %d", resp.StatusCode)
	}
	commentPath := fmt.Sprintf("/api/v1/repos/olivia/secret/issues/1/comments/%.0f", comment["comment"].(map[string]any)["id"].(float64))
	mustDo(t, olivia, http.StatusOK, http.MethodPatch, commentPath, map[string]string{"body": "removed"})
	mustDo(t, olivia, http.StatusOK, http.MethodPatch, commentPath, map[string]string{"body": "@eve are you there?"})
	mustDo(t, olivia, http.StatusCreated, http.MethodPost, "/api/v1/repos/olivia/secret/issues/1/comments",
		map[string]string{"body": "@eve one more"})
	expectRecipients(t, env, "removed collaborator mentioned")
}

// names reads a mentioned_users list from a decoded response.
func names(t *testing.T, resp map[string]any) string {
	t.Helper()
	list, ok := resp["mentioned_users"].([]any)
	if !ok {
		t.Fatalf("mentioned_users missing or not a list: %v", resp["mentioned_users"])
	}
	return fmt.Sprint(list)
}

// The web UI links only mentions of users who exist, using mentioned_users.
// Unknown and inactive names, and names inside code, are left out.
func TestMentionedUsersInIssueResponses(t *testing.T) {
	env, c := mentionEnv(t, "olivia", "bob", "carl", "sleepy")
	olivia := c["olivia"]
	sleepy, err := env.store.GetUserByUsername(context.Background(), "sleepy", true)
	if err != nil {
		t.Fatal(err)
	}
	inactive := false
	if _, err := env.store.UpdateUserAdmin(context.Background(), sleepy.ID, nil, &inactive, nil); err != nil {
		t.Fatal(err)
	}
	mustDo(t, olivia, http.StatusCreated, http.MethodPost, "/api/v1/repos", map[string]any{"name": "proj"})
	mustDo(t, olivia, http.StatusCreated, http.MethodPost, "/api/v1/repos/olivia/proj/issues",
		map[string]any{"title": "Bug", "body": "@Bob @ghost @sleepy `@carl`"})

	// Anonymous viewers of a public repo get the list too.
	detail := mustDo(t, env.newClient(), http.StatusOK, http.MethodGet, "/api/v1/repos/olivia/proj/issues/1", nil)
	if got := names(t, detail); got != "[bob]" {
		t.Fatalf("GET issue: mentioned_users = %s", got)
	}

	comment := mustDo(t, olivia, http.StatusCreated, http.MethodPost, "/api/v1/repos/olivia/proj/issues/1/comments",
		map[string]string{"body": "@carl and @nobody"})
	if got := names(t, comment); got != "[carl]" {
		t.Fatalf("POST comment: mentioned_users = %s", got)
	}
	commentPath := fmt.Sprintf("/api/v1/repos/olivia/proj/issues/1/comments/%.0f", comment["comment"].(map[string]any)["id"].(float64))
	edited := mustDo(t, olivia, http.StatusOK, http.MethodPatch, commentPath, map[string]string{"body": "no mentions"})
	if got := names(t, edited); got != "[]" {
		t.Fatalf("PATCH comment: mentioned_users = %s", got)
	}
	issue := mustDo(t, olivia, http.StatusOK, http.MethodPatch, "/api/v1/repos/olivia/proj/issues/1", map[string]any{"body": "@olivia @carl"})
	if got := names(t, issue); got != "[olivia carl]" {
		t.Fatalf("PATCH issue: mentioned_users = %s", got)
	}
	detail = mustDo(t, olivia, http.StatusOK, http.MethodGet, "/api/v1/repos/olivia/proj/issues/1", nil)
	if got := names(t, detail); got != "[olivia carl]" {
		t.Fatalf("GET issue after edits: mentioned_users = %s", got)
	}
}

func TestMentionedUsersInPullRequestResponses(t *testing.T) {
	env, c := mentionEnv(t, "olivia", "bob", "carl", "dave")
	olivia, bob := c["olivia"], c["bob"]
	mustDo(t, olivia, http.StatusCreated, http.MethodPost, "/api/v1/repos", map[string]any{"name": "proj", "init_readme": true})
	mustDo(t, olivia, http.StatusOK, http.MethodPost, "/api/v1/repos/olivia/proj/collaborators", map[string]string{"username": "bob", "permission": "write"})
	workDir := t.TempDir()
	remote := strings.Replace(env.srv.URL, "http://", "http://bob:Password123!@", 1) + "/olivia/proj.git"
	runGitCmd(t, workDir, "clone", remote, "proj")
	repoDir := filepath.Join(workDir, "proj")
	runGitCmd(t, repoDir, "checkout", "-b", "feat")
	if err := os.WriteFile(filepath.Join(repoDir, "feature.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repoDir, "add", "feature.txt")
	runGitCmd(t, repoDir, "commit", "-m", "feature")
	runGitCmd(t, repoDir, "push", "origin", "feat")

	mustDo(t, bob, http.StatusCreated, http.MethodPost, "/api/v1/repos/olivia/proj/pulls", map[string]any{
		"title": "Feature", "body": "@carl ```@dave```", "base_branch": "main", "head_branch": "feat",
	})
	comment := mustDo(t, olivia, http.StatusCreated, http.MethodPost, "/api/v1/repos/olivia/proj/pulls/1/comments",
		map[string]string{"body": "@bob @ghost"})
	if got := names(t, comment); got != "[bob]" {
		t.Fatalf("POST PR comment: mentioned_users = %s", got)
	}
	review := mustDo(t, olivia, http.StatusCreated, http.MethodPost, "/api/v1/repos/olivia/proj/pulls/1/reviews", map[string]any{
		"state": "commented", "body": "@dave",
		"inline_comments": []map[string]any{{"path": "feature.txt", "side": "right", "line": 1, "body": "@olivia"}},
	})
	if got := names(t, review); got != "[dave]" {
		t.Fatalf("POST review: mentioned_users = %s", got)
	}
	// The inline comment's @olivia is shown as plain text, so it is not listed.
	detail := mustDo(t, olivia, http.StatusOK, http.MethodGet, "/api/v1/repos/olivia/proj/pulls/1", nil)
	if got := names(t, detail); got != "[carl bob dave]" {
		t.Fatalf("GET pull: mentioned_users = %s", got)
	}
	pull := mustDo(t, bob, http.StatusOK, http.MethodPatch, "/api/v1/repos/olivia/proj/pulls/1", map[string]any{"body": "@olivia"})
	if got := names(t, pull); got != "[olivia]" {
		t.Fatalf("PATCH pull: mentioned_users = %s", got)
	}
	commentPath := fmt.Sprintf("/api/v1/repos/olivia/proj/pulls/1/comments/%.0f", comment["comment"].(map[string]any)["id"].(float64))
	edited := mustDo(t, olivia, http.StatusOK, http.MethodPatch, commentPath, map[string]string{"body": "@carl"})
	if got := names(t, edited); got != "[carl]" {
		t.Fatalf("PATCH PR comment: mentioned_users = %s", got)
	}
}

// Hostile: a private repo's mention list is only visible to readers, like
// the rest of the thread.
func TestMentionedUsersHiddenOnPrivateRepo(t *testing.T) {
	_, c := mentionEnv(t, "olivia", "eve")
	olivia := c["olivia"]
	mustDo(t, olivia, http.StatusCreated, http.MethodPost, "/api/v1/repos", map[string]any{"name": "secret", "is_private": true})
	mustDo(t, olivia, http.StatusCreated, http.MethodPost, "/api/v1/repos/olivia/secret/issues",
		map[string]any{"title": "Plans", "body": "@eve"})
	resp, data := c["eve"].do(http.MethodGet, "/api/v1/repos/olivia/secret/issues/1", nil, nil)
	if resp.StatusCode != http.StatusNotFound || strings.Contains(string(data), "mentioned_users") {
		t.Fatalf("stranger GET private issue: %d %s", resp.StatusCode, data)
	}
}

// assignPath is the assignees endpoint of an issue or pull request.
func assignPath(kind string, number int) string {
	return fmt.Sprintf("/api/v1/repos/olivia/proj/%s/%d/assignees", kind, number)
}

func TestIssueAssignedEmails(t *testing.T) {
	f := newApprovalFixture(t, false, 0)
	olivia := f.clients["olivia"]
	issue := mustDo(t, olivia, http.StatusCreated, http.MethodPost, "/api/v1/repos/olivia/proj/issues", map[string]any{"title": "Crash"})
	number := int(issue["issue"].(map[string]any)["number"].(float64))
	path := assignPath("issues", number)
	f.env.recipients()

	// Only the newly assigned user is emailed.
	mustDo(t, olivia, http.StatusOK, http.MethodPut, path, map[string]any{"user_ids": f.idsOf("wanda")})
	expectOneEmail(t, f.env, "wanda@example.com", "[olivia/proj] Crash (#1)", "olivia assigned you to issue #1")
	expectRecipients(t, f.env, "assign wanda", "wanda")

	// Saving the same set again emails nobody.
	mustDo(t, olivia, http.StatusOK, http.MethodPut, path, map[string]any{"user_ids": f.idsOf("wanda")})
	expectRecipients(t, f.env, "same set saved again")

	// Adding a second user emails only that user.
	mustDo(t, olivia, http.StatusOK, http.MethodPut, path, map[string]any{"user_ids": f.idsOf("wanda", "wes")})
	expectRecipients(t, f.env, "add wes", "wes")

	// Removing someone emails nobody.
	mustDo(t, olivia, http.StatusOK, http.MethodPut, path, map[string]any{"user_ids": f.idsOf("wes")})
	expectRecipients(t, f.env, "remove wanda")

	// Assigning yourself emails nobody.
	mustDo(t, olivia, http.StatusOK, http.MethodPut, path, map[string]any{"user_ids": f.idsOf("wes", "olivia")})
	expectRecipients(t, f.env, "self assign")
}

func TestIssueAssignedSkipsPlaceholderAddress(t *testing.T) {
	f := newApprovalFixture(t, false, 0)
	f.env.createAdmin("ghost", "ghost@gitly.local", "AdminPass123!")
	ghost := f.env.newClient()
	ghost.loginAdmin("ghost", "AdminPass123!")
	olivia := f.clients["olivia"]
	mustDo(t, olivia, http.StatusCreated, http.MethodPost, "/api/v1/repos/olivia/proj/issues", map[string]any{"title": "Crash"})
	// A commenter is an eligible assignee.
	mustDo(t, ghost, http.StatusCreated, http.MethodPost, "/api/v1/repos/olivia/proj/issues/1/comments", map[string]string{"body": "hi"})
	f.env.recipients()

	user, err := f.env.store.GetUserByUsername(context.Background(), "ghost", false)
	if err != nil {
		t.Fatal(err)
	}
	mustDo(t, olivia, http.StatusOK, http.MethodPut, assignPath("issues", 1), map[string]any{"user_ids": []int64{user.ID}})
	expectRecipients(t, f.env, "assign placeholder address")
}

func TestPRAssignedEmails(t *testing.T) {
	f := newApprovalFixture(t, false, 1)
	pr := f.openPR(t, "alice", "feat1", "Add feature")
	f.env.recipients()
	path := assignPath("pulls", pr)

	mustDo(t, f.clients["olivia"], http.StatusOK, http.MethodPut, path, map[string]any{"user_ids": f.idsOf("wanda")})
	expectOneEmail(t, f.env, "wanda@example.com", "[olivia/proj] Add feature (#1)", "olivia assigned you to pull request #1")
	expectRecipients(t, f.env, "assign wanda", "wanda")

	mustDo(t, f.clients["olivia"], http.StatusOK, http.MethodPut, path, map[string]any{"user_ids": f.idsOf("wanda")})
	expectRecipients(t, f.env, "same set saved again")

	mustDo(t, f.clients["olivia"], http.StatusOK, http.MethodPut, path, map[string]any{"user_ids": f.idsOf("wanda", "wes")})
	expectRecipients(t, f.env, "add wes", "wes")

	mustDo(t, f.clients["wes"], http.StatusOK, http.MethodPut, path, map[string]any{"user_ids": f.idsOf("wanda", "wes")})
	mustDo(t, f.clients["wes"], http.StatusOK, http.MethodPut, path, map[string]any{"user_ids": f.idsOf("wes")})
	mustDo(t, f.clients["wes"], http.StatusOK, http.MethodPut, path, map[string]any{"user_ids": f.idsOf("wes", "olivia")})
	expectRecipients(t, f.env, "removal and add of olivia by wes", "olivia")
}

// A stranger cannot be assigned on a private repo, so they learn nothing.
func TestAssignPrivateRepoStrangerGetsNoEmail(t *testing.T) {
	f := newApprovalFixture(t, true, 0)
	olivia := f.clients["olivia"]
	mustDo(t, olivia, http.StatusCreated, http.MethodPost, "/api/v1/repos/olivia/proj/issues", map[string]any{"title": "Secret"})
	f.env.recipients()

	resp, data := olivia.do(http.MethodPut, assignPath("issues", 1), map[string]any{"user_ids": f.idsOf("eve")}, nil)
	expectStatus(t, "assign stranger", resp, data, http.StatusBadRequest, assigneeRuleMsg)
	expectRecipients(t, f.env, "stranger refused")
}

func TestCollaboratorAddedEmails(t *testing.T) {
	f := newApprovalFixture(t, true, 0)
	olivia := f.clients["olivia"]
	path := "/api/v1/repos/olivia/proj/collaborators"
	f.env.recipients()

	// Only the new collaborator is emailed, not the other collaborators.
	mustDo(t, olivia, http.StatusOK, http.MethodPost, path, map[string]string{"username": "eve", "permission": "read"})
	expectOneEmail(t, f.env, "eve@example.com", "[olivia/proj] olivia added you as a collaborator", "with read access")
	expectRecipients(t, f.env, "add eve", "eve")

	// Changing the permission emails nobody.
	mustDo(t, olivia, http.StatusOK, http.MethodPost, path, map[string]string{"username": "eve", "permission": "write"})
	expectRecipients(t, f.env, "permission change")

	// Removing then adding again emails again.
	mustDo(t, olivia, http.StatusOK, http.MethodDelete, path+"/eve", nil)
	expectRecipients(t, f.env, "remove eve")
	mustDo(t, olivia, http.StatusOK, http.MethodPost, path, map[string]string{"username": "eve", "permission": "write"})
	expectOneEmail(t, f.env, "eve@example.com", "[olivia/proj] olivia added you as a collaborator", "with write access")
	expectRecipients(t, f.env, "re-add eve", "eve")

	// The owner cannot be added, so no email goes out. A non-owner cannot add.
	resp, data := olivia.do(http.MethodPost, path, map[string]string{"username": "olivia"}, nil)
	expectStatus(t, "add owner", resp, data, http.StatusBadRequest, "")
	resp, data = f.clients["wanda"].do(http.MethodPost, path, map[string]string{"username": "rita"}, nil)
	expectStatus(t, "non-owner adds", resp, data, http.StatusForbidden, "")
	expectRecipients(t, f.env, "refused adds")
}

func TestCollaboratorAddedSkipsInactiveAndPlaceholder(t *testing.T) {
	f := newApprovalFixture(t, false, 0)
	olivia := f.clients["olivia"]
	path := "/api/v1/repos/olivia/proj/collaborators"
	f.env.createAdmin("ghost", "ghost@gitly.local", "AdminPass123!")
	f.env.recipients()

	mustDo(t, olivia, http.StatusOK, http.MethodPost, path, map[string]string{"username": "ghost"})
	expectRecipients(t, f.env, "placeholder address")

	resp, data := f.clients["boss"].do(http.MethodPatch, fmt.Sprintf("/api/v1/admin/users/%d", f.ids["eve"]), map[string]any{"is_active": false}, nil)
	expectStatus(t, "disable eve", resp, data, http.StatusOK, "")
	f.env.recipients()
	mustDo(t, olivia, http.StatusOK, http.MethodPost, path, map[string]string{"username": "eve"})
	expectRecipients(t, f.env, "inactive user")
}

// The response must not leak the target's private fields (the email address).
func TestAddCollaboratorResponseHidesEmail(t *testing.T) {
	f := newApprovalFixture(t, false, 0)
	_, data := f.clients["olivia"].do(http.MethodPost, "/api/v1/repos/olivia/proj/collaborators", map[string]string{"username": "eve"}, nil)
	if strings.Contains(string(data), "eve@example.com") {
		t.Fatalf("response leaks email: %s", data)
	}
}
