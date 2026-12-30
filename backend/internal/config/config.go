package config

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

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

	// SecureCookies sets the Secure flag on the session cookie. It comes
	// from GITLY_SECURE_COOKIES when that is a valid boolean. Otherwise it
	// is true when PublicBaseURL starts with https://.
	SecureCookies bool

	// SessionIdleTimeout signs a web session out after this long without a
	// request. It comes from GITLY_SESSION_IDLE_TIMEOUT (default 24h, from
	// MinSessionIdleTimeout to MaxSessionIdleTimeout).
	SessionIdleTimeout time.Duration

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

	// Email settings. MailProvider picks the sender: "cloudflare" or
	// "resend". Email is off when it is unset, and the other mail settings
	// are then ignored. When it is set, that provider's credentials and the
	// from address must all be set, or startup fails. Credentials for both
	// providers may be set at once; only the selected one is used.
	MailProvider        string
	CloudflareAccountID string
	CloudflareAPIToken  string
	ResendAPIKey        string
	MailFrom            string
	MailFromName        string

	// InstanceName and InstanceDescription brand the instance. They come
	// from GITLY_INSTANCE_NAME and GITLY_INSTANCE_DESCRIPTION. They appear
	// in emails, so Validate rejects control characters and long values.
	InstanceName        string
	InstanceDescription string

	// SecretKey encrypts stored secrets such as TOTP secrets. Authenticator
	// app two-factor is off unless it is set (at least 32 characters).
	SecretKey string

	// AttachmentQuota is the total size in bytes of attachments one user
	// may have stored, across all repos. It comes from
	// GITLY_ATTACHMENT_QUOTA (default 250 MiB). 0 means no limit, which is
	// also what the zero value of Config gives.
	AttachmentQuota int64

	// MaxPushSize is the largest pack, in bytes, one Git push may send over
	// Git HTTP or SSH. It comes from GITLY_MAX_PUSH_SIZE (default and
	// maximum 1 GiB). It must be above 0.
	MaxPushSize int64

	// MaxRepoSize is the largest size, in bytes, one repository may grow to
	// on disk through pushes. It comes from GITLY_MAX_REPO_SIZE (default
	// 3 GiB). 0 means no limit, which is also what the zero value of Config
	// gives.
	MaxRepoSize int64

	// RepoQuota is the total size, in bytes, of all repositories one user
	// owns. Pushes that would grow a repo past it are refused. It comes from
	// GITLY_REPO_QUOTA (default 10 GiB). 0 means no limit, which is also
	// what the zero value of Config gives.
	RepoQuota int64

	// MaxDiffFiles is the most changed files a commit, compare, or pull
	// request diff may have and still be shown. It comes from
	// GITLY_MAX_DIFF_FILES (default 5000, from 1 to 10000).
	MaxDiffFiles int

	// TrustedProxies lists the proxies whose X-Forwarded-For entries are
	// believed when working out a client's IP for rate limits. It comes from
	// GITLY_TRUSTED_PROXIES. The default is loopback and private ranges.
	// The zero value trusts nothing.
	TrustedProxies auth.TrustedProxies

	// trustedProxiesErr is set when GITLY_TRUSTED_PROXIES does not parse.
	// Validate returns it.
	trustedProxiesErr error
	// mailProviderErr is set when GITLY_MAIL_PROVIDER is not a known provider.
	mailProviderErr error

	// instanceErr is set when the instance name or description is invalid.
	instanceErr error
	// mailFromNameErr is set when GITLY_MAIL_FROM_NAME has a control character.
	mailFromNameErr error

	// attachmentQuotaErr is set when GITLY_ATTACHMENT_QUOTA does not parse.
	// Validate returns it.
	attachmentQuotaErr error

	// maxPushSizeErr is set when GITLY_MAX_PUSH_SIZE does not parse or is
	// out of range. Validate returns it.
	maxPushSizeErr error

	// maxRepoSizeErr is set when GITLY_MAX_REPO_SIZE does not parse.
	// Validate returns it.
	maxRepoSizeErr error

	// repoQuotaErr is set when GITLY_REPO_QUOTA does not parse. Validate
	// returns it.
	repoQuotaErr error

	// maxDiffFilesErr is set when GITLY_MAX_DIFF_FILES is not a whole number
	// or is out of range. Validate returns it.
	maxDiffFilesErr error

	// sessionIdleTimeoutErr is set when GITLY_SESSION_IDLE_TIMEOUT does not
	// parse or is out of range. Validate returns it.
	sessionIdleTimeoutErr error
}

