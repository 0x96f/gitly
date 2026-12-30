package git

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path"
	"sort"
	"strconv"
	"strings"
)

const (
	defaultMaxBlobBytes = 1024 * 1024 // 1 MiB
	maxReadmeBytes      = 512 * 1024  // 512 KiB
	binaryCheckBytes    = 8000
	commitLogFormat     = "%x1e%H%x1f%h%x1f%s%x1f%b%x1f%an%x1f%ae%x1f%aI%x1f%P%x1e"
	// commitSummaryFormat is commitLogFormat with an empty body field, for
	// lists that do not show the body.
	commitSummaryFormat = "%x1e%H%x1f%h%x1f%s%x1f%x1f%an%x1f%ae%x1f%aI%x1f%P%x1e"
	// commitLogFields is the number of fields in both formats.
	commitLogFields = 8
)

// Output caps for browse commands. A push controls what these commands
// print: a commit message or author can be huge and compress to almost
// nothing, and a tree bomb (nested trees that point at the same subtree
// many times) names billions of paths with a few objects.
const (
	// maxRefListOutput caps one for-each-ref listing of branches or tags.
	maxRefListOutput = 64 << 20
	// maxLastCommitTreeBytes caps the tree objects read by one
	// populateLastCommits call.
	maxLastCommitTreeBytes = 64 << 20
	// maxLastCommitOutput caps the git log output of one per-path last
	// commit lookup.
	maxLastCommitOutput = 1 << 20
	// maxLastCommitWalk is the number of commits populateLastCommits
	// looks at before it falls back to per-entry lookups.
	maxLastCommitWalk = 250
	// maxArchiveEntries is the most files WriteArchive packs.
	maxArchiveEntries = 1_000_000
	// maxArchiveListOutput caps the file listing WriteArchive counts.
	maxArchiveListOutput = 256 << 20
	// streamBufferSize is the read buffer for streamed git output.
	streamBufferSize = 64 << 10
)

// Caps that tests lower.
var (
	// maxTreeListOutput caps one non-recursive ls-tree, about 700k entries.
	// Over it, ListTree fails with ErrOutputTooLarge.
	maxTreeListOutput int64 = 64 << 20
	// maxLogOutput caps the bytes read from one git log run. Past it, the
	// commits read so far are kept and the rest is dropped.
	maxLogOutput int64 = 64 << 20
	// maxLogField caps each field kept from a commit or ref record, such as
	// a subject, a body, or an author name. The rest of the field is
	// dropped.
	maxLogField = 1 << 20
)

// ListBranches returns all branches ordered by most recently committed first.
func (e *Engine) ListBranches(ctx context.Context, repoID int64) ([]BranchInfo, error) {
	defaultBranch, _ := e.DefaultBranch(ctx, repoID)

	// A push controls the subjects, so the output is streamed and capped.
	// Over the cap, the branches read so far are returned.
	branches := []BranchInfo{}
	_, err := e.scanRecords(ctx, repoID, maxRefListOutput, refRecords, func(parts [][]byte, cut bool) bool {
		if cut || len(parts) < 4 || len(parts[0]) == 0 {
			return true
		}
		name := string(parts[0])
		branches = append(branches, BranchInfo{
			Name:      name,
			SHA:       string(parts[1]),
			IsDefault: name == defaultBranch,
			UpdatedAt: string(parts[2]),
			Subject:   string(parts[3]),
		})
		return true
	},
		"for-each-ref",
		"--sort=-committerdate",
		"--format=%(refname:short)%00%(objectname)%00%(committerdate:iso-strict)%00%(subject)",
		"refs/heads/",
	)
	if err != nil {
		return nil, err
	}
	return branches, nil
}

// ListTags returns all tags ordered by creator date descending.
func (e *Engine) ListTags(ctx context.Context, repoID int64) ([]TagInfo, error) {
	// Streamed and capped like ListBranches.
	tags := []TagInfo{}
	_, err := e.scanRecords(ctx, repoID, maxRefListOutput, refRecords, func(parts [][]byte, cut bool) bool {
		if cut || len(parts) < 4 || len(parts[0]) == 0 {
			return true
		}
		tags = append(tags, TagInfo{
			Name:      string(parts[0]),
			SHA:       string(parts[1]),
			CreatedAt: string(parts[2]),
			Message:   string(parts[3]),
		})
		return true
	},
		"for-each-ref",
		"--sort=-creatordate",
		"--format=%(refname:short)%00%(objectname)%00%(creatordate:iso-strict)%00%(contents:subject)",
		"refs/tags/",
	)
	if err != nil {
		return nil, err
	}
	return tags, nil
}

// recordFormat describes delimited git output for recordScanner.
type recordFormat struct {
	fieldSep  byte
	recordSep byte
	maxFields int
	maxField  int
}

