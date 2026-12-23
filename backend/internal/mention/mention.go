// Package mention finds @username mentions in Markdown text.
//
// A mention is "@" followed by a username, where the "@" starts the text or
// follows a character that cannot be part of a word, an email address, or a
// path. So "@bob" and "(@bob)" are mentions, but "a@bob.com" and "x/@bob" are
// not. Mentions inside fenced code blocks and inline code spans are ignored.
//
// The rules here must match the web renderer in web/src/lib/markdown.ts.
package mention

import "strings"

// MaxMentions caps how many users one text can mention, so a single comment
// cannot email the whole instance.
const MaxMentions = 50

// maxNameLen matches the username length limit in auth.ValidateUsername.
const maxNameLen = 39

// Parse returns the usernames mentioned in bodies: lowercased, without
// duplicates, in the order they first appear, and at most MaxMentions.
// Each body is parsed on its own, so an unclosed code fence in one body does
// not hide mentions in the next.
func Parse(bodies ...string) []string {
	return parse(MaxMentions, bodies...)
}

// ParseAll is Parse without the MaxMentions cap. Use it to find names to
// display, never to choose who gets email.
func ParseAll(bodies ...string) []string {
	return parse(-1, bodies...)
}

// Added returns the usernames mentioned in newBody but not in oldBody. Use it
// on edits, so only newly mentioned users get email.
func Added(oldBody, newBody string) []string {
	before := map[string]bool{}
	for _, name := range ParseAll(oldBody) {
		before[name] = true
	}
	var added []string
	for _, name := range Parse(newBody) {
		if !before[name] {
			added = append(added, name)
		}
	}
	return added
}

// parse collects mentions from bodies. limit < 0 means no limit.
func parse(limit int, bodies ...string) []string {
	var names []string
	seen := map[string]bool{}
	for _, body := range bodies {
		text := stripCode(body)
		for i := 0; i < len(text); i++ {
			if limit >= 0 && len(names) >= limit {
				return names
			}
			if text[i] != '@' || (i > 0 && !isBoundary(text[i-1])) {
				continue
			}
			end := i + 1
			for end < len(text) && isNameChar(text[end]) {
				end++
			}
			raw := text[i+1 : end]
			i = end - 1
			// "@bob/repo", "@bob@host", and "@bobé" are not mentions of bob.
			if end < len(text) && (text[end] == '/' || text[end] == '@' || text[end] >= 0x80) {
				continue
			}
			// "thanks @bob." mentions bob: a sentence's full stop is not part
			// of the name.
			name := strings.TrimRight(raw, ".")
			name = strings.ToLower(name)
			if !validName(name) || seen[name] {
				continue
			}
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}

// isBoundary reports whether c may come right before a mention's "@".
func isBoundary(c byte) bool {
	return !isNameChar(c) && c != '/' && c != '@' && c < 0x80
}

func isNameChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.'
}

// validName applies the username slug rules from auth.ValidateUsername,
// except the reserved-name list: lookups decide whether a user exists.
func validName(s string) bool {
	if s == "" || len(s) > maxNameLen {
		return false
	}
	if c := s[0]; !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
		return false
	}
	return !strings.Contains(s, "..") && !strings.HasSuffix(s, ".git")
}

// stripCode blanks out fenced code blocks and inline code spans, keeping all
// other text in place.
func stripCode(body string) string {
	return stripInlineCode(stripFences(body))
}

// stripFences drops the lines of fenced code blocks (``` or ~~~, indented at
// most three spaces). As in CommonMark, an unclosed fence runs to the end.
func stripFences(body string) string {
	if !strings.Contains(body, "```") && !strings.Contains(body, "~~~") {
		return body
	}
	var out strings.Builder
	out.Grow(len(body))
	var fenceChar byte
	fenceLen := 0
	for line := range strings.Lines(body) {
		ch, n, info := fenceOpening(line)
		switch {
		case fenceLen == 0 && n > 0 && !(ch == '`' && strings.ContainsRune(info, '`')):
			fenceChar, fenceLen = ch, n
			out.WriteByte('\n')
		case fenceLen > 0:
			if ch == fenceChar && n >= fenceLen && strings.TrimSpace(info) == "" {
				fenceLen = 0
			}
			out.WriteByte('\n')
		default:
			out.WriteString(line)
		}
	}
	return out.String()
}

// fenceOpening reports the fence character and length if line starts a code
// fence, and the text after the fence.
func fenceOpening(line string) (byte, int, string) {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 || trimmed == "" {
		return 0, 0, ""
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, ""
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, ""
	}
	return ch, n, trimmed[n:]
}

// stripInlineCode replaces the contents of inline code spans with spaces. A
// span opens with a run of backticks and closes with the next run of the same
// length. A run with no closer is plain text. The scan is linear: closers are
// found through a per-length cursor instead of searching ahead each time.
func stripInlineCode(text string) string {
	if !strings.Contains(text, "`") {
		return text
	}
	type run struct{ start, n int }
	var runs []run
	for i := 0; i < len(text); {
		if text[i] != '`' {
			i++
			continue
		}
		j := i
		for j < len(text) && text[j] == '`' {
			j++
		}
		runs = append(runs, run{i, j - i})
		i = j
	}
	byLen := map[int][]int{} // run length -> indexes into runs, in order
	for idx, r := range runs {
		byLen[r.n] = append(byLen[r.n], idx)
	}
	cursor := map[int]int{} // run length -> next unused position in byLen
	out := []byte(text)
	for idx := 0; idx < len(runs); idx++ {
		r := runs[idx]
		list := byLen[r.n]
		pos := cursor[r.n]
		for pos < len(list) && list[pos] <= idx {
			pos++
		}
		cursor[r.n] = pos
		if pos == len(list) {
			continue // no closer: the backticks are plain text
		}
		closer := list[pos]
		end := runs[closer].start + r.n
		for k := r.start; k < end; k++ {
			if out[k] != '\n' {
				out[k] = ' '
			}
		}
		idx = closer
	}
	return string(out)
}
