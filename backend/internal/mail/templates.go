package mail

import (
	"bytes"
	"fmt"
	htmltemplate "html/template"
	"net/url"
	"strings"
	texttemplate "text/template"
	"time"
	"unicode/utf8"
)

// maxQuoteRunes caps how much of an issue body or comment is copied into an email.
const maxQuoteRunes = 4000

// Recipient is who an email goes to.
type Recipient struct {
	Email string
	Name  string
}

// content is the shared shape of every email: a heading, a few short
// paragraphs, an optional quoted body, and an optional button.
type content struct {
	Heading     string
	Paragraphs  []string
	Quote       string
	ButtonURL   string
	ButtonLabel string
	Footer      string
}

var htmlLayout = htmltemplate.Must(htmltemplate.New("email").Parse(`<!DOCTYPE html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"></head>
<body style="margin:0;padding:24px;background:#f6f8fa;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Helvetica,Arial,sans-serif;color:#1f2328;">
<div style="max-width:600px;margin:0 auto;background:#ffffff;border:1px solid #d1d9e0;border-radius:6px;padding:24px;">
<h1 style="font-size:18px;margin:0 0 16px;">{{.Heading}}</h1>
{{range .Paragraphs}}<p style="font-size:14px;line-height:1.5;margin:0 0 12px;">{{.}}</p>
{{end}}{{if .Quote}}<div style="font-size:14px;line-height:1.5;margin:0 0 16px;padding:12px;border-left:3px solid #d1d9e0;background:#f6f8fa;white-space:pre-wrap;word-break:break-word;">{{.Quote}}</div>
{{end}}{{if .ButtonURL}}<p style="margin:16px 0;"><a href="{{.ButtonURL}}" style="display:inline-block;padding:8px 16px;background:#1f883d;color:#ffffff;text-decoration:none;border-radius:6px;font-size:14px;">{{.ButtonLabel}}</a></p>
<p style="font-size:12px;color:#59636e;margin:0 0 12px;word-break:break-all;">{{.ButtonURL}}</p>
{{end}}{{if .Footer}}<p style="font-size:12px;color:#59636e;margin:16px 0 0;">{{.Footer}}</p>
{{end}}</div>
</body></html>
`))

var textLayout = texttemplate.Must(texttemplate.New("email").Parse(`{{.Heading}}
{{range .Paragraphs}}
{{.}}
{{end}}{{if .Quote}}
{{.Quote}}
{{end}}{{if .ButtonURL}}
{{.ButtonLabel}}: {{.ButtonURL}}
{{end}}{{if .Footer}}
--
{{.Footer}}
{{end}}`))

func render(to Recipient, subject string, c content) Message {
	var h, t bytes.Buffer
	// The templates are fixed and the data is plain strings, so Execute cannot fail.
	_ = htmlLayout.Execute(&h, c)
	_ = textLayout.Execute(&t, c)
	return Message{
		To:      to.Email,
		ToName:  to.Name,
		Subject: subject,
		Text:    t.String(),
		HTML:    h.String(),
	}
}

// InviteEmail tells a new user their username and links to the page where
// they choose a password.
func InviteEmail(to Recipient, username, setupURL, forgotURL string, validFor time.Duration) Message {
	return render(to, "Your Gitly account is ready", content{
		Heading: "Welcome to Gitly",
		Paragraphs: []string{
			fmt.Sprintf("An administrator created a Gitly account for you. Your username is %s.", username),
			fmt.Sprintf("Open the link below to choose your password. The link works once and expires in %s. If you open it and leave without saving, it stops working.", humanDuration(validFor)),
			fmt.Sprintf("If the link no longer works, ask your administrator for a new one, or reset your password at %s.", forgotURL),
		},
		ButtonURL:   setupURL,
		ButtonLabel: "Set your password",
		Footer:      "If you did not expect this email, you can ignore it.",
	})
}

