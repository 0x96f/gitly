package git

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
)

// Git keeps every changed path of a diff or merge in its own memory, about
// 500 bytes per path. A tree bomb (nested trees that point at the same
// subtree many times) names billions of paths with a few objects, and a cap
// on git's output does not help, because git builds the whole list before it
// prints anything. So the code here counts the changed files first, and the
// callers do not start the diff or merge when there are too many.

// Limits of the change count. Tests lower the variables.
var (
	// maxMergeFiles is the most files that may differ between a merge base
	// and one side of a merge. It is separate from the diff limit, so a
	// pull request that is too large to show can still be merged.
	maxMergeFiles = 100_000
	// maxCountTreePairs is the most tree pairs one count compares. It stops
	// bombs of empty folders, which have no files to count.
	maxCountTreePairs = 100_000
	// maxCountTreeBytes caps the tree data one count reads.
	maxCountTreeBytes int64 = 64 << 20
)

// maxMergeBaseRuns is the most git merge-base runs one merge size check may
// use. A history that needs more is refused.
const maxMergeBaseRuns = 32

// maxMergeBaseOutput caps the list of merge bases of one commit pair. A list
// over it needs far more than maxMergeBaseRuns runs to check.
const maxMergeBaseOutput = 64 << 10

// ErrMergeTooLarge means a merge would make git hold too many changed files
// in memory. It wraps ErrOutputTooLarge.
var ErrMergeTooLarge = fmt.Errorf("%w: too many changed files to merge here; merge locally and push", ErrOutputTooLarge)

// treePair is two trees that countChangedFiles still has to compare. An
// empty ID stands for a tree that does not exist on that side. prefix is
// the length of the directory's path, with the trailing slash.
type treePair struct {
	old, new string
	prefix   int64
}

// countChangedFiles counts the files that differ between two trees in the
// bare repo at dir, the way git diff without rename detection lists them.
// oldTree "" is the empty tree. A file counts once when its mode or object
// ID differs, or when only one side has it. A submodule counts as one file.
//
// The count stops, with tooMany true, when it passes maxFiles, when there
// are more than maxCountTreePairs folders to compare or more than
// maxCountTreeBytes of tree data to read, or when a tree is malformed. Git
// pairs the entries of a malformed tree in ways that are hard to predict, so
// no count of it can be trusted. When the changed paths add up to more than
// listLimit bytes, the error wraps ErrOutputTooLarge. A missing tree is an
// error.
//
// Folders with the same object ID on both sides are skipped without being
// read, as git does. The trees come from one git cat-file process, which is
// asked for each tree's size before it loads the tree.
func (e *Engine) countChangedFiles(ctx context.Context, dir, oldTree, newTree string, maxFiles int) (files int, tooMany bool, err error) {
	if oldTree == newTree {
		return 0, false, nil
	}
	stdinR, stdinW := io.Pipe()
	// maxCountTreeBytes limits the tree data below, so the output limit here
	// is only a backstop.
	err = streamGit(ctx, "", stdinR, nil, maxGitOutput, func(r io.Reader) error {
		// Closing stdin lets git exit, so streamGit's Wait returns.
		defer stdinW.Close()
		reader := &treePairReader{
			in:   stdinW,
			out:  bufio.NewReaderSize(r, streamBufferSize),
			left: maxCountTreeBytes,
		}
		stack := []treePair{{old: oldTree, new: newTree}}
		pairs := 1
		var pathBytes int64
		for len(stack) > 0 {
			p := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			oldSide, newSide, fits, err := reader.read(p)
			if err != nil {
				return err
			}
			if !fits {
				tooMany = true
				return errStopReading
			}
			ok := diffTreeLevel(oldSide, newSide, func(before, after *rawTreeEntry) bool {
				entry := after
				if entry == nil {
					entry = before
				}
				if entry.isDir() {
					pairs++
					next := treePair{prefix: p.prefix + int64(len(entry.name)) + 1}
					if before != nil {
						next.old = hex.EncodeToString(before.oid)
					}
					if after != nil {
						next.new = hex.EncodeToString(after.oid)
					}
					stack = append(stack, next)
					return pairs <= maxCountTreePairs
				}
				files++
				pathBytes += p.prefix + int64(len(entry.name))
				return files <= maxFiles && pathBytes <= e.listLimit
			})
			if pathBytes > e.listLimit {
				return fmt.Errorf("changed paths over %d bytes: %w", e.listLimit, ErrOutputTooLarge)
			}
			if !ok {
				tooMany = true
				return errStopReading
			}
		}
		return errStopReading
	}, "--git-dir="+dir, "cat-file", "--batch-command")
	if err != nil {
		return 0, false, fmt.Errorf("count changed files: %w", err)
	}
	return files, tooMany, nil
}