var (
	// refRecords is for-each-ref output: NUL between fields, one ref per line.
	refRecords = recordFormat{fieldSep: 0, recordSep: '\n', maxFields: 4}
	// commitRecords is commitLogFormat and commitSummaryFormat output.
	commitRecords = recordFormat{fieldSep: 0x1f, recordSep: 0x1e, maxFields: commitLogFields}
	// treeRecords is ls-tree -z output: one entry per NUL-ended record.
	treeRecords = recordFormat{fieldSep: 0, recordSep: 0, maxFields: 1}
)

// scanRecords is scanRecordsIn for a repo ID.
func (e *Engine) scanRecords(ctx context.Context, repoID int64, limit int64, f recordFormat, fn func(fields [][]byte, cut bool) bool, args ...string) (truncated bool, err error) {
	return scanRecordsIn(ctx, e.RepoPath(repoID), limit, f, fn, args...)
}

// scanRecordsIn streams git output from the bare repo at dir, reads at most
// limit bytes, and calls fn with the fields of each record. Each field keeps
// at most maxLogField bytes (or f.maxField when set). If fn returns false,
// git is stopped. When the output goes over limit, fn gets the cut record
// with cut set to true, and scanRecordsIn returns truncated true and no
// error.
func scanRecordsIn(ctx context.Context, dir string, limit int64, f recordFormat, fn func(fields [][]byte, cut bool) bool, args ...string) (truncated bool, err error) {
	maxField := f.maxField
	if maxField <= 0 {
		maxField = maxLogField
	}
	err = streamGit(ctx, "", nil, nil, limit, func(r io.Reader) error {
		sc := &recordScanner{
			r:         bufio.NewReaderSize(r, streamBufferSize),
			fieldSep:  f.fieldSep,
			recordSep: f.recordSep,
			maxField:  maxField,
			maxFields: f.maxFields,
		}
		for {
			fields, err := sc.next()
			if err == io.EOF {
				return nil
			}
			if err != nil {
				fn(fields, true)
				return err
			}
			if !fn(fields, false) {
				return errStopReading
			}
		}
	}, append([]string{"--git-dir=" + dir}, args...)...)
	if errors.Is(err, ErrOutputTooLarge) {
		return true, nil
	}
	return false, err
}

// recordScanner splits streamed git output into records and fields
// without holding more than one record in memory. Each field keeps at most
// maxField bytes and a record keeps at most maxFields fields. The rest is
// read and dropped, so one hostile record cannot grow memory without
// bound. When fieldSep equals recordSep, each record has one field.
type recordScanner struct {
	r         *bufio.Reader
	fieldSep  byte
	recordSep byte
	maxField  int
	maxFields int
}

// next returns the fields of the next record. At the end of the output it
// returns io.EOF. A last record without a separator is returned before
// that. On a read error it returns the fields read so far, including the
// field that was cut, with the error.
func (s *recordScanner) next() ([][]byte, error) {
	var fields [][]byte
	var field []byte
	started := false
	for {
		if _, err := s.r.Peek(1); err != nil {
			if err == io.EOF {
				if started {
					return s.add(fields, field), nil
				}
				return nil, io.EOF
			}
			return s.add(fields, field), err
		}
		started = true
		buf, _ := s.r.Peek(s.r.Buffered())
		i := indexSep(buf, s.fieldSep, s.recordSep)
		chunk := buf
		if i >= 0 {
			chunk = buf[:i]
		}
		if room := s.maxField - len(field); room > 0 {
			if len(chunk) > room {
				chunk = chunk[:room]
			}
			field = append(field, chunk...)
		}
		if i < 0 {
			_, _ = s.r.Discard(len(buf))
			continue
		}
		sep := buf[i]
		_, _ = s.r.Discard(i + 1)
		fields = s.add(fields, field)
		field = nil
		if sep == s.recordSep {
			return fields, nil
		}
	}
}

func (s *recordScanner) add(fields [][]byte, field []byte) [][]byte {
	if len(fields) < s.maxFields {
		return append(fields, field)
	}
	return fields
}

// indexSep returns the index of the first a or b in buf, or -1.
func indexSep(buf []byte, a, b byte) int {
	i := bytes.IndexByte(buf, a)
	if a == b {
		return i
	}
	j := bytes.IndexByte(buf, b)
	if i < 0 || (j >= 0 && j < i) {
		return j
	}
	return i
}

// logCommits is logCommitsIn for a repo ID.
func (e *Engine) logCommits(ctx context.Context, repoID int64, limit int64, keepCut bool, args ...string) (commits []CommitSummary, truncated bool, err error) {
	return logCommitsIn(ctx, e.RepoPath(repoID), limit, keepCut, args...)
}

// logCommitsIn runs git log in the bare repo at dir with commitLogFormat or
// commitSummaryFormat and parses the commits as they stream. Output over
// limit is not an error: the commits read so far are returned with truncated
// set to true. With keepCut, the commit that was cut is returned too if its
// SHA was read. Its fields after the cut, including its parents, are empty.
func logCommitsIn(ctx context.Context, dir string, limit int64, keepCut bool, args ...string) (commits []CommitSummary, truncated bool, err error) {
	commits = []CommitSummary{}
	truncated, err = scanRecordsIn(ctx, dir, limit, commitRecords, func(fields [][]byte, cut bool) bool {
		if cut && !keepCut {
			return false
		}
		if c, ok := commitFromFields(fields, cut); ok {
			commits = append(commits, c)
		}
		return true
	}, append([]string{"log"}, args...)...)
	if err != nil {
		return nil, false, err
	}
	return commits, truncated, nil
}

