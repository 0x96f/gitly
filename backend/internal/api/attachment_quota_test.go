package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"gitly/internal/api"
	"gitly/internal/config"
	"gitly/internal/db"
)

// quotaEnv builds a server on fake storage with the given attachment quota,
// a boss admin, and a public repo called "files".
func quotaEnv(t *testing.T, quota int64) (*testEnv, *apiClient, *fakeStorage) {
	t.Helper()
	fake := newFakeStorage()
	env := newTestEnvCfg(t, false, func(c *config.Config) { c.AttachmentQuota = quota }, api.WithStorage(fake))
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")
	createQuotaRepo(t, boss, "files")
	return env, boss, fake
}

func createQuotaRepo(t *testing.T, c *apiClient, name string) {
	t.Helper()
	resp, data := c.do(http.MethodPost, "/api/v1/repos", map[string]any{
		"name": name, "is_private": false, "init_readme": false,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create repo %s: %d %s", name, resp.StatusCode, data)
	}
}

// textOfSize returns plain text content of exactly n bytes.
func textOfSize(n int) []byte {
	return bytes.Repeat([]byte("a"), n)
}

// uploadText uploads n bytes of plain text and returns the status, body, and
// the new attachment ID (empty unless the upload succeeded).
func uploadText(t *testing.T, c *apiClient, repoPath string, n int) (int, string, string) {
	t.Helper()
	resp, data := uploadRawFile(t, c, "/api/v1/repos/"+repoPath+"/attachments", "notes.txt", textOfSize(n))
	var up struct {
		ID string `json:"id"`
	}
	if resp.StatusCode == http.StatusCreated {
		if err := json.Unmarshal(data, &up); err != nil || up.ID == "" {
			t.Fatalf("bad upload response %s: %v", data, err)
		}
	}
	return resp.StatusCode, string(data), up.ID
}

// attachmentRows reads the attachment row count and byte total of a user
// straight from the database, independent of the store methods under test.
func attachmentRows(t *testing.T, env *testEnv, uploaderID int64) (count, total int64) {
	t.Helper()
	conn, err := db.Open(env.cfg.DBPath())
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer conn.Close()
	if err := conn.QueryRow(
		`SELECT COUNT(*), COALESCE(SUM(size_bytes), 0) FROM attachments WHERE uploader_id = ?`, uploaderID,
	).Scan(&count, &total); err != nil {
		t.Fatalf("count attachments: %v", err)
	}
	return count, total
}

func userID(t *testing.T, env *testEnv, username string) int64 {
	t.Helper()
	u, err := env.store.GetUserByUsername(t.Context(), username, false)
	if err != nil {
		t.Fatalf("GetUserByUsername %s: %v", username, err)
	}
	return u.ID
}

func TestAttachmentQuotaRefusesUploadOverQuota(t *testing.T) {
	const quota = 1000
	env, boss, fake := quotaEnv(t, quota)
	bossID := userID(t, env, "boss")

	for _, n := range []int{600, 399} {
		if status, body, _ := uploadText(t, boss, "boss/files", n); status != http.StatusCreated {
			t.Fatalf("upload %d bytes: %d %s", n, status, body)
		}
	}
	// 999 bytes stored. 2 more would be 1001, over the quota.
	objectsBefore, _, _ := fake.snapshot()
	status, body, _ := uploadText(t, boss, "boss/files", 2)
	if status != http.StatusRequestEntityTooLarge || !strings.Contains(body, "attachment quota exceeded") {
		t.Fatalf("over-quota upload: %d %s, want 413 attachment quota exceeded", status, body)
	}
	if objects, _, _ := fake.snapshot(); objects != objectsBefore {
		t.Fatalf("objects after refused upload = %d, want %d", objects, objectsBefore)
	}
	if count, total := attachmentRows(t, env, bossID); count != 2 || total != 999 {
		t.Fatalf("rows after refused upload = %d (%d bytes), want 2 (999 bytes)", count, total)
	}

	// Exactly filling the quota is allowed.
	if status, body, _ := uploadText(t, boss, "boss/files", 1); status != http.StatusCreated {
		t.Fatalf("upload to exactly the quota: %d %s", status, body)
	}
	if status, _, _ := uploadText(t, boss, "boss/files", 1); status != http.StatusRequestEntityTooLarge {
		t.Fatalf("upload past a full quota: %d, want 413", status)
	}
}

func TestAttachmentQuotaIsPerUser(t *testing.T) {
	const quota = 1000
	env, boss, _ := quotaEnv(t, quota)
	env.createUser("bob", "bob@example.com", "BobPass123!")
	bob := env.newClient()
	bob.login("bob", "BobPass123!")

	if status, body, _ := uploadText(t, boss, "boss/files", 1000); status != http.StatusCreated {
		t.Fatalf("boss fills quota: %d %s", status, body)
	}
	if status, _, _ := uploadText(t, boss, "boss/files", 1); status != http.StatusRequestEntityTooLarge {
		t.Fatalf("boss over quota: %d, want 413", status)
	}
	// Bob uploads to the same public repo. Boss's usage does not count.
	if status, body, _ := uploadText(t, bob, "boss/files", 900); status != http.StatusCreated {
		t.Fatalf("bob upload: %d %s", status, body)
	}
	if status, _, _ := uploadText(t, bob, "boss/files", 101); status != http.StatusRequestEntityTooLarge {
		t.Fatalf("bob over quota: %d, want 413", status)
	}
}

func TestAttachmentQuotaCountsAllRepos(t *testing.T) {
	_, boss, _ := quotaEnv(t, 1000)
	createQuotaRepo(t, boss, "other")
	if status, body, _ := uploadText(t, boss, "boss/files", 700); status != http.StatusCreated {
		t.Fatalf("upload to files: %d %s", status, body)
	}
	if status, _, _ := uploadText(t, boss, "boss/other", 301); status != http.StatusRequestEntityTooLarge {
		t.Fatalf("upload to other repo over the total quota: %d, want 413", status)
	}
}

func TestAttachmentQuotaZeroIsUnlimited(t *testing.T) {
	env, boss, _ := quotaEnv(t, 0)
	const size = 4 << 20 // 4 MiB, three of them is 12 MiB
	for i := 0; i < 3; i++ {
		if status, body, _ := uploadText(t, boss, "boss/files", size); status != http.StatusCreated {
			t.Fatalf("upload %d with no quota: %d %s", i, status, body)
		}
	}
	if count, total := attachmentRows(t, env, userID(t, env, "boss")); count != 3 || total != 3*size {
		t.Fatalf("rows = %d (%d bytes), want 3 (%d bytes)", count, total, 3*size)
	}
}

// Hostile: many parallel uploads near the limit. The check and the insert are
// one atomic SQL statement, so the bound tested is strict: the stored rows never
// exceed the quota at all, and every refused upload leaves no object behind.
func TestAttachmentQuotaParallelUploadsDoNotOvershoot(t *testing.T) {
	const (
		size     = 100
		quota    = 10 * size
		attempts = 30
	)
	env, boss, fake := quotaEnv(t, quota)

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		statuses = map[int]int{}
	)
	start := make(chan struct{})
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			status, _, _ := uploadText(t, boss, "boss/files", size)
			mu.Lock()
			statuses[status]++
			mu.Unlock()
		}()
	}
	close(start)
	wg.Wait()

	if statuses[http.StatusCreated] != quota/size || statuses[http.StatusRequestEntityTooLarge] != attempts-quota/size {
		t.Fatalf("statuses = %v, want %d x 201 and %d x 413", statuses, quota/size, attempts-quota/size)
	}
	count, total := attachmentRows(t, env, userID(t, env, "boss"))
	if total > quota || count != quota/size {
		t.Fatalf("rows = %d (%d bytes), quota is %d bytes", count, total, quota)
	}
	if objects, _, _ := fake.snapshot(); int64(objects) != count {
		t.Fatalf("objects in storage = %d, want %d (one per row)", objects, count)
	}
}

func TestDeleteRepoRemovesItsAttachmentObjects(t *testing.T) {
	_, boss, fake := quotaEnv(t, 0)
	createQuotaRepo(t, boss, "other")

	var filesIDs []string
	for i := 0; i < 2; i++ {
		status, body, id := uploadText(t, boss, "boss/files", 10)
		if status != http.StatusCreated {
			t.Fatalf("upload to files: %d %s", status, body)
		}
		filesIDs = append(filesIDs, id)
	}
	status, body, otherID := uploadText(t, boss, "boss/other", 10)
	if status != http.StatusCreated {
		t.Fatalf("upload to other: %d %s", status, body)
	}

	resp, data := boss.do(http.MethodDelete, "/api/v1/repos/boss/files", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete repo: %d %s", resp.StatusCode, data)
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	for _, id := range filesIDs {
		if _, ok := fake.objects[id]; ok {
			t.Fatalf("object %s of the deleted repo is still in storage", id)
		}
	}
	if _, ok := fake.objects[otherID]; !ok {
		t.Fatalf("object %s of another repo was removed", otherID)
	}
}
