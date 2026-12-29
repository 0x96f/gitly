package protect

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const (
	sha1A = "1111111111111111111111111111111111111111"
	sha1B = "2222222222222222222222222222222222222222"
	zero1 = "0000000000000000000000000000000000000000"
)

var zero256 = strings.Repeat("0", 64)

func TestIsZeroID(t *testing.T) {
	cases := map[string]bool{
		zero1:   true,
		zero256: true,
		"":      false,
		sha1A:   false,
		"0001":  false,
	}
	for id, want := range cases {
		if got := IsZeroID(id); got != want {
			t.Errorf("IsZeroID(%q) = %v, want %v", id, got, want)
		}
	}
}

func TestRuleAny(t *testing.T) {
	if (Rule{Branch: "main"}).Any() {
		t.Fatal("rule with no option reports Any")
	}
	for i, r := range []Rule{
		{RestrictCreations: true},
		{RestrictUpdates: true},
		{RestrictDeletions: true},
		{RequireLinearHistory: true},
		{BlockForcePushes: true},
		{RequirePullRequest: true},
	} {
		if !r.Any() {
			t.Errorf("option %d: Any() = false", i)
		}
	}
}

func TestValidateBranch(t *testing.T) {
	good := []string{"main", "release/1.0", "feature/x-y_z", "a.b", "dev-1", "v1@2", "@x", strings.Repeat("a", 255)}
	for _, p := range good {
		if err := ValidateBranch(p); err != nil {
			t.Errorf("ValidateBranch(%q) = %v, want nil", p, err)
		}
	}

	bad := []string{
		"",
		"refs/heads/x",
		"refs/tags/v1",
		"../x",
		"a/../b",
		"a..b",
		"a//b",
		"/main",
		"main/",
		"main.",
		"-main",
		"-x",
		`a\b`,
		"release/*",
		"*",
		"v?",
		"v[0-9]",
		"[",
		"a]b",
		"a~1",
		"a^2",
		"a:b",
		"x.lock",
		"x.lock/y",
		".hidden",
		"a/.hidden",
		"@",
		"a@{1}",
		" main",
		"main ",
		"ma in",
		"main\n",
		"ma\tin",
		"ma\x00in",
		"ma\x1bin",
		"ma\x7fin",
		"bad\xffutf8",
		strings.Repeat("a", 256),
	}
	for _, p := range bad {
		err := ValidateBranch(p)
		if err == nil {
			t.Errorf("ValidateBranch(%q) = nil, want error", p)
			continue
		}
		// Messages reach API clients; keep them on one line.
		if strings.ContainsAny(err.Error(), "\n\r") {
			t.Errorf("ValidateBranch(%q) message has a newline: %q", p, err.Error())
		}
	}
}

// historyStub returns fixed answers and counts calls.
type historyStub struct {
	ancestor     bool
	merges       bool
	err          error
	ancestorArgs [][2]string
	mergeArgs    [][2]string
}

func (h *historyStub) IsAncestor(ctx context.Context, ancestor, descendant string) (bool, error) {
	h.ancestorArgs = append(h.ancestorArgs, [2]string{ancestor, descendant})
	return h.ancestor, h.err
}

func (h *historyStub) HasMergeCommits(ctx context.Context, old, new string) (bool, error) {
	h.mergeArgs = append(h.mergeArgs, [2]string{old, new})
	return h.merges, h.err
}

func (h *historyStub) calls() int { return len(h.ancestorArgs) + len(h.mergeArgs) }

func wantViolation(t *testing.T, err error, branch, reason string) {
	t.Helper()
	var v *Violation
	if !errors.As(err, &v) {
		t.Fatalf("want *Violation, got %v", err)
	}
	if v.Branch != branch || v.Reason != reason {
		t.Fatalf("violation = %+v, want branch %q reason %q", v, branch, reason)
	}
}