// ResetEmail links to the page where a user chooses a new password. byAdmin
// says whether an administrator started the reset rather than the forgot
// password form.
func ResetEmail(to Recipient, username, resetURL string, validFor time.Duration, byAdmin bool) Message {
	who := "Someone asked to reset"
	if byAdmin {
		who = "An administrator reset"
	}
	return render(to, "Reset your Gitly password", content{
		Heading: "Reset your password",
		Paragraphs: []string{
			fmt.Sprintf("%s the password for the Gitly account %s.", who, username),
			fmt.Sprintf("Open the link below to choose a new password. The link works once and expires in %s. If you open it and leave without saving, it stops working.", humanDuration(validFor)),
		},
		ButtonURL:   resetURL,
		ButtonLabel: "Choose a new password",
		Footer:      "If you did not ask for this, ignore this email. Your password stays the same.",
	})
}

// TwoFactorEmail sends a one-time sign-in code.
func TwoFactorEmail(to Recipient, username, code string, validFor time.Duration) Message {
	return render(to, "Your Gitly sign-in code", content{
		Heading: "Your sign-in code",
		Paragraphs: []string{
			fmt.Sprintf("Use this code to finish signing in to the Gitly account %s:", username),
			code,
			fmt.Sprintf("The code expires in %s.", humanDuration(validFor)),
		},
		Footer: "If you did not try to sign in, change your password.",
	})
}

// EventKind names an issue or pull request event that triggers email.
type EventKind string

const (
	IssueOpened    EventKind = "issue_opened"
	IssueCommented EventKind = "issue_commented"
	IssueClosed    EventKind = "issue_closed"
	IssueReopened  EventKind = "issue_reopened"
	PROpened       EventKind = "pr_opened"
	PRCommented    EventKind = "pr_commented"
	PRReviewed     EventKind = "pr_reviewed"
	PRMerged       EventKind = "pr_merged"
	PRClosed       EventKind = "pr_closed"
	PRPushed       EventKind = "pr_pushed"

	PRReviewRequested EventKind = "pr_review_requested"

	// IssueMentioned and PRMentioned are sent when an edit adds a mention.
	IssueMentioned EventKind = "issue_mentioned"
	PRMentioned    EventKind = "pr_mentioned"
)

// ThreadEvent describes one issue or pull request event.
type ThreadEvent struct {
	Kind        EventKind
	BaseURL     string
	RepoOwner   string
	RepoName    string
	Number      int
	Title       string
	Actor       string
	Body        string
	BaseBranch  string
	HeadBranch  string
	HeadSHA     string
	ReviewState string
	// Mentioned marks the email to a user who was @mentioned in Body. It
	// replaces the event line and footer with mention wording.
	Mentioned bool
}

// IsPull reports whether the event belongs to a pull request.
func (e ThreadEvent) IsPull() bool { return strings.HasPrefix(string(e.Kind), "pr_") }

// URL returns the web page for the issue or pull request.
func (e ThreadEvent) URL() string {
	section := "issues"
	if e.IsPull() {
		section = "pulls"
	}
	return fmt.Sprintf("%s/%s/%s/%s/%d", strings.TrimRight(e.BaseURL, "/"),
		url.PathEscape(e.RepoOwner), url.PathEscape(e.RepoName), section, e.Number)
}

