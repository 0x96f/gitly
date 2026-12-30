package mail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	netmail "net/mail"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type recordingSender struct {
	mu   sync.Mutex
	msgs []Message
	gate chan struct{}
}

func (r *recordingSender) Send(ctx context.Context, msg Message) error {
	if r.gate != nil {
		select {
		case <-r.gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.msgs = append(r.msgs, msg)
	return nil
}

func (r *recordingSender) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.msgs)
}

func newCloudflare(t *testing.T, handler http.HandlerFunc) *CloudflareSender {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	s, err := NewCloudflareSender(CloudflareConfig{
		AccountID: "acct123",
		APIToken:  "cf-token",
		From:      "gitly@example.com",
		FromName:  "Gitly",
		APIBase:   srv.URL,
	})
	if err != nil {
		t.Fatalf("NewCloudflareSender: %v", err)
	}
	return s
}

func TestCloudflareSenderRequestShape(t *testing.T) {
	var got map[string]any
	s := newCloudflare(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/accounts/acct123/email/sending/send" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer cf-token" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("Content-Type = %q", r.Header.Get("Content-Type"))
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, `{"success":true,"errors":[],"messages":[],"result":{"message_id":"<x@y>","delivered":["bob@example.com"]}}`)
	})

	err := s.Send(context.Background(), Message{
		To: "bob@example.com", ToName: "Bob", Subject: "Hi", Text: "plain", HTML: "<p>html</p>",
		Headers: map[string]string{"References": "<t@x>"},
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	from, _ := got["from"].(map[string]any)
	if from["address"] != "gitly@example.com" || from["name"] != "Gitly" {
		t.Fatalf("from = %v", got["from"])
	}
	to, _ := got["to"].([]any)
	if len(to) != 1 || to[0].(map[string]any)["address"] != "bob@example.com" {
		t.Fatalf("to = %v", got["to"])
	}
	if got["subject"] != "Hi" || got["text"] != "plain" || got["html"] != "<p>html</p>" {
		t.Fatalf("body = %v", got)
	}
	if h, _ := got["headers"].(map[string]any); h["References"] != "<t@x>" {
		t.Fatalf("headers = %v", got["headers"])
	}
}

func TestCloudflareSenderErrors(t *testing.T) {
	t.Run("client error is not retryable", func(t *testing.T) {
		s := newCloudflare(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"success":false,"errors":[{"code":10001,"message":"email.sending.error.invalid_request_schema"}],"messages":[],"result":null}`)
		})
		err := s.Send(context.Background(), Message{To: "a@example.com", Subject: "s", Text: "t"})
		var retry *RetryableError
		if err == nil || errors.As(err, &retry) {
			t.Fatalf("want non-retryable error, got %v", err)
		}
		if !strings.Contains(err.Error(), "10001") {
			t.Fatalf("error lacks code: %v", err)
		}
	})

	t.Run("200 without success is an error", func(t *testing.T) {
		s := newCloudflare(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `not json`)
		})
		if err := s.Send(context.Background(), Message{To: "a@example.com", Subject: "s", Text: "t"}); err == nil {
			t.Fatal("want error for unparseable 200 reply")
		}
	})

	t.Run("429 is retried once by the mailer", func(t *testing.T) {
		var calls atomic.Int32
		s := newCloudflare(t, func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"success":false,"errors":[{"code":10004,"message":"email.sending.error.throttled"}]}`)
				return
			}
			_, _ = io.WriteString(w, `{"success":true}`)
		})
		m := New(s, Options{RetryDelay: time.Millisecond})
		defer m.Close(context.Background())
		if err := m.SendNow(context.Background(), Message{To: "a@example.com", Subject: "s", Text: "t"}); err != nil {
			t.Fatalf("SendNow after retry: %v", err)
		}
		if calls.Load() != 2 {
			t.Fatalf("calls = %d, want 2", calls.Load())
		}
	})

	t.Run("huge hostile reply is capped", func(t *testing.T) {
		s := newCloudflare(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"success":false,"errors":[{"code":1,"message":"`+strings.Repeat("A\r\n", 1<<20)+`"}]}`)
		})
		err := s.Send(context.Background(), Message{To: "a@example.com", Subject: "s", Text: "t"})
		var retry *RetryableError
		if !errors.As(err, &retry) {
			t.Fatalf("want retryable error for 502, got %v", err)
		}
		if len(err.Error()) > 1000 || strings.ContainsAny(err.Error(), "\r\n") {
			t.Fatalf("error message not capped or has line breaks: %d bytes", len(err.Error()))
		}
	})
}

func TestNewCloudflareSenderRejectsBadConfig(t *testing.T) {
	if _, err := NewCloudflareSender(CloudflareConfig{AccountID: "a", APIToken: "t", From: "Gitly <x@example.com>"}); err == nil {
		t.Fatal("want error for from with display name")
	}
	if _, err := NewCloudflareSender(CloudflareConfig{From: "x@example.com"}); err == nil {
		t.Fatal("want error for missing account and token")
	}
}

func TestSanitizeRejectsHeaderInjection(t *testing.T) {
	rec := &recordingSender{}
	m := New(rec, Options{})
	defer m.Close(context.Background())

	bad := []string{
		"victim@example.com\r\nBcc: attacker@example.com",
		"victim@example.com\nBcc: attacker@example.com",
		"Victim <victim@example.com>",
		"victim@example.com, attacker@example.com",
		"",
		"not-an-address",
		"vïctim@example.com",
	}
	for _, addr := range bad {
		if err := m.SendNow(context.Background(), Message{To: addr, Subject: "s", Text: "t"}); !errors.Is(err, ErrInvalidAddress) {
			t.Errorf("To %q: want ErrInvalidAddress, got %v", addr, err)
		}
	}

	err := m.SendNow(context.Background(), Message{
		To:      "victim@example.com",
		ToName:  "Eve\r\nBcc: attacker@example.com",
		Subject: "Hello\r\nBcc: attacker@example.com\u2028X-Evil: 1",
		Text:    "t",
		Headers: map[string]string{"References": "<a@b>\r\nBcc: attacker@example.com", "Bad: Key": "v"},
	})
	if err != nil {
		t.Fatalf("SendNow: %v", err)
	}
	got := rec.msgs[0]
	for _, v := range []string{got.Subject, got.ToName, got.Headers["References"]} {
		if strings.ContainsAny(v, "\r\n\u2028") {
			t.Fatalf("line break survived: %q", v)
		}
	}
	if _, ok := got.Headers["Bad: Key"]; ok {
		t.Fatal("header name with colon was kept")
	}
}

func TestMailerQueue(t *testing.T) {
	t.Run("delivers queued messages and drops after close", func(t *testing.T) {
		rec := &recordingSender{}
		m := New(rec, Options{})
		for i := 0; i < 5; i++ {
			m.Enqueue(Message{To: "a@example.com", Subject: "s", Text: "t"})
		}
		m.Wait()
		if rec.count() != 5 {
			t.Fatalf("delivered %d, want 5", rec.count())
		}
		if err := m.Close(context.Background()); err != nil {
			t.Fatalf("Close: %v", err)
		}
		m.Enqueue(Message{To: "a@example.com", Subject: "s", Text: "t"})
		if rec.count() != 5 {
			t.Fatal("message sent after Close")
		}
	})

	t.Run("full queue drops instead of blocking", func(t *testing.T) {
		rec := &recordingSender{gate: make(chan struct{})}
		m := New(rec, Options{QueueSize: 1})
		done := make(chan struct{})
		go func() {
			for i := 0; i < 10; i++ {
				m.Enqueue(Message{To: "a@example.com", Subject: "s", Text: "t"})
			}
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("Enqueue blocked on a full queue")
		}
		close(rec.gate)
		m.Wait()
		if n := rec.count(); n == 0 || n > 2 {
			t.Fatalf("delivered %d, want 1 or 2", n)
		}
		_ = m.Close(context.Background())
	})

	t.Run("disabled mailer", func(t *testing.T) {
		m := Disabled()
		if m.Enabled() {
			t.Fatal("Disabled() reports enabled")
		}
		m.Enqueue(Message{To: "a@example.com"})
		if err := m.SendNow(context.Background(), Message{To: "a@example.com"}); !errors.Is(err, ErrDisabled) {
			t.Fatalf("want ErrDisabled, got %v", err)
		}
		if err := m.Close(context.Background()); err != nil {
			t.Fatalf("Close: %v", err)
		}
	})
}

func TestThreadEmailEscapesUserContent(t *testing.T) {
	msg := DefaultBrand.ThreadEmail(Recipient{Email: "a@example.com"}, ThreadEvent{
		Kind:      IssueCommented,
		BaseURL:   "https://git.example.com",
		RepoOwner: "alice",
		RepoName:  "proj",
		Number:    7,
		Title:     `<script>alert("t")</script>`,
		Actor:     `<img src=x onerror=alert(1)>`,
		Body:      `<a href="javascript:alert(1)">click</a>`,
	})
	for _, bad := range []string{"<script>", "<img", `<a href="javascript`} {
		if strings.Contains(msg.HTML, bad) {
			t.Fatalf("HTML contains unescaped %q", bad)
		}
	}
	if !strings.Contains(msg.HTML, "&lt;script&gt;") {
		t.Fatal("title not escaped in HTML")
	}
	if msg.Subject != `[alice/proj] <script>alert("t")</script> (#7)` {
		t.Fatalf("subject = %q", msg.Subject)
	}
	if !strings.Contains(msg.Text, "https://git.example.com/alice/proj/issues/7") {
		t.Fatalf("text lacks link:\n%s", msg.Text)
	}
	if msg.Headers["References"] != "<alice/proj/issue/7@git.example.com>" {
		t.Fatalf("References = %q", msg.Headers["References"])
	}
}

