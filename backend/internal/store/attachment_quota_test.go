package store_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"gitly/internal/store"
)

func TestCreateAttachmentWithinQuota(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	alice := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	bob := mustCreateUser(t, st, "bob", "bob@example.com", "Bob", "user")
	repo, err := st.CreateRepo(ctx, alice.ID, "docs", "", "", false, "main", nil)
	if err != nil {
		t.Fatalf("create repo: %v", err)
	}

	add := func(id string, uploader, size, quota int64) error {
		_, err := st.CreateAttachmentWithinQuota(ctx, id, repo.ID, uploader, "f.txt", "text/plain", size, id, quota)
		return err
	}

	if err := add("a1", alice.ID, 600, 1000); err != nil {
		t.Fatalf("first: %v", err)
	}
	if err := add("a2", alice.ID, 400, 1000); err != nil {
		t.Fatalf("fill to exactly the quota: %v", err)
	}
	if err := add("a3", alice.ID, 1, 1000); !errors.Is(err, store.ErrQuotaExceeded) {
		t.Fatalf("over quota: got %v, want ErrQuotaExceeded", err)
	}
	if _, err := st.GetAttachment(ctx, "a3"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("refused attachment row exists: %v", err)
	}
	used, err := st.AttachmentBytesByUploader(ctx, alice.ID)
	if err != nil || used != 1000 {
		t.Fatalf("alice usage = %d, %v; want 1000", used, err)
	}

	// Per user: bob starts at zero.
	if used, err := st.AttachmentBytesByUploader(ctx, bob.ID); err != nil || used != 0 {
		t.Fatalf("bob usage = %d, %v; want 0", used, err)
	}
	if err := add("b1", bob.ID, 1000, 1000); err != nil {
		t.Fatalf("bob upload: %v", err)
	}

	// Quota 0 means unlimited.
	if err := add("a4", alice.ID, 1<<40, 0); err != nil {
		t.Fatalf("unlimited: %v", err)
	}
}

func TestListRepoAttachmentKeys(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	alice := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	docs, err := st.CreateRepo(ctx, alice.ID, "docs", "", "", false, "main", nil)
	if err != nil {
		t.Fatalf("create repo: %v", err)
	}
	other, err := st.CreateRepo(ctx, alice.ID, "other", "", "", false, "main", nil)
	if err != nil {
		t.Fatalf("create repo: %v", err)
	}
	for i, repoID := range []int64{docs.ID, docs.ID, other.ID} {
		id := fmt.Sprintf("att-%d", i)
		if _, err := st.CreateAttachment(ctx, id, repoID, alice.ID, "f.txt", "text/plain", 1, "key-"+id); err != nil {
			t.Fatalf("create attachment: %v", err)
		}
	}

	keys, err := st.ListRepoAttachmentKeys(ctx, docs.ID)
	if err != nil {
		t.Fatalf("ListRepoAttachmentKeys: %v", err)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, []string{"key-att-0", "key-att-1"}) {
		t.Fatalf("keys = %v, want [key-att-0 key-att-1]", keys)
	}
}
