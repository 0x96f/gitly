package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"gitly/internal/api"
	"gitly/internal/auth"
	"gitly/internal/backup"
	"gitly/internal/config"
	"gitly/internal/db"
	"gitly/internal/git"
	"gitly/internal/gitssh"
	"gitly/internal/mail"
	"gitly/internal/protect"
	"gitly/internal/storage"
	"gitly/internal/store"
)

func main() {
	// Git starts this binary as the pre-receive hook through a symlink
	// named pre-receive. The hook needs no config and no database: the
	// server passes the pusher's rules in the environment.
	if protect.IsHookInvocation(os.Args[0]) {
		os.Exit(protect.RunPreReceive(context.Background(), os.Stdin, os.Stderr, os.Getenv))
	}
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "gitly: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return cmdServe()
	}

	switch args[0] {
	case "serve":
		return cmdServe()
	case "migrate":
		return cmdMigrate()
	case "admin":
		return cmdAdmin(args[1:])
	case "storage":
		return cmdStorage(args[1:])
	case "restore":
		return cmdRestore(args[1:])
	case "-h", "--help", "help":
		printUsage()
		return nil
	default:
		printUsage()
		return fmt.Errorf("unknown subcommand %q", args[0])
	}
}

func printUsage() {
	fmt.Println(`Usage:
  gitly [serve]
  gitly migrate
  gitly restore --from <archive.tar.gz | -> [--force]
  gitly storage migrate --from <local|s3> --to <local|s3>
  gitly admin create --username <user> --email <email> --password <pass> [--display-name <name>]
  gitly admin set-email --username <user> --email <address>
  gitly admin reset-2fa --username <user>`)
}

// openCLIDB creates the data directories and opens the database for a command
// that may run next to a live server. It refuses while a restore is moving
// files: EnsureDirs and db.Open would then create empty ones in their place.
func openCLIDB(cfg config.Config) (*sql.DB, error) {
	if err := backup.CheckNoInterruptedRestore(cfg.DataDir); err != nil {
		return nil, err
	}
	if err := cfg.EnsureDirs(); err != nil {
		return nil, fmt.Errorf("ensure dirs: %w", err)
	}
	conn, err := db.Open(cfg.DBPath())
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	return conn, nil
}

func cmdMigrate() error {
	cfg := config.Load()
	conn, err := openCLIDB(cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	log.Printf("migrations applied successfully (%s)", cfg.DBPath())
	return nil
}

// cmdRestore replaces the data of this server with a backup archive.
func cmdRestore(args []string) error {
	const usage = "usage: gitly restore --from <archive.tar.gz | -> [--force]"
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	from := fs.String("from", "", "Backup archive to restore, or - to read it from standard input")
	force := fs.Bool("force", false, "Replace existing data (the old data is renamed, not deleted)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q; %s", fs.Arg(0), usage)
	}
	if *from == "" {
		return errors.New("--from is required; " + usage)
	}

	in := os.Stdin
	if *from != "-" {
		f, err := os.Open(*from)
		if err != nil {
			return fmt.Errorf("open archive: %w", err)
		}
		defer f.Close()
		in = f
	}

	// The signals stay caught until the end. Restore stops on them until it
	// starts to move files, and ignores them after that.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	rep, err := backup.Restore(ctx, config.Load(), in, *force)
	if err != nil {
		return err
	}
	printRestoreReport(os.Stdout, rep)
	return nil
}

