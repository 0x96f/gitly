package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gitly/internal/auth"
)

// Config holds runtime configuration for the Gitly server.
type Config struct {
	HTTPAddr       string
	SSHAddr        string
	PublicBaseURL  string
	GitHTTPBaseURL string
	SSHHost        string
	SSHPort        int
	DataDir        string
	SecureCookies  bool

	// DBFile and ReposRoot override the default paths under DataDir. Empty
	// means use the default. Read them through DBPath and ReposDir.
	DBFile    string
	ReposRoot string

	// Attachment storage. StorageType is "local" (files under DataDir) or
	// "s3" (any S3-compatible API, such as SeaweedFS).
	StorageType   string
	S3Endpoint    string
	S3Region      string
	S3Bucket      string
	S3AccessKey   string
	S3SecretKey   string
	S3BasePath    string
	AdminUsername string
	AdminEmail    string
	AdminPassword string

	// Cloudflare Email Service settings. Email is off unless the account ID,
	// API token, and from address are all set.
	CloudflareAccountID string
	CloudflareAPIToken  string
	MailFrom            string
	MailFromName        string

	// SecretKey encrypts stored secrets such as TOTP secrets. Authenticator
	// app two-factor is off unless it is set (at least 32 characters).
	SecretKey string

	// TrustedProxies lists the proxies whose X-Forwarded-For entries are
	// believed when working out a client's IP for rate limits. It comes from
	// GITLY_TRUSTED_PROXIES. The default is loopback and private ranges.
	// The zero value trusts nothing.
	TrustedProxies auth.TrustedProxies

	// trustedProxiesErr is set when GITLY_TRUSTED_PROXIES does not parse.
	// Validate returns it.
	trustedProxiesErr error
}

// Load reads configuration from process environment variables with safe defaults.
func Load() Config {
	return LoadFromEnv(os.Getenv)
}

// LoadFromEnv reads configuration using the provided lookup function.
func LoadFromEnv(getenv func(string) string) Config {
	get := func(key, fallback string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return fallback
	}

	sshPort := 2222
	if raw := strings.TrimSpace(getenv("GITLY_SSH_PORT")); raw != "" {
		if p, err := strconv.Atoi(raw); err == nil && p > 0 && p <= 65535 {
			sshPort = p
		}
	}

	secureCookies := false
	if raw := strings.TrimSpace(getenv("GITLY_SECURE_COOKIES")); raw != "" {
		if b, err := strconv.ParseBool(raw); err == nil {
			secureCookies = b
		}
	}

	trustedProxies := auth.DefaultTrustedProxies()
	var trustedProxiesErr error
	if raw := strings.TrimSpace(getenv("GITLY_TRUSTED_PROXIES")); raw != "" {
		tp, err := auth.ParseTrustedProxies(raw)
		if err != nil {
			// Trust nothing rather than a half-parsed list. Validate
			// reports the error so the server does not start.
			trustedProxies = auth.TrustedProxies{}
			trustedProxiesErr = fmt.Errorf("GITLY_TRUSTED_PROXIES: %w", err)
		} else {
			trustedProxies = tp
		}
	}

	return Config{
		HTTPAddr:       get("GITLY_HTTP_ADDR", "127.0.0.1:8080"),
		SSHAddr:        get("GITLY_SSH_ADDR", "127.0.0.1:2222"),
		PublicBaseURL:  strings.TrimRight(get("GITLY_PUBLIC_URL", "http://localhost:3000"), "/"),
		GitHTTPBaseURL: strings.TrimRight(get("GITLY_GIT_HTTP_URL", "http://localhost:8080"), "/"),
		SSHHost:        get("GITLY_SSH_HOST", "localhost"),
		SSHPort:        sshPort,
		DataDir:        get("GITLY_DATA_DIR", "./data"),
		SecureCookies:  secureCookies,
		DBFile:         strings.TrimSpace(getenv("GITLY_DB_PATH")),
		ReposRoot:      strings.TrimSpace(getenv("GITLY_REPOS_DIR")),

		StorageType:   strings.ToLower(get("GITLY_STORAGE_TYPE", "local")),
		S3Endpoint:    strings.TrimRight(strings.TrimSpace(getenv("GITLY_S3_ENDPOINT")), "/"),
		S3Region:      get("GITLY_S3_REGION", "us-east-1"),
		S3Bucket:      strings.TrimSpace(getenv("GITLY_S3_BUCKET")),
		S3AccessKey:   strings.TrimSpace(getenv("GITLY_S3_ACCESS_KEY")),
		S3SecretKey:   getenv("GITLY_S3_SECRET_KEY"),
		S3BasePath:    get("GITLY_S3_BASE_PATH", "attachments/"),
		AdminUsername: strings.TrimSpace(getenv("GITLY_ADMIN_USERNAME")),
		AdminEmail:    strings.TrimSpace(getenv("GITLY_ADMIN_EMAIL")),
		AdminPassword: getenv("GITLY_ADMIN_PASSWORD"),

		CloudflareAccountID: strings.TrimSpace(getenv("GITLY_CF_ACCOUNT_ID")),
		CloudflareAPIToken:  strings.TrimSpace(getenv("GITLY_CF_API_TOKEN")),
		MailFrom:            strings.TrimSpace(getenv("GITLY_MAIL_FROM")),
		SecretKey:           strings.TrimSpace(getenv("GITLY_SECRET_KEY")),
		MailFromName:        get("GITLY_MAIL_FROM_NAME", "Gitly"),

		TrustedProxies:    trustedProxies,
		trustedProxiesErr: trustedProxiesErr,
	}
}

