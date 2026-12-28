package store_test

import (
	"context"
	"fmt"
	"testing"

	"gitly/internal/store"
)

func usernames(users []store.User) []string {
	out := make([]string, 0, len(users))
	for _, u := range users {
		out = append(out, u.Username)
	}
	return out
}

func sameNames(got []store.User, want ...string) bool {
	names := usernames(got)
	if len(names) != len(want) {
		return false
	}
	for i := range want {
		if names[i] != want[i] {
			return false
		}
	}
	return true
}

func TestRepoCreatorWatchesAndWatchToggles(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	alice := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	bob := mustCreateUser(t, st, "bob", "bob@example.com", "Bob", "user")

	repo, err := st.CreateRepo(ctx, alice.ID, "proj", "", "", false, "main", nil)
	if err != nil {
		t.Fatalf("CreateRepo: %v", err)
	}
	if !repo.ViewerWatching {
		t.Fatal("creator should watch the new repo")
	}

	// A collaborator does not start watching.
	if _, _, err := st.UpsertCollaborator(ctx, repo.ID, bob.ID, "write"); err != nil {
		t.Fatalf("UpsertCollaborator: %v", err)
	}
	asBob, _ := st.GetRepoByID(ctx, repo.ID, &bob.ID)
	if asBob.ViewerWatching {
		t.Fatal("collaborator should not auto-watch")
	}

	// Watching and unwatching twice are fine.
	for i := 0; i < 2; i++ {
		if err := st.WatchRepo(ctx, bob.ID, repo.ID); err != nil {
			t.Fatalf("WatchRepo: %v", err)
		}
	}
	asBob, _ = st.GetRepoByID(ctx, repo.ID, &bob.ID)
	if !asBob.ViewerWatching {
		t.Fatal("bob should watch after WatchRepo")
	}
	for i := 0; i < 2; i++ {
		if err := st.UnwatchRepo(ctx, bob.ID, repo.ID); err != nil {
			t.Fatalf("UnwatchRepo: %v", err)
		}
	}
	asBob, _ = st.GetRepoByID(ctx, repo.ID, &bob.ID)
	if asBob.ViewerWatching {
		t.Fatal("bob should not watch after UnwatchRepo")
	}

	// A fork is watched by whoever forked it.
	fork, err := st.CreateRepo(ctx, bob.ID, "proj", "", "", false, "main", &repo.ID)
	if err != nil {
		t.Fatalf("fork: %v", err)
	}
	if !fork.ViewerWatching {
		t.Fatal("forker should watch the fork")
	}

	if err := st.WatchRepo(ctx, bob.ID, 99999); err == nil {
		t.Fatal("watching a missing repo should fail")
	}
}

