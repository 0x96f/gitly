package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"

	"gitly/internal/auth"
	"gitly/internal/db"
	"gitly/internal/git"
	"gitly/internal/store"
)

// checkHostKey fails unless the server could load the key at path.
func checkHostKey(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read the SSH host key: %w", err)
	}
	if _, err := ssh.ParsePrivateKey(raw); err != nil {
		return fmt.Errorf("the SSH host key in the archive is not valid: %w", err)
	}
	return nil
}

// prepareDB checks the staged database, migrates it, and ends all sign-ins
// in it. It returns the IDs of all repositories in the database. The file is
// complete on its own afterwards, with no side files.
func prepareDB(ctx context.Context, path, secretKey string, rep *Report) (repoIDs map[int64]bool, err error) {
	if err := checkDB(ctx, path); err != nil {
		return nil, err
	}
	conn, err := db.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open the restored database: %w", err)
	}
	repoIDs, err = cleanDB(ctx, conn, secretKey, rep)
	// Closing the last connection writes the WAL into the database file and
	// deletes the side files.
	if closeErr := conn.Close(); err == nil && closeErr != nil {
		err = fmt.Errorf("close the restored database: %w", closeErr)
	}
	if err != nil {
		return nil, err
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		left, err := exists(path + suffix)
		if err != nil {
			return nil, err
		}
		if left {
			return nil, fmt.Errorf("the restored database still has a %s file, so it may be incomplete", suffix)
		}
	}
	return repoIDs, os.Chmod(path, 0o600)
}

// checkDB fails when the file is damaged, is not a Gitly database, or is
// from a newer Gitly. It runs before any migration.
func checkDB(ctx context.Context, path string) error {
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		return fmt.Errorf("open the database in the archive: %w", err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)

	var result string
	if err := conn.QueryRowContext(ctx, `PRAGMA integrity_check(1)`).Scan(&result); err != nil {
		return fmt.Errorf("the database in the archive cannot be read: %w", err)
	}
	if result != "ok" {
		return fmt.Errorf("the database in the archive is damaged: %q", clip(result))
	}
	known, unknown, err := db.RecordedMigrations(ctx, conn)
	if err != nil {
		return fmt.Errorf("check the database in the archive: %w", err)
	}
	if len(known) == 0 {
		return errors.New("the database in the archive is not a Gitly database")
	}
	if len(unknown) > 0 {
		return fmt.Errorf("the backup is from a newer Gitly: this version does not know migration %q; update Gitly first", clip(unknown[len(unknown)-1]))
	}
	return nil
}

// cleanDB ends all sign-ins in the migrated database and collects what the
// report needs.
func cleanDB(ctx context.Context, conn *sql.DB, secretKey string, rep *Report) (map[int64]bool, error) {
	st := store.New(conn)
	broken, err := countForeignKeyErrors(ctx, conn)
	if err != nil {
		return nil, err
	}
	if broken > 0 {
		// The live database had these rows already when it was backed up,
		// so they must not stop a recovery.
		rep.warnf("%d database rows point to a row that does not exist", broken)
	}
	if rep.Ended, err = st.DeleteAllAuthRecords(ctx); err != nil {
		return nil, err
	}
	if err := checkTOTPSecrets(ctx, st, secretKey, rep); err != nil {
		return nil, err
	}
	users, err := st.ListUsers(ctx, true)
	if err != nil {
		return nil, err
	}
	rep.Users = len(users)
	ids, err := st.ListRepoIDs(ctx)
	if err != nil {
		return nil, err
	}
	repoIDs := make(map[int64]bool, len(ids))
	for _, id := range ids {
		repoIDs[id] = true
	}
	return repoIDs, nil
}

func countForeignKeyErrors(ctx context.Context, conn *sql.DB) (int, error) {
	rows, err := conn.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return 0, fmt.Errorf("check foreign keys: %w", err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		n++
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("check foreign keys: %w", err)
	}
	return n, nil
}

// checkTOTPSecrets warns when users could not sign in with their
// authenticator app, because this server has another secret key than the one
// the backup was made with.
func checkTOTPSecrets(ctx context.Context, st *store.Store, secretKey string, rep *Report) error {
	secrets, err := st.ListTOTPSecrets(ctx)
	if err != nil {
		return err
	}
	box, boxErr := auth.NewSecretBox(secretKey)
	bad := 0
	for _, s := range secrets {
		if boxErr != nil {
			bad++
		} else if _, err := box.Open(s.Ciphertext, auth.TOTPContext(s.UserID)); err != nil {
			bad++
		}
	}
	if bad == 0 {
		return nil
	}
	reason := "GITLY_SECRET_KEY is not the key they were made with"
	if boxErr != nil {
		reason = "GITLY_SECRET_KEY is not set or too short"
	}
	rep.warnf("%d authenticator app secrets cannot be decrypted, because %s; set the old key, or run gitly admin reset-2fa for each of those users", bad, reason)
	return nil
}