// CountCommits returns the total commit count reachable from ref.
func (e *Engine) CountCommits(ctx context.Context, repoID int64, ref string) (int, error) {
	sha, err := e.ResolveRef(ctx, repoID, ref)
	if err != nil {
		return 0, err
	}
	out, err := e.gitRepo(ctx, repoID, "rev-list", "--count", sha)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return 0, fmt.Errorf("parse commit count: %w", err)
	}
	return n, nil
}

// ListTree lists directory entries at (ref, relPath), sorted directories first then files
// alphabetically, enriched with each entry's last commit summary.
func (e *Engine) ListTree(ctx context.Context, repoID int64, ref, relPath string) ([]TreeEntry, error) {
	sha, err := e.ResolveRef(ctx, repoID, ref)
	if err != nil {
		return nil, err
	}
	cleaned, err := cleanRelPath(relPath)
	if err != nil {
		return nil, err
	}

	entries, err := e.listTreeRaw(ctx, repoID, sha, cleaned)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return entries, nil
	}

	e.populateLastCommits(ctx, repoID, sha, cleaned, entries)
	return entries, nil
}

func (e *Engine) listTreeRaw(ctx context.Context, repoID int64, sha, relPath string) ([]TreeEntry, error) {
	target := sha
	if relPath != "" {
		target = sha + ":" + relPath
		typOut, err := e.gitRepo(ctx, repoID, "cat-file", "-t", target)
		if err != nil {
			return nil, ErrNotFound
		}
		if strings.TrimSpace(string(typOut)) != "tree" {
			return nil, ErrNotFound
		}
	}

	// One directory can hold any number of entries, so the listing is capped.
	out, err := e.gitRepoCapped(ctx, repoID, maxTreeListOutput, "ls-tree", "-l", "-z", target)
	if errors.Is(err, ErrOutputTooLarge) {
		return nil, err
	}
	if err != nil {
		return nil, ErrNotFound
	}

	entries := []TreeEntry{}
	for _, rec := range bytes.Split(out, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		tabIdx := bytes.IndexByte(rec, '\t')
		if tabIdx < 0 {
			continue
		}
		meta := strings.Fields(string(rec[:tabIdx]))
		if len(meta) < 4 {
			continue
		}
		name := string(rec[tabIdx+1:])
		mode, kind := meta[0], meta[1]
		var size int64
		if meta[3] != "-" {
			size, _ = strconv.ParseInt(meta[3], 10, 64)
		}
		entryKind := "blob"
		if kind == "tree" {
			entryKind = "tree"
			size = 0
		}
		entryPath := name
		if relPath != "" {
			entryPath = relPath + "/" + name
		}
		entries = append(entries, TreeEntry{
			Name: name,
			Path: entryPath,
			Kind: entryKind,
			Mode: mode,
			Size: size,
		})
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Kind != entries[j].Kind {
			return entries[i].Kind == "tree"
		}
		li, lj := strings.ToLower(entries[i].Name), strings.ToLower(entries[j].Name)
		if li != lj {
			return li < lj
		}
		return entries[i].Name < entries[j].Name
	})

	return entries, nil
}

func (e *Engine) populateLastCommits(ctx context.Context, repoID int64, sha, relPath string, entries []TreeEntry) {
	remaining := make(map[string]int, len(entries))
	for i := range entries {
		remaining[entries[i].Name] = i
	}

	// One pass over the latest commits handles most entries. It does not
	// use git log --name-only: that lists every changed path at any depth,
	// and git builds the whole list in memory before it prints anything, so
	// a tree bomb makes git itself grow without bound. Comparing one level
	// of trees finds the same changed entries with bounded work.
	args := []string{"-n", strconv.Itoa(maxLastCommitWalk), "--format=" + commitSummaryFormat, sha}
	if relPath != "" {
		args = append(args, "--", relPath)
	}
	// A commit cut by the output cap has no parents, so it is left out
	// rather than taken for a root commit.
	if commits, _, err := e.logCommits(ctx, repoID, maxLogOutput, false, args...); err == nil {
		e.attributeChangedEntries(ctx, repoID, relPath, commits, entries, remaining)
	}

	// Fallback for entries the pass did not find, such as entries older
	// than the commits it looked at.
	for _, idx := range remaining {
		if c, err := e.lastCommitForPath(ctx, repoID, sha, entries[idx].Path); err == nil && c != nil {
			entries[idx].LastCommit = c
		}
	}
}

// treeLevel is one directory level of a tree: the tree's object ID and, by
// entry name, each entry's mode and object ID.
type treeLevel struct {
	oid     string
	entries map[string]string
}

