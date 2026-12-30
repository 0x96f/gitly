package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	cfg := LoadFromEnv(func(string) string { return "" })

	if cfg.HTTPAddr != "127.0.0.1:8080" {
		t.Fatalf("HTTPAddr = %q, want 127.0.0.1:8080", cfg.HTTPAddr)
	}
	if cfg.SSHAddr != "127.0.0.1:2222" {
		t.Fatalf("SSHAddr = %q, want 127.0.0.1:2222", cfg.SSHAddr)
	}
	if cfg.PublicBaseURL != "http://localhost:3000" {
		t.Fatalf("PublicBaseURL = %q, want http://localhost:3000", cfg.PublicBaseURL)
	}
	if cfg.GitHTTPBaseURL != "http://localhost:8080" {
		t.Fatalf("GitHTTPBaseURL = %q, want http://localhost:8080", cfg.GitHTTPBaseURL)
	}
	if cfg.SSHHost != "localhost" {
		t.Fatalf("SSHHost = %q, want localhost", cfg.SSHHost)
	}
	if cfg.SSHPort != 2222 {
		t.Fatalf("SSHPort = %d, want 2222", cfg.SSHPort)
	}
	if cfg.DataDir != "./data" {
		t.Fatalf("DataDir = %q, want ./data", cfg.DataDir)
	}
	if cfg.SecureCookies {
		t.Fatalf("SecureCookies = true, want false")
	}
}

func TestLoadFromEnvOverrides(t *testing.T) {
	env := map[string]string{
		"GITLY_HTTP_ADDR":      "0.0.0.0:9090",
		"GITLY_SSH_ADDR":       "0.0.0.0:2200",
		"GITLY_PUBLIC_URL":     "https://git.example.com/",
		"GITLY_GIT_HTTP_URL":   "https://git.example.com/git/",
		"GITLY_SSH_HOST":       "git.example.com",
		"GITLY_SSH_PORT":       "2200",
		"GITLY_DATA_DIR":       "/var/lib/gitly",
		"GITLY_SECURE_COOKIES": "true",
		"GITLY_ADMIN_USERNAME": "root",
		"GITLY_ADMIN_EMAIL":    "root@example.com",
		"GITLY_ADMIN_PASSWORD": "  secret  ",
	}

	cfg := LoadFromEnv(func(k string) string { return env[k] })

	if cfg.HTTPAddr != "0.0.0.0:9090" {
		t.Fatalf("HTTPAddr = %q", cfg.HTTPAddr)
	}
	if cfg.SSHAddr != "0.0.0.0:2200" {
		t.Fatalf("SSHAddr = %q", cfg.SSHAddr)
	}
	if cfg.PublicBaseURL != "https://git.example.com" {
		t.Fatalf("PublicBaseURL = %q", cfg.PublicBaseURL)
	}
	if cfg.GitHTTPBaseURL != "https://git.example.com/git" {
		t.Fatalf("GitHTTPBaseURL = %q", cfg.GitHTTPBaseURL)
	}
	if cfg.SSHHost != "git.example.com" || cfg.SSHPort != 2200 {
		t.Fatalf("SSH = %s:%d", cfg.SSHHost, cfg.SSHPort)
	}
	if !cfg.SecureCookies {
		t.Fatalf("SecureCookies = false, want true")
	}
	if cfg.AdminUsername != "root" || cfg.AdminEmail != "root@example.com" || cfg.AdminPassword != "  secret  " {
		t.Fatalf("Admin creds mismatch: %+v", cfg)
	}
	if cfg.DBPath() != filepath.Join("/var/lib/gitly", "gitly.db") {
		t.Fatalf("DBPath = %q", cfg.DBPath())
	}
	if cfg.ReposDir() != filepath.Join("/var/lib/gitly", "repos") {
		t.Fatalf("ReposDir = %q", cfg.ReposDir())
	}
	if cfg.AttachmentsDir() != filepath.Join("/var/lib/gitly", "attachments") {
		t.Fatalf("AttachmentsDir = %q", cfg.AttachmentsDir())
	}
	if cfg.SSHHostKeyPath() != filepath.Join("/var/lib/gitly", "ssh_host_ed25519_key") {
		t.Fatalf("SSHHostKeyPath = %q", cfg.SSHHostKeyPath())
	}
}

