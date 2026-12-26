package git

import (
	"context"
	"crypto/rand"
	"errors"
	"testing"
)

func TestRepoSize(t *testing.T) {
	ctx := context.Background()
	e := NewEngine(t.TempDir())
	const repoID = 1
	if err := e.InitBare(ctx, repoID, "main"); err != nil {
		t.Fatalf("init: %v", err)
	}

	empty, err := e.RepoSize(ctx, repoID)
	if err != nil {
		t.Fatalf("size of empty repo: %v", err)
	}
	if empty < 0 || empty > 64<<10 {
		t.Fatalf("empty repo size = %d, want a small non-negative number", empty)
	}

	// Random data does not compress, so the object store grows by at
	// least its size.
	blob := make([]byte, 512<<10)
	if _, err := rand.Read(blob); err != nil {
		t.Fatalf("random: %v", err)
	}
	commitFilesToRepo(t, e, repoID, "main", map[string][]byte{"big.bin": blob}, "add big file")

	size, err := e.RepoSize(ctx, repoID)
	if err != nil {
		t.Fatalf("size after push: %v", err)
	}
	if size < int64(len(blob)) || size > int64(len(blob))+1<<20 {
		t.Fatalf("size after pushing %d random bytes = %d", len(blob), size)
	}
	if size%1024 != 0 {
		t.Fatalf("size %d is not a whole number of KiB", size)
	}

	if _, err := e.RepoSize(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("size of missing repo = %v, want ErrNotFound", err)
	}
}

func TestParseCountObjects(t *testing.T) {
	good := []struct {
		in   string
		want int64
	}{
		{"count: 3\nsize: 12\nin-pack: 10\npacks: 1\nsize-pack: 100\nprune-packable: 0\ngarbage: 0\nsize-garbage: 4\n", (12 + 100 + 4) * 1024},
		{"size-pack: 1\n", 1024},
		{"", 0},
		// Unknown fields and lines without a colon are ignored.
		{"warning: garbage found\nsomething\ncount: 99999999999999999999\nsize: 2\n", 2048},
	}
	for _, c := range good {
		got, err := parseCountObjects([]byte(c.in))
		if err != nil || got != c.want {
			t.Errorf("parseCountObjects(%q) = %d, %v; want %d", c.in, got, err, c.want)
		}
	}

	bad := []string{
		"size: -1\n",
		"size: abc\n",
		"size-pack: 1.5\n",
		"size-pack: 9223372036854775807\n", // overflows when converted to bytes
		"size: 9007199254740991\nsize-pack: 9007199254740991\n", // sum overflows
		"size-garbage: 99999999999999999999\n",                  // does not fit in int64
	}
	for _, in := range bad {
		if got, err := parseCountObjects([]byte(in)); err == nil {
			t.Errorf("parseCountObjects(%q) = %d, nil; want an error", in, got)
		}
	}
}
