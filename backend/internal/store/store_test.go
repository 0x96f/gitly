package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"gitly/internal/auth"
	"gitly/internal/db"
	"gitly/internal/store"
)

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	conn, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("open in-memory db: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return store.New(conn)
}

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }
func intPtr(i int) *int       { return &i }
func int64Ptr(i int64) *int64 { return &i }

func mustCreateUser(t *testing.T, st *store.Store, username, email, displayName, role string) *store.User {
	t.Helper()
	pwHash := "$argon2id$v=19$m=65536,t=3,p=4$c2FsdA$aGFzaA"
	u, err := st.CreateUser(context.Background(), username, email, displayName, &pwHash, role, false)
	if err != nil {
		t.Fatalf("create user %s: %v", username, err)
	}
	return u
}

func assertNoEmailInJSON(t *testing.T, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal json: %v", err)
	}
	if strings.Contains(string(b), `"email"`) {
		t.Fatalf("expected no email field in public JSON payload, got: %s", string(b))
	}
}

func TestUsersProvisioningInvitesAndSessions(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	hasAdmin, err := st.HasAnyAdmin(ctx)
	if err != nil || hasAdmin {
		t.Fatalf("expected HasAnyAdmin=false initially, got %v, %v", hasAdmin, err)
	}

	admin := mustCreateUser(t, st, "admin1", "admin1@example.com", "Admin One", "admin")
	if admin.Email != "admin1@example.com" || admin.Role != "admin" {
		t.Fatalf("unexpected admin user: %+v", admin)
	}

	hasAdmin, err = st.HasAnyAdmin(ctx)
	if err != nil || !hasAdmin {
		t.Fatalf("expected HasAnyAdmin=true, got %v, %v", hasAdmin, err)
	}

	// Duplicate username or email -> ErrConflict
	if _, err := st.CreateUser(ctx, "ADMIN1", "other@example.com", "Dup", nil, "user", false); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate username, got %v", err)
	}
	if _, err := st.CreateUser(ctx, "other", "ADMIN1@example.com", "Dup", nil, "user", false); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate email, got %v", err)
	}

	// Public vs private projection
	pub, err := st.GetUserByID(ctx, admin.ID, false)
	if err != nil {
		t.Fatalf("get public user: %v", err)
	}
	if pub.Email != "" || pub.PasswordHash != "" {
		t.Fatalf("public user leaked private fields: %+v", pub)
	}
	assertNoEmailInJSON(t, pub)

	// GetUserByIdentifier matches username or email case-insensitively
	byUser, err := st.GetUserByIdentifier(ctx, "ADMIN1")
	if err != nil || byUser.ID != admin.ID || byUser.PasswordHash == "" {
		t.Fatalf("lookup by username failed: %+v, %v", byUser, err)
	}
	byEmail, err := st.GetUserByIdentifier(ctx, "Admin1@Example.com")
	if err != nil || byEmail.ID != admin.ID {
		t.Fatalf("lookup by email failed: %+v, %v", byEmail, err)
	}

	// Provision invited user without password
	alice, err := st.CreateUser(ctx, "alice", "alice@example.com", "Alice", nil, "user", true)
	if err != nil {
		t.Fatalf("create invited user: %v", err)
	}
	if !alice.MustChangePassword {
		t.Fatalf("expected MustChangePassword=true")
	}

	// Expired token cannot be claimed
	expiredHash := auth.HashToken("inv_expired")
	if _, err := st.CreateAuthToken(ctx, alice.ID, store.AuthTokenInvite, expiredHash, time.Now().Add(-time.Hour)); err != nil {
		t.Fatalf("create expired invite: %v", err)
	}
	if _, err := st.ClaimAuthToken(ctx, expiredHash, auth.HashToken("claim_expired"), time.Now().Add(time.Hour)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for expired invite, got %v", err)
	}

	// A newer invite revokes the older one.
	olderHash := auth.HashToken("inv_older")
	if _, err := st.CreateAuthToken(ctx, alice.ID, store.AuthTokenInvite, olderHash, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("create older invite: %v", err)
	}
	activeHash := auth.HashToken("inv_active")
	if _, err := st.CreateAuthToken(ctx, alice.ID, store.AuthTokenInvite, activeHash, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("create active invite: %v", err)
	}
	if _, err := st.ClaimAuthToken(ctx, olderHash, auth.HashToken("claim_older"), time.Now().Add(time.Hour)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected older invite revoked, got %v", err)
	}

	// Claim spends the token once.
	claimHash := auth.HashToken("claim_active")
	inv, err := st.ClaimAuthToken(ctx, activeHash, claimHash, time.Now().Add(30*time.Minute))
	if err != nil {
		t.Fatalf("claim active invite: %v", err)
	}
	if inv.Kind != store.AuthTokenInvite || inv.User == nil || inv.User.Email != "alice@example.com" {
		t.Fatalf("unexpected claimed invite: %+v %+v", inv, inv.User)
	}
	if _, err := st.ClaimAuthToken(ctx, activeHash, auth.HashToken("claim_again"), time.Now().Add(time.Hour)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound on second claim, got %v", err)
	}
	// The raw token is not a ticket.
	if _, _, err := st.CompleteAuthClaim(ctx, activeHash, "hash", nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound completing with token hash, got %v", err)
	}

	consumed, kind, err := st.CompleteAuthClaim(ctx, claimHash, "new_argon2_hash", strPtr("Alice Updated"))
	if err != nil {
		t.Fatalf("complete invite: %v", err)
	}
	if kind != store.AuthTokenInvite || consumed.DisplayName != "Alice Updated" || consumed.MustChangePassword || consumed.PasswordHash != "new_argon2_hash" {
		t.Fatalf("unexpected completed user: kind=%s %+v", kind, consumed)
	}

	// Second completion must fail
	if _, _, err := st.CompleteAuthClaim(ctx, claimHash, "another_hash", nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound on double complete, got %v", err)
	}

	// An expired ticket cannot complete.
	resetHash := auth.HashToken("reset_1")
	if _, err := st.CreateAuthToken(ctx, alice.ID, store.AuthTokenReset, resetHash, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("create reset: %v", err)
	}
	if recent, err := st.HasRecentAuthToken(ctx, alice.ID, store.AuthTokenReset, time.Now().Add(-time.Minute)); err != nil || !recent {
		t.Fatalf("HasRecentAuthToken = %v, %v; want true", recent, err)
	}
	staleClaim := auth.HashToken("claim_stale")
	if _, err := st.ClaimAuthToken(ctx, resetHash, staleClaim, time.Now().Add(-time.Second)); err != nil {
		t.Fatalf("claim reset: %v", err)
	}
	if _, _, err := st.CompleteAuthClaim(ctx, staleClaim, "h", nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for expired ticket, got %v", err)
	}

	// Sessions
	sessHash := auth.HashToken("sess_1")
	if _, err := st.CreateSession(ctx, alice.ID, sessHash, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("create session: %v", err)
	}
	sessUser, err := st.GetSessionUser(ctx, sessHash)
	if err != nil || sessUser.ID != alice.ID || sessUser.Email != "alice@example.com" {
		t.Fatalf("get session user failed: %+v, %v", sessUser, err)
	}

	// Expired session rejected
	expSessHash := auth.HashToken("sess_expired")
	if _, err := st.CreateSession(ctx, alice.ID, expSessHash, time.Now().Add(-time.Minute)); err != nil {
		t.Fatalf("create expired session: %v", err)
	}
	if _, err := st.GetSessionUser(ctx, expSessHash); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for expired session, got %v", err)
	}

	// SearchUsers returns active public users without emails
	found, err := st.SearchUsers(ctx, "ali", 10)
	if err != nil || len(found) != 1 || found[0].Username != "alice" {
		t.Fatalf("unexpected SearchUsers result: %+v, %v", found, err)
	}
	assertNoEmailInJSON(t, found)

	// Deactivating alice invalidates sessions and excludes from SearchUsers
	deactivated, err := st.UpdateUserAdmin(ctx, alice.ID, nil, boolPtr(false), nil)
	if err != nil || deactivated.IsActive {
		t.Fatalf("expected deactivated user, got %+v, %v", deactivated, err)
	}
	if _, err := st.GetSessionUser(ctx, sessHash); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected session invalid after deactivation, got %v", err)
	}
	foundAfter, err := st.SearchUsers(ctx, "ali", 10)
	if err != nil || len(foundAfter) != 0 {
		t.Fatalf("expected deactivated user hidden from SearchUsers, got %+v, %v", foundAfter, err)
	}

	// Profile & password updates
	updatedAdmin, err := st.UpdateUserProfile(ctx, admin.ID, "Admin Renamed")
	if err != nil || updatedAdmin.DisplayName != "Admin Renamed" {
		t.Fatalf("update profile failed: %+v, %v", updatedAdmin, err)
	}
	if err := st.UpdateUserPassword(ctx, admin.ID, "rotated_hash", true); err != nil {
		t.Fatalf("update password failed: %v", err)
	}
	reloadedAdmin, err := st.GetUserByIdentifier(ctx, "admin1")
	if err != nil || reloadedAdmin.PasswordHash != "rotated_hash" || !reloadedAdmin.MustChangePassword {
		t.Fatalf("unexpected reloaded admin: %+v, %v", reloadedAdmin, err)
	}
}

