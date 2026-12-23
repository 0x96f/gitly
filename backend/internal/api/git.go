package api

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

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
		writeJSON(w, http.StatusOK, map[string]any{
			"ref":            repo.DefaultBranch,
			"default_branch": repo.DefaultBranch,
			"is_empty":       true,
			"entries":        []git.TreeEntry{},
			"commits":        []git.CommitSummary{},
			"branches":       []git.BranchInfo{},
			"tags":           []git.TagInfo{},
			"counts": map[string]int{
				"commits":  0,
				"branches": 0,
				"tags":     0,
			},
			"languages": []git.LanguageStat{},
			"readme":    nil,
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
		writeGitError(w, err)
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

	writeJSON(w, http.StatusOK, map[string]any{
		"ref":            ref,
		"default_branch": repo.DefaultBranch,
		"is_empty":       false,
		"entries":        entries,
		"commits":        commits,
		"branches":       branches,
		"tags":           tags,
		"counts": map[string]int{
			"commits":  commitCount,
			"branches": len(branches),
			"tags":     len(tags),
		},
		"languages": languages,
		"readme":    readme,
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
			writeJSON(w, http.StatusOK, map[string]any{
				"ref":     ref,
				"path":    "",
				"entries": []git.TreeEntry{},
				"readme":  nil,
			})
			return
		}
		writeError(w, http.StatusNotFound, "not found")
		return
	}

	entries, err := s.git.ListTree(ctx, repo.ID, ref, relPath)
	if err != nil {
		writeGitError(w, err)
		return
	}
	if entries == nil {
		entries = []git.TreeEntry{}
	}

	readme, _ := s.git.FindReadme(ctx, repo.ID, ref, relPath)

	writeJSON(w, http.StatusOK, map[string]any{
		"ref":     ref,
		"path":    relPath,
		"entries": entries,
		"readme":  readme,
	})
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

	var sniffBuf [512]byte
	n, readErr := io.ReadFull(rc, sniffBuf[:])
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		writeError(w, http.StatusInternalServerError, "failed to read file")
		return
	}
	head := sniffBuf[:n]
	ct := http.DetectContentType(head)
	// Never serve active HTML/SVG/XML scripts inline from raw blob URLs.
	lowerCT := strings.ToLower(ct)
	if strings.Contains(lowerCT, "html") || strings.Contains(lowerCT, "xml") || strings.Contains(lowerCT, "svg") {
		ct = "text/plain; charset=utf-8"
	}

	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	if size >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, io.MultiReader(bytes.NewReader(head), rc))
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
		writeJSON(w, http.StatusOK, map[string]any{
			"ref":      ref,
			"commits":  []git.CommitSummary{},
			"has_more": false,
		})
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

	writeJSON(w, http.StatusOK, map[string]any{
		"ref":      ref,
		"commits":  commits,
		"has_more": hasMore,
	})
}

func (s *Server) handleRepoCommitDetail(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.resolveRepo(w, r, false, false)
	if !ok {
		return
	}

	sha := strings.TrimSpace(r.PathValue("sha"))
	detail, err := s.git.GetCommitDiff(r.Context(), repo.ID, sha)
	if err != nil {
		writeGitError(w, err)
		return
	}
	if detail.Files == nil {
		detail.Files = []git.DiffFile{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"commit": detail.Commit,
		"patch":  detail.Patch,
		"files":  detail.Files,
	})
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
	writeJSON(w, http.StatusOK, map[string]any{"branches": branches})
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
	writeJSON(w, http.StatusOK, map[string]any{"tags": tags})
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

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)

	_ = s.git.WriteArchive(r.Context(), repo.ID, ref, format, prefix, w)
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
		writeGitError(w, err)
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

	writeJSON(w, http.StatusOK, map[string]any{
		"base_sha":       cmp.BaseSHA,
		"head_sha":       cmp.HeadSHA,
		"mergeable":      cmp.Mergeable,
		"conflict_files": cmp.ConflictFiles,
		"commits":        cmp.Commits,
		"patch":          cmp.Patch,
		"files":          cmp.Files,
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