func TestEnsureDirs(t *testing.T) {
	tmp := t.TempDir()
	cfg := Config{DataDir: filepath.Join(tmp, "gitly-data")}

	if err := cfg.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs() error = %v", err)
	}

	for _, dir := range []string{cfg.DataDir, cfg.ReposDir(), cfg.AttachmentsDir()} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("Stat(%q) error = %v", dir, err)
		}
		if !info.IsDir() {
			t.Fatalf("%q is not a directory", dir)
		}
		if perm := info.Mode().Perm(); perm != 0o700 {
			t.Fatalf("dir %q perm = %o, want 0700", dir, perm)
		}
	}
}

func TestLoadMailSettings(t *testing.T) {
	cfg := LoadFromEnv(func(string) string { return "" })
	if cfg.MailConfigured() || cfg.MailPartiallyConfigured() {
		t.Fatal("mail should be off with no settings")
	}
	if cfg.MailFromName != "Gitly" {
		t.Fatalf("MailFromName = %q, want Gitly", cfg.MailFromName)
	}

	env := map[string]string{
		"GITLY_MAIL_PROVIDER":  "cloudflare",
		"GITLY_CF_ACCOUNT_ID":  " acct ",
		"GITLY_CF_API_TOKEN":   " token ",
		"GITLY_MAIL_FROM":      "gitly@example.com",
		"GITLY_MAIL_FROM_NAME": "Example Git",
	}
	cfg = LoadFromEnv(func(k string) string { return env[k] })
	if !cfg.MailConfigured() || cfg.CloudflareAccountID != "acct" || cfg.CloudflareAPIToken != "token" || cfg.MailFromName != "Example Git" {
		t.Fatalf("unexpected mail config: %+v", cfg)
	}

	delete(env, "GITLY_CF_API_TOKEN")
	cfg = LoadFromEnv(func(k string) string { return env[k] })
	if cfg.MailConfigured() || !cfg.MailPartiallyConfigured() {
		t.Fatal("missing token should leave mail partially configured")
	}
}

func mailCfg(env map[string]string) Config {
	return LoadFromEnv(func(k string) string { return env[k] })
}

