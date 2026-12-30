// Package templates holds the wording and markup of Gitly's emails. HTML
// parts are templ components (*.templ, with committed *_templ.go files).
// Plain-text parts are embedded *.txt.tmpl files. Run
// `make generate-backend` after editing a .templ file.
package templates

import (
	"bytes"
	"context"
	"embed"
	texttemplate "text/template"

	"github.com/a-h/templ"
)

// Common holds the fields every email shares.
type Common struct {
	// BrandName and BrandDescription are the instance name and tagline.
	// They appear in the header, body text, and footer.
	BrandName        string
	BrandDescription string
	// Quote is copied user text shown under the main line. It may be empty.
	Quote string
	// ButtonURL is the link behind the button. Empty means no button.
	ButtonURL string
}

// InviteData is the data for the invite email.
type InviteData struct {
	Common
	Username  string
	ForgotURL string
	ValidFor  string
}

// ResetData is the data for the password reset email.
type ResetData struct {
	Common
	Username string
	ValidFor string
	ByAdmin  bool
}

// TwoFactorData is the data for the sign-in code email. SecurityChange
// switches the wording to a code that confirms a change to security settings.
type TwoFactorData struct {
	Common
	Username string
	Code     string
	ValidFor string

	SecurityChange bool
}

// ThreadData is the data for an issue or pull request notification. Kind is
// the event kind string, such as "pr_merged".
type ThreadData struct {
	Common
	Kind        string
	Repo        string
	Number      int
	Title       string
	Actor       string
	BaseBranch  string
	HeadBranch  string
	ShortSHA    string
	ReviewState string
	IsPull      bool
	Mentioned   bool
}

// CollaboratorData is the data for the added-as-collaborator email.
type CollaboratorData struct {
	Common
	Repo       string
	Actor      string
	Permission string
}

//go:embed *.txt.tmpl
var textFS embed.FS

// parseText builds the plain-text template for one email: the shared layout
// plus that email's own file.
func parseText(name string) *texttemplate.Template {
	return texttemplate.Must(texttemplate.ParseFS(textFS, "layout.txt.tmpl", name+".txt.tmpl"))
}

var (
	inviteText    = parseText("invite")
	resetText     = parseText("reset")
	twoFactorText = parseText("two_factor")
	threadText    = parseText("thread")

	collaboratorText = parseText("collaborator")
)

// Invite renders the invite email as HTML and text.
func Invite(d InviteData) (html, text string) { return render(inviteHTML(d), inviteText, d) }

// Reset renders the password reset email as HTML and text.
func Reset(d ResetData) (html, text string) { return render(resetHTML(d), resetText, d) }

// TwoFactor renders the sign-in or security code email as HTML and text.
func TwoFactor(d TwoFactorData) (html, text string) {
	return render(twoFactorHTML(d), twoFactorText, d)
}

// Thread renders an issue or pull request notification as HTML and text.
func Thread(d ThreadData) (html, text string) { return render(threadHTML(d), threadText, d) }

// Collaborator renders the added-as-collaborator email as HTML and text.
func Collaborator(d CollaboratorData) (html, text string) {
	return render(collaboratorHTML(d), collaboratorText, d)
}

// render runs the HTML component and the text template.
//
// Ignoring the errors is safe. Both outputs write to a bytes.Buffer, which
// never fails. The components and templates only read plain fields, so they
// cannot fail either. The tests render every template to catch mistakes.
func render(page templ.Component, tmpl *texttemplate.Template, data any) (html, text string) {
	var h, t bytes.Buffer
	_ = page.Render(context.Background(), &h)
	_ = tmpl.ExecuteTemplate(&t, "layout", data)
	return h.String(), t.String()
}