// printRestoreReport tells the operator what a restore did and what to check.
func printRestoreReport(w io.Writer, rep *backup.Report) {
	fmt.Fprintln(w, "Restore finished.")
	fmt.Fprintf(w, "  users: %d\n", rep.Users)
	fmt.Fprintf(w, "  repositories: %d\n", rep.Repos)
	fmt.Fprintf(w, "  repositories dropped, not in the database: %d", len(rep.DroppedOrphans))
	if len(rep.DroppedOrphans) > 0 {
		fmt.Fprintf(w, " (%s)", strings.Join(rep.DroppedOrphans, ", "))
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  stale lock files removed: %d\n", rep.RemovedLocks)
	fmt.Fprintf(w, "  sessions ended: %d\n", rep.Ended.Sessions)
	fmt.Fprintf(w, "  invite and reset links ended: %d\n", rep.Ended.AuthTokens)
	fmt.Fprintf(w, "  two-factor challenges ended: %d\n", rep.Ended.Challenges)
	for _, warning := range rep.Warnings {
		fmt.Fprintf(w, "Warning: %s\n", warning)
	}
	if len(rep.SavedPaths) > 0 {
		fmt.Fprintln(w, "The old data was kept. You may delete it once the restored server works:")
		for _, p := range rep.SavedPaths {
			fmt.Fprintf(w, "  %s\n", p)
		}
	}
	fmt.Fprintln(w, "Access tokens, SSH keys and passwords are back to their state at backup time. "+
		"Any that were revoked or changed since then are valid again, so review them.")
}

// maxMigrateObjectSize is the largest object `storage migrate` will copy.
// Uploads are capped at 10 MiB, so anything bigger is not an attachment.
const maxMigrateObjectSize = 64 << 20

// newAttachmentStorage builds the attachment storage of the given kind
// ("local" or "s3") from cfg.
func newAttachmentStorage(ctx context.Context, cfg config.Config, kind string) (storage.Storage, error) {
	switch kind {
	case "local":
		return storage.NewLocal(cfg.AttachmentsDir())
	case "s3":
		return storage.NewS3(ctx, storage.S3Config{
			Endpoint:  cfg.S3Endpoint,
			Region:    cfg.S3Region,
			Bucket:    cfg.S3Bucket,
			AccessKey: cfg.S3AccessKey,
			SecretKey: cfg.S3SecretKey,
			BasePath:  cfg.S3BasePath,
		})
	default:
		return nil, fmt.Errorf("unknown storage type %q: valid values are \"local\" and \"s3\"", kind)
	}
}

func cmdStorage(args []string) error {
	const usage = "usage: gitly storage migrate --from <local|s3> --to <local|s3>"
	if len(args) == 0 || args[0] != "migrate" {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("storage migrate", flag.ContinueOnError)
	from := fs.String("from", "", "Source storage type (local or s3)")
	to := fs.String("to", "", "Destination storage type (local or s3)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *from == "" || *to == "" {
		return errors.New("--from and --to are required; " + usage)
	}
	if *from == *to {
		return errors.New("--from and --to must differ")
	}

	cfg := config.Load()
	ctx := context.Background()
	src, err := newAttachmentStorage(ctx, cfg, *from)
	if err != nil {
		return fmt.Errorf("source storage: %w", err)
	}
	dst, err := newAttachmentStorage(ctx, cfg, *to)
	if err != nil {
		return fmt.Errorf("destination storage: %w", err)
	}
	n, err := copyAllObjects(ctx, src, dst, log.Printf)
	if err != nil {
		return fmt.Errorf("copied %d objects before failing: %w", n, err)
	}
	log.Printf("storage migrate done: copied %d objects from %s to %s; the source was not changed", n, *from, *to)
	return nil
}

// copyAllObjects copies every object from src to dst and returns how many it
// copied. It never changes src. It refuses objects over maxMigrateObjectSize.
func copyAllObjects(ctx context.Context, src, dst storage.Storage, logf func(string, ...any)) (int, error) {
	count := 0
	err := src.List(ctx, func(key string) error {
		rc, err := src.Open(ctx, key)
		if err != nil {
			return fmt.Errorf("open %q: %w", key, err)
		}
		defer rc.Close()
		data, err := io.ReadAll(io.LimitReader(rc, maxMigrateObjectSize+1))
		if err != nil {
			return fmt.Errorf("read %q: %w", key, err)
		}
		if len(data) > maxMigrateObjectSize {
			return fmt.Errorf("object %q is larger than %d bytes", key, maxMigrateObjectSize)
		}
		if err := dst.Put(ctx, key, data, "application/octet-stream"); err != nil {
			return fmt.Errorf("put %q: %w", key, err)
		}
		count++
		logf("copied %s (%d bytes)", key, len(data))
		return nil
	})
	return count, err
}

const adminUsage = "usage: gitly admin create --username <user> --email <email> --password <pass> [--display-name <name>]\n" +
	"       gitly admin set-email --username <user> --email <address>\n" +
	"       gitly admin reset-2fa --username <user>"

// adminMethodHelp names the settings that give an admin a second factor.
const adminMethodHelp = "set GITLY_MAIL_PROVIDER, GITLY_MAIL_FROM, and that provider's keys so Gitly can email codes to a real address " +
	"(not @gitly.local), or set GITLY_SECRET_KEY to at least 32 characters so admins can use an authenticator app"

// adminHasMethod reports whether an admin with this address can use at least
// one two-factor method on this server: emailed codes or an authenticator app.
func adminHasMethod(cfg config.Config, email string) bool {
	if cfg.MailConfigured() && api.DeliverableEmail(email) {
		return true
	}
	return cfg.SecretKey != "" && checkSecretKey(cfg) == nil
}

// checkNewAdmin refuses to create an admin who could never finish two-factor
// sign-in, which every admin needs.
func checkNewAdmin(cfg config.Config, email, emailSetting string) error {
	if adminHasMethod(cfg, email) {
		return nil
	}
	return fmt.Errorf("admins need two-factor sign-in, but %q could use no method: %s; the address comes from %s",
		strings.TrimSpace(email), adminMethodHelp, emailSetting)
}

// adminsWithoutMethod returns the usernames of active admins who can use
// neither emailed codes nor an authenticator app with the current settings.
func adminsWithoutMethod(ctx context.Context, cfg config.Config, st *store.Store) ([]string, error) {
	users, err := st.ListUsers(ctx, true)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, u := range users {
		if u.Role == "admin" && u.IsActive && !adminHasMethod(cfg, u.Email) {
			names = append(names, u.Username)
		}
	}
	return names, nil
}

func cmdAdmin(args []string) error {
	if len(args) > 0 && args[0] == "reset-2fa" {
		return cmdAdminResetTwoFactor(args[1:])
	}
	if len(args) > 0 && args[0] == "set-email" {
		return cmdAdminSetEmail(args[1:])
	}
	if len(args) == 0 || args[0] != "create" {
		return errors.New(adminUsage)
	}

	fs := flag.NewFlagSet("admin create", flag.ContinueOnError)
	username := fs.String("username", "", "Admin username")
	email := fs.String("email", "", "Admin email address")
	password := fs.String("password", "", "Admin password (min 8 characters)")
	displayName := fs.String("display-name", "", "Admin display name")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}

	if strings.TrimSpace(*username) == "" || strings.TrimSpace(*email) == "" || *password == "" {
		return errors.New("--username, --email, and --password are required")
	}
	if len(*password) < 8 {
		return errors.New("password must be at least 8 characters")
	}

	cfg := config.Load()
	if err := checkNewAdmin(cfg, *email, "--email"); err != nil {
		return err
	}
	conn, err := openCLIDB(cfg)
	if err != nil {
		return err
	}
	defer conn.Close()

	st := store.New(conn)
	pwHash, err := auth.HashPassword(*password)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}

	dn := strings.TrimSpace(*displayName)
	if dn == "" {
		dn = strings.TrimSpace(*username)
	}

	user, err := st.CreateUser(context.Background(), *username, *email, dn, &pwHash, "admin", false)
	if err != nil {
		return fmt.Errorf("create admin user: %w", err)
	}
	fmt.Printf("Created admin user %q (id=%d, email=%s)\n", user.Username, user.ID, user.Email)
	return nil
}