func TestMailProviderSettings(t *testing.T) {
	const from = "g@example.com"
	cf := map[string]string{"GITLY_CF_ACCOUNT_ID": "a", "GITLY_CF_API_TOKEN": "t", "GITLY_MAIL_FROM": from}
	with := func(base map[string]string, kv ...string) map[string]string {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}

	cases := []struct {
		name                         string
		env                          map[string]string
		configured, partial, ignored bool
		provider                     string
	}{
		{"nothing set", map[string]string{}, false, false, false, ""},
		{"cloudflare vars without provider are ignored", cf, false, false, true, ""},
		{"resend key without provider is ignored", map[string]string{"GITLY_RESEND_API_KEY": "re_x"}, false, false, true, ""},
		{"blank provider is unset", with(cf, "GITLY_MAIL_PROVIDER", "  "), false, false, true, ""},
		{"cloudflare complete", with(cf, "GITLY_MAIL_PROVIDER", "cloudflare"), true, false, false, "cloudflare"},
		{"resend normalized", map[string]string{"GITLY_MAIL_PROVIDER": " Resend ", "GITLY_RESEND_API_KEY": " re_x ", "GITLY_MAIL_FROM": from}, true, false, false, "resend"},
		{"resend without key", map[string]string{"GITLY_MAIL_PROVIDER": "resend", "GITLY_MAIL_FROM": from}, false, true, false, "resend"},
		{"cloudflare missing token", map[string]string{"GITLY_MAIL_PROVIDER": "cloudflare", "GITLY_CF_ACCOUNT_ID": "a", "GITLY_MAIL_FROM": from}, false, true, false, "cloudflare"},
		{"resend with nothing else", map[string]string{"GITLY_MAIL_PROVIDER": "resend"}, false, true, false, "resend"},
		{"cloudflare with nothing else", map[string]string{"GITLY_MAIL_PROVIDER": "cloudflare"}, false, true, false, "cloudflare"},
		{"both credential sets, resend selected", with(cf, "GITLY_MAIL_PROVIDER", "resend", "GITLY_RESEND_API_KEY", "re_x"), true, false, false, "resend"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := mailCfg(tc.env)
			if cfg.MailProvider != tc.provider {
				t.Fatalf("MailProvider = %q, want %q", cfg.MailProvider, tc.provider)
			}
			if cfg.MailConfigured() != tc.configured || cfg.MailPartiallyConfigured() != tc.partial || cfg.MailSettingsIgnored() != tc.ignored {
				t.Fatalf("configured/partial/ignored = %v/%v/%v, want %v/%v/%v", cfg.MailConfigured(), cfg.MailPartiallyConfigured(), cfg.MailSettingsIgnored(), tc.configured, tc.partial, tc.ignored)
			}
			if err := cfg.Validate(); err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
		})
	}

	cfg := mailCfg(map[string]string{"GITLY_MAIL_PROVIDER": "sendgrid"})
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "GITLY_MAIL_PROVIDER") {
		t.Fatalf("unknown provider should fail Validate, got %v", err)
	}
}

func TestStorageDefaults(t *testing.T) {
	cfg := LoadFromEnv(func(string) string { return "" })
	if cfg.StorageType != "local" || !cfg.LocalStorage() {
		t.Fatalf("StorageType = %q, want local", cfg.StorageType)
	}
	if cfg.S3Region != "us-east-1" {
		t.Fatalf("S3Region = %q, want us-east-1", cfg.S3Region)
	}
	if cfg.S3BasePath != "attachments/" {
		t.Fatalf("S3BasePath = %q, want attachments/", cfg.S3BasePath)
	}
}

func TestStorageEnvOverrides(t *testing.T) {
	env := map[string]string{
		"GITLY_STORAGE_TYPE":  "S3",
		"GITLY_S3_ENDPOINT":   "http://seaweed:8333/",
		"GITLY_S3_REGION":     "eu-west-1",
		"GITLY_S3_BUCKET":     "gitly",
		"GITLY_S3_ACCESS_KEY": "ak",
		"GITLY_S3_SECRET_KEY": "sk",
		"GITLY_S3_BASE_PATH":  "files/",
	}
	cfg := LoadFromEnv(func(k string) string { return env[k] })
	if cfg.StorageType != "s3" || cfg.LocalStorage() {
		t.Fatalf("StorageType = %q, want s3", cfg.StorageType)
	}
	if cfg.S3Endpoint != "http://seaweed:8333" {
		t.Fatalf("S3Endpoint = %q, want trailing slash trimmed", cfg.S3Endpoint)
	}
	if cfg.S3Region != "eu-west-1" || cfg.S3Bucket != "gitly" || cfg.S3AccessKey != "ak" ||
		cfg.S3SecretKey != "sk" || cfg.S3BasePath != "files/" {
		t.Fatalf("S3 settings mismatch: %+v", cfg)
	}
}

func TestDBPathAndReposDirOverrides(t *testing.T) {
	env := map[string]string{
		"GITLY_DATA_DIR":  "/data",
		"GITLY_DB_PATH":   "/db/custom.db",
		"GITLY_REPOS_DIR": "/mnt/repos",
	}
	cfg := LoadFromEnv(func(k string) string { return env[k] })
	if cfg.DBPath() != "/db/custom.db" {
		t.Fatalf("DBPath = %q", cfg.DBPath())
	}
	if cfg.ReposDir() != "/mnt/repos" {
		t.Fatalf("ReposDir = %q", cfg.ReposDir())
	}

	plain := Config{DataDir: "/data"}
	if plain.DBPath() != filepath.Join("/data", "gitly.db") || plain.ReposDir() != filepath.Join("/data", "repos") {
		t.Fatalf("fallback paths wrong: %q %q", plain.DBPath(), plain.ReposDir())
	}
}