func TestCheck(t *testing.T) {
	ctx := context.Background()
	all := Rule{
		Branch: "main", RestrictCreations: true, RestrictUpdates: true, RestrictDeletions: true,
		RequireLinearHistory: true, BlockForcePushes: true, RequirePullRequest: true,
	}
	del := RefUpdate{Ref: "refs/heads/main", Old: sha1A, New: zero1}
	create := RefUpdate{Ref: "refs/heads/main", Old: zero1, New: sha1A}
	update := RefUpdate{Ref: "refs/heads/main", Old: sha1A, New: sha1B}

	t.Run("restrict deletions", func(t *testing.T) {
		stub := &historyStub{ancestor: true}
		err := Check(ctx, []Rule{{Branch: "main", RestrictDeletions: true}}, del, stub)
		wantViolation(t, err, "main", reasonDelete)
		if stub.calls() != 0 {
			t.Fatalf("history called %d times on delete", stub.calls())
		}
		want := `branch "main" is protected: deleting this branch is not allowed`
		if err.Error() != want {
			t.Fatalf("Error() = %q, want %q", err.Error(), want)
		}
	})

	t.Run("delete with sha256 zero id is rejected", func(t *testing.T) {
		u := RefUpdate{Ref: "refs/heads/main", Old: strings.Repeat("a", 64), New: zero256}
		err := Check(ctx, []Rule{{Branch: "main", RestrictDeletions: true}}, u, &historyStub{})
		wantViolation(t, err, "main", reasonDelete)
	})

	// A delete followed by a create would get around require_pull_request
	// and block_force_pushes, so both block a deletion on their own.
	t.Run("delete is blocked by deletion, pull request, and force push rules", func(t *testing.T) {
		for _, r := range []Rule{
			{Branch: "main", RestrictDeletions: true},
			{Branch: "main", RequirePullRequest: true},
			{Branch: "main", BlockForcePushes: true},
			{Branch: "main", RequirePullRequest: true, BlockForcePushes: true},
		} {
			stub := &historyStub{err: errors.New("boom")}
			wantViolation(t, Check(ctx, []Rule{r}, del, stub), "main", reasonDelete)
			if stub.calls() != 0 {
				t.Fatalf("%+v: history called on delete", r)
			}
		}
	})

	t.Run("delete is allowed by the other options", func(t *testing.T) {
		r := Rule{Branch: "main", RestrictCreations: true, RestrictUpdates: true, RequireLinearHistory: true}
		stub := &historyStub{err: errors.New("boom")}
		if err := Check(ctx, []Rule{r}, del, stub); err != nil {
			t.Fatalf("delete: %v", err)
		}
		if stub.calls() != 0 {
			t.Fatalf("history called on delete")
		}
	})

	t.Run("create with pull request and force push rules is allowed", func(t *testing.T) {
		// The first push into an empty repo must still work when rules exist.
		r := Rule{Branch: "main", RequirePullRequest: true, BlockForcePushes: true}
		stub := &historyStub{err: errors.New("boom")}
		if err := Check(ctx, []Rule{r}, create, stub); err != nil {
			t.Fatalf("create: %v", err)
		}
	})

	t.Run("restrict creations", func(t *testing.T) {
		stub := &historyStub{}
		err := Check(ctx, []Rule{{Branch: "main", RestrictCreations: true, RequireLinearHistory: true}}, create, stub)
		wantViolation(t, err, "main", reasonCreate)
		if stub.calls() != 0 {
			t.Fatalf("history called %d times", stub.calls())
		}
	})

	t.Run("create is allowed by the update options", func(t *testing.T) {
		r := all
		r.RestrictCreations, r.RequireLinearHistory = false, false
		stub := &historyStub{err: errors.New("boom")}
		if err := Check(ctx, []Rule{r}, create, stub); err != nil {
			t.Fatalf("create: %v", err)
		}
		if stub.calls() != 0 {
			t.Fatalf("history called on create")
		}
	})

	t.Run("linear history on create", func(t *testing.T) {
		rules := []Rule{{Branch: "main", RequireLinearHistory: true}}
		stub := &historyStub{merges: true}
		wantViolation(t, Check(ctx, rules, create, stub), "main", reasonLinear)
		if len(stub.mergeArgs) != 1 || stub.mergeArgs[0] != [2]string{zero1, sha1A} || len(stub.ancestorArgs) != 0 {
			t.Fatalf("history calls: merges %v ancestor %v", stub.mergeArgs, stub.ancestorArgs)
		}
		if err := Check(ctx, rules, create, &historyStub{}); err != nil {
			t.Fatalf("linear create: %v", err)
		}
	})

	t.Run("restrict updates", func(t *testing.T) {
		stub := &historyStub{ancestor: true}
		err := Check(ctx, []Rule{all}, update, stub)
		wantViolation(t, err, "main", reasonUpdate)
		if stub.calls() != 0 {
			t.Fatalf("history called %d times", stub.calls())
		}
		// Restrict updates does not block creation or deletion.
		if err := Check(ctx, []Rule{{Branch: "main", RestrictUpdates: true}}, create, stub); err != nil {
			t.Fatalf("create: %v", err)
		}
		if err := Check(ctx, []Rule{{Branch: "main", RestrictUpdates: true}}, del, stub); err != nil {
			t.Fatalf("delete: %v", err)
		}
	})

	t.Run("require PR rejects fast-forward update", func(t *testing.T) {
		stub := &historyStub{ancestor: true}
		err := Check(ctx, []Rule{{Branch: "main", RequirePullRequest: true, BlockForcePushes: true}}, update, stub)
		wantViolation(t, err, "main", reasonPullRequest)
		if stub.calls() != 0 {
			t.Fatalf("history called %d times", stub.calls())
		}
	})

	t.Run("fast-forward is allowed", func(t *testing.T) {
		stub := &historyStub{ancestor: true}
		rules := []Rule{{Branch: "main", BlockForcePushes: true, RequireLinearHistory: true}}
		if err := Check(ctx, rules, update, stub); err != nil {
			t.Fatalf("fast-forward: %v", err)
		}
		if len(stub.ancestorArgs) != 1 || stub.ancestorArgs[0] != [2]string{sha1A, sha1B} {
			t.Fatalf("ancestor calls = %v", stub.ancestorArgs)
		}
		if len(stub.mergeArgs) != 1 || stub.mergeArgs[0] != [2]string{sha1A, sha1B} {
			t.Fatalf("merge calls = %v", stub.mergeArgs)
		}
	})

	t.Run("force push is rejected", func(t *testing.T) {
		stub := &historyStub{ancestor: false}
		err := Check(ctx, []Rule{{Branch: "main", BlockForcePushes: true, RequireLinearHistory: true}}, update, stub)
		wantViolation(t, err, "main", reasonForcePush)
		if len(stub.mergeArgs) != 0 {
			t.Fatalf("merge check ran after force push violation")
		}
	})

	t.Run("force push allowed without block force pushes", func(t *testing.T) {
		stub := &historyStub{ancestor: false}
		if err := Check(ctx, []Rule{{Branch: "main", RestrictDeletions: true}}, update, stub); err != nil {
			t.Fatalf("force push: %v", err)
		}
		if stub.calls() != 0 {
			t.Fatalf("history called %d times", stub.calls())
		}
	})

	t.Run("merge commit rejected by linear history", func(t *testing.T) {
		stub := &historyStub{ancestor: true, merges: true}
		err := Check(ctx, []Rule{{Branch: "main", RequireLinearHistory: true}}, update, stub)
		wantViolation(t, err, "main", reasonLinear)
		if len(stub.ancestorArgs) != 0 {
			t.Fatalf("ancestor check ran without block force pushes")
		}
	})

	t.Run("duplicate rules ask history once", func(t *testing.T) {
		stub := &historyStub{ancestor: true}
		r := Rule{Branch: "main", BlockForcePushes: true, RequireLinearHistory: true}
		if err := Check(ctx, []Rule{r, r, r}, update, stub); err != nil {
			t.Fatalf("update: %v", err)
		}
		if len(stub.ancestorArgs) != 1 || len(stub.mergeArgs) != 1 {
			t.Fatalf("history calls: ancestor %d merges %d", len(stub.ancestorArgs), len(stub.mergeArgs))
		}
	})

	t.Run("matching is exact", func(t *testing.T) {
		stub := &historyStub{err: errors.New("boom")}
		rules := []Rule{all, {Branch: "release/1", RestrictDeletions: true}}
		for _, ref := range []string{"refs/heads/feature", "refs/heads/main2", "refs/heads/feature/main", "refs/heads/Main", "refs/heads/release/1/x", "refs/heads/release"} {
			for _, u := range []RefUpdate{{Ref: ref, Old: sha1A, New: zero1}, {Ref: ref, Old: zero1, New: sha1A}, {Ref: ref, Old: sha1A, New: sha1B}} {
				if err := Check(ctx, rules, u, stub); err != nil {
					t.Fatalf("%+v: %v", u, err)
				}
			}
		}
		if stub.calls() != 0 {
			t.Fatalf("history called %d times", stub.calls())
		}
	})

	t.Run("tags and other refs are ignored", func(t *testing.T) {
		stub := &historyStub{err: errors.New("boom")}
		rules := []Rule{all, {Branch: "refs/tags/main", RestrictDeletions: true}}
		for _, ref := range []string{"refs/tags/main", "refs/notes/main", "main", "refs/heads/", "refs/heads"} {
			for _, u := range []RefUpdate{{Ref: ref, Old: sha1A, New: zero1}, {Ref: ref, Old: zero1, New: sha1A}, {Ref: ref, Old: sha1A, New: sha1B}} {
				if err := Check(ctx, rules, u, stub); err != nil {
					t.Fatalf("%+v: %v", u, err)
				}
			}
		}
		if stub.calls() != 0 {
			t.Fatalf("history called %d times", stub.calls())
		}
	})

	t.Run("one of several rules blocks", func(t *testing.T) {
		stub := &historyStub{ancestor: true}
		rules := []Rule{{Branch: "main", BlockForcePushes: true}, {Branch: "main", RequirePullRequest: true}}
		if err := Check(ctx, rules[:1], update, stub); err != nil {
			t.Fatalf("first rule alone: %v", err)
		}
		wantViolation(t, Check(ctx, rules, update, stub), "main", reasonPullRequest)
	})

	t.Run("history errors propagate", func(t *testing.T) {
		boom := errors.New("boom")
		cases := []struct {
			rule Rule
			u    RefUpdate
		}{
			{Rule{Branch: "main", BlockForcePushes: true}, update},
			{Rule{Branch: "main", RequireLinearHistory: true}, update},
			{Rule{Branch: "main", RequireLinearHistory: true}, create},
		}
		for _, c := range cases {
			err := Check(ctx, []Rule{c.rule}, c.u, &historyStub{err: boom})
			if !errors.Is(err, boom) {
				t.Fatalf("%+v: want boom, got %v", c.rule, err)
			}
			var v *Violation
			if errors.As(err, &v) {
				t.Fatalf("history error must not be a violation")
			}
		}
	})

	t.Run("no rules allows everything", func(t *testing.T) {
		if err := Check(ctx, nil, del, &historyStub{}); err != nil {
			t.Fatalf("no rules: %v", err)
		}
	})
}

