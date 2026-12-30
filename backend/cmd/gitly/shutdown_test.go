package main

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"
)

// pairedServer is a fake server whose Shutdown waits until the other server's
// Shutdown has started too.
type pairedServer struct {
	started  chan struct{}
	other    *pairedServer
	deadline time.Time
	sawOther bool
}

func (s *pairedServer) Shutdown(ctx context.Context) error {
	s.deadline, _ = ctx.Deadline()
	close(s.started)
	select {
	case <-s.other.started:
		s.sawOther = true
	case <-time.After(5 * time.Second):
	}
	return nil
}

// TestStopServersAtTheSameTime: a slow HTTP server must not use up the time
// of the SSH server, or the other way round.
func TestStopServersAtTheSameTime(t *testing.T) {
	a := &pairedServer{started: make(chan struct{})}
	b := &pairedServer{started: make(chan struct{}), other: a}
	a.other = b

	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	latest := time.Now().Add(serverStopTimeout + 2*time.Second)
	stopServers(ctx, a, b)

	if !a.sawOther || !b.sawOther {
		t.Fatal("one server stopped only after the other")
	}
	if a.deadline.IsZero() || !a.deadline.Equal(b.deadline) {
		t.Fatalf("deadlines = %v and %v, want the same one", a.deadline, b.deadline)
	}
	if a.deadline.After(latest) {
		t.Fatalf("deadline = %v, want about %v from the start", a.deadline, serverStopTimeout)
	}
}

// TestShutdownFitsStopGracePeriod: Docker kills the backend when
// stop_grace_period is over, so shutdown must be done before that.
func TestShutdownFitsStopGracePeriod(t *testing.T) {
	if serverStopTimeout >= shutdownTimeout {
		t.Errorf("serverStopTimeout %v leaves no time for background work in %v", serverStopTimeout, shutdownTimeout)
	}
	// The backend service: its key and every deeper line up to the setting.
	setting := regexp.MustCompile(`(?m)^  backend:\n(?:(?: {4}.*)?\n)*? {4}stop_grace_period: *(\S+)`)
	for _, name := range []string{"docker-compose.yml", "deploy/docker-compose.r2.yml"} {
		data, err := os.ReadFile(filepath.Join("../../..", name))
		if err != nil {
			t.Fatal(err)
		}
		m := setting.FindSubmatch(data)
		if m == nil {
			t.Errorf("%s: the backend service has no stop_grace_period", name)
			continue
		}
		grace, err := time.ParseDuration(string(m[1]))
		if err != nil {
			t.Errorf("%s: stop_grace_period: %v", name, err)
			continue
		}
		if shutdownTimeout >= grace {
			t.Errorf("%s: shutdown takes up to %v, but stop_grace_period is %v", name, shutdownTimeout, grace)
		}
	}
}