func TestSSHKeysAndPATs(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	alice := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	bob := mustCreateUser(t, st, "bob", "bob@example.com", "Bob", "user")

	// SSH key CRUD and fingerprint lookup
	key, err := st.CreateSSHKey(ctx, alice.ID, "Laptop", "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAItest", "SHA256:abc123")
	if err != nil {
		t.Fatalf("create ssh key: %v", err)
	}
	if key.LastUsedAt != nil {
		t.Fatalf("expected nil LastUsedAt on creation")
	}
	// Duplicate fingerprint -> ErrConflict
	if _, err := st.CreateSSHKey(ctx, bob.ID, "Dup", "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAItest", "SHA256:abc123"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate fingerprint, got %v", err)
	}

	authUser, err := st.GetUserBySSHFingerprint(ctx, "SHA256:abc123")
	if err != nil || authUser.ID != alice.ID {
		t.Fatalf("ssh fingerprint lookup failed: %+v, %v", authUser, err)
	}
	keys, err := st.ListSSHKeys(ctx, alice.ID)
	if err != nil || len(keys) != 1 || keys[0].LastUsedAt == nil {
		t.Fatalf("expected last_used_at to be updated, got %+v, %v", keys, err)
	}

	// Bob cannot delete Alice's key
	if err := st.DeleteSSHKey(ctx, bob.ID, key.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound deleting another user's ssh key, got %v", err)
	}
	if err := st.DeleteSSHKey(ctx, alice.ID, key.ID); err != nil {
		t.Fatalf("delete ssh key failed: %v", err)
	}

	// PAT CRUD & authentication
	future := time.Now().Add(24 * time.Hour)
	past := time.Now().Add(-time.Hour)
	patHash := auth.HashToken("glp_secret_1")
	pat, err := st.CreatePAT(ctx, alice.ID, "CI Token", "glp_secr", patHash, []string{"repo:read", "repo:write"}, &future)
	if err != nil {
		t.Fatalf("create pat: %v", err)
	}
	if len(pat.Scopes) != 2 {
		t.Fatalf("unexpected pat scopes: %+v", pat.Scopes)
	}

	// Empty scopes PAT serializes as [] not null
	emptyScopeHash := auth.HashToken("glp_empty_scopes")
	emptyPat, err := st.CreatePAT(ctx, alice.ID, "No Scopes", "glp_empt", emptyScopeHash, nil, nil)
	if err != nil {
		t.Fatalf("create empty scope pat: %v", err)
	}
	rawJSON, _ := json.Marshal(emptyPat)
	if !strings.Contains(string(rawJSON), `"scopes":[]`) {
		t.Fatalf("expected empty scopes to serialize as [], got: %s", string(rawJSON))
	}

	// Expired PAT rejected
	expHash := auth.HashToken("glp_expired")
	if _, err := st.CreatePAT(ctx, alice.ID, "Old", "glp_old0", expHash, []string{"repo:read"}, &past); err != nil {
		t.Fatalf("create expired pat: %v", err)
	}
	if _, _, err := st.AuthenticatePAT(ctx, "alice", expHash); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for expired PAT, got %v", err)
	}

	// Wrong username rejected
	if _, _, err := st.AuthenticatePAT(ctx, "bob", patHash); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for mismatched username, got %v", err)
	}

	// Correct username succeeds and updates last_used_at
	u, scopes, err := st.AuthenticatePAT(ctx, "ALICE", patHash)
	if err != nil || u.ID != alice.ID || len(scopes) != 2 {
		t.Fatalf("authenticate pat failed: user=%+v scopes=%v err=%v", u, scopes, err)
	}
	pats, err := st.ListPATs(ctx, alice.ID)
	if err != nil || len(pats) != 3 {
		t.Fatalf("expected 3 pats, got %d, %v", len(pats), err)
	}
	foundUsed := false
	for _, p := range pats {
		if p.ID == pat.ID && p.LastUsedAt != nil {
			foundUsed = true
		}
	}
	if !foundUsed {
		t.Fatalf("expected PAT last_used_at to be updated")
	}

	// Deactivated user's PAT rejected
	if _, err := st.UpdateUserAdmin(ctx, alice.ID, nil, boolPtr(false), nil); err != nil {
		t.Fatalf("deactivate alice: %v", err)
	}
	if _, _, err := st.AuthenticatePAT(ctx, "alice", patHash); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for inactive user PAT, got %v", err)
	}
}

