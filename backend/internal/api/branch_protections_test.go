package api_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

const bpBase = "/api/v1/repos/olivia/proj/branch-protections"

func bpRule(t *testing.T, data []byte) map[string]any {
	t.Helper()
	rule, _ := decodeMap(t, data)["branch_protection"].(map[string]any)
	if rule == nil {
		t.Fatalf("no branch_protection in %s", data)
	}
	return rule
}

// bpCreate protects branch with the given options (nil for the defaults)
// and returns the rule id.
func bpCreate(t *testing.T, c *apiClient, branch string, opts map[string]any) int64 {
	t.Helper()
	body := map[string]any{"branch": branch}
	for k, v := range opts {
		body[k] = v
	}
	resp, data := c.do(http.MethodPost, bpBase, body, nil)
	expectStatus(t, "create rule "+branch, resp, data, http.StatusCreated, "")
	return int64(bpRule(t, data)["id"].(float64))
}

// bpOptions are the option fields of a rule in JSON.
var bpOptions = []string{
	"restrict_creations", "restrict_updates", "restrict_deletions",
	"require_linear_history", "block_force_pushes", "require_pull_request",
}

// wantBPOptions checks that rule has exactly the options in on turned on.
func wantBPOptions(t *testing.T, rule map[string]any, on ...string) {
	t.Helper()
	for _, k := range bpOptions {
		want := slices.Contains(on, k)
		if rule[k] != want {
			t.Fatalf("%s = %v, want %v in %v", k, rule[k], want, rule)
		}
	}
}

func TestBranchProtectionCRUDAsOwner(t *testing.T) {
	f := newApprovalFixture(t, false, 1)
	olivia := f.clients["olivia"]

	resp, data := olivia.do(http.MethodGet, bpBase, nil, nil)
	expectStatus(t, "empty list", resp, data, http.StatusOK, "")
	if !strings.Contains(string(data), `"branch_protections":[]`) {
		t.Fatalf("empty list should be [], got %s", data)
	}

	// Options left out get the defaults.
	resp, data = olivia.do(http.MethodPost, bpBase, map[string]any{"branch": "main"}, nil)
	expectStatus(t, "create with defaults", resp, data, http.StatusCreated, "")
	rule := bpRule(t, data)
	wantBPOptions(t, rule, "restrict_deletions", "block_force_pushes", "require_pull_request")
	wantKeys := append([]string{"id", "branch", "bypass_users", "created_at", "updated_at"}, bpOptions...)
	if len(rule) != len(wantKeys) {
		t.Fatalf("rule has keys %v, want %v", rule, wantKeys)
	}
	for _, k := range wantKeys {
		if _, ok := rule[k]; !ok {
			t.Fatalf("rule is missing %q: %v", k, rule)
		}
	}
	if rule["branch"] != "main" {
		t.Fatalf("branch = %v", rule["branch"])
	}
	id := int64(rule["id"].(float64))
	idPath := fmt.Sprintf("%s/%d", bpBase, id)

	// Sent options override the defaults, including false.
	resp, data = olivia.do(http.MethodPost, bpBase, map[string]any{
		"branch": "feat1", "restrict_creations": true, "restrict_updates": true,
		"require_pull_request": false, "block_force_pushes": false,
	}, nil)
	expectStatus(t, "create with options", resp, data, http.StatusCreated, "")
	wantBPOptions(t, bpRule(t, data), "restrict_creations", "restrict_updates", "restrict_deletions")

	resp, data = olivia.do(http.MethodGet, bpBase, nil, nil)
	expectStatus(t, "list", resp, data, http.StatusOK, "")
	if !strings.Contains(string(data), `"bypass_users":[]`) || !strings.Contains(string(data), `"branch":"main"`) {
		t.Fatalf("list body: %s", data)
	}

	// PATCH changes only the options sent. The branch cannot change; a
	// branch or pattern field is ignored.
	resp, data = olivia.do(http.MethodPatch, idPath, map[string]any{
		"require_linear_history": true, "require_pull_request": false,
		"branch": "feat1", "pattern": "release/*",
	}, nil)
	expectStatus(t, "patch options", resp, data, http.StatusOK, "")
	rule = bpRule(t, data)
	wantBPOptions(t, rule, "restrict_deletions", "block_force_pushes", "require_linear_history")
	if rule["branch"] != "main" {
		t.Fatalf("patch changed the branch: %s", data)
	}

	// A rule with every option off is rejected and left as it was.
	off := map[string]any{}
	for _, k := range bpOptions {
		off[k] = false
	}
	resp, data = olivia.do(http.MethodPatch, idPath, off, nil)
	expectStatus(t, "patch all off", resp, data, http.StatusBadRequest, "select at least one rule")
	resp, data = olivia.do(http.MethodPatch, idPath, map[string]any{}, nil)
	expectStatus(t, "empty patch", resp, data, http.StatusOK, "")
	wantBPOptions(t, bpRule(t, data), "restrict_deletions", "block_force_pushes", "require_linear_history")

	resp, data = olivia.do(http.MethodDelete, idPath, nil, nil)
	expectStatus(t, "delete", resp, data, http.StatusOK, "")
	resp, data = olivia.do(http.MethodDelete, idPath, nil, nil)
	expectStatus(t, "delete again", resp, data, http.StatusNotFound, "")
}

