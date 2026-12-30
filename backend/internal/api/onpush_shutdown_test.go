package api_test

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestShutdownStopsBlockedOnPush: once shutdown begins, OnPush stops soon,
// even when the git command that syncs a PR head hangs. The stopped git leaves
// no ref lock behind, and the log says how many PRs were not synced.
func TestShutdownStopsBlockedOnPush(t *testing.T) {
	for _, tc := range []struct {
		name  string
		early bool // shutdown begins before OnPush starts
	}{
		{"shutdown while it runs", false},
		{"shutdown before it starts", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newProtectedPushEnv(t, true)
			transport := p.env.apiSrv.Transport()
			// Long enough for OnPush to reach the PR sync on a slow machine.
			transport.SetOnPushShutdownGrace(2 * time.Second)

			// Two open PRs in app whose head branches are in app too.
			for _, branch := range []string{"feat-1", "feat-2"} {
				runGitCmd(t, p.dir, "checkout", "-q", "-b", branch, "origin/main")
				commitFile(t, p.dir, branch+".txt", 0)
				if out, err := p.push(t, "boss", branch); err != nil {
					t.Fatalf("push %s: %v\n%s", branch, err, out)
				}
				resp, data := p.boss.do(http.MethodPost, "/api/v1/repos/boss/app/pulls",
					map[string]any{"title": branch, "base_branch": "main", "head_branch": branch}, nil)
				expectStatus(t, "open PR", resp, data, http.StatusCreated, "")
			}

			// The hook blocks while git holds the lock of a PR ref. It stops
			// when the test ends, or after about a minute. It is in the repo
			// itself, so the server's own git commands run it.
			files := t.TempDir()
			marker, release := filepath.Join(files, "marker"), filepath.Join(files, "release")
			script := fmt.Sprintf(`#!/bin/sh
[ "$1" = prepared ] || exit 0
grep -q refs/pull/ || exit 0
: >'%s'
i=0
while [ -e '%s' ] && [ ! -e '%s' ] && [ $i -lt 1200 ]; do sleep 0.05; i=$((i+1)); done
`, marker, marker, release)
			repo := p.env.engine.RepoPath(p.appID)
			if err := os.MkdirAll(filepath.Join(repo, "hooks"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(repo, "hooks", "reference-transaction"), []byte(script), 0o700); err != nil {
				t.Fatalf("write hook: %v", err)
			}

			// Move both head branches without the server, so the test itself
			// runs OnPush.
			for _, branch := range []string{"feat-1", "feat-2"} {
				runGitCmd(t, p.dir, "checkout", "-q", branch)
				commitFile(t, p.dir, branch+"-more.txt", 0)
				runGitCmd(t, p.dir, "push", "-q", repo, branch)
			}

			logs := captureLog(t)
			if tc.early {
				p.env.apiSrv.BeginShutdown()
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				transport.OnPush(context.Background(), p.appID, p.bossID)
			}()
			// Runs before the database closes, so a failed test ends too.
			t.Cleanup(func() {
				_ = os.WriteFile(release, nil, 0o600)
				<-done
			})

			deadline := time.Now().Add(15 * time.Second)
			for {
				if _, err := os.Stat(marker); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("the hook did not start, log:\n%s", logs.String())
				}
				time.Sleep(10 * time.Millisecond)
			}
			if !tc.early {
				if len(repoLocks(t, p)) == 0 {
					t.Fatal("git holds no lock while the hook blocks, so this test checks nothing")
				}
				p.env.apiSrv.BeginShutdown()
			}

			// Well below the normal 30 seconds of OnPush.
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("OnPush still runs after shutdown began")
			}
			if locks := repoLocks(t, p); len(locks) != 0 {
				t.Fatalf("lock files left behind: %v", locks)
			}
			want := fmt.Sprintf("post-push: repo %d: stopped early, 2 of 2 open PRs not synced", p.appID)
			if got := logs.String(); strings.Count(got, "post-push:") != 1 || !strings.Contains(got, want) {
				t.Fatalf("log = %q, want one post-push line with %q", got, want)
			}
		})
	}
}