func TestPrivateRepoIsolationAndStarsForks(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	admin := mustCreateUser(t, st, "superadmin", "admin@example.com", "Admin", "admin")
	alice := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	bob := mustCreateUser(t, st, "bob", "bob@example.com", "Bob", "user")
	carol := mustCreateUser(t, st, "carol", "carol@example.com", "Carol", "user")
	dave := mustCreateUser(t, st, "dave", "dave@example.com", "Dave", "user")

	pubRepo, err := st.CreateRepo(ctx, alice.ID, "public-app", "Public", "", false, "main", nil)
	if err != nil {
		t.Fatalf("create public repo: %v", err)
	}
	privRepo, err := st.CreateRepo(ctx, alice.ID, "secret-app", "Private", "", true, "main", nil)
	if err != nil {
		t.Fatalf("create private repo: %v", err)
	}
	assertNoEmailInJSON(t, pubRepo)

	// Add bob as read collaborator and carol as write collaborator on privRepo
	if _, _, err := st.UpsertCollaborator(ctx, privRepo.ID, bob.ID, "read"); err != nil {
		t.Fatalf("add read collaborator: %v", err)
	}
	if _, _, err := st.UpsertCollaborator(ctx, privRepo.ID, carol.ID, "write"); err != nil {
		t.Fatalf("add write collaborator: %v", err)
	}

	// Owner cannot be added as collaborator
	if _, _, err := st.UpsertCollaborator(ctx, privRepo.ID, alice.ID, "write"); !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput adding owner as collaborator, got %v", err)
	}

	// CRITICAL: Private repo visibility matrix (including admin!)
	readCases := []struct {
		name     string
		viewerID *int64
		want     bool
	}{
		{"guest", nil, false},
		{"owner", &alice.ID, true},
		{"read-collab", &bob.ID, true},
		{"write-collab", &carol.ID, true},
		{"other-user", &dave.ID, false},
		{"non-collab-admin", &admin.ID, false},
	}
	for _, tc := range readCases {
		got, err := st.CanReadRepo(ctx, privRepo.ID, tc.viewerID)
		if err != nil {
			t.Fatalf("CanReadRepo(%s): %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("CanReadRepo(%s) = %v, want %v", tc.name, got, tc.want)
		}
	}

	writeCases := []struct {
		name     string
		viewerID int64
		want     bool
	}{
		{"owner", alice.ID, true},
		{"read-collab", bob.ID, false},
		{"write-collab", carol.ID, true},
		{"other-user", dave.ID, false},
		{"non-collab-admin", admin.ID, false},
	}
	for _, tc := range writeCases {
		got, err := st.CanWriteRepo(ctx, privRepo.ID, tc.viewerID)
		if err != nil {
			t.Fatalf("CanWriteRepo(%s): %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("CanWriteRepo(%s) = %v, want %v", tc.name, got, tc.want)
		}
	}

	// ListUserRepos isolation
	guestRepos, err := st.ListUserRepos(ctx, alice.ID, false, nil)
	if err != nil || len(guestRepos) != 1 || guestRepos[0].ID != pubRepo.ID {
		t.Fatalf("guest saw wrong repos: %+v, %v", guestRepos, err)
	}
	adminRepos, err := st.ListUserRepos(ctx, alice.ID, true, &admin.ID)
	if err != nil || len(adminRepos) != 1 || adminRepos[0].ID != pubRepo.ID {
		t.Fatalf("non-collab admin must not see private repo even with includePrivate=true, got %+v, %v", adminRepos, err)
	}
	aliceRepos, err := st.ListUserRepos(ctx, alice.ID, true, &alice.ID)
	if err != nil || len(aliceRepos) != 2 {
		t.Fatalf("owner should see both repos, got %d, %v", len(aliceRepos), err)
	}

	// Stars: idempotent & transactional
	cnt, err := st.StarRepo(ctx, bob.ID, pubRepo.ID)
	if err != nil || cnt != 1 {
		t.Fatalf("first star: cnt=%d err=%v", cnt, err)
	}
	cnt, err = st.StarRepo(ctx, bob.ID, pubRepo.ID)
	if err != nil || cnt != 1 {
		t.Fatalf("duplicate star should be idempotent: cnt=%d err=%v", cnt, err)
	}
	cnt, err = st.StarRepo(ctx, bob.ID, privRepo.ID)
	if err != nil || cnt != 1 {
		t.Fatalf("star private repo: cnt=%d err=%v", cnt, err)
	}

	// ListStarredRepos filters out private repos for viewers who cannot see them
	bobStarredForGuest, err := st.ListStarredRepos(ctx, bob.ID, nil)
	if err != nil || len(bobStarredForGuest) != 1 || bobStarredForGuest[0].ID != pubRepo.ID {
		t.Fatalf("guest should only see bob's public starred repo, got %+v, %v", bobStarredForGuest, err)
	}
	bobStarredForAdmin, err := st.ListStarredRepos(ctx, bob.ID, &admin.ID)
	if err != nil || len(bobStarredForAdmin) != 1 {
		t.Fatalf("non-collab admin should only see public starred repo, got %+v, %v", bobStarredForAdmin, err)
	}
	bobStarredForSelf, err := st.ListStarredRepos(ctx, bob.ID, &bob.ID)
	if err != nil || len(bobStarredForSelf) != 2 {
		t.Fatalf("bob should see both starred repos, got %d, %v", len(bobStarredForSelf), err)
	}

	// Viewer flags on GetRepoByOwnerAndName
	hydratedForBob, err := st.GetRepoByOwnerAndName(ctx, "alice", "public-app", &bob.ID)
	if err != nil || !hydratedForBob.ViewerStarred || hydratedForBob.ViewerIsOwner || hydratedForBob.ViewerCanWrite {
		t.Fatalf("unexpected viewer flags for bob: %+v, %v", hydratedForBob, err)
	}

	// Unstar idempotent
	cnt, err = st.UnstarRepo(ctx, bob.ID, pubRepo.ID)
	if err != nil || cnt != 0 {
		t.Fatalf("unstar: cnt=%d err=%v", cnt, err)
	}
	cnt, err = st.UnstarRepo(ctx, bob.ID, pubRepo.ID)
	if err != nil || cnt != 0 {
		t.Fatalf("duplicate unstar: cnt=%d err=%v", cnt, err)
	}

	// Forks: atomic increment/decrement and private fork filtering
	pubFork, err := st.CreateRepo(ctx, bob.ID, "public-app", "Bob's fork", "", false, "main", &pubRepo.ID)
	if err != nil {
		t.Fatalf("create public fork: %v", err)
	}
	privFork, err := st.CreateRepo(ctx, carol.ID, "public-app", "Carol's private fork", "", true, "main", &pubRepo.ID)
	if err != nil {
		t.Fatalf("create private fork: %v", err)
	}
	if pubFork.ForkedFrom == nil || pubFork.ForkedFrom.ID != pubRepo.ID || pubFork.ForkedFrom.OwnerUsername != "alice" {
		t.Fatalf("unexpected ForkedFrom: %+v", pubFork.ForkedFrom)
	}

	upstream, err := st.GetRepoByID(ctx, pubRepo.ID, &alice.ID)
	if err != nil || upstream.ForksCount != 2 {
		t.Fatalf("expected upstream forks_count=2, got %+v, %v", upstream, err)
	}

	// Guest & admin see only the public fork; carol sees both
	forksForGuest, err := st.ListForks(ctx, pubRepo.ID, nil)
	if err != nil || len(forksForGuest) != 1 || forksForGuest[0].ID != pubFork.ID {
		t.Fatalf("guest should only see public fork, got %+v, %v", forksForGuest, err)
	}
	forksForAdmin, err := st.ListForks(ctx, pubRepo.ID, &admin.ID)
	if err != nil || len(forksForAdmin) != 1 {
		t.Fatalf("non-collab admin should only see public fork, got %+v, %v", forksForAdmin, err)
	}
	forksForCarol, err := st.ListForks(ctx, pubRepo.ID, &carol.ID)
	if err != nil || len(forksForCarol) != 2 {
		t.Fatalf("carol should see both forks, got %d, %v", len(forksForCarol), err)
	}

	// Delete private fork decrements upstream forks_count
	if err := st.DeleteRepo(ctx, privFork.ID); err != nil {
		t.Fatalf("delete private fork: %v", err)
	}
	upstream, err = st.GetRepoByID(ctx, pubRepo.ID, &alice.ID)
	if err != nil || upstream.ForksCount != 1 {
		t.Fatalf("expected upstream forks_count=1 after deleting fork, got %+v, %v", upstream, err)
	}
}

func TestSharedNumberingIssuesLabelsAndQueryFiltering(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	alice := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	bob := mustCreateUser(t, st, "bob", "bob@example.com", "Bob", "user")

	repoA, err := st.CreateRepo(ctx, alice.ID, "repo-a", "", "", false, "main", nil)
	if err != nil {
		t.Fatalf("create repo-a: %v", err)
	}
	repoB, err := st.CreateRepo(ctx, alice.ID, "repo-b", "", "", false, "main", nil)
	if err != nil {
		t.Fatalf("create repo-b: %v", err)
	}
	if _, _, err := st.UpsertCollaborator(ctx, repoA.ID, bob.ID, "write"); err != nil {
		t.Fatalf("add bob collaborator: %v", err)
	}

	// Labels
	bugLabel, err := st.CreateLabel(ctx, repoA.ID, "bug", "#FF00AA", "Something broken")
	if err != nil || bugLabel.Color != "ff00aa" {
		t.Fatalf("create bug label failed: %+v, %v", bugLabel, err)
	}
	gfiLabel, err := st.CreateLabel(ctx, repoA.ID, "good first issue", "5750f1", "Starter task")
	if err != nil {
		t.Fatalf("create gfi label failed: %v", err)
	}
	otherRepoLabel, err := st.CreateLabel(ctx, repoB.ID, "foreign", "112233", "")
	if err != nil {
		t.Fatalf("create foreign label failed: %v", err)
	}

	// Cross-repo label rejected
	if _, err := st.CreateIssue(ctx, repoA.ID, alice.ID, "Bad label", "", []int64{otherRepoLabel.ID}, nil); !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for cross-repo label, got %v", err)
	}

	// Shared numbering across issues & PRs in repoA: #1 (issue), #2 (PR), #3 (issue)
	iss1, err := st.CreateIssue(ctx, repoA.ID, alice.ID, "Fix 100% crash on login", "Details about panic", []int64{bugLabel.ID, gfiLabel.ID}, []int64{bob.ID})
	if err != nil || iss1.Number != 1 {
		t.Fatalf("expected issue #1, got %+v, %v", iss1, err)
	}
	pr2, err := st.CreatePullRequest(ctx, repoA.ID, bob.ID, "Add OAuth", "Body", "main", repoA.ID, "feat/oauth", "aaa", "bbb", []int64{gfiLabel.ID}, []int64{alice.ID})
	if err != nil || pr2.Number != 2 {
		t.Fatalf("expected PR #2, got %+v, %v", pr2, err)
	}
	iss3, err := st.CreateIssue(ctx, repoA.ID, bob.ID, "Improve docs", "Write guide", nil, nil)
	if err != nil || iss3.Number != 3 {
		t.Fatalf("expected issue #3, got %+v, %v", iss3, err)
	}

	// Independent sequence in repoB starts at #1
	issB1, err := st.CreateIssue(ctx, repoB.ID, alice.ID, "Repo B first", "", nil, nil)
	if err != nil || issB1.Number != 1 {
		t.Fatalf("expected repoB issue #1, got %+v, %v", issB1, err)
	}

	// Empty labels/assignees serialize as [] and no emails leaked
	rawIss3, _ := json.Marshal(iss3)
	if !strings.Contains(string(rawIss3), `"labels":[]`) || !strings.Contains(string(rawIss3), `"assignees":[]`) {
		t.Fatalf("expected [] for empty labels/assignees, got: %s", string(rawIss3))
	}
	assertNoEmailInJSON(t, iss1)
	assertNoEmailInJSON(t, pr2)

	// Close issue #3 and check repo live counts
	closedIss3, err := st.UpdateIssue(ctx, repoA.ID, 3, nil, nil, strPtr("closed"), alice.ID)
	if err != nil || closedIss3.State != "closed" || closedIss3.ClosedBy == nil || closedIss3.ClosedBy.ID != alice.ID || closedIss3.ClosedAt == nil {
		t.Fatalf("unexpected closed issue: %+v, %v", closedIss3, err)
	}
	hydratedRepoA, err := st.GetRepoByID(ctx, repoA.ID, &alice.ID)
	if err != nil || hydratedRepoA.OpenIssuesCount != 1 || hydratedRepoA.OpenPRsCount != 1 {
		t.Fatalf("expected OpenIssuesCount=1 OpenPRsCount=1, got %+v, %v", hydratedRepoA, err)
	}

	// Issue comments
	cmt, err := st.CreateIssueComment(ctx, iss1.ID, bob.ID, "Looking into it")
	if err != nil {
		t.Fatalf("create issue comment: %v", err)
	}
	assertNoEmailInJSON(t, cmt)
	if _, err := st.UpdateIssueComment(ctx, cmt.ID, "Fixed in PR #2"); err != nil {
		t.Fatalf("update issue comment: %v", err)
	}
	loadedIss, comments, err := st.GetIssue(ctx, repoA.ID, 1)
	if err != nil || len(comments) != 1 || comments[0].Body != "Fixed in PR #2" || loadedIss.CommentsCount != 1 {
		t.Fatalf("unexpected GetIssue result: issue=%+v comments=%+v err=%v", loadedIss, comments, err)
	}

	// Tangled-style filter query integration test (including % literal and quoted label)
	filter := store.IssueFilterFromQuery(`is:open label:"good first issue" label:bug assignee:bob author:alice "100% crash"`)
	matched, openCnt, closedCnt, total, err := st.ListIssues(ctx, repoA.ID, filter, 1, 20)
	if err != nil || len(matched) != 1 || matched[0].ID != iss1.ID || openCnt != 1 || closedCnt != 0 || total != 1 {
		t.Fatalf("filtered ListIssues mismatch: len=%d open=%d closed=%d total=%d err=%v", len(matched), openCnt, closedCnt, total, err)
	}

	// Dashboard recent user issues (bob collaborates on repoA, not repoB)
	bobRecent, err := st.ListRecentUserIssues(ctx, bob.ID, 10)
	if err != nil || len(bobRecent) != 1 || bobRecent[0].RepoOwner != "alice" || bobRecent[0].RepoName != "repo-a" {
		t.Fatalf("unexpected bob recent issues: %+v, %v", bobRecent, err)
	}
}