// Default and limits for GITLY_SESSION_IDLE_TIMEOUT. The maximum is the
// absolute session lifetime of 30 days: a longer idle timeout would never
// take effect.
const (
	DefaultSessionIdleTimeout = 24 * time.Hour
	MinSessionIdleTimeout     = 5 * time.Minute
	MaxSessionIdleTimeout     = 720 * time.Hour
)

// Names accepted by GITLY_MAIL_PROVIDER.
const (
	MailProviderCloudflare = "cloudflare"
	MailProviderResend     = "resend"
)

// Defaults and limits for the instance branding settings.
const (
	DefaultInstanceName        = "Gitly"
	DefaultInstanceDescription = "Self-hosted git server and code collaboration"
	MaxInstanceNameRunes       = 64
	MaxInstanceDescRunes       = 200
)

// checkBrandText returns an error when v is not valid UTF-8, has a control
// or format character (such as CR, LF, tab, U+2028, or a bidi override), or
// is longer than max runes. maxRunes 0 means no length limit.
func checkBrandText(key, v string, maxRunes int) error {
	if !utf8.ValidString(v) {
		return fmt.Errorf("%s: must be valid UTF-8", key)
	}
	for _, r := range v {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return fmt.Errorf("%s: must not contain control characters", key)
		}
	}
	if maxRunes > 0 && utf8.RuneCountInString(v) > maxRunes {
		return fmt.Errorf("%s: must be at most %d characters", key, maxRunes)
	}
	return nil
}

// DefaultAttachmentQuota is the per-user attachment quota used when
// GITLY_ATTACHMENT_QUOTA is not set: 250 MiB.
const DefaultAttachmentQuota int64 = 250 << 20

// DefaultMaxPushSize is the push size limit used when GITLY_MAX_PUSH_SIZE is
// not set: 1 GiB. It is also the largest value allowed, so one user cannot
// fill the data disk that also holds the database.
const DefaultMaxPushSize int64 = 1 << 30

// DefaultMaxRepoSize is the per-repository size limit used when
// GITLY_MAX_REPO_SIZE is not set: 3 GiB.
const DefaultMaxRepoSize int64 = 3 << 30

// DefaultRepoQuota is the per-user total repository size used when
// GITLY_REPO_QUOTA is not set: 10 GiB.
const DefaultRepoQuota int64 = 10 << 30

// DefaultMaxDiffFiles is the diff file limit used when GITLY_MAX_DIFF_FILES
// is not set. MaxMaxDiffFiles is the largest value allowed. Git uses memory
// for every changed path, so the limit cannot be turned off.
const (
	DefaultMaxDiffFiles = 5000
	MaxMaxDiffFiles     = 10000
)

