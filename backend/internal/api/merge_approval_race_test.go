package api_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
)

func mergeRaceRepoID(t *testing.T, f *approvalFixture) int64 {
	t.Helper()
	repo, err := f.env.store.GetRepoByOwnerAndName(context.Background(), "olivia", "proj", nil)
	if err != nil {
		t.Fatal(err)
	}
	return repo.ID
}

func mergeRaceRefExists(f *approvalFixture, repoID int64, ref string) bool {
	_, err := f.env.engine.ResolveRef(context.Background(), repoID, ref)
	return err == nil
}

// mergeRaceSetup builds an approval fixture with required approvals at 100%,
// opens a PR from feat1 as olivia, and requests wanda as reviewer.
func mergeRaceSetup(t *testing.T, extraSettings map[string]any) (*approvalFixture, int64, int) {
	t.Helper()
	f := newApprovalFixture(t, false, 1)
	settings := map[string]any{
		"require_approvals":     true,
		"required_approval_pct": 100,
	}
	for k, v := range extraSettings {
		settings[k] = v
	}
	resp, data := f.patchRepo(t, "olivia", settings)
	expectStatus(t, "enable approvals", resp, data, http.StatusOK, "")
	number := f.openPR(t, "olivia", "feat1", "Merge approval race")
	resp, data = f.setReviewers(t, "olivia", number, "wanda")
	expectStatus(t, "set reviewers", resp, data, http.StatusOK, "")
	return f, mergeRaceRepoID(t, f), number
}

// withMergeHook installs hook for one merge request, clears it afterward, and
// asserts on the test goroutine that the hook ran once and succeeded.
func withMergeHook(
	t *testing.T,
	f *approvalFixture,
	hook func() error,
	doMerge func() (*http.Response, []byte),
) (*http.Response, []byte) {
	t.Helper()
	var (
		mu        sync.Mutex
		hookCalls int
		hookErr   error
	)
	f.env.apiSrv.SetMergeHook(func() {
		err := hook()
		mu.Lock()
		hookCalls++
		hookErr = err
		mu.Unlock()
	})
	defer f.env.apiSrv.SetMergeHook(nil)

	resp, data := doMerge()
	mu.Lock()
	calls, err := hookCalls, hookErr
	mu.Unlock()
	if calls != 1 {
		t.Fatalf("mergeHook ran %d times, want 1 (merge response: %d %s)", calls, resp.StatusCode, data)
	}
	if err != nil {
		t.Fatalf("mergeHook failed: %v", err)
	}
	return resp, data
}

func checkHookStatus(step string, resp *http.Response, data []byte, want ...int) error {
	for _, w := range want {
		if resp.StatusCode == w {
			return nil
		}
	}
	return fmt.Errorf("%s: got %d %s, want %v", step, resp.StatusCode, data, want)
}

func assertMergeBlocked(t *testing.T, f *approvalFixture, number int, mainBefore string) {
	t.Helper()
	if got := staleMainSHA(t, f); got != mainBefore {
		t.Fatalf("main moved on refused merge: %s -> %s", mainBefore, got)
	}
	if state := f.getPull(t, number)["state"]; state != "open" {
		t.Fatalf("PR #%d state = %v, want open", number, state)
	}
}