func TestPullRequestsReviewsInlineCommentsAndMerge(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	alice := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	bob := mustCreateUser(t, st, "bob", "bob@example.com", "Bob", "user")
	carol := mustCreateUser(t, st, "carol", "carol@example.com", "Carol", "user")

	upstream, err := st.CreateRepo(ctx, alice.ID, "core", "", "", false, "main", nil)
	if err != nil {
		t.Fatalf("create upstream: %v", err)
	}
	fork, err := st.CreateRepo(ctx, bob.ID, "core", "", "", false, "main", &upstream.ID)
	if err != nil {
		t.Fatalf("create fork: %v", err)
	}

	// Cross-fork PR
	pr, err := st.CreatePullRequest(ctx, upstream.ID, bob.ID, "Refactor router", "Cleans up routing", "main", fork.ID, "refactor", "1111111", "2222222", nil, nil)
	if err != nil {
		t.Fatalf("create cross-fork PR: %v", err)
	}
	if pr.HeadRepoOwner != "bob" || pr.HeadRepoName != "core" {
		t.Fatalf("unexpected head repo metadata: %+v", pr)
	}

	// ListOpenPRsForHeadRepo & UpdatePRSHAs
	openForFork, err := st.ListOpenPRsForHeadRepo(ctx, fork.ID)
	if err != nil || len(openForFork) != 1 || openForFork[0].RepoOwner != "alice" || openForFork[0].RepoName != "core" {
		t.Fatalf("unexpected ListOpenPRsForHeadRepo: %+v, %v", openForFork, err)
	}
	if err := st.UpdatePRSHAs(ctx, pr.ID, "1111111", "3333333"); err != nil {
		t.Fatalf("update pr shas: %v", err)
	}

	// Review with attached inline comments (transactional)
	rev1, inlines1, err := st.CreatePRReview(ctx, pr.ID, alice.ID, "changes_requested", "Please fix nil check", "3333333", []store.PRInlineCommentInput{
		{Path: "router.go", Side: "right", Line: 42, StartLine: intPtr(40), Body: "Guard against nil"},
	})
	if err != nil || rev1.State != "changes_requested" || len(inlines1) != 1 || inlines1[0].ReviewID == nil || *inlines1[0].ReviewID != rev1.ID {
		t.Fatalf("unexpected review/inlines: rev=%+v inlines=%+v err=%v", rev1, inlines1, err)
	}

	// Invalid inline comment in review rolls back the whole review
	if _, _, err := st.CreatePRReview(ctx, pr.ID, carol.ID, "approved", "LGTM", "3333333", []store.PRInlineCommentInput{
		{Path: "router.go", Side: "invalid", Line: 10, Body: "Bad side"},
	}); !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for invalid inline side, got %v", err)
	}

	// Carol approves, Alice approves then comments -> summary should be 2 approved, 0 changes_requested
	if _, _, err := st.CreatePRReview(ctx, pr.ID, carol.ID, "approved", "Looks great", "3333333", nil); err != nil {
		t.Fatalf("carol approve: %v", err)
	}
	if _, _, err := st.CreatePRReview(ctx, pr.ID, alice.ID, "approved", "Thanks for fixing", "3333333", nil); err != nil {
		t.Fatalf("alice approve: %v", err)
	}
	if _, _, err := st.CreatePRReview(ctx, pr.ID, alice.ID, "commented", "One minor note", "3333333", nil); err != nil {
		t.Fatalf("alice comment review: %v", err)
	}

	// Inline comment reply and resolve toggle
	reply, err := st.CreatePRInlineComment(ctx, pr.ID, bob.ID, store.PRInlineCommentInput{
		Path:      "router.go",
		Side:      "right",
		Line:      42,
		CommitSHA: "3333333",
		Body:      "Done!",
		ReplyToID: &inlines1[0].ID,
	})
	if err != nil || reply.ReplyToID == nil || *reply.ReplyToID != inlines1[0].ID {
		t.Fatalf("create inline reply failed: %+v, %v", reply, err)
	}
	resolved, err := st.UpdatePRInlineComment(ctx, inlines1[0].ID, nil, boolPtr(true))
	if err != nil || !resolved.Resolved {
		t.Fatalf("expected inline comment resolved=true, got %+v, %v", resolved, err)
	}

	// PR conversation comment
	if _, err := st.CreatePRComment(ctx, pr.ID, bob.ID, "Ready for merge"); err != nil {
		t.Fatalf("create pr comment: %v", err)
	}

	// GetPullRequest hydrates everything with no email leakage
	loadedPR, prComments, prReviews, prInlines, err := st.GetPullRequest(ctx, upstream.ID, pr.Number)
	if err != nil {
		t.Fatalf("get pull request: %v", err)
	}
	if loadedPR.HeadSHA != "3333333" || len(prComments) != 1 || len(prReviews) != 4 || len(prInlines) != 2 {
		t.Fatalf("unexpected GetPullRequest payload: sha=%s comments=%d reviews=%d inlines=%d", loadedPR.HeadSHA, len(prComments), len(prReviews), len(prInlines))
	}
	if loadedPR.ReviewsSummary == nil || loadedPR.ReviewsSummary.Approved != 2 || loadedPR.ReviewsSummary.ChangesRequested != 0 {
		t.Fatalf("unexpected ReviewsSummary: %+v", loadedPR.ReviewsSummary)
	}
	assertNoEmailInJSON(t, loadedPR)
	assertNoEmailInJSON(t, prComments)
	assertNoEmailInJSON(t, prReviews)
	assertNoEmailInJSON(t, prInlines)

	// Merge PR
	merged, bypassReason, err := st.MarkPullRequestMerged(ctx, pr.ID, alice.ID, store.PRMergeInput{
		HeadSHA:  "3333333",
		MergeSHA: "9999999",
		Strategy: "squash",
	})
	if err != nil || bypassReason != "" || merged.State != "merged" || merged.MergedBy == nil || merged.MergedBy.ID != alice.ID || merged.MergeCommitSHA == nil || *merged.MergeCommitSHA != "9999999" {
		t.Fatalf("unexpected merged PR: %+v, bypass=%q, %v", merged, bypassReason, err)
	}

	// Cannot re-open or re-merge a merged PR
	if _, err := st.UpdatePullRequest(ctx, upstream.ID, pr.Number, nil, nil, strPtr("open")); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected ErrConflict reopening merged PR, got %v", err)
	}
	if _, _, err := st.MarkPullRequestMerged(ctx, pr.ID, alice.ID, store.PRMergeInput{
		HeadSHA:  "3333333",
		MergeSHA: "8888888",
		Strategy: "merge",
	}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected ErrConflict double-merging PR, got %v", err)
	}

	// ListPullRequests counts
	pulls, openCnt, mergedCnt, closedCnt, total, err := st.ListPullRequests(ctx, upstream.ID, store.PRFilterFromQuery("is:merged author:bob"), 1, 20)
	if err != nil || len(pulls) != 1 || openCnt != 0 || mergedCnt != 1 || closedCnt != 0 || total != 1 {
		t.Fatalf("unexpected ListPullRequests: len=%d open=%d merged=%d closed=%d total=%d err=%v", len(pulls), openCnt, mergedCnt, closedCnt, total, err)
	}

	// Deleting the fork repo succeeds even with cross-fork PRs referencing it!
	if err := st.DeleteRepo(ctx, fork.ID); err != nil {
		t.Fatalf("delete fork with cross-fork PR failed: %v", err)
	}
}

