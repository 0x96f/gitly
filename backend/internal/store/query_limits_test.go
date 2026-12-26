package store

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestParseFilterQueryCapsDistinctSearchTerms(t *testing.T) {
	var parts []string
	for i := 0; i < 5000; i++ {
		parts = append(parts, fmt.Sprintf("t%d", i))
	}
	got := ParseFilterQuery(strings.Join(parts, " "))
	if len(got.Search) != 10 {
		t.Fatalf("search terms = %d, want 10", len(got.Search))
	}
}

func TestParseFilterQueryDedupesSearchTerms(t *testing.T) {
	got := ParseFilterQuery(strings.Repeat("Foo foo ", 500))
	if len(got.Search) != 1 {
		t.Fatalf("search terms = %d, want 1", len(got.Search))
	}
}

func TestParseFilterQueryCapsLabelsAndAssignees(t *testing.T) {
	var parts []string
	for i := 0; i < 1000; i++ {
		parts = append(parts, fmt.Sprintf("label:x%d", i), fmt.Sprintf("assignee:u%d", i))
	}
	got := ParseFilterQuery(strings.Join(parts, " "))
	if len(got.Labels) != 10 || len(got.Assignees) != 10 {
		t.Fatalf("labels=%d assignees=%d, want 10 each", len(got.Labels), len(got.Assignees))
	}
}

func TestParseFilterQueryTruncatesLongQuery(t *testing.T) {
	// 100 KB of 8-byte terms; only the first 512 bytes may be parsed.
	q := strings.Repeat("abc", 40000)
	got := ParseFilterQuery(q)
	if len(got.Search) != 1 || len(got.Search[0]) > maxFilterTermBytes {
		t.Fatalf("unexpected search result: %d terms", len(got.Search))
	}
	q = strings.Repeat("a ", 50000)
	if n := len(ParseFilterQuery(q).Search); n != 1 {
		t.Fatalf("terms = %d, want 1", n)
	}
	q = strings.Repeat("a", 511) + " zzz " + strings.Repeat("b", 1000)
	for _, s := range ParseFilterQuery(q).Search {
		if s == "zzz" || strings.HasPrefix(s, "b") {
			t.Fatalf("parsed beyond 512 bytes: %q", s)
		}
	}
}

func TestParseFilterQueryMultibyteTruncationStaysValid(t *testing.T) {
	// 3-byte runes: 512 is not a multiple of 3, so the cut lands mid-rune.
	q := strings.Repeat("世", 1000)
	got := ParseFilterQuery(q)
	if len(got.Search) != 1 {
		t.Fatalf("terms = %d, want 1", len(got.Search))
	}
	term := got.Search[0]
	if !utf8.ValidString(term) || len(term) > maxFilterTermBytes {
		t.Fatalf("term invalid or too long: len=%d valid=%v", len(term), utf8.ValidString(term))
	}
	if len(truncateUTF8(q, maxFilterQueryBytes)) > maxFilterQueryBytes || !utf8.ValidString(truncateUTF8(q, maxFilterQueryBytes)) {
		t.Fatal("truncateUTF8 broke the rune boundary")
	}
}
