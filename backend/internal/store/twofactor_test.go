package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gitly/internal/store"
)

func setupTwoFactorUser(t *testing.T, name string) (*store.Store, *store.User) {
	t.Helper()
	st := newTestStore(t)
	return st, mustCreateUser(t, st, name, name+"@example.com", name, "user")
}

func enableTOTPFor(t *testing.T, st *store.Store, userID, step int64, hashes []string) {
	t.Helper()
	ctx := context.Background()
	if err := st.SetPendingTOTP(ctx, userID, []byte("enc-secret"), time.Now().Add(10*time.Minute)); err != nil {
		t.Fatalf("set pending: %v", err)
	}
	if err := st.EnableTOTP(ctx, userID, []byte("enc-secret"), step, hashes); err != nil {
		t.Fatalf("enable totp: %v", err)
	}
}

func newChallenge(t *testing.T, st *store.Store, userID int64, hash string) {
	t.Helper()
	if err := st.CreateTwoFactorChallenge(context.Background(), userID, store.ChallengeLogin, hash, time.Now().Add(5*time.Minute)); err != nil {
		t.Fatalf("create challenge: %v", err)
	}
}

func TestTwoFactorStatusDefaultsOff(t *testing.T) {
	st, u := setupTwoFactorUser(t, "alice")
	got, err := st.GetTwoFactorStatus(context.Background(), u.ID)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if got.Enabled() || got.TOTPEnabled || got.EmailEnabled || got.RecoveryCodesLeft != 0 {
		t.Fatalf("expected all off, got %+v", got)
	}
}

