// Package backup restores a Gitly backup archive, as deploy/backup.py makes
// it, over the data of this server. It also holds the lock that keeps the
// server and a restore from running at the same time.
package backup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

const (
	lockName   = "gitly.lock"
	markerName = "gitly.restore-in-progress"
)

// ErrLocked means that another process holds the data directory lock.
var ErrLocked = errors.New("gitly is running (or another restore is); stop it first")

// Lock is an exclusive lock on a data directory. The kernel drops it when
// the process ends, so a crash never leaves it held.
type Lock struct {
	f *os.File
}

// AcquireLock locks dataDir, which must exist, without waiting. It returns
// ErrLocked when another process holds the lock.
func AcquireLock(dataDir string) (*Lock, error) {
	path := filepath.Join(dataDir, lockName)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("lock file %s is not a regular file", path)
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	return &Lock{f: f}, nil
}

// Release drops the lock. The lock file stays. If it were deleted, a process
// that already opened it could lock the deleted file while another process
// locks a new one.
func (l *Lock) Release() error {
	return l.f.Close()
}

// CheckNoInterruptedRestore returns an error when a restore into dataDir was
// cut off while it moved files. The database or the repositories may then be
// missing. Opening the database would create an empty one in its place, so
// every command that opens it must call this first, before it creates any
// directory.
func CheckNoInterruptedRestore(dataDir string) error {
	path := filepath.Join(dataDir, markerName)
	if _, err := os.Lstat(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("check for an interrupted restore: %w", err)
	}
	return fmt.Errorf("a restore is running or was interrupted (%s exists); run gitly restore again, which first puts the old data back", path)
}