func TestEnsureDirsSkipsAttachmentsForS3(t *testing.T) {
	cfg := Config{DataDir: filepath.Join(t.TempDir(), "d"), StorageType: "s3"}
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs() error = %v", err)
	}
	if _, err := os.Stat(cfg.ReposDir()); err != nil {
		t.Fatalf("repos dir missing: %v", err)
	}
	if _, err := os.Stat(cfg.AttachmentsDir()); !os.IsNotExist(err) {
		t.Fatalf("attachments dir exists with s3 storage (err=%v)", err)
	}
}

func TestCheckLegacyDB(t *testing.T) {
	writeFile := func(t *testing.T, path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("old db exists and new path is missing", func(t *testing.T) {
		data := t.TempDir()
		writeFile(t, filepath.Join(data, "gitly.db"))
		cfg := Config{DataDir: data, DBFile: filepath.Join(t.TempDir(), "db", "gitly.db")}
		if err := cfg.CheckLegacyDB(); err == nil {
			t.Fatal("CheckLegacyDB() = nil, want error so the old database is not hidden")
		}
	})
	t.Run("new db already exists", func(t *testing.T) {
		data := t.TempDir()
		writeFile(t, filepath.Join(data, "gitly.db"))
		newPath := filepath.Join(t.TempDir(), "gitly.db")
		writeFile(t, newPath)
		cfg := Config{DataDir: data, DBFile: newPath}
		if err := cfg.CheckLegacyDB(); err != nil {
			t.Fatalf("CheckLegacyDB() = %v, want nil", err)
		}
	})
	t.Run("fresh install", func(t *testing.T) {
		cfg := Config{DataDir: t.TempDir(), DBFile: filepath.Join(t.TempDir(), "gitly.db")}
		if err := cfg.CheckLegacyDB(); err != nil {
			t.Fatalf("CheckLegacyDB() = %v, want nil", err)
		}
	})
	t.Run("no override", func(t *testing.T) {
		data := t.TempDir()
		writeFile(t, filepath.Join(data, "gitly.db"))
		cfg := Config{DataDir: data}
		if err := cfg.CheckLegacyDB(); err != nil {
			t.Fatalf("CheckLegacyDB() = %v, want nil", err)
		}
	})
	t.Run("override equals default path", func(t *testing.T) {
		data := t.TempDir()
		cfg := Config{DataDir: data, DBFile: filepath.Join(data, ".", "gitly.db")}
		if err := cfg.CheckLegacyDB(); err != nil {
			t.Fatalf("CheckLegacyDB() = %v, want nil", err)
		}
	})
}

func TestLoadSecretKey(t *testing.T) {
	cfg := LoadFromEnv(func(string) string { return "" })
	if cfg.SecretKey != "" {
		t.Fatalf("SecretKey = %q, want empty by default", cfg.SecretKey)
	}
	cfg = LoadFromEnv(func(k string) string {
		if k == "GITLY_SECRET_KEY" {
			return "  0123456789abcdef0123456789abcdef  "
		}
		return ""
	})
	if cfg.SecretKey != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("SecretKey = %q, want trimmed key", cfg.SecretKey)
	}
}