func TestBranchProtectionAccessControl(t *testing.T) {
	f := newApprovalFixture(t, true, 0)
	body := map[string]any{"branch": "main"}

	for _, tc := range []struct {
		user string
		want int
	}{{"wanda", http.StatusForbidden}, {"rita", http.StatusForbidden}, {"eve", http.StatusNotFound}} {
		c := f.clients[tc.user]
		resp, data := c.do(http.MethodGet, bpBase, nil, nil)
		expectStatus(t, tc.user+" list", resp, data, tc.want, "")
		resp, data = c.do(http.MethodPost, bpBase, body, nil)
		expectStatus(t, tc.user+" create", resp, data, tc.want, "")
	}
	anon := f.env.newClient()
	// A private repo hides itself from anonymous users too.
	resp, data := anon.do(http.MethodGet, bpBase, nil, nil)
	expectStatus(t, "anonymous private", resp, data, http.StatusNotFound, "")

	// Public repo: anonymous gets 401, a non-owner reader gets 403.
	resp, data = f.clients["olivia"].do(http.MethodPost, "/api/v1/repos", map[string]any{"name": "pub", "is_private": false}, nil)
	expectStatus(t, "create public", resp, data, http.StatusCreated, "")
	resp, data = anon.do(http.MethodGet, "/api/v1/repos/olivia/pub/branch-protections", nil, nil)
	expectStatus(t, "anonymous public", resp, data, http.StatusUnauthorized, "")
	resp, data = f.clients["eve"].do(http.MethodPost, "/api/v1/repos/olivia/pub/branch-protections", body, nil)
	expectStatus(t, "eve public create", resp, data, http.StatusForbidden, "")

	// Nothing was created by the rejected calls.
	resp, data = f.clients["olivia"].do(http.MethodGet, bpBase, nil, nil)
	expectStatus(t, "list after", resp, data, http.StatusOK, "")
	if !strings.Contains(string(data), `"branch_protections":[]`) {
		t.Fatalf("rules were created: %s", data)
	}

	// A token without repo:write cannot manage rules, even for the owner.
	resp, data = f.clients["olivia"].do(http.MethodPost, "/api/v1/user/tokens", map[string]any{"name": "ro", "scopes": []string{"repo:read"}}, nil)
	expectStatus(t, "create PAT", resp, data, http.StatusCreated, "")
	pat := f.env.newClient()
	pat.bearer = decodeMap(t, data)["plaintext_token"].(string)
	resp, data = pat.do(http.MethodGet, bpBase, nil, nil)
	expectStatus(t, "read-only PAT list", resp, data, http.StatusForbidden, "")
	resp, data = pat.do(http.MethodPost, bpBase, body, nil)
	expectStatus(t, "read-only PAT create", resp, data, http.StatusForbidden, "")
}

