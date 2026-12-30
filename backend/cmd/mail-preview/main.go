// Command mail-preview renders every email template with sample data so
// you can check the wording and layout in a browser. It calls the same
// public functions in gitly/internal/mail that the server uses, so the
// previews match production output.
//
// Usage (from backend/):
//
//	go run ./cmd/mail-preview -out build/emails
//
// It writes <name>.html and <name>.txt for each sample, plus index.html.
// Existing files with the same names are overwritten. Nothing else in the
// output directory is touched.
package main

import (
	"flag"
	"fmt"
	"html/template"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gitly/internal/mail"
)

const baseURL = "https://git.example.com"

// sample is one named email to preview.
type sample struct {
	Name string
	Msg  mail.Message
}

var (
	alice = mail.Recipient{Email: "alice@example.com", Name: "Alice Anders"}
	bob   = mail.Recipient{Email: "bob@example.com", Name: "Bob Brown"}
)

// hostileQuote is a multi-paragraph body with characters that must be
// escaped in HTML. It shows how user input looks in a quote.
const hostileQuote = `The launch script fails when the payload is larger than 2 MB & the fuel valve is "closed".

Steps to reproduce:
1. Run ./launch --stage=1 < payload.bin
2. Wait for the 'ignition' log line.

I tried <script>alert("pwned")</script> in the title field too, and it showed up as text. Good.

@alice can you take a look? Thanks, Bob`

// samples returns every preview, in the order they appear in index.html.
func samples() []sample {
	ev := func(kind mail.EventKind, edit func(*mail.ThreadEvent)) mail.ThreadEvent {
		e := mail.ThreadEvent{
			Kind:       kind,
			BaseURL:    baseURL,
			RepoOwner:  "acme",
			RepoName:   "rocket",
			Number:     42,
			Title:      `Launch fails when payload > 2 MB & valve is "closed"`,
			Actor:      "bob",
			Body:       hostileQuote,
			BaseBranch: "main",
			HeadBranch: "fix/payload-limit",
			HeadSHA:    "3f9c2a1b7d4e5f60718293a4b5c6d7e8f9012345",
		}
		if strings.HasPrefix(string(kind), "pr_") {
			e.Number = 57
			e.Title = `Raise payload limit & handle "closed" valve`
		}
		if edit != nil {
			edit(&e)
		}
		return e
	}
	thread := func(name string, e mail.ThreadEvent) sample {
		return sample{Name: name, Msg: mail.DefaultBrand.ThreadEmail(alice, e)}
	}
	mentioned := func(e *mail.ThreadEvent) { e.Mentioned = true }
	review := func(state string) func(*mail.ThreadEvent) {
		return func(e *mail.ThreadEvent) { e.ReviewState = state }
	}
	long := func(e *mail.ThreadEvent) {
		// Well over the 4000 rune quote limit, so the quote ends in "…".
		e.Body = strings.Repeat("This paragraph repeats to make the comment long. ", 120)
	}

	collab := func(permission string) mail.CollaboratorEvent {
		return mail.CollaboratorEvent{
			BaseURL: baseURL, RepoOwner: "acme", RepoName: "rocket",
			Actor: "bob", Permission: permission,
		}
	}

	return []sample{
		{Name: "invite", Msg: mail.DefaultBrand.InviteEmail(alice, "alice",
			baseURL+"/setup-password?token=sample-setup-token",
			baseURL+"/forgot-password", 72*time.Hour)},
		{Name: "reset_self", Msg: mail.DefaultBrand.ResetEmail(alice, "alice",
			baseURL+"/reset-password?token=sample-reset-token", time.Hour, false)},
		{Name: "reset_by_admin", Msg: mail.DefaultBrand.ResetEmail(alice, "alice",
			baseURL+"/reset-password?token=sample-reset-token", 24*time.Hour, true)},
		{Name: "two_factor", Msg: mail.DefaultBrand.TwoFactorEmail(alice, "alice", "482913", 10*time.Minute)},
		{Name: "security_code", Msg: mail.DefaultBrand.SecurityCodeEmail(alice, "alice", "482913", 10*time.Minute)},

		thread("issue_opened", ev(mail.IssueOpened, nil)),
		thread("issue_commented", ev(mail.IssueCommented, nil)),
		thread("issue_commented_mention", ev(mail.IssueCommented, mentioned)),
		thread("issue_commented_long", ev(mail.IssueCommented, long)),
		thread("issue_closed", ev(mail.IssueClosed, nil)),
		thread("issue_reopened", ev(mail.IssueReopened, nil)),
		thread("issue_mentioned", ev(mail.IssueMentioned, mentioned)),

		thread("pr_opened", ev(mail.PROpened, nil)),
		thread("pr_commented", ev(mail.PRCommented, nil)),
		thread("pr_commented_mention", ev(mail.PRCommented, mentioned)),
		thread("pr_reviewed_approved", ev(mail.PRReviewed, review("approved"))),
		thread("pr_reviewed_changes_requested", ev(mail.PRReviewed, review("changes_requested"))),
		thread("pr_reviewed_commented", ev(mail.PRReviewed, review("commented"))),
		thread("pr_merged", ev(mail.PRMerged, nil)),
		thread("pr_closed", ev(mail.PRClosed, nil)),
		thread("pr_pushed", ev(mail.PRPushed, nil)),
		thread("pr_review_requested", ev(mail.PRReviewRequested, nil)),
		thread("pr_mentioned", ev(mail.PRMentioned, mentioned)),
		thread("issue_assigned", ev(mail.IssueAssigned, nil)),
		thread("pr_assigned", ev(mail.PRAssigned, nil)),

		{Name: "collaborator_write", Msg: mail.DefaultBrand.CollaboratorEmail(alice, collab("write"))},
		{Name: "collaborator_read", Msg: mail.DefaultBrand.CollaboratorEmail(alice, collab("read"))},
	}
}