func TestNotificationRecipients(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	owner := mustCreateUser(t, st, "owner", "owner@example.com", "Owner", "user")
	author := mustCreateUser(t, st, "author", "author@example.com", "Author", "user")
	commenter := mustCreateUser(t, st, "commenter", "commenter@example.com", "Commenter", "user")
	assignee := mustCreateUser(t, st, "assignee", "assignee@example.com", "Assignee", "user")
	watcher := mustCreateUser(t, st, "watcher", "watcher@example.com", "Watcher", "user")
	stranger := mustCreateUser(t, st, "stranger", "stranger@example.com", "Stranger", "user")

	repo, err := st.CreateRepo(ctx, owner.ID, "secret", "", "", true, "main", nil)
	if err != nil {
		t.Fatalf("CreateRepo: %v", err)
	}
	for _, u := range []*store.User{author, commenter, assignee, watcher} {
		if _, _, err := st.UpsertCollaborator(ctx, repo.ID, u.ID, "read"); err != nil {
			t.Fatalf("UpsertCollaborator: %v", err)
		}
	}
	if err := st.WatchRepo(ctx, watcher.ID, repo.ID); err != nil {
		t.Fatalf("WatchRepo: %v", err)
	}

	issue, err := st.CreateIssue(ctx, repo.ID, author.ID, "Bug", "", nil, []int64{assignee.ID})
	if err != nil {
		t.Fatalf("CreateIssue: %v", err)
	}
	if _, err := st.CreateIssueComment(ctx, issue.ID, commenter.ID, "me too"); err != nil {
		t.Fatalf("CreateIssueComment: %v", err)
	}

	got, err := st.ListIssueRecipients(ctx, repo.ID, issue.ID, commenter.ID)
	if err != nil {
		t.Fatalf("ListIssueRecipients: %v", err)
	}
	// Owner watches as creator; author and assignee participate; watcher
	// watches. The actor (commenter) and the stranger are left out.
	if !sameNames(got, "owner", "author", "assignee", "watcher") {
		t.Fatalf("recipients = %v", usernames(got))
	}
	for _, u := range got {
		if u.Email == "" {
			t.Fatalf("recipient %s has no email", u.Username)
		}
	}

	// Hostile: a participant who loses access to the private repo gets nothing,
	// and so does a watcher who was removed.
	if err := st.RemoveCollaborator(ctx, repo.ID, author.ID); err != nil {
		t.Fatalf("RemoveCollaborator: %v", err)
	}
	if err := st.RemoveCollaborator(ctx, repo.ID, watcher.ID); err != nil {
		t.Fatalf("RemoveCollaborator: %v", err)
	}
	// A stranger who somehow has a watch row still cannot read the repo.
	if err := st.WatchRepo(ctx, stranger.ID, repo.ID); err != nil {
		t.Fatalf("WatchRepo stranger: %v", err)
	}
	// Inactive users get nothing.
	if _, err := st.UpdateUserAdmin(ctx, assignee.ID, nil, boolPtr(false), nil); err != nil {
		t.Fatalf("deactivate: %v", err)
	}
	got, err = st.ListIssueRecipients(ctx, repo.ID, issue.ID, owner.ID)
	if err != nil {
		t.Fatalf("ListIssueRecipients: %v", err)
	}
	if !sameNames(got, "commenter") {
		t.Fatalf("recipients after access changes = %v", usernames(got))
	}

	// Pull request participants include reviewers.
	pub, err := st.CreateRepo(ctx, owner.ID, "public", "", "", false, "main", nil)
	if err != nil {
		t.Fatalf("CreateRepo public: %v", err)
	}
	pr, err := st.CreatePullRequest(ctx, pub.ID, author.ID, "Feature", "", "main", pub.ID, "feat", "aaa", "bbb", nil, nil)
	if err != nil {
		t.Fatalf("CreatePullRequest: %v", err)
	}
	if _, _, err := st.CreatePRReview(ctx, pr.ID, stranger.ID, "approved", "lgtm", "bbb", nil); err != nil {
		t.Fatalf("CreatePRReview: %v", err)
	}
	got, err = st.ListPRRecipients(ctx, pub.ID, pr.ID, owner.ID)
	if err != nil {
		t.Fatalf("ListPRRecipients: %v", err)
	}
	if !sameNames(got, "author", "stranger") {
		t.Fatalf("PR recipients = %v", usernames(got))
	}
}

