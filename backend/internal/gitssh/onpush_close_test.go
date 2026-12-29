package gitssh

import (
	"bytes"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// readAdvertisement reads pkt-lines from r up to and including the first
// flush packet.
func readAdvertisement(t *testing.T, r io.Reader) {
	t.Helper()
	for {
		var hdr [4]byte
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			t.Fatalf("read pkt-line length: %v", err)
		}
		n, err := strconv.ParseUint(string(hdr[:]), 16, 16)
		if err != nil {
			t.Fatalf("bad pkt-line length %q", hdr)
		}
		if n == 0 {
			return
		}
		if n < 4 {
			t.Fatalf("bad pkt-line length %d", n)
		}
		if _, err := io.CopyN(io.Discard, r, int64(n-4)); err != nil {
			t.Fatalf("read pkt-line: %v", err)
		}
	}
}

func pktLine(s string) string { return fmt.Sprintf("%04x%s", len(s)+4, s) }

// TestSSHOnPushRunsWhenClientClosesChannel: a client sends a valid push and
// closes the channel without reading the report. receive-pack still updates
// the ref, and writing the report to the closed channel fails. OnPush must
// still run, or the repo size and PR heads go stale.
func TestSSHOnPushRunsWhenClientClosesChannel(t *testing.T) {
	e := newSSHPushEnv(t, nil, "")

	if out, err := e.git(t, "commit", "--allow-empty", "-m", "pushed then closed"); err != nil {
		t.Fatalf("commit: %v\n%s", err, out)
	}
	oldOut, err := e.git(t, "rev-parse", "origin/main")
	if err != nil {
		t.Fatalf("rev-parse origin/main: %v\n%s", err, oldOut)
	}
	newOut, err := e.git(t, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v\n%s", err, newOut)
	}
	oldID, newID := strings.TrimSpace(oldOut), strings.TrimSpace(newOut)

	pack := exec.Command("git", "pack-objects", "--stdout", "--revs", "-q")
	pack.Dir = e.work
	pack.Stdin = strings.NewReader(newID + "\n^" + oldID + "\n")
	packData, err := pack.Output()
	if err != nil {
		t.Fatalf("pack-objects: %v", err)
	}

	_, signer, fp := generateTestClientKey(t)
	e.backend.addKey(fp, 1)
	client := dialAs(t, e.addr, signer)
	sess, err := client.NewSession()
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		t.Fatalf("stdin: %v", err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout: %v", err)
	}
	if err := sess.Start("git-receive-pack 'alice/demo.git'"); err != nil {
		t.Fatalf("start: %v", err)
	}
	readAdvertisement(t, stdout)

	var req bytes.Buffer
	req.WriteString(pktLine(oldID + " " + newID + " refs/heads/main\x00report-status\n"))
	req.WriteString("0000")
	req.Write(packData)
	if _, err := stdin.Write(req.Bytes()); err != nil {
		t.Fatalf("send push: %v", err)
	}
	_ = stdin.Close()
	// Close the channel without reading the report-status reply.
	_ = sess.Close()

	deadline := time.Now().Add(5 * time.Second)
	for len(e.backend.pushes()) == 0 {
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	if got := e.remoteRef(t, "refs/heads/main"); got != newID {
		t.Fatalf("main = %q after the push, want %s", got, newID)
	}
	if p := e.backend.pushes(); len(p) != 1 || p[0] != 7 {
		t.Fatalf("OnPush calls = %v, want one for repo 7", p)
	}
	if p := e.backend.pusherIDs(); len(p) != 1 || p[0] != 1 {
		t.Fatalf("OnPush pushers = %v, want [1]", p)
	}
}
