package templates

import (
	"regexp"
	"strings"
	"testing"
)

// TestHTMLBrandAndNoRemoteResources checks that every email carries the logo
// and loads nothing remote. Only the button and forgot URLs may appear.
func TestHTMLBrandAndNoRemoteResources(t *testing.T) {
	const btn = "https://gitly.test/btn"
	const forgot = "https://gitly.test/forgot"
	common := Common{BrandName: "Gitly", BrandDescription: "Tagline", ButtonURL: btn, Quote: "hello"}
	pages := map[string]string{}
	pages["invite"], _ = Invite(InviteData{Common: common, Username: "u", ForgotURL: forgot, ValidFor: "7 days"})
	pages["reset"], _ = Reset(ResetData{Common: common, Username: "u", ValidFor: "1 hour"})
	pages["two_factor"], _ = TwoFactor(TwoFactorData{Common: common, Username: "u", Code: "123456", ValidFor: "10 minutes"})
	pages["security_code"], _ = TwoFactor(TwoFactorData{Common: common, Username: "u", Code: "123456", ValidFor: "10 minutes", SecurityChange: true})
	pages["thread"], _ = Thread(ThreadData{Common: common, Kind: "issue_opened", Repo: "a/b", Number: 3, Title: "T", Actor: "x"})

	pages["collaborator"], _ = Collaborator(CollaboratorData{Common: common, Repo: "a/b", Actor: "x", Permission: "read"})

	urlRe := regexp.MustCompile(`https?://[^\s"'<>]+`)
	for name, html := range pages {
		if !strings.Contains(html, `aria-label="Gitly logo"`) {
			t.Errorf("%s: missing logo", name)
		}
		for _, c := range []string{"#ff7272", "#ffca58", "#bcdf59", "#49cae4"} {
			if !strings.Contains(html, c) {
				t.Errorf("%s: missing accent color %s", name, c)
			}
		}
		for _, bad := range []string{"<img", "<svg"} {
			if strings.Contains(html, bad) {
				t.Errorf("%s: contains %s", name, bad)
			}
		}
		for _, u := range urlRe.FindAllString(html, -1) {
			u = strings.TrimRight(u, ".,)")
			if u != btn && u != forgot {
				t.Errorf("%s: unexpected URL %s", name, u)
			}
		}
	}
}

// TestBrandNameIsEscapedInHTML checks that a hostile instance name cannot
// inject markup into the HTML part.
func TestBrandNameIsEscapedInHTML(t *testing.T) {
	c := Common{BrandName: `<script>alert(1)</script>`, BrandDescription: `<b>x</b>`}
	html, text := Invite(InviteData{Common: c, Username: "u", ValidFor: "1 day"})
	for _, bad := range []string{"<script>", "<b>x</b>"} {
		if strings.Contains(html, bad) {
			t.Errorf("HTML contains unescaped %q", bad)
		}
	}
	if !strings.Contains(html, "&lt;script&gt;") {
		t.Error("brand name not escaped in HTML")
	}
	if !strings.Contains(text, "Welcome to <script>alert(1)</script>") {
		t.Errorf("text should keep the name literal:\n%s", text)
	}
}
