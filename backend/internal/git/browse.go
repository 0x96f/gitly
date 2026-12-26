package git

import (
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
)

// ListBranches returns all branches ordered by most recently committed first.
func (e *Engine) ListBranches(ctx context.Context, repoID int64) ([]BranchInfo, error) {
	defaultBranch, _ := e.DefaultBranch(ctx, repoID)

	out, err := e.gitRepo(ctx, repoID,
		"for-each-ref",
		"--sort=-committerdate",
		"--format=%(refname:short)%00%(objectname)%00%(committerdate:iso-strict)%00%(subject)",
		"refs/heads/",
	)
	if err != nil {
		return nil, err
	}

	branches := []BranchInfo{}
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\x00", 4)
		if len(parts) < 4 {
			continue
		}
		branches = append(branches, BranchInfo{
			Name:      parts[0],
			SHA:       parts[1],
			IsDefault: parts[0] == defaultBranch,
			UpdatedAt: parts[2],
			Subject:   parts[3],
		})
	}
	return branches, nil
}

// ListTags returns all tags ordered by creator date descending.
func (e *Engine) ListTags(ctx context.Context, repoID int64) ([]TagInfo, error) {
	out, err := e.gitRepo(ctx, repoID,
		"for-each-ref",
		"--sort=-creatordate",
		"--format=%(refname:short)%00%(objectname)%00%(creatordate:iso-strict)%00%(contents:subject)",
		"refs/tags/",
	)
	if err != nil {
		return nil, err
	}

	tags := []TagInfo{}
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\x00", 4)
		if len(parts) < 4 {
			continue
		}
		tags = append(tags, TagInfo{
			Name:      parts[0],
			SHA:       parts[1],
			CreatedAt: parts[2],
			Message:   parts[3],
		})
	}
	return tags, nil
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

	out, err := e.gitRepo(ctx, repoID, "ls-tree", "-l", "-z", target)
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

	prefix := ""
	if relPath != "" {
		prefix = relPath + "/"
	}

	// Single git log pass handles most entries in one subprocess call.
	args := []string{
		"log", "-n", "250",
		"--name-only", "-z",
		"--format=%x1e%H%x1f%h%x1f%s%x1f%an%x1f%ae%x1f%aI%x1f",
		sha,
	}
	if relPath != "" {
		args = append(args, "--", relPath)
	}

	if out, err := e.gitRepo(ctx, repoID, args...); err == nil {
		records := bytes.Split(out, []byte{0x1e})
		for _, rec := range records {
			if len(rec) == 0 || len(remaining) == 0 {
				continue
			}
			parts := bytes.SplitN(rec, []byte{0x1f}, 7)
			if len(parts) < 7 {
				continue
			}
			cs := CommitSummary{
				SHA:         string(parts[0]),
				ShortSHA:    string(parts[1]),
				Subject:     string(parts[2]),
				AuthorName:  string(parts[3]),
				AuthorEmail: string(parts[4]),
				AuthoredAt:  string(parts[5]),
			}
			// parts[6] holds NUL-separated file paths touched by this commit.
			for _, rawPath := range bytes.Split(parts[6], []byte{0}) {
				p := strings.TrimSpace(string(rawPath))
				if p == "" {
					continue
				}
				if prefix != "" {
					if !strings.HasPrefix(p, prefix) {
						continue
					}
					p = strings.TrimPrefix(p, prefix)
				}
				seg := p
				if slash := strings.IndexByte(seg, '/'); slash >= 0 {
					seg = seg[:slash]
				}
				if idx, ok := remaining[seg]; ok {
					c := cs
					entries[idx].LastCommit = &c
					delete(remaining, seg)
				}
			}
		}
	}

	// Fallback for entries older than 250 commits.
	for _, idx := range remaining {
		if c, err := e.lastCommitForPath(ctx, repoID, sha, entries[idx].Path); err == nil && c != nil {
			entries[idx].LastCommit = c
		}
	}
}

