package git

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"sort"
	"strconv"
	"strings"
)

type langMeta struct {
	Name  string
	Color string
}

var extLanguages = map[string]langMeta{
	".go":      {Name: "Go", Color: "#00ADD8"},
	".ts":      {Name: "TypeScript", Color: "#3178C6"},
	".tsx":     {Name: "TypeScript", Color: "#3178C6"},
	".mts":     {Name: "TypeScript", Color: "#3178C6"},
	".cts":     {Name: "TypeScript", Color: "#3178C6"},
	".js":      {Name: "JavaScript", Color: "#F1E05A"},
	".jsx":     {Name: "JavaScript", Color: "#F1E05A"},
	".mjs":     {Name: "JavaScript", Color: "#F1E05A"},
	".cjs":     {Name: "JavaScript", Color: "#F1E05A"},
	".py":      {Name: "Python", Color: "#3572A5"},
	".rs":      {Name: "Rust", Color: "#DEA584"},
	".c":       {Name: "C", Color: "#555555"},
	".h":       {Name: "C", Color: "#555555"},
	".cpp":     {Name: "C++", Color: "#F34B7D"},
	".cc":      {Name: "C++", Color: "#F34B7D"},
	".cxx":     {Name: "C++", Color: "#F34B7D"},
	".hpp":     {Name: "C++", Color: "#F34B7D"},
	".java":    {Name: "Java", Color: "#B07219"},
	".kt":      {Name: "Kotlin", Color: "#A97BFF"},
	".kts":     {Name: "Kotlin", Color: "#A97BFF"},
	".rb":      {Name: "Ruby", Color: "#701516"},
	".php":     {Name: "PHP", Color: "#4F5D95"},
	".cs":      {Name: "C#", Color: "#178600"},
	".swift":   {Name: "Swift", Color: "#F05138"},
	".zig":     {Name: "Zig", Color: "#EC915C"},
	".sh":      {Name: "Shell", Color: "#89E051"},
	".bash":    {Name: "Shell", Color: "#89E051"},
	".zsh":     {Name: "Shell", Color: "#89E051"},
	".css":     {Name: "CSS", Color: "#563D7C"},
	".scss":    {Name: "SCSS", Color: "#C6538C"},
	".less":    {Name: "Less", Color: "#1D365D"},
	".html":    {Name: "HTML", Color: "#E34C26"},
	".htm":     {Name: "HTML", Color: "#E34C26"},
	".vue":     {Name: "Vue", Color: "#41B883"},
	".svelte":  {Name: "Svelte", Color: "#FF3E00"},
	".sql":     {Name: "SQL", Color: "#E38C00"},
	".json":    {Name: "JSON", Color: "#292929"},
	".yaml":    {Name: "YAML", Color: "#CB171E"},
	".yml":     {Name: "YAML", Color: "#CB171E"},
	".toml":    {Name: "TOML", Color: "#9C4221"},
	".xml":     {Name: "XML", Color: "#0060AC"},
	".md":      {Name: "Markdown", Color: "#083FA1"},
	".dart":    {Name: "Dart", Color: "#00B4AB"},
	".lua":     {Name: "Lua", Color: "#000080"},
	".ex":      {Name: "Elixir", Color: "#6E4A7E"},
	".exs":     {Name: "Elixir", Color: "#6E4A7E"},
	".hs":      {Name: "Haskell", Color: "#5E5086"},
	".scala":   {Name: "Scala", Color: "#C22D40"},
	".r":       {Name: "R", Color: "#198CE7"},
	".nix":     {Name: "Nix", Color: "#7E7EFF"},
	".tf":      {Name: "HCL", Color: "#844FBA"},
	".proto":   {Name: "Protocol Buffers", Color: "#6E6E6E"},
	".graphql": {Name: "GraphQL", Color: "#E10098"},
	".gql":     {Name: "GraphQL", Color: "#E10098"},
}

var filenameLanguages = map[string]langMeta{
	"dockerfile":  {Name: "Dockerfile", Color: "#384D54"},
	"makefile":    {Name: "Makefile", Color: "#427819"},
	"gnumakefile": {Name: "Makefile", Color: "#427819"},
}

const maxLangCacheEntries = 1024

// Caps for ComputeLanguages. A tree bomb (nested trees that point at the
// same subtree many times) names billions of files with a few objects, so
// the recursive listing is streamed and stops at these caps.
const (
	// maxLanguageEntries is the most files counted. Past it, the stats are
	// unavailable for that commit.
	maxLanguageEntries = 500_000
	// maxLanguageListOutput caps the bytes read from ls-tree -r.
	maxLanguageListOutput = 128 << 20
	// maxLanguageSizeOutput caps the bytes read from cat-file --batch-check.
	maxLanguageSizeOutput = 64 << 20
)

// errLanguagesTooLarge means the tree at a commit is over the language
// caps. It wraps ErrOutputTooLarge.
var errLanguagesTooLarge = fmt.Errorf("language stats unavailable: tree has too many files: %w", ErrOutputTooLarge)

// langCacheEntry is a cached ComputeLanguages outcome. tooLarge records
// that the tree is over the caps, so a repeat request does not run git
// again.
type langCacheEntry struct {
	stats    []LanguageStat
	tooLarge bool
}

func (e *Engine) invalidateLangCache(repoID int64) {
	e.langMu.Lock()
	defer e.langMu.Unlock()
	for k := range e.langCache {
		if k.repoID == repoID {
			delete(e.langCache, k)
		}
	}
}

