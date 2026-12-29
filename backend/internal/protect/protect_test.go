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

func TestMatches(t *testing.T) {
	cases := []struct {
		pattern, branch string
		want            bool
	}{
		{"main", "main", true},
		{"main", "main2", false},
		{"main", "feature/main", false},
		{"release/*", "release/1.0", true},
		{"release/*", "release/a/b", false},
		{"release/*", "release", false},
		{"release/*/*", "release/a/b", true},
		{"v?", "v1", true},
		{"v[0-9]", "v7", true},
		{"v[0-9]", "vx", false},
		{"*", "main", true},
		{"*", "feature/x", false},
		{"[", "[", false}, // bad pattern matches nothing
	}
	for _, c := range cases {
		if got := Matches(c.pattern, c.branch); got != c.want {
			t.Errorf("Matches(%q, %q) = %v, want %v", c.pattern, c.branch, got, c.want)
		}
	}
}

func TestValidatePattern(t *testing.T) {
	good := []string{"main", "release/*", "v[0-9]*", "feature/?", "*", "a.b", "dev-1", strings.Repeat("a", 255)}
	for _, p := range good {
		if err := ValidatePattern(p); err != nil {
			t.Errorf("ValidatePattern(%q) = %v, want nil", p, err)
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
		"-main",
		`a\b`,
		"[",
		"a[b",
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
		err := ValidatePattern(p)
		if err == nil {
			t.Errorf("ValidatePattern(%q) = nil, want error", p)
			continue
		}
		// Messages reach API clients; keep them on one line.
		if strings.ContainsAny(err.Error(), "\n\r") {
			t.Errorf("ValidatePattern(%q) message has a newline: %q", p, err.Error())
		}
	}
}

// ancestorStub returns a fixed answer and counts calls.
type ancestorStub struct {
	result bool
	err    error
	calls  int
}

func (a *ancestorStub) fn(ctx context.Context, ancestor, descendant string) (bool, error) {
	a.calls++
	return a.result, a.err
}

func wantViolation(t *testing.T, err error, pattern, reason string) {
	t.Helper()
	var v *Violation
	if !errors.As(err, &v) {
		t.Fatalf("want *Violation, got %v", err)
	}
	if v.Pattern != pattern || v.Reason != reason {
		t.Fatalf("violation = %+v, want pattern %q reason %q", v, pattern, reason)
	}
}

func TestCheck(t *testing.T) {
	ctx := context.Background()
	main := []Rule{{Pattern: "main"}}
	mainPR := []Rule{{Pattern: "main", RequirePullRequest: true}}

	t.Run("delete is rejected", func(t *testing.T) {
		stub := &ancestorStub{result: true}
		err := Check(ctx, main, RefUpdate{Ref: "refs/heads/main", Old: sha1A, New: zero1}, stub.fn)
		wantViolation(t, err, "main", reasonDelete)
		if stub.calls != 0 {
			t.Fatalf("isAncestor called %d times on delete", stub.calls)
		}
	})

	t.Run("delete with sha256 zero id is rejected", func(t *testing.T) {
		stub := &ancestorStub{result: true}
		err := Check(ctx, main, RefUpdate{Ref: "refs/heads/main", Old: strings.Repeat("a", 64), New: zero256}, stub.fn)
		wantViolation(t, err, "main", reasonDelete)
	})

	t.Run("create is allowed even with require PR", func(t *testing.T) {
		stub := &ancestorStub{}
		if err := Check(ctx, mainPR, RefUpdate{Ref: "refs/heads/main", Old: zero1, New: sha1A}, stub.fn); err != nil {
			t.Fatalf("create: %v", err)
		}
		if stub.calls != 0 {
			t.Fatalf("isAncestor called on create")
		}
	})

	t.Run("require PR rejects fast-forward update", func(t *testing.T) {
		stub := &ancestorStub{result: true}
		err := Check(ctx, mainPR, RefUpdate{Ref: "refs/heads/main", Old: sha1A, New: sha1B}, stub.fn)
		wantViolation(t, err, "main", reasonPullRequest)
	})

	t.Run("fast-forward is allowed", func(t *testing.T) {
		stub := &ancestorStub{result: true}
		if err := Check(ctx, main, RefUpdate{Ref: "refs/heads/main", Old: sha1A, New: sha1B}, stub.fn); err != nil {
			t.Fatalf("fast-forward: %v", err)
		}
		if stub.calls != 1 {
			t.Fatalf("isAncestor calls = %d, want 1", stub.calls)
		}
	})

	t.Run("force push is rejected", func(t *testing.T) {
		stub := &ancestorStub{result: false}
		err := Check(ctx, main, RefUpdate{Ref: "refs/heads/main", Old: sha1A, New: sha1B}, stub.fn)
		wantViolation(t, err, "main", reasonForcePush)
		want := `branch "main" is protected by rule "main": force pushes are not allowed`
		if err.Error() != want {
			t.Fatalf("Error() = %q, want %q", err.Error(), want)
		}
	})

	t.Run("non-matching branch skips isAncestor", func(t *testing.T) {
		stub := &ancestorStub{result: false}
		rules := []Rule{{Pattern: "main"}, {Pattern: "release/*", RequirePullRequest: true}}
		for _, ref := range []string{"refs/heads/feature", "refs/heads/release/a/b"} {
			if err := Check(ctx, rules, RefUpdate{Ref: ref, Old: sha1A, New: zero1}, stub.fn); err != nil {
				t.Fatalf("%s: %v", ref, err)
			}
			if err := Check(ctx, rules, RefUpdate{Ref: ref, Old: sha1A, New: sha1B}, stub.fn); err != nil {
				t.Fatalf("%s: %v", ref, err)
			}
		}
		if stub.calls != 0 {
			t.Fatalf("isAncestor called %d times", stub.calls)
		}
	})

	t.Run("tags and other refs are ignored", func(t *testing.T) {
		stub := &ancestorStub{err: errors.New("boom")}
		rules := []Rule{{Pattern: "*", RequirePullRequest: true}, {Pattern: "main"}}
		for _, ref := range []string{"refs/tags/main", "refs/notes/main", "main", "refs/heads/", "refs/heads"} {
			if err := Check(ctx, rules, RefUpdate{Ref: ref, Old: sha1A, New: zero1}, stub.fn); err != nil {
				t.Fatalf("%s delete: %v", ref, err)
			}
			if err := Check(ctx, rules, RefUpdate{Ref: ref, Old: sha1A, New: sha1B}, stub.fn); err != nil {
				t.Fatalf("%s update: %v", ref, err)
			}
		}
		if stub.calls != 0 {
			t.Fatalf("isAncestor called %d times", stub.calls)
		}
	})

	t.Run("one of several matching rules blocks", func(t *testing.T) {
		stub := &ancestorStub{result: true}
		rules := []Rule{{Pattern: "rel*"}, {Pattern: "release/*", RequirePullRequest: true}, {Pattern: "other"}}
		// Plain rule alone allows the fast-forward.
		if err := Check(ctx, rules[:1], RefUpdate{Ref: "refs/heads/release", Old: sha1A, New: sha1B}, stub.fn); err != nil {
			t.Fatalf("plain rule: %v", err)
		}
		err := Check(ctx, rules, RefUpdate{Ref: "refs/heads/release/1", Old: sha1A, New: sha1B}, stub.fn)
		wantViolation(t, err, "release/*", reasonPullRequest)
	})

	t.Run("isAncestor error propagates", func(t *testing.T) {
		boom := errors.New("boom")
		stub := &ancestorStub{err: boom}
		err := Check(ctx, main, RefUpdate{Ref: "refs/heads/main", Old: sha1A, New: sha1B}, stub.fn)
		if !errors.Is(err, boom) {
			t.Fatalf("want boom, got %v", err)
		}
		var v *Violation
		if errors.As(err, &v) {
			t.Fatalf("isAncestor error must not be a violation")
		}
	})

	t.Run("no rules allows everything", func(t *testing.T) {
		stub := &ancestorStub{}
		if err := Check(ctx, nil, RefUpdate{Ref: "refs/heads/main", Old: sha1A, New: zero1}, stub.fn); err != nil {
			t.Fatalf("no rules: %v", err)
		}
	})
}

func TestEncodeDecodeRules(t *testing.T) {
	rules := []Rule{{Pattern: "main", RequirePullRequest: true}, {Pattern: "release/*"}}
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
		`[{"pattern":"main"}] trailing`,
		`[{"pattern":"main"}][]`,
		`[{"pattern":"main","bypass":true}]`,
		`[{"pattern":""}]`,
		`[{"pattern":"refs/heads/main"}]`,
		`[{"pattern":"../x"}]`,
		`[{"pattern":"["}]`,
		`[{"pattern":"ma\nin"}]`,
		`[{"pattern":1}]`,
		`[{"pattern":"main","require_pull_request":"yes"}]`,
	}
	for _, s := range bad {
		if rules, err := DecodeRules(s); err == nil {
			t.Errorf("DecodeRules(%q) = %+v, want error", s, rules)
		}
	}
}