func TestCheckMerge(t *testing.T) {
	linear := []Rule{{Branch: "main", RequireLinearHistory: true}}
	for _, strategy := range []string{"squash", "rebase"} {
		if err := CheckMerge(linear, "main", strategy); err != nil {
			t.Fatalf("linear %s: %v", strategy, err)
		}
	}
	err := CheckMerge(linear, "main", "merge")
	wantViolation(t, err, "main", reasonMergeCommit)
	if want := `branch "main" is protected: merge commits are not allowed; use squash or rebase`; err.Error() != want {
		t.Fatalf("Error() = %q, want %q", err.Error(), want)
	}

	restricted := []Rule{{Branch: "main", RestrictUpdates: true}}
	for _, strategy := range []string{"merge", "squash", "rebase"} {
		wantViolation(t, CheckMerge(restricted, "main", strategy), "main", reasonUpdate)
	}

	// A merge satisfies require PR and never force pushes; deletion and
	// creation rules do not apply to a merge.
	others := []Rule{{Branch: "main", RequirePullRequest: true, BlockForcePushes: true, RestrictDeletions: true, RestrictCreations: true}}
	if err := CheckMerge(others, "main", "merge"); err != nil {
		t.Fatalf("other options: %v", err)
	}
	// Rules for other branches do not apply.
	if err := CheckMerge(append(restricted, linear...), "main2", "merge"); err != nil {
		t.Fatalf("other branch: %v", err)
	}
	if err := CheckMerge(nil, "main", "merge"); err != nil {
		t.Fatalf("no rules: %v", err)
	}
}