func (e *Engine) lastCommitForPath(ctx context.Context, repoID int64, sha, relPath string) (*CommitSummary, error) {
	args := []string{"log", "-1", "--format=" + commitLogFormat, sha}
	if relPath != "" {
		args = append(args, "--", relPath)
	}
	out, err := e.gitRepo(ctx, repoID, args...)
	if err != nil {
		return nil, err
	}
	commits := parseCommitLog(out)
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
		"log",
		fmt.Sprintf("--skip=%d", skip),
		fmt.Sprintf("-n%d", perPage+1),
		"--format=" + commitLogFormat,
		sha,
	}
	if cleaned != "" {
		args = append(args, "--", cleaned)
	}

	out, err := e.gitRepo(ctx, repoID, args...)
	if err != nil {
		return nil, false, err
	}

	commits := parseCommitLog(out)
	hasMore := false
	if len(commits) > perPage {
		hasMore = true
		commits = commits[:perPage]
	}
	return commits, hasMore, nil
}

// GetCommitDiff returns a commit's metadata, unified diff patch, and per-file stats.
func (e *Engine) GetCommitDiff(ctx context.Context, repoID int64, sha string) (*CommitDetail, error) {
	resolved, err := e.ResolveRef(ctx, repoID, sha)
	if err != nil {
		return nil, err
	}

	logOut, err := e.gitRepo(ctx, repoID, "log", "-1", "--format="+commitLogFormat, resolved)
	if err != nil {
		return nil, err
	}
	commits := parseCommitLog(logOut)
	if len(commits) == 0 {
		return nil, ErrNotFound
	}

	files, patch, truncated, err := e.cappedDiff(ctx, e.RepoPath(repoID),
		[]string{"diff-tree", "--root", "--no-commit-id", "-r", "-M", "-m", "--first-parent"}, resolved)
	if err != nil {
		return nil, err
	}
	return &CommitDetail{
		Commit:         commits[0],
		Patch:          patch,
		PatchTruncated: truncated,
		Files:          files,
	}, nil
}

// cappedDiff runs a diff command (cmd, then a mode, then revs) against the
// bare repo at dir three times: name-status, numstat, and patch. The file
// lists are capped at listLimit, and going over it is an error that wraps
// ErrOutputTooLarge. The patch is capped at patchLimit. Going over that is
// not an error: the files are still returned, with an empty patch and
// truncated set to true.
func (e *Engine) cappedDiff(ctx context.Context, dir string, cmd []string, revs ...string) (files []DiffFile, patch string, truncated bool, err error) {
	run := func(limit int64, mode ...string) ([]byte, error) {
		args := append(append(append([]string{}, cmd...), mode...), revs...)
		return gitDirCapped(ctx, dir, limit, args...)
	}
	nameStatusOut, err := run(e.listLimit, "--name-status", "-z")
	if err != nil {
		return nil, "", false, fmt.Errorf("diff name-status: %w", err)
	}
	numstatOut, err := run(e.listLimit, "--numstat", "-z")
	if err != nil {
		return nil, "", false, fmt.Errorf("diff numstat: %w", err)
	}
	files = parseDiffFiles(nameStatusOut, numstatOut)
	patchOut, err := run(e.patchLimit, "-p")
	if errors.Is(err, ErrOutputTooLarge) {
		return files, "", true, nil
	}
	if err != nil {
		return nil, "", false, fmt.Errorf("diff patch: %w", err)
	}
	return files, string(patchOut), false, nil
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

	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = baseGitEnv()
	cmd.Stdout = w
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git archive failed: %s (%w)", strings.TrimSpace(stderr.String()), err)
	}
	return nil
}

func parseCommitLog(raw []byte) []CommitSummary {
	commits := []CommitSummary{}
	for _, rec := range bytes.Split(raw, []byte{0x1e}) {
		trimmed := bytes.TrimSpace(rec)
		if len(trimmed) == 0 {
			continue
		}
		parts := bytes.Split(rec, []byte{0x1f})
		if len(parts) < 8 {
			continue
		}
		sha := strings.TrimSpace(string(parts[0]))
		if sha == "" {
			continue
		}
		var parents []string
		if p := strings.TrimSpace(string(parts[7])); p != "" {
			parents = strings.Fields(p)
		}
		commits = append(commits, CommitSummary{
			SHA:         sha,
			ShortSHA:    string(parts[1]),
			Subject:     string(parts[2]),
			Body:        strings.TrimSpace(string(parts[3])),
			AuthorName:  string(parts[4]),
			AuthorEmail: string(parts[5]),
			AuthoredAt:  string(parts[6]),
			Parents:     parents,
		})
	}
	return commits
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