func TestTrustedProxies(t *testing.T) {
	cfg := LoadFromEnv(func(string) string { return "" })
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate with defaults: %v", err)
	}
	for _, ip := range []string{"127.0.0.1", "::1", "10.1.1.1", "172.20.0.1", "192.168.0.10", "fd12::1"} {
		if !cfg.TrustedProxies.ContainsString(ip) {
			t.Errorf("default should trust %s", ip)
		}
	}
	if cfg.TrustedProxies.ContainsString("8.8.8.8") {
		t.Error("default should not trust public addresses")
	}

	env := map[string]string{"GITLY_TRUSTED_PROXIES": "203.0.113.5, 198.51.100.0/24"}
	cfg = LoadFromEnv(func(k string) string { return env[k] })
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !cfg.TrustedProxies.ContainsString("203.0.113.5") || !cfg.TrustedProxies.ContainsString("198.51.100.77") {
		t.Error("explicit list not applied")
	}
	if cfg.TrustedProxies.ContainsString("127.0.0.1") {
		t.Error("explicit list must replace the default")
	}

	env["GITLY_TRUSTED_PROXIES"] = "none"
	cfg = LoadFromEnv(func(k string) string { return env[k] })
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate none: %v", err)
	}
	if !cfg.TrustedProxies.Empty() {
		t.Error("none should trust nothing")
	}

	for _, bad := range []string{"10.0.0.0/8, nope", "300.1.1.1", "10.0.0.0/40", ","} {
		env["GITLY_TRUSTED_PROXIES"] = bad
		cfg = LoadFromEnv(func(k string) string { return env[k] })
		err := cfg.Validate()
		if err == nil {
			t.Errorf("GITLY_TRUSTED_PROXIES=%q should fail", bad)
			continue
		}
		if !strings.Contains(err.Error(), "GITLY_TRUSTED_PROXIES") {
			t.Errorf("error should name the variable: %v", err)
		}
		if !cfg.TrustedProxies.Empty() {
			t.Errorf("invalid value %q must not trust anything", bad)
		}
	}
}

func TestAttachmentQuotaDefault(t *testing.T) {
	cfg := LoadFromEnv(func(string) string { return "" })
	if cfg.AttachmentQuota != 250<<20 {
		t.Fatalf("AttachmentQuota = %d, want %d (250 MiB)", cfg.AttachmentQuota, int64(250<<20))
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want nil", err)
	}
}

func TestAttachmentQuotaParse(t *testing.T) {
	cases := map[string]int64{
		"0":          0,
		"1048576":    1 << 20,
		" 512 ":      512,
		"10KiB":      10 << 10,
		"10 kib":     10 << 10,
		"250MiB":     250 << 20,
		"250mib":     250 << 20,
		"2GiB":       2 << 30,
		"2 GIB":      2 << 30,
		"0MiB":       0,
		"8589934592": 8 << 30,
	}
	for raw, want := range cases {
		cfg := LoadFromEnv(func(k string) string {
			if k == "GITLY_ATTACHMENT_QUOTA" {
				return raw
			}
			return ""
		})
		if err := cfg.Validate(); err != nil {
			t.Fatalf("%q: Validate() = %v", raw, err)
		}
		if cfg.AttachmentQuota != want {
			t.Fatalf("%q: AttachmentQuota = %d, want %d", raw, cfg.AttachmentQuota, want)
		}
	}
}

func TestAttachmentQuotaInvalid(t *testing.T) {
	for _, raw := range []string{
		"-1", "abc", "10MB", "10 M", "1.5GiB", "GiB", "10TiB", "0x10",
		"9223372036854775808",  // does not fit in int64
		"99999999999999999GiB", // overflows when multiplied
	} {
		cfg := LoadFromEnv(func(k string) string {
			if k == "GITLY_ATTACHMENT_QUOTA" {
				return raw
			}
			return ""
		})
		err := cfg.Validate()
		if err == nil || !strings.Contains(err.Error(), "GITLY_ATTACHMENT_QUOTA") {
			t.Fatalf("%q: Validate() = %v, want a GITLY_ATTACHMENT_QUOTA error", raw, err)
		}
	}
}

func maxPushEnv(raw string) func(string) string {
	return func(k string) string {
		if k == "GITLY_MAX_PUSH_SIZE" {
			return raw
		}
		return ""
	}
}

