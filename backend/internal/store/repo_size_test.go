package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"gitly/internal/store"
)

func TestRepoDiskSize(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	alice := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	bob := mustCreateUser(t, st, "bob", "bob@example.com", "Bob", "user")

	mk := func(owner int64, name string) *store.Repo {
		t.Helper()
		r, err := st.CreateRepo(ctx, owner, name, "", "", false, "main", nil)
		if err != nil {
			t.Fatalf("create repo %s: %v", name, err)
		}
		return r
	}
	a1 := mk(alice.ID, "one")
	a2 := mk(alice.ID, "two")
	a3 := mk(alice.ID, "three")
	b1 := mk(bob.ID, "one")

	// New repos start at 0.
	if size, err := st.RepoDiskSize(ctx, a1.ID); err != nil || size != 0 {
		t.Fatalf("new repo size = %d, %v; want 0", size, err)
	}
	if used, err := st.OwnerRepoDiskUsage(ctx, alice.ID, 0); err != nil || used != 0 {
		t.Fatalf("usage with no sizes = %d, %v; want 0", used, err)
	}

	for id, size := range map[int64]int64{a1.ID: 100, a2.ID: 2000, a3.ID: 30000, b1.ID: 1 << 40} {
		if err := st.SetRepoDiskSize(ctx, id, size); err != nil {
			t.Fatalf("set size of %d: %v", id, err)
		}
	}
	if size, err := st.RepoDiskSize(ctx, a2.ID); err != nil || size != 2000 {
		t.Fatalf("size = %d, %v; want 2000", size, err)
	}

	cases := []struct {
		owner, exclude, want int64
	}{
		{alice.ID, 0, 32100},
		{alice.ID, a2.ID, 30100},
		{alice.ID, b1.ID, 32100}, // another user's repo excludes nothing
		{bob.ID, 0, 1 << 40},
		{bob.ID, b1.ID, 0},
		{999, 0, 0}, // unknown owner
	}
	for _, c := range cases {
		got, err := st.OwnerRepoDiskUsage(ctx, c.owner, c.exclude)
		if err != nil || got != c.want {
			t.Errorf("OwnerRepoDiskUsage(%d, %d) = %d, %v; want %d", c.owner, c.exclude, got, err, c.want)
		}
	}

	// A negative size is stored as 0, so it cannot lower an owner's total.
	if err := st.SetRepoDiskSize(ctx, a3.ID, -5); err != nil {
		t.Fatalf("set negative size: %v", err)
	}
	if size, _ := st.RepoDiskSize(ctx, a3.ID); size != 0 {
		t.Fatalf("negative size stored as %d, want 0", size)
	}

	if err := st.SetRepoDiskSize(ctx, 999, 1); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("set size of missing repo = %v, want ErrNotFound", err)
	}
	if _, err := st.RepoDiskSize(ctx, 999); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("size of missing repo = %v, want ErrNotFound", err)
	}

	ids, err := st.ListRepoIDs(ctx)
	if err != nil {
		t.Fatalf("ListRepoIDs: %v", err)
	}
	if want := []int64{a1.ID, a2.ID, a3.ID, b1.ID}; !slices.Equal(ids, want) {
		t.Fatalf("ListRepoIDs = %v, want %v", ids, want)
	}

	// The size stays out of the repo's JSON.
	r, err := st.GetRepoByID(ctx, a2.ID, &alice.ID)
	if err != nil {
		t.Fatalf("get repo: %v", err)
	}
	b, _ := json.Marshal(r)
	if strings.Contains(string(b), "disk_size") {
		t.Fatalf("repo JSON exposes the disk size: %s", b)
	}
}

func TestListRepoIDsEmpty(t *testing.T) {
	st := newTestStore(t)
	ids, err := st.ListRepoIDs(context.Background())
	if err != nil || len(ids) != 0 {
		t.Fatalf("ListRepoIDs on empty db = %v, %v; want none", ids, err)
	}
}

func TestRepoExists(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	alice := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	r, err := st.CreateRepo(ctx, alice.ID, "one", "", "", false, "main", nil)
	if err != nil {
		t.Fatalf("create repo: %v", err)
	}
	if ok, err := st.RepoExists(ctx, r.ID); err != nil || !ok {
		t.Fatalf("RepoExists(live) = %v, %v; want true", ok, err)
	}
	if err := st.DeleteRepo(ctx, r.ID); err != nil {
		t.Fatalf("DeleteRepo: %v", err)
	}
	for _, id := range []int64{r.ID, 0, -1, 1 << 40} {
		if ok, err := st.RepoExists(ctx, id); err != nil || ok {
			t.Fatalf("RepoExists(%d) = %v, %v; want false", id, ok, err)
		}
	}
}
