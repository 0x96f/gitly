package store

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Limits that bound the SQL work one filter query can cause.
const (
	maxFilterQueryBytes = 512
	maxFilterTermBytes  = 256
	maxFilterSearch     = 10
	maxFilterLabels     = 10
	maxFilterAssignees  = 10
)

// truncateUTF8 cuts s to at most n bytes without splitting a rune.
func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// ParsedQuery holds structured qualifiers and free-text terms parsed from a
// Tangled-style issue/PR filter query string.
type ParsedQuery struct {
	State     string
	Labels    []string
	Assignees []string
	Author    string
	Search    []string
}

// ParseFilterQuery parses tokens such as:
//   - is:open, is:closed, is:merged, is:all
//   - label:bug, label:"good first issue"
//   - assignee:alice
//   - author:bob
//   - free-text terms and quoted phrases
func ParseFilterQuery(q string) ParsedQuery {
	res := ParsedQuery{
		Labels:    []string{},
		Assignees: []string{},
		Search:    []string{},
	}

	tokens := tokenizeFilterQuery(truncateUTF8(q, maxFilterQueryBytes))
	seenSearch := make(map[string]struct{})
	addSearch := func(term string) {
		term = truncateUTF8(term, maxFilterTermBytes)
		if term == "" || len(res.Search) >= maxFilterSearch {
			return
		}
		low := strings.ToLower(term)
		if _, ok := seenSearch[low]; ok {
			return
		}
		seenSearch[low] = struct{}{}
		res.Search = append(res.Search, term)
	}
	seenLabels := make(map[string]struct{})
	seenAssignees := make(map[string]struct{})

	for _, tok := range tokens {
		if tok.quoted {
			addSearch(tok.raw)
			continue
		}

		idx := strings.IndexByte(tok.raw, ':')
		if idx <= 0 {
			addSearch(tok.raw)
			continue
		}

		key := strings.ToLower(tok.raw[:idx])
		val := strings.TrimSpace(tok.raw[idx+1:])

		switch key {
		case "is":
			v := strings.ToLower(val)
			switch v {
			case "open", "closed", "merged", "all":
				res.State = v
			}
		case "label":
			if val == "" {
				continue
			}
			low := strings.ToLower(val)
			if _, ok := seenLabels[low]; !ok && len(res.Labels) < maxFilterLabels {
				seenLabels[low] = struct{}{}
				res.Labels = append(res.Labels, val)
			}
		case "assignee":
			if val == "" {
				continue
			}
			low := strings.ToLower(val)
			if _, ok := seenAssignees[low]; !ok && len(res.Assignees) < maxFilterAssignees {
				seenAssignees[low] = struct{}{}
				res.Assignees = append(res.Assignees, val)
			}
		case "author":
			if val != "" {
				res.Author = val
			}
		default:
			addSearch(tok.raw)
		}
	}

	return res
}

type filterToken struct {
	raw    string
	quoted bool
}

// tokenizeFilterQuery splits input on whitespace while keeping quoted strings
// (including qualifier:"quoted value") intact.
func tokenizeFilterQuery(s string) []filterToken {
	var tokens []filterToken
	runes := []rune(s)
	n := len(runes)
	i := 0

	for i < n {
		for i < n && unicode.IsSpace(runes[i]) {
			i++
		}
		if i >= n {
			break
		}

		// Leading quote indicates a standalone quoted phrase (free-text search).
		if runes[i] == '"' || runes[i] == '\'' {
			quote := runes[i]
			i++
			var buf strings.Builder
			for i < n && runes[i] != quote {
				if runes[i] == '\\' && i+1 < n && (runes[i+1] == quote || runes[i+1] == '\\') {
					i++
				}
				buf.WriteRune(runes[i])
				i++
			}
			if i < n && runes[i] == quote {
				i++
			}
			tokens = append(tokens, filterToken{raw: buf.String(), quoted: true})
			continue
		}

		// Regular token, possibly containing a quoted value after ':'.
		var buf strings.Builder
		for i < n && !unicode.IsSpace(runes[i]) {
			if runes[i] == '"' || runes[i] == '\'' {
				quote := runes[i]
				i++
				for i < n && runes[i] != quote {
					if runes[i] == '\\' && i+1 < n && (runes[i+1] == quote || runes[i+1] == '\\') {
						i++
					}
					buf.WriteRune(runes[i])
					i++
				}
				if i < n && runes[i] == quote {
					i++
				}
				continue
			}
			buf.WriteRune(runes[i])
			i++
		}
		tokens = append(tokens, filterToken{raw: buf.String(), quoted: false})
	}

	return tokens
}

// IssueFilterFromQuery converts a raw Tangled-style query string into an IssueFilter.
func IssueFilterFromQuery(q string) IssueFilter {
	pq := ParseFilterQuery(q)
	return IssueFilter{
		State:     pq.State,
		Labels:    pq.Labels,
		Assignees: pq.Assignees,
		Author:    pq.Author,
		Search:    pq.Search,
	}
}

// PRFilterFromQuery converts a raw Tangled-style query string into a PRFilter.
func PRFilterFromQuery(q string) PRFilter {
	pq := ParseFilterQuery(q)
	return PRFilter{
		State:     pq.State,
		Labels:    pq.Labels,
		Assignees: pq.Assignees,
		Author:    pq.Author,
		Search:    pq.Search,
	}
}