func TestMergeApprovalRaceChangesRequested(t *testing.T) {
	t.Run("existing reviewer", func(t *testing.T) {
		f, repoID, number := mergeRaceSetup(t, nil)
		resp, data := f.review(t, "wanda", number, "approved")
		expectStatus(t, "wanda approves", resp, data, http.StatusCreated, "")

		f.env.mailer.Wait()
		f.env.mailbox.clear()
		mainBefore := staleMainSHA(t, f)

		resp, data = withMergeHook(t, f, func() error {
			r, d := f.review(t, "wanda", number, "changes_requested")
			return checkHookStatus("wanda requests changes", r, d, http.StatusCreated)
		}, func() (*http.Response, []byte) {
			return f.clients["olivia"].do(http.MethodPost, fmt.Sprintf("/api/v1/repos/olivia/proj/pulls/%d/merge", number), map[string]any{
				"strategy":         "merge",
				"delete_branch":    true,
				"bypass_approvals": false,
			}, nil)
		})

		expectStatus(t, "merge after concurrent changes_requested", resp, data, http.StatusConflict, "changes requested")
		assertMergeBlocked(t, f, number, mainBefore)
		if !mergeRaceRefExists(f, repoID, "refs/heads/feat1") {
			t.Fatal("head branch feat1 was deleted despite refused merge")
		}

		f.env.mailer.Wait()
		for _, msg := range f.env.mailbox.all() {
			if strings.Contains(msg.Text, "merged pull request") || strings.Contains(msg.HTML, "merged pull request") {
				t.Fatalf("unexpected merge email sent to %s: %q", msg.To, msg.Text)
			}
		}
		if msgs := f.env.mailbox.to("wanda@example.com"); len(msgs) != 0 {
			t.Fatalf("expected no email to wanda after refused merge, got %d: %+v", len(msgs), msgs)
		}
	})

	t.Run("auto-added reviewer", func(t *testing.T) {
		f, repoID, number := mergeRaceSetup(t, nil)
		resp, data := f.review(t, "wanda", number, "approved")
		expectStatus(t, "wanda approves", resp, data, http.StatusCreated, "")

		mainBefore := staleMainSHA(t, f)
		resp, data = withMergeHook(t, f, func() error {
			r, d := f.review(t, "wes", number, "changes_requested")
			return checkHookStatus("wes requests changes", r, d, http.StatusCreated)
		}, func() (*http.Response, []byte) {
			return f.clients["olivia"].do(http.MethodPost, fmt.Sprintf("/api/v1/repos/olivia/proj/pulls/%d/merge", number), map[string]any{
				"strategy":         "merge",
				"delete_branch":    true,
				"bypass_approvals": false,
			}, nil)
		})

		expectStatus(t, "merge after concurrent auto-added changes_requested", resp, data, http.StatusConflict, "changes requested")
		assertMergeBlocked(t, f, number, mainBefore)
		if !mergeRaceRefExists(f, repoID, "refs/heads/feat1") {
			t.Fatal("head branch feat1 was deleted despite refused merge")
		}
		if got := staleReviewerState(t, f, number, "wes"); got != "changes_requested" {
			t.Fatalf("wes reviewer state = %s, want changes_requested", got)
		}
	})
}

func TestMergeApprovalRaceReviewerAdded(t *testing.T) {
	f, _, number := mergeRaceSetup(t, nil)
	resp, data := f.review(t, "wanda", number, "approved")
	expectStatus(t, "wanda approves", resp, data, http.StatusCreated, "")

	mainBefore := staleMainSHA(t, f)
	resp, data = withMergeHook(t, f, func() error {
		r, d := f.setReviewers(t, "olivia", number, "wanda", "wes")
		return checkHookStatus("add wes reviewer", r, d, http.StatusOK)
	}, func() (*http.Response, []byte) {
		return f.merge(t, "olivia", number, false)
	})

	expectStatus(t, "merge after concurrent reviewer added", resp, data, http.StatusConflict, "1 of 2 required approvals")
	assertMergeBlocked(t, f, number, mainBefore)
}

func TestMergeApprovalRaceApproverDowngraded(t *testing.T) {
	f, _, number := mergeRaceSetup(t, nil)
	resp, data := f.review(t, "wanda", number, "approved")
	expectStatus(t, "wanda approves", resp, data, http.StatusCreated, "")

	mainBefore := staleMainSHA(t, f)
	resp, data = withMergeHook(t, f, func() error {
		r, d := f.clients["olivia"].do(http.MethodPost, "/api/v1/repos/olivia/proj/collaborators", map[string]string{
			"username":   "wanda",
			"permission": "read",
		}, nil)
		return checkHookStatus("downgrade wanda to read", r, d, http.StatusOK, http.StatusCreated)
	}, func() (*http.Response, []byte) {
		return f.merge(t, "olivia", number, false)
	})

	expectStatus(t, "merge after concurrent approver downgrade", resp, data, http.StatusConflict, "no reviewers requested")
	assertMergeBlocked(t, f, number, mainBefore)
}

