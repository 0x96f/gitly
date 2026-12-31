package backup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"gitly/internal/config"
	"gitly/internal/store"
)

// Report says what a finished restore did. Text that comes from the archive
// is already quoted.
type Report struct {
	Users int
	// Repos is the number of repositories put in place.
	Repos int
	// DroppedOrphans holds the quoted directory names under repos/ that
	// were left out because the database has no row for them.
	DroppedOrphans []string
	// RemovedLocks is the number of stale git lock files removed.
	RemovedLocks int
	// Ended counts the sessions, links, and challenges that were deleted.
	Ended store.AuthCleanupResult
	// Warnings holds problems that did not stop the restore.
	Warnings []string
	// SavedPaths holds the paths where the old data was kept.
	SavedPaths []string
}

func (r *Report) warnf(format string, args ...any) {
	r.Warnings = append(r.Warnings, fmt.Sprintf(format, args...))
}

// Restore replaces the database, the repositories, and the SSH host key of
// the server that cfg describes with those in the gzipped tar read from in.
// It needs force when there is data to replace. Until the last step it works
// in staging directories, and an error or a canceled ctx leaves the live
// data as it was. The last step renames and cannot be canceled. The old data
// is renamed too, never deleted.
func Restore(ctx context.Context, cfg config.Config, in io.Reader, force bool) (*Report, error) {
	return restorer{now: time.Now, rename: os.Rename}.restore(ctx, cfg, in, force)
}

// restorer holds what tests replace.
type restorer struct {
	now    func() time.Time
	rename func(from, to string) error
}

func (r restorer) restore(ctx context.Context, cfg config.Config, in io.Reader, force bool) (_ *Report, err error) {
	if err := prepareDirs(cfg); err != nil {
		return nil, err
	}
	lock, err := AcquireLock(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	defer lock.Release()
	l, err := resolveLayout(cfg)
	if err != nil {
		return nil, err
	}
	sw := swapper{layout: l, rename: r.rename}
	rep := &Report{}

	j, err := l.readJournal()
	if err != nil {
		return nil, err
	}
	if j != nil {
		if err := sw.undo(*j); err != nil {
			return nil, fmt.Errorf("undo the interrupted restore of %s: %w", j.Stamp, err)
		}
		rep.warnf("an earlier restore was interrupted; its changes were undone first")
		defer func() {
			if err != nil {
				err = fmt.Errorf("%w (an earlier interrupted restore was undone first, so the old data is back)", err)
			}
		}()
	}

	if err := checkReplace(l, force); err != nil {
		return nil, err
	}
	if err := warnOldStages(l, rep); err != nil {
		return nil, err
	}
	st, err := makeStages(l)
	keepStages := false
	defer func() {
		if !keepStages {
			for _, dir := range st.all() {
				if dir != "" {
					_ = os.RemoveAll(dir)
				}
			}
		}
	}()
	if err != nil {
		return nil, err
	}

	hasKey, err := stage(ctx, cfg, in, l, st, rep)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("the restore was canceled and the live data was not changed: %w", ctx.Err())
		}
		return nil, err
	}

	// From here on ctx is not looked at: finish, or roll back.
	syscall.Sync()
	plan, err := l.planSwap(r.now(), st, hasKey)
	if err != nil {
		return nil, err
	}
	warning, err := sw.swap(plan)
	if err != nil {
		keepStages = errors.Is(err, errUndoFailed)
		return nil, err
	}
	if warning != "" {
		rep.warnf("%s", warning)
	}
	for _, it := range plan.Items {
		if it.Saved != "" {
			rep.SavedPaths = append(rep.SavedPaths, it.Saved)
		}
	}
	return rep, nil
}

// stage fills the staging directories from the archive and makes the copy
// ready for the server.
func stage(ctx context.Context, cfg config.Config, in io.Reader, l layout, st stages, rep *Report) (hasKey bool, err error) {
	got, err := extractArchive(ctx, in, st)
	if err != nil {
		return false, err
	}
	if !got.hasRepos {
		rep.warnf("the archive has no %s directory, so the restored server has no repository files", archiveRepos)
	}
	if got.hasKey {
		if err := checkHostKey(st.keyPath()); err != nil {
			return false, err
		}
	} else {
		live, err := exists(l.key)
		if err != nil {
			return false, err
		}
		if live {
			rep.warnf("the archive has no SSH host key; the current one was kept")
		} else {
			rep.warnf("the archive has no SSH host key; the server makes a new one when it starts, and SSH clients will warn about it")
		}
	}
	repoIDs, err := prepareDB(ctx, st.dbPath(), cfg.SecretKey, rep)
	if err != nil {
		return false, err
	}
	return got.hasKey, prepareRepos(ctx, st.reposPath(), repoIDs, rep)
}

// prepareDirs creates the data directory and the parent of the database when
// they are missing. It refuses to run as a user who does not own them: the
// server could not read the restored files.
func prepareDirs(cfg config.Config) error {
	dirs := []string{cfg.DataDir, filepath.Dir(cfg.DBPath())}
	for _, dir := range dirs {
		if err := checkOwner(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create directory: %w", err)
		}
	}
	return nil
}

func checkOwner(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("cannot read the owner of %s", dir)
	}
	return ownerError(dir, int(stat.Uid), os.Geteuid())
}

// ownerError returns an error that names the user to run as, unless owner is
// already the current user.
func ownerError(dir string, owner, euid int) error {
	if owner == euid {
		return nil
	}
	name := fmt.Sprintf("uid %d", owner)
	if u, err := user.LookupId(strconv.Itoa(owner)); err == nil {
		name = fmt.Sprintf("user %s (uid %d)", u.Username, owner)
	}
	return fmt.Errorf("%s belongs to %s, but this command runs as uid %d; run it as %s, or the server cannot read the restored files",
		dir, name, euid, name)
}