func TestThreadEmailLinksAndTruncation(t *testing.T) {
	msg := DefaultBrand.ThreadEmail(Recipient{Email: "a@example.com"}, ThreadEvent{
		Kind: PRPushed, BaseURL: "http://localhost:3000", RepoOwner: "o", RepoName: "r",
		Number: 3, Title: "T", Actor: "bob", HeadBranch: "feat", HeadSHA: "0123456789abcdef",
	})
	if !strings.Contains(msg.Text, "/o/r/pulls/3") || !strings.Contains(msg.Text, "bob pushed to feat") || !strings.Contains(msg.Text, "0123456") {
		t.Fatalf("unexpected push text:\n%s", msg.Text)
	}
	long := DefaultBrand.ThreadEmail(Recipient{Email: "a@example.com"}, ThreadEvent{
		Kind: IssueOpened, BaseURL: "http://x", RepoOwner: "o", RepoName: "r", Number: 1, Title: "T", Actor: "a",
		Body: strings.Repeat("x", maxQuoteRunes+100),
	})
	if strings.Count(long.Text, "x") > maxQuoteRunes+10 {
		t.Fatal("body not truncated")
	}
}

func TestAuthEmails(t *testing.T) {
	inv := DefaultBrand.InviteEmail(Recipient{Email: "n@example.com"}, "newbie", "http://x/setup/gli_abc", "http://x/forgot-password", 7*24*time.Hour)
	for _, want := range []string{"newbie", "http://x/setup/gli_abc", "http://x/forgot-password", "7 days"} {
		if !strings.Contains(inv.Text, want) || !strings.Contains(inv.HTML, want) {
			t.Fatalf("invite email lacks %q:\n%s", want, inv.Text)
		}
	}
	reset := DefaultBrand.ResetEmail(Recipient{Email: "n@example.com"}, "newbie", "http://x/setup/glr_abc", time.Hour, false)
	if !strings.Contains(reset.Text, "http://x/setup/glr_abc") || !strings.Contains(reset.Text, "1 hour") || !strings.Contains(reset.Text, "Someone asked") {
		t.Fatalf("reset email:\n%s", reset.Text)
	}
	adminReset := DefaultBrand.ResetEmail(Recipient{Email: "n@example.com"}, "newbie", "http://x/setup/glr_abc", 7*24*time.Hour, true)
	if !strings.Contains(adminReset.Text, "An administrator reset") {
		t.Fatalf("admin reset email:\n%s", adminReset.Text)
	}
	code := DefaultBrand.TwoFactorEmail(Recipient{Email: "n@example.com"}, "newbie", "123456", 10*time.Minute)
	if !strings.Contains(code.Text, "123456") || !strings.Contains(code.Text, "10 minutes") {
		t.Fatalf("2fa email:\n%s", code.Text)
	}
	// A security code must not read like a sign-in, and must say what to do
	// if someone else asked for it.
	sec := DefaultBrand.SecurityCodeEmail(Recipient{Email: "n@example.com"}, "newbie", "123456", 10*time.Minute)
	for part, s := range map[string]string{"text": sec.Text, "html": sec.HTML} {
		for _, want := range []string{"123456", "newbie", "confirm a change to security settings", "If this was not you, change your password"} {
			if !strings.Contains(s, want) {
				t.Errorf("security code %s lacks %q:\n%s", part, want, s)
			}
		}
		if strings.Contains(s, "sign in") || strings.Contains(s, "signing in") {
			t.Errorf("security code %s talks about signing in:\n%s", part, s)
		}
	}
	if sec.Subject != "Your Gitly security code" || strings.Contains(code.Text, "security settings") {
		t.Errorf("subject = %q, sign-in text:\n%s", sec.Subject, code.Text)
	}
}

