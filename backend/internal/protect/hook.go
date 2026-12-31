package protect

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Limits on what the hook reads from git, so a broken or hostile stdin
// cannot make it use unbounded memory.
const (
	maxHookLineLen = 4096
	maxHookLines   = 100000
)

// Messages the hook prints. Git shows them to the pusher.
const (
	msgRulesUnreadable = "gitly: protected branch rules are unreadable; push rejected"
	msgCheckFailed     = "gitly: could not check protected branch rules: push rejected"
)

// InstallHook makes dir/pre-receive a symlink to the running executable, so
// git starts this binary as the hook. It creates dir if needed and replaces
// whatever is at that path. The new link is swapped in with a rename, so a
// push running at the same time never sees a missing hook.
func InstallHook(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create hook dir: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find executable: %w", err)
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}

	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return fmt.Errorf("hook temp name: %w", err)
	}
	tmp := filepath.Join(dir, "."+HookName+".tmp-"+hex.EncodeToString(suffix[:]))
	if err := os.Symlink(exe, tmp); err != nil {
		return fmt.Errorf("create hook symlink: %w", err)
	}
	target := filepath.Join(dir, HookName)
	if err := os.Rename(tmp, target); err != nil {
		// Rename cannot replace a non-empty directory. Remove whatever is
		// there and try once more.
		if rmErr := os.RemoveAll(target); rmErr == nil {
			err = os.Rename(tmp, target)
		}
		if err != nil {
			_ = os.Remove(tmp)
			return fmt.Errorf("install hook: %w", err)
		}
	}
	return nil
}

// IsHookInvocation reports whether the program was started as the hook,
// that is, through a symlink named pre-receive.
func IsHookInvocation(argv0 string) bool {
	return filepath.Base(argv0) == HookName
}

// RunPreReceive is the pre-receive hook. It reads the pusher's rules from
// EnvRules and the ref updates from stdin, checks each update, and returns
// the exit code: 0 accepts the push, 1 rejects all of it. It fails closed:
// unreadable rules, malformed input, or a failed history check reject the
// push. When EnvRules is unset no rules apply and the push is accepted.
func RunPreReceive(ctx context.Context, stdin io.Reader, stderr io.Writer, getenv func(string) string) int {
	raw := getenv(EnvRules)
	if raw == "" {
		return 0
	}
	rules, err := DecodeRules(raw)
	if err != nil {
		fmt.Fprintln(stderr, msgRulesUnreadable)
		return 1
	}
	updates, err := readRefUpdates(stdin)
	if err != nil {
		fmt.Fprintln(stderr, msgCheckFailed)
		return 1
	}

	// Report every blocked ref, not only the first, so the pusher can fix
	// them all at once.
	blocked := false
	for _, u := range updates {
		err := Check(ctx, rules, u, gitHistory{})
		if err == nil {
			continue
		}
		var v *Violation
		if errors.As(err, &v) {
			fmt.Fprintf(stderr, "gitly: %s\n", v.Error())
			blocked = true
			continue
		}
		fmt.Fprintln(stderr, msgCheckFailed)
		return 1
	}
	if blocked {
		return 1
	}
	return 0
}

// readRefUpdates parses the "<old> <new> <ref>" lines git writes to the
// hook's stdin. Any line that does not fit the format is an error.
func readRefUpdates(r io.Reader) ([]RefUpdate, error) {
	sc := bufio.NewScanner(r)
	// The buffer must hold the line plus its newline.
	sc.Buffer(make([]byte, 0, 512), maxHookLineLen+1)
	var updates []RefUpdate
	for sc.Scan() {
		if len(updates) >= maxHookLines {
			return nil, errors.New("too many ref updates")
		}
		line := sc.Text()
		if len(line) > maxHookLineLen {
			return nil, errors.New("ref update line too long")
		}
		parts := strings.Split(line, " ")
		if len(parts) != 3 {
			return nil, errors.New("malformed ref update line")
		}
		u := RefUpdate{Old: parts[0], New: parts[1], Ref: parts[2]}
		if !isHexID(u.Old) || !isHexID(u.New) || u.Ref == "" {
			return nil, errors.New("malformed ref update line")
		}
		updates = append(updates, u)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read ref updates: %w", err)
	}
	return updates, nil
}

// isHexID reports whether id looks like a full SHA-1 or SHA-256 object ID
// in lowercase hex, as git writes them.
func isHexID(id string) bool {
	if len(id) != 40 && len(id) != 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// gitHistory implements History with git in the hook's environment. Git
// sets GIT_DIR and the quarantine object directories for hooks, so each
// child inherits them through hookGitEnv to see the pushed objects.
type gitHistory struct{}

// hookGitEnv returns the environment for the hook's git commands: the
// hook's own, with replace refs turned off. Anyone who can push can push
// refs/replace/*, which makes git read another commit in place of the real
// one. That could make a force push look like a fast-forward, or hide a
// merge commit.
func hookGitEnv() []string {
	return append(os.Environ(), "GIT_NO_REPLACE_OBJECTS=1")
}

// IsAncestor runs git merge-base --is-ancestor.
func (gitHistory) IsAncestor(ctx context.Context, ancestor, descendant string) (bool, error) {
	return gitIsAncestor(ctx, ancestor, descendant)
}

// HasMergeCommits runs git rev-list --merges -n 1 over the new commits.
func (gitHistory) HasMergeCommits(ctx context.Context, old, new string) (bool, error) {
	return gitHasMergeCommits(ctx, old, new)
}

// gitIsAncestor runs git merge-base --is-ancestor in the hook's
// environment.
func gitIsAncestor(ctx context.Context, ancestor, descendant string) (bool, error) {
	// Both values come from stdin. Checking that they are hex also keeps
	// them from being read as git options.
	if !isHexID(ancestor) || !isHexID(descendant) {
		return false, errors.New("invalid object id")
	}
	cmd := exec.CommandContext(ctx, "git", "merge-base", "--is-ancestor", ancestor, descendant)
	cmd.Env = hookGitEnv()
	err := cmd.Run()
	if err == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return false, fmt.Errorf("git merge-base --is-ancestor: %w", err)
}

// gitHasMergeCommits reports whether the commits that the update adds
// include a merge commit. For an update that is old..new. For a creation
// (old is the zero ID) it is new minus everything reachable from existing
// refs: in pre-receive the refs have not moved yet, so --all is the state
// before the push.
func gitHasMergeCommits(ctx context.Context, old, new string) (bool, error) {
	// Both values come from stdin. Checking that they are hex also keeps
	// them from being read as git options or revision syntax.
	if !isHexID(old) || !isHexID(new) {
		return false, errors.New("invalid object id")
	}
	args := []string{"rev-list", "--merges", "-n", "1"}
	if IsZeroID(old) {
		args = append(args, new, "--not", "--all")
	} else {
		args = append(args, old+".."+new)
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = hookGitEnv()
	out, err := cmd.Output()
	if err != nil {
		return false, fmt.Errorf("git rev-list --merges: %w", err)
	}
	return strings.TrimSpace(string(out)) != "", nil
}