// cmdAdminResetTwoFactor turns off every two-factor method of a user and
// signs them out everywhere. It is for a user who lost their second factor
// when no admin can sign in to the web UI.
func cmdAdminResetTwoFactor(args []string) error {
	fs := flag.NewFlagSet("admin reset-2fa", flag.ContinueOnError)
	username := fs.String("username", "", "Username whose two-factor sign-in to reset")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*username) == "" {
		return errors.New("--username is required")
	}

	cfg := config.Load()
	conn, err := openCLIDB(cfg)
	if err != nil {
		return err
	}
	defer conn.Close()

	return resetTwoFactor(context.Background(), store.New(conn), *username)
}

// resetTwoFactor resets two-factor sign-in for username.
func resetTwoFactor(ctx context.Context, st *store.Store, username string) error {
	user, err := st.GetUserByUsername(ctx, strings.TrimSpace(username), false)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("user %q not found", username)
		}
		return fmt.Errorf("find user: %w", err)
	}
	if err := st.ResetTwoFactor(ctx, user.ID); err != nil {
		return err
	}
	fmt.Printf("Turned off two-factor sign-in for %q and signed them out everywhere\n", user.Username)
	return nil
}

// cmdAdminSetEmail changes a user's email address. It is for an admin whose
// address cannot receive sign-in codes, such as the @gitly.local placeholder.
func cmdAdminSetEmail(args []string) error {
	fs := flag.NewFlagSet("admin set-email", flag.ContinueOnError)
	username := fs.String("username", "", "Username whose email address to change")
	email := fs.String("email", "", "New email address")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*username) == "" || strings.TrimSpace(*email) == "" {
		return errors.New("--username and --email are required")
	}

	cfg := config.Load()
	conn, err := openCLIDB(cfg)
	if err != nil {
		return err
	}
	defer conn.Close()

	return setEmail(context.Background(), store.New(conn), *username, *email)
}