// hostile values must be escaped in HTML and left literal in text.
var hostilePayloads = []string{
	`<script>alert(1)</script>`,
	`"onmouseover="x`,
	`javascript:alert(1)`,
}

// assertEscaped checks one payload in one message. Where the payload has no
// HTML special characters (javascript:), only the literal text check applies.
func assertEscaped(t *testing.T, msg Message, payload string) {
	t.Helper()
	escaped := html.EscapeString(payload)
	if escaped == payload {
		if !strings.Contains(msg.Text, payload) {
			t.Errorf("text lacks literal %q", payload)
		}
		return
	}
	if strings.Contains(msg.HTML, payload) {
		t.Errorf("HTML contains raw %q", payload)
	}
	if !strings.Contains(msg.HTML, escaped) {
		t.Errorf("HTML lacks escaped %q", escaped)
	}
	if !strings.Contains(msg.Text, payload) {
		t.Errorf("text lacks literal %q:\n%s", payload, msg.Text)
	}
	if strings.Contains(msg.Text, "&lt;") || strings.Contains(msg.Text, "&amp;") || strings.Contains(msg.Text, "&#") || strings.Contains(msg.Text, "&quot;") {
		t.Errorf("text has HTML entities:\n%s", msg.Text)
	}
}

func TestThreadEmailHostileInput(t *testing.T) {
	for _, p := range hostilePayloads {
		for _, field := range []string{"Title", "Body", "Actor", "HeadBranch", "BaseBranch"} {
			t.Run(field+"/"+p, func(t *testing.T) {
				ev := ThreadEvent{
					Kind: PROpened, BaseURL: "https://git.example.com", RepoOwner: "o", RepoName: "r",
					Number: 1, Title: "T", Actor: "a", Body: "b", HeadBranch: "h", BaseBranch: "m",
				}
				switch field {
				case "Title":
					ev.Title = p
				case "Body":
					ev.Body = p
				case "Actor":
					ev.Actor = p
				case "HeadBranch":
					ev.HeadBranch = p
				case "BaseBranch":
					ev.BaseBranch = p
				}
				assertEscaped(t, DefaultBrand.ThreadEmail(Recipient{Email: "a@example.com"}, ev), p)
			})
		}
	}
}