// ThreadEmail renders the notification for ev.
func ThreadEmail(to Recipient, ev ThreadEvent) Message {
	repo := ev.RepoOwner + "/" + ev.RepoName
	subject := fmt.Sprintf("[%s] %s (#%d)", repo, ev.Title, ev.Number)

	var line string
	quote := ""
	switch ev.Kind {
	case IssueOpened:
		line, quote = fmt.Sprintf("%s opened issue #%d.", ev.Actor, ev.Number), ev.Body
	case IssueCommented, PRCommented:
		line, quote = fmt.Sprintf("%s commented on #%d.", ev.Actor, ev.Number), ev.Body
	case IssueClosed:
		line = fmt.Sprintf("%s closed issue #%d.", ev.Actor, ev.Number)
	case IssueReopened:
		line = fmt.Sprintf("%s reopened issue #%d.", ev.Actor, ev.Number)
	case PROpened:
		line = fmt.Sprintf("%s opened pull request #%d to merge %s into %s.", ev.Actor, ev.Number, ev.HeadBranch, ev.BaseBranch)
		quote = ev.Body
	case PRReviewed:
		switch ev.ReviewState {
		case "approved":
			line = fmt.Sprintf("%s approved pull request #%d.", ev.Actor, ev.Number)
		case "changes_requested":
			line = fmt.Sprintf("%s requested changes on pull request #%d.", ev.Actor, ev.Number)
		default:
			line = fmt.Sprintf("%s reviewed pull request #%d.", ev.Actor, ev.Number)
		}
		quote = ev.Body
	case PRMerged:
		line = fmt.Sprintf("%s merged pull request #%d into %s.", ev.Actor, ev.Number, ev.BaseBranch)
	case PRClosed:
		line = fmt.Sprintf("%s closed pull request #%d.", ev.Actor, ev.Number)
	case PRPushed:
		line = fmt.Sprintf("%s pushed to %s. The pull request head is now %s.", ev.Actor, ev.HeadBranch, shortSHA(ev.HeadSHA))
	case PRReviewRequested:
		line = fmt.Sprintf("%s requested your review on pull request #%d.", ev.Actor, ev.Number)
	default:
		line = fmt.Sprintf("%s updated #%d.", ev.Actor, ev.Number)
	}

	footer := fmt.Sprintf("You are receiving this because you watch %s or take part in this thread.", repo)
	if ev.Kind == PRReviewRequested {
		footer = "You are receiving this because your review was requested."
	}
	if ev.Mentioned {
		thread := "issue"
		if ev.IsPull() {
			thread = "pull request"
		}
		line = fmt.Sprintf("%s mentioned you in %s #%d.", ev.Actor, thread, ev.Number)
		quote = ev.Body
		footer = "You are receiving this because you were mentioned."
	}
	label := "View issue"
	if ev.IsPull() {
		label = "View pull request"
	}
	msg := render(to, subject, content{
		Heading:     fmt.Sprintf("%s #%d: %s", repo, ev.Number, ev.Title),
		Paragraphs:  []string{line},
		Quote:       truncate(strings.TrimSpace(quote), maxQuoteRunes),
		ButtonURL:   ev.URL(),
		ButtonLabel: label,
		Footer:      footer,
	})
	threadID := threadMessageID(ev)
	msg.Headers = map[string]string{
		"In-Reply-To": threadID,
		"References":  threadID,
	}
	return msg
}

// threadMessageID is a stable ID for an issue or PR, so mail clients group
// its notifications into one conversation.
func threadMessageID(ev ThreadEvent) string {
	host := "gitly.local"
	if u, err := url.Parse(ev.BaseURL); err == nil && u.Hostname() != "" {
		host = u.Hostname()
	}
	kind := "issue"
	if ev.IsPull() {
		kind = "pull"
	}
	return fmt.Sprintf("<%s/%s/%s/%d@%s>", ev.RepoOwner, ev.RepoName, kind, ev.Number, host)
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func truncate(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max]) + "…"
}

func humanDuration(d time.Duration) string {
	switch {
	case d >= 48*time.Hour && d%(24*time.Hour) == 0:
		return fmt.Sprintf("%d days", int(d/(24*time.Hour)))
	case d >= 2*time.Hour && d%time.Hour == 0:
		return fmt.Sprintf("%d hours", int(d/time.Hour))
	case d == time.Hour:
		return "1 hour"
	case d >= time.Minute:
		return fmt.Sprintf("%d minutes", int(d/time.Minute))
	default:
		return d.String()
	}
}
