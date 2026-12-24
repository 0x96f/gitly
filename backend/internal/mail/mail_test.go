package mail

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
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
	msg := ThreadEmail(Recipient{Email: "a@example.com"}, ThreadEvent{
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
	msg := ThreadEmail(Recipient{Email: "a@example.com"}, ThreadEvent{
		Kind: PRPushed, BaseURL: "http://localhost:3000", RepoOwner: "o", RepoName: "r",
		Number: 3, Title: "T", Actor: "bob", HeadBranch: "feat", HeadSHA: "0123456789abcdef",
	})
	if !strings.Contains(msg.Text, "/o/r/pulls/3") || !strings.Contains(msg.Text, "bob pushed to feat") || !strings.Contains(msg.Text, "0123456") {
		t.Fatalf("unexpected push text:\n%s", msg.Text)
	}
	long := ThreadEmail(Recipient{Email: "a@example.com"}, ThreadEvent{
		Kind: IssueOpened, BaseURL: "http://x", RepoOwner: "o", RepoName: "r", Number: 1, Title: "T", Actor: "a",
		Body: strings.Repeat("x", maxQuoteRunes+100),
	})
	if strings.Count(long.Text, "x") > maxQuoteRunes+10 {
		t.Fatal("body not truncated")
	}
}

func TestAuthEmails(t *testing.T) {
	inv := InviteEmail(Recipient{Email: "n@example.com"}, "newbie", "http://x/setup/gli_abc", "http://x/forgot-password", 7*24*time.Hour)
	for _, want := range []string{"newbie", "http://x/setup/gli_abc", "http://x/forgot-password", "7 days"} {
		if !strings.Contains(inv.Text, want) || !strings.Contains(inv.HTML, want) {
			t.Fatalf("invite email lacks %q:\n%s", want, inv.Text)
		}
	}
	reset := ResetEmail(Recipient{Email: "n@example.com"}, "newbie", "http://x/setup/glr_abc", time.Hour, false)
	if !strings.Contains(reset.Text, "http://x/setup/glr_abc") || !strings.Contains(reset.Text, "1 hour") || !strings.Contains(reset.Text, "Someone asked") {
		t.Fatalf("reset email:\n%s", reset.Text)
	}
	adminReset := ResetEmail(Recipient{Email: "n@example.com"}, "newbie", "http://x/setup/glr_abc", 7*24*time.Hour, true)
	if !strings.Contains(adminReset.Text, "An administrator reset") {
		t.Fatalf("admin reset email:\n%s", adminReset.Text)
	}
	code := TwoFactorEmail(Recipient{Email: "n@example.com"}, "newbie", "123456", 10*time.Minute)
	if !strings.Contains(code.Text, "123456") || !strings.Contains(code.Text, "10 minutes") {
		t.Fatalf("2fa email:\n%s", code.Text)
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
				assertEscaped(t, ThreadEmail(Recipient{Email: "a@example.com"}, ev), p)
			})
		}
	}
}

func TestAuthEmailsHostileUsername(t *testing.T) {
	r := Recipient{Email: "a@example.com"}
	for _, p := range hostilePayloads {
		t.Run(p, func(t *testing.T) {
			assertEscaped(t, InviteEmail(r, p, "http://x/s", "http://x/f", time.Hour), p)
			assertEscaped(t, ResetEmail(r, p, "http://x/r", time.Hour, false), p)
			assertEscaped(t, TwoFactorEmail(r, p, "123456", time.Hour), p)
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
			msg := ThreadEmail(Recipient{Email: "a@example.com"}, ev)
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