func TestAuthEmailsHostileUsername(t *testing.T) {
	r := Recipient{Email: "a@example.com"}
	for _, p := range hostilePayloads {
		t.Run(p, func(t *testing.T) {
			assertEscaped(t, DefaultBrand.InviteEmail(r, p, "http://x/s", "http://x/f", time.Hour), p)
			assertEscaped(t, DefaultBrand.ResetEmail(r, p, "http://x/r", time.Hour, false), p)
			assertEscaped(t, DefaultBrand.TwoFactorEmail(r, p, "123456", time.Hour), p)
			assertEscaped(t, DefaultBrand.SecurityCodeEmail(r, p, "123456", time.Hour), p)
		})
	}
}

func TestThreadEmailEveryEventLine(t *testing.T) {
	base := ThreadEvent{
		BaseURL: "https://git.example.com", RepoOwner: "o", RepoName: "r", Number: 5, Title: "T",
		Actor: "bob", Body: "the body", HeadBranch: "feat", BaseBranch: "main", HeadSHA: "0123456789abcdef",
	}
	cases := []struct {
		name        string
		kind        EventKind
		reviewState string
		mentioned   bool
		line        string
		footer      string
		quoted      bool
	}{
		{"issue opened", IssueOpened, "", false, "bob opened issue #5.", "you watch o/r", true},
		{"issue commented", IssueCommented, "", false, "bob commented on #5.", "you watch o/r", true},
		{"issue closed", IssueClosed, "", false, "bob closed issue #5.", "you watch o/r", false},
		{"issue reopened", IssueReopened, "", false, "bob reopened issue #5.", "you watch o/r", false},
		{"pr opened", PROpened, "", false, "bob opened pull request #5 to merge feat into main.", "you watch o/r", true},
		{"pr commented", PRCommented, "", false, "bob commented on #5.", "you watch o/r", true},
		{"pr approved", PRReviewed, "approved", false, "bob approved pull request #5.", "you watch o/r", true},
		{"pr changes requested", PRReviewed, "changes_requested", false, "bob requested changes on pull request #5.", "you watch o/r", true},
		{"pr reviewed other", PRReviewed, "commented", false, "bob reviewed pull request #5.", "you watch o/r", true},
		{"pr merged", PRMerged, "", false, "bob merged pull request #5 into main.", "you watch o/r", false},
		{"pr closed", PRClosed, "", false, "bob closed pull request #5.", "you watch o/r", false},
		{"pr pushed", PRPushed, "", false, "bob pushed to feat. The pull request head is now 0123456.", "you watch o/r", false},
		{"pr review requested", PRReviewRequested, "", false, "bob requested your review on pull request #5.", "your review was requested", false},
		{"unknown kind", EventKind("pr_other"), "", false, "bob updated #5.", "you watch o/r", false},
		{"issue mentioned", IssueMentioned, "", true, "bob mentioned you in issue #5.", "you were mentioned", true},
		{"pr mentioned", PRMentioned, "", true, "bob mentioned you in pull request #5.", "you were mentioned", true},
		{"mention overrides review", PRReviewed, "approved", true, "bob mentioned you in pull request #5.", "you were mentioned", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ev := base
			ev.Kind, ev.ReviewState, ev.Mentioned = c.kind, c.reviewState, c.mentioned
			msg := DefaultBrand.ThreadEmail(Recipient{Email: "a@example.com"}, ev)
			for part, s := range map[string]string{"HTML": msg.HTML, "Text": msg.Text} {
				if !strings.Contains(s, c.line) {
					t.Errorf("%s lacks line %q:\n%s", part, c.line, s)
				}
				if !strings.Contains(s, c.footer) {
					t.Errorf("%s lacks footer %q", part, c.footer)
				}
				if got := strings.Contains(s, "the body"); got != c.quoted {
					t.Errorf("%s quote present = %v, want %v", part, got, c.quoted)
				}
			}
			if want := `href="` + ev.URL() + `"`; !strings.Contains(msg.HTML, want) {
				t.Errorf("HTML lacks button %s", want)
			}
			label := "View issue"
			if ev.IsPull() {
				label = "View pull request"
			}
			if !strings.Contains(msg.HTML, ">"+label+"<") || !strings.Contains(msg.Text, label+": "+ev.URL()) {
				t.Errorf("button label %q missing", label)
			}
		})
	}
}