// setEmail changes the email address of username.
func setEmail(ctx context.Context, st *store.Store, username, email string) error {
	user, err := st.GetUserByUsername(ctx, strings.TrimSpace(username), false)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("user %q not found", username)
		}
		return fmt.Errorf("find user: %w", err)
	}
	updated, err := st.SetUserEmail(ctx, user.ID, email)
	if err != nil {
		return fmt.Errorf("set email: %w", err)
	}
	fmt.Printf("Set the email address of %q to %s, signed them out everywhere, and revoked their open links and codes\n", updated.Username, updated.Email)
	return nil
}

// checkSecretKey fails startup when GITLY_SECRET_KEY is set but too short,
// instead of quietly turning authenticator apps off.
func checkSecretKey(cfg config.Config) error {
	if cfg.SecretKey == "" {
		return nil
	}
	if _, err := auth.NewSecretBox(cfg.SecretKey); err != nil {
		return fmt.Errorf("GITLY_SECRET_KEY: %w", err)
	}
	return nil
}

// maintenanceInterval is how often the server deletes expired sign-in
// records and leftover repository trash.
const maintenanceInterval = time.Hour

const (
	// shutdownTimeout caps the whole shutdown. It must stay below
	// stop_grace_period in docker-compose.yml and
	// deploy/docker-compose.r2.yml. Docker kills the process when that is
	// over, and a git that is killed can leave a ref lock behind.
	shutdownTimeout = 25 * time.Second

	// serverStopTimeout is the part of shutdownTimeout in which the HTTP and
	// SSH servers must stop. The rest is left for background jobs,
	// maintenance, and queued email. It fits the slowest push: 5 seconds of
	// grace, 5 more until git gets SIGKILL, 5 for the work after the push,
	// and 5 to stop a git command which that work started.
	serverStopTimeout = 20 * time.Second
)

// stoppable is a server that stops taking requests and waits for running
// ones until ctx ends. *http.Server and *gitssh.Server implement it.
type stoppable interface {
	Shutdown(ctx context.Context) error
}

// stopServers stops both servers at the same time and waits for both, for at
// most serverStopTimeout. One after the other, a slow push on each could take
// twice as long.
func stopServers(ctx context.Context, httpServer, sshServer stoppable) {
	ctx, cancel := context.WithTimeout(ctx, serverStopTimeout)
	defer cancel()

	var wg sync.WaitGroup
	wg.Go(func() {
		if err := httpServer.Shutdown(ctx); err != nil {
			log.Printf("http shutdown error: %v", err)
		}
	})
	wg.Go(func() {
		if err := sshServer.Shutdown(ctx); err != nil {
			log.Printf("ssh shutdown error: %v", err)
		}
	})
	wg.Wait()
}

// shutdown stops the servers and then the background work, within
// shutdownTimeout. It logs errors, because the process exits anyway.
func shutdown(httpServer, sshServer stoppable, apiServer *api.Server, maintenance *api.Maintenance, mailer *mail.Mailer) {
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()

	stopServers(ctx, httpServer, sshServer)
	// No new requests arrive now. Let jobs that requests started, such as
	// forgot-password lookups, finish before email stops.
	if err := apiServer.WaitBackground(ctx); err != nil {
		log.Printf("background jobs shutdown: %v", err)
	}
	if err := maintenance.Stop(ctx); err != nil {
		log.Printf("maintenance shutdown: %v", err)
	}
	// Send what is still queued, within the shutdown deadline.
	if err := mailer.Close(ctx); err != nil {
		log.Printf("mail shutdown: unsent email dropped: %v", err)
	}
}

