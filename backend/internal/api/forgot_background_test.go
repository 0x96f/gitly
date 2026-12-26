package api_test

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"gitly/internal/api"
	"gitly/internal/store"
)

// syncBuffer is a bytes.Buffer safe for use as log output from several
// goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// captureLog sends the standard logger to a buffer until the test ends.
func captureLog(t *testing.T) *syncBuffer {
	t.Helper()
	buf := &syncBuffer{}
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(buf)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(prevOut)
		log.SetFlags(prevFlags)
	})
	return buf
}

// gatedEnv is a test server whose background jobs wait for gate to close.
func gatedEnv(t *testing.T) (*testEnv, chan struct{}) {
	t.Helper()
	gate := make(chan struct{})
	env := newTestEnvOpts(t, true, api.WithBackgroundHook(func() { <-gate }))
	// Free any jobs still held, so the server can shut down.
	t.Cleanup(func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
	})
	return env, gate
}

func waitBackground(t *testing.T, env *testEnv) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := env.apiSrv.WaitBackground(ctx); err != nil {
		t.Fatalf("WaitBackground: %v", err)
	}
}

// The forgot-password reply must not wait for the account lookup or the
// reset token write, so its timing does not reveal which accounts exist.
func TestForgotPasswordRepliesBeforeLookup(t *testing.T) {
	env, gate := gatedEnv(t)
	frank := env.createAdmin("frank", "frank@example.com", "Password123!")

	type reply struct {
		code int
		body string
	}
	replies := make(chan reply, 1)
	go func() {
		resp, data := env.newClient().do(http.MethodPost, "/api/v1/auth/forgot-password", map[string]string{"login": "frank"}, nil)
		replies <- reply{resp.StatusCode, string(data)}
	}()
	select {
	case r := <-replies:
		if r.code != http.StatusOK {
			t.Fatalf("forgot password: %d %s", r.code, r.body)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("forgot password reply waited for the background lookup")
	}

	since := time.Now().UTC().Add(-time.Minute)
	if has, err := env.store.HasRecentAuthToken(context.Background(), frank.ID, store.AuthTokenReset, since); err != nil || has {
		t.Fatalf("reset token before the job ran: has=%v err=%v", has, err)
	}

	close(gate)
	waitBackground(t, env)
	if has, err := env.store.HasRecentAuthToken(context.Background(), frank.ID, store.AuthTokenReset, since); err != nil || !has {
		t.Fatalf("reset token after the job ran: has=%v err=%v", has, err)
	}
	env.mailer.Wait()
	if got := env.mailbox.to("frank@example.com"); len(got) != 1 {
		t.Fatalf("expected one reset email, got %d", len(got))
	}
}

// Hostile: a flood of forgot-password requests cannot pile up background
// jobs. Past the cap, jobs are logged and dropped while replies stay the same.
func TestForgotPasswordDropsJobsWhenFull(t *testing.T) {
	logs := captureLog(t)
	env, gate := gatedEnv(t)

	const maxJobs = 8 // maxBackgroundJobs in server.go
	for i := 0; i <= maxJobs; i++ {
		resp, data := env.newClient().do(http.MethodPost, "/api/v1/auth/forgot-password", map[string]string{"login": "nobody"}, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("forgot password %d: %d %s", i, resp.StatusCode, data)
		}
	}
	if n := strings.Count(logs.String(), "forgot password: too many background jobs, dropped"); n != 1 {
		t.Fatalf("expected one dropped job, got %d; log:\n%s", n, logs.String())
	}

	close(gate)
	waitBackground(t, env)
}