// treePairReader reads trees from a git cat-file --batch-command process.
// Its two buffers are reused, so the trees of one read call are gone after
// the next call.
type treePairReader struct {
	in   io.Writer
	out  *bufio.Reader
	left int64 // tree bytes that may still be read
	bufs [2][]byte
}

// read loads both trees of p. fits is false when they are over the tree data
// limit. They are not loaded then, not even by git.
//
// Each step does one write and then reads all replies. A write to a git that
// has exited could otherwise block forever.
func (t *treePairReader) read(p treePair) (oldSide, newSide *rawTree, fits bool, err error) {
	ids := [2]string{p.old, p.new}
	if err := t.ask("info", ids); err != nil {
		return nil, nil, false, err
	}
	var sizes [2]int64
	for i, id := range ids {
		if id == "" {
			continue
		}
		if sizes[i], err = t.header(id); err != nil {
			return nil, nil, false, err
		}
		if sizes[i] > t.left {
			return nil, nil, false, nil
		}
		t.left -= sizes[i]
	}

	if err := t.ask("contents", ids); err != nil {
		return nil, nil, false, err
	}
	var sides [2]*rawTree
	for i, id := range ids {
		sides[i] = &rawTree{oidLen: len(id) / 2}
		if id == "" {
			continue
		}
		size, err := t.header(id)
		if err != nil {
			return nil, nil, false, err
		}
		if size != sizes[i] {
			return nil, nil, false, fmt.Errorf("tree %s changed its size", id)
		}
		if int64(cap(t.bufs[i])) < size {
			t.bufs[i] = make([]byte, size)
		}
		t.bufs[i] = t.bufs[i][:size]
		if _, err := io.ReadFull(t.out, t.bufs[i]); err != nil {
			return nil, nil, false, fmt.Errorf("read tree %s: %w", id, err)
		}
		if b, err := t.out.ReadByte(); err != nil || b != '\n' {
			return nil, nil, false, fmt.Errorf("bad cat-file reply terminator")
		}
		sides[i].left = t.bufs[i]
	}
	return sides[0], sides[1], true, nil
}

// ask sends one command for each tree that exists.
func (t *treePairReader) ask(command string, ids [2]string) error {
	var b strings.Builder
	for _, id := range ids {
		if id != "" {
			b.WriteString(command + " " + id + "\n")
		}
	}
	_, err := io.WriteString(t.in, b.String())
	return err
}

// header reads a "<object ID> tree <size>" line and returns the size. An
// object that is missing or not a tree is an error.
func (t *treePairReader) header(id string) (int64, error) {
	line, err := t.out.ReadSlice('\n')
	if err != nil {
		return 0, fmt.Errorf("read tree %s: %w", id, err)
	}
	fields := strings.Fields(string(line))
	if len(fields) != 3 || fields[1] != "tree" {
		return 0, fmt.Errorf("tree %s: unexpected cat-file reply %q", id, line)
	}
	size, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || size < 0 {
		return 0, fmt.Errorf("tree %s: unexpected cat-file reply %q", id, line)
	}
	return size, nil
}

// File modes as git compares them.
const (
	treeModeType    = 0o170000
	treeModeDir     = 0o040000
	treeModeFile    = 0o100000
	treeModeSymlink = 0o120000
	treeModeGitlink = 0o160000
)

// rawTreeEntry is one entry of a tree object. name and oid point into the
// tree's buffer.
type rawTreeEntry struct {
	name, oid []byte
	mode      uint32
}

func (e *rawTreeEntry) isDir() bool { return e.mode == treeModeDir }

// compareTreeEntries compares two entries in git's tree order: by name, with
// a "/" added to the name of a folder. So a file and a folder with the same
// name are different entries, as they are in git diff.
func compareTreeEntries(a, b *rawTreeEntry) int {
	n := min(len(a.name), len(b.name))
	if c := bytes.Compare(a.name[:n], b.name[:n]); c != 0 {
		return c
	}
	after := func(e *rawTreeEntry) int {
		switch {
		case len(e.name) > n:
			return int(e.name[n])
		case e.isDir():
			return '/'
		}
		return 0
	}
	return after(a) - after(b)
}