func TestMaxPushSizeDefault(t *testing.T) {
	cfg := LoadFromEnv(func(string) string { return "" })
	if cfg.MaxPushSize != 1<<30 {
		t.Fatalf("MaxPushSize = %d, want %d (1 GiB)", cfg.MaxPushSize, int64(1<<30))
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want nil", err)
	}
}

func TestMaxPushSizeParse(t *testing.T) {
	cases := map[string]int64{
		"1":          1,
		"1048576":    1 << 20,
		"512KiB":     512 << 10,
		"100 mib":    100 << 20,
		"500MIB":     500 << 20,
		"1GiB":       1 << 30,
		"1 gib":      1 << 30,
		"1073741824": 1 << 30,
	}
	for raw, want := range cases {
		cfg := LoadFromEnv(maxPushEnv(raw))
		if err := cfg.Validate(); err != nil {
			t.Fatalf("%q: Validate() = %v", raw, err)
		}
		if cfg.MaxPushSize != want {
			t.Fatalf("%q: MaxPushSize = %d, want %d", raw, cfg.MaxPushSize, want)
		}
	}
}

func TestMaxPushSizeInvalid(t *testing.T) {
	for _, raw := range []string{
		"0", "0MiB", "-1", "abc", "1GB", "1.5GiB", "GiB",
		"1073741825", "2GiB", "1025MiB", // above the 1 GiB ceiling
		"99999999999999999GiB", // overflows when multiplied
	} {
		cfg := LoadFromEnv(maxPushEnv(raw))
		err := cfg.Validate()
		if err == nil || !strings.Contains(err.Error(), "GITLY_MAX_PUSH_SIZE") {
			t.Fatalf("%q: Validate() = %v, want a GITLY_MAX_PUSH_SIZE error", raw, err)
		}
		// A caller that skips Validate still gets a safe limit.
		if cfg.MaxPushSize <= 0 || cfg.MaxPushSize > 1<<30 {
			t.Fatalf("%q: MaxPushSize = %d, want a value in (0, 1 GiB]", raw, cfg.MaxPushSize)
		}
	}
}

func TestMaxDiffFilesDefault(t *testing.T) {
	for _, raw := range []string{"", "   "} {
		cfg := LoadFromEnv(envOf(map[string]string{"GITLY_MAX_DIFF_FILES": raw}))
		if cfg.MaxDiffFiles != 5000 {
			t.Fatalf("%q: MaxDiffFiles = %d, want 5000", raw, cfg.MaxDiffFiles)
		}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("%q: Validate() = %v, want nil", raw, err)
		}
	}
}

func TestMaxDiffFilesParse(t *testing.T) {
	cases := map[string]int{
		"1":        1,
		" 250 ":    250,
		"5000":     5000,
		"10000":    10000,
		"\t9999\n": 9999,
	}
	for raw, want := range cases {
		cfg := LoadFromEnv(envOf(map[string]string{"GITLY_MAX_DIFF_FILES": raw}))
		if err := cfg.Validate(); err != nil {
			t.Fatalf("%q: Validate() = %v", raw, err)
		}
		if cfg.MaxDiffFiles != want {
			t.Fatalf("%q: MaxDiffFiles = %d, want %d", raw, cfg.MaxDiffFiles, want)
		}
	}
}

