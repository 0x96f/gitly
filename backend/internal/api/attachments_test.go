package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"gitly/internal/api"
	"gitly/internal/db"
	"gitly/internal/storage"
)

// fakeStorage is an in-memory storage.Storage that records calls.
type fakeStorage struct {
	mu      sync.Mutex
	objects map[string][]byte
	types   map[string]string
	opens   []string
	deletes []string
	putErr  error
}

func newFakeStorage() *fakeStorage {
	return &fakeStorage{objects: map[string][]byte{}, types: map[string]string{}}
}

func (f *fakeStorage) Put(_ context.Context, key string, data []byte, ct string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.putErr != nil {
		return f.putErr
	}
	f.objects[key] = append([]byte(nil), data...)
	f.types[key] = ct
	return nil
}

func (f *fakeStorage) Open(_ context.Context, key string) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opens = append(f.opens, key)
	data, ok := f.objects[key]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (f *fakeStorage) Delete(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletes = append(f.deletes, key)
	delete(f.objects, key)
	return nil
}

func (f *fakeStorage) List(context.Context, func(string) error) error { return nil }

func (f *fakeStorage) snapshot() (objects int, opens, deletes []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.objects), append([]string(nil), f.opens...), append([]string(nil), f.deletes...)
}

// attachmentEnv builds a server on fake storage with a boss admin and a
// public repo called "files".
func attachmentEnv(t *testing.T, repoPrivate bool) (*testEnv, *apiClient, *fakeStorage) {
	t.Helper()
	fake := newFakeStorage()
	env := newTestEnvOpts(t, false, api.WithStorage(fake))
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")
	resp, data := boss.do(http.MethodPost, "/api/v1/repos", map[string]any{
		"name": "files", "is_private": repoPrivate, "init_readme": false,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create repo: %d %s", resp.StatusCode, data)
	}
	return env, boss, fake
}

func TestAttachmentUploadDownloadThroughStorage(t *testing.T) {
	_, boss, fake := attachmentEnv(t, false)

	resp, data := uploadRawFile(t, boss, "/api/v1/repos/boss/files/attachments", "a.png", validPNGBytes())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload: %d %s", resp.StatusCode, data)
	}
	var up struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(data, &up); err != nil || up.ID == "" {
		t.Fatalf("bad upload response %s: %v", data, err)
	}
	if got := fake.objects[up.ID]; !bytes.Equal(got, validPNGBytes()) {
		t.Fatalf("object %s not stored in fake storage", up.ID)
	}
	if fake.types[up.ID] != "image/png" {
		t.Fatalf("stored content type = %q", fake.types[up.ID])
	}

	resp, body := boss.do(http.MethodGet, "/api/v1/attachments/"+up.ID, nil, nil)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, validPNGBytes()) {
		t.Fatalf("download: %d", resp.StatusCode)
	}
	if resp.Header.Get("Content-Security-Policy") != "sandbox" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing security headers: %v", resp.Header)
	}
}

func TestAttachmentUploadStoragePutFailure(t *testing.T) {
	env, boss, fake := attachmentEnv(t, false)
	fake.putErr = errors.New("disk on fire")

	resp, data := uploadRawFile(t, boss, "/api/v1/repos/boss/files/attachments", "a.png", validPNGBytes())
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("upload: %d %s, want 500", resp.StatusCode, data)
	}
	if n := countAttachmentRows(t, env); n != 0 {
		t.Fatalf("attachment rows = %d, want 0", n)
	}
}

func TestAttachmentDBFailureDeletesObject(t *testing.T) {
	env, boss, fake := attachmentEnv(t, false)
	conn, err := db.Open(env.cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Exec(`DROP TABLE attachments`); err != nil {
		t.Fatal(err)
	}

	resp, data := uploadRawFile(t, boss, "/api/v1/repos/boss/files/attachments", "a.png", validPNGBytes())
	if resp.StatusCode < 500 {
		t.Fatalf("upload: %d %s, want a server error", resp.StatusCode, data)
	}
	objects, _, deletes := fake.snapshot()
	if objects != 0 || len(deletes) != 1 {
		t.Fatalf("objects=%d deletes=%v, want the orphan object deleted", objects, deletes)
	}
}

func countAttachmentRows(t *testing.T, env *testEnv) int {
	t.Helper()
	conn, err := db.Open(env.cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM attachments`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// insertAttachmentRow writes a row straight to the database, so tests can
// plant a hostile storage_path.
func insertAttachmentRow(t *testing.T, env *testEnv, id, storagePath string) {
	t.Helper()
	conn, err := db.Open(env.cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, err = conn.Exec(`INSERT INTO attachments (id, repo_id, uploader_id, filename, content_type, size_bytes, storage_path, created_at)
		VALUES (?, (SELECT id FROM repositories LIMIT 1), (SELECT id FROM users LIMIT 1), 'x.png', 'image/png', 3, ?, ?)`,
		id, storagePath, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		t.Fatalf("insert attachment row: %v", err)
	}
}

func TestAttachmentHostileStoragePathIs404WithoutStorageAccess(t *testing.T) {
	env, boss, fake := attachmentEnv(t, false)
	for i, path := range []string{"../../etc/passwd", "/etc/passwd", "a/b", `..\x`, ".hidden", ""} {
		id := "hostile-" + string(rune('a'+i))
		insertAttachmentRow(t, env, id, path)
		resp, body := boss.do(http.MethodGet, "/api/v1/attachments/"+id, nil, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("storage_path %q: status %d %s, want 404", path, resp.StatusCode, body)
		}
	}
	if _, opens, _ := fake.snapshot(); len(opens) != 0 {
		t.Fatalf("storage.Open called for hostile paths: %v", opens)
	}
}

func TestAttachmentMissingObjectIs404(t *testing.T) {
	env, boss, fake := attachmentEnv(t, false)
	insertAttachmentRow(t, env, "gone", "gone-key")
	resp, body := boss.do(http.MethodGet, "/api/v1/attachments/gone", nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status %d %s, want 404", resp.StatusCode, body)
	}
	if _, opens, _ := fake.snapshot(); len(opens) != 1 {
		t.Fatalf("opens = %v, want one", opens)
	}
}

func TestAttachmentPrivateRepoStrangerGets404(t *testing.T) {
	env, boss, fake := attachmentEnv(t, true)
	resp, data := uploadRawFile(t, boss, "/api/v1/repos/boss/files/attachments", "a.png", validPNGBytes())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload: %d %s", resp.StatusCode, data)
	}
	var up struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(data, &up)

	stranger := env.newClient()
	resp, _ = stranger.do(http.MethodGet, "/api/v1/attachments/"+up.ID, nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("anonymous: %d, want 404", resp.StatusCode)
	}
	if _, opens, _ := fake.snapshot(); len(opens) != 0 {
		t.Fatalf("storage opened for an unauthorized request: %v", opens)
	}
}
