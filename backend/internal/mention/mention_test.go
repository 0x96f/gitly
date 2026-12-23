package mention

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	cases := []struct {
		name string
		body string
		want []string
	}{
		{"plain", "hey @bob", []string{"bob"}},
		{"start of text", "@bob look", []string{"bob"}},
		{"punctuation around", "(@bob), [@carol]: @dave!", []string{"bob", "carol", "dave"}},
		{"sentence full stop", "thanks @bob.", []string{"bob"}},
		{"dots inside name", "cc @a.b-c_d", []string{"a.b-c_d"}},
		{"uppercase is lowered", "@Bob and @BOB", []string{"bob"}},
		{"order and dedupe", "@carol @bob @carol", []string{"carol", "bob"}},
		{"several bodies", "", nil},
		{"email address", "mail bob@example.com or a@bob", nil},
		{"double at", "@@bob", nil},
		{"path before", "see owner/@bob", nil},
		{"owner/repo after", "@bob/repo", nil},
		{"at after name", "@bob@host", nil},
		{"non-ASCII before", "café@bob", nil},
		{"non-ASCII after", "@bobé", nil},
		{"bare at", "@ @. @-", nil},
		{"leading punctuation", "@.bob @-bob @_bob", nil},
		{"double dot", "@a..b", nil},
		{"dot git suffix", "@bob.git", nil},
		{"too long", "@" + strings.Repeat("a", 40), nil},
		{"max length", "@" + strings.Repeat("a", 39), []string{strings.Repeat("a", 39)}},
		{"inline code", "run `@bob` now, @carol", []string{"carol"}},
		{"double backtick code", "``a ` @bob`` @carol", []string{"carol"}},
		{"unmatched backtick", "a ` @bob", []string{"bob"}},
		{"code span across lines", "`x\n@bob` @carol", []string{"carol"}},
		{"fenced code", "```\n@bob\n```\n@carol", []string{"carol"}},
		{"tilde fence", "~~~go\n@bob\n~~~\n@carol", []string{"carol"}},
		{"longer closing fence", "```\n@bob\n`````\n@carol", []string{"carol"}},
		{"shorter fence does not close", "````\n```\n@bob\n````\n@carol", []string{"carol"}},
		{"unclosed fence runs to end", "@carol\n```\n@bob", []string{"carol"}},
		{"fence indented four spaces is not a fence", "    ```\n@bob", []string{"bob"}},
		{"backtick fence info with backtick is not a fence", "``` a`b\n@bob", []string{"bob"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Parse(tc.body)
			if fmt.Sprint(got) != fmt.Sprint(tc.want) {
				t.Fatalf("Parse(%q) = %v, want %v", tc.body, got, tc.want)
			}
		})
	}
}

func TestParseSeveralBodies(t *testing.T) {
	// An unclosed fence in the first body must not hide the second body.
	got := Parse("```\n@bob", "@carol @dave", "@carol")
	if fmt.Sprint(got) != "[carol dave]" {
		t.Fatalf("got %v", got)
	}
}

func TestParseCapsMentions(t *testing.T) {
	var b strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&b, "@user%d ", i)
	}
	got := Parse(b.String())
	if len(got) != MaxMentions {
		t.Fatalf("got %d mentions, want %d", len(got), MaxMentions)
	}
	if got[0] != "user0" || got[MaxMentions-1] != fmt.Sprintf("user%d", MaxMentions-1) {
		t.Fatalf("kept the wrong mentions: first %q, last %q", got[0], got[MaxMentions-1])
	}
	// The cap counts across bodies too.
	if got := Parse(b.String(), "@late"); len(got) != MaxMentions {
		t.Fatalf("several bodies: got %d mentions", len(got))
	}
}

func TestAdded(t *testing.T) {
	cases := []struct {
		old, new string
		want     []string
	}{
		{"", "@bob", []string{"bob"}},
		{"@bob", "@bob @carol", []string{"carol"}},
		{"@bob", "@BOB again", nil},
		{"@bob @carol", "@carol", nil},
		{"`@bob`", "@bob", []string{"bob"}},
	}
	for _, tc := range cases {
		if got := Added(tc.old, tc.new); fmt.Sprint(got) != fmt.Sprint(tc.want) {
			t.Fatalf("Added(%q, %q) = %v, want %v", tc.old, tc.new, got, tc.want)
		}
	}
}

func TestAddedLooksAtWholeOldBody(t *testing.T) {
	// Users mentioned past the cap in the old body were mentioned already,
	// so an edit must not treat them as new.
	var b strings.Builder
	for i := range MaxMentions + 10 {
		fmt.Fprintf(&b, "@user%d ", i)
	}
	old := b.String()
	if got := Added(old, "@user55"); len(got) != 0 {
		t.Fatalf("got %v, want nothing", got)
	}
}

// Hostile input: large bodies built to make a naive scanner quadratic must
// still parse quickly.
func TestParseLargeHostileInput(t *testing.T) {
	inputs := map[string]string{
		"many backtick runs": func() string {
			var b strings.Builder
			for n := 1; b.Len() < 1<<20; n++ {
				b.WriteString(strings.Repeat("`", n%2000+1))
				b.WriteString(" @x ")
			}
			return b.String()
		}(),
		"many at signs":   strings.Repeat("@", 1<<20),
		"many fences":     strings.Repeat("```\n", 1<<18),
		"one long name":   "@" + strings.Repeat("a", 1<<20),
		"unclosed fences": strings.Repeat("~~~~\n```\n", 1<<17),
	}
	for name, body := range inputs {
		start := time.Now()
		Parse(body)
		Added(body, body+" @bob")
		if d := time.Since(start); d > 2*time.Second {
			t.Fatalf("%s: took %v", name, d)
		}
	}
}
