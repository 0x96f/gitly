package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"gitly/internal/store"
)

// stateRaceRounds is how often each race runs. database/sql picks waiters at
// random, so one round may not hit the order that matters.
const stateRaceRounds = 20

// raceOnConn runs a and b at the same time and returns their errors. The pool
// has one connection. raceOnConn holds it until both operations wait for it,
// so when the first one gives it back between two statements, the other one
// gets it.
func raceOnConn(t *testing.T, conn *sql.DB, a, b func(context.Context) error) (errA, errB error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	held, err := conn.Conn(ctx)
	if err != nil {
		t.Fatalf("hold connection: %v", err)
	}
	// Closing twice is harmless. This covers the early t.Fatal below.
	defer held.Close()

	before := conn.Stats().WaitCount
	doneA, doneB := make(chan error, 1), make(chan error, 1)
	go func() { doneA <- a(ctx) }()
	go func() { doneB <- b(ctx) }()

	for conn.Stats().WaitCount < before+2 {
		if ctx.Err() != nil {
			t.Fatalf("operations did not queue for the connection: %v", ctx.Err())
		}
		time.Sleep(100 * time.Microsecond)
	}
	if err := held.Close(); err != nil {
		t.Fatalf("release connection: %v", err)
	}
	return <-doneA, <-doneB
}

// newStateRaceRepo creates a repo and returns it with a function that opens a
// fresh PR in it.
func newStateRaceRepo(t *testing.T, st *store.Store) (repo *store.Repo, newPR func(round int) *store.PullRequest) {
	t.Helper()
	ctx := context.Background()
	alice := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	repo, err := st.CreateRepo(ctx, alice.ID, "demo", "", "", false, "main", nil)
	if err != nil {
		t.Fatalf("create repo: %v", err)
	}
	return repo, func(round int) *store.PullRequest {
		t.Helper()
		pr, err := st.CreatePullRequest(ctx, repo.ID, alice.ID, "Original", "", "main",
			repo.ID, fmt.Sprintf("feat-%d", round), "1111111", "2222222", nil, nil)
		if err != nil {
			t.Fatalf("create pr: %v", err)
		}
		return pr
	}
}

func mustGetPR(t *testing.T, st *store.Store, repoID int64, number int) *store.PullRequest {
	t.Helper()
	pr, _, _, _, err := st.GetPullRequest(context.Background(), repoID, number)
	if err != nil {
		t.Fatalf("get pr %d: %v", number, err)
	}
	return pr
}

func TestUpdatePullRequestStateRacingMergeKeepsMerged(t *testing.T) {
	const mergeSHA = "3333333"
	for _, state := range []string{"closed", "open"} {
		t.Run(state, func(t *testing.T) {
			st, conn := newTestStoreWithDB(t)
			repo, newPR := newStateRaceRepo(t, st)

			for round := range stateRaceRounds {
				pr := newPR(round)
				updateErr, mergeErr := raceOnConn(t, conn,
					func(ctx context.Context) error {
						_, err := st.UpdatePullRequest(ctx, repo.ID, pr.Number, strPtr("Changed"), nil, strPtr(state))
						return err
					},
					func(ctx context.Context) error {
						_, _, err := st.MarkPullRequestMerged(ctx, pr.ID, pr.AuthorID, store.PRMergeInput{
							HeadSHA:  "2222222",
							MergeSHA: mergeSHA,
							Strategy: "merge",
						})
						return err
					},
				)
				if mergeErr != nil {
					t.Fatalf("round %d: merge: %v", round, mergeErr)
				}
				got := mustGetPR(t, st, repo.ID, pr.Number)
				if got.State != "merged" || got.MergeCommitSHA == nil || *got.MergeCommitSHA != mergeSHA {
					t.Fatalf("round %d: PR state = %q (merge sha set: %t), want merged with %s; update error = %v",
						round, got.State, got.MergeCommitSHA != nil, mergeSHA, updateErr)
				}
				if !errors.Is(updateErr, store.ErrConflict) {
					t.Fatalf("round %d: update to %q = %v, want ErrConflict", round, state, updateErr)
				}
				if got.Title != "Original" {
					t.Fatalf("round %d: title = %q, but the rejected update must not save it", round, got.Title)
				}
			}
		})
	}
}

func TestUpdatePullRequestCloseRacingReopenKeepsClosedAtInSync(t *testing.T) {
	st, conn := newTestStoreWithDB(t)
	repo, newPR := newStateRaceRepo(t, st)

	for round := range stateRaceRounds {
		pr := newPR(round)
		setState := func(state string) func(context.Context) error {
			return func(ctx context.Context) error {
				_, err := st.UpdatePullRequest(ctx, repo.ID, pr.Number, nil, nil, strPtr(state))
				return err
			}
		}
		if err := setState("closed")(context.Background()); err != nil {
			t.Fatalf("round %d: close before race: %v", round, err)
		}

		closeErr, reopenErr := raceOnConn(t, conn, setState("closed"), setState("open"))
		if closeErr != nil || reopenErr != nil {
			t.Fatalf("round %d: close = %v, reopen = %v, want both to succeed", round, closeErr, reopenErr)
		}

		got := mustGetPR(t, st, repo.ID, pr.Number)
		switch got.State {
		case "closed":
			if got.ClosedAt == nil {
				t.Fatalf("round %d: PR is closed but closed_at is not set", round)
			}
		case "open":
			if got.ClosedAt != nil {
				t.Fatalf("round %d: PR is open but closed_at = %q", round, *got.ClosedAt)
			}
		default:
			t.Fatalf("round %d: state = %q, want open or closed", round, got.State)
		}
	}
}

func TestUpdatePullRequestTitleOnMergedPR(t *testing.T) {
	ctx := context.Background()
	st, _ := newTestStoreWithDB(t)
	repo, newPR := newStateRaceRepo(t, st)
	pr := newPR(0)
	if _, _, err := st.MarkPullRequestMerged(ctx, pr.ID, pr.AuthorID, store.PRMergeInput{
		HeadSHA:  "2222222",
		MergeSHA: "3333333",
		Strategy: "merge",
	}); err != nil {
		t.Fatalf("merge: %v", err)
	}

	got, err := st.UpdatePullRequest(ctx, repo.ID, pr.Number, strPtr("Renamed"), nil, nil)
	if err != nil {
		t.Fatalf("rename merged pr: %v", err)
	}
	if got.Title != "Renamed" || got.State != "merged" {
		t.Fatalf("got title %q, state %q; want Renamed, merged", got.Title, got.State)
	}
}