// attributeChangedEntries walks commits, newest first, and sets the last
// commit of each entry in remaining that a commit changed, the way git log
// --name-only would. A commit changed an entry when the entry's mode or
// object ID at relPath differs from its parent's. Merge commits are
// skipped, as git log shows no changes for them by default, and a root
// commit changed everything it has. Found entries are removed from
// remaining. The tree objects come from one git cat-file --batch process,
// and at most maxLastCommitTreeBytes of them are read. Past that, the walk
// stops and keeps what it found.
func (e *Engine) attributeChangedEntries(ctx context.Context, repoID int64, relPath string, commits []CommitSummary, entries []TreeEntry, remaining map[string]int) {
	if len(commits) == 0 || len(remaining) == 0 || strings.ContainsAny(relPath, "\n\r") {
		return
	}
	stdinR, stdinW := io.Pipe()
	_ = streamGit(ctx, "", stdinR, nil, maxLastCommitTreeBytes, func(r io.Reader) error {
		// Closing stdin lets git exit, so streamGit's Wait returns.
		defer stdinW.Close()
		br := bufio.NewReaderSize(r, streamBufferSize)
		read := func(commit string) (treeLevel, error) {
			spec := commit + "^{tree}"
			if relPath != "" {
				spec = commit + ":" + relPath
			}
			if _, err := io.WriteString(stdinW, spec+"\n"); err != nil {
				return treeLevel{}, err
			}
			return readBatchTree(br)
		}

		var cachedSHA string
		var cached treeLevel
		for _, c := range commits {
			if len(remaining) == 0 {
				return errStopReading
			}
			if len(c.Parents) > 1 {
				continue
			}
			cur := cached
			if c.SHA != cachedSHA {
				var err error
				if cur, err = read(c.SHA); err != nil {
					return err
				}
			}
			var parent treeLevel
			if len(c.Parents) == 1 {
				var err error
				if parent, err = read(c.Parents[0]); err != nil {
					return err
				}
				// In a linear history the parent is the next commit.
				cachedSHA, cached = c.Parents[0], parent
			}
			if cur.oid == parent.oid {
				continue
			}
			mark := func(name string) {
				if idx, ok := remaining[name]; ok {
					cs := c
					cs.Parents = nil
					entries[idx].LastCommit = &cs
					delete(remaining, name)
				}
			}
			for name, v := range cur.entries {
				if parent.entries[name] != v {
					mark(name)
				}
			}
			for name := range parent.entries {
				if _, ok := cur.entries[name]; !ok {
					mark(name)
				}
			}
		}
		return errStopReading
	}, "--git-dir="+e.RepoPath(repoID), "cat-file", "--batch")
}

// readBatchTree reads one git cat-file --batch reply and parses it as one
// tree level. A missing object, or an object that is not a tree, is an
// empty level.
func readBatchTree(br *bufio.Reader) (treeLevel, error) {
	header, err := br.ReadSlice('\n')
	if err != nil {
		return treeLevel{}, err
	}
	if bytes.HasSuffix(header, []byte(" missing\n")) || bytes.HasSuffix(header, []byte(" ambiguous\n")) {
		return treeLevel{}, nil
	}
	// "<object ID> <type> <size>"
	fields := strings.Fields(string(header))
	if len(fields) != 3 {
		return treeLevel{}, fmt.Errorf("bad cat-file header %q", header)
	}
	size, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || size < 0 {
		return treeLevel{}, fmt.Errorf("bad cat-file header %q", header)
	}
	if fields[1] != "tree" {
		// Skip the content and its trailing newline.
		if _, err := io.CopyN(io.Discard, br, size+1); err != nil {
			return treeLevel{}, err
		}
		return treeLevel{}, nil
	}
	// The object ID is hex, so its raw form is half as long.
	oidLen := len(fields[0]) / 2
	level := treeLevel{oid: fields[0], entries: map[string]string{}}
	left := size
	for left > 0 {
		// Each entry is "<mode> <name>\0<raw object ID>".
		head, err := br.ReadSlice(0)
		if err != nil {
			return treeLevel{}, fmt.Errorf("read tree entry: %w", err)
		}
		left -= int64(len(head))
		sp := bytes.IndexByte(head, ' ')
		if sp < 0 {
			return treeLevel{}, fmt.Errorf("bad tree entry")
		}
		mode := string(head[:sp])
		name := string(head[sp+1 : len(head)-1])
		raw := make([]byte, oidLen)
		if _, err := io.ReadFull(br, raw); err != nil {
			return treeLevel{}, fmt.Errorf("read tree entry: %w", err)
		}
		left -= int64(oidLen)
		level.entries[name] = mode + " " + string(raw)
	}
	if left != 0 {
		return treeLevel{}, fmt.Errorf("tree entries overran the object size")
	}
	if b, err := br.ReadByte(); err != nil || b != '\n' {
		return treeLevel{}, fmt.Errorf("bad cat-file reply terminator")
	}
	return level, nil
}

