package api

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"

	"gitly/internal/api/types"
	"gitly/internal/git"
	"gitly/internal/store"
)

func (s *Server) resolveRepoRef(r *http.Request, repo *store.Repo) string {
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref != "" {
		return ref
	}
	if repo.DefaultBranch != "" {
		return repo.DefaultBranch
	}
	return "main"
}

func (s *Server) handleRepoOverview(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}

	ctx := r.Context()
	empty, err := s.git.IsEmpty(ctx, repo.ID)
	if err != nil {
		writeGitError(w, err)
		return
	}

	if empty {
		writeJSON(w, http.StatusOK, types.RepoOverview{
			Ref:           repo.DefaultBranch,
			DefaultBranch: repo.DefaultBranch,
			IsEmpty:       true,
			Entries:       []git.TreeEntry{},
			Commits:       []git.CommitSummary{},
			Branches:      []git.BranchInfo{},
			Tags:          []git.TagInfo{},
			Counts:        types.RepoCounts{},
			Languages:     []git.LanguageStat{},
			Readme:        nil,
		})
		return
	}

	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	branches, err := s.git.ListBranches(ctx, repo.ID)
	if err != nil {
		writeGitError(w, err)
		return
	}
	if branches == nil {
		branches = []git.BranchInfo{}
	}

	if ref == "" {
		ref = repo.DefaultBranch
		if _, err := s.git.ResolveRef(ctx, repo.ID, ref); err != nil {
			if def, dErr := s.git.DefaultBranch(ctx, repo.ID); dErr == nil && def != "" {
				if _, rErr := s.git.ResolveRef(ctx, repo.ID, def); rErr == nil {
					ref = def
				}
			}
			if _, err := s.git.ResolveRef(ctx, repo.ID, ref); err != nil && len(branches) > 0 {
				ref = branches[0].Name
			}
		}
	}

	if _, err := s.git.ResolveRef(ctx, repo.ID, ref); err != nil {
		writeGitError(w, err)
		return
	}

	entries, err := s.git.ListTree(ctx, repo.ID, ref, "")
	if err != nil {
		writeTreeError(w, err)
		return
	}
	if entries == nil {
		entries = []git.TreeEntry{}
	}

	commits, _, err := s.git.ListCommits(ctx, repo.ID, ref, "", 1, 5)
	if err != nil {
		writeGitError(w, err)
		return
	}
	if commits == nil {
		commits = []git.CommitSummary{}
	}

	tags, err := s.git.ListTags(ctx, repo.ID)
	if err != nil {
		writeGitError(w, err)
		return
	}
	if tags == nil {
		tags = []git.TagInfo{}
	}

	commitCount, err := s.git.CountCommits(ctx, repo.ID, ref)
	if err != nil {
		commitCount = len(commits)
	}

	languages, err := s.git.ComputeLanguages(ctx, repo.ID, ref)
	if err != nil || languages == nil {
		languages = []git.LanguageStat{}
	}

	readme, _ := s.git.FindReadme(ctx, repo.ID, ref, "")

	writeJSON(w, http.StatusOK, types.RepoOverview{
		Ref:           ref,
		DefaultBranch: repo.DefaultBranch,
		IsEmpty:       false,
		Entries:       entries,
		Commits:       commits,
		Branches:      branches,
		Tags:          tags,
		Counts: types.RepoCounts{
			Commits:  commitCount,
			Branches: len(branches),
			Tags:     len(tags),
		},
		Languages: languages,
		Readme:    readme,
	})
}

func (s *Server) handleRepoTree(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}

	ctx := r.Context()
	ref := s.resolveRepoRef(r, repo)
	rawPath := r.URL.Query().Get("path")
	if err := git.ValidateRelPath(rawPath); err != nil {
		writeGitError(w, err)
		return
	}
	relPath := strings.TrimSuffix(rawPath, "/")

	if empty, err := s.git.IsEmpty(ctx, repo.ID); err == nil && empty {
		if relPath == "" {
			writeJSON(w, http.StatusOK, types.TreeResponse{Ref: ref, Path: "", Entries: []git.TreeEntry{}, Readme: nil})
			return
		}
		writeError(w, http.StatusNotFound, "not found")
		return
	}

	entries, err := s.git.ListTree(ctx, repo.ID, ref, relPath)
	if err != nil {
		writeTreeError(w, err)
		return
	}
	if entries == nil {
		entries = []git.TreeEntry{}
	}

	readme, _ := s.git.FindReadme(ctx, repo.ID, ref, relPath)

	writeJSON(w, http.StatusOK, types.TreeResponse{Ref: ref, Path: relPath, Entries: entries, Readme: readme})
}