// ComputeLanguages sums blob sizes at ref by language. Results are cached
// in memory by (repoID, commit SHA). When the tree has more than
// maxLanguageEntries files, or its listing is over the byte caps, it returns
// an error that wraps ErrOutputTooLarge, and caches that outcome too.
func (e *Engine) ComputeLanguages(ctx context.Context, repoID int64, ref string) ([]LanguageStat, error) {
	sha, err := e.ResolveRef(ctx, repoID, ref)
	if err != nil {
		return nil, err
	}

	key := langCacheKey{repoID: repoID, sha: sha}
	e.langMu.RLock()
	if cached, ok := e.langCache[key]; ok {
		e.langMu.RUnlock()
		if cached.tooLarge {
			return nil, errLanguagesTooLarge
		}
		out := make([]LanguageStat, len(cached.stats))
		copy(out, cached.stats)
		return out, nil
	}
	e.langMu.RUnlock()

	stats, err := e.computeLanguages(ctx, repoID, sha)
	tooLarge := errors.Is(err, ErrOutputTooLarge)
	if err != nil && !tooLarge {
		// Other failures, such as a canceled request, are not cached.
		return nil, err
	}

	e.langMu.Lock()
	if len(e.langCache) >= maxLangCacheEntries {
		e.langCache = make(map[langCacheKey]langCacheEntry)
	}
	cachedCopy := make([]LanguageStat, len(stats))
	copy(cachedCopy, stats)
	e.langCache[key] = langCacheEntry{stats: cachedCopy, tooLarge: tooLarge}
	e.langMu.Unlock()

	if tooLarge {
		return nil, errLanguagesTooLarge
	}
	return stats, nil
}

// computeLanguages lists the files at sha without sizes, then asks git for
// the size of each distinct blob once. Asking ls-tree for sizes (-l) is
// slow when one loose blob appears many times, which is what a tree bomb
// does.
func (e *Engine) computeLanguages(ctx context.Context, repoID int64, sha string) ([]LanguageStat, error) {
	// uses counts, per blob ID, how many files of each language use it.
	uses := make(map[string]map[string]int64)
	colors := make(map[string]string)
	entries := 0
	tooMany := false

	truncated, err := e.scanRecords(ctx, repoID, maxLanguageListOutput, treeRecords, func(fields [][]byte, cut bool) bool {
		if cut || len(fields) == 0 {
			return true
		}
		entries++
		if entries > maxLanguageEntries {
			tooMany = true
			return false
		}
		// "<mode> SP <type> SP <object ID> TAB <path>"
		rec := fields[0]
		tabIdx := bytes.IndexByte(rec, '\t')
		if tabIdx < 0 {
			return true
		}
		meta := strings.Fields(string(rec[:tabIdx]))
		if len(meta) < 3 || meta[1] != "blob" {
			return true
		}
		lang, ok := detectLanguage(string(rec[tabIdx+1:]))
		if !ok {
			return true
		}
		byLang := uses[meta[2]]
		if byLang == nil {
			byLang = make(map[string]int64, 1)
			uses[meta[2]] = byLang
		}
		byLang[lang.Name]++
		colors[lang.Name] = lang.Color
		return true
	}, "ls-tree", "-r", "-z", sha)
	if err != nil {
		return nil, err
	}
	if truncated || tooMany {
		return nil, errLanguagesTooLarge
	}

	totals := make(map[string]int64)
	var grandTotal int64
	if len(uses) > 0 {
		var input strings.Builder
		for oid := range uses {
			input.WriteString(oid)
			input.WriteByte('\n')
		}
		sizes, err := e.blobSizes(ctx, repoID, input.String())
		if err != nil {
			return nil, err
		}
		for oid, byLang := range uses {
			size := sizes[oid]
			if size <= 0 {
				continue
			}
			for name, count := range byLang {
				totals[name] += size * count
				grandTotal += size * count
			}
		}
	}

	stats := make([]LanguageStat, 0, len(totals))
	if grandTotal > 0 {
		for name, b := range totals {
			pct := math.Round((float64(b)/float64(grandTotal))*1000) / 10
			stats = append(stats, LanguageStat{
				Name:       name,
				Color:      colors[name],
				Bytes:      b,
				Percentage: pct,
			})
		}
		sort.Slice(stats, func(i, j int) bool {
			if stats[i].Bytes != stats[j].Bytes {
				return stats[i].Bytes > stats[j].Bytes
			}
			return stats[i].Name < stats[j].Name
		})
	}
	return stats, nil
}

// blobSizes returns the size of each object ID listed, one per line, in
// oids. Objects that git cannot find are left out.
func (e *Engine) blobSizes(ctx context.Context, repoID int64, oids string) (map[string]int64, error) {
	sizes := make(map[string]int64)
	err := streamGit(ctx, "", strings.NewReader(oids), nil, maxLanguageSizeOutput, func(r io.Reader) error {
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			// "<object ID> <size>", or "<object ID> missing".
			oid, sizeText, ok := strings.Cut(sc.Text(), " ")
			if !ok {
				continue
			}
			if size, err := strconv.ParseInt(sizeText, 10, 64); err == nil {
				sizes[oid] = size
			}
		}
		return sc.Err()
	}, "--git-dir="+e.RepoPath(repoID), "cat-file", "--batch-check=%(objectname) %(objectsize)")
	if err != nil {
		return nil, err
	}
	return sizes, nil
}

func detectLanguage(filePath string) (langMeta, bool) {
	base := strings.ToLower(path.Base(filePath))
	if lang, ok := filenameLanguages[base]; ok {
		return lang, true
	}
	ext := strings.ToLower(path.Ext(base))
	if lang, ok := extLanguages[ext]; ok {
		return lang, true
	}
	return langMeta{}, false
}
