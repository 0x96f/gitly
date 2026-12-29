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

// maxBranchLen is the longest branch name ValidateBranch accepts, in bytes.
const maxBranchLen = 255

// branchRefPrefix is the only ref namespace that rules protect.
const branchRefPrefix = "refs/heads/"

// Rule is one protected branch rule as the checks see it. The store keeps
// more fields (id, bypass users); this is only what enforcement needs.
// Branch is the exact short branch name, such as "main". Each option turns
// on one restriction.
type Rule struct {
	Branch               string `json:"branch"`
	RestrictCreations    bool   `json:"restrict_creations"`
	RestrictUpdates      bool   `json:"restrict_updates"`
	RestrictDeletions    bool   `json:"restrict_deletions"`
	RequireLinearHistory bool   `json:"require_linear_history"`
	BlockForcePushes     bool   `json:"block_force_pushes"`
	RequirePullRequest   bool   `json:"require_pull_request"`
}

// Any reports whether at least one option of the rule is on. A rule with
// no option on protects nothing, so the store and the hook reject it.
func (r Rule) Any() bool {
	return r.RestrictCreations || r.RestrictUpdates || r.RestrictDeletions ||
		r.RequireLinearHistory || r.BlockForcePushes || r.RequirePullRequest
}

// RefUpdate is one ref change. Ref is the full ref name (refs/heads/main).
// Old and New are hex object IDs. An all-zero ID of any length (SHA-1 or
// SHA-256) means the ref does not exist on that side.
type RefUpdate struct{ Ref, Old, New string }

// History answers questions about commits. The hook implements it with git
// in the hook environment, where the pushed objects are visible.
type History interface {
	// IsAncestor reports whether ancestor is an ancestor of descendant (or
	// the same commit). Check uses it to tell a fast-forward from a force
	// push.
	IsAncestor(ctx context.Context, ancestor, descendant string) (bool, error)
	// HasMergeCommits reports whether the update adds a merge commit. For
	// an update it looks at old..new. For a creation (old is the zero ID)
	// it looks at the commits of new that no ref has yet, because in
	// pre-receive the refs have not moved.
	HasMergeCommits(ctx context.Context, old, new string) (bool, error)
}

// Violation is the error Check and CheckMerge return when a rule blocks an
// update.
type Violation struct {
	Ref    string // full ref name
	Branch string // branch of the rule that blocked the update
	Reason string // for example "force pushes are not allowed"
}

// Error describes the violation in a line that is safe to show the pusher.
func (v *Violation) Error() string {
	return fmt.Sprintf("branch %q is protected: %s", v.Branch, v.Reason)
}

// Reasons used in violations.
const (
	reasonCreate      = "creating this branch is not allowed"
	reasonUpdate      = "updating this branch is not allowed"
	reasonDelete      = "deleting this branch is not allowed"
	reasonPullRequest = "changes must be made through a pull request"
	reasonForcePush   = "force pushes are not allowed"
	reasonLinear      = "merge commits are not allowed; the history must be linear"
	reasonMergeCommit = "merge commits are not allowed; use squash or rebase"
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

// ValidateBranch checks that name is a usable branch name for a rule: a
// short name without refs/heads/, with no glob characters, that git would
// also accept as a branch. It covers the cheap parts of git
// check-ref-format. The error messages are short and meant for users.
func ValidateBranch(name string) error {
	switch {
	case name == "":
		return errors.New("branch is required")
	case len(name) > maxBranchLen:
		return fmt.Errorf("branch must be at most %d bytes", maxBranchLen)
	case !utf8.ValidString(name):
		return errors.New("branch must be valid UTF-8")
	}
	for _, r := range name {
		if r <= ' ' || r == 0x7f {
			return errors.New("branch must not contain spaces or control characters")
		}
		if strings.ContainsRune(`*?[]\~^:`, r) {
			return errors.New(`branch must not contain any of * ? [ ] \ ~ ^ :`)
		}
	}
	switch {
	case name == "@":
		return errors.New("branch must not be @")
	case strings.HasPrefix(name, "refs/"):
		return errors.New("branch must be a name without refs/heads/")
	case strings.HasPrefix(name, "/"), strings.HasPrefix(name, "-"):
		return errors.New("branch must not start with / or -")
	case strings.HasSuffix(name, "/"), strings.HasSuffix(name, "."):
		return errors.New("branch must not end with / or .")
	case strings.Contains(name, ".."):
		return errors.New("branch must not contain ..")
	case strings.Contains(name, "//"):
		return errors.New("branch must not contain //")
	case strings.Contains(name, "@{"):
		return errors.New("branch must not contain @{")
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") {
			return errors.New("branch name parts must not start with .")
		}
		if strings.HasSuffix(part, ".lock") {
			return errors.New("branch name parts must not end with .lock")
		}
	}
	return nil
}

