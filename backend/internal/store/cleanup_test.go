package store_test

import (
	"context"
	"database/sql"
	"slices"
	"testing"
	"time"

	"gitly/internal/db"
	"gitly/internal/store"
)

// newTestStoreWithDB is newTestStore that also returns the connection, so a
// test can insert rows in states the store API cannot produce directly.
func newTestStoreWithDB(t *testing.T) (*store.Store, *sql.DB) {
	t.Helper()
	conn, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("open in-memory db: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return store.New(conn), conn
}

func mustExec(t *testing.T, conn *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

// remainingHashes lists the token_hash values left in table, sorted.
func remainingHashes(t *testing.T, conn *sql.DB, table string) []string {
	t.Helper()
	rows, err := conn.Query(`SELECT token_hash FROM ` + table + ` ORDER BY token_hash`)
	if err != nil {
		t.Fatalf("list %s: %v", table, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			t.Fatalf("scan %s: %v", table, err)
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows %s: %v", table, err)
	}
	return out
}

func TestDeleteExpiredAuthRecords(t *testing.T) {
	ctx := context.Background()
	st, conn := newTestStoreWithDB(t)
	u := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	ts := func(d time.Duration) string { return now.Add(d).UTC().Format(time.RFC3339) }
	const day = 24 * time.Hour

	// Sessions. The idle timeout is the default 24h.
	addSession := func(hash string, expires, lastSeen time.Duration) {
		mustExec(t, conn, `INSERT INTO sessions (user_id, token_hash, expires_at, last_seen_at, created_at) VALUES (?, ?, ?, ?, ?)`,
			u.ID, hash, ts(expires), ts(lastSeen), ts(-2*day))
	}
	addSession("s-expired", -time.Hour, -time.Hour)
	addSession("s-expires-now", 0, -time.Hour)
	addSession("s-live", time.Hour, -time.Hour)
	addSession("s-idle", 7*day, -25*time.Hour)
	addSession("s-idle-now", 7*day, -day)
	addSession("s-seen-23h", 7*day, -23*time.Hour)

	// Invite and reset links. Arguments are offsets from now; nil means NULL.
	type tokenRow struct {
		hash, kind               string
		created, expires         time.Duration
		used, claimed, claimExpd *time.Duration
	}
	d := func(v time.Duration) *time.Duration { return &v }
	opt := func(v *time.Duration) any {
		if v == nil {
			return nil
		}
		return ts(*v)
	}
	tokens := []tokenRow{
		{hash: "t-used-old", kind: "invite", created: -3 * day, expires: 4 * day, used: d(-2 * day)},
		{hash: "t-used-recent", kind: "reset", created: -time.Hour, expires: time.Hour, used: d(-30 * time.Minute)},
		{hash: "t-expired-old", kind: "reset", created: -3 * day, expires: -2 * day},
		{hash: "t-expired-recent", kind: "reset", created: -2 * time.Hour, expires: -time.Hour},
		{hash: "t-claim-expired-old", kind: "invite", created: -3 * day, expires: 4 * day, claimed: d(-3 * day), claimExpd: d(-3*day + time.Hour)},
		// Claimed, the link itself expired, but the setup ticket is still
		// live: CompleteAuthClaim would still accept it.
		{hash: "t-claim-live-link-expired", kind: "reset", created: -2 * day, expires: -time.Hour, claimed: d(-90 * time.Minute), claimExpd: d(30 * time.Minute)},
		{hash: "t-live-old", kind: "invite", created: -3 * day, expires: 4 * day},
		{hash: "t-live-recent", kind: "reset", created: -time.Minute, expires: time.Hour},
	}
	for _, tk := range tokens {
		var claimHash any
		if tk.claimed != nil {
			claimHash = "claim-" + tk.hash
		}
		mustExec(t, conn, `
			INSERT INTO invite_tokens (user_id, kind, token_hash, expires_at, used_at, created_at, claimed_at, claim_hash, claim_expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			u.ID, tk.kind, tk.hash, ts(tk.expires), opt(tk.used), ts(tk.created), opt(tk.claimed), claimHash, opt(tk.claimExpd))
	}

	// Two-factor challenges.
	addChallenge := func(hash string, expires time.Duration, pending bool) {
		var pw any
		if pending {
			pw = "$argon2id$pending"
		}
		mustExec(t, conn, `INSERT INTO two_factor_challenges (user_id, token_hash, purpose, attempts, pending_password_hash, expires_at, created_at) VALUES (?, ?, 'reset', 3, ?, ?, ?)`,
			u.ID, hash, pw, ts(expires), ts(expires-10*time.Minute))
	}
	addChallenge("c-expired-old", -2*day, true)
	addChallenge("c-expired-recent", -10*time.Minute, true)
	addChallenge("c-live", 5*time.Minute, true)

	res, err := st.DeleteExpiredAuthRecords(ctx, now)
	if err != nil {
		t.Fatalf("DeleteExpiredAuthRecords: %v", err)
	}

	if got, want := remainingHashes(t, conn, "sessions"), []string{"s-live", "s-seen-23h"}; !slices.Equal(got, want) {
		t.Errorf("sessions left = %v, want %v", got, want)
	}
	wantTokens := []string{"t-claim-live-link-expired", "t-expired-recent", "t-live-old", "t-live-recent", "t-used-recent"}
	if got := remainingHashes(t, conn, "invite_tokens"); !slices.Equal(got, wantTokens) {
		t.Errorf("invite_tokens left = %v, want %v", got, wantTokens)
	}
	if got, want := remainingHashes(t, conn, "two_factor_challenges"), []string{"c-expired-recent", "c-live"}; !slices.Equal(got, want) {
		t.Errorf("challenges left = %v, want %v", got, want)
	}
	if want := (store.AuthCleanupResult{Sessions: 4, AuthTokens: 3, Challenges: 1}); res != want {
		t.Errorf("result = %+v, want %+v", res, want)
	}
	if res.Total() != 8 {
		t.Errorf("Total() = %d, want 8", res.Total())
	}

	// The expired challenge that stays has its pending password cleared;
	// the live one keeps it.
	var pending sql.NullString
	if err := conn.QueryRow(`SELECT pending_password_hash FROM two_factor_challenges WHERE token_hash = 'c-expired-recent'`).Scan(&pending); err != nil {
		t.Fatalf("read challenge: %v", err)
	}
	if pending.Valid {
		t.Errorf("expired challenge still holds a pending password")
	}
	if err := conn.QueryRow(`SELECT pending_password_hash FROM two_factor_challenges WHERE token_hash = 'c-live'`).Scan(&pending); err != nil {
		t.Fatalf("read challenge: %v", err)
	}
	if !pending.Valid {
		t.Errorf("live challenge lost its pending password")
	}

	// The forgot-password cooldown still sees the recent reset links.
	recent, err := st.HasRecentAuthToken(ctx, u.ID, store.AuthTokenReset, now.Add(-day))
	if err != nil || !recent {
		t.Errorf("HasRecentAuthToken after cleanup = %v, %v; want true", recent, err)
	}

	// A second run finds nothing more to delete.
	res, err = st.DeleteExpiredAuthRecords(ctx, now)
	if err != nil || res.Total() != 0 {
		t.Errorf("second run = %+v, %v; want nothing deleted", res, err)
	}
}

func TestDeleteExpiredAuthRecordsUsesIdleTimeout(t *testing.T) {
	ctx := context.Background()
	st, conn := newTestStoreWithDB(t)
	st.SetSessionIdleTimeout(2 * time.Hour)
	u := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	ts := func(d time.Duration) string { return now.Add(d).UTC().Format(time.RFC3339) }
	for hash, lastSeen := range map[string]time.Duration{
		"s-idle-3h":   -3 * time.Hour,
		"s-active-1h": -time.Hour,
	} {
		mustExec(t, conn, `INSERT INTO sessions (user_id, token_hash, expires_at, last_seen_at, created_at) VALUES (?, ?, ?, ?, ?)`,
			u.ID, hash, ts(7*24*time.Hour), ts(lastSeen), ts(-4*time.Hour))
	}

	res, err := st.DeleteExpiredAuthRecords(ctx, now)
	if err != nil {
		t.Fatalf("DeleteExpiredAuthRecords: %v", err)
	}
	if got, want := remainingHashes(t, conn, "sessions"), []string{"s-active-1h"}; !slices.Equal(got, want) {
		t.Errorf("sessions left = %v, want %v", got, want)
	}
	if res.Sessions != 1 {
		t.Errorf("Sessions = %d, want 1", res.Sessions)
	}
}

func TestDeleteAllAuthRecords(t *testing.T) {
	ctx := context.Background()
	st, conn := newTestStoreWithDB(t)
	u := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	soon := time.Now().Add(time.Hour)
	for _, hash := range []string{"s1", "s2"} {
		if _, err := st.CreateSession(ctx, u.ID, hash, soon); err != nil {
			t.Fatal(err)
		}
	}
	// A used link and a usable one both go.
	mustExec(t, conn, `INSERT INTO invite_tokens (user_id, token_hash, expires_at, used_at, created_at) VALUES (?, 'l1', '2999', '2026', '2026'), (?, 'l2', '2999', NULL, '2026')`, u.ID, u.ID)
	if err := st.CreateTwoFactorChallenge(ctx, u.ID, "login", "c1", soon); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreatePAT(ctx, u.ID, "token", "gly_", "p1", nil, nil); err != nil {
		t.Fatal(err)
	}

	res, err := st.DeleteAllAuthRecords(ctx)
	if want := (store.AuthCleanupResult{Sessions: 2, AuthTokens: 2, Challenges: 1}); err != nil || res != want {
		t.Fatalf("result = %+v, %v; want %+v", res, err, want)
	}
	for _, table := range []string{"sessions", "invite_tokens", "two_factor_challenges"} {
		if left := remainingHashes(t, conn, table); len(left) != 0 {
			t.Errorf("%s still has %v", table, left)
		}
	}
	if left := remainingHashes(t, conn, "personal_access_tokens"); !slices.Equal(left, []string{"p1"}) {
		t.Errorf("access tokens = %v", left)
	}
}

// If one table cannot be cleared, the others must keep their rows.
func TestDeleteAllAuthRecordsIsAtomic(t *testing.T) {
	ctx := context.Background()
	st, conn := newTestStoreWithDB(t)
	u := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	if _, err := st.CreateSession(ctx, u.ID, "s1", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateTwoFactorChallenge(ctx, u.ID, "login", "c1", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	mustExec(t, conn, `CREATE TRIGGER stop BEFORE DELETE ON two_factor_challenges BEGIN SELECT RAISE(ABORT, 'no'); END`)
	if res, err := st.DeleteAllAuthRecords(ctx); err == nil || res.Total() != 0 {
		t.Fatalf("result = %+v, %v; want an error", res, err)
	}
	if left := remainingHashes(t, conn, "sessions"); len(left) != 1 {
		t.Errorf("sessions = %v, want the one from before", left)
	}
}

func TestListTOTPSecrets(t *testing.T) {
	ctx := context.Background()
	st, conn := newTestStoreWithDB(t)
	a := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	b := mustCreateUser(t, st, "bob", "bob@example.com", "Bob", "user")
	mustExec(t, conn, `INSERT INTO user_two_factor (user_id, totp_secret, totp_pending_secret, updated_at) VALUES (?, NULL, x'01', 'x'), (?, x'0203', NULL, 'x')`, a.ID, b.ID)
	got, err := st.ListTOTPSecrets(ctx)
	if err != nil || len(got) != 1 || got[0].UserID != b.ID || !slices.Equal(got[0].Ciphertext, []byte{2, 3}) {
		t.Fatalf("secrets = %+v, %v", got, err)
	}
}
