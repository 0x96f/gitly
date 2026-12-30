package mail

import (
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"gitly/internal/mail/templates"
)

// maxQuoteRunes caps how much of an issue body or comment is copied into an email.
const maxQuoteRunes = 4000

// Brand is the instance name and tagline that every email shows. Its
// methods build the emails.
type Brand struct {
	Name        string
	Description string
}

// DefaultBrand is the brand used when the operator sets none.
var DefaultBrand = Brand{
	Name:        "Gitly",
	Description: "Self-hosted git server and code collaboration",
}

// common returns the template fields every email shares.
func (b Brand) common(buttonURL, quote string) templates.Common {
	return templates.Common{
		BrandName:        b.Name,
		BrandDescription: b.Description,
		ButtonURL:        buttonURL,
		Quote:            quote,
	}
}

// Recipient is who an email goes to.
type Recipient struct {
	Email string
	Name  string
}

func newMessage(to Recipient, subject, html, text string) Message {
	return Message{To: to.Email, ToName: to.Name, Subject: subject, Text: text, HTML: html}
}

// InviteEmail tells a new user their username and links to the page where
// they choose a password.
func (b Brand) InviteEmail(to Recipient, username, setupURL, forgotURL string, validFor time.Duration) Message {
	d := templates.InviteData{
		Common:    b.common(setupURL, ""),
		Username:  username,
		ForgotURL: forgotURL,
		ValidFor:  humanDuration(validFor),
	}
	h, t := templates.Invite(d)
	return newMessage(to, "Your "+b.Name+" account is ready", h, t)
}

// ResetEmail links to the page where a user chooses a new password. byAdmin
// says whether an administrator started the reset rather than the forgot
// password form.
func (b Brand) ResetEmail(to Recipient, username, resetURL string, validFor time.Duration, byAdmin bool) Message {
	d := templates.ResetData{
		Common:   b.common(resetURL, ""),
		Username: username,
		ValidFor: humanDuration(validFor),
		ByAdmin:  byAdmin,
	}
	h, t := templates.Reset(d)
	return newMessage(to, "Reset your "+b.Name+" password", h, t)
}

// TwoFactorEmail sends a one-time sign-in code.
func (b Brand) TwoFactorEmail(to Recipient, username, code string, validFor time.Duration) Message {
	d := templates.TwoFactorData{
		Common:   b.common("", ""),
		Username: username,
		Code:     code,
		ValidFor: humanDuration(validFor),
	}
	h, t := templates.TwoFactor(d)
	return newMessage(to, "Your "+b.Name+" sign-in code", h, t)
}

// SecurityCodeEmail sends a one-time code that confirms a change to security
// settings by a user who is already signed in.
func (b Brand) SecurityCodeEmail(to Recipient, username, code string, validFor time.Duration) Message {
	d := templates.TwoFactorData{
		Common:         b.common("", ""),
		Username:       username,
		Code:           code,
		ValidFor:       humanDuration(validFor),
		SecurityChange: true,
	}
	h, t := templates.TwoFactor(d)
	return newMessage(to, "Your "+b.Name+" security code", h, t)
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

	// IssueAssigned and PRAssigned are sent to a user who was assigned.
	IssueAssigned EventKind = "issue_assigned"
	PRAssigned    EventKind = "pr_assigned"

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
func (b Brand) ThreadEmail(to Recipient, ev ThreadEvent) Message {
	repo := ev.RepoOwner + "/" + ev.RepoName
	subject := fmt.Sprintf("[%s] %s (#%d)", repo, ev.Title, ev.Number)

	// Only some events quote the body. A mention always quotes it.
	quote := ""
	switch ev.Kind {
	case IssueOpened, IssueCommented, PRCommented, PROpened, PRReviewed:
		quote = ev.Body
	}
	if ev.Mentioned {
		quote = ev.Body
	}

	d := templates.ThreadData{
		Common:      b.common(ev.URL(), truncate(strings.TrimSpace(quote), maxQuoteRunes)),
		Kind:        string(ev.Kind),
		Repo:        repo,
		Number:      ev.Number,
		Title:       ev.Title,
		Actor:       ev.Actor,
		BaseBranch:  ev.BaseBranch,
		HeadBranch:  ev.HeadBranch,
		ShortSHA:    shortSHA(ev.HeadSHA),
		ReviewState: ev.ReviewState,
		IsPull:      ev.IsPull(),
		Mentioned:   ev.Mentioned,
	}
	h, t := templates.Thread(d)
	msg := newMessage(to, subject, h, t)
	threadID := threadMessageID(ev)
	msg.Headers = map[string]string{
		"In-Reply-To": threadID,
		"References":  threadID,
	}
	return msg
}

// CollaboratorEvent describes a user being added as a repository collaborator.
type CollaboratorEvent struct {
	BaseURL    string
	RepoOwner  string
	RepoName   string
	Actor      string
	Permission string
}

// URL returns the web page for the repository.
func (e CollaboratorEvent) URL() string {
	return fmt.Sprintf("%s/%s/%s", strings.TrimRight(e.BaseURL, "/"),
		url.PathEscape(e.RepoOwner), url.PathEscape(e.RepoName))
}

// CollaboratorEmail tells a user they were added as a collaborator.
func (b Brand) CollaboratorEmail(to Recipient, ev CollaboratorEvent) Message {
	repo := ev.RepoOwner + "/" + ev.RepoName
	d := templates.CollaboratorData{
		Common:     b.common(ev.URL(), ""),
		Repo:       repo,
		Actor:      ev.Actor,
		Permission: ev.Permission,
	}
	h, t := templates.Collaborator(d)
	subject := fmt.Sprintf("[%s] %s added you as a collaborator", repo, ev.Actor)
	return newMessage(to, subject, h, t)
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
