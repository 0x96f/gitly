// Package mail sends Gitly's emails. It holds the Cloudflare Email Service
// and Resend clients, a background queue so request handlers never wait on
// delivery, and the templates for every email Gitly sends.
package mail

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log"
	"net/mail"
	"strings"
	"sync"
	"time"
)

// ErrDisabled is returned by SendNow when no sender is configured.
var ErrDisabled = errors.New("mail: sending is not configured")

// ErrInvalidAddress is returned when a recipient address is not a single,
// plain email address.
var ErrInvalidAddress = errors.New("mail: invalid recipient address")

// Message is one email to one recipient.
type Message struct {
	To      string
	ToName  string
	Subject string
	Text    string
	HTML    string
	// Headers holds extra headers such as In-Reply-To and References, which
	// let mail clients group thread notifications together.
	Headers map[string]string
	// IdempotencyKey lets a provider that supports it drop a duplicate send.
	// The Mailer fills it in when empty, so a retry reuses the same key.
	IdempotencyKey string
}

// Sender delivers a single message.
type Sender interface {
	Send(ctx context.Context, msg Message) error
}

// RetryableError marks a send failure worth retrying, such as a rate limit or
// a server error.
type RetryableError struct{ Err error }

func (e *RetryableError) Error() string { return e.Err.Error() }
func (e *RetryableError) Unwrap() error { return e.Err }

// Mailer sends messages through a Sender. Enqueue hands messages to one
// background worker; SendNow delivers inline so the caller sees the result.
// A Mailer with a nil Sender is disabled and drops everything.
type Mailer struct {
	sender     Sender
	queue      chan Message
	pending    sync.WaitGroup
	mu         sync.Mutex
	closed     bool
	done       chan struct{}
	sendTO     time.Duration
	retryDelay time.Duration
}

// Options tunes a Mailer. Zero values pick safe defaults.
type Options struct {
	QueueSize   int
	SendTimeout time.Duration
	RetryDelay  time.Duration
}

// New returns a Mailer. Pass a nil sender to get a disabled Mailer.
func New(sender Sender, opts Options) *Mailer {
	if opts.QueueSize <= 0 {
		opts.QueueSize = 256
	}
	if opts.SendTimeout <= 0 {
		opts.SendTimeout = 30 * time.Second
	}
	if opts.RetryDelay <= 0 {
		opts.RetryDelay = 2 * time.Second
	}
	m := &Mailer{
		sender:     sender,
		done:       make(chan struct{}),
		sendTO:     opts.SendTimeout,
		retryDelay: opts.RetryDelay,
	}
	if sender == nil {
		close(m.done)
		return m
	}
	m.queue = make(chan Message, opts.QueueSize)
	go m.run()
	return m
}

// Disabled returns a Mailer that sends nothing.
func Disabled() *Mailer { return New(nil, Options{}) }

// Enabled reports whether the Mailer has a Sender.
func (m *Mailer) Enabled() bool { return m != nil && m.sender != nil }

// SendNow validates and delivers msg before returning, retrying once on a
// retryable failure.
func (m *Mailer) SendNow(ctx context.Context, msg Message) error {
	if !m.Enabled() {
		return ErrDisabled
	}
	msg, err := sanitize(msg)
	if err != nil {
		return err
	}
	return m.deliver(ctx, msg)
}

// Enqueue queues msg for background delivery. It never blocks: when the queue
// is full, or the Mailer is disabled or closed, the message is dropped.
func (m *Mailer) Enqueue(msg Message) {
	if !m.Enabled() {
		return
	}
	msg, err := sanitize(msg)
	if err != nil {
		log.Printf("mail: dropping message %q: %v", msg.Subject, err)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	m.pending.Add(1)
	select {
	case m.queue <- msg:
	default:
		m.pending.Done()
		log.Printf("mail: queue full, dropping message %q", msg.Subject)
	}
}

// Wait blocks until every queued message has been handled.
func (m *Mailer) Wait() { m.pending.Wait() }

// Close stops accepting messages and waits for the queue to drain, or for ctx
// to end, whichever comes first.
func (m *Mailer) Close(ctx context.Context) error {
	if !m.Enabled() {
		return nil
	}
	m.mu.Lock()
	if !m.closed {
		m.closed = true
		close(m.queue)
	}
	m.mu.Unlock()
	select {
	case <-m.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *Mailer) run() {
	defer close(m.done)
	for msg := range m.queue {
		ctx, cancel := context.WithTimeout(context.Background(), 2*m.sendTO+m.retryDelay)
		if err := m.deliver(ctx, msg); err != nil {
			log.Printf("mail: send %q failed: %v", msg.Subject, err)
		}
		cancel()
		m.pending.Done()
	}
}

func (m *Mailer) deliver(ctx context.Context, msg Message) error {
	if msg.IdempotencyKey == "" {
		msg.IdempotencyKey = newIdempotencyKey()
	}
	err := m.sendOnce(ctx, msg)
	var retryable *RetryableError
	if err == nil || !errors.As(err, &retryable) {
		return err
	}
	select {
	case <-time.After(m.retryDelay):
	case <-ctx.Done():
		return err
	}
	return m.sendOnce(ctx, msg)
}

// newIdempotencyKey returns 32 random hex characters.
func newIdempotencyKey() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// A missing key only loses duplicate protection.
		return ""
	}
	return hex.EncodeToString(b)
}

func (m *Mailer) sendOnce(ctx context.Context, msg Message) error {
	ctx, cancel := context.WithTimeout(ctx, m.sendTO)
	defer cancel()
	return m.sender.Send(ctx, msg)
}

// sanitize checks the recipient and strips line breaks and other control
// characters from single-line fields. Text comes from users (issue titles,
// usernames), so it must never be able to add header lines.
func sanitize(msg Message) (Message, error) {
	msg.Subject = singleLine(msg.Subject)
	msg.ToName = singleLine(msg.ToName)
	if !ValidAddress(msg.To) {
		return msg, ErrInvalidAddress
	}
	if len(msg.Headers) > 0 {
		clean := make(map[string]string, len(msg.Headers))
		for k, v := range msg.Headers {
			k, v = singleLine(k), singleLine(v)
			if k == "" || strings.ContainsAny(k, ": ") {
				continue
			}
			clean[k] = v
		}
		msg.Headers = clean
	}
	return msg, nil
}

// ValidAddress reports whether addr is one bare email address made of
// printable ASCII, with no display name, comments, or line breaks.
func ValidAddress(addr string) bool {
	if addr == "" || len(addr) > 254 {
		return false
	}
	for _, r := range addr {
		if r <= 0x20 || r >= 0x7f {
			return false
		}
	}
	parsed, err := mail.ParseAddress(addr)
	if err != nil {
		return false
	}
	return parsed.Address == addr && parsed.Name == ""
}

func singleLine(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := false
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == '\u0085' || r == '\u2028' || r == '\u2029' {
			r = ' '
		}
		if r == ' ' {
			if lastSpace {
				continue
			}
			lastSpace = true
		} else {
			lastSpace = false
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}
