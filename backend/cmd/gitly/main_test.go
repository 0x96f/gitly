package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitly/internal/config"
	"gitly/internal/storage"
)

func nopLogf(string, ...any) {}

func TestCopyAllObjectsCopiesAndLeavesSourceIntact(t *testing.T) {
	ctx := context.Background()
	src, err := storage.NewLocal(filepath.Join(t.TempDir(), "src"))
	if err != nil {
		t.Fatal(err)
	}
	dst, err := storage.NewLocal(filepath.Join(t.TempDir(), "dst"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]byte{
		"11111111-aaaa": []byte("one"),
		"22222222-bbbb": bytes.Repeat([]byte{0, 1, 2}, 1000),
	}
	for k, v := range want {
		if err := src.Put(ctx, k, v, "x"); err != nil {
			t.Fatal(err)
		}
	}

	n, err := copyAllObjects(ctx, src, dst, nopLogf)
	if err != nil || n != len(want) {
		t.Fatalf("copyAllObjects = %d, %v; want %d, nil", n, err, len(want))
	}
	for k, v := range want {
		for name, st := range map[string]storage.Storage{"dst": dst, "src": src} {
			rc, err := st.Open(ctx, k)
			if err != nil {
				t.Fatalf("%s open %s: %v", name, k, err)
			}
			got, _ := io.ReadAll(rc)
			rc.Close()
			if !bytes.Equal(got, v) {
				t.Fatalf("%s %s content mismatch", name, k)
			}
		}
	}
}

// bigStorage lists one object that streams more bytes than the limit.
type bigStorage struct{ storage.Storage }

func (bigStorage) List(_ context.Context, fn func(string) error) error { return fn("huge") }
func (bigStorage) Open(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(io.LimitReader(zeroReader{}, maxMigrateObjectSize+10)), nil
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestCopyAllObjectsRefusesOversizedObject(t *testing.T) {
	dst, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	n, err := copyAllObjects(context.Background(), bigStorage{}, dst, nopLogf)
	if err == nil || n != 0 {
		t.Fatalf("got n=%d err=%v, want an error and no copies", n, err)
	}
	if err := dst.List(context.Background(), func(string) error { t.Fatal("oversized object was written"); return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestNewAttachmentStorageRejectsUnknownKind(t *testing.T) {
	cfg := config.Config{DataDir: t.TempDir()}
	for _, kind := range []string{"", "gcs", "LOCAL", "../x"} {
		_, err := newAttachmentStorage(context.Background(), cfg, kind)
		if err == nil || !strings.Contains(err.Error(), `"local" and "s3"`) {
			t.Fatalf("kind %q: err = %v, want error listing valid values", kind, err)
		}
	}
	st, err := newAttachmentStorage(context.Background(), cfg, "local")
	if err != nil || st == nil {
		t.Fatalf("local: %v", err)
	}
	if _, err := os.Stat(cfg.AttachmentsDir()); err != nil {
		t.Fatalf("attachments dir not created: %v", err)
	}
}

func TestStorageMigrateRejectsSameAndMissingFlags(t *testing.T) {
	t.Setenv("GITLY_DATA_DIR", t.TempDir())
	err := run([]string{"storage", "migrate", "--from", "local", "--to", "local"})
	if err == nil || !strings.Contains(err.Error(), "must differ") {
		t.Fatalf("same from/to: err = %v", err)
	}
	if err := run([]string{"storage", "migrate", "--from", "local"}); err == nil {
		t.Fatal("missing --to should fail")
	}
	if err := run([]string{"storage", "bogus"}); err == nil {
		t.Fatal("unknown storage subcommand should fail")
	}
	if err := run([]string{"storage", "migrate", "--from", "local", "--to", "gcs"}); err == nil {
		t.Fatal("unknown --to should fail")
	}
}