func (s *Server) handleRepoBlob(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}

	ref := s.resolveRepoRef(r, repo)
	relPath := r.URL.Query().Get("path")

	blob, err := s.git.ReadBlob(r.Context(), repo.ID, ref, relPath, 0)
	if err != nil {
		writeGitError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, blob)
}

func (s *Server) handleRepoRaw(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}

	ref := s.resolveRepoRef(r, repo)
	relPath := r.URL.Query().Get("path")

	rc, size, err := s.git.ReadRawBlob(r.Context(), repo.ID, ref, relPath)
	if err != nil {
		writeGitError(w, err)
		return
	}
	defer rc.Close()

	var sniffBuf [4096]byte
	n, readErr := io.ReadFull(rc, sniffBuf[:])
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		writeError(w, http.StatusInternalServerError, "failed to read file")
		return
	}
	head := sniffBuf[:n]
	ct, csp := detectRawContentType(relPath, head)

	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", csp)
	if size >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, io.MultiReader(bytes.NewReader(head), rc))
}

const (
	rawDefaultCSP = "sandbox"
	rawSVGCSP     = "default-src 'none'; style-src 'unsafe-inline'; sandbox"
)

// detectRawContentType chooses the Content-Type and Content-Security-Policy for
// raw blob responses. SVG and AVIF require both a matching file extension and a
// verified header so spoofed files cannot be served as images.
func detectRawContentType(relPath string, head []byte) (contentType, csp string) {
	ext := strings.ToLower(path.Ext(relPath))
	if ext == ".svg" && looksLikeSVG(head) {
		return "image/svg+xml", rawSVGCSP
	}
	if ext == ".avif" && looksLikeAVIF(head) {
		return "image/avif", rawDefaultCSP
	}

	ct := http.DetectContentType(head)
	// Never serve active HTML/SVG/XML scripts inline from raw blob URLs.
	lowerCT := strings.ToLower(ct)
	if strings.Contains(lowerCT, "html") || strings.Contains(lowerCT, "xml") || strings.Contains(lowerCT, "svg") {
		ct = "text/plain; charset=utf-8"
	}
	return ct, rawDefaultCSP
}

// looksLikeSVG reports whether data starts with an optional XML prolog (UTF-8
// BOM, <?xml ...?>, XML comments, and <!DOCTYPE svg ...>) followed by an <svg
// root element.
func looksLikeSVG(data []byte) bool {
	if len(data) == 0 || bytes.IndexByte(data, 0) >= 0 {
		return false
	}
	s := bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})

	seenXML := false
	seenDoctype := false
	for i := 0; i < 64; i++ {
		s = trimLeadingASCIIWhitespace(s)
		if len(s) == 0 {
			return false
		}
		if !seenXML && len(s) > 5 && hasPrefixASCIIFold(s, "<?xml") && isASCIIWhitespace(s[5]) {
			end := bytes.Index(s[5:], []byte("?>"))
			if end < 0 {
				return false
			}
			s = s[5+end+2:]
			seenXML = true
			continue
		}
		if bytes.HasPrefix(s, []byte("<!--")) {
			end := bytes.Index(s[4:], []byte("-->"))
			if end < 0 {
				return false
			}
			s = s[4+end+3:]
			continue
		}
		if !seenDoctype && hasPrefixASCIIFold(s, "<!doctype") {
			rest := s[len("<!doctype"):]
			if len(rest) == 0 || !isASCIIWhitespace(rest[0]) {
				return false
			}
			rest = trimLeadingASCIIWhitespace(rest)
			if len(rest) < 4 || !hasPrefixASCIIFold(rest, "svg") {
				return false
			}
			next := rest[3]
			if !isASCIIWhitespace(next) && next != '>' && next != '[' {
				return false
			}
			rest = rest[3:]
			end := findDoctypeEnd(rest)
			if end < 0 {
				return false
			}
			s = rest[end+1:]
			seenDoctype = true
			continue
		}
		break
	}

	s = trimLeadingASCIIWhitespace(s)
	if len(s) < 5 || !hasPrefixASCIIFold(s, "<svg") {
		return false
	}
	b := s[4]
	return isASCIIWhitespace(b) || b == '>' || b == '/'
}

func findDoctypeEnd(b []byte) int {
	var quote byte
	inBracket := false
	for i, c := range b {
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '[':
			inBracket = true
		case ']':
			inBracket = false
		case '>':
			if !inBracket {
				return i
			}
		}
	}
	return -1
}

func isASCIIWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func trimLeadingASCIIWhitespace(b []byte) []byte {
	i := 0
	for i < len(b) && isASCIIWhitespace(b[i]) {
		i++
	}
	return b[i:]
}

