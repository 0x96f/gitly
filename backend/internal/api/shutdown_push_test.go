package api_test

import (
	"context"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitly/internal/protect"
)

// TestShutdownStopsBlockedPush: http.Server.Shutdown must not wait its whole
// 15 seconds for a push that hangs in a hook, and the stopped push must leave
// no ref lock behind. The test takes about 5 seconds, because it uses the real
// shutdown grace.
func TestShutdownStopsBlockedPush(t *testing.T) {
	p := newProtectedPushEnv(t, false)
	p.rule(t, protect.Rule{Branch: "main", BlockForcePushes: true})
	before := p.ref(t, "refs/heads/main")

	// The hook blocks while git holds the ref locks. It stops when the test
	// ends, or after about a minute.
	files := t.TempDir()
	marker, release := filepath.Join(files, "marker"), filepath.Join(files, "release")
	script := fmt.Sprintf(`#!/bin/sh
[ "$1" = prepared ] || exit 0
: >'%s'
i=0
while [ -e '%s' ] && [ ! -e '%s' ] && [ $i -lt 1200 ]; do sleep 0.05; i=$((i+1)); done
`, marker, marker, release)
	if err := os.WriteFile(filepath.Join(p.hooksDir, "reference-transaction"), []byte(script), 0o700); err != nil {
		t.Fatalf("write hook: %v", err)
	}

	// A real http.Server, set up as in cmdServe.
	srv := &http.Server{Handler: p.env.apiSrv.Handler()}
	srv.RegisterOnShutdown(p.env.apiSrv.BeginShutdown)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	commitFile(t, p.dir, "blocked.txt", 0)
	remote := strings.Replace(gitURL(p.env, "boss", p.bossToken, "boss/app"),
		strings.TrimPrefix(p.env.srv.URL, "http://"), ln.Addr().String(), 1)
	type result struct {
		out string
		err error
	}
	pushed := make(chan result, 1)
	go func() {
		out, err := tryGit(t, p.dir, "push", remote, "main")
		pushed <- result{out, err}
	}()
	// Runs before the server is closed, so a failed test ends too.
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })

	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the hook did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(repoLocks(t, p)) == 0 {
		t.Fatal("git holds no lock while the hook blocks, so this test checks nothing")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	start := time.Now()
	err = srv.Shutdown(ctx)
	if took := time.Since(start); err != nil || took > 11*time.Second {
		t.Fatalf("Shutdown took %v and returned %v, want nil well within 15s", took, err)
	}

	if locks := repoLocks(t, p); len(locks) != 0 {
		t.Fatalf("lock files left behind: %v", locks)
	}
	if got := p.ref(t, "refs/heads/main"); got != before {
		t.Fatalf("main = %s after a stopped push, want %s", got, before)
	}
	select {
	case r := <-pushed:
		if r.err == nil {
			t.Fatalf("the client reports success for a stopped push:\n%s", r.out)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the client's push did not end")
	}
}

// repoLocks lists every *.lock file in app on the server.
func repoLocks(t *testing.T, p *protectedPushEnv) []string {
	t.Helper()
	var locks []string
	err := filepath.WalkDir(p.env.engine.RepoPath(p.appID), func(path string, _ fs.DirEntry, err error) error {
		if os.IsNotExist(err) {
			return nil // git removed it while we walked
		}
		if err == nil && strings.HasSuffix(path, ".lock") {
			locks = append(locks, path)
		}
		return err
	})
	if err != nil {
		t.Fatalf("walk repo: %v", err)
	}
	return locks
}