func (e *Engine) lastCommitForPath(ctx context.Context, repoID int64, sha, relPath string) (*CommitSummary, error) {
	args := []string{"-1", "--format=" + commitLogFormat, sha}
	if relPath != "" {
		args = append(args, "--", relPath)
	}
	// This runs once per tree entry the pass above missed, so it gets a
	// small cap. Over it, the commit keeps what was read.
	commits, _, err := e.logCommits(ctx, repoID, maxLastCommitOutput, true, args...)
	if err != nil {
		return nil, err
	}
	if len(commits) == 0 {
		return nil, nil
	}
	return &commits[0], nil
}

// ReadBlob reads a file blob up to maxBytes, detects binary files via NUL byte check,
// counts lines, and fetches the file's last commit.
func (e *Engine) ReadBlob(ctx context.Context, repoID int64, ref, relPath string, maxBytes int64) (*BlobContent, error) {
	cleaned, err := cleanRelPath(relPath)
	if err != nil {
		return nil, err
	}
	if cleaned == "" {
		return nil, fmt.Errorf("%w: path is required", ErrInvalidPath)
	}
	if maxBytes <= 0 {
		maxBytes = defaultMaxBlobBytes
	}

	sha, err := e.ResolveRef(ctx, repoID, ref)
	if err != nil {
		return nil, err
	}

	spec := sha + ":" + cleaned
	typOut, err := e.gitRepo(ctx, repoID, "cat-file", "-t", spec)
	if err != nil || strings.TrimSpace(string(typOut)) != "blob" {
		return nil, ErrNotFound
	}
	sizeOut, err := e.gitRepo(ctx, repoID, "cat-file", "-s", spec)
	if err != nil {
		return nil, ErrNotFound
	}
	size, err := strconv.ParseInt(strings.TrimSpace(string(sizeOut)), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("parse blob size: %w", err)
	}

	rc, _, err := e.openBlobStream(ctx, repoID, spec, size)
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(rc, maxBytes+1))
	_ = rc.Close()
	if readErr != nil {
		return nil, fmt.Errorf("read blob: %w", readErr)
	}

	checkLen := len(data)
	if checkLen > binaryCheckBytes {
		checkLen = binaryCheckBytes
	}
	isBinary := bytes.IndexByte(data[:checkLen], 0) >= 0

	displayRef := ref
	if displayRef == "" {
		displayRef = sha
	}

	blob := &BlobContent{
		Ref:      displayRef,
		Path:     cleaned,
		Name:     path.Base(cleaned),
		Size:     size,
		IsBinary: isBinary,
	}

	if !isBinary {
		if int64(len(data)) > maxBytes {
			data = data[:maxBytes]
			blob.Truncated = true
		}
		blob.Content = string(data)
		blob.Lines = countLines(data)
	}

	if lc, err := e.lastCommitForPath(ctx, repoID, sha, cleaned); err == nil {
		blob.LastCommit = lc
	}
	return blob, nil
}

type cmdReadCloser struct {
	stdout io.ReadCloser
	cmd    *exec.Cmd
}

func (c *cmdReadCloser) Read(p []byte) (int, error) {
	return c.stdout.Read(p)
}

func (c *cmdReadCloser) Close() error {
	closeErr := c.stdout.Close()
	waitErr := c.cmd.Wait()
	if closeErr != nil {
		return closeErr
	}
	// If caller closed early (e.g. LimitReader), git may exit with SIGPIPE; ignore wait error after EOF/early close.
	var ee *exec.ExitError
	if errors.As(waitErr, &ee) {
		return nil
	}
	return waitErr
}

func (e *Engine) openBlobStream(ctx context.Context, repoID int64, spec string, size int64) (io.ReadCloser, int64, error) {
	cmd := exec.CommandContext(ctx, "git", "--git-dir="+e.RepoPath(repoID), "cat-file", "blob", spec)
	cmd.Env = baseGitEnv()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, 0, fmt.Errorf("blob stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, 0, fmt.Errorf("start cat-file: %w", err)
	}
	return &cmdReadCloser{stdout: stdout, cmd: cmd}, size, nil
}

// ReadRawBlob returns a streaming reader and exact byte size for a blob at (ref, relPath).
func (e *Engine) ReadRawBlob(ctx context.Context, repoID int64, ref, relPath string) (io.ReadCloser, int64, error) {
	cleaned, err := cleanRelPath(relPath)
	if err != nil {
		return nil, 0, err
	}
	if cleaned == "" {
		return nil, 0, fmt.Errorf("%w: path is required", ErrInvalidPath)
	}
	sha, err := e.ResolveRef(ctx, repoID, ref)
	if err != nil {
		return nil, 0, err
	}
	spec := sha + ":" + cleaned
	typOut, err := e.gitRepo(ctx, repoID, "cat-file", "-t", spec)
	if err != nil || strings.TrimSpace(string(typOut)) != "blob" {
		return nil, 0, ErrNotFound
	}
	sizeOut, err := e.gitRepo(ctx, repoID, "cat-file", "-s", spec)
	if err != nil {
		return nil, 0, ErrNotFound
	}
	size, err := strconv.ParseInt(strings.TrimSpace(string(sizeOut)), 10, 64)
	if err != nil {
		return nil, 0, fmt.Errorf("parse blob size: %w", err)
	}
	return e.openBlobStream(ctx, repoID, spec, size)
}