// textFile is the .txt preview: a few header lines, a blank line, then the
// plain-text body.
func textFile(m mail.Message) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Subject: %s\n", m.Subject)
	fmt.Fprintf(&b, "To: %s <%s>\n", m.ToName, m.To)
	keys := make([]string, 0, len(m.Headers))
	for k := range m.Headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "%s: %s\n", k, m.Headers[k])
	}
	b.WriteString("\n")
	b.WriteString(m.Text)
	return b.String()
}

var indexTmpl = template.Must(template.New("index").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>Gitly email previews</title>
<style>
body { font-family: system-ui, sans-serif; margin: 2rem; color: #1f2328; }
table { border-collapse: collapse; }
th, td { text-align: left; padding: 0.4rem 0.8rem; border-bottom: 1px solid #d0d7de; }
code { font-size: 0.9em; }
</style>
</head>
<body>
<h1>Gitly email previews</h1>
<p>{{len .}} samples. Run <code>make preview-emails</code> again after you change a template.</p>
<table>
<thead><tr><th>Sample</th><th>Subject</th><th>Files</th></tr></thead>
<tbody>
{{range .}}<tr>
<td><code>{{.Name}}</code></td>
<td>{{.Msg.Subject}}</td>
<td><a href="{{.Name}}.html">HTML</a> · <a href="{{.Name}}.txt">Text</a></td>
</tr>
{{end}}</tbody>
</table>
</body>
</html>
`))

// writePreviews renders every sample into dir and writes index.html. It
// returns the sample names in order.
func writePreviews(dir string) ([]string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	list := samples()
	names := make([]string, 0, len(list))
	for _, s := range list {
		if err := os.WriteFile(filepath.Join(dir, s.Name+".html"), []byte(s.Msg.HTML), 0o644); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, s.Name+".txt"), []byte(textFile(s.Msg)), 0o644); err != nil {
			return nil, err
		}
		names = append(names, s.Name)
	}
	var idx strings.Builder
	if err := indexTmpl.Execute(&idx, list); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(idx.String()), 0o644); err != nil {
		return nil, err
	}
	return names, nil
}

func main() {
	out := flag.String("out", "build/emails", "directory to write the previews to")
	flag.Parse()

	names, err := writePreviews(*out)
	if err != nil {
		fmt.Fprintln(os.Stderr, "mail-preview:", err)
		os.Exit(1)
	}
	index := filepath.Join(*out, "index.html")
	if abs, err := filepath.Abs(index); err == nil {
		index = abs
	}
	fmt.Printf("Wrote %d email previews. Open %s\n", len(names), index)
}