// rawTree reads the entries of one tree object in order and checks that the
// tree is well formed.
type rawTree struct {
	left   []byte
	oidLen int
	// slots holds the current entry and the one before it, so reading a big
	// tree does not allocate for each entry.
	slots [2]rawTreeEntry
	read  int
	// prefixes holds the names of earlier files that are a prefix of the
	// current name, shortest first. A folder with the name of an earlier
	// file is found with it, because other entries can sort between them.
	prefixes [][]byte
}

// next returns the next entry, or nil at the end. The entry is valid until
// the following call. ok is false when the tree is malformed: an entry that
// does not parse, entries that are not strictly in git's order, or a name
// that is used twice.
func (t *rawTree) next() (entry *rawTreeEntry, ok bool) {
	if len(t.left) == 0 {
		return nil, true
	}
	// Each entry is "<octal mode> <name>\0<raw object ID>".
	modeText, rest, found := bytes.Cut(t.left, []byte{' '})
	if !found {
		return nil, false
	}
	mode, err := strconv.ParseUint(string(modeText[:min(len(modeText), 8)]), 8, 16)
	if err != nil || len(modeText) > 8 {
		return nil, false
	}
	end := bytes.IndexByte(rest, 0)
	if end <= 0 || len(rest)-end-1 < t.oidLen {
		return nil, false
	}
	entry, prev := &t.slots[t.read%2], &t.slots[(t.read+1)%2]
	*entry = rawTreeEntry{name: rest[:end], oid: rest[end+1 : end+1+t.oidLen], mode: canonicalTreeMode(uint32(mode))}
	t.left = rest[end+1+t.oidLen:]
	if bytes.IndexByte(entry.name, '/') >= 0 {
		return nil, false
	}
	if t.read > 0 && compareTreeEntries(prev, entry) >= 0 {
		return nil, false
	}
	t.read++

	for len(t.prefixes) > 0 && !bytes.HasPrefix(entry.name, t.prefixes[len(t.prefixes)-1]) {
		t.prefixes = t.prefixes[:len(t.prefixes)-1]
	}
	if !entry.isDir() {
		t.prefixes = append(t.prefixes, entry.name)
	} else if n := len(t.prefixes); n > 0 && len(t.prefixes[n-1]) == len(entry.name) {
		return nil, false
	}
	return entry, true
}

// canonicalTreeMode maps a raw mode to the one git compares. Git only keeps
// the executable bit of a file, and takes every unknown type for a submodule.
func canonicalTreeMode(mode uint32) uint32 {
	switch mode & treeModeType {
	case treeModeDir:
		return treeModeDir
	case treeModeSymlink:
		return treeModeSymlink
	case treeModeFile:
		if mode&0o100 != 0 {
			return treeModeFile | 0o755
		}
		return treeModeFile | 0o644
	}
	return treeModeGitlink
}

// diffTreeLevel walks two trees side by side and calls changed for each
// entry that differs. before or after is nil when only the other side has
// the entry. Otherwise both are folders or neither is. It returns false when
// changed returns false or when one of the trees is malformed.
func diffTreeLevel(oldSide, newSide *rawTree, changed func(before, after *rawTreeEntry) bool) bool {
	before, ok1 := oldSide.next()
	after, ok2 := newSide.next()
	for ok1 && ok2 && (before != nil || after != nil) {
		order := 0
		switch {
		case before == nil:
			order = 1
		case after == nil:
			order = -1
		default:
			order = compareTreeEntries(before, after)
		}
		ok := true
		switch {
		case order < 0:
			ok = changed(before, nil)
		case order > 0:
			ok = changed(nil, after)
		case before.mode != after.mode || !bytes.Equal(before.oid, after.oid):
			ok = changed(before, after)
		}
		if !ok {
			return false
		}
		if order <= 0 {
			before, ok1 = oldSide.next()
		}
		if order >= 0 {
			after, ok2 = newSide.next()
		}
	}
	return ok1 && ok2
}