var readmePriority = []string{
	"readme.md",
	"readme.markdown",
	"readme.txt",
	"readme",
}

// FindReadme looks for a README file in the tree at (ref, relPath).
// Returns (nil, nil) if no README exists or if it is binary.
func (e *Engine) FindReadme(ctx context.Context, repoID int64, ref, relPath string) (*ReadmeFile, error) {
	sha, err := e.ResolveRef(ctx, repoID, ref)
	if err != nil {
		return nil, err
	}
	cleaned, err := cleanRelPath(relPath)
	if err != nil {
		return nil, err
	}
	entries, err := e.listTreeRaw(ctx, repoID, sha, cleaned)
	if err != nil {
		return nil, err
	}

	byLower := make(map[string]TreeEntry, len(entries))
	for _, entry := range entries {
		if entry.Kind != "blob" {
			continue
		}
		lower := strings.ToLower(entry.Name)
		if _, exists := byLower[lower]; !exists {
			byLower[lower] = entry
		}
	}

	var matched *TreeEntry
	for _, candidate := range readmePriority {
		if entry, ok := byLower[candidate]; ok {
			eCopy := entry
			matched = &eCopy
			break
		}
	}
	if matched == nil {
		return nil, nil
	}

	blob, err := e.ReadBlob(ctx, repoID, sha, matched.Path, maxReadmeBytes)
	if err != nil {
		return nil, err
	}
	if blob.IsBinary {
		return nil, nil
	}
	return &ReadmeFile{
		Name:    matched.Name,
		Path:    matched.Path,
		Content: blob.Content,
	}, nil
}

// ListCommits returns paginated commits reachable from ref, optionally filtered to relPath.
func (e *Engine) ListCommits(ctx context.Context, repoID int64, ref, relPath string, page, perPage int) ([]CommitSummary, bool, error) {
	sha, err := e.ResolveRef(ctx, repoID, ref)
	if err != nil {
		return nil, false, err
	}
	cleaned, err := cleanRelPath(relPath)
	if err != nil {
		return nil, false, err
	}

	if page < 1 {
		page = 1
	}
	if perPage <= 0 {
		perPage = 30
	}
	if perPage > 100 {
		perPage = 100
	}
	skip := (page - 1) * perPage

	args := []string{
		fmt.Sprintf("--skip=%d", skip),
		fmt.Sprintf("-n%d", perPage+1),
		"--format=" + commitLogFormat,
		sha,
	}
	if cleaned != "" {
		args = append(args, "--", cleaned)
	}

	// A push controls the messages, so the log is streamed and capped. Over
	// the cap, the page has the commits read so far and reports more.
	commits, truncated, err := e.logCommits(ctx, repoID, maxLogOutput, true, args...)
	if err != nil {
		return nil, false, err
	}
	hasMore := truncated
	if len(commits) > perPage {
		hasMore = true
		commits = commits[:perPage]
	}
	return commits, hasMore, nil
}

// DiffOption changes how GetCommitDiff and Compare build a diff.
type DiffOption func(*diffOptions)

type diffOptions struct {
	patchLimit int64
}

// WithPatchLimit lowers the patch cap, in bytes, for one call. It cannot
// raise the engine's cap. Zero or less keeps the engine's cap.
func WithPatchLimit(n int64) DiffOption {
	return func(o *diffOptions) { o.patchLimit = n }
}

// GetCommitDiff returns a commit's metadata, unified diff patch, and per-file stats.
func (e *Engine) GetCommitDiff(ctx context.Context, repoID int64, sha string, opts ...DiffOption) (*CommitDetail, error) {
	resolved, err := e.ResolveRef(ctx, repoID, sha)
	if err != nil {
		return nil, err
	}

	commits, _, err := e.logCommits(ctx, repoID, maxLogOutput, true, "-1", "--format="+commitLogFormat, resolved)
	if err != nil {
		return nil, err
	}
	if len(commits) == 0 {
		return nil, ErrNotFound
	}

	dir := e.RepoPath(repoID)
	oldTree, newTree, err := firstParentTrees(ctx, dir, resolved)
	if err != nil {
		return nil, err
	}
	// A merge commit is diffed against its first parent only. The older
	// "-m --first-parent" does not do that: git diff-tree then lists the
	// changes against every parent, and only the first one was counted.
	diff, err := e.cappedDiff(ctx, dir, oldTree, newTree,
		[]string{"diff-tree", "--root", "--no-commit-id", "-r", "-M", "--diff-merges=first-parent"}, []string{resolved}, opts...)
	if err != nil {
		return nil, err
	}
	return &CommitDetail{
		Commit:         commits[0],
		Patch:          diff.patch,
		PatchTruncated: diff.patchTruncated,
		FilesTruncated: diff.filesTruncated,
		Files:          diff.files,
	}, nil
}

