// Package protect holds the protected branch rules and the checks that
// enforce them on ref updates. It is a leaf package: the store, the API,
// and the pre-receive hook all use it, so it must not import any of them.
package protect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"unicode/utf8"
)

// EnvRules is the environment variable that carries the pusher's rules, as
// JSON, from the server to the pre-receive hook. It deliberately has no
// GITLY_ prefix: the infra env coverage test treats every GITLY_* string in
// Go code as a deploy setting.
const EnvRules = "GITLYHOOK_RULES"

// HookName is the file name of the hook. The gitly binary acts as the hook
// when it is started through a symlink with this name.
const HookName = "pre-receive"

// maxPatternLen is the longest pattern ValidatePattern accepts, in bytes.
const maxPatternLen = 255

// branchRefPrefix is the only ref namespace that rules protect.
const branchRefPrefix = "refs/heads/"

// Rule is one protected branch rule as the checks see it. The store keeps
// more fields (id, bypass users); this is only what enforcement needs.
type Rule struct {
	Pattern            string `json:"pattern"`
	RequirePullRequest bool   `json:"require_pull_request"`
}

// RefUpdate is one ref change. Ref is the full ref name (refs/heads/main).
// Old and New are hex object IDs. An all-zero ID of any length (SHA-1 or
// SHA-256) means the ref does not exist on that side.
type RefUpdate struct{ Ref, Old, New string }

// AncestorFunc reports whether ancestor is an ancestor of descendant (or the
// same commit). Check uses it to tell a fast-forward from a force push.
type AncestorFunc func(ctx context.Context, ancestor, descendant string) (bool, error)

// Violation is the error Check returns when a rule blocks an update.
type Violation struct {
	Ref     string // full ref name
	Pattern string // pattern of the rule that blocked the update
	Reason  string // for example "force pushes are not allowed"
}

// Error describes the violation in a line that is safe to show the pusher.
func (v *Violation) Error() string {
	branch := strings.TrimPrefix(v.Ref, branchRefPrefix)
	return fmt.Sprintf("branch %q is protected by rule %q: %s", branch, v.Pattern, v.Reason)
}

// Reasons used in violations.
const (
	reasonDelete      = "deleting a protected branch is not allowed"
	reasonPullRequest = "changes must be made through a pull request"
	reasonForcePush   = "force pushes are not allowed"
)

// IsZeroID reports whether id is the all-zero object ID that Git uses for a
// missing ref. The empty string is not a zero ID, so a missing value never
// counts as "branch is being created".
func IsZeroID(id string) bool {
	if id == "" {
		return false
	}
	for i := 0; i < len(id); i++ {
		if id[i] != '0' {
			return false
		}
	}
	return true
}

// ValidatePattern checks that p is a usable branch pattern: a branch name
// without refs/heads/, optionally with the glob characters *, ?, and [...].
// The error messages are short and meant for users.
func ValidatePattern(p string) error {
	switch {
	case p == "":
		return errors.New("pattern is required")
	case len(p) > maxPatternLen:
		return fmt.Errorf("pattern must be at most %d bytes", maxPatternLen)
	case !utf8.ValidString(p):
		return errors.New("pattern must be valid UTF-8")
	}
	for _, r := range p {
		if r <= ' ' || r == 0x7f {
			return errors.New("pattern must not contain spaces or control characters")
		}
	}
	switch {
	case strings.HasPrefix(p, "refs/"):
		return errors.New("pattern must be a branch name without refs/heads/")
	case strings.HasPrefix(p, "/"), strings.HasPrefix(p, "-"):
		return errors.New("pattern must not start with / or -")
	case strings.HasSuffix(p, "/"):
		return errors.New("pattern must not end with /")
	case strings.Contains(p, ".."):
		return errors.New("pattern must not contain ..")
	case strings.Contains(p, "//"):
		return errors.New("pattern must not contain //")
	case strings.Contains(p, `\`):
		return errors.New(`pattern must not contain \`)
	}
	if _, err := path.Match(p, "x"); err != nil {
		return errors.New("pattern is not a valid glob")
	}
	return nil
}

// Matches reports whether branch (a short name such as "release/1.0")
// matches pattern. It uses path.Match, so * and ? do not cross a /. A bad
// pattern matches nothing.
func Matches(pattern, branch string) bool {
	ok, err := path.Match(pattern, branch)
	return err == nil && ok
}

// Check applies every rule that matches the updated branch and returns the
// first *Violation, or nil if the update is allowed. Refs outside
// refs/heads/ are never protected. isAncestor is called at most once, and
// only when a matching rule needs to tell a fast-forward from a force push.
// An isAncestor error is returned as is, so callers can reject the push.
func Check(ctx context.Context, rules []Rule, u RefUpdate, isAncestor AncestorFunc) error {
	branch, ok := strings.CutPrefix(u.Ref, branchRefPrefix)
	if !ok || branch == "" {
		return nil
	}

	ancestryKnown := false
	fastForward := false
	for _, r := range rules {
		if !Matches(r.Pattern, branch) {
			continue
		}
		switch {
		case IsZeroID(u.New):
			return &Violation{Ref: u.Ref, Pattern: r.Pattern, Reason: reasonDelete}
		case IsZeroID(u.Old):
			// Creating a branch is allowed by every rule.
			continue
		case r.RequirePullRequest:
			return &Violation{Ref: u.Ref, Pattern: r.Pattern, Reason: reasonPullRequest}
		}
		if !ancestryKnown {
			ff, err := isAncestor(ctx, u.Old, u.New)
			if err != nil {
				return err
			}
			fastForward, ancestryKnown = ff, true
		}
		if !fastForward {
			return &Violation{Ref: u.Ref, Pattern: r.Pattern, Reason: reasonForcePush}
		}
	}
	return nil
}

// EncodeRules returns rules as JSON for the EnvRules variable. A nil slice
// encodes as an empty list.
func EncodeRules(rules []Rule) (string, error) {
	if rules == nil {
		rules = []Rule{}
	}
	b, err := json.Marshal(rules)
	if err != nil {
		return "", fmt.Errorf("encode protected branch rules: %w", err)
	}
	return string(b), nil
}

// DecodeRules parses the JSON written by EncodeRules. It rejects anything
// that is not a single JSON array of rules, unknown fields, and invalid
// patterns, so the hook can fail closed on bad input.
func DecodeRules(s string) ([]Rule, error) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.DisallowUnknownFields()
	var rules []Rule
	if err := dec.Decode(&rules); err != nil {
		return nil, fmt.Errorf("decode protected branch rules: %w", err)
	}
	if rules == nil {
		return nil, errors.New("decode protected branch rules: not a JSON array")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("decode protected branch rules: trailing data")
	}
	for _, r := range rules {
		if err := ValidatePattern(r.Pattern); err != nil {
			return nil, fmt.Errorf("decode protected branch rules: %w", err)
		}
	}
	return rules, nil
}
