package store_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"gitly/internal/store"
)

// assigneeFixture is a public repo owned by owner, with writer (write) and
// reader (read) collaborators, an outsider who can read it only because it is
// public, an inactive write collaborator, and an issue and a PR by author
// (no collaborator).
type assigneeFixture struct {
	st                                                *store.Store
	repo                                              *store.Repo
	owner, writer, reader, author, outsider, inactive *store.User
	issue                                             *store.Issue
	pr                                                *store.PullRequest
}

func newAssigneeFixture(t *testing.T, private bool) *assigneeFixture {
	t.Helper()
	ctx := context.Background()
	st := newTestStore(t)
	f := &assigneeFixture{st: st}
	f.owner = mustCreateUser(t, st, "owner", "owner@example.com", "Owner", "user")
	f.writer = mustCreateUser(t, st, "writer", "writer@example.com", "Writer", "user")
	f.reader = mustCreateUser(t, st, "reader", "reader@example.com", "Reader", "user")
	f.author = mustCreateUser(t, st, "author", "author@example.com", "Author", "user")
	f.outsider = mustCreateUser(t, st, "outsider", "outsider@example.com", "Outsider", "user")
	f.inactive = mustCreateUser(t, st, "inactive", "inactive@example.com", "Inactive", "user")

	repo, err := st.CreateRepo(ctx, f.owner.ID, "proj", "", "", private, "main", nil)
	if err != nil {
		t.Fatal(err)
	}
	f.repo = repo
	for u, perm := range map[*store.User]string{f.writer: "write", f.reader: "read", f.inactive: "write"} {
		if _, _, err := st.UpsertCollaborator(ctx, repo.ID, u.ID, perm); err != nil {
			t.Fatal(err)
		}
	}
	if private {
		// On a private repo the author must be able to read it to open items.
		if _, _, err := st.UpsertCollaborator(ctx, repo.ID, f.author.ID, "read"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.UpdateUserAdmin(ctx, f.inactive.ID, nil, boolPtr(false), nil); err != nil {
		t.Fatal(err)
	}
	if f.issue, err = st.CreateIssue(ctx, repo.ID, f.author.ID, "Bug", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if f.pr, err = st.CreatePullRequest(ctx, repo.ID, f.author.ID, "Feat", "", "main", repo.ID, "feat", "1111111", "2222222", nil, nil); err != nil {
		t.Fatal(err)
	}
	return f
}

func assigneeIDs(users []store.User) map[int64]bool {
	out := map[int64]bool{}
	for _, u := range users {
		out[u.ID] = true
	}
	return out
}

func TestCreateIssueRejectsIneligibleAssignees(t *testing.T) {
	f := newAssigneeFixture(t, false)
	ctx := context.Background()
	for name, ids := range map[string][]int64{
		"outsider":    {f.outsider.ID},
		"inactive":    {f.inactive.ID},
		"nonexistent": {999999},
		"mixed":       {f.writer.ID, f.outsider.ID},
	} {
		if _, err := f.st.CreateIssue(ctx, f.repo.ID, f.author.ID, "T", "", nil, ids); !errors.Is(err, store.ErrInvalidInput) {
			t.Fatalf("%s: err = %v, want ErrInvalidInput", name, err)
		}
	}
	iss, err := f.st.CreateIssue(ctx, f.repo.ID, f.author.ID, "T", "", nil, []int64{f.owner.ID, f.writer.ID, f.reader.ID, f.author.ID})
	if err != nil {
		t.Fatalf("eligible assignees: %v", err)
	}
	if len(iss.Assignees) != 4 {
		t.Fatalf("assignees = %+v, want 4", iss.Assignees)
	}
}

func TestCreatePullRequestRejectsIneligibleAssignees(t *testing.T) {
	f := newAssigneeFixture(t, false)
	ctx := context.Background()
	if _, err := f.st.CreatePullRequest(ctx, f.repo.ID, f.author.ID, "T", "", "main", f.repo.ID, "x", "1", "2", nil, []int64{f.outsider.ID}); !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("outsider: err = %v, want ErrInvalidInput", err)
	}
	pr, err := f.st.CreatePullRequest(ctx, f.repo.ID, f.author.ID, "T", "", "main", f.repo.ID, "x", "1", "2", nil, []int64{f.author.ID, f.writer.ID})
	if err != nil || len(pr.Assignees) != 2 {
		t.Fatalf("eligible assignees: %+v, %v", pr, err)
	}
}

func TestSetIssueAssigneesEligibility(t *testing.T) {
	f := newAssigneeFixture(t, false)
	ctx := context.Background()
	for name, ids := range map[string][]int64{
		"outsider": {f.outsider.ID},
		"inactive": {f.inactive.ID},
	} {
		if _, _, err := f.st.SetIssueAssignees(ctx, f.issue.ID, ids); !errors.Is(err, store.ErrInvalidInput) {
			t.Fatalf("%s: err = %v, want ErrInvalidInput", name, err)
		}
	}

	// A commenter becomes eligible.
	if _, err := f.st.CreateIssueComment(ctx, f.issue.ID, f.outsider.ID, "me too"); err != nil {
		t.Fatal(err)
	}
	got, _, err := f.st.SetIssueAssignees(ctx, f.issue.ID, []int64{f.outsider.ID, f.author.ID, f.writer.ID})
	if err != nil || len(got) != 3 {
		t.Fatalf("commenter, author, writer: %+v, %v", got, err)
	}

	// The writer loses access. They may stay and may be removed.
	if err := f.st.RemoveCollaborator(ctx, f.repo.ID, f.writer.ID); err != nil {
		t.Fatal(err)
	}
	if got, _, err = f.st.SetIssueAssignees(ctx, f.issue.ID, []int64{f.outsider.ID, f.writer.ID}); err != nil || len(got) != 2 {
		t.Fatalf("keep ineligible assignee: %+v, %v", got, err)
	}
	if got, _, err = f.st.SetIssueAssignees(ctx, f.issue.ID, []int64{f.outsider.ID}); err != nil || !assigneeIDs(got)[f.outsider.ID] || len(got) != 1 {
		t.Fatalf("remove ineligible assignee: %+v, %v", got, err)
	}
	// Once removed, they cannot be added back.
	if _, _, err := f.st.SetIssueAssignees(ctx, f.issue.ID, []int64{f.writer.ID}); !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("re-add removed collaborator: err = %v, want ErrInvalidInput", err)
	}
}

func TestSetPRAssigneesEligibility(t *testing.T) {
	f := newAssigneeFixture(t, false)
	ctx := context.Background()
	if _, _, err := f.st.SetPRAssignees(ctx, f.pr.ID, []int64{f.outsider.ID}); !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("outsider: err = %v, want ErrInvalidInput", err)
	}
	if _, _, err := f.st.SetPRAssignees(ctx, f.pr.ID, []int64{f.inactive.ID}); !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("inactive: err = %v, want ErrInvalidInput", err)
	}
	// A reviewer counts as a participant.
	if _, _, err := f.st.CreatePRReview(ctx, f.pr.ID, f.outsider.ID, "commented", "looks fine", "", nil); err != nil {
		t.Fatal(err)
	}
	got, _, err := f.st.SetPRAssignees(ctx, f.pr.ID, []int64{f.outsider.ID, f.author.ID, f.owner.ID})
	if err != nil || len(got) != 3 {
		t.Fatalf("participants: %+v, %v", got, err)
	}
}