func TestAttachments(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	alice := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	repo, err := st.CreateRepo(ctx, alice.ID, "docs", "", "", true, "main", nil)
	if err != nil {
		t.Fatalf("create repo: %v", err)
	}

	att, err := st.CreateAttachment(ctx, "att-123", repo.ID, alice.ID, "diagram.png", "image/png", 4096, "att-123")
	if err != nil {
		t.Fatalf("create attachment: %v", err)
	}
	loaded, err := st.GetAttachment(ctx, "att-123")
	if err != nil || loaded.Filename != "diagram.png" || loaded.RepoID != repo.ID || loaded.SizeBytes != 4096 || loaded.StoragePath != att.StoragePath {
		t.Fatalf("unexpected loaded attachment: %+v, %v", loaded, err)
	}
	if _, err := st.CreateAttachment(ctx, "att-123", repo.ID, alice.ID, "dup.png", "image/png", 10, "att-123"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected ErrConflict for duplicate attachment id, got %v", err)
	}
	if _, err := st.GetAttachment(ctx, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing attachment, got %v", err)
	}
}

func TestParseFilterQuery(t *testing.T) {
	pq := store.ParseFilterQuery(`is:open label:bug label:"good first issue" label:BUG assignee:alice author:bob "memory leak" http://example.com crash`)

	if pq.State != "open" {
		t.Errorf("State = %q, want open", pq.State)
	}
	if pq.Author != "bob" {
		t.Errorf("Author = %q, want bob", pq.Author)
	}
	if len(pq.Labels) != 2 || pq.Labels[0] != "bug" || pq.Labels[1] != "good first issue" {
		t.Errorf("Labels = %#v, want [bug \"good first issue\"]", pq.Labels)
	}
	if len(pq.Assignees) != 1 || pq.Assignees[0] != "alice" {
		t.Errorf("Assignees = %#v, want [alice]", pq.Assignees)
	}
	if len(pq.Search) != 3 || pq.Search[0] != "memory leak" || pq.Search[1] != "http://example.com" || pq.Search[2] != "crash" {
		t.Errorf("Search = %#v, want [\"memory leak\" \"http://example.com\" \"crash\"]", pq.Search)
	}

	empty := store.ParseFilterQuery("   ")
	if empty.State != "" || empty.Author != "" || empty.Labels == nil || len(empty.Labels) != 0 || empty.Assignees == nil || empty.Search == nil {
		t.Errorf("unexpected empty ParseFilterQuery: %#v", empty)
	}
}

