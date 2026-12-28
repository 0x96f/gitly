package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitly/internal/mail"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if len(b) == 0 {
		t.Fatalf("%s is empty", path)
	}
	return string(b)
}

func TestWritePreviewsWritesEveryFile(t *testing.T) {
	dir := t.TempDir()
	names, err := writePreviews(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(names) == 0 {
		t.Fatal("no samples written")
	}

	index := readFile(t, filepath.Join(dir, "index.html"))
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			t.Errorf("duplicate sample name %q", name)
		}
		seen[name] = true
		readFile(t, filepath.Join(dir, name+".html"))
		txt := readFile(t, filepath.Join(dir, name+".txt"))
		if !strings.HasPrefix(txt, "Subject: ") {
			t.Errorf("%s.txt does not start with a Subject line", name)
		}
		if !strings.Contains(index, `href="`+name+`.html"`) || !strings.Contains(index, `href="`+name+`.txt"`) {
			t.Errorf("index.html does not link %s", name)
		}
	}
}

func TestSamplesCoverEveryEventKind(t *testing.T) {
	kinds := []mail.EventKind{
		mail.IssueOpened, mail.IssueCommented, mail.IssueClosed, mail.IssueReopened,
		mail.PROpened, mail.PRCommented, mail.PRReviewed, mail.PRMerged, mail.PRClosed,
		mail.PRPushed, mail.PRReviewRequested, mail.IssueMentioned, mail.PRMentioned,
		mail.IssueAssigned, mail.PRAssigned,
	}
	var names []string
	for _, s := range samples() {
		names = append(names, s.Name)
	}
	all := " " + strings.Join(names, " ")
	for _, k := range kinds {
		if !strings.Contains(all, " "+string(k)) {
			t.Errorf("no sample for event kind %s", k)
		}
	}
}

// The sample quote and title hold raw HTML. It must be escaped in every
// HTML preview and in index.html, and stay literal in the text preview.
func TestPreviewsEscapeHostileInput(t *testing.T) {
	dir := t.TempDir()
	names, err := writePreviews(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := []string{"index.html"}
	for _, name := range names {
		files = append(files, name+".html")
	}
	for _, f := range files {
		body := readFile(t, filepath.Join(dir, f))
		if strings.Contains(strings.ToLower(body), "<script") {
			t.Errorf("%s contains a raw <script> tag", f)
		}
		if strings.Contains(body, `"closed"`) && strings.Contains(body, "> 2 MB") {
			t.Errorf("%s contains the raw title", f)
		}
	}

	html := readFile(t, filepath.Join(dir, "issue_opened.html"))
	if !strings.Contains(html, "&lt;script&gt;") {
		t.Error("issue_opened.html does not show the escaped <script> text")
	}
	txt := readFile(t, filepath.Join(dir, "issue_opened.txt"))
	if !strings.Contains(txt, `<script>alert("pwned")</script>`) {
		t.Error("issue_opened.txt does not keep the quote literal")
	}
}

func TestLongSampleIsTruncated(t *testing.T) {
	dir := t.TempDir()
	if _, err := writePreviews(dir); err != nil {
		t.Fatal(err)
	}
	txt := readFile(t, filepath.Join(dir, "issue_commented_long.txt"))
	if !strings.Contains(txt, "…") {
		t.Error("issue_commented_long.txt is not truncated")
	}
}