func TestAssigneesOnPrivateRepoNeedReadAccess(t *testing.T) {
	f := newAssigneeFixture(t, true)
	ctx := context.Background()
	if _, err := f.st.CreateIssueComment(ctx, f.issue.ID, f.reader.ID, "note"); err != nil {
		t.Fatal(err)
	}
	// The commenter loses access to the private repo, so they are no longer
	// eligible even though they commented.
	if err := f.st.RemoveCollaborator(ctx, f.repo.ID, f.reader.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.st.SetIssueAssignees(ctx, f.issue.ID, []int64{f.reader.ID}); !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("former collaborator: err = %v, want ErrInvalidInput", err)
	}
}

func TestAssigneesCappedAtTen(t *testing.T) {
	f := newAssigneeFixture(t, false)
	ctx := context.Background()
	ids := []int64{}
	for i := 0; i < 11; i++ {
		u := mustCreateUser(t, f.st, fmt.Sprintf("collab%d", i), fmt.Sprintf("c%d@example.com", i), "C", "user")
		if _, _, err := f.st.UpsertCollaborator(ctx, f.repo.ID, u.ID, "read"); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, u.ID)
	}
	if _, _, err := f.st.SetIssueAssignees(ctx, f.issue.ID, ids); !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("issue 11 assignees: err = %v, want ErrInvalidInput", err)
	}
	if _, _, err := f.st.SetPRAssignees(ctx, f.pr.ID, ids); !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("pr 11 assignees: err = %v, want ErrInvalidInput", err)
	}
	if _, err := f.st.CreateIssue(ctx, f.repo.ID, f.owner.ID, "T", "", nil, ids); !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("create issue 11 assignees: err = %v, want ErrInvalidInput", err)
	}
	if got, _, err := f.st.SetIssueAssignees(ctx, f.issue.ID, ids[:10]); err != nil || len(got) != 10 {
		t.Fatalf("10 assignees: %d, %v", len(got), err)
	}
}