func TestEncodeDecodeRules(t *testing.T) {
	rules := []Rule{
		{Branch: "main", RequirePullRequest: true, RestrictDeletions: true},
		{Branch: "release/1", RestrictCreations: true, RestrictUpdates: true, RequireLinearHistory: true, BlockForcePushes: true},
	}
	s, err := EncodeRules(rules)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	got, err := DecodeRules(s)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 2 || got[0] != rules[0] || got[1] != rules[1] {
		t.Fatalf("round trip = %+v, want %+v", got, rules)
	}

	empty, err := EncodeRules(nil)
	if err != nil || empty != "[]" {
		t.Fatalf("EncodeRules(nil) = %q, %v", empty, err)
	}
	if got, err := DecodeRules(empty); err != nil || len(got) != 0 {
		t.Fatalf("DecodeRules([]) = %v, %v", got, err)
	}
}

func TestDecodeRulesHostile(t *testing.T) {
	bad := []string{
		"",
		"null",
		"{}",
		`"main"`,
		"[",
		`[{"branch":"main","restrict_deletions":true}] trailing`,
		`[{"branch":"main","restrict_deletions":true}][]`,
		`[{"branch":"main","restrict_deletions":true,"bypass":true}]`,
		`[{"pattern":"main","restrict_deletions":true}]`,
		`[{"branch":"main"}]`,
		`[{"branch":"main","restrict_deletions":false}]`,
		`[{"branch":"","restrict_deletions":true}]`,
		`[{"branch":"refs/heads/main","restrict_deletions":true}]`,
		`[{"branch":"../x","restrict_deletions":true}]`,
		`[{"branch":"release/*","restrict_deletions":true}]`,
		`[{"branch":"[","restrict_deletions":true}]`,
		`[{"branch":"x.lock","restrict_deletions":true}]`,
		`[{"branch":"ma\nin","restrict_deletions":true}]`,
		`[{"branch":1,"restrict_deletions":true}]`,
		`[{"branch":"main","require_pull_request":"yes"}]`,
		`[{"branch":"main","restrict_deletions":1}]`,
	}
	for _, s := range bad {
		if rules, err := DecodeRules(s); err == nil {
			t.Errorf("DecodeRules(%q) = %+v, want error", s, rules)
		}
	}
}