func cmdServe() error {
	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := checkSecretKey(cfg); err != nil {
		return err
	}
	log.Printf("trusting X-Forwarded-For from proxies: %s", cfg.TrustedProxies)
	// Checked before EnsureDirs, which would create an empty repositories
	// directory where an interrupted restore has to put the old one back.
	if err := backup.CheckNoInterruptedRestore(cfg.DataDir); err != nil {
		return err
	}
	if err := cfg.EnsureDirs(); err != nil {
		return fmt.Errorf("ensure dirs: %w", err)
	}
	// Held until the server exits, so that a restore cannot replace the
	// data under it.
	lock, err := backup.AcquireLock(cfg.DataDir)
	if err != nil {
		return err
	}
	defer lock.Release()
	// A restore may have started and died since the first check.
	if err := backup.CheckNoInterruptedRestore(cfg.DataDir); err != nil {
		return err
	}
	if err := cfg.CheckLegacyDB(); err != nil {
		return err
	}

	conn, err := db.Open(cfg.DBPath())
	if err != nil {
		return fmt.Errorf("open db: %w", err)
	}
	defer conn.Close()

	st := store.New(conn)
	// Set before serving: the request middleware and the hourly cleanup
	// both read it from this Store.
	st.SetSessionIdleTimeout(cfg.SessionIdleTimeout)

	if err := bootstrapAdmin(context.Background(), cfg, st); err != nil {
		return fmt.Errorf("bootstrap admin: %w", err)
	}
	stuck, err := adminsWithoutMethod(context.Background(), cfg, st)
	if err != nil {
		return fmt.Errorf("check admins: %w", err)
	}
	if len(stuck) > 0 {
		log.Printf("warning: these admins can use no two-factor method, so they cannot use the web UI: %s. "+
			"To fix it, %s. Change an address with: gitly admin set-email", strings.Join(stuck, ", "), adminMethodHelp)
	}

	engine := git.NewEngine(cfg.ReposDir())
	engine.SetMaxDiffFiles(cfg.MaxDiffFiles)
	mailer, err := newMailer(cfg)
	if err != nil {
		return err
	}
	attachments, err := newAttachmentStorage(context.Background(), cfg, cfg.StorageType)
	if err != nil {
		return fmt.Errorf("attachment storage: %w", err)
	}
	apiServer := api.NewServer(cfg, st, engine, api.WithMailer(mailer), api.WithStorage(attachments))

	// Protected branch rules run as a pre-receive hook: a symlink to this
	// binary in <data dir>/git-hooks. Git runs hooks from the repo dir, so
	// the path must be absolute.
	hooksDir, err := filepath.Abs(filepath.Join(cfg.DataDir, "git-hooks"))
	if err != nil {
		return fmt.Errorf("hooks dir: %w", err)
	}
	if err := protect.InstallHook(hooksDir); err != nil {
		return fmt.Errorf("install pre-receive hook: %w", err)
	}
	apiServer.Transport().SetHooksDir(hooksDir)

	// api.NewServer passes cfg.MaxPushSize to the Git HTTP handler.
	sshServer, err := gitssh.NewServer(cfg.SSHAddr, cfg.SSHHostKeyPath(), engine, apiServer.Transport().SSHBackend(),
		gitssh.WithMaxPushSize(cfg.MaxPushSize))
	if err != nil {
		return fmt.Errorf("init ssh server: %w", err)
	}

	// There is no server-wide ReadTimeout or WriteTimeout, because those
	// would cut off long Git HTTP transfers. The API and Git HTTP handlers
	// set per-request deadlines instead.
	httpServer := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           apiServer.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	// Without this, a push that hangs in a hook, or slow work after a push,
	// would use up the whole shutdown time, and git could be killed while it
	// holds a ref lock.
	httpServer.RegisterOnShutdown(apiServer.BeginShutdown)

	// Maintenance deletes expired sign-in records and leftover repository
	// trash now and every hour, and records repository sizes once at
	// startup. It runs in the background, so startup does not wait for it.
	maintenance := apiServer.StartMaintenance(context.Background(), maintenanceInterval)

	errCh := make(chan error, 2)

	go func() {
		log.Printf("Gitly SSH server listening on %s", cfg.SSHAddr)
		if err := sshServer.Start(); err != nil {
			errCh <- fmt.Errorf("ssh server: %w", err)
		}
	}()

	go func() {
		log.Printf("Gitly HTTP server listening on %s", cfg.HTTPAddr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("http server: %w", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case sig := <-sigCh:
		log.Printf("received signal %s, shutting down...", sig)
		shutdown(httpServer, sshServer, apiServer, maintenance, mailer)
		return nil
	case err := <-errCh:
		log.Printf("server error: %v, shutting down...", err)
		shutdown(httpServer, sshServer, apiServer, maintenance, mailer)
		return err
	}
}

// newMailer builds the mailer for the selected provider. Email is off when
// GITLY_MAIL_PROVIDER is unset, whatever the other mail settings are. Startup
// fails when a provider is selected but its settings are incomplete.
func newMailer(cfg config.Config) (*mail.Mailer, error) {
	if cfg.MailPartiallyConfigured() {
		return nil, errors.New(mailPartialMessage(cfg))
	}
	if !cfg.MailConfigured() {
		if cfg.MailSettingsIgnored() {
			log.Printf("email is off: GITLY_MAIL_PROVIDER is not set, so the other mail settings are ignored; set it to cloudflare or resend to send email")
		} else {
			log.Printf("email is off: set GITLY_MAIL_PROVIDER (cloudflare or resend) and that provider's settings to send notifications and invites")
		}
		return mail.Disabled(), nil
	}
	var (
		sender mail.Sender
		err    error
		name   string
	)
	switch cfg.MailProvider {
	case config.MailProviderResend:
		name = "Resend"
		sender, err = mail.NewResendSender(mail.ResendConfig{
			APIKey:   cfg.ResendAPIKey,
			From:     cfg.MailFrom,
			FromName: cfg.MailFromName,
		})
	case config.MailProviderCloudflare:
		name = "Cloudflare Email Service"
		sender, err = mail.NewCloudflareSender(mail.CloudflareConfig{
			AccountID: cfg.CloudflareAccountID,
			APIToken:  cfg.CloudflareAPIToken,
			From:      cfg.MailFrom,
			FromName:  cfg.MailFromName,
		})
	default:
		return nil, fmt.Errorf("unknown email provider %q", cfg.MailProvider)
	}
	if err != nil {
		return nil, err
	}
	log.Printf("email is on: sending from %s through %s", cfg.MailFrom, name)
	return mail.New(sender, mail.Options{}), nil
}

// mailPartialMessage explains which settings the selected provider still needs.
func mailPartialMessage(cfg config.Config) string {
	if cfg.MailProvider == config.MailProviderResend {
		msg := "email provider resend needs GITLY_RESEND_API_KEY and GITLY_MAIL_FROM together"
		if cfg.CloudflareAccountID != "" || cfg.CloudflareAPIToken != "" {
			msg += "; set GITLY_MAIL_PROVIDER=cloudflare to use Cloudflare"
		}
		return msg
	}
	msg := "email provider cloudflare needs GITLY_CF_ACCOUNT_ID, GITLY_CF_API_TOKEN, and GITLY_MAIL_FROM together"
	if cfg.ResendAPIKey != "" {
		msg += "; set GITLY_MAIL_PROVIDER=resend to use Resend"
	}
	return msg
}

func bootstrapAdmin(ctx context.Context, cfg config.Config, st *store.Store) error {
	if cfg.AdminUsername == "" || cfg.AdminPassword == "" {
		return nil
	}
	hasAdmin, err := st.HasAnyAdmin(ctx)
	if err != nil {
		return err
	}
	if hasAdmin {
		return nil
	}
	if len(cfg.AdminPassword) < 8 {
		return errors.New("GITLY_ADMIN_PASSWORD must be at least 8 characters")
	}

	email := cfg.AdminEmail
	if email == "" {
		email = cfg.AdminUsername + "@gitly.local"
	}
	if err := checkNewAdmin(cfg, email, "GITLY_ADMIN_EMAIL"); err != nil {
		return err
	}

	pwHash, err := auth.HashPassword(cfg.AdminPassword)
	if err != nil {
		return err
	}

	user, err := st.CreateUser(ctx, cfg.AdminUsername, email, cfg.AdminUsername, &pwHash, "admin", false)
	if err != nil {
		return err
	}
	log.Printf("bootstrapped initial admin account %q", user.Username)
	return nil
}