// repoDirPattern matches "<id>.git", and "<id>.git.deleting-<hex>" as
// git.Engine.TrashRepo names it. The ID has no leading zeros.
var repoDirPattern = regexp.MustCompile(`^([1-9][0-9]*)\.git(\.deleting-[0-9a-f]+)?$`)

// maxListed caps how many removed names one warning lists.
const maxListed = 20

// prepareRepos removes everything from the staged repositories directory
// that does not belong to a repository in repoIDs, and checks the rest.
//
// A directory without a database row must not stay. SQLite could give its ID
// to a new repository, whose owner would then see the old content. The same
// goes for the trash of a deleted repository. The server's trash sweep would
// delete that too, but it runs in the background after startup.
func prepareRepos(ctx context.Context, dir string, repoIDs map[int64]bool, rep *Report) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read restored repositories: %w", err)
	}
	present := map[int64]bool{}
	trashed := map[int64]bool{}
	var ids []int64
	var junk []string
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		path := filepath.Join(dir, name)
		id, isTrash, ok := parseRepoDir(name)
		if !ok || !entry.IsDir() || !repoIDs[id] {
			if ok && entry.IsDir() {
				rep.DroppedOrphans = append(rep.DroppedOrphans, strconv.Quote(name))
			} else {
				junk = append(junk, strconv.Quote(clip(name)))
			}
			if err := os.RemoveAll(path); err != nil {
				return fmt.Errorf("remove %q from the restored repositories: %w", clip(name), err)
			}
			continue
		}
		n, err := removeStaleLocks(ctx, path)
		if err != nil {
			return err
		}
		rep.RemovedLocks += n
		if isTrash {
			trashed[id] = true
		} else {
			present[id] = true
			ids = append(ids, id)
		}
	}
	rep.Repos = len(ids)

	if len(junk) > 0 {
		list := strings.Join(junk[:min(len(junk), maxListed)], ", ")
		if len(junk) > maxListed {
			list += ", ..."
		}
		rep.warnf("%d unexpected entries under %s/ were left out: %s", len(junk), archiveRepos, list)
	}
	if missing := missingRepos(repoIDs, present, trashed); len(missing) > 0 {
		rep.warnf("the archive has no files for these repositories in the database (IDs): %s", strings.Join(missing, ", "))
	}
	return checkRepos(ctx, dir, ids, rep)
}

// parseRepoDir reads the repository ID from a directory name.
func parseRepoDir(name string) (id int64, isTrash, ok bool) {
	m := repoDirPattern.FindStringSubmatch(name)
	if m == nil {
		return 0, false, false
	}
	id, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return 0, false, false
	}
	return id, m[2] != "", true
}

// missingRepos lists the IDs that have neither a directory nor trash that
// the server can bring back.
func missingRepos(repoIDs, present, trashed map[int64]bool) []string {
	var ids []int64
	for id := range repoIDs {
		if !present[id] && !trashed[id] {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = strconv.FormatInt(id, 10)
	}
	return out
}

// removeStaleLocks deletes the *.lock files in a repository. A backup made
// during a push can hold one, and git would then refuse every later push. No
// ref name can end in .lock, so nothing else is lost.
func removeStaleLocks(ctx context.Context, repo string) (int, error) {
	removed := 0
	err := filepath.WalkDir(repo, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.Type().IsRegular() && strings.HasSuffix(d.Name(), ".lock") {
			if err := os.Remove(path); err != nil {
				return err
			}
			removed++
		}
		return nil
	})
	if err != nil {
		return removed, fmt.Errorf("remove stale lock files: %w", err)
	}
	return removed, nil
}

// checkRepos warns about every repository that has missing objects. Only a
// canceled ctx is an error: one broken repository must not block the others.
func checkRepos(ctx context.Context, dir string, ids []int64, rep *Report) error {
	engine := git.NewEngine(dir)
	for _, id := range ids {
		err := engine.CheckConnectivity(ctx, id)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, exec.ErrNotFound) {
			rep.warnf("the repositories were not checked, because git is not installed")
			return nil
		}
		if err != nil {
			rep.warnf("repository %d is damaged: %q", id, clip(err.Error()))
		}
	}
	return nil
}
