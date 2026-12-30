package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitly/internal/config"
	"gitly/internal/db"
	"gitly/internal/storage"
	"gitly/internal/store"
)

func nopLogf(string, ...any) {}

func TestCopyAllObjectsCopiesAndLeavesSourceIntact(t *testing.T) {
	ctx := context.Background()
	src, err := storage.NewLocal(filepath.Join(t.TempDir(), "src"))
	if err != nil {
		t.Fatal(err)
	}
	dst, err := storage.NewLocal(filepath.Join(t.TempDir(), "dst"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]byte{
		"11111111-aaaa": []byte("one"),
		"22222222-bbbb": bytes.Repeat([]byte{0, 1, 2}, 1000),
	}
	for k, v := range want {
		if err := src.Put(ctx, k, v, "x"); err != nil {
			t.Fatal(err)
		}
	}

	n, err := copyAllObjects(ctx, src, dst, nopLogf)
	if err != nil || n != len(want) {
		t.Fatalf("copyAllObjects = %d, %v; want %d, nil", n, err, len(want))
	}
	for k, v := range want {
		for name, st := range map[string]storage.Storage{"dst": dst, "src": src} {
			rc, err := st.Open(ctx, k)
			if err != nil {
				t.Fatalf("%s open %s: %v", name, k, err)
			}
			got, _ := io.ReadAll(rc)
			rc.Close()
			if !bytes.Equal(got, v) {
				t.Fatalf("%s %s content mismatch", name, k)
			}
		}
	}
}

// bigStorage lists one object that streams more bytes than the limit.
type bigStorage struct{ storage.Storage }

func (bigStorage) List(_ context.Context, fn func(string) error) error { return fn("huge") }
func (bigStorage) Open(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(io.LimitReader(zeroReader{}, maxMigrateObjectSize+10)), nil
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestCopyAllObjectsRefusesOversizedObject(t *testing.T) {
	dst, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	n, err := copyAllObjects(context.Background(), bigStorage{}, dst, nopLogf)
	if err == nil || n != 0 {
		t.Fatalf("got n=%d err=%v, want an error and no copies", n, err)
	}
	if err := dst.List(context.Background(), func(string) error { t.Fatal("oversized object was written"); return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestNewAttachmentStorageRejectsUnknownKind(t *testing.T) {
	cfg := config.Config{DataDir: t.TempDir()}
	for _, kind := range []string{"", "gcs", "LOCAL", "../x"} {
		_, err := newAttachmentStorage(context.Background(), cfg, kind)
		if err == nil || !strings.Contains(err.Error(), `"local" and "s3"`) {
			t.Fatalf("kind %q: err = %v, want error listing valid values", kind, err)
		}
	}
	st, err := newAttachmentStorage(context.Background(), cfg, "local")
	if err != nil || st == nil {
		t.Fatalf("local: %v", err)
	}
	if _, err := os.Stat(cfg.AttachmentsDir()); err != nil {
		t.Fatalf("attachments dir not created: %v", err)
	}
}

func TestStorageMigrateRejectsSameAndMissingFlags(t *testing.T) {
	t.Setenv("GITLY_DATA_DIR", t.TempDir())
	err := run([]string{"storage", "migrate", "--from", "local", "--to", "local"})
	if err == nil || !strings.Contains(err.Error(), "must differ") {
		t.Fatalf("same from/to: err = %v", err)
	}
	if err := run([]string{"storage", "migrate", "--from", "local"}); err == nil {
		t.Fatal("missing --to should fail")
	}
	if err := run([]string{"storage", "bogus"}); err == nil {
		t.Fatal("unknown storage subcommand should fail")
	}
	if err := run([]string{"storage", "migrate", "--from", "local", "--to", "gcs"}); err == nil {
		t.Fatal("unknown --to should fail")
	}
}

func TestCheckSecretKey(t *testing.T) {
	if err := checkSecretKey(config.Config{SecretKey: ""}); err != nil {
		t.Fatalf("empty key: %v", err)
	}
	if err := checkSecretKey(config.Config{SecretKey: strings.Repeat("a", 31)}); err == nil {
		t.Fatal("31 char key: want error")
	}
	if err := checkSecretKey(config.Config{SecretKey: strings.Repeat("a", 32)}); err != nil {
		t.Fatalf("32 char key: %v", err)
	}
	if err := checkSecretKey(config.Config{SecretKey: strings.Repeat("a", 64)}); err != nil {
		t.Fatalf("64 char key: %v", err)
	}
}

func TestResetTwoFactorClearsEverything(t *testing.T) {
	ctx := context.Background()
	conn, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	st := store.New(conn)

	hash := "x"
	u, err := st.CreateUser(ctx, "alice", "alice@example.com", "Alice", &hash, "user", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetPendingTOTP(ctx, u.ID, []byte("ciphertext"), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := st.EnableTOTP(ctx, u.ID, []byte("ciphertext"), 1, []string{"h1", "h2"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetEmailTwoFactor(ctx, u.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateSession(ctx, u.ID, "tokhash", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	before, err := st.GetTwoFactorStatus(ctx, u.ID)
	if err != nil || !before.TOTPEnabled || !before.EmailEnabled || before.RecoveryCodesLeft != 2 {
		t.Fatalf("setup status = %+v, %v", before, err)
	}

	// Surrounding whitespace in the username is tolerated.
	if err := resetTwoFactor(ctx, st, " alice "); err != nil {
		t.Fatalf("resetTwoFactor: %v", err)
	}
	after, err := st.GetTwoFactorStatus(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.TOTPEnabled || after.EmailEnabled || after.RecoveryCodesLeft != 0 {
		t.Fatalf("status after reset = %+v; want all off", after)
	}
	if _, err := st.GetSessionUser(ctx, "tokhash"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("session after reset err = %v; want ErrNotFound", err)
	}
}

func TestResetTwoFactorUnknownUser(t *testing.T) {
	conn, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := resetTwoFactor(context.Background(), store.New(conn), "ghost"); err == nil {
		t.Fatal("want error for unknown user")
	}
}

func TestCmdAdminResetTwoFactorRequiresUsername(t *testing.T) {
	for _, args := range [][]string{nil, {"--username", "  "}} {
		err := cmdAdminResetTwoFactor(args)
		if err == nil || !strings.Contains(err.Error(), "--username") {
			t.Fatalf("args %v: err = %v; want --username error", args, err)
		}
	}
}

func TestCmdServeRejectsInvalidTrustedProxies(t *testing.T) {
	t.Setenv("GITLY_DATA_DIR", t.TempDir())
	t.Setenv("GITLY_DB_PATH", "")
	t.Setenv("GITLY_REPOS_DIR", "")
	t.Setenv("GITLY_SECRET_KEY", "")
	t.Setenv("GITLY_STORAGE_TYPE", "local")
	// Unusable listen addresses make a serve that wrongly starts fail fast
	// instead of blocking the test.
	t.Setenv("GITLY_HTTP_ADDR", "256.0.0.1:bad")
	t.Setenv("GITLY_SSH_ADDR", "256.0.0.1:bad")
	t.Setenv("GITLY_TRUSTED_PROXIES", "10.0.0.0/8, not-a-network")

	err := cmdServe()
	if err == nil || !strings.Contains(err.Error(), "GITLY_TRUSTED_PROXIES") {
		t.Fatalf("cmdServe error = %v, want a GITLY_TRUSTED_PROXIES error", err)
	}
}

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	conn, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return store.New(conn)
}

// mailOnConfig is a config whose server can send email.
func mailOnConfig() config.Config {
	return config.Config{MailProvider: config.MailProviderResend, ResendAPIKey: "re_x", MailFrom: "git@example.com"}
}

func TestCheckNewAdmin(t *testing.T) {
	key := strings.Repeat("a", 32)
	partial := mailOnConfig()
	partial.ResendAPIKey = ""
	for _, tc := range []struct {
		name  string
		cfg   config.Config
		key   string
		email string
		ok    bool
	}{
		{"no settings", config.Config{}, "", "a@example.com", false},
		{"email on", mailOnConfig(), "", "a@example.com", true},
		{"email on, placeholder address", mailOnConfig(), "", " A@GITLY.local ", false},
		{"email half configured", partial, "", "a@example.com", false},
		{"key only", config.Config{}, key, "a@gitly.local", true},
		{"key too short", config.Config{}, "short", "a@example.com", false},
	} {
		tc.cfg.SecretKey = tc.key
		err := checkNewAdmin(tc.cfg, tc.email, "--email")
		if (err == nil) != tc.ok {
			t.Errorf("%s: err = %v, want ok = %v", tc.name, err, tc.ok)
		}
		if err != nil && (!strings.Contains(err.Error(), "GITLY_MAIL_PROVIDER") || !strings.Contains(err.Error(), "GITLY_SECRET_KEY")) {
			t.Errorf("%s: the error names no settings: %v", tc.name, err)
		}
	}
}

func TestBootstrapAdminNeedsUsableMethod(t *testing.T) {
	ctx := context.Background()
	cfg := config.Config{AdminUsername: "boss", AdminPassword: "AdminPass123!"}
	st := openTestStore(t)
	if err := bootstrapAdmin(ctx, cfg, st); err == nil || !strings.Contains(err.Error(), "GITLY_ADMIN_EMAIL") {
		t.Fatalf("bootstrap without a method: %v, want an error that names the settings", err)
	}
	// Email alone does not help the placeholder address.
	noAddress := mailOnConfig()
	noAddress.AdminUsername, noAddress.AdminPassword = cfg.AdminUsername, cfg.AdminPassword
	if err := bootstrapAdmin(ctx, noAddress, st); err == nil {
		t.Fatal("bootstrap with a placeholder address and no key succeeded")
	}
	if has, err := st.HasAnyAdmin(ctx); err != nil || has {
		t.Fatalf("a refused bootstrap made an admin (%v)", err)
	}
	noAddress.AdminEmail = "boss@example.com"
	if err := bootstrapAdmin(ctx, noAddress, st); err != nil {
		t.Fatalf("bootstrap with email: %v", err)
	}
	// An install that has an admin must still start, whatever its settings.
	if err := bootstrapAdmin(ctx, cfg, st); err != nil {
		t.Fatalf("existing install: %v", err)
	}
	// So must one with no bootstrap settings.
	if err := bootstrapAdmin(ctx, config.Config{}, openTestStore(t)); err != nil {
		t.Fatalf("no bootstrap settings: %v", err)
	}
}

func TestAdminsWithoutMethod(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	inactive := false
	for _, u := range []struct{ name, email, role string }{
		{"real", "real@example.com", "admin"},
		{"placeholder", "placeholder@gitly.local", "admin"},
		{"gone", "gone@gitly.local", "admin"},
		{"plain", "plain@gitly.local", "user"},
	} {
		created, err := st.CreateUser(ctx, u.name, u.email, u.name, nil, u.role, false)
		if err != nil {
			t.Fatal(err)
		}
		if u.name == "gone" {
			if _, err := st.UpdateUserAdmin(ctx, created.ID, nil, &inactive, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	for want, cfg := range map[string]config.Config{
		"real,placeholder": {},
		"placeholder":      mailOnConfig(),
		"":                 {SecretKey: strings.Repeat("a", 32)},
	} {
		got, err := adminsWithoutMethod(ctx, cfg, st)
		if err != nil || strings.Join(got, ",") != want {
			t.Errorf("got %v, %v; want %q", got, err, want)
		}
	}
}

// clearMethodEnv points the CLI at a new data dir with no email and no key.
func clearMethodEnv(t *testing.T) {
	t.Helper()
	t.Setenv("GITLY_DATA_DIR", t.TempDir())
	for _, k := range []string{"GITLY_DB_PATH", "GITLY_REPOS_DIR", "GITLY_SECRET_KEY", "GITLY_MAIL_PROVIDER"} {
		t.Setenv(k, "")
	}
}

func TestCmdAdminCreateAndSetEmail(t *testing.T) {
	clearMethodEnv(t)
	create := func(name, email string) error {
		return run([]string{"admin", "create", "--username", name, "--email", email, "--password", "AdminPass123!"})
	}
	if err := create("boss", "boss@example.com"); err == nil || !strings.Contains(err.Error(), "GITLY_SECRET_KEY") {
		t.Fatalf("create without a method: %v", err)
	}
	t.Setenv("GITLY_SECRET_KEY", strings.Repeat("k", 32))
	if err := create("boss", "boss@gitly.local"); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := create("ada", "ada@example.com"); err != nil {
		t.Fatalf("create second: %v", err)
	}

	setEmailArgs := func(name, email string) error {
		return run([]string{"admin", "set-email", "--username", name, "--email", email})
	}
	if err := setEmailArgs("boss", "ADA@example.com"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate: %v, want ErrConflict", err)
	}
	if err := setEmailArgs("boss", "nope"); !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("invalid address: %v, want ErrInvalidInput", err)
	}
	if err := setEmailArgs("ghost", "x@example.com"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("unknown user: %v", err)
	}
	for _, args := range [][]string{{"admin", "set-email"}, {"admin", "set-email", "--username", "boss"}} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "--email") {
			t.Fatalf("args %v: %v", args, err)
		}
	}
	if err := setEmailArgs(" boss ", "Boss@Example.com"); err != nil {
		t.Fatalf("set-email: %v", err)
	}
	conn, err := db.Open(config.Load().DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	u, err := store.New(conn).GetUserByUsername(context.Background(), "boss", true)
	if err != nil || u.Email != "boss@example.com" {
		t.Fatalf("user = %+v, %v", u, err)
	}
}
