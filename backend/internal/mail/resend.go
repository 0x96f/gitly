package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	netmail "net/mail"
	"strings"
	"time"
)

// DefaultResendAPIBase is the Resend API root used in production.
const DefaultResendAPIBase = "https://api.resend.com"

// ResendConfig holds what is needed to send through the Resend REST API.
type ResendConfig struct {
	APIKey   string
	From     string
	FromName string
	// APIBase overrides DefaultResendAPIBase. Tests point it at a local server.
	APIBase string
	// HTTPClient overrides the default client, which has a 15 second timeout.
	HTTPClient *http.Client
}

// ResendSender sends email through POST /emails.
type ResendSender struct {
	endpoint string
	key      string
	from     string
	client   *http.Client
}

type resendRequest struct {
	From    string            `json:"from"`
	To      []string          `json:"to"`
	Subject string            `json:"subject"`
	Text    string            `json:"text,omitempty"`
	HTML    string            `json:"html,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

type resendError struct {
	Name    string `json:"name"`
	Message string `json:"message"`
}

// NewResendSender validates cfg and returns a sender.
func NewResendSender(cfg ResendConfig) (*ResendSender, error) {
	key := strings.TrimSpace(cfg.APIKey)
	if key == "" {
		return nil, fmt.Errorf("mail: resend api key is required")
	}
	if !ValidAddress(cfg.From) {
		return nil, fmt.Errorf("mail: from address %q is not a valid email address", cfg.From)
	}
	base := strings.TrimRight(cfg.APIBase, "/")
	if base == "" {
		base = DefaultResendAPIBase
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	// net/mail quotes and encodes the name, so it cannot break out of the
	// from header.
	from := (&netmail.Address{Name: singleLine(cfg.FromName), Address: cfg.From}).String()
	return &ResendSender{
		endpoint: base + "/emails",
		key:      key,
		from:     from,
		client:   client,
	}, nil
}

// Send posts msg to Resend. A 429 or 5xx reply, or a network error, comes
// back as a *RetryableError. Resend takes a plain address list, so
// msg.ToName is not used.
func (r *ResendSender) Send(ctx context.Context, msg Message) error {
	body, err := json.Marshal(resendRequest{
		From:    r.from,
		To:      []string{msg.To},
		Subject: msg.Subject,
		Text:    msg.Text,
		HTML:    msg.HTML,
		Headers: msg.Headers,
	})
	if err != nil {
		return fmt.Errorf("mail: encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("mail: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+r.key)
	req.Header.Set("Content-Type", "application/json")
	if msg.IdempotencyKey != "" {
		req.Header.Set("Idempotency-Key", msg.IdempotencyKey)
	}

	resp, err := r.client.Do(req)
	if err != nil {
		return &RetryableError{Err: fmt.Errorf("mail: resend request: %w", err)}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}

	var parsed resendError
	_ = json.Unmarshal(raw, &parsed)
	err = fmt.Errorf("mail: resend returned %d: %s", resp.StatusCode, describeResendError(parsed))
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return &RetryableError{Err: err}
	}
	return err
}

func describeResendError(e resendError) string {
	name := singleLine(e.Name)
	if len(name) > 100 {
		name = name[:100]
	}
	// Cap the message so a hostile or broken reply cannot flood the log.
	m := e.Message
	if len(m) > 200 {
		m = m[:200]
	}
	m = singleLine(m)
	if name == "" && m == "" {
		return "no error detail"
	}
	return strings.TrimSpace(name + " " + m)
}