func TestMergeApprovalRaceApprovalsEnabledMidMerge(t *testing.T) {
	f := newApprovalFixture(t, false, 1)
	number := f.openPR(t, "olivia", "feat1", "Approvals enabled mid-merge")

	mainBefore := staleMainSHA(t, f)
	resp, data := withMergeHook(t, f, func() error {
		r, d := f.patchRepo(t, "olivia", map[string]any{"require_approvals": true})
		return checkHookStatus("enable require_approvals", r, d, http.StatusOK)
	}, func() (*http.Response, []byte) {
		return f.merge(t, "olivia", number, false)
	})

	expectStatus(t, "merge after require_approvals enabled mid-merge", resp, data, http.StatusConflict, "no reviewers requested")
	assertMergeBlocked(t, f, number, mainBefore)
}

func TestMergeApprovalRaceHostileNonOwnerBypass(t *testing.T) {
	f, _, number := mergeRaceSetup(t, nil)
	resp, data := f.review(t, "wanda", number, "approved")
	expectStatus(t, "wanda approves", resp, data, http.StatusCreated, "")

	mainBefore := staleMainSHA(t, f)
	resp, data = withMergeHook(t, f, func() error {
		r, d := f.review(t, "wanda", number, "changes_requested")
		return checkHookStatus("wanda requests changes", r, d, http.StatusCreated)
	}, func() (*http.Response, []byte) {
		return f.merge(t, "wes", number, true)
	})

	expectStatus(t, "non-owner bypass after concurrent changes_requested", resp, data, http.StatusForbidden, "only the repository owner can bypass required approvals")
	assertMergeBlocked(t, f, number, mainBefore)
}

func TestMergeApprovalRaceOwnerBypassTransitions(t *testing.T) {
	t.Run("satisfied to unmet during merge", func(t *testing.T) {
		f, _, number := mergeRaceSetup(t, map[string]any{"record_approval_bypass": true})
		resp, data := f.review(t, "wanda", number, "approved")
		expectStatus(t, "wanda approves", resp, data, http.StatusCreated, "")

		logs := captureLog(t)
		resp, data = withMergeHook(t, f, func() error {
			r, d := f.review(t, "wanda", number, "changes_requested")
			return checkHookStatus("wanda requests changes", r, d, http.StatusCreated)
		}, func() (*http.Response, []byte) {
			return f.merge(t, "olivia", number, true)
		})

		expectStatus(t, "owner bypass after satisfied->unmet race", resp, data, http.StatusOK, "")
		merged := decodeMap(t, data)["pull"].(map[string]any)
		if merged["state"] != "merged" {
			t.Fatalf("merged PR state = %v, want merged", merged["state"])
		}
		by, _ := merged["approvals_bypassed_by"].(map[string]any)
		if by == nil || by["username"] != "olivia" {
			t.Fatalf("approvals_bypassed_by = %v, want olivia (%s)", merged["approvals_bypassed_by"], data)
		}
		if got, _ := f.getPull(t, number)["approvals_bypassed_by"].(map[string]any); got == nil || got["username"] != "olivia" {
			t.Fatalf("GET pull approvals_bypassed_by = %v, want olivia", got)
		}
		wantLog := "merged by olivia without required approvals (changes requested)"
		if !strings.Contains(logs.String(), wantLog) {
			t.Fatalf("log = %q, want substring %q", logs.String(), wantLog)
		}
	})

	t.Run("unmet to satisfied during merge", func(t *testing.T) {
		f, _, number := mergeRaceSetup(t, map[string]any{"record_approval_bypass": true})

		logs := captureLog(t)
		resp, data := withMergeHook(t, f, func() error {
			r, d := f.review(t, "wanda", number, "approved")
			return checkHookStatus("wanda approves", r, d, http.StatusCreated)
		}, func() (*http.Response, []byte) {
			return f.merge(t, "olivia", number, true)
		})

		expectStatus(t, "owner merge after unmet->satisfied race", resp, data, http.StatusOK, "")
		merged := decodeMap(t, data)["pull"].(map[string]any)
		if merged["state"] != "merged" {
			t.Fatalf("merged PR state = %v, want merged", merged["state"])
		}
		if merged["approvals_bypassed_by"] != nil {
			t.Fatalf("approvals_bypassed_by = %v, want nil (%s)", merged["approvals_bypassed_by"], data)
		}
		if got := f.getPull(t, number)["approvals_bypassed_by"]; got != nil {
			t.Fatalf("GET pull approvals_bypassed_by = %v, want nil", got)
		}
		if strings.Contains(logs.String(), "without required approvals") {
			t.Fatalf("log unexpectedly recorded bypass: %q", logs.String())
		}
	})
}