func newResend(t *testing.T, fromName string, handler http.HandlerFunc) *ResendSender {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	s, err := NewResendSender(ResendConfig{APIKey: "re_key", From: "x@example.com", FromName: fromName, APIBase: srv.URL})
	if err != nil {
		t.Fatalf("NewResendSender: %v", err)
	}
	return s
}

var resendMsg = Message{To: "user@example.com", ToName: "User", Subject: "Hi", Text: "t", HTML: "<p>t</p>"}

func TestResendSenderRequestShape(t *testing.T) {
	var got map[string]any
	var hdr http.Header
	var method, path string
	s := newResend(t, "Gitly", func(w http.ResponseWriter, r *http.Request) {
		method, path, hdr = r.Method, r.URL.Path, r.Header.Clone()
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"abc"}`))
	})
	msg := resendMsg
	msg.Headers = map[string]string{"In-Reply-To": "<a@b>"}
	msg.IdempotencyKey = "key-123"
	if err := s.Send(context.Background(), msg); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if method != http.MethodPost || path != "/emails" {
		t.Fatalf("request = %s %s", method, path)
	}
	if hdr.Get("Authorization") != "Bearer re_key" || hdr.Get("Content-Type") != "application/json" {
		t.Fatalf("headers = %v", hdr)
	}
	if hdr.Get("Idempotency-Key") != "key-123" {
		t.Fatalf("Idempotency-Key = %q", hdr.Get("Idempotency-Key"))
	}
	parsed, err := netmail.ParseAddress(got["from"].(string))
	if err != nil || parsed.Name != "Gitly" || parsed.Address != "x@example.com" {
		t.Fatalf("from = %v, parsed %+v, err %v", got["from"], parsed, err)
	}
	to, _ := got["to"].([]any)
	if len(to) != 1 || to[0] != "user@example.com" {
		t.Fatalf("to = %v", got["to"])
	}
	if got["subject"] != "Hi" || got["text"] != "t" || got["html"] != "<p>t</p>" {
		t.Fatalf("body = %v", got)
	}
	if h, _ := got["headers"].(map[string]any); h["In-Reply-To"] != "<a@b>" {
		t.Fatalf("headers field = %v", got["headers"])
	}
}

func TestResendSenderOmitsEmptyIdempotencyKey(t *testing.T) {
	var present bool
	s := newResend(t, "", func(w http.ResponseWriter, r *http.Request) {
		_, present = r.Header["Idempotency-Key"]
	})
	if err := s.Send(context.Background(), resendMsg); err != nil {
		t.Fatal(err)
	}
	if present {
		t.Fatal("empty key should not send the header")
	}
}

func TestResendSenderErrors(t *testing.T) {
	cases := []struct {
		status    int
		body      string
		retryable bool
		ok        bool
	}{
		{429, `{"name":"rate_limit_exceeded","message":"slow down"}`, true, false},
		{500, `{"name":"internal_server_error","message":"x"}`, true, false},
		{503, `{"name":"x","message":"y"}`, true, false},
		{401, `{"name":"missing_api_key","message":"no key"}`, false, false},
		{403, `{"name":"invalid_api_key","message":"bad"}`, false, false},
		{422, `{"name":"validation_error","message":"bad from"}`, false, false},
		{200, ``, false, true},
		{200, `<<garbage`, false, true},
		{202, `{"id":"1"}`, false, true},
	}
	for _, tc := range cases {
		s := newResend(t, "Gitly", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		})
		err := s.Send(context.Background(), resendMsg)
		if tc.ok {
			if err != nil {
				t.Errorf("status %d body %q: unexpected error %v", tc.status, tc.body, err)
			}
			continue
		}
		var re *RetryableError
		if err == nil || errors.As(err, &re) != tc.retryable {
			t.Errorf("status %d: err=%v retryable=%v, want retryable=%v", tc.status, err, re != nil, tc.retryable)
		}
		if err != nil && !strings.Contains(err.Error(), fmt.Sprint(tc.status)) {
			t.Errorf("status %d missing from %q", tc.status, err)
		}
	}
}

func TestResendSenderNetworkErrorRetryable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	s, err := NewResendSender(ResendConfig{APIKey: "k", From: "x@example.com", APIBase: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	srv.Close()
	var re *RetryableError
	if err := s.Send(context.Background(), resendMsg); !errors.As(err, &re) {
		t.Fatalf("closed server error = %v, want RetryableError", err)
	}
}

func TestResendSenderHostileReplies(t *testing.T) {
	long := strings.Repeat("A", 10<<10)
	cases := map[string]struct {
		status int
		body   string
	}{
		"huge body":          {400, `{"name":"n","message":"` + strings.Repeat("B", 200<<10) + `"}`},
		"line breaks":        {400, `{"name":"n\r\nX","message":"a\r\nInjected: yes\x00\x1b[31m"}`},
		"10KB message":       {422, `{"name":"n","message":"` + long + `"}`},
		"10KB name":          {422, `{"name":"` + long + `","message":"m"}`},
		"html on 502":        {502, "<html>\r\n<body>Bad gateway</body>\r\n</html>"},
		"non-JSON on 400":    {400, "plain\ntext\r\nreply"},
		"many control chars": {500, `{"message":"` + strings.Repeat(`\u0000\n`, 500) + `"}`},
	}
	for name, tc := range cases {
		s := newResend(t, "Gitly", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		})
		err := s.Send(context.Background(), resendMsg)
		if err == nil {
			t.Errorf("%s: want error", name)
			continue
		}
		msg := err.Error()
		if strings.ContainsAny(msg, "\r\n\x00\x1b") {
			t.Errorf("%s: error not single line: %q", name, msg)
		}
		if len(msg) > 400 {
			t.Errorf("%s: error too long: %d bytes", name, len(msg))
		}
	}
}

func TestResendSenderHostileFromName(t *testing.T) {
	names := []string{`Evil" <evil@example.org>`, `a<b>c`, `x, y@example.org`, "Line\r\nBcc: v@example.org", "Gïtly", `\`, `"`, "a;b:c@d"}
	for _, name := range names {
		var from string
		s := newResend(t, name, func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			from, _ = body["from"].(string)
		})
		if err := s.Send(context.Background(), resendMsg); err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		if strings.ContainsAny(from, "\r\n") {
			t.Errorf("%q: from has a line break: %q", name, from)
		}
		list, err := netmail.ParseAddressList(from)
		if err != nil || len(list) != 1 || list[0].Address != "x@example.com" {
			t.Errorf("%q: from %q parsed to %v, err %v", name, from, list, err)
		}
	}
}

func TestNewResendSenderRejectsBadConfig(t *testing.T) {
	if _, err := NewResendSender(ResendConfig{APIKey: "  ", From: "x@example.com"}); err == nil {
		t.Error("empty key accepted")
	}
	for _, from := range []string{"", "not-an-address", "Name <x@example.com>", "x@example.com\r\nBcc: a@b.c"} {
		if _, err := NewResendSender(ResendConfig{APIKey: "k", From: from}); err == nil {
			t.Errorf("from %q accepted", from)
		}
	}
}

type flakySender struct {
	keys []string
}

func (f *flakySender) Send(ctx context.Context, msg Message) error {
	f.keys = append(f.keys, msg.IdempotencyKey)
	if len(f.keys) == 1 {
		return &RetryableError{Err: errors.New("try again")}
	}
	return nil
}

func TestMailerReusesIdempotencyKeyOnRetry(t *testing.T) {
	f := &flakySender{}
	m := New(f, Options{RetryDelay: time.Millisecond})
	m.Enqueue(Message{To: "a@example.com", Subject: "s", Text: "t"})
	m.Wait()
	if len(f.keys) != 2 {
		t.Fatalf("attempts = %d, want 2", len(f.keys))
	}
	if len(f.keys[0]) != 32 || f.keys[0] != f.keys[1] {
		t.Fatalf("keys = %q, want the same 32 hex chars twice", f.keys)
	}
}

func TestAssignedEmails(t *testing.T) {
	for _, tc := range []struct {
		kind EventKind
		line string
		url  string
	}{
		{IssueAssigned, "bob assigned you to issue #5.", "/o/r/issues/5"},
		{PRAssigned, "bob assigned you to pull request #5.", "/o/r/pulls/5"},
	} {
		msg := DefaultBrand.ThreadEmail(Recipient{Email: "a@example.com"}, ThreadEvent{
			Kind: tc.kind, BaseURL: "https://x.test", RepoOwner: "o", RepoName: "r",
			Number: 5, Title: "T", Actor: "bob", Body: "should not be quoted",
		})
		for name, part := range map[string]string{"html": msg.HTML, "text": msg.Text} {
			if !strings.Contains(part, tc.line) {
				t.Errorf("%s %s: missing %q", tc.kind, name, tc.line)
			}
			if !strings.Contains(part, "You are receiving this because you were assigned.") {
				t.Errorf("%s %s: missing footer", tc.kind, name)
			}
			if strings.Contains(part, "should not be quoted") {
				t.Errorf("%s %s: quoted the body", tc.kind, name)
			}
		}
		if !strings.Contains(msg.Text, tc.url) {
			t.Errorf("%s: text lacks %s", tc.kind, tc.url)
		}
	}
}

func TestCollaboratorEmail(t *testing.T) {
	ev := CollaboratorEvent{BaseURL: "https://x.test/", RepoOwner: "own er", RepoName: "re/po", Actor: "bob", Permission: "write"}
	if got, want := ev.URL(), "https://x.test/own%20er/re%2Fpo"; got != want {
		t.Fatalf("URL = %q, want %q", got, want)
	}
	msg := DefaultBrand.CollaboratorEmail(Recipient{Email: "a@example.com"}, ev)
	if want := "[own er/re/po] bob added you as a collaborator"; msg.Subject != want {
		t.Fatalf("subject = %q, want %q", msg.Subject, want)
	}
	if len(msg.Headers) != 0 {
		t.Fatalf("unexpected headers %v", msg.Headers)
	}
	footer := "You are receiving this because you were added as a collaborator on own er/re/po."
	for name, part := range map[string]string{"html": msg.HTML, "text": msg.Text} {
		for _, want := range []string{
			"bob added you as a collaborator on own er/re/po with write access.",
			"You can now read the repository, push to it, and manage its issues and pull requests.",
			footer, "View repository", "https://x.test/own%20er/re%2Fpo",
		} {
			if !strings.Contains(part, want) {
				t.Errorf("%s: missing %q", name, want)
			}
		}
	}

	ev.Permission = "read"
	msg = DefaultBrand.CollaboratorEmail(Recipient{Email: "a@example.com"}, ev)
	for name, part := range map[string]string{"html": msg.HTML, "text": msg.Text} {
		if !strings.Contains(part, "You can now read the repository and take part in its issues and pull requests.") {
			t.Errorf("%s: missing read wording", name)
		}
		if strings.Contains(part, "push to it") {
			t.Errorf("%s: read email mentions push", name)
		}
	}
}

func TestCollaboratorURLEscapesPath(t *testing.T) {
	ev := CollaboratorEvent{BaseURL: "https://x.test", RepoOwner: "o", RepoName: "../a?b#c"}
	if got, want := ev.URL(), "https://x.test/o/..%2Fa%3Fb%23c"; got != want {
		t.Fatalf("URL = %q, want %q", got, want)
	}
}

func TestAssignedAndCollaboratorEscapeHTML(t *testing.T) {
	const xss = `<script>alert(1)</script>"><img src=x>`
	to := Recipient{Email: "a@example.com"}
	msgs := map[string]Message{
		"issue_assigned": DefaultBrand.ThreadEmail(to, ThreadEvent{Kind: IssueAssigned, BaseURL: "https://x.test", RepoOwner: xss, RepoName: xss, Number: 1, Title: xss, Actor: xss}),
		"pr_assigned":    DefaultBrand.ThreadEmail(to, ThreadEvent{Kind: PRAssigned, BaseURL: "https://x.test", RepoOwner: xss, RepoName: xss, Number: 1, Title: xss, Actor: xss}),
		"collaborator":   DefaultBrand.CollaboratorEmail(to, CollaboratorEvent{BaseURL: "https://x.test", RepoOwner: xss, RepoName: xss, Actor: xss, Permission: xss}),
	}
	for name, msg := range msgs {
		for _, bad := range []string{"<script>", "<img", `"><img`} {
			if strings.Contains(msg.HTML, bad) {
				t.Errorf("%s: HTML contains unescaped %q", name, bad)
			}
		}
		if !strings.Contains(msg.HTML, "&lt;script&gt;") {
			t.Errorf("%s: HTML does not show escaped script", name)
		}
	}
}

// TestCustomBrandReplacesGitly checks that the instance name and tagline
// reach every part of every email, and that "Gitly" appears nowhere.
func TestCustomBrandReplacesGitly(t *testing.T) {
	b := Brand{Name: "The Forge", Description: "Our team code"}
	to := Recipient{Email: "a@example.com"}
	ev := ThreadEvent{Kind: IssueOpened, BaseURL: "https://x.test", RepoOwner: "o", RepoName: "r", Number: 1, Title: "T", Actor: "bob"}
	cases := map[string]struct {
		msg     Message
		subject string
	}{
		"invite":        {b.InviteEmail(to, "u", "http://x/s", "http://x/f", time.Hour), "Your The Forge account is ready"},
		"reset":         {b.ResetEmail(to, "u", "http://x/r", time.Hour, false), "Reset your The Forge password"},
		"two_factor":    {b.TwoFactorEmail(to, "u", "123456", time.Minute*10), "Your The Forge sign-in code"},
		"security_code": {b.SecurityCodeEmail(to, "u", "123456", time.Minute*10), "Your The Forge security code"},
		"thread":        {b.ThreadEmail(to, ev), ""},
		"collaborator":  {b.CollaboratorEmail(to, CollaboratorEvent{BaseURL: "https://x.test", RepoOwner: "o", RepoName: "r", Actor: "bob", Permission: "read"}), ""},
	}
	for name, c := range cases {
		if c.subject != "" && c.msg.Subject != c.subject {
			t.Errorf("%s: subject = %q, want %q", name, c.msg.Subject, c.subject)
		}
		for part, s := range map[string]string{"subject": c.msg.Subject, "html": c.msg.HTML, "text": c.msg.Text} {
			if strings.Contains(strings.ToLower(s), "gitly") {
				t.Errorf("%s %s mentions Gitly:\n%s", name, part, s)
			}
		}
		for part, s := range map[string]string{"html": c.msg.HTML, "text": c.msg.Text} {
			if !strings.Contains(s, "Sent by The Forge · Our team code") {
				t.Errorf("%s %s lacks footer brand", name, part)
			}
		}
		if !strings.Contains(c.msg.HTML, `aria-label="The Forge logo"`) {
			t.Errorf("%s: logo label not branded", name)
		}
	}
	if !strings.Contains(cases["invite"].msg.Text, "Welcome to The Forge") || !strings.Contains(cases["invite"].msg.Text, "created a The Forge account") {
		t.Errorf("invite text not branded:\n%s", cases["invite"].msg.Text)
	}
}