// maxParentListOutput caps the parent list of one commit, about 25k parents.
const maxParentListOutput = 1 << 20

// firstParentTrees returns the trees that git diff-tree --root
// --diff-merges=first-parent compares for a commit: its first parent's and
// its own. parentTree is "" for a root commit. The parent comes from its own
// git log and not from a parsed commit record, because a record that was cut
// by the log cap has no parents and would look like a root commit.
func firstParentTrees(ctx context.Context, dir, sha string) (parentTree, tree string, err error) {
	out, err := gitDirCapped(ctx, dir, maxParentListOutput, "log", "-1", "--format=%T %P", sha)
	if err != nil {
		return "", "", fmt.Errorf("read parents of %s: %w", sha, err)
	}
	ids := strings.Fields(string(out))
	if len(ids) == 0 {
		return "", "", fmt.Errorf("commit %s has no tree", sha)
	}
	if len(ids) == 1 {
		return "", ids[0], nil
	}
	trees, err := commitTrees(ctx, dir, ids[1])
	if err != nil {
		return "", "", err
	}
	return trees[ids[1]], ids[0], nil
}

// diffOutput is the result of cappedDiff.
type diffOutput struct {
	files          []DiffFile
	patch          string
	patchTruncated bool
	filesTruncated bool
}

// cappedDiff runs a diff command (cmd, then a mode, then revs) against the
// bare repo at dir three times: name-status, numstat, and patch. oldTree and
// newTree are the trees that the command compares.
//
// The changed files are counted first. Over maxDiffFiles, git diff does not
// run, because it would hold every changed path in memory. The result then
// has no files and no patch, with filesTruncated and patchTruncated set.
//
// The file lists are capped at listLimit, and going over it is an error that
// wraps ErrOutputTooLarge. The patch is capped at patchLimit, or at the
// lower limit set by WithPatchLimit. Going over that is not an error: the
// files are still returned, with an empty patch and patchTruncated set.
func (e *Engine) cappedDiff(ctx context.Context, dir, oldTree, newTree string, cmd, revs []string, opts ...DiffOption) (diffOutput, error) {
	var o diffOptions
	for _, opt := range opts {
		opt(&o)
	}
	patchLimit := e.patchLimit
	if o.patchLimit > 0 {
		patchLimit = min(patchLimit, o.patchLimit)
	}

	_, tooMany, err := e.countChangedFiles(ctx, dir, oldTree, newTree, e.maxDiffFiles)
	if err != nil {
		return diffOutput{}, err
	}
	if tooMany {
		return diffOutput{files: []DiffFile{}, patchTruncated: true, filesTruncated: true}, nil
	}

	run := func(limit int64, mode ...string) ([]byte, error) {
		args := append(append(append([]string{}, cmd...), mode...), revs...)
		return gitDirCapped(ctx, dir, limit, args...)
	}
	nameStatusOut, err := run(e.listLimit, "--name-status", "-z")
	if err != nil {
		return diffOutput{}, fmt.Errorf("diff name-status: %w", err)
	}
	numstatOut, err := run(e.listLimit, "--numstat", "-z")
	if err != nil {
		return diffOutput{}, fmt.Errorf("diff numstat: %w", err)
	}
	files := parseDiffFiles(nameStatusOut, numstatOut)
	patchOut, err := run(patchLimit, "-p")
	if errors.Is(err, ErrOutputTooLarge) {
		return diffOutput{files: files, patchTruncated: true}, nil
	}
	if err != nil {
		return diffOutput{}, fmt.Errorf("diff patch: %w", err)
	}
	return diffOutput{files: files, patch: string(patchOut)}, nil
}

// WriteArchive streams a tar.gz or zip archive of ref to w.
func (e *Engine) WriteArchive(ctx context.Context, repoID int64, ref, format, prefix string, w io.Writer) error {
	sha, err := e.ResolveRef(ctx, repoID, ref)
	if err != nil {
		return err
	}
	switch format {
	case "tar.gz", "zip":
	default:
		return fmt.Errorf("%w: unsupported archive format %q", ErrInvalidArg, format)
	}

	args := []string{"--git-dir=" + e.RepoPath(repoID), "archive", "--format=" + format}
	if prefix != "" {
		cleanPrefix := strings.TrimPrefix(prefix, "/")
		if strings.Contains(cleanPrefix, "..") || strings.ContainsAny(cleanPrefix, "\x00\r\n") {
			return fmt.Errorf("%w: invalid archive prefix", ErrInvalidArg)
		}
		if !strings.HasSuffix(cleanPrefix, "/") {
			cleanPrefix += "/"
		}
		args = append(args, "--prefix="+cleanPrefix)
	}
	args = append(args, sha)

	// The archive streams to w, so this process holds none of it. But a
	// tree bomb would make it endless, and git keeps a zip's whole central
	// directory in memory, so count the files first. Nothing is written to
	// w when the count is over the cap.
	if err := e.checkArchiveFileCount(ctx, repoID, sha); err != nil {
		return err
	}

	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = baseGitEnv()
	cmd.Stdout = w
	stderr := &cappedWriter{max: maxStderr}
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git archive failed: %s (%w)", strings.TrimSpace(stderr.buf.String()), err)
	}
	return nil
}

