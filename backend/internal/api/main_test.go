package api_test

import (
	"context"
	"os"
	"testing"

	"gitly/internal/protect"
)

// TestMain lets the test binary act as the pre-receive hook. Tests install
// a symlink named pre-receive to this binary with protect.InstallHook, and
// git runs it through that symlink, as it runs the gitly binary in
// production.
func TestMain(m *testing.M) {
	if protect.IsHookInvocation(os.Args[0]) {
		os.Exit(protect.RunPreReceive(context.Background(), os.Stdin, os.Stderr, os.Getenv))
	}
	os.Exit(m.Run())
}
