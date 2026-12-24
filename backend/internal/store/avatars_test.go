package store_test

import (
	"context"
	"errors"
	"testing"

	"gitly/internal/store"
)

func TestSetUserAvatarKey(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")

	old, err := st.SetUserAvatarKey(ctx, u.ID, "key1")
	if err != nil || old != "" {
		t.Fatalf("first set: old=%q err=%v", old, err)
	}
	got, err := st.GetUserByID(ctx, u.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if got.AvatarKey != "key1" || got.AvatarURL != "/api/v1/avatars/key1" {
		t.Fatalf("avatar = %q %q", got.AvatarKey, got.AvatarURL)
	}
	if ok, err := st.UserAvatarExists(ctx, "key1"); err != nil || !ok {
		t.Fatalf("exists key1 = %v, %v", ok, err)
	}

	old, err = st.SetUserAvatarKey(ctx, u.ID, "key2")
	if err != nil || old != "key1" {
		t.Fatalf("replace: old=%q err=%v", old, err)
	}
	if ok, _ := st.UserAvatarExists(ctx, "key1"); ok {
		t.Fatal("key1 should no longer exist")
	}

	old, err = st.SetUserAvatarKey(ctx, u.ID, "")
	if err != nil || old != "key2" {
		t.Fatalf("clear: old=%q err=%v", old, err)
	}
	got, _ = st.GetUserByID(ctx, u.ID, false)
	if got.AvatarKey != "" || got.AvatarURL != "" {
		t.Fatalf("avatar not cleared: %q %q", got.AvatarKey, got.AvatarURL)
	}
	if ok, err := st.UserAvatarExists(ctx, ""); err != nil || ok {
		t.Fatalf("empty key exists = %v, %v", ok, err)
	}
}

func TestSetUserAvatarKeyUnknownUser(t *testing.T) {
	st := newTestStore(t)
	if _, err := st.SetUserAvatarKey(context.Background(), 9999, "k"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestIssueAuthorCarriesAvatar(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	author := mustCreateUser(t, st, "author", "author@example.com", "Author", "user")
	repo, err := st.CreateRepo(ctx, author.ID, "proj", "", "", false, "main", nil)
	if err != nil {
		t.Fatal(err)
	}
	issue, err := st.CreateIssue(ctx, repo.ID, author.ID, "Bug", "", nil, []int64{author.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateIssueComment(ctx, issue.ID, author.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetUserAvatarKey(ctx, author.ID, "abc"); err != nil {
		t.Fatal(err)
	}
	const want = "/api/v1/avatars/abc"

	got, comments, err := st.GetIssue(ctx, repo.ID, issue.Number)
	if err != nil {
		t.Fatal(err)
	}
	if got.Author.AvatarURL != want {
		t.Fatalf("issue author avatar = %q", got.Author.AvatarURL)
	}
	if len(got.Assignees) != 1 || got.Assignees[0].AvatarURL != want {
		t.Fatalf("assignees = %+v", got.Assignees)
	}
	if len(comments) != 1 || comments[0].Author.AvatarURL != want {
		t.Fatalf("comment author avatar missing: %+v", comments)
	}
}