// checkArchiveFileCount returns an error that wraps ErrOutputTooLarge when
// the tree at sha has more than maxArchiveEntries files, or its listing is
// over maxArchiveListOutput bytes.
func (e *Engine) checkArchiveFileCount(ctx context.Context, repoID int64, sha string) error {
	files := 0
	truncated, err := e.scanRecords(ctx, repoID, maxArchiveListOutput, treeRecords, func(_ [][]byte, cut bool) bool {
		if !cut {
			files++
		}
		return files <= maxArchiveEntries
	}, "ls-tree", "-r", "-z", sha)
	if err != nil {
		return err
	}
	if truncated || files > maxArchiveEntries {
		return fmt.Errorf("archive has more than %d files: %w", maxArchiveEntries, ErrOutputTooLarge)
	}
	return nil
}

// commitFromFields builds a commit from the fields of one commitLogFormat
// record. A cut record (output over its cap) is used when its SHA field is
// complete. Its missing fields stay empty.
func commitFromFields(parts [][]byte, cut bool) (CommitSummary, bool) {
	if len(parts) < commitLogFields {
		// A cut record's last field is the one being read, so the SHA is
		// complete only when a field follows it.
		if !cut || len(parts) < 2 {
			return CommitSummary{}, false
		}
		parts = append(parts, make([][]byte, commitLogFields-len(parts))...)
	}
	sha := strings.TrimSpace(string(parts[0]))
	if sha == "" {
		return CommitSummary{}, false
	}
	var parents []string
	// A cut record never reached its end, so its parents, the last field,
	// are missing or incomplete.
	if p := strings.TrimSpace(string(parts[7])); p != "" && !cut {
		parents = strings.Fields(p)
	}
	return CommitSummary{
		SHA:         sha,
		ShortSHA:    string(parts[1]),
		Subject:     string(parts[2]),
		Body:        strings.TrimSpace(string(parts[3])),
		AuthorName:  string(parts[4]),
		AuthorEmail: string(parts[5]),
		AuthoredAt:  string(parts[6]),
		Parents:     parents,
	}, true
}

func countLines(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	n := bytes.Count(data, []byte{'\n'})
	if data[len(data)-1] != '\n' {
		n++
	}
	return n
}

func parseDiffFiles(nameStatusRaw, numstatRaw []byte) []DiffFile {
	files := []DiffFile{}
	indexByPath := make(map[string]int)

	// Parse --name-status -z output.
	tokens := bytes.Split(nameStatusRaw, []byte{0})
	for i := 0; i < len(tokens); {
		if len(tokens[i]) == 0 {
			i++
			continue
		}
		code := string(tokens[i])
		i++
		switch {
		case strings.HasPrefix(code, "R") || strings.HasPrefix(code, "C"):
			if i+1 >= len(tokens) {
				break
			}
			oldPath := string(tokens[i])
			newPath := string(tokens[i+1])
			i += 2
			status := "renamed"
			if strings.HasPrefix(code, "C") {
				status = "copied"
			}
			indexByPath[newPath] = len(files)
			files = append(files, DiffFile{
				Path:    newPath,
				OldPath: oldPath,
				Status:  status,
			})
		default:
			if i >= len(tokens) {
				break
			}
			p := string(tokens[i])
			i++
			status := "modified"
			switch code[0] {
			case 'A':
				status = "added"
			case 'D':
				status = "deleted"
			case 'M', 'T':
				status = "modified"
			}
			indexByPath[p] = len(files)
			files = append(files, DiffFile{
				Path:    p,
				OldPath: p,
				Status:  status,
			})
		}
	}

	// Parse --numstat -z output and merge additions/deletions into files.
	ntokens := bytes.Split(numstatRaw, []byte{0})
	for i := 0; i < len(ntokens); {
		if len(ntokens[i]) == 0 {
			i++
			continue
		}
		entry := string(ntokens[i])
		i++
		fields := strings.SplitN(entry, "\t", 3)
		if len(fields) < 3 {
			continue
		}
		add, _ := strconv.Atoi(fields[0])
		del, _ := strconv.Atoi(fields[1])
		p := fields[2]
		if p == "" {
			// Rename/copy format: "<add>\t<del>\t\0<old>\0<new>\0"
			if i+1 < len(ntokens) {
				p = string(ntokens[i+1])
				i += 2
			}
		}
		if idx, ok := indexByPath[p]; ok {
			files[idx].Additions = add
			files[idx].Deletions = del
		}
	}

	return files
}