// commitTrees returns the tree ID of each commit. It reads only the commits,
// not the trees, which can be huge.
func commitTrees(ctx context.Context, dir string, commits ...string) (map[string]string, error) {
	args := append([]string{"log", "--no-walk=unsorted", "--format=%H %T"}, commits...)
	out, err := gitDir(ctx, dir, args...)
	if err != nil {
		return nil, fmt.Errorf("read commit trees: %w", err)
	}
	trees := make(map[string]string, len(commits))
	for _, line := range strings.Split(string(out), "\n") {
		if commit, tree, ok := strings.Cut(line, " "); ok {
			trees[commit] = tree
		}
	}
	for _, c := range commits {
		if trees[c] == "" {
			return nil, fmt.Errorf("commit %s has no tree", c)
		}
	}
	return trees, nil
}

// checkMergeSides returns ErrMergeTooLarge when more than maxMergeFiles
// files differ between baseTree and any of the side trees. baseTree "" is
// the empty tree.
func (e *Engine) checkMergeSides(ctx context.Context, dir, baseTree string, sideTrees ...string) error {
	for _, side := range sideTrees {
		_, tooMany, err := e.countChangedFiles(ctx, dir, baseTree, side, maxMergeFiles)
		if tooMany || errors.Is(err, ErrOutputTooLarge) {
			return ErrMergeTooLarge
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// checkMergeSize returns ErrMergeTooLarge when a git merge-tree of two
// commits would hold too many changed files in memory. Both commits must be
// full SHAs. Commits without a common ancestor pass, because merge-tree
// refuses them right away.
//
// When two commits have several merge bases, git first merges the bases with
// each other into one virtual base, and those merges can again have several
// bases. So a bomb that only the bases hold still costs memory. The check
// goes down level by level: it looks at every pair of commits in a level,
// compares the pair's merge bases against both, and puts those bases in the
// next level. Git merges the bases one after another, in an order that
// depends on commit dates. Every base it can meet on the way is a base of
// some pair, so checking all pairs covers any order.
func (e *Engine) checkMergeSize(ctx context.Context, dir, sha1, sha2 string) error {
	runs := 0
	known := map[[2]string][]string{}
	checked := map[[2]string]bool{}
	level := []string{sha1, sha2}
	if sha1 == sha2 {
		return nil
	}
	for top := true; len(level) > 1; top = false {
		if !mergeRunsLeft(runs, len(level)) {
			return ErrMergeTooLarge
		}
		var next []string
		inNext := map[string]bool{}
		// links holds {base, side} pairs. Base "" is the empty tree.
		var links [][2]string
		for i, a := range level {
			for _, b := range level[i+1:] {
				pair := [2]string{a, b}
				bases, ok := known[pair]
				if !ok {
					var err error
					if bases, err = mergeBases(ctx, dir, a, b); err != nil {
						return err
					}
					runs++
					known[pair], known[[2]string{b, a}] = bases, bases
				}
				if len(bases) == 0 {
					if top {
						return nil
					}
					// Git merges bases without a common ancestor on top of
					// the empty tree.
					links = append(links, [2]string{"", a}, [2]string{"", b})
				}
				for _, base := range bases {
					links = append(links, [2]string{base, a}, [2]string{base, b})
					if !inNext[base] {
						inNext[base] = true
						next = append(next, base)
					}
				}
			}
		}
		// Refuse before comparing trees when the next level is too wide.
		if !mergeRunsLeft(runs, len(next)) {
			return ErrMergeTooLarge
		}
		trees, err := commitTrees(ctx, dir, slices.Concat(next, level)...)
		if err != nil {
			return err
		}
		for _, link := range links {
			pair := [2]string{trees[link[0]], trees[link[1]]}
			if checked[pair] {
				continue
			}
			checked[pair] = true
			if err := e.checkMergeSides(ctx, dir, pair[0], pair[1]); err != nil {
				return err
			}
		}
		level = next
	}
	return nil
}

// mergeRunsLeft reports whether a merge-base run for each pair of n commits
// still fits in maxMergeBaseRuns after runs of them.
func mergeRunsLeft(runs, n int) bool {
	return n <= maxMergeBaseRuns && runs+n*(n-1)/2 <= maxMergeBaseRuns
}

// mergeBases returns all merge bases of two commits, or none when they have
// no common ancestor.
func mergeBases(ctx context.Context, dir, a, b string) ([]string, error) {
	out, err := gitDirCapped(ctx, dir, maxMergeBaseOutput, "merge-base", "--all", a, b)
	if errors.Is(err, ErrOutputTooLarge) {
		return nil, ErrMergeTooLarge
	}
	var ge *gitError
	if errors.As(err, &ge) && ge.exitCode == 1 {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find merge bases: %w", err)
	}
	return strings.Fields(string(out)), nil
}