func TestBranchProtectionHostileInput(t *testing.T) {
	f := newApprovalFixture(t, false, 1)
	olivia := f.clients["olivia"]

	for _, p := range []string{
		"refs/heads/x", "../x", "[", strings.Repeat("a", 256), " main", "main ", "", "a//b", `a\b`,
		"release/*", "*", "main?", "a..b", "x.lock", "-x", ".x", "a~1", "a^", "a:b", "a@{1}", "@", "main/", "main.",
	} {
		resp, data := olivia.do(http.MethodPost, bpBase, map[string]any{"branch": p}, nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("branch %q: got %d %s, want 400", p, resp.StatusCode, data)
		}
	}
	// The old pattern field is not a branch.
	resp, data := olivia.do(http.MethodPost, bpBase, map[string]any{"pattern": "main"}, nil)
	expectStatus(t, "pattern field", resp, data, http.StatusBadRequest, "branch is required")
	// A branch name that is not a string.
	resp, data = olivia.do(http.MethodPost, bpBase, map[string]any{"branch": 1}, nil)
	expectStatus(t, "numeric branch", resp, data, http.StatusBadRequest, "")
	resp, data = olivia.do(http.MethodPost, bpBase, map[string]any{"branch": "main", "restrict_updates": "yes"}, nil)
	expectStatus(t, "string option", resp, data, http.StatusBadRequest, "")

	// Every option off.
	off := map[string]any{"branch": "main"}
	for _, k := range bpOptions {
		off[k] = false
	}
	resp, data = olivia.do(http.MethodPost, bpBase, off, nil)
	expectStatus(t, "all options off", resp, data, http.StatusBadRequest, "select at least one rule")

	// Only existing branches can be protected. A valid name is checked
	// before the branch lookup.
	for _, b := range []string{"nope", "feat2", "Main", "refs"} {
		resp, data = olivia.do(http.MethodPost, bpBase, map[string]any{"branch": b}, nil)
		expectStatus(t, "missing branch "+b, resp, data, http.StatusUnprocessableEntity, "branch does not exist")
	}

	id := bpCreate(t, olivia, "main", nil)
	resp, data = olivia.do(http.MethodPost, bpBase, map[string]any{"branch": "main", "restrict_updates": true}, nil)
	expectStatus(t, "duplicate", resp, data, http.StatusConflict, "this branch is already protected")

	// Non-numeric and non-positive ids.
	for _, bad := range []string{"abc", "0", "-1", "1.5"} {
		for _, req := range []struct{ method, suffix string }{
			{http.MethodPatch, ""}, {http.MethodDelete, ""},
			{http.MethodPost, "/bypass"}, {http.MethodDelete, "/bypass/olivia"},
		} {
			resp, data := olivia.do(req.method, bpBase+"/"+bad+req.suffix, map[string]any{"username": "olivia", "require_pull_request": true}, nil)
			if resp.StatusCode != http.StatusNotFound {
				t.Fatalf("%s id %q%s: got %d %s, want 404", req.method, bad, req.suffix, resp.StatusCode, data)
			}
		}
	}

	// A rule id from another repo is not reachable through this repo.
	resp, data = olivia.do(http.MethodPost, "/api/v1/repos", map[string]any{"name": "other", "init_readme": true}, nil)
	expectStatus(t, "create other", resp, data, http.StatusCreated, "")
	resp, data = olivia.do(http.MethodPost, "/api/v1/repos/olivia/other/branch-protections", map[string]any{"branch": "main", "require_pull_request": false}, nil)
	expectStatus(t, "create in other", resp, data, http.StatusCreated, "")
	otherID := int64(bpRule(t, data)["id"].(float64))
	otherPath := fmt.Sprintf("%s/%d", bpBase, otherID)
	resp, data = olivia.do(http.MethodPatch, otherPath, map[string]any{"require_pull_request": true}, nil)
	expectStatus(t, "cross-repo patch", resp, data, http.StatusNotFound, "")
	resp, data = olivia.do(http.MethodPost, otherPath+"/bypass", map[string]any{"username": "olivia"}, nil)
	expectStatus(t, "cross-repo bypass add", resp, data, http.StatusNotFound, "")
	resp, data = olivia.do(http.MethodDelete, otherPath+"/bypass/olivia", nil, nil)
	expectStatus(t, "cross-repo bypass remove", resp, data, http.StatusNotFound, "")
	resp, data = olivia.do(http.MethodDelete, otherPath, nil, nil)
	expectStatus(t, "cross-repo delete", resp, data, http.StatusNotFound, "")
	resp, data = olivia.do(http.MethodGet, "/api/v1/repos/olivia/other/branch-protections", nil, nil)
	expectStatus(t, "other list", resp, data, http.StatusOK, "")
	if !strings.Contains(string(data), `"branch":"main"`) || strings.Contains(string(data), `"require_pull_request":true`) {
		t.Fatalf("rule in other repo was changed: %s", data)
	}
	_ = id
}