// ParseByteSize parses a size such as "1048576", "512KiB", "250 MiB", or
// "2gib". The suffixes KiB, MiB, and GiB are case-insensitive and may follow
// the number after spaces. Only whole, non-negative numbers are accepted.
func ParseByteSize(raw string) (int64, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	mult := int64(1)
	for _, u := range []struct {
		suffix string
		mult   int64
	}{{"kib", 1 << 10}, {"mib", 1 << 20}, {"gib", 1 << 30}} {
		if strings.HasSuffix(s, u.suffix) {
			s = strings.TrimSpace(strings.TrimSuffix(s, u.suffix))
			mult = u.mult
			break
		}
	}
	if s == "" {
		return 0, fmt.Errorf("invalid size %q: want a whole number of bytes, optionally followed by KiB, MiB, or GiB", raw)
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("invalid size %q: want a whole number of bytes, optionally followed by KiB, MiB, or GiB", raw)
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n > math.MaxInt64/mult {
		return 0, fmt.Errorf("invalid size %q: too large", raw)
	}
	return n * mult, nil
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

	publicBaseURL := strings.TrimRight(get("GITLY_PUBLIC_URL", "http://localhost:3000"), "/")

	// An explicit, valid GITLY_SECURE_COOKIES wins. Unset, empty, or invalid
	// values fall back to Secure cookies whenever the public URL is HTTPS,
	// so a typo cannot quietly send the session cookie over plain HTTP.
	secureCookies := strings.HasPrefix(strings.ToLower(publicBaseURL), "https://")
	if raw := strings.TrimSpace(getenv("GITLY_SECURE_COOKIES")); raw != "" {
		if b, err := strconv.ParseBool(raw); err == nil {
			secureCookies = b
		}
	}

	sessionIdleTimeout, sessionIdleTimeoutErr := parseSessionIdleTimeout(getenv("GITLY_SESSION_IDLE_TIMEOUT"))

	trustedProxies := auth.DefaultTrustedProxies()
	mailProvider := strings.ToLower(strings.TrimSpace(getenv("GITLY_MAIL_PROVIDER")))
	var mailProviderErr error
	if mailProvider != "" && mailProvider != MailProviderCloudflare && mailProvider != MailProviderResend {
		mailProviderErr = fmt.Errorf("GITLY_MAIL_PROVIDER: unknown provider %q, use %q or %q", mailProvider, MailProviderCloudflare, MailProviderResend)
	}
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

	attachmentQuota := DefaultAttachmentQuota
	var attachmentQuotaErr error
	if raw := strings.TrimSpace(getenv("GITLY_ATTACHMENT_QUOTA")); raw != "" {
		q, err := ParseByteSize(raw)
		if err != nil {
			// Keep the default so a caller that skips Validate still has a
			// limit. Validate reports the error so the server does not start.
			attachmentQuotaErr = fmt.Errorf("GITLY_ATTACHMENT_QUOTA: %w", err)
		} else {
			attachmentQuota = q
		}
	}

	maxPushSize := DefaultMaxPushSize
	var maxPushSizeErr error
	if raw := strings.TrimSpace(getenv("GITLY_MAX_PUSH_SIZE")); raw != "" {
		n, err := ParseByteSize(raw)
		switch {
		case err != nil:
			maxPushSizeErr = fmt.Errorf("GITLY_MAX_PUSH_SIZE: %w", err)
		case n <= 0:
			maxPushSizeErr = fmt.Errorf("GITLY_MAX_PUSH_SIZE: %q must be above 0", raw)
		case n > DefaultMaxPushSize:
			maxPushSizeErr = fmt.Errorf("GITLY_MAX_PUSH_SIZE: %q is above the 1GiB maximum", raw)
		default:
			maxPushSize = n
		}
		// On error the default stays, so a caller that skips Validate
		// still has a limit. Validate reports the error so the server
		// does not start.
	}

	maxDiffFiles := DefaultMaxDiffFiles
	var maxDiffFilesErr error
	if raw := strings.TrimSpace(getenv("GITLY_MAX_DIFF_FILES")); raw != "" {
		n, err := strconv.Atoi(raw)
		switch {
		case err != nil:
			maxDiffFilesErr = fmt.Errorf("GITLY_MAX_DIFF_FILES: %q is not a whole number", raw)
		case n < 1:
			maxDiffFilesErr = fmt.Errorf("GITLY_MAX_DIFF_FILES: %q must be at least 1", raw)
		case n > MaxMaxDiffFiles:
			maxDiffFilesErr = fmt.Errorf("GITLY_MAX_DIFF_FILES: %q is above the %d maximum", raw, MaxMaxDiffFiles)
		default:
			maxDiffFiles = n
		}
		// On error the default stays, as for GITLY_MAX_PUSH_SIZE.
	}

	// On a parse error the default stays, so a caller that skips Validate
	// still has a limit. Validate reports the error so the server does not
	// start.
	maxRepoSize, maxRepoSizeErr := parseSizeEnv(getenv, "GITLY_MAX_REPO_SIZE", DefaultMaxRepoSize)
	repoQuota, repoQuotaErr := parseSizeEnv(getenv, "GITLY_REPO_QUOTA", DefaultRepoQuota)

	// Raw values are read without get() so invalid ones can be reported. On
	// an error the default stays, so a caller that skips Validate never
	// puts a bad value into a header.
	instanceName := strings.TrimSpace(getenv("GITLY_INSTANCE_NAME"))
	instanceDesc := strings.TrimSpace(getenv("GITLY_INSTANCE_DESCRIPTION"))
	var instanceErr error
	if instanceName == "" {
		instanceName = DefaultInstanceName
	} else if err := checkBrandText("GITLY_INSTANCE_NAME", instanceName, MaxInstanceNameRunes); err != nil {
		instanceErr = errors.Join(instanceErr, err)
		instanceName = DefaultInstanceName
	}
	if instanceDesc == "" {
		instanceDesc = DefaultInstanceDescription
	} else if err := checkBrandText("GITLY_INSTANCE_DESCRIPTION", instanceDesc, MaxInstanceDescRunes); err != nil {
		instanceErr = errors.Join(instanceErr, err)
		instanceDesc = DefaultInstanceDescription
	}
	mailFromName := get("GITLY_MAIL_FROM_NAME", instanceName)
	mailFromNameErr := checkBrandText("GITLY_MAIL_FROM_NAME", mailFromName, 0)
	if mailFromNameErr != nil {
		mailFromName = instanceName
	}

	return Config{
		HTTPAddr:       get("GITLY_HTTP_ADDR", "127.0.0.1:8080"),
		SSHAddr:        get("GITLY_SSH_ADDR", "127.0.0.1:2222"),
		PublicBaseURL:  publicBaseURL,
		GitHTTPBaseURL: strings.TrimRight(get("GITLY_GIT_HTTP_URL", "http://localhost:8080"), "/"),
		SSHHost:        get("GITLY_SSH_HOST", "localhost"),
		SSHPort:        sshPort,
		DataDir:        get("GITLY_DATA_DIR", "./data"),
		SecureCookies:  secureCookies,

		SessionIdleTimeout:    sessionIdleTimeout,
		sessionIdleTimeoutErr: sessionIdleTimeoutErr,

		DBFile:    strings.TrimSpace(getenv("GITLY_DB_PATH")),
		ReposRoot: strings.TrimSpace(getenv("GITLY_REPOS_DIR")),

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

		MailProvider:        mailProvider,
		mailProviderErr:     mailProviderErr,
		ResendAPIKey:        strings.TrimSpace(getenv("GITLY_RESEND_API_KEY")),
		CloudflareAccountID: strings.TrimSpace(getenv("GITLY_CF_ACCOUNT_ID")),
		CloudflareAPIToken:  strings.TrimSpace(getenv("GITLY_CF_API_TOKEN")),
		MailFrom:            strings.TrimSpace(getenv("GITLY_MAIL_FROM")),
		SecretKey:           strings.TrimSpace(getenv("GITLY_SECRET_KEY")),
		MailFromName:        mailFromName,
		mailFromNameErr:     mailFromNameErr,
		InstanceName:        instanceName,
		InstanceDescription: instanceDesc,
		instanceErr:         instanceErr,

		TrustedProxies:    trustedProxies,
		trustedProxiesErr: trustedProxiesErr,

		AttachmentQuota:    attachmentQuota,
		attachmentQuotaErr: attachmentQuotaErr,

		MaxPushSize:    maxPushSize,
		maxPushSizeErr: maxPushSizeErr,

		MaxDiffFiles:    maxDiffFiles,
		maxDiffFilesErr: maxDiffFilesErr,

		MaxRepoSize:    maxRepoSize,
		maxRepoSizeErr: maxRepoSizeErr,

		RepoQuota:    repoQuota,
		repoQuotaErr: repoQuotaErr,
	}
}

// parseSessionIdleTimeout parses GITLY_SESSION_IDLE_TIMEOUT. A blank value
// gives the default. A value that does not parse or is out of range gives
// the default and an error, so Validate stops the server from starting.
func parseSessionIdleTimeout(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultSessionIdleTimeout, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return DefaultSessionIdleTimeout, fmt.Errorf("GITLY_SESSION_IDLE_TIMEOUT: invalid duration %q: use a Go duration such as 24h or 90m", raw)
	}
	if d < MinSessionIdleTimeout || d > MaxSessionIdleTimeout {
		return DefaultSessionIdleTimeout, fmt.Errorf("GITLY_SESSION_IDLE_TIMEOUT: %q is out of range: must be between 5m and 720h", raw)
	}
	return d, nil
}

