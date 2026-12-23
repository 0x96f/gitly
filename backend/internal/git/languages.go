package git

import (
	"bytes"
	"context"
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
	"dockerfile": {Name: "Dockerfile", Color: "#384D54"},
	"makefile":   {Name: "Makefile", Color: "#427819"},
	"gnumakefile": {Name: "Makefile", Color: "#427819"},
}

const maxLangCacheEntries = 1024

func (e *Engine) invalidateLangCache(repoID int64) {
	e.langMu.Lock()
	defer e.langMu.Unlock()
	for k := range e.langCache {
		if k.repoID == repoID {
			delete(e.langCache, k)
		}
	}
}

// ComputeLanguages aggregates repository language statistics at ref using git ls-tree,
// cached in memory by (repoID, headSHA).
func (e *Engine) ComputeLanguages(ctx context.Context, repoID int64, ref string) ([]LanguageStat, error) {
	sha, err := e.ResolveRef(ctx, repoID, ref)
	if err != nil {
		return nil, err
	}

	key := langCacheKey{repoID: repoID, sha: sha}
	e.langMu.RLock()
	if cached, ok := e.langCache[key]; ok {
		e.langMu.RUnlock()
		out := make([]LanguageStat, len(cached))
		copy(out, cached)
		return out, nil
	}
	e.langMu.RUnlock()

	raw, err := e.gitRepo(ctx, repoID, "ls-tree", "-r", "-l", "-z", sha)
	if err != nil {
		return nil, err
	}

	totals := make(map[string]int64)
	colors := make(map[string]string)
	var grandTotal int64

	for _, rec := range bytes.Split(raw, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		tabIdx := bytes.IndexByte(rec, '\t')
		if tabIdx < 0 {
			continue
		}
		meta := strings.Fields(string(rec[:tabIdx]))
		if len(meta) < 4 || meta[1] != "blob" || meta[3] == "-" {
			continue
		}
		size, err := strconv.ParseInt(meta[3], 10, 64)
		if err != nil || size <= 0 {
			continue
		}

		filePath := string(rec[tabIdx+1:])
		lang, ok := detectLanguage(filePath)
		if !ok {
			continue
		}
		totals[lang.Name] += size
		colors[lang.Name] = lang.Color
		grandTotal += size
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

	e.langMu.Lock()
	if len(e.langCache) >= maxLangCacheEntries {
		e.langCache = make(map[langCacheKey][]LanguageStat)
	}
	cachedCopy := make([]LanguageStat, len(stats))
	copy(cachedCopy, stats)
	e.langCache[key] = cachedCopy
	e.langMu.Unlock()

	return stats, nil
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
