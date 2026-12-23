package storage

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"testing"
)

func newLocalT(t *testing.T) (*Local, string, string) {
	t.Helper()
	parent := t.TempDir()
	dir := filepath.Join(parent, "store")
	l, err := NewLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	return l, dir, parent
}

func readAll(t *testing.T, s Storage, key string) string {
	t.Helper()
	r, err := s.Open(context.Background(), key)
	if err != nil {
		t.Fatalf("open %s: %v", key, err)
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestLocalRoundTripAndOverwrite(t *testing.T) {
	l, dir, _ := newLocalT(t)
	ctx := context.Background()
	if err := l.Put(ctx, "k1", []byte("one"), "text/plain"); err != nil {
		t.Fatal(err)
	}
	if got := readAll(t, l, "k1"); got != "one" {
		t.Fatalf("got %q", got)
	}
	if err := l.Put(ctx, "k1", []byte("two"), ""); err != nil {
		t.Fatal(err)
	}
	if got := readAll(t, l, "k1"); got != "two" {
		t.Fatalf("got %q", got)
	}
	fi, err := os.Stat(filepath.Join(dir, "k1"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode().Perm())
	}
	if err := l.Delete(ctx, "k1"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Open(ctx, "k1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestLocalMissing(t *testing.T) {
	l, _, _ := newLocalT(t)
	ctx := context.Background()
	if _, err := l.Open(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if err := l.Delete(ctx, "nope"); err != nil {
		t.Fatalf("delete missing: %v", err)
	}
}

func TestLocalListSkipsJunk(t *testing.T) {
	l, dir, _ := newLocalT(t)
	ctx := context.Background()
	for _, k := range []string{"a", "b"} {
		if err := l.Put(ctx, k, []byte(k), ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "subdir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".tmp-123"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "a"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	var got []string
	if err := l.List(ctx, func(k string) error { got = append(got, k); return nil }); err != nil {
		t.Fatal(err)
	}
	sort.Strings(got)
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("got %v", got)
	}
	stop := errors.New("stop")
	if err := l.List(ctx, func(string) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("want stop, got %v", err)
	}
}

func TestLocalHostileKeys(t *testing.T) {
	l, dir, parent := newLocalT(t)
	ctx := context.Background()
	before := snapshot(t, parent)
	for _, k := range []string{"", ".", "..", "../x", "/etc/passwd", "a/b", `a\b`, ".hidden", "a\x00b", "\xff"} {
		if err := l.Put(ctx, k, []byte("evil"), ""); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("put %q: %v", k, err)
		}
		if _, err := l.Open(ctx, k); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("open %q: %v", k, err)
		}
		if err := l.Delete(ctx, k); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("delete %q: %v", k, err)
		}
	}
	after := snapshot(t, parent)
	if len(before) != len(after) {
		t.Fatalf("tree changed: before %v after %v", before, after)
	}
	if _, err := os.Stat(filepath.Join(dir, "x")); err == nil {
		t.Fatal("unexpected file")
	}
}

func snapshot(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		out = append(out, p)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