func TestComputeApprovalStatus(t *testing.T) {
	mk := func(states ...string) []store.PRReviewer {
		out := []store.PRReviewer{}
		for _, s := range states {
			out = append(out, store.PRReviewer{State: s, Eligible: true})
		}
		return out
	}
	cases := []struct {
		name      string
		required  bool
		pct       int
		reviewers []store.PRReviewer
		needed    int
		satisfied bool
		reason    string
	}{
		{"75pct of 4 needs 3", true, 75, mk("approved", "approved", "pending", "pending"), 3, false, "2 of 3 required approvals"},
		{"75pct of 4 met", true, 75, mk("approved", "approved", "approved", "pending"), 3, true, ""},
		{"50pct of 2 needs 1", true, 50, mk("approved", "pending"), 1, true, ""},
		{"50pct of 3 needs 2", true, 50, mk("approved", "pending", "pending"), 2, false, "1 of 2 required approvals"},
		{"100pct of 1", true, 100, mk("pending"), 1, false, "0 of 1 required approvals"},
		{"1pct of 1", true, 1, mk("approved"), 1, true, ""},
		{"no reviewers blocks", true, 50, mk(), 0, false, "no reviewers requested"},
		{"changes requested blocks", true, 50, mk("approved", "changes_requested"), 1, false, "changes requested"},
		{"not required passes", false, 100, mk(), 0, true, ""},
		{"ineligible excluded", true, 100, append(mk("approved"), store.PRReviewer{State: "pending", Eligible: false}), 1, true, ""},
	}
	for _, c := range cases {
		got := store.ComputeApprovalStatus(c.required, c.pct, c.reviewers)
		if got.Needed != c.needed || got.Satisfied != c.satisfied || got.Reason != c.reason {
			t.Errorf("%s: got %+v", c.name, got)
		}
	}
}

func TestUpdateRepoApprovalSettings(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	owner := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	repo, err := st.CreateRepo(ctx, owner.ID, "core", "", "", false, "main", nil)
	if err != nil {
		t.Fatal(err)
	}
	if repo.RequireApprovals || repo.RequiredApprovalPct != 100 || repo.AllowAuthorReview || repo.RecordApprovalBypass {
		t.Fatalf("unexpected defaults: %+v", repo)
	}
	upd, err := st.UpdateRepo(ctx, repo.ID, nil, nil, nil, nil, nil, store.ApprovalSettingsUpdate{
		RequireApprovals: boolPtr(true), RequiredApprovalPct: intPtr(60),
		AllowAuthorReview: boolPtr(true), RecordApprovalBypass: boolPtr(true),
	})
	if err != nil || !upd.RequireApprovals || upd.RequiredApprovalPct != 60 || !upd.AllowAuthorReview || !upd.RecordApprovalBypass {
		t.Fatalf("update: %+v %v", upd, err)
	}
	for _, bad := range []int{0, 101, -5} {
		if _, err := st.UpdateRepo(ctx, repo.ID, nil, nil, nil, nil, nil, store.ApprovalSettingsUpdate{RequiredApprovalPct: intPtr(bad)}); !errors.Is(err, store.ErrInvalidInput) {
			t.Fatalf("pct %d: expected ErrInvalidInput, got %v", bad, err)
		}
	}
	got, _ := st.GetRepoByID(ctx, repo.ID, &owner.ID)
	if got.RequiredApprovalPct != 60 {
		t.Fatalf("pct changed by rejected update: %d", got.RequiredApprovalPct)
	}
}