func TestSetPRReviewersRequestableRules(t *testing.T) {
	f := newAssigneeFixture(t, false)
	ctx := context.Background()
	// Make the author a writer and allow author review: the author still
	// cannot be requested.
	if _, _, err := f.st.UpsertCollaborator(ctx, f.repo.ID, f.author.ID, "write"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.UpdateRepo(ctx, f.repo.ID, nil, nil, nil, nil, nil, store.ApprovalSettingsUpdate{AllowAuthorReview: boolPtr(true)}); err != nil {
		t.Fatal(err)
	}
	for name, ids := range map[string][]int64{
		"author":   {f.author.ID},
		"inactive": {f.inactive.ID},
		"outsider": {f.outsider.ID},
		"reader":   {f.reader.ID},
	} {
		if _, _, err := f.st.SetPRReviewers(ctx, f.repo.ID, f.pr.ID, ids, f.owner.ID); !errors.Is(err, store.ErrInvalidInput) {
			t.Fatalf("%s: err = %v, want ErrInvalidInput", name, err)
		}
	}
	revs, _, err := f.st.SetPRReviewers(ctx, f.repo.ID, f.pr.ID, []int64{f.writer.ID, f.owner.ID}, f.owner.ID)
	if err != nil || len(revs) != 2 {
		t.Fatalf("writer and owner: %+v, %v", revs, err)
	}
}

func addedIDsOf(users []store.User) []int64 {
	ids := []int64{}
	for _, u := range users {
		ids = append(ids, u.ID)
	}
	return ids
}

func TestSetAssigneesReportsOnlyNewlyAdded(t *testing.T) {
	f := newAssigneeFixture(t, false)
	ctx := context.Background()
	type setter func(ids []int64) ([]store.User, []store.User, error)
	for name, set := range map[string]setter{
		"issue": func(ids []int64) ([]store.User, []store.User, error) {
			return f.st.SetIssueAssignees(ctx, f.issue.ID, ids)
		},
		"pr": func(ids []int64) ([]store.User, []store.User, error) {
			return f.st.SetPRAssignees(ctx, f.pr.ID, ids)
		},
	} {
		// First save: everyone is new, in request order, with email.
		_, added, err := set([]int64{f.writer.ID, f.author.ID})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := addedIDsOf(added); len(got) != 2 || got[0] != f.writer.ID || got[1] != f.author.ID {
			t.Fatalf("%s: first added = %v", name, got)
		}
		if added[0].Email != "writer@example.com" || !added[0].IsActive {
			t.Fatalf("%s: added user missing email/active: %+v", name, added[0])
		}

		// Same set again: nothing new, and added is non-nil.
		_, added, err = set([]int64{f.writer.ID, f.author.ID})
		if err != nil || added == nil || len(added) != 0 {
			t.Fatalf("%s: resave added = %#v, %v", name, added, err)
		}

		// Keep one, drop one, add the owner: only the owner is new.
		got, added, err := set([]int64{f.writer.ID, f.owner.ID})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if ids := addedIDsOf(added); len(ids) != 1 || ids[0] != f.owner.ID {
			t.Fatalf("%s: added = %v, want only owner", name, ids)
		}
		if len(got) != 2 {
			t.Fatalf("%s: assignees = %+v", name, got)
		}

		// Removing users reports nothing, and removed users never appear.
		_, added, err = set([]int64{f.owner.ID})
		if err != nil || len(added) != 0 {
			t.Fatalf("%s: removal added = %+v, %v", name, added, err)
		}
	}
}

func TestUpsertCollaboratorReportsCreated(t *testing.T) {
	f := newAssigneeFixture(t, false)
	ctx := context.Background()
	_, created, err := f.st.UpsertCollaborator(ctx, f.repo.ID, f.outsider.ID, "read")
	if err != nil || !created {
		t.Fatalf("first add: created=%v, err=%v", created, err)
	}
	c, created, err := f.st.UpsertCollaborator(ctx, f.repo.ID, f.outsider.ID, "write")
	if err != nil || created {
		t.Fatalf("permission change: created=%v, err=%v", created, err)
	}
	if c.Permission != "write" {
		t.Fatalf("permission = %q, want write", c.Permission)
	}
	if err := f.st.RemoveCollaborator(ctx, f.repo.ID, f.outsider.ID); err != nil {
		t.Fatal(err)
	}
	c, created, err = f.st.UpsertCollaborator(ctx, f.repo.ID, f.outsider.ID, "read")
	if err != nil || !created || c.Permission != "read" {
		t.Fatalf("re-add: created=%v, perm=%v, err=%v", created, c, err)
	}
}