// resolveLayout finds the real location of the live data, so that renames
// move the data and not a symlink to it.
func resolveLayout(cfg config.Config) (layout, error) {
	dataDir, err := resolvePath(cfg.DataDir)
	if err != nil {
		return layout{}, fmt.Errorf("find data directory: %w", err)
	}
	dbPath, err := resolvePath(cfg.DBPath())
	if err != nil {
		return layout{}, fmt.Errorf("find database: %w", err)
	}
	if err := checkOwner(filepath.Dir(dbPath)); err != nil {
		return layout{}, err
	}
	if err := os.MkdirAll(filepath.Dir(cfg.ReposDir()), 0o700); err != nil {
		return layout{}, fmt.Errorf("create directory: %w", err)
	}
	repos, err := resolvePath(cfg.ReposDir())
	if err != nil {
		return layout{}, fmt.Errorf("find repositories directory: %w", err)
	}
	return layout{
		dataDir: dataDir,
		db:      dbPath,
		repos:   repos,
		key:     filepath.Join(dataDir, filepath.Base(cfg.SSHHostKeyPath())),
	}, nil
}

// resolvePath returns the absolute path of p with all symlinks followed. The
// last element need not exist, but its directory must. An interrupted swap
// can leave a symlink to a file that is moved away, and
// filepath.EvalSymlinks fails on that.
func resolvePath(p string) (string, error) {
	p, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	const maxLinks = 40
	for range maxLinks {
		info, err := os.Lstat(p)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if err != nil || info.Mode()&fs.ModeSymlink == 0 {
			dir, err := filepath.EvalSymlinks(filepath.Dir(p))
			if err != nil {
				return "", err
			}
			return filepath.Join(dir, filepath.Base(p)), nil
		}
		target, err := os.Readlink(p)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(target) {
			// The kernel resolves the link from the real directory.
			dir, err := filepath.EvalSymlinks(filepath.Dir(p))
			if err != nil {
				return "", err
			}
			target = filepath.Join(dir, target)
		}
		p = target
	}
	return "", fmt.Errorf("too many symlinks at %s", p)
}

// checkReplace looks at the live data that the restore would replace.
func checkReplace(l layout, force bool) error {
	hasData := false
	info, err := os.Lstat(l.db)
	switch {
	case err == nil && !info.Mode().IsRegular():
		return fmt.Errorf("%s is not a regular file", l.db)
	case err == nil:
		hasData = true
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}

	info, err = os.Lstat(l.repos)
	switch {
	case err == nil && !info.IsDir():
		return fmt.Errorf("%s is not a directory", l.repos)
	case err == nil:
		same, err := sameDevice(l.repos, filepath.Dir(l.repos))
		if err != nil {
			return err
		}
		if !same {
			return fmt.Errorf("%s is a mount point, so it cannot be renamed and replaced; mount its parent directory instead", l.repos)
		}
		empty, err := dirEmpty(l.repos)
		if err != nil {
			return err
		}
		hasData = hasData || !empty
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}

	if hasData && !force {
		return fmt.Errorf("there is already data at %s or %s; add --force to replace it (the old data is renamed, not deleted)", l.db, l.repos)
	}
	return nil
}

func sameDevice(a, b string) (bool, error) {
	var sa, sb syscall.Stat_t
	if err := syscall.Stat(a, &sa); err != nil {
		return false, fmt.Errorf("stat %s: %w", a, err)
	}
	if err := syscall.Stat(b, &sb); err != nil {
		return false, fmt.Errorf("stat %s: %w", b, err)
	}
	return sa.Dev == sb.Dev, nil
}

func dirEmpty(dir string) (bool, error) {
	f, err := os.Open(dir)
	if err != nil {
		return false, err
	}
	defer f.Close()
	if _, err := f.Readdirnames(1); err != nil {
		if errors.Is(err, io.EOF) {
			return true, nil
		}
		return false, err
	}
	return false, nil
}

// warnOldStages reports staging directories that a killed restore left. They
// can hold a full copy of a backup. They are not deleted, because another
// Gitly install may share the parent directory.
func warnOldStages(l layout, rep *Report) error {
	seen := map[string]bool{}
	for _, dir := range l.parentDirs() {
		if seen[dir] {
			continue
		}
		seen[dir] = true
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if stageNamePattern.MatchString(e.Name()) {
				rep.warnf("%s is left over from a restore that was killed; delete it if no other restore is running", filepath.Join(dir, e.Name()))
			}
		}
	}
	return nil
}

// makeStages creates the staging directories. On an error it returns the
// ones it made, so the caller can remove them.
func makeStages(l layout) (stages, error) {
	var st stages
	id := make([]byte, 8)
	if _, err := rand.Read(id); err != nil {
		return st, err
	}
	for _, s := range []struct {
		dst          *string
		parent, kind string
	}{
		{&st.DB, filepath.Dir(l.db), "db"},
		{&st.Repos, filepath.Dir(l.repos), "repos"},
		{&st.Key, l.dataDir, "key"},
	} {
		dir := filepath.Join(s.parent, stagePrefix+s.kind+"-"+hex.EncodeToString(id))
		if err := os.Mkdir(dir, 0o700); err != nil {
			return st, fmt.Errorf("create staging directory: %w", err)
		}
		*s.dst = dir
	}
	return st, nil
}