func TestMaxDiffFilesInvalid(t *testing.T) {
	for _, raw := range []string{
		"0", "-1", "10001", "abc", "5e3", "5000.0", "5k", "5 000", "0x10",
		"99999999999999999999", // overflows an int
	} {
		cfg := LoadFromEnv(envOf(map[string]string{"GITLY_MAX_DIFF_FILES": raw}))
		err := cfg.Validate()
		if err == nil || !strings.Contains(err.Error(), "GITLY_MAX_DIFF_FILES") {
			t.Fatalf("%q: Validate() = %v, want a GITLY_MAX_DIFF_FILES error", raw, err)
		}
		// A caller that skips Validate still gets a safe limit.
		if cfg.MaxDiffFiles != DefaultMaxDiffFiles {
			t.Fatalf("%q: MaxDiffFiles = %d, want %d", raw, cfg.MaxDiffFiles, DefaultMaxDiffFiles)
		}
	}
}

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestInstanceBrandDefaultsAndOverrides(t *testing.T) {
	cfg := LoadFromEnv(envOf(nil))
	if cfg.InstanceName != "Gitly" || cfg.InstanceDescription != "Self-hosted git server and code collaboration" {
		t.Fatalf("defaults = %q, %q", cfg.InstanceName, cfg.InstanceDescription)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}

	cfg = LoadFromEnv(envOf(map[string]string{"GITLY_INSTANCE_NAME": "  The Forge ", "GITLY_INSTANCE_DESCRIPTION": " Our code "}))
	if cfg.InstanceName != "The Forge" || cfg.InstanceDescription != "Our code" || cfg.MailFromName != "The Forge" {
		t.Fatalf("got %q, %q, from %q", cfg.InstanceName, cfg.InstanceDescription, cfg.MailFromName)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}

	cfg = LoadFromEnv(envOf(map[string]string{"GITLY_INSTANCE_NAME": "The Forge", "GITLY_MAIL_FROM_NAME": "Ops"}))
	if cfg.MailFromName != "Ops" {
		t.Fatalf("MailFromName = %q, want Ops", cfg.MailFromName)
	}

	cfg = LoadFromEnv(envOf(map[string]string{"GITLY_INSTANCE_NAME": "  ", "GITLY_INSTANCE_DESCRIPTION": "\t"}))
	if cfg.InstanceName != "Gitly" || cfg.InstanceDescription == "" || cfg.Validate() != nil {
		t.Fatalf("blank values should give defaults, got %q, %q, %v", cfg.InstanceName, cfg.InstanceDescription, cfg.Validate())
	}
}

// The instance name and description go into email Subject and From headers,
// so hostile values must fail Validate and never reach the config fields.
func TestInstanceBrandHostile(t *testing.T) {
	cases := map[string]map[string]string{
		"crlf header injection": {"GITLY_INSTANCE_NAME": "Forge\r\nBcc: x@evil"},
		"lf in name":            {"GITLY_INSTANCE_NAME": "Forge\nBcc: x@evil"},
		"tab in name":           {"GITLY_INSTANCE_NAME": "A\tB"},
		"nul in name":           {"GITLY_INSTANCE_NAME": "A\x00B"},
		"line separator":        {"GITLY_INSTANCE_NAME": "A\u2028B"},
		"bidi override":         {"GITLY_INSTANCE_NAME": "A\u202eB"},
		"crlf in description":   {"GITLY_INSTANCE_DESCRIPTION": "x\r\nBcc: x@evil"},
		"name too long":         {"GITLY_INSTANCE_NAME": strings.Repeat("a", 65)},
		"description too long":  {"GITLY_INSTANCE_DESCRIPTION": strings.Repeat("a", 201)},
		"invalid utf8 name":     {"GITLY_INSTANCE_NAME": "bad\xff\xfename"},
		"invalid utf8 desc":     {"GITLY_INSTANCE_DESCRIPTION": "bad\xffdesc"},
		"crlf in mail from":     {"GITLY_MAIL_FROM_NAME": "Ops\r\nBcc: x@evil"},
	}
	for name, env := range cases {
		cfg := LoadFromEnv(envOf(env))
		if cfg.Validate() == nil {
			t.Errorf("%s: Validate accepted %v", name, env)
		}
		for _, v := range []string{cfg.InstanceName, cfg.InstanceDescription, cfg.MailFromName} {
			if strings.ContainsAny(v, "\r\n\x00") || strings.Contains(v, "evil") {
				t.Errorf("%s: hostile value leaked into config: %q", name, v)
			}
		}
	}

	// Limits are counted in runes, and the boundary is allowed.
	ok := map[string]string{
		"GITLY_INSTANCE_NAME":        strings.Repeat("é", 64),
		"GITLY_INSTANCE_DESCRIPTION": strings.Repeat("é", 200),
	}
	if err := LoadFromEnv(envOf(ok)).Validate(); err != nil {
		t.Fatalf("boundary values rejected: %v", err)
	}
}

