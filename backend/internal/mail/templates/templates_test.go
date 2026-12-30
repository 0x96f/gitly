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
	common := Common{BrandName: "Gitly", ButtonURL: btn, Quote: "hello"}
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
		if !strings.Contains(html, `>Sent by Gitly</td>`) {
			t.Errorf("%s: unexpected footer", name)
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
	c := Common{BrandName: `<script>alert(1)</script>`}
	html, text := Invite(InviteData{Common: c, Username: "u", ValidFor: "1 day"})
	if strings.Contains(html, "<script>") {
		t.Error("HTML contains unescaped <script>")
	}
	if !strings.Contains(html, ">Sent by &lt;script&gt;alert(1)&lt;/script&gt;</td>") {
		t.Errorf("HTML footer does not contain escaped brand name:\n%s", html)
	}
	if !strings.Contains(text, "Welcome to <script>alert(1)</script>") {
		t.Errorf("text should keep the name literal:\n%s", text)
	}
	if !strings.HasSuffix(text, "\nSent by <script>alert(1)</script>\n") {
		t.Errorf("text footer unexpected:\n%s", text)
	}
}