// historyCache asks h each question at most once per update.
type historyCache struct {
	h                       History
	u                       RefUpdate
	ancestorDone, mergeDone bool
	fastForward, hasMerges  bool
}

func (c *historyCache) isFastForward(ctx context.Context) (bool, error) {
	if !c.ancestorDone {
		ff, err := c.h.IsAncestor(ctx, c.u.Old, c.u.New)
		if err != nil {
			return false, err
		}
		c.fastForward, c.ancestorDone = ff, true
	}
	return c.fastForward, nil
}

func (c *historyCache) addsMerges(ctx context.Context) (bool, error) {
	if !c.mergeDone {
		m, err := c.h.HasMergeCommits(ctx, c.u.Old, c.u.New)
		if err != nil {
			return false, err
		}
		c.hasMerges, c.mergeDone = m, true
	}
	return c.hasMerges, nil
}

// Check applies every rule for the updated branch and returns the first
// *Violation, or nil if the update is allowed. A rule applies when its
// Branch equals the short branch name exactly. Refs outside refs/heads/ are
// never protected. Each History method is called at most once, and only
// when a rule needs it. A History error is returned as is, so callers can
// reject the push.
//
// The checks run in this order. A deletion is blocked by
// restrict_deletions, require_pull_request, or block_force_pushes. A
// creation consults restrict_creations, then require_linear_history. An update consults restrict_updates,
// require_pull_request, block_force_pushes, then require_linear_history.
func Check(ctx context.Context, rules []Rule, u RefUpdate, h History) error {
	branch, ok := strings.CutPrefix(u.Ref, branchRefPrefix)
	if !ok || branch == "" {
		return nil
	}

	hist := &historyCache{h: h, u: u}
	violation := func(reason string) error {
		return &Violation{Ref: u.Ref, Branch: branch, Reason: reason}
	}
	for _, r := range rules {
		if r.Branch != branch {
			continue
		}
		switch {
		case IsZeroID(u.New):
			// Deleting the branch is a change that skips a pull request and
			// the most extreme force push. Allowing it would let a pusher
			// delete the branch and then create it again with any history,
			// which creation rules do not stop.
			if r.RestrictDeletions || r.RequirePullRequest || r.BlockForcePushes {
				return violation(reasonDelete)
			}
		case IsZeroID(u.Old):
			if r.RestrictCreations {
				return violation(reasonCreate)
			}
			if r.RequireLinearHistory {
				merges, err := hist.addsMerges(ctx)
				if err != nil {
					return err
				}
				if merges {
					return violation(reasonLinear)
				}
			}
		default:
			if r.RestrictUpdates {
				return violation(reasonUpdate)
			}
			if r.RequirePullRequest {
				return violation(reasonPullRequest)
			}
			if r.BlockForcePushes {
				ff, err := hist.isFastForward(ctx)
				if err != nil {
					return err
				}
				if !ff {
					return violation(reasonForcePush)
				}
			}
			if r.RequireLinearHistory {
				merges, err := hist.addsMerges(ctx)
				if err != nil {
					return err
				}
				if merges {
					return violation(reasonLinear)
				}
			}
		}
	}
	return nil
}

// CheckMerge applies the rules for branch to a pull request merge through
// the REST API with the given strategy ("merge", "squash", or "rebase").
// It returns the first *Violation, or nil. restrict_updates blocks every
// merge. require_linear_history blocks the "merge" strategy, which adds a
// merge commit. A merge satisfies require_pull_request, and it never
// rewrites the base branch, so block_force_pushes does not apply.
func CheckMerge(rules []Rule, branch, strategy string) error {
	for _, r := range rules {
		if r.Branch != branch {
			continue
		}
		if r.RestrictUpdates {
			return &Violation{Ref: branchRefPrefix + branch, Branch: branch, Reason: reasonUpdate}
		}
		if r.RequireLinearHistory && strategy == "merge" {
			return &Violation{Ref: branchRefPrefix + branch, Branch: branch, Reason: reasonMergeCommit}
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
// that is not a single JSON array of rules, unknown fields, invalid branch
// names, and rules with no option on, so the hook can fail closed on bad
// input.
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
		if err := ValidateBranch(r.Branch); err != nil {
			return nil, fmt.Errorf("decode protected branch rules: %w", err)
		}
		if !r.Any() {
			return nil, errors.New("decode protected branch rules: rule has no option on")
		}
	}
	return rules, nil
}
