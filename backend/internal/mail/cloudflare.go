package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultCloudflareAPIBase is the Cloudflare API root used in production.
const DefaultCloudflareAPIBase = "https://api.cloudflare.com/client/v4"

// maxResponseBytes caps how much of a Cloudflare reply is read.
const maxResponseBytes = 64 << 10

// CloudflareConfig holds what is needed to send through the Cloudflare Email
// Service REST API.
type CloudflareConfig struct {
	AccountID string
	APIToken  string
	From      string
	FromName  string
	// APIBase overrides DefaultCloudflareAPIBase. Tests point it at a local server.
	APIBase string
	// HTTPClient overrides the default client, which has a 15 second timeout.
	HTTPClient *http.Client
}

// CloudflareSender sends email through
// POST /accounts/{account_id}/email/sending/send.
type CloudflareSender struct {
	endpoint string
	token    string
	from     address
	client   *http.Client
}

type address struct {
	Address string `json:"address"`
	Name    string `json:"name,omitempty"`
}

type cloudflareRequest struct {
	From    address           `json:"from"`
	To      []address         `json:"to"`
	Subject string            `json:"subject"`
	Text    string            `json:"text,omitempty"`
	HTML    string            `json:"html,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

type cloudflareResponse struct {
	Success bool `json:"success"`
	Errors  []struct {
		Code    *int   `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
}

// NewCloudflareSender validates cfg and returns a sender.
func NewCloudflareSender(cfg CloudflareConfig) (*CloudflareSender, error) {
	if strings.TrimSpace(cfg.AccountID) == "" || strings.TrimSpace(cfg.APIToken) == "" {
		return nil, fmt.Errorf("mail: cloudflare account id and api token are required")
	}
	if !ValidAddress(cfg.From) {
		return nil, fmt.Errorf("mail: from address %q is not a valid email address", cfg.From)
	}
	base := strings.TrimRight(cfg.APIBase, "/")
	if base == "" {
		base = DefaultCloudflareAPIBase
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &CloudflareSender{
		endpoint: base + "/accounts/" + url.PathEscape(strings.TrimSpace(cfg.AccountID)) + "/email/sending/send",
		token:    strings.TrimSpace(cfg.APIToken),
		from:     address{Address: cfg.From, Name: singleLine(cfg.FromName)},
		client:   client,
	}, nil
}

// Send posts msg to Cloudflare. A 429 or 5xx reply, or a network error, comes
// back as a *RetryableError.
func (c *CloudflareSender) Send(ctx context.Context, msg Message) error {
	body, err := json.Marshal(cloudflareRequest{
		From:    c.from,
		To:      []address{{Address: msg.To, Name: msg.ToName}},
		Subject: msg.Subject,
		Text:    msg.Text,
		HTML:    msg.HTML,
		Headers: msg.Headers,
	})
	if err != nil {
		return fmt.Errorf("mail: encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("mail: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return &RetryableError{Err: fmt.Errorf("mail: cloudflare request: %w", err)}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))

	var parsed cloudflareResponse
	_ = json.Unmarshal(raw, &parsed)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 && parsed.Success {
		return nil
	}

	err = fmt.Errorf("mail: cloudflare returned %d: %s", resp.StatusCode, describeErrors(parsed))
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return &RetryableError{Err: err}
	}
	return err
}

func describeErrors(r cloudflareResponse) string {
	if len(r.Errors) == 0 {
		return "no error detail"
	}
	parts := make([]string, 0, len(r.Errors))
	for _, e := range r.Errors {
		code := "?"
		if e.Code != nil {
			code = fmt.Sprint(*e.Code)
		}
		// Error messages are short identifiers; cap them so a hostile or
		// broken reply cannot flood the log.
		m := e.Message
		if len(m) > 200 {
			m = m[:200]
		}
		parts = append(parts, code+" "+singleLine(m))
		if len(parts) == 5 {
			break
		}
	}
	return strings.Join(parts, "; ")
}