// Validate returns an error for settings that were set but could not be
// parsed. The serve command refuses to start when it fails.
func (c Config) Validate() error {
	return c.trustedProxiesErr
}

// MailConfigured reports whether every setting needed to send email is set.
func (c Config) MailConfigured() bool {
	return c.CloudflareAccountID != "" && c.CloudflareAPIToken != "" && c.MailFrom != ""
}

// MailPartiallyConfigured reports whether some, but not all, email settings are set.
func (c Config) MailPartiallyConfigured() bool {
	someSet := c.CloudflareAccountID != "" || c.CloudflareAPIToken != "" || c.MailFrom != ""
	return someSet && !c.MailConfigured()
}

// DBPath returns the SQLite database file path: GITLY_DB_PATH if set,
// otherwise <data>/gitly.db.
func (c Config) DBPath() string {
	if c.DBFile != "" {
		return c.DBFile
	}
	return filepath.Join(c.DataDir, "gitly.db")
}

// ReposDir returns the root directory storing bare Git repositories:
// GITLY_REPOS_DIR if set, otherwise <data>/repos.
func (c Config) ReposDir() string {
	if c.ReposRoot != "" {
		return c.ReposRoot
	}
	return filepath.Join(c.DataDir, "repos")
}

// CheckLegacyDB returns an error when GITLY_DB_PATH points to a database that
// does not exist yet while the old default <data>/gitly.db does. Starting in
// that state would silently create an empty database and hide the real one,
// which is what happens when an existing install upgrades to a compose file
// that sets GITLY_DB_PATH.
func (c Config) CheckLegacyDB() error {
	if c.DBFile == "" {
		return nil
	}
	legacy := filepath.Join(c.DataDir, "gitly.db")
	if filepath.Clean(c.DBFile) == filepath.Clean(legacy) {
		return nil
	}
	if _, err := os.Stat(c.DBFile); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if _, err := os.Stat(legacy); err != nil {
		return nil
	}
	return fmt.Errorf("found an existing database at %s, but GITLY_DB_PATH is %s and that file does not exist; move the old database there before starting (see docs/backend/setup.md)", legacy, c.DBFile)
}

// LocalStorage reports whether attachments are stored on local disk.
func (c Config) LocalStorage() bool {
	return c.StorageType == "" || c.StorageType == "local"
}

// AttachmentsDir returns the root directory storing uploaded attachments.
func (c Config) AttachmentsDir() string {
	return filepath.Join(c.DataDir, "attachments")
}

// SSHHostKeyPath returns the path to the SSH server Ed25519 host key.
func (c Config) SSHHostKeyPath() string {
	return filepath.Join(c.DataDir, "ssh_host_ed25519_key")
}

// EnsureDirs creates the data and repos directories, and the attachments
// directory when storage is local, all with 0700 permissions. db.Open creates
// the database's parent directory itself.
func (c Config) EnsureDirs() error {
	dirs := []string{c.DataDir, c.ReposDir()}
	if c.LocalStorage() {
		dirs = append(dirs, c.AttachmentsDir())
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
	}
	return nil
}