func hasPrefixASCIIFold(b []byte, prefix string) bool {
	if len(b) < len(prefix) {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		c := b[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		p := prefix[i]
		if p >= 'A' && p <= 'Z' {
			p += 'a' - 'A'
		}
		if c != p {
			return false
		}
	}
	return true
}

// looksLikeAVIF reports whether data begins with an ISO BMFF ftyp box whose
// major brand is avif/avis, or whose major brand is mif1/msf1 with avif/avis
// in its compatible brands.
func looksLikeAVIF(data []byte) bool {
	if len(data) < 12 || string(data[4:8]) != "ftyp" {
		return false
	}
	boxSize := binary.BigEndian.Uint32(data[0:4])
	if boxSize < 12 {
		return false
	}
	boxEnd := len(data)
	if uint64(boxSize) < uint64(boxEnd) {
		boxEnd = int(boxSize)
	}
	major := string(data[8:12])
	if major == "avif" || major == "avis" {
		return true
	}
	if major != "mif1" && major != "msf1" {
		return false
	}
	for i := 16; i+4 <= boxEnd; i += 4 {
		brand := string(data[i : i+4])
		if brand == "avif" || brand == "avis" {
			return true
		}
	}
	return false
}

func (s *Server) handleRepoCommits(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}

	ctx := r.Context()
	ref := s.resolveRepoRef(r, repo)
	relPath := r.URL.Query().Get("path")
	page := parseQueryInt(r, "page", 1)
	perPage := parseQueryInt(r, "per_page", 30)

	if empty, err := s.git.IsEmpty(ctx, repo.ID); err == nil && empty {
		writeJSON(w, http.StatusOK, types.CommitsResponse{Ref: ref, Commits: []git.CommitSummary{}, HasMore: false})
		return
	}

	commits, hasMore, err := s.git.ListCommits(ctx, repo.ID, ref, relPath, page, perPage)
	if err != nil {
		writeGitError(w, err)
		return
	}
	if commits == nil {
		commits = []git.CommitSummary{}
	}

	writeJSON(w, http.StatusOK, types.CommitsResponse{Ref: ref, Commits: commits, HasMore: hasMore})
}

func (s *Server) handleRepoCommitDetail(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}

	sha := strings.TrimSpace(r.PathValue("sha"))
	detail, err := s.git.GetCommitDiff(r.Context(), repo.ID, sha, requestedPatchLimit(r))
	if err != nil {
		writeDiffError(w, err)
		return
	}
	if detail.Files == nil {
		detail.Files = []git.DiffFile{}
	}

	writeJSON(w, http.StatusOK, types.CommitDetail{
		Commit:         detail.Commit,
		Patch:          detail.Patch,
		PatchTruncated: detail.PatchTruncated,
		FilesTruncated: detail.FilesTruncated,
		Files:          detail.Files,
	})
}

// requestedPatchLimit reads max_patch_bytes, which lets a client ask for a
// smaller patch cap. A missing or invalid value keeps the default cap, and
// the engine never raises its cap.
func requestedPatchLimit(r *http.Request) git.DiffOption {
	return git.WithPatchLimit(int64(parseQueryInt(r, "max_patch_bytes", 0)))
}

// writeTreeError is writeGitError for the overview and tree routes. A
// directory whose listing is over the engine's cap gets 422 instead of a
// generic 500.
func writeTreeError(w http.ResponseWriter, err error) {
	if errors.Is(err, git.ErrOutputTooLarge) {
		writeError(w, http.StatusUnprocessableEntity, "directory is too large to display")
		return
	}
	writeGitError(w, err)
}

// writeDiffError is writeGitError for the commit, compare, and PR diff
// routes. A diff whose file list is over the engine's backstop cap gets
// 422 instead of a generic 500. A patch over its cap is not an error: the
// response has an empty patch and patch_truncated set to true.
func writeDiffError(w http.ResponseWriter, err error) {
	if errors.Is(err, git.ErrOutputTooLarge) {
		writeError(w, http.StatusUnprocessableEntity, "diff is too large to display")
		return
	}
	writeGitError(w, err)
}

func (s *Server) handleRepoBranches(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}

	branches, err := s.git.ListBranches(r.Context(), repo.ID)
	if err != nil {
		writeGitError(w, err)
		return
	}
	if branches == nil {
		branches = []git.BranchInfo{}
	}
	writeJSON(w, http.StatusOK, types.BranchesResponse{Branches: branches})
}

func (s *Server) handleRepoTags(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}

	tags, err := s.git.ListTags(r.Context(), repo.ID)
	if err != nil {
		writeGitError(w, err)
		return
	}
	if tags == nil {
		tags = []git.TagInfo{}
	}
	writeJSON(w, http.StatusOK, types.TagsResponse{Tags: tags})
}