func TestBranchProtectionBypassList(t *testing.T) {
	f := newApprovalFixture(t, true, 0)
	olivia := f.clients["olivia"]
	id := bpCreate(t, olivia, "main", nil)
	path := fmt.Sprintf("%s/%d/bypass", bpBase, id)

	resp, data := olivia.do(http.MethodPost, path, map[string]any{"username": "rita"}, nil)
	expectStatus(t, "read collaborator", resp, data, http.StatusUnprocessableEntity, "user must have write access to this repository")
	resp, data = olivia.do(http.MethodPost, path, map[string]any{"username": "eve"}, nil)
	expectStatus(t, "no access", resp, data, http.StatusUnprocessableEntity, "user must have write access to this repository")
	resp, data = olivia.do(http.MethodPost, path, map[string]any{"username": "nobody"}, nil)
	expectStatus(t, "unknown user", resp, data, http.StatusNotFound, "")
	resp, data = olivia.do(http.MethodPost, path, map[string]any{"username": " "}, nil)
	expectStatus(t, "blank user", resp, data, http.StatusBadRequest, "")

	resp, data = olivia.do(http.MethodPost, path, map[string]any{"username": " wanda "}, nil)
	expectStatus(t, "write collaborator", resp, data, http.StatusOK, "")
	resp, data = olivia.do(http.MethodPost, path, map[string]any{"username": "olivia"}, nil)
	expectStatus(t, "owner", resp, data, http.StatusOK, "")
	users, _ := bpRule(t, data)["bypass_users"].([]any)
	if len(users) != 2 {
		t.Fatalf("bypass users: %s", data)
	}

	// A write collaborator cannot edit the list.
	resp, data = f.clients["wanda"].do(http.MethodPost, path, map[string]any{"username": "wes"}, nil)
	expectStatus(t, "collaborator adds bypass", resp, data, http.StatusForbidden, "")

	resp, data = olivia.do(http.MethodDelete, path+"/wes", nil, nil)
	expectStatus(t, "remove user not on list", resp, data, http.StatusNotFound, "")
	resp, data = olivia.do(http.MethodDelete, path+"/wanda", nil, nil)
	expectStatus(t, "remove wanda", resp, data, http.StatusOK, "")
	users, _ = bpRule(t, data)["bypass_users"].([]any)
	if len(users) != 1 {
		t.Fatalf("bypass users after remove: %s", data)
	}
	resp, data = olivia.do(http.MethodDelete, path+"/wanda", nil, nil)
	expectStatus(t, "remove twice", resp, data, http.StatusNotFound, "")
}