func TestTwoFactorPendingTOTPExpires(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	if err := st.SetPendingTOTP(ctx, u.ID, []byte("enc"), time.Now().Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got, err := st.GetPendingTOTP(ctx, u.ID); err != nil || string(got) != "enc" {
		t.Fatalf("pending: %q %v", got, err)
	}
	past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	if _, err := st.DB().Exec(`UPDATE user_two_factor SET totp_pending_expires_at = ? WHERE user_id = ?`, past, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetPendingTOTP(ctx, u.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound from GetPendingTOTP, got %v", err)
	}
	if err := st.EnableTOTP(ctx, u.ID, []byte("enc"), 5, []string{"h1"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound from EnableTOTP, got %v", err)
	}
	status, _ := st.GetTwoFactorStatus(ctx, u.ID)
	if status.TOTPEnabled || status.RecoveryCodesLeft != 0 {
		t.Fatalf("expired pending must not enable anything: %+v", status)
	}
}

func TestTwoFactorEnableTOTPWithoutPending(t *testing.T) {
	st, u := setupTwoFactorUser(t, "alice")
	if err := st.EnableTOTP(context.Background(), u.ID, []byte("enc"), 1, []string{"h"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestTwoFactorEnableTOTPReplacesRecoveryCodes(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	enableTOTPFor(t, st, u.ID, 10, []string{"a", "b", "c"})

	status, _ := st.GetTwoFactorStatus(ctx, u.ID)
	if !status.TOTPEnabled || status.EmailEnabled || status.RecoveryCodesLeft != 3 {
		t.Fatalf("unexpected status %+v", status)
	}
	if _, err := st.GetPendingTOTP(ctx, u.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("pending should be cleared, got %v", err)
	}
	if enc, err := st.GetTOTPSecret(ctx, u.ID); err != nil || string(enc) != "enc-secret" {
		t.Fatalf("secret: %q %v", enc, err)
	}

	// Enabling again replaces old codes.
	enableTOTPFor(t, st, u.ID, 11, []string{"x", "y"})
	status, _ = st.GetTwoFactorStatus(ctx, u.ID)
	if status.RecoveryCodesLeft != 2 {
		t.Fatalf("expected 2 codes, got %d", status.RecoveryCodesLeft)
	}
	if ok, _ := st.UseRecoveryCode(ctx, u.ID, "a"); ok {
		t.Fatal("old recovery code should be gone")
	}
	if ok, _ := st.UseRecoveryCode(ctx, u.ID, "x"); !ok {
		t.Fatal("new recovery code should work")
	}
}

func TestTwoFactorGetTOTPSecretNotEnabled(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	if _, err := st.GetTOTPSecret(ctx, u.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	// A pending secret is not an enabled secret.
	if err := st.SetPendingTOTP(ctx, u.ID, []byte("p"), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetTOTPSecret(ctx, u.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("pending secret leaked as enabled: %v", err)
	}
}

func TestTwoFactorAdvanceTOTPStep(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")

	// Not enabled yet: nothing to advance.
	if ok, err := st.AdvanceTOTPStep(ctx, u.ID, 100); err != nil || ok {
		t.Fatalf("not enabled: ok=%v err=%v", ok, err)
	}

	enableTOTPFor(t, st, u.ID, 100, []string{"a"})
	cases := []struct {
		step int64
		want bool
	}{
		{100, false}, // same as enrollment step
		{99, false},  // older
		{101, true},  // newer
		{101, false}, // replay
		{100, false},
		{102, true},
	}
	for _, c := range cases {
		ok, err := st.AdvanceTOTPStep(ctx, u.ID, c.step)
		if err != nil {
			t.Fatalf("step %d: %v", c.step, err)
		}
		if ok != c.want {
			t.Fatalf("step %d: got %v want %v", c.step, ok, c.want)
		}
	}
}

func TestTwoFactorUseRecoveryCodeOnce(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	alice := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	bob := mustCreateUser(t, st, "bob", "bob@example.com", "Bob", "user")
	enableTOTPFor(t, st, alice.ID, 1, []string{"h1", "h2"})
	enableTOTPFor(t, st, bob.ID, 1, []string{"hb"})

	if ok, err := st.UseRecoveryCode(ctx, alice.ID, "hb"); err != nil || ok {
		t.Fatalf("another user's code must fail: ok=%v err=%v", ok, err)
	}
	if ok, err := st.UseRecoveryCode(ctx, alice.ID, "nope"); err != nil || ok {
		t.Fatalf("unknown code must fail: ok=%v err=%v", ok, err)
	}
	if ok, err := st.UseRecoveryCode(ctx, alice.ID, "h1"); err != nil || !ok {
		t.Fatalf("first use: ok=%v err=%v", ok, err)
	}
	if ok, err := st.UseRecoveryCode(ctx, alice.ID, "h1"); err != nil || ok {
		t.Fatalf("second use must fail: ok=%v err=%v", ok, err)
	}
	status, _ := st.GetTwoFactorStatus(ctx, alice.ID)
	if status.RecoveryCodesLeft != 1 {
		t.Fatalf("expected 1 left, got %d", status.RecoveryCodesLeft)
	}
	bobStatus, _ := st.GetTwoFactorStatus(ctx, bob.ID)
	if bobStatus.RecoveryCodesLeft != 1 {
		t.Fatalf("bob's codes affected: %d", bobStatus.RecoveryCodesLeft)
	}
}

func TestTwoFactorReplaceRecoveryCodes(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	enableTOTPFor(t, st, u.ID, 1, []string{"a", "b"})
	if err := st.ReplaceRecoveryCodes(ctx, u.ID, []string{"c"}); err != nil {
		t.Fatal(err)
	}
	if ok, _ := st.UseRecoveryCode(ctx, u.ID, "a"); ok {
		t.Fatal("old code survived replace")
	}
	if ok, _ := st.UseRecoveryCode(ctx, u.ID, "c"); !ok {
		t.Fatal("new code not usable")
	}
}

func TestTwoFactorDisableTOTPClearsCodes(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	enableTOTPFor(t, st, u.ID, 50, []string{"a", "b"})
	if err := st.DisableTOTP(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	status, _ := st.GetTwoFactorStatus(ctx, u.ID)
	if status.TOTPEnabled || status.RecoveryCodesLeft != 0 {
		t.Fatalf("unexpected status %+v", status)
	}
	if _, err := st.GetTOTPSecret(ctx, u.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("secret should be gone: %v", err)
	}
	if ok, _ := st.UseRecoveryCode(ctx, u.ID, "a"); ok {
		t.Fatal("recovery code survived disable")
	}
	if ok, _ := st.AdvanceTOTPStep(ctx, u.ID, 1000); ok {
		t.Fatal("advance must fail when disabled")
	}
}

func TestTwoFactorDisableTOTPKeepsEmail(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	enableTOTPFor(t, st, u.ID, 1, []string{"a"})
	if err := st.SetEmailTwoFactor(ctx, u.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := st.DisableTOTP(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	status, _ := st.GetTwoFactorStatus(ctx, u.ID)
	if !status.EmailEnabled || status.TOTPEnabled {
		t.Fatalf("unexpected status %+v", status)
	}
	if err := st.SetEmailTwoFactor(ctx, u.ID, false); err != nil {
		t.Fatal(err)
	}
	status, _ = st.GetTwoFactorStatus(ctx, u.ID)
	if status.Enabled() {
		t.Fatalf("expected off, got %+v", status)
	}
}

func TestTwoFactorResetClearsEverything(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	u := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	other := mustCreateUser(t, st, "bob", "bob@example.com", "Bob", "user")
	enableTOTPFor(t, st, u.ID, 1, []string{"a"})
	enableTOTPFor(t, st, other.ID, 1, []string{"z"})
	if err := st.SetEmailTwoFactor(ctx, u.ID, true); err != nil {
		t.Fatal(err)
	}
	newChallenge(t, st, u.ID, "chal-alice")
	if _, err := st.CreateSession(ctx, u.ID, "sess-alice", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateSession(ctx, other.ID, "sess-bob", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	if err := st.ResetTwoFactor(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	status, _ := st.GetTwoFactorStatus(ctx, u.ID)
	if status.Enabled() || status.RecoveryCodesLeft != 0 {
		t.Fatalf("not cleared: %+v", status)
	}
	if _, err := st.GetTwoFactorChallenge(ctx, "chal-alice", 5); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("challenge should be gone: %v", err)
	}
	if _, err := st.GetSessionUser(ctx, "sess-alice"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("session should be gone: %v", err)
	}
	if _, err := st.GetSessionUser(ctx, "sess-bob"); err != nil {
		t.Fatalf("other user's session removed: %v", err)
	}
	otherStatus, _ := st.GetTwoFactorStatus(ctx, other.ID)
	if !otherStatus.TOTPEnabled || otherStatus.RecoveryCodesLeft != 1 {
		t.Fatalf("other user affected: %+v", otherStatus)
	}
}

func TestTwoFactorChallengeLifecycle(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	newChallenge(t, st, u.ID, "tok")

	c, err := st.GetTwoFactorChallenge(ctx, "tok", 5)
	if err != nil {
		t.Fatal(err)
	}
	if c.UserID != u.ID || c.Purpose != store.ChallengeLogin || c.Attempts != 0 {
		t.Fatalf("unexpected challenge %+v", c)
	}
	if _, err := st.GetTwoFactorChallenge(ctx, "", 5); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("empty hash: %v", err)
	}
	if _, err := st.GetTwoFactorChallenge(ctx, "other", 5); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown hash: %v", err)
	}
	// Get does not use an attempt.
	c, _ = st.GetTwoFactorChallenge(ctx, "tok", 5)
	if c.Attempts != 0 {
		t.Fatalf("get consumed an attempt: %d", c.Attempts)
	}
}

func TestTwoFactorChallengeRejectsExpired(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	newChallenge(t, st, u.ID, "tok")
	past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	if _, err := st.DB().Exec(`UPDATE two_factor_challenges SET expires_at = ?`, past); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetTwoFactorChallenge(ctx, "tok", 5); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("get expired: %v", err)
	}
	if _, err := st.ReserveChallengeAttempt(ctx, "tok", 5); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("reserve expired: %v", err)
	}
}

func TestTwoFactorChallengeRejectsUsed(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	newChallenge(t, st, u.ID, "tok")
	c, err := st.GetTwoFactorChallenge(ctx, "tok", 5)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ConsumeTwoFactorChallenge(ctx, c.ID); err != nil {
		t.Fatalf("first consume: %v", err)
	}
	if err := st.ConsumeTwoFactorChallenge(ctx, c.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second consume should fail: %v", err)
	}
	if _, err := st.GetTwoFactorChallenge(ctx, "tok", 5); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("get used: %v", err)
	}
	if _, err := st.ReserveChallengeAttempt(ctx, "tok", 5); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("reserve used: %v", err)
	}
	err = st.SetChallengeEmailCode(ctx, c.ID, "hash", time.Now().Add(time.Minute))
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("set email code on used challenge: %v", err)
	}
}

func TestTwoFactorChallengeRejectsInactiveUser(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	newChallenge(t, st, u.ID, "tok")
	if _, err := st.DB().Exec(`UPDATE users SET is_active = 0 WHERE id = ?`, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetTwoFactorChallenge(ctx, "tok", 5); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("get inactive: %v", err)
	}
	if _, err := st.ReserveChallengeAttempt(ctx, "tok", 5); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("reserve inactive: %v", err)
	}
}

func TestTwoFactorChallengeAttemptsLimit(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	newChallenge(t, st, u.ID, "tok")
	for i := 1; i <= 3; i++ {
		c, err := st.ReserveChallengeAttempt(ctx, "tok", 3)
		if err != nil {
			t.Fatalf("reserve %d: %v", i, err)
		}
		if c.Attempts != i {
			t.Fatalf("attempts = %d, want %d", c.Attempts, i)
		}
	}
	if _, err := st.ReserveChallengeAttempt(ctx, "tok", 3); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("4th reserve: %v", err)
	}
	if _, err := st.GetTwoFactorChallenge(ctx, "tok", 3); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("get out of attempts: %v", err)
	}
	if _, err := st.ReserveChallengeAttempt(ctx, "", 3); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("empty hash reserve: %v", err)
	}
}

func TestTwoFactorChallengeReserveConcurrent(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	newChallenge(t, st, u.ID, "tok")

	const workers, max = 20, 5
	var ok, notFound, other atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := st.ReserveChallengeAttempt(ctx, "tok", max)
			switch {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, store.ErrNotFound):
				notFound.Add(1)
			default:
				t.Errorf("unexpected error: %v", err)
				other.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if ok.Load() != max {
		t.Fatalf("successful reserves = %d, want %d (not found %d, other %d)", ok.Load(), max, notFound.Load(), other.Load())
	}
	var attempts int
	if err := st.DB().QueryRow(`SELECT attempts FROM two_factor_challenges WHERE token_hash = 'tok'`).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	if attempts != max {
		t.Fatalf("stored attempts = %d, want %d", attempts, max)
	}
}

func TestTwoFactorChallengeConsumeConcurrent(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	newChallenge(t, st, u.ID, "tok")
	c, err := st.GetTwoFactorChallenge(ctx, "tok", 5)
	if err != nil {
		t.Fatal(err)
	}
	var ok atomic.Int32
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if st.ConsumeTwoFactorChallenge(ctx, c.ID) == nil {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 1 {
		t.Fatalf("consume succeeded %d times, want 1", ok.Load())
	}
}

func TestTwoFactorChallengeEmailCode(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	newChallenge(t, st, u.ID, "tok")
	c, err := st.GetTwoFactorChallenge(ctx, "tok", 5)
	if err != nil {
		t.Fatal(err)
	}
	if c.EmailCodeHash != "" || c.EmailSentAt != "" {
		t.Fatalf("fresh challenge has email code: %+v", c)
	}
	if err := st.SetChallengeEmailCode(ctx, c.ID, "codehash", time.Now().Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	c, _ = st.GetTwoFactorChallenge(ctx, "tok", 5)
	if c.EmailCodeHash != "codehash" || c.EmailSentAt == "" || c.EmailCodeExpiresAt == "" {
		t.Fatalf("email code not stored: %+v", c)
	}
	if err := st.SetChallengeEmailCode(ctx, 99999, "x", time.Now().Add(time.Minute)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown challenge: %v", err)
	}
}

func TestTwoFactorChallengeCreateDeletesExpired(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	newChallenge(t, st, u.ID, "old")
	newChallenge(t, st, u.ID, "recent")
	// "old" expired two days ago and is deleted. "recent" expired an hour
	// ago and stays, because the per-user limit still counts it.
	if _, err := st.DB().Exec(`UPDATE two_factor_challenges SET expires_at = ? WHERE token_hash = 'old'`,
		time.Now().Add(-48*time.Hour).UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`UPDATE two_factor_challenges SET expires_at = ? WHERE token_hash = 'recent'`,
		time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	newChallenge(t, st, u.ID, "new")
	for hash, want := range map[string]int{"old": 0, "recent": 1} {
		var n int
		if err := st.DB().QueryRow(`SELECT COUNT(*) FROM two_factor_challenges WHERE token_hash = ?`, hash).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != want {
			t.Fatalf("%s: %d rows, want %d", hash, n, want)
		}
	}
	if _, err := st.GetTwoFactorChallenge(ctx, "new", 5); err != nil {
		t.Fatalf("new challenge: %v", err)
	}
}

func TestTwoFactorChallengeInvalidPurpose(t *testing.T) {
	st, u := setupTwoFactorUser(t, "alice")
	err := st.CreateTwoFactorChallenge(context.Background(), u.ID, "bogus", "tok", time.Now().Add(time.Minute))
	if err == nil {
		t.Fatal("expected error for unknown purpose")
	}
}

func TestTwoFactorChallengeCreateRefusesReset(t *testing.T) {
	st, u := setupTwoFactorUser(t, "alice")
	err := st.CreateTwoFactorChallenge(context.Background(), u.ID, store.ChallengeReset, "tok", time.Now().Add(time.Minute))
	if !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("reset challenge without a pending password: %v", err)
	}
}

// Hostile: a parallel setup replaced the pending secret after the user
// confirmed a code for the first one. The replaced secret must not turn on.
func TestTwoFactorEnableTOTPOnlyConfirmedSecret(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	exp := time.Now().Add(10 * time.Minute)
	if err := st.SetPendingTOTP(ctx, u.ID, []byte("confirmed"), exp); err != nil {
		t.Fatal(err)
	}
	if err := st.SetPendingTOTP(ctx, u.ID, []byte("replacement"), exp); err != nil {
		t.Fatal(err)
	}
	if err := st.EnableTOTP(ctx, u.ID, []byte("confirmed"), 1, []string{"h"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("enable with a replaced secret: %v", err)
	}
	if status, _ := st.GetTwoFactorStatus(ctx, u.ID); status.TOTPEnabled || status.RecoveryCodesLeft != 0 {
		t.Fatalf("replaced secret turned TOTP on: %+v", status)
	}
	if err := st.EnableTOTP(ctx, u.ID, nil, 1, []string{"h"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("enable with no secret: %v", err)
	}
	if err := st.EnableTOTP(ctx, u.ID, []byte("replacement"), 1, []string{"h"}); err != nil {
		t.Fatalf("enable with the current secret: %v", err)
	}
	if got, err := st.GetTOTPSecret(ctx, u.ID); err != nil || string(got) != "replacement" {
		t.Fatalf("secret = %q, %v", got, err)
	}
}

func TestTwoFactorPerUserFailedCodeLimit(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	bob := mustCreateUser(t, st, "bob", "bob@example.com", "bob", "user")

	// Each challenge allows 3 attempts, but the user may fail only
	// MaxFailedCodesPerUser times across all of them.
	failed := 0
	for i := 0; failed < store.MaxFailedCodesPerUser; i++ {
		tok := fmt.Sprintf("tok%d", i)
		newChallenge(t, st, u.ID, tok)
		for j := 0; j < 3 && failed < store.MaxFailedCodesPerUser; j++ {
			if _, err := st.ReserveChallengeAttempt(ctx, tok, 3); err != nil {
				t.Fatalf("reserve %d: %v", failed, err)
			}
			failed++
		}
	}
	newChallenge(t, st, u.ID, "fresh")
	if _, err := st.ReserveChallengeAttempt(ctx, "fresh", 3); !errors.Is(err, store.ErrTooManyAttempts) {
		t.Fatalf("over the limit: %v", err)
	}
	// The refused attempt was not counted on the challenge.
	if c, err := st.GetTwoFactorChallenge(ctx, "fresh", 3); err != nil || c.Attempts != 0 {
		t.Fatalf("fresh challenge: %+v %v", c, err)
	}
	// A dead challenge is still reported as dead.
	if _, err := st.ReserveChallengeAttempt(ctx, "unknown", 3); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown challenge: %v", err)
	}
	// Another user is not affected.
	newChallenge(t, st, bob.ID, "bobtok")
	if _, err := st.ReserveChallengeAttempt(ctx, "bobtok", 3); err != nil {
		t.Fatalf("other user: %v", err)
	}

	// Failures older than the window no longer count.
	old := time.Now().Add(-store.FailedCodesWindow - time.Minute).UTC().Format(time.RFC3339)
	if _, err := st.DB().Exec(`UPDATE two_factor_challenges SET created_at = ?, expires_at = ? WHERE user_id = ? AND token_hash != 'fresh'`, old, old, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReserveChallengeAttempt(ctx, "fresh", 3); err != nil {
		t.Fatalf("after the window: %v", err)
	}
}

// A challenge lives longer than the window, so the count must follow expiry.
// Failures made late in a challenge must still count for the full window.
func TestTwoFactorPerUserLimitCountsFromExpiry(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	failed := 0
	for i := 0; failed < store.MaxFailedCodesPerUser; i++ {
		tok := fmt.Sprintf("tok%d", i)
		newChallenge(t, st, u.ID, tok)
		for j := 0; j < 3 && failed < store.MaxFailedCodesPerUser; j++ {
			if _, err := st.ReserveChallengeAttempt(ctx, tok, 3); err != nil {
				t.Fatalf("reserve %d: %v", failed, err)
			}
			failed++
		}
	}
	set := func(created, expires time.Duration) {
		t.Helper()
		now := time.Now()
		if _, err := st.DB().Exec(`UPDATE two_factor_challenges SET created_at = ?, expires_at = ? WHERE user_id = ? AND token_hash != 'fresh'`,
			now.Add(-created).UTC().Format(time.RFC3339), now.Add(-expires).UTC().Format(time.RFC3339), u.ID); err != nil {
			t.Fatal(err)
		}
	}
	newChallenge(t, st, u.ID, "fresh")
	// Created over 15 minutes ago, but expired only 6 minutes ago.
	set(store.FailedCodesWindow+time.Minute, 6*time.Minute)
	if _, err := st.ReserveChallengeAttempt(ctx, "fresh", 3); !errors.Is(err, store.ErrTooManyAttempts) {
		t.Fatalf("failures still in the window: %v", err)
	}
	// Expired more than a window ago.
	set(store.FailedCodesWindow+11*time.Minute, store.FailedCodesWindow+time.Minute)
	if _, err := st.ReserveChallengeAttempt(ctx, "fresh", 3); err != nil {
		t.Fatalf("after the window: %v", err)
	}
}

func TestTwoFactorPerUserLimitIgnoresSuccesses(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	// Many correct codes in a row must not lock the user out.
	for i := 0; i < store.MaxFailedCodesPerUser*2; i++ {
		tok := fmt.Sprintf("tok%d", i)
		newChallenge(t, st, u.ID, tok)
		c, err := st.ReserveChallengeAttempt(ctx, tok, 5)
		if err != nil {
			t.Fatalf("reserve %d: %v", i, err)
		}
		if err := st.ConsumeTwoFactorChallenge(ctx, c.ID); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTwoFactorPerUserLimitConcurrent(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	// 6 challenges of 5 attempts allow 30 guesses without the per-user limit.
	const challenges, perChallenge, workers = 6, 5, 60
	for i := range challenges {
		newChallenge(t, st, u.ID, fmt.Sprintf("tok%d", i))
	}
	var ok atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := st.ReserveChallengeAttempt(ctx, fmt.Sprintf("tok%d", i%challenges), perChallenge)
			switch {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, store.ErrTooManyAttempts), errors.Is(err, store.ErrNotFound):
			default:
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if ok.Load() != store.MaxFailedCodesPerUser {
		t.Fatalf("successful reserves = %d, want %d", ok.Load(), store.MaxFailedCodesPerUser)
	}
	var total int
	if err := st.DB().QueryRow(`SELECT SUM(attempts) FROM two_factor_challenges WHERE user_id = ?`, u.ID).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != store.MaxFailedCodesPerUser {
		t.Fatalf("stored attempts = %d, want %d", total, store.MaxFailedCodesPerUser)
	}
}

// claimReset creates and claims a reset link for userID and returns the
// setup ticket hash.
func claimReset(t *testing.T, st *store.Store, userID int64, name string) string {
	t.Helper()
	ctx := context.Background()
	if _, err := st.CreateAuthToken(ctx, userID, store.AuthTokenReset, "link_"+name, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimAuthToken(ctx, "link_"+name, "claim_"+name, time.Now().Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	return "claim_" + name
}

func passwordHashOf(t *testing.T, st *store.Store, userID int64) (string, string) {
	t.Helper()
	u, err := st.GetUserByID(context.Background(), userID, true)
	if err != nil {
		t.Fatal(err)
	}
	return u.PasswordHash, u.DisplayName
}

func countSessions(t *testing.T, st *store.Store, userID int64) int {
	t.Helper()
	var n int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM sessions WHERE user_id = ?`, userID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTwoFactorResetDefersPasswordForTOTP(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	enableTOTPFor(t, st, u.ID, 1, []string{"h"})
	oldHash, oldName := passwordHashOf(t, st, u.ID)
	if _, err := st.CreateSession(ctx, u.ID, "sess", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	claim := claimReset(t, st, u.ID, "a")

	// Without a challenge the claim is refused and stays unused.
	if _, _, err := st.CompleteAuthClaim(ctx, claim, "new_hash", nil); !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("complete without challenge: %v", err)
	}
	res, err := st.CompleteAuthClaimOrChallenge(ctx, claim, "new_hash", strPtr("New Name"),
		store.PendingResetChallenge{TokenHash: "chtok", ExpiresAt: time.Now().Add(10 * time.Minute)})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if !res.Deferred || res.User.ID != u.ID || res.Kind != store.AuthTokenReset {
		t.Fatalf("unexpected result: %+v", res)
	}
	// Nothing but the link changed yet.
	if h, n := passwordHashOf(t, st, u.ID); h != oldHash || n != oldName {
		t.Fatalf("password or name changed before the second factor: %q %q", h, n)
	}
	if countSessions(t, st, u.ID) != 1 {
		t.Fatal("sessions removed before the second factor")
	}
	if _, err := st.CompleteAuthClaimOrChallenge(ctx, claim, "other", nil,
		store.PendingResetChallenge{TokenHash: "chtok2", ExpiresAt: time.Now().Add(10 * time.Minute)}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("link used twice: %v", err)
	}

	c, err := st.GetTwoFactorChallenge(ctx, "chtok", 5)
	if err != nil || c.Purpose != store.ChallengeReset {
		t.Fatalf("reset challenge: %+v %v", c, err)
	}
	// A login challenge cannot apply a password.
	newChallenge(t, st, u.ID, "login")
	lc, _ := st.GetTwoFactorChallenge(ctx, "login", 5)
	if _, err := st.FinishResetChallenge(ctx, lc.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("finish login challenge: %v", err)
	}

	if id, err := st.FinishResetChallenge(ctx, c.ID); err != nil || id != u.ID {
		t.Fatalf("finish: %d %v", id, err)
	}
	if h, n := passwordHashOf(t, st, u.ID); h != "new_hash" || n != "New Name" {
		t.Fatalf("password not applied: %q %q", h, n)
	}
	if countSessions(t, st, u.ID) != 0 {
		t.Fatal("sessions kept after reset")
	}
	var pending sql.NullString
	if err := st.DB().QueryRow(`SELECT pending_password_hash FROM two_factor_challenges WHERE id = ?`, c.ID).Scan(&pending); err != nil || pending.Valid {
		t.Fatalf("pending hash kept after use: %v %v", pending, err)
	}
	if _, err := st.FinishResetChallenge(ctx, c.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("finish twice: %v", err)
	}
}

func TestTwoFactorResetExpiredChallengeKeepsPassword(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	enableTOTPFor(t, st, u.ID, 1, []string{"h"})
	oldHash, _ := passwordHashOf(t, st, u.ID)
	res, err := st.CompleteAuthClaimOrChallenge(ctx, claimReset(t, st, u.ID, "a"), "new_hash", nil,
		store.PendingResetChallenge{TokenHash: "chtok", ExpiresAt: time.Now().Add(10 * time.Minute)})
	if err != nil || !res.Deferred {
		t.Fatalf("complete: %+v %v", res, err)
	}
	c, err := st.GetTwoFactorChallenge(ctx, "chtok", 5)
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	if _, err := st.DB().Exec(`UPDATE two_factor_challenges SET expires_at = ? WHERE id = ?`, past, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.FinishResetChallenge(ctx, c.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("finish expired: %v", err)
	}
	if h, _ := passwordHashOf(t, st, u.ID); h != oldHash {
		t.Fatal("expired reset challenge changed the password")
	}
	// The next cleanup clears the pending hash of the expired challenge.
	newChallenge(t, st, u.ID, "other")
	var pending sql.NullString
	if err := st.DB().QueryRow(`SELECT pending_password_hash FROM two_factor_challenges WHERE id = ?`, c.ID).Scan(&pending); err != nil || pending.Valid {
		t.Fatalf("expired pending hash kept: %v %v", pending, err)
	}
}

func TestTwoFactorResetWithoutTOTPAppliesAtOnce(t *testing.T) {
	ctx := context.Background()
	st, u := setupTwoFactorUser(t, "alice")
	if err := st.SetEmailTwoFactor(ctx, u.ID, true); err != nil {
		t.Fatal(err)
	}
	res, err := st.CompleteAuthClaimOrChallenge(ctx, claimReset(t, st, u.ID, "a"), "new_hash", nil,
		store.PendingResetChallenge{TokenHash: "chtok", ExpiresAt: time.Now().Add(10 * time.Minute)})
	if err != nil || res.Deferred || res.User.PasswordHash != "new_hash" {
		t.Fatalf("email-only reset: %+v %v", res, err)
	}
	if _, err := st.GetTwoFactorChallenge(ctx, "chtok", 5); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("challenge created for a user without TOTP: %v", err)
	}
}