func (s *Server) handleRepoArchive(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}

	ref := strings.TrimSpace(r.PathValue("ref"))
	format := strings.TrimSpace(strings.ToLower(r.URL.Query().Get("format")))
	if format == "" {
		format = "tar.gz"
	}
	if format != "tar.gz" && format != "zip" {
		writeError(w, http.StatusBadRequest, "format must be 'tar.gz' or 'zip'")
		return
	}

	if _, err := s.git.ResolveRef(r.Context(), repo.ID, ref); err != nil {
		writeGitError(w, err)
		return
	}

	safeRef := sanitizeArchiveFilename(ref)
	prefix := fmt.Sprintf("%s-%s", repo.Name, safeRef)
	filename := fmt.Sprintf("%s.%s", prefix, format)

	contentType := "application/gzip"
	if format == "zip" {
		contentType = "application/zip"
	}

	// The headers go out with the first archive byte, so an archive the
	// engine refuses before it starts (too many files) can still get 422.
	aw := &archiveWriter{w: w, start: func() {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
	}}
	err := s.git.WriteArchive(r.Context(), repo.ID, ref, format, prefix, aw)
	if err != nil && !aw.started && errors.Is(err, git.ErrOutputTooLarge) {
		writeError(w, http.StatusUnprocessableEntity, "repository has too many files to archive")
		return
	}
	if !aw.started {
		aw.start()
	}
}

// archiveWriter calls start once, before the first write.
type archiveWriter struct {
	w       io.Writer
	start   func()
	started bool
}

func (a *archiveWriter) Write(p []byte) (int, error) {
	if !a.started {
		a.started = true
		a.start()
	}
	return a.w.Write(p)
}

func (s *Server) handleRepoCompare(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}

	base := strings.TrimSpace(r.URL.Query().Get("base"))
	if base == "" {
		base = repo.DefaultBranch
	}
	head := strings.TrimSpace(r.URL.Query().Get("head"))
	if head == "" {
		writeError(w, http.StatusBadRequest, "head ref is required")
		return
	}

	headRepoID := repo.ID
	if headRepoParam := strings.TrimSpace(r.URL.Query().Get("head_repo")); headRepoParam != "" {
		headRepo, ok := s.resolveHeadRepoParam(w, r, headRepoParam)
		if !ok {
			return
		}
		headRepoID = headRepo.ID
	}

	cmp, err := s.git.Compare(r.Context(), repo.ID, base, headRepoID, head)
	if err != nil {
		writeDiffError(w, err)
		return
	}
	if cmp.Commits == nil {
		cmp.Commits = []git.CommitSummary{}
	}
	if cmp.Files == nil {
		cmp.Files = []git.DiffFile{}
	}
	if cmp.ConflictFiles == nil {
		cmp.ConflictFiles = []string{}
	}

	writeJSON(w, http.StatusOK, types.CompareResponse{
		BaseSHA:        cmp.BaseSHA,
		HeadSHA:        cmp.HeadSHA,
		Mergeable:      cmp.Mergeable,
		ConflictFiles:  cmp.ConflictFiles,
		Commits:        cmp.Commits,
		Patch:          cmp.Patch,
		PatchTruncated: cmp.PatchTruncated,
		FilesTruncated: cmp.FilesTruncated,
		Files:          cmp.Files,
	})
}

func (s *Server) resolveHeadRepoParam(w http.ResponseWriter, r *http.Request, spec string) (*store.Repo, bool) {
	parts := strings.Split(spec, "/")
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		writeError(w, http.StatusBadRequest, "head_repo must be in 'owner/repo' format")
		return nil, false
	}
	viewer := currentUser(r)
	vid := viewerIDPtr(viewer)

	headRepo, err := s.store.GetRepoByOwnerAndName(r.Context(), parts[0], parts[1], vid)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "head repository not found")
			return nil, false
		}
		writeError(w, http.StatusInternalServerError, "internal server error")
		return nil, false
	}

	canRead, err := s.store.CanReadRepo(r.Context(), headRepo.ID, vid)
	if err != nil || !canRead {
		writeError(w, http.StatusNotFound, "head repository not found")
		return nil, false
	}
	if scopes, isPAT := currentPATScopes(r); isPAT && headRepo.IsPrivate && !hasPATScope(scopes, "repo:read", "repo:write") {
		writeError(w, http.StatusNotFound, "head repository not found")
		return nil, false
	}
	return headRepo, true
}

func sanitizeArchiveFilename(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			b.WriteByte(c)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), ".-")
	if out == "" {
		return "ref"
	}
	return out
}
