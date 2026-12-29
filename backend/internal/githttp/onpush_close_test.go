package githttp

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
)

// failingResponseWriter accepts headers but fails every body write, as a
// response to a client that hung up does.
type failingResponseWriter struct {
	header http.Header
	status int
}

func (w *failingResponseWriter) Header() http.Header { return w.header }

func (w *failingResponseWriter) WriteHeader(status int) { w.status = status }

func (w *failingResponseWriter) Write([]byte) (int, error) {
	return 0, errors.New("client went away")
}

// TestHTTPOnPushRunsWhenResponseWriteFails: a push whose report-status
// reply cannot be written still updated the refs, so OnPush must still run,
// or the repo size and PR heads go stale.
func TestHTTPOnPushRunsWhenResponseWriteFails(t *testing.T) {
	srv, h, engine, backend := newLimitsTestServer(t, nil)
	work := cloneDemo(t, srv.URL)
	commitFile(t, work, "closed.txt", "closed\n", "pushed then closed")

	oldID := serverRef(t, engine, "refs/heads/main")
	newOut, err := runGitCmd(t, work, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v\n%s", err, newOut)
	}
	newID := strings.TrimSpace(newOut)

	pack := exec.Command("git", "pack-objects", "--stdout", "--revs", "-q")
	pack.Dir = work
	pack.Stdin = strings.NewReader(newID + "\n^" + oldID + "\n")
	packData, err := pack.Output()
	if err != nil {
		t.Fatalf("pack-objects: %v", err)
	}

	cmdLine := oldID + " " + newID + " refs/heads/main\x00report-status\n"
	var body bytes.Buffer
	fmt.Fprintf(&body, "%04x%s0000", len(cmdLine)+4, cmdLine)
	body.Write(packData)

	req := httptest.NewRequest(http.MethodPost, "/alice/demo.git/git-receive-pack", &body)
	req.Header.Set("Content-Type", "application/x-git-receive-pack-request")
	req.SetBasicAuth("alice", "pw")
	w := &failingResponseWriter{header: http.Header{}}
	h.ServeHTTP(w, req)

	if w.status != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.status)
	}
	if got := serverRef(t, engine, "refs/heads/main"); got != newID {
		t.Fatalf("main = %q after the push, want %s", got, newID)
	}
	if p := backend.pushes(); len(p) != 1 || p[0] != 1 {
		t.Fatalf("OnPush calls = %v, want one for repo 1", p)
	}
}
