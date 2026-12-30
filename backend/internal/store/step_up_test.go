package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"gitly/internal/store"
)

func addSession(t *testing.T, st *store.Store, userID int64, hash string) {
	t.Helper()
	if _, err := st.CreateSession(context.Background(), userID, hash, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
}

func hasSession(t *testing.T, st *store.Store, hash string) bool {
	t.Helper()
	_, err := st.GetSessionUser(context.Background(), hash)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	return err == nil
}

// Turning one method on ends a setup of the other that started before it.
// That setup was allowed without proof of the new method.
func TestTwoFactorEnableEndsOlderSetups(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	future := time.Now().Add(10 * time.Minute)

	if err := st.SetPendingTOTP(ctx, u.ID, []byte("old"), future); err != nil {
		t.Fatal(err)
	}
	if err := st.SetEmailTwoFactor(ctx, u.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetPendingTOTP(ctx, u.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("pending secret survived email being turned on: %v", err)
	}
	if err := st.EnableTOTP(ctx, u.ID, []byte("old"), 1, nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("EnableTOTP with the old secret: %v", err)
	}

	// Turning email off keeps a pending secret.
	if err := st.SetPendingTOTP(ctx, u.ID, []byte("new"), future); err != nil {
		t.Fatal(err)
	}
	if err := st.SetEmailTwoFactor(ctx, u.ID, false); err != nil {
		t.Fatal(err)
	}
	if got, err := st.GetPendingTOTP(ctx, u.ID); err != nil || string(got) != "new" {
		t.Fatalf("pending after email off: %q %v", got, err)
	}

	for purpose, hash := range map[string]string{store.ChallengeEmailEnroll: "enroll", store.ChallengeLogin: "login"} {
		if err := st.CreateTwoFactorChallenge(ctx, u.ID, purpose, hash, future); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.EnableTOTP(ctx, u.ID, []byte("new"), 1, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetTwoFactorChallenge(ctx, "enroll", 5); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("email enrollment survived TOTP being turned on: %v", err)
	}
	if _, err := st.GetTwoFactorChallenge(ctx, "login", 5); err != nil {
		t.Fatalf("login challenge: %v", err)
	}
}

func TestConfirmSessionRotatesToken(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	addSession(t, st, u.ID, "old")
	addSession(t, st, u.ID, "other")
	expiry := func(hash string) (v string) {
		if err := st.DB().QueryRow(`SELECT expires_at FROM sessions WHERE token_hash = ?`, hash).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := expiry("old")
	confirmed := func(hash string) bool {
		ok, err := st.SessionConfirmed(ctx, hash)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if confirmed("old") || confirmed("") || confirmed("nope") {
		t.Fatal("a session is confirmed from the start")
	}
	if err := st.ConfirmSession(ctx, "old", "new", time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if hasSession(t, st, "old") || !hasSession(t, st, "new") || !confirmed("new") || confirmed("old") || confirmed("other") {
		t.Fatal("the token was not replaced, or the wrong session is confirmed")
	}
	if got := expiry("new"); got != before {
		t.Fatalf("expires_at moved from %s to %s", before, got)
	}
	// Only one of two parallel confirmations can win.
	if err := st.ConfirmSession(ctx, "old", "third", time.Now().Add(time.Minute)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second confirm: %v, want ErrNotFound", err)
	}
	if err := st.ConfirmSession(ctx, "other", "late", time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if confirmed("late") {
		t.Fatal("an expired confirmation counts")
	}
}

func TestUpdateUserAdminPromotionSignsOut(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	admin, user, name := "admin", "user", "New Name"
	update := func(role, displayName *string) {
		t.Helper()
		if _, err := st.UpdateUserAdmin(ctx, u.ID, role, nil, displayName); err != nil {
			t.Fatal(err)
		}
	}
	addSession(t, st, u.ID, "s1")
	update(&user, &name)
	if !hasSession(t, st, "s1") {
		t.Fatal("an update without promotion signed the user out")
	}
	update(&admin, nil)
	if hasSession(t, st, "s1") {
		t.Fatal("promotion kept a session made without a second factor")
	}
	addSession(t, st, u.ID, "s2")
	update(&admin, &name)
	if !hasSession(t, st, "s2") {
		t.Fatal("an admin who stays admin was signed out")
	}
	if _, err := st.UpdateUserAdmin(ctx, 9999, &admin, nil, nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown user: %v", err)
	}
}

func TestSetUserEmail(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	bob := mustCreateUser(t, st, "bob", "bob@example.com", "Bob", "user")
	future := time.Now().Add(time.Hour)
	addSession(t, st, u.ID, "alice")
	addSession(t, st, bob.ID, "bob")
	for id, hash := range map[int64]string{u.ID: "alice-link", bob.ID: "bob-link"} {
		if _, err := st.CreateAuthToken(ctx, id, store.AuthTokenReset, hash, future); err != nil {
			t.Fatal(err)
		}
	}
	for hash, id := range map[string]int64{"alice-ch": u.ID, "bob-ch": bob.ID} {
		if err := st.CreateTwoFactorChallenge(ctx, id, store.ChallengeStepUp, hash, future); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 5; i++ {
			if _, err := st.ReserveChallengeAttempt(ctx, hash, 6); err != nil {
				t.Fatal(err)
			}
		}
	}

	// Refused values change nothing.
	for _, bad := range []string{"", "  ", "no-at-sign"} {
		if _, err := st.SetUserEmail(ctx, u.ID, bad); !errors.Is(err, store.ErrInvalidInput) {
			t.Fatalf("email %q: %v, want ErrInvalidInput", bad, err)
		}
	}
	if _, err := st.SetUserEmail(ctx, u.ID, "BOB@example.com"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate: %v, want ErrConflict", err)
	}
	if _, err := st.SetUserEmail(ctx, 9999, "x@example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown user: %v, want ErrNotFound", err)
	}
	if !hasSession(t, st, "alice") {
		t.Fatal("a refused change signed the user out")
	}

	got, err := st.SetUserEmail(ctx, u.ID, " New@Example.com ")
	if err != nil || got.Email != "new@example.com" {
		t.Fatalf("SetUserEmail = %+v, %v", got, err)
	}
	if hasSession(t, st, "alice") || !hasSession(t, st, "bob") {
		t.Fatal("sessions: want alice signed out and bob kept")
	}
	if _, err := st.ClaimAuthToken(ctx, "alice-link", "t1", future); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("old link still works: %v", err)
	}
	if _, err := st.ClaimAuthToken(ctx, "bob-link", "t2", future); err != nil {
		t.Fatalf("bob's link: %v", err)
	}
	if _, err := st.GetTwoFactorChallenge(ctx, "alice-ch", 6); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("old challenge still works: %v", err)
	}
	if _, err := st.GetTwoFactorChallenge(ctx, "bob-ch", 6); err != nil {
		t.Fatalf("bob's challenge: %v", err)
	}
	// The five failures still count, so five more reach the limit.
	for i := 0; i < 2; i++ {
		if err := st.CreateTwoFactorChallenge(ctx, u.ID, store.ChallengeLogin, "again"+string(rune('0'+i)), future); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 5; i++ {
		if _, err := st.ReserveChallengeAttempt(ctx, "again0", 5); err != nil {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if _, err := st.ReserveChallengeAttempt(ctx, "again1", 5); !errors.Is(err, store.ErrTooManyAttempts) {
		t.Fatalf("after the email change: %v, want ErrTooManyAttempts", err)
	}
}