func TestPRReviewersAndApprovals(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	owner := mustCreateUser(t, st, "owner", "owner@example.com", "Owner", "user")
	author := mustCreateUser(t, st, "author", "author@example.com", "Author", "user")
	writer := mustCreateUser(t, st, "writer", "writer@example.com", "Writer", "user")
	reader := mustCreateUser(t, st, "reader", "reader@example.com", "Reader", "user")
	outsider := mustCreateUser(t, st, "outsider", "outsider@example.com", "Outsider", "user")

	repo, err := st.CreateRepo(ctx, owner.ID, "core", "", "", false, "main", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.UpsertCollaborator(ctx, repo.ID, writer.ID, "write"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.UpsertCollaborator(ctx, repo.ID, reader.ID, "read"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.UpsertCollaborator(ctx, repo.ID, author.ID, "write"); err != nil {
		t.Fatal(err)
	}
	pr, err := st.CreatePullRequest(ctx, repo.ID, author.ID, "T", "", "main", repo.ID, "feat", "1111111", "2222222", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if pr.Reviewers == nil || len(pr.Reviewers) != 0 || pr.ApprovalStatus == nil {
		t.Fatalf("unexpected fresh hydration: %+v", pr)
	}

	// Hostile reviewer IDs.
	for name, ids := range map[string][]int64{
		"non-collaborator": {outsider.ID},
		"read-only":        {reader.ID},
		"nonexistent":      {99999},
		"author":           {author.ID},
		"mixed":            {writer.ID, outsider.ID},
	} {
		if _, _, err := st.SetPRReviewers(ctx, repo.ID, pr.ID, ids, owner.ID); !errors.Is(err, store.ErrInvalidInput) {
			t.Fatalf("%s: expected ErrInvalidInput, got %v", name, err)
		}
	}
	if _, _, err := st.SetPRReviewers(ctx, repo.ID+100, pr.ID, nil, owner.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("wrong repo: expected ErrNotFound, got %v", err)
	}

	revs, added, err := st.SetPRReviewers(ctx, repo.ID, pr.ID, []int64{writer.ID, owner.ID, writer.ID}, owner.ID)
	if err != nil || len(revs) != 2 || len(added) != 2 {
		t.Fatalf("set reviewers: %+v %+v %v", revs, added, err)
	}
	for _, u := range added {
		if u.Email == "" || !u.IsActive {
			t.Fatalf("added user missing email/active: %+v", u)
		}
	}
	// Only newly added are returned.
	_, added, err = st.SetPRReviewers(ctx, repo.ID, pr.ID, []int64{writer.ID, owner.ID}, owner.ID)
	if err != nil || len(added) != 0 {
		t.Fatalf("expected no new users, got %+v %v", added, err)
	}

	// The author is never requestable, even when author review is allowed.
	if _, err := st.UpdateRepo(ctx, repo.ID, nil, nil, nil, nil, nil, store.ApprovalSettingsUpdate{AllowAuthorReview: boolPtr(true), RequireApprovals: boolPtr(true)}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.SetPRReviewers(ctx, repo.ID, pr.ID, []int64{writer.ID, owner.ID, author.ID}, owner.ID); !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("author with author review allowed: expected ErrInvalidInput, got %v", err)
	}
	if _, _, err := st.SetPRReviewers(ctx, repo.ID, pr.ID, []int64{writer.ID, owner.ID}, owner.ID); err != nil {
		t.Fatal(err)
	}

	// Reviews: eligible approver already listed; ineligible is not auto-added.
	if _, _, err := st.CreatePRReview(ctx, pr.ID, writer.ID, "approved", "", "2222222", nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CreatePRReview(ctx, pr.ID, outsider.ID, "approved", "", "2222222", nil); err != nil {
		t.Fatal(err)
	}
	status, err := st.PRApprovalStatus(ctx, repo.ID, pr.ID)
	if err != nil || status.ReviewersCount != 2 || status.Approvals != 1 || status.Needed != 2 || status.Satisfied {
		t.Fatalf("status: %+v %v", status, err)
	}
	// A "commented" review does not override an approval.
	if _, _, err := st.CreatePRReview(ctx, pr.ID, writer.ID, "commented", "hm", "2222222", nil); err != nil {
		t.Fatal(err)
	}
	// Owner not pre-listed case: remove owner, then auto-add on approval.
	if _, _, err := st.SetPRReviewers(ctx, repo.ID, pr.ID, []int64{writer.ID}, owner.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CreatePRReview(ctx, pr.ID, owner.ID, "approved", "", "2222222", nil); err != nil {
		t.Fatal(err)
	}
	got, _, _, _, err := st.GetPullRequest(ctx, repo.ID, pr.Number)
	if err != nil {
		t.Fatal(err)
	}
	auto := map[string]bool{}
	for _, r := range got.Reviewers {
		auto[r.User.Username] = r.AutoAdded
		assertNoEmailInJSON(t, r)
	}
	if len(got.Reviewers) != 2 || !auto["owner"] || auto["writer"] || auto["outsider"] {
		t.Fatalf("reviewers after auto-add: %+v", got.Reviewers)
	}
	if !got.ApprovalStatus.Satisfied {
		t.Fatalf("expected satisfied: %+v", got.ApprovalStatus)
	}

	// Downgraded collaborator drops out of N at read time.
	if _, _, err := st.UpsertCollaborator(ctx, repo.ID, writer.ID, "read"); err != nil {
		t.Fatal(err)
	}
	status, err = st.PRApprovalStatus(ctx, repo.ID, pr.ID)
	if err != nil || status.ReviewersCount != 1 || status.Approvals != 1 || !status.Satisfied {
		t.Fatalf("after downgrade: %+v %v", status, err)
	}

	// Satisfied PR merges without bypass.
	merged, bypassReason, err := st.MarkPullRequestMerged(ctx, pr.ID, owner.ID, store.PRMergeInput{
		HeadSHA:  "2222222",
		MergeSHA: "9999999",
		Strategy: "merge",
	})
	if err != nil || bypassReason != "" || merged.ApprovalsBypassedBy != nil {
		t.Fatalf("satisfied merge: %+v, bypass=%q, %v", merged, bypassReason, err)
	}

	// Owner bypass on an unmet PR records ApprovalsBypassedBy when enabled.
	if _, err := st.UpdateRepo(ctx, repo.ID, nil, nil, nil, nil, nil, store.ApprovalSettingsUpdate{RecordApprovalBypass: boolPtr(true)}); err != nil {
		t.Fatal(err)
	}
	unmetPR, err := st.CreatePullRequest(ctx, repo.ID, author.ID, "Unmet", "", "main", repo.ID, "feat-2", "1111111", "3333333", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	bypassed, bypassReason, err := st.MarkPullRequestMerged(ctx, unmetPR.ID, owner.ID, store.PRMergeInput{
		HeadSHA:         "3333333",
		MergeSHA:        "aaaaaaa",
		Strategy:        "merge",
		BypassApprovals: true,
	})
	if err != nil || bypassReason != "no reviewers requested" || bypassed.ApprovalsBypassedBy == nil || bypassed.ApprovalsBypassedBy.ID != owner.ID {
		t.Fatalf("bypass not stored: %+v, bypass=%q, %v", bypassed, bypassReason, err)
	}
	assertNoEmailInJSON(t, bypassed.ApprovalsBypassedBy)

	// Closed PR is a conflict.
	if _, _, err := st.SetPRReviewers(ctx, repo.ID, pr.ID, []int64{owner.ID}, owner.ID); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("merged PR: expected ErrConflict, got %v", err)
	}
}

// A reviewer who loses eligibility after being requested must not block later
// saves, and must still be removable. New ineligible IDs are still rejected.
func TestSetPRReviewersKeepsAndRemovesIneligibleReviewer(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	owner := mustCreateUser(t, st, "owner", "owner@example.com", "Owner", "user")
	author := mustCreateUser(t, st, "author", "author@example.com", "Author", "user")
	writer := mustCreateUser(t, st, "writer", "writer@example.com", "Writer", "user")
	reader := mustCreateUser(t, st, "reader", "reader@example.com", "Reader", "user")

	repo, err := st.CreateRepo(ctx, owner.ID, "core", "", "", false, "main", nil)
	if err != nil {
		t.Fatal(err)
	}
	for uid, perm := range map[int64]string{writer.ID: "write", reader.ID: "read", author.ID: "read"} {
		if _, _, err := st.UpsertCollaborator(ctx, repo.ID, uid, perm); err != nil {
			t.Fatal(err)
		}
	}
	pr, err := st.CreatePullRequest(ctx, repo.ID, author.ID, "T", "", "main", repo.ID, "feat", "1111111", "2222222", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.SetPRReviewers(ctx, repo.ID, pr.ID, []int64{writer.ID}, owner.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.UpsertCollaborator(ctx, repo.ID, writer.ID, "read"); err != nil {
		t.Fatal(err)
	}

	// Keeping the now-ineligible reviewer while adding an eligible one works.
	revs, added, err := st.SetPRReviewers(ctx, repo.ID, pr.ID, []int64{writer.ID, owner.ID}, owner.ID)
	if err != nil {
		t.Fatalf("keep ineligible reviewer: %v", err)
	}
	if len(revs) != 2 || len(added) != 1 || added[0].ID != owner.ID {
		t.Fatalf("keep ineligible reviewer: %+v %+v", revs, added)
	}
	for _, r := range revs {
		if r.User.ID == writer.ID && r.Eligible {
			t.Fatalf("downgraded reviewer must be marked ineligible: %+v", r)
		}
	}

	// A new ineligible reviewer is still rejected, and the list is unchanged.
	if _, _, err := st.SetPRReviewers(ctx, repo.ID, pr.ID, []int64{writer.ID, owner.ID, reader.ID}, owner.ID); !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("new read-only reviewer: expected ErrInvalidInput, got %v", err)
	}

	// Removing the ineligible reviewer works.
	revs, _, err = st.SetPRReviewers(ctx, repo.ID, pr.ID, []int64{owner.ID}, owner.ID)
	if err != nil {
		t.Fatalf("remove ineligible reviewer: %v", err)
	}
	if len(revs) != 1 || revs[0].User.ID != owner.ID {
		t.Fatalf("remove ineligible reviewer: %+v", revs)
	}
}

func TestPinnedRepos(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	alice := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	bob := mustCreateUser(t, st, "bob", "bob@example.com", "Bob", "user")

	mustRepo := func(owner *store.User, name string, private bool) *store.Repo {
		t.Helper()
		r, err := st.CreateRepo(ctx, owner.ID, name, "", "", private, "main", nil)
		if err != nil {
			t.Fatalf("create repo %s: %v", name, err)
		}
		return r
	}
	a1 := mustRepo(alice, "a1", false)
	a2 := mustRepo(alice, "a2", false)
	a3 := mustRepo(alice, "a3", false)
	aPriv := mustRepo(alice, "a-private", true)
	bPub := mustRepo(bob, "b-public", false)
	bPriv := mustRepo(bob, "b-private", true)

	pinnedIDs := func(includePrivate bool, viewerID *int64) []int64 {
		t.Helper()
		repos, err := st.ListPinnedRepos(ctx, alice.ID, includePrivate, viewerID)
		if err != nil {
			t.Fatalf("list pinned repos: %v", err)
		}
		if repos == nil {
			t.Fatal("list pinned repos returned nil, want empty slice")
		}
		ids := make([]int64, 0, len(repos))
		for _, r := range repos {
			ids = append(ids, r.ID)
		}
		return ids
	}
	assertIDs := func(label string, got []int64, want ...int64) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: got %v, want %v", label, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s: got %v, want %v", label, got, want)
			}
		}
	}

	assertIDs("no pins", pinnedIDs(true, &alice.ID))

	// Order is kept as given, not by ID or update time.
	if err := st.SetPinnedRepos(ctx, alice.ID, []int64{a3.ID, a1.ID, aPriv.ID}); err != nil {
		t.Fatalf("set pinned repos: %v", err)
	}
	assertIDs("first set", pinnedIDs(true, &alice.ID), a3.ID, a1.ID, aPriv.ID)

	// The private pin is hidden from anyone who is not looking at their own profile.
	assertIDs("public view", pinnedIDs(false, &bob.ID), a3.ID, a1.ID)
	assertIDs("anonymous view", pinnedIDs(false, nil), a3.ID, a1.ID)

	// A second call replaces the whole list.
	if err := st.SetPinnedRepos(ctx, alice.ID, []int64{a2.ID, a3.ID}); err != nil {
		t.Fatalf("replace pinned repos: %v", err)
	}
	assertIDs("replaced", pinnedIDs(true, &alice.ID), a2.ID, a3.ID)

	// Another user's repos, public or private, and unknown IDs are not found,
	// and the existing pins stay as they were.
	for _, bad := range [][]int64{
		{a1.ID, bPub.ID},
		{bPriv.ID},
		{999999},
	} {
		if err := st.SetPinnedRepos(ctx, alice.ID, bad); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("pin %v: expected ErrNotFound, got %v", bad, err)
		}
		assertIDs("after rejected pin", pinnedIDs(true, &alice.ID), a2.ID, a3.ID)
	}

	// Duplicates and too many IDs are rejected without changing anything.
	if err := st.SetPinnedRepos(ctx, alice.ID, []int64{a1.ID, a1.ID}); !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("duplicate pin: expected ErrInvalidInput, got %v", err)
	}
	tooMany := make([]int64, store.MaxPinnedRepos+1)
	if err := st.SetPinnedRepos(ctx, alice.ID, tooMany); !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("too many pins: expected ErrInvalidInput, got %v", err)
	}
	assertIDs("after invalid input", pinnedIDs(true, &alice.ID), a2.ID, a3.ID)

	// Deleting a pinned repo removes its pin.
	if err := st.DeleteRepo(ctx, a2.ID); err != nil {
		t.Fatalf("delete repo: %v", err)
	}
	assertIDs("after delete", pinnedIDs(true, &alice.ID), a3.ID)

	// An empty list clears all pins.
	if err := st.SetPinnedRepos(ctx, alice.ID, nil); err != nil {
		t.Fatalf("clear pinned repos: %v", err)
	}
	assertIDs("cleared", pinnedIDs(true, &alice.ID))
}