// parseSizeEnv reads a byte size from the env var key with ParseByteSize.
// An unset or blank value gives fallback. A value that does not parse gives
// fallback and an error naming the variable.
func parseSizeEnv(getenv func(string) string, key string, fallback int64) (int64, error) {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return fallback, nil
	}
	n, err := ParseByteSize(raw)
	if err != nil {
		return fallback, fmt.Errorf("%s: %w", key, err)
	}
	return n, nil
}

// Validate returns an error for settings that were set but could not be
// parsed. The serve command refuses to start when it fails.
func (c Config) Validate() error {
	return errors.Join(c.trustedProxiesErr, c.attachmentQuotaErr, c.maxPushSizeErr, c.maxDiffFilesErr, c.maxRepoSizeErr, c.repoQuotaErr, c.mailProviderErr, c.instanceErr, c.mailFromNameErr, c.sessionIdleTimeoutErr)
}

// MailConfigured reports whether every setting the selected provider needs
// to send email is set.
func (c Config) MailConfigured() bool {
	if c.MailFrom == "" {
		return false
	}
	switch c.MailProvider {
	case MailProviderCloudflare:
		return c.CloudflareAccountID != "" && c.CloudflareAPIToken != ""
	case MailProviderResend:
		return c.ResendAPIKey != ""
	}
	return false
}

// MailPartiallyConfigured reports whether a provider is selected but its
// settings are incomplete. Startup must fail in that case.
func (c Config) MailPartiallyConfigured() bool {
	return c.MailProvider != "" && !c.MailConfigured()
}

// MailSettingsIgnored reports whether mail settings are set while
// GITLY_MAIL_PROVIDER is not, so email stays off and they have no effect.
func (c Config) MailSettingsIgnored() bool {
	return c.MailProvider == "" &&
		(c.CloudflareAccountID != "" || c.CloudflareAPIToken != "" || c.ResendAPIKey != "" || c.MailFrom != "")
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
