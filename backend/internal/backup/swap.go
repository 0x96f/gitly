package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"time"
)

const (
	stampFormat    = "20060102T150405Z"
	savedInfix     = ".pre-restore-"
	stagePrefix    = ".gitly-restore-"
	journalVersion = 1
	// maxJournalSize is far above any journal that writeJournal makes.
	maxJournalSize = 1 << 20
)

var (
	stampPattern     = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z$`)
	stageNamePattern = regexp.MustCompile(`^\.gitly-restore-(db|repos|key)-[0-9a-f]{16}$`)
)

// layout holds the real, absolute locations of the live data.
type layout struct {
	dataDir string
	db      string
	repos   string
	key     string
}

func (l layout) marker() string { return filepath.Join(l.dataDir, markerName) }

// parentDirs returns the directories whose entries a swap changes.
func (l layout) parentDirs() []string {
	return []string{l.dataDir, filepath.Dir(l.db), filepath.Dir(l.repos)}
}

// item is one file or directory that a swap replaces. The swap renames Live
// to Saved, and then Staged to Live.
type item struct {
	Name string `json:"name"`
	Live string `json:"live"`
	// Saved is empty when there was no live file.
	Saved string `json:"saved,omitempty"`
	// Staged is empty when the backup has nothing to put in place.
	Staged string `json:"staged,omitempty"`
}

// journal is the content of the marker file. It lists every rename of a
// swap, so that a later run can undo one that was cut off.
type journal struct {
	Version int    `json:"version"`
	Stamp   string `json:"stamp"`
	Stages  stages `json:"stages"`
	Items   []item `json:"items"`
}

// allItems lists every item a swap can have, with all of its paths. SQLite
// finds the side files of a database by name, so a saved side file is named
// after the saved database.
func (l layout) allItems(stamp string, st stages) []item {
	suffix := savedInfix + stamp
	return []item{
		{Name: "db", Live: l.db, Saved: l.db + suffix, Staged: st.dbPath()},
		{Name: "db-wal", Live: l.db + "-wal", Saved: l.db + suffix + "-wal"},
		{Name: "db-shm", Live: l.db + "-shm", Saved: l.db + suffix + "-shm"},
		{Name: "db-journal", Live: l.db + "-journal", Saved: l.db + suffix + "-journal"},
		{Name: "repos", Live: l.repos, Saved: l.repos + suffix, Staged: st.reposPath()},
		{Name: "key", Live: l.key, Saved: l.key + suffix, Staged: st.keyPath()},
	}
}

// planSwap looks at the live data and lists what to rename. It picks a time
// stamp whose saved paths are all free.
func (l layout) planSwap(now time.Time, st stages, hasKey bool) (journal, error) {
	for {
		j := journal{Version: journalVersion, Stamp: now.UTC().Format(stampFormat), Stages: st}
		free := true
		for _, it := range l.allItems(j.Stamp, st) {
			taken, err := exists(it.Saved)
			if err != nil {
				return journal{}, err
			}
			free = free && !taken
			if it.Name == "key" && !hasKey {
				continue
			}
			live, err := exists(it.Live)
			if err != nil {
				return journal{}, err
			}
			if !live {
				it.Saved = ""
			}
			if it.Saved != "" || it.Staged != "" {
				j.Items = append(j.Items, it)
			}
		}
		if free {
			return j, nil
		}
		now = now.Add(time.Second)
	}
}

// checkJournal refuses a journal that names any path which a swap of this
// layout would not use. The paths are renamed and deleted later, so nothing
// in the file is trusted.
func (l layout) checkJournal(j journal) error {
	if j.Version != journalVersion {
		return fmt.Errorf("unknown version %d", j.Version)
	}
	if !stampPattern.MatchString(j.Stamp) {
		return fmt.Errorf("bad time stamp %q", clip(j.Stamp))
	}
	for _, s := range []struct{ kind, dir, parent string }{
		{"db", j.Stages.DB, filepath.Dir(l.db)},
		{"repos", j.Stages.Repos, filepath.Dir(l.repos)},
		{"key", j.Stages.Key, l.dataDir},
	} {
		m := stageNamePattern.FindStringSubmatch(filepath.Base(s.dir))
		if m == nil || m[1] != s.kind || s.dir != filepath.Join(s.parent, filepath.Base(s.dir)) {
			return fmt.Errorf("unexpected staging directory %q", clip(s.dir))
		}
	}
	want := map[string]item{}
	for _, it := range l.allItems(j.Stamp, j.Stages) {
		want[it.Name] = it
	}
	for _, it := range j.Items {
		w, ok := want[it.Name]
		if !ok {
			return fmt.Errorf("unknown or repeated item %q", clip(it.Name))
		}
		delete(want, it.Name)
		// Saved is the only path that depends on what was on disk. An item
		// with nothing staged is there only because it had a live file.
		savedOK := it.Saved == w.Saved || (it.Saved == "" && w.Staged != "")
		if it.Live != w.Live || it.Staged != w.Staged || !savedOK {
			return fmt.Errorf("unexpected path in item %q", it.Name)
		}
	}
	for _, name := range []string{"db", "repos"} {
		if _, missing := want[name]; missing {
			return fmt.Errorf("item %q is missing", name)
		}
	}
	return nil
}

// readJournal reads and checks the marker file. It returns nil when there is
// no marker.
func (l layout) readJournal() (*journal, error) {
	f, err := os.OpenFile(l.marker(), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open the marker of an interrupted restore: %w", err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxJournalSize))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", l.marker(), err)
	}
	var j journal
	err = json.Unmarshal(raw, &j)
	if err == nil {
		err = l.checkJournal(j)
	}
	if err != nil {
		return nil, l.badJournal(err)
	}
	return &j, nil
}

func (l layout) badJournal(err error) error {
	return fmt.Errorf("a restore was interrupted, but its journal %s cannot be used: %w. "+
		"Check GITLY_DATA_DIR, GITLY_DB_PATH and GITLY_REPOS_DIR, or move the *%s* files back by hand and then delete the journal",
		l.marker(), err, savedInfix)
}

// writeJournal creates the marker file in one step and flushes it.
func (l layout) writeJournal(j journal) error {
	raw, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	// Only the holder of the lock gets here, so an old temp file is stale.
	tmp := l.marker() + ".tmp"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(tmp) // Fails harmlessly after the rename.
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, l.marker()); err != nil {
		return err
	}
	return syncDirs(l.dataDir)
}

// swapper moves the staged data into place. Tests replace rename.
type swapper struct {
	layout
	rename func(from, to string) error
}

// move renames from to to and refuses to replace anything.
func (s swapper) move(from, to string) error {
	taken, err := exists(to)
	if err != nil {
		return err
	}
	if taken {
		return fmt.Errorf("move %s: %s already exists", from, to)
	}
	return s.rename(from, to)
}

// errUndoFailed marks a swap that failed and could not be undone. The marker
// and the staging directories must then stay.
var errUndoFailed = errors.New("the old data could not be put back")

// swap carries out j. If any step fails, it undoes the ones before it. A
// non-empty warning means that the swap worked but may not be on disk yet.
func (s swapper) swap(j journal) (warning string, err error) {
	if err := s.forward(j); err != nil {
		if undoErr := s.undo(j); undoErr != nil {
			return "", fmt.Errorf("move the restored data into place: %w; %w: %w; fix the cause and run gitly restore again, which retries this first",
				err, errUndoFailed, undoErr)
		}
		return "", fmt.Errorf("move the restored data into place: %w; the old data is back in place", err)
	}
	// The marker is gone, so the restore counts as done.
	if err := syncDirs(s.dataDir); err != nil {
		return fmt.Sprintf("could not flush %s to disk: %v", s.dataDir, err), nil
	}
	return "", nil
}

func (s swapper) forward(j journal) error {
	if err := s.writeJournal(j); err != nil {
		return fmt.Errorf("write %s: %w", s.marker(), err)
	}
	for _, it := range j.Items {
		if it.Saved != "" {
			if err := s.move(it.Live, it.Saved); err != nil {
				return err
			}
		}
	}
	for _, it := range j.Items {
		if it.Staged != "" {
			if err := s.move(it.Staged, it.Live); err != nil {
				return err
			}
		}
	}
	if err := syncDirs(s.parentDirs()...); err != nil {
		return err
	}
	return os.Remove(s.marker())
}

// undo puts the old data back, whatever part of j was done. It is safe to
// run again after a crash in the middle of it. It decides per item from what
// exists on disk: as long as the saved copy exists, the live path is not the
// old data. Once the saved copy is gone, the live path is the old data and
// must not be touched.
func (s swapper) undo(j journal) error {
	for i := len(j.Items) - 1; i >= 0; i-- {
		if err := s.undoItem(j.Items[i]); err != nil {
			return err
		}
	}
	if err := syncDirs(s.parentDirs()...); err != nil {
		return err
	}
	if err := os.Remove(s.marker()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := syncDirs(s.dataDir); err != nil {
		return err
	}
	// The staging directories go last. While the marker exists, a missing
	// staged file means that it was moved into place.
	for _, dir := range j.Stages.all() {
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("remove staging directory: %w", err)
		}
	}
	return nil
}

func (s swapper) undoItem(it item) error {
	live, err := exists(it.Live)
	if err != nil {
		return err
	}
	saved, staged := false, false
	if it.Saved != "" {
		if saved, err = exists(it.Saved); err != nil {
			return err
		}
		if !saved {
			if !live {
				return fmt.Errorf("neither %s nor %s exists", it.Live, it.Saved)
			}
			return nil
		}
	}
	if it.Staged != "" {
		if staged, err = exists(it.Staged); err != nil {
			return err
		}
	}
	if live {
		switch {
		case it.Staged != "" && !staged:
			// The live path holds the restored data.
			if err := os.MkdirAll(filepath.Dir(it.Staged), 0o700); err != nil {
				return err
			}
			if err := s.move(it.Live, it.Staged); err != nil {
				return err
			}
		case saved:
			return fmt.Errorf("%s was created by something else while the old data is at %s; move it away", it.Live, it.Saved)
		}
	}
	if saved {
		return s.move(it.Saved, it.Live)
	}
	return nil
}

// exists reports whether path exists. It does not follow a symlink.
func exists(path string) (bool, error) {
	if _, err := os.Lstat(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// syncDirs flushes directory entries, so that renames survive a power loss.
func syncDirs(dirs ...string) error {
	for _, dir := range dirs {
		f, err := os.Open(dir)
		if err != nil {
			return err
		}
		err = f.Sync()
		_ = f.Close()
		// Some file systems cannot flush a directory.
		if err != nil && !errors.Is(err, syscall.EINVAL) && !errors.Is(err, syscall.ENOTSUP) {
			return fmt.Errorf("flush %s: %w", dir, err)
		}
	}
	return nil
}