func TestPRRecipientsIncludeRequestedReviewers(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	owner := mustCreateUser(t, st, "owner", "owner@example.com", "Owner", "user")
	author := mustCreateUser(t, st, "author", "author@example.com", "Author", "user")
	reviewer := mustCreateUser(t, st, "reviewer", "reviewer@example.com", "Reviewer", "user")

	repo, err := st.CreateRepo(ctx, owner.ID, "secret", "", "", true, "main", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []*store.User{author, reviewer} {
		perm := "read"
		if u == reviewer {
			perm = "write"
		}
		if _, _, err := st.UpsertCollaborator(ctx, repo.ID, u.ID, perm); err != nil {
			t.Fatal(err)
		}
	}
	pr, err := st.CreatePullRequest(ctx, repo.ID, author.ID, "T", "", "main", repo.ID, "feat", "1111111", "2222222", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.SetPRReviewers(ctx, repo.ID, pr.ID, []int64{reviewer.ID}, owner.ID); err != nil {
		t.Fatal(err)
	}
	got, err := st.ListPRRecipients(ctx, repo.ID, pr.ID, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !sameNames(got, "owner", "reviewer") {
		t.Fatalf("recipients = %v", usernames(got))
	}

	// Hostile: a reviewer removed from the private repo gets nothing.
	if err := st.RemoveCollaborator(ctx, repo.ID, reviewer.ID); err != nil {
		t.Fatal(err)
	}
	got, err = st.ListPRRecipients(ctx, repo.ID, pr.ID, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !sameNames(got, "owner") {
		t.Fatalf("recipients after removal = %v", usernames(got))
	}
}

func TestMentionRecipients(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	owner := mustCreateUser(t, st, "owner", "owner@example.com", "Owner", "user")
	collab := mustCreateUser(t, st, "collab", "collab@example.com", "Collab", "user")
	former := mustCreateUser(t, st, "former", "former@example.com", "Former", "user")
	_ = mustCreateUser(t, st, "stranger", "stranger@example.com", "Stranger", "user")
	sleeper := mustCreateUser(t, st, "sleeper", "sleeper@example.com", "Sleeper", "user")

	repo, err := st.CreateRepo(ctx, owner.ID, "secret", "", "", true, "main", nil)
	if err != nil {
		t.Fatalf("CreateRepo: %v", err)
	}
	for _, u := range []*store.User{collab, former, sleeper} {
		if _, _, err := st.UpsertCollaborator(ctx, repo.ID, u.ID, "read"); err != nil {
			t.Fatalf("UpsertCollaborator: %v", err)
		}
	}
	if err := st.RemoveCollaborator(ctx, repo.ID, former.ID); err != nil {
		t.Fatalf("RemoveCollaborator: %v", err)
	}
	if _, err := st.UpdateUserAdmin(ctx, sleeper.ID, nil, boolPtr(false), nil); err != nil {
		t.Fatalf("deactivate: %v", err)
	}

	all := []string{"owner", "collab", "former", "stranger", "sleeper", "nobody"}

	// Hostile: on a private repo, mentioning someone who cannot read it must
	// not reveal anything to them. Only readers come back, and never the
	// actor, inactive users, or unknown names.
	got, err := st.ListMentionRecipients(ctx, repo.ID, owner.ID, all)
	if err != nil {
		t.Fatalf("ListMentionRecipients: %v", err)
	}
	if !sameNames(got, "collab") {
		t.Fatalf("private repo mention recipients = %v", usernames(got))
	}
	for _, u := range got {
		if u.Email == "" || !u.IsActive {
			t.Fatalf("recipient %s: email %q, active %v", u.Username, u.Email, u.IsActive)
		}
	}

	// On a public repo, any active user can be mentioned.
	pub, err := st.CreateRepo(ctx, owner.ID, "public", "", "", false, "main", nil)
	if err != nil {
		t.Fatalf("CreateRepo public: %v", err)
	}
	got, err = st.ListMentionRecipients(ctx, pub.ID, collab.ID, all)
	if err != nil {
		t.Fatalf("ListMentionRecipients public: %v", err)
	}
	if !sameNames(got, "owner", "former", "stranger") {
		t.Fatalf("public repo mention recipients = %v", usernames(got))
	}

	// No names means no query and no recipients.
	got, err = st.ListMentionRecipients(ctx, pub.ID, collab.ID, nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("empty names: %v, %v", usernames(got), err)
	}
}

func TestListActiveUsernames(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	mustCreateUser(t, st, "bob", "bob@example.com", "Bob", "user")
	carol := mustCreateUser(t, st, "carol", "carol@example.com", "Carol", "user")
	mustCreateUser(t, st, "dave", "dave@example.com", "Dave", "user")
	if _, err := st.UpdateUserAdmin(ctx, carol.ID, nil, boolPtr(false), nil); err != nil {
		t.Fatalf("deactivate: %v", err)
	}

	got, err := st.ListActiveUsernames(ctx, []string{"dave", "nobody", "carol", "bob"})
	if err != nil {
		t.Fatalf("ListActiveUsernames: %v", err)
	}
	if fmt.Sprint(got) != "[dave bob]" {
		t.Fatalf("got %v, want [dave bob] in input order", got)
	}

	// Hostile: more names than one query can bind still works. The real
	// users sit at both ends, in different chunks.
	names := []string{"bob"}
	for i := range 1200 {
		names = append(names, fmt.Sprintf("ghost%d", i))
	}
	names = append(names, "dave")
	got, err = st.ListActiveUsernames(ctx, names)
	if err != nil {
		t.Fatalf("ListActiveUsernames many: %v", err)
	}
	if fmt.Sprint(got) != "[bob dave]" {
		t.Fatalf("many names: got %v", got)
	}

	if got, err := st.ListActiveUsernames(ctx, nil); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("no names: %v, %v", got, err)
	}
}