func TestSecureCookiesAuto(t *testing.T) {
	cases := []struct {
		name, publicURL, secure string
		want                    bool
	}{
		{"unset with https public URL", "https://git.example.com", "", true},
		{"unset with uppercase HTTPS scheme", "HTTPS://git.example.com/", "", true},
		{"unset with http public URL", "http://git.example.com", "", false},
		{"unset with default public URL", "", "", false},
		{"blank with https public URL", "https://git.example.com", "   ", true},
		{"explicit false with https public URL", "https://git.example.com", "false", false},
		{"explicit true with http public URL", "http://git.example.com", "true", true},
		{"explicit 0 with https public URL", "https://git.example.com", "0", false},
		// A typo must not quietly turn Secure off on an HTTPS site.
		{"invalid with https public URL", "https://git.example.com", "yes please", true},
		{"invalid with http public URL", "http://git.example.com", "maybe", false},
		// Only the scheme counts, not an https:// string elsewhere.
		{"https in path of http URL", "http://evil.example/https://", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]string{"GITLY_PUBLIC_URL": tc.publicURL, "GITLY_SECURE_COOKIES": tc.secure}
			cfg := LoadFromEnv(func(k string) string { return env[k] })
			if cfg.SecureCookies != tc.want {
				t.Fatalf("SecureCookies = %v, want %v (PublicBaseURL %q)", cfg.SecureCookies, tc.want, cfg.PublicBaseURL)
			}
			if err := cfg.Validate(); err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
		})
	}
}

func TestSessionIdleTimeout(t *testing.T) {
	cfg := LoadFromEnv(func(string) string { return "" })
	if cfg.SessionIdleTimeout != 24*time.Hour {
		t.Fatalf("default SessionIdleTimeout = %v, want 24h", cfg.SessionIdleTimeout)
	}

	good := map[string]time.Duration{
		"90m":    90 * time.Minute,
		" 2h ":   2 * time.Hour,
		"5m":     5 * time.Minute,
		"720h":   720 * time.Hour,
		"1h30m":  90 * time.Minute,
		"168h0m": 168 * time.Hour,
	}
	for raw, want := range good {
		cfg := LoadFromEnv(func(k string) string {
			if k == "GITLY_SESSION_IDLE_TIMEOUT" {
				return raw
			}
			return ""
		})
		if err := cfg.Validate(); err != nil {
			t.Errorf("GITLY_SESSION_IDLE_TIMEOUT=%q: Validate() = %v, want nil", raw, err)
		}
		if cfg.SessionIdleTimeout != want {
			t.Errorf("GITLY_SESSION_IDLE_TIMEOUT=%q: got %v, want %v", raw, cfg.SessionIdleTimeout, want)
		}
	}

	for _, bad := range []string{"1m", "4m59s", "721h", "720h1s", "banana", "-1h", "0", "24", "1e9h", "9999999999h"} {
		cfg := LoadFromEnv(func(k string) string {
			if k == "GITLY_SESSION_IDLE_TIMEOUT" {
				return bad
			}
			return ""
		})
		err := cfg.Validate()
		if err == nil {
			t.Errorf("GITLY_SESSION_IDLE_TIMEOUT=%q should fail", bad)
			continue
		}
		if !strings.Contains(err.Error(), "GITLY_SESSION_IDLE_TIMEOUT") {
			t.Errorf("error should name the variable: %v", err)
		}
		if cfg.SessionIdleTimeout != 24*time.Hour {
			t.Errorf("GITLY_SESSION_IDLE_TIMEOUT=%q: SessionIdleTimeout = %v, want the 24h default", bad, cfg.SessionIdleTimeout)
		}
	}
}