func TestProfileReadme(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	alice := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	bob := mustCreateUser(t, st, "bob", "bob@example.com", "Bob", "user")

	got, err := st.GetProfileReadme(ctx, alice.ID)
	if err != nil || got != "" {
		t.Fatalf("default readme = %q, %v; want empty", got, err)
	}

	text := "# Hi\n\n<script>x</script>  \n"
	if err := st.SetProfileReadme(ctx, alice.ID, text); err != nil {
		t.Fatalf("set: %v", err)
	}
	if got, _ := st.GetProfileReadme(ctx, alice.ID); got != text {
		t.Fatalf("readme = %q, want %q", got, text)
	}
	if got, _ := st.GetProfileReadme(ctx, bob.ID); got != "" {
		t.Fatalf("bob readme = %q, want empty", got)
	}

	if err := st.SetProfileReadme(ctx, alice.ID, ""); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if got, _ := st.GetProfileReadme(ctx, alice.ID); got != "" {
		t.Fatalf("cleared readme = %q, want empty", got)
	}

	if _, err := st.GetProfileReadme(ctx, 999999); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("get missing user err = %v, want ErrNotFound", err)
	}
	if err := st.SetProfileReadme(ctx, 999999, "x"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("set missing user err = %v, want ErrNotFound", err)
	}
}

// newSessionAt creates a live session for userID and sets its last_seen_at
// to lastSeen, as if the last request came then.
func newSessionAt(t *testing.T, st *store.Store, conn *sql.DB, userID int64, hash string, lastSeen time.Time) {
	t.Helper()
	if _, err := st.CreateSession(context.Background(), userID, hash, time.Now().Add(7*24*time.Hour)); err != nil {
		t.Fatalf("create session %s: %v", hash, err)
	}
	mustExec(t, conn, `UPDATE sessions SET last_seen_at = ? WHERE token_hash = ?`, lastSeen.UTC().Format(time.RFC3339), hash)
}

func sessionLastSeen(t *testing.T, conn *sql.DB, hash string) time.Time {
	t.Helper()
	var raw string
	if err := conn.QueryRow(`SELECT last_seen_at FROM sessions WHERE token_hash = ?`, hash).Scan(&raw); err != nil {
		t.Fatalf("read last_seen_at of %s: %v", hash, err)
	}
	ts, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		t.Fatalf("parse last_seen_at %q: %v", raw, err)
	}
	return ts
}

func TestGetSessionUserTouchIsThrottled(t *testing.T) {
	ctx := context.Background()
	st, conn := newTestStoreWithDB(t)
	u := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")

	recent := time.Now().Add(-30 * time.Second).UTC().Truncate(time.Second)
	newSessionAt(t, st, conn, u.ID, "sess-recent", recent)
	if _, err := st.GetSessionUser(ctx, "sess-recent"); err != nil {
		t.Fatalf("GetSessionUser recent: %v", err)
	}
	if got := sessionLastSeen(t, conn, "sess-recent"); !got.Equal(recent) {
		t.Errorf("last_seen_at seen 30s ago was rewritten: got %v, want %v", got, recent)
	}

	stale := time.Now().Add(-2 * time.Minute)
	newSessionAt(t, st, conn, u.ID, "sess-stale", stale)
	if _, err := st.GetSessionUser(ctx, "sess-stale"); err != nil {
		t.Fatalf("GetSessionUser stale: %v", err)
	}
	if got := sessionLastSeen(t, conn, "sess-stale"); time.Since(got) > 5*time.Second {
		t.Errorf("last_seen_at seen 2m ago was not updated: got %v", got)
	}
}

// A failed last_seen_at write must not turn a valid session into an
// anonymous request.
func TestGetSessionUserTouchFailureKeepsUserSignedIn(t *testing.T) {
	ctx := context.Background()
	st, conn := newTestStoreWithDB(t)
	u := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")

	old := time.Now().Add(-10 * time.Minute).UTC().Truncate(time.Second)
	newSessionAt(t, st, conn, u.ID, "sess", old)
	mustExec(t, conn, `CREATE TRIGGER fail_touch BEFORE UPDATE ON sessions BEGIN SELECT RAISE(ABORT, 'boom'); END;`)

	got, err := st.GetSessionUser(ctx, "sess")
	if err != nil {
		t.Fatalf("GetSessionUser with failing touch = %v, want the user", err)
	}
	if got.ID != u.ID {
		t.Fatalf("GetSessionUser returned user %d, want %d", got.ID, u.ID)
	}
	if seen := sessionLastSeen(t, conn, "sess"); !seen.Equal(old) {
		t.Errorf("last_seen_at changed despite the failing trigger: %v", seen)
	}
}

func TestGetSessionUserIdleTimeout(t *testing.T) {
	ctx := context.Background()
	st, conn := newTestStoreWithDB(t)
	u := mustCreateUser(t, st, "alice", "alice@example.com", "Alice", "user")
	now := time.Now()

	// Default 24h. expires_at is a week away in both cases.
	newSessionAt(t, st, conn, u.ID, "sess-25h", now.Add(-25*time.Hour))
	if _, err := st.GetSessionUser(ctx, "sess-25h"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("session idle for 25h: err = %v, want ErrNotFound", err)
	}
	newSessionAt(t, st, conn, u.ID, "sess-23h", now.Add(-23*time.Hour))
	if _, err := st.GetSessionUser(ctx, "sess-23h"); err != nil {
		t.Errorf("session idle for 23h: %v, want the user", err)
	}

	// A shorter configured timeout.
	st.SetSessionIdleTimeout(2 * time.Hour)
	newSessionAt(t, st, conn, u.ID, "sess-3h", now.Add(-3*time.Hour))
	if _, err := st.GetSessionUser(ctx, "sess-3h"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("session idle for 3h with 2h timeout: err = %v, want ErrNotFound", err)
	}
	newSessionAt(t, st, conn, u.ID, "sess-1h", now.Add(-time.Hour))
	if _, err := st.GetSessionUser(ctx, "sess-1h"); err != nil {
		t.Errorf("session idle for 1h with 2h timeout: %v, want the user", err)
	}

	// Zero or negative values keep the current setting.
	st.SetSessionIdleTimeout(0)
	st.SetSessionIdleTimeout(-time.Hour)
	if _, err := st.GetSessionUser(ctx, "sess-3h"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("after SetSessionIdleTimeout(0): err = %v, want ErrNotFound", err)
	}
}
