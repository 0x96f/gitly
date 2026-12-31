package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"gitly/internal/config"
)

// fullRenames is the number of renames of a restore over liveConfig: five
// live items go aside and three staged ones move in.
const fullRenames = 8

func swapArchive(t *testing.T) []byte {
	t.Helper()
	return archive(t, file(archiveDB, string(reposDB(t))), dir("repos"), file(archiveKey, hostKey(t)))
}

func TestSwapFailureRollsBack(t *testing.T) {
	raw := swapArchive(t)
	errDisk := errors.New("disk trouble")
	for _, tc := range []struct {
		name    string
		config  func(*testing.T) (config.Config, string)
		renames int
	}{{"over data", liveConfig, fullRenames}, {"into nothing", emptyConfig, 3}} {
		for fail := 1; fail <= tc.renames+1; fail++ {
			t.Run(tc.name+" at "+strconv.Itoa(fail), func(t *testing.T) {
				cfg, root := tc.config(t)
				if err := prepareDirs(cfg); err != nil {
					t.Fatal(err)
				}
				before := snapshot(t, root)
				calls := 0
				r := restorer{now: fixedNow, rename: func(from, to string) error {
					if calls++; calls == fail {
						return errDisk
					}
					return os.Rename(from, to)
				}}
				_, err := r.restore(context.Background(), cfg, bytes.NewReader(raw), true)
				if fail > tc.renames {
					if err != nil || calls != tc.renames {
						t.Fatalf("err = %v after %d renames, want success after %d", err, calls, tc.renames)
					}
					return
				}
				if !errors.Is(err, errDisk) || !strings.Contains(err.Error(), "old data is back") {
					t.Fatalf("err = %v", err)
				}
				checkSame(t, before, snapshot(t, root))
			})
		}
	}
}

// When the rollback fails too, the marker stays and the next run finishes it.
func TestSwapFailedRollbackKeepsMarker(t *testing.T) {
	cfg, root := liveConfig(t)
	before := snapshot(t, root)
	raw := swapArchive(t)
	calls := 0
	r := restorer{now: fixedNow, rename: func(from, to string) error {
		if calls++; calls >= 7 {
			return errors.New("disk gone")
		}
		return os.Rename(from, to)
	}}
	if _, err := r.restore(context.Background(), cfg, bytes.NewReader(raw), true); !errors.Is(err, errUndoFailed) {
		t.Fatalf("err = %v, want errUndoFailed", err)
	}
	if err := CheckNoInterruptedRestore(cfg.DataDir); err == nil || !strings.Contains(err.Error(), "gitly restore") {
		t.Fatalf("CheckNoInterruptedRestore = %v", err)
	}
	info, err := os.Stat(filepath.Join(cfg.DataDir, markerName))
	if err != nil || info.Mode() != 0o600 {
		t.Fatalf("marker: %v, %v", info, err)
	}
	if _, err := runRestore(cfg, nil, false); err == nil || !strings.Contains(err.Error(), "--force") || !strings.Contains(err.Error(), "old data is back") {
		t.Fatalf("next run: %v", err)
	}
	checkSame(t, before, snapshot(t, root))
	if err := CheckNoInterruptedRestore(cfg.DataDir); err != nil {
		t.Fatal(err)
	}
}

const crashExitCode = 42

// TestCrashHelper is not a test. crash runs it in a child process that dies
// after a set number of renames, with no cleanup, as after a SIGKILL.
func TestCrashHelper(t *testing.T) {
	after, err := strconv.Atoi(os.Getenv("GITLY_TEST_CRASH_AFTER"))
	if err != nil {
		t.Skip("only runs as a child process")
	}
	raw, err := os.ReadFile(os.Getenv("GITLY_TEST_ARCHIVE"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg config.Config
	if err := json.Unmarshal([]byte(os.Getenv("GITLY_TEST_CONFIG")), &cfg); err != nil {
		t.Fatal(err)
	}
	calls := 0
	r := restorer{now: fixedNow, rename: func(from, to string) error {
		if after == 0 {
			os.Exit(crashExitCode)
		}
		if err := os.Rename(from, to); err != nil {
			return err
		}
		if calls++; calls == after {
			os.Exit(crashExitCode)
		}
		return nil
	}}
	_, err = r.restore(context.Background(), cfg, bytes.NewReader(raw), true)
	t.Fatalf("the restore ended without a crash: %v", err)
}

func crash(t *testing.T, cfg config.Config, archivePath string, after int) {
	t.Helper()
	rawCfg, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashHelper$")
	cmd.Env = append(os.Environ(), "GITLY_TEST_CRASH_AFTER="+strconv.Itoa(after),
		"GITLY_TEST_ARCHIVE="+archivePath, "GITLY_TEST_CONFIG="+string(rawCfg))
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != crashExitCode {
		t.Fatalf("child: %v\n%s", err, out)
	}
	if err := CheckNoInterruptedRestore(cfg.DataDir); err == nil {
		t.Fatal("no marker after the crash")
	}
}

func TestCrashDuringSwapIsUndone(t *testing.T) {
	archivePath := filepath.Join(t.TempDir(), "backup.tar.gz")
	writeFile(t, archivePath, string(swapArchive(t)))

	// A damaged archive makes the next run stop right after the undo.
	recover := func(t *testing.T, cfg config.Config, root string, before map[string]string) {
		t.Helper()
		if _, err := runRestore(cfg, nil, true); err == nil || !strings.Contains(err.Error(), "undone first") {
			t.Fatalf("next run: %v", err)
		}
		checkSame(t, before, snapshot(t, root))
	}
	for after := 0; after <= fullRenames; after++ {
		t.Run("over data after "+strconv.Itoa(after), func(t *testing.T) {
			cfg, root := liveConfig(t)
			before := snapshot(t, root)
			crash(t, cfg, archivePath, after)
			recover(t, cfg, root, before)
		})
	}
	for after := 0; after <= 3; after++ {
		t.Run("into nothing after "+strconv.Itoa(after), func(t *testing.T) {
			cfg, root := emptyConfig(t)
			if err := prepareDirs(cfg); err != nil {
				t.Fatal(err)
			}
			before := snapshot(t, root)
			crash(t, cfg, archivePath, after)
			recover(t, cfg, root, before)
		})
	}
	// The undo of a finished swap makes the same number of renames, and can
	// be cut off after each of them.
	for after := 1; after <= fullRenames; after++ {
		t.Run("in the undo after "+strconv.Itoa(after), func(t *testing.T) {
			cfg, root := liveConfig(t)
			before := snapshot(t, root)
			crash(t, cfg, archivePath, fullRenames)
			crash(t, cfg, archivePath, after)
			recover(t, cfg, root, before)
		})
	}
}

// After a crash the operator reruns the command and gets the backup.
func TestRestoreAfterCrash(t *testing.T) {
	raw := swapArchive(t)
	archivePath := filepath.Join(t.TempDir(), "backup.tar.gz")
	writeFile(t, archivePath, string(raw))
	cfg, _ := liveConfig(t)
	crash(t, cfg, archivePath, 6)
	rep := mustRestore(t, cfg, raw)
	if rep.Users != 1 || !hasWarning(rep, "interrupted") || len(rep.SavedPaths) != 5 {
		t.Fatalf("report = %+v", rep)
	}
	if string(readFile(t, rep.SavedPaths[0])) != "old db" {
		t.Error("the saved database is not the old one")
	}
}

// Undoing twice, or with the staging directory already gone, must never move
// or delete the old data.
func TestUndoIsSafeToRepeat(t *testing.T) {
	cfg, root := liveConfig(t)
	before := snapshot(t, root)
	l, err := resolveLayout(cfg)
	if err != nil {
		t.Fatal(err)
	}
	st, err := makeStages(l)
	if err != nil {
		t.Fatal(err)
	}
	j, err := l.planSwap(fixedNow(), st, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range st.all() {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	sw := swapper{layout: l, rename: os.Rename}
	for range 2 {
		if err := sw.undo(j); err != nil {
			t.Fatal(err)
		}
		checkSame(t, before, snapshot(t, root))
	}
}

// If something else creates the live path during the swap, neither copy may
// be lost.
func TestUndoStopsOnConflict(t *testing.T) {
	cfg, _ := liveConfig(t)
	archivePath := filepath.Join(t.TempDir(), "backup.tar.gz")
	writeFile(t, archivePath, string(swapArchive(t)))
	crash(t, cfg, archivePath, 5)
	writeFile(t, cfg.DBPath(), "made by someone else")
	if _, err := runRestore(cfg, nil, true); err == nil || !strings.Contains(err.Error(), "created by something else") {
		t.Fatalf("err = %v", err)
	}
	if string(readFile(t, cfg.DBPath())) != "made by someone else" {
		t.Error("the new file was changed")
	}
	if m, _ := filepath.Glob(cfg.DBPath() + ".pre-restore-*Z"); len(m) != 1 || string(readFile(t, m[0])) != "old db" {
		t.Errorf("saved database = %v", m)
	}
	if err := CheckNoInterruptedRestore(cfg.DataDir); err == nil {
		t.Error("the marker was removed")
	}
}

func TestHostileJournalIsRefused(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "victim")
	writeFile(t, filepath.Join(outside, "x"), "keep")
	stage := func(parent, kind string) string {
		return filepath.Join(parent, ".gitly-restore-"+kind+"-0123456789abcdef")
	}
	for name, change := range map[string]func(j *journal){
		"":                      func(*journal) {},
		"version":               func(j *journal) { j.Version = 2 },
		"stamp":                 func(j *journal) { j.Stamp = "../x" },
		"staging elsewhere":     func(j *journal) { j.Stages.DB = outside },
		"staging name":          func(j *journal) { j.Stages.Repos = filepath.Join(filepath.Dir(j.Stages.Repos), "attachments") },
		"staging parent":        func(j *journal) { j.Stages.Key = stage(outside, "key") },
		"staging with dots":     func(j *journal) { j.Stages.Key = filepath.Dir(j.Stages.Key) + "/x/../" + filepath.Base(j.Stages.Key) },
		"staging of wrong kind": func(j *journal) { j.Stages.Key = stage(filepath.Dir(j.Stages.Key), "db") },
		"live path":             func(j *journal) { j.Items[0].Live = outside },
		"saved path":            func(j *journal) { j.Items[0].Saved = outside },
		"staged path":           func(j *journal) { j.Items[0].Staged = outside },
		"item name":             func(j *journal) { j.Items[0].Name = "x" },
		"no items":              func(j *journal) { j.Items = nil },
		"nothing staged":        func(j *journal) { j.Items[0].Staged = "" },
		"side file not saved":   func(j *journal) { j.Items[1].Saved = "" },
		"repeated item":         func(j *journal) { j.Items = append(j.Items, j.Items[0]) },
	} {
		t.Run(name, func(t *testing.T) {
			cfg, root := liveConfig(t)
			l, err := resolveLayout(cfg)
			if err != nil {
				t.Fatal(err)
			}
			j, err := l.planSwap(fixedNow(), stages{DB: stage(filepath.Dir(l.db), "db"), Repos: stage(l.dataDir, "repos"), Key: stage(l.dataDir, "key")}, true)
			if err != nil {
				t.Fatal(err)
			}
			change(&j)
			if err := l.writeJournal(j); err != nil {
				t.Fatal(err)
			}
			before := snapshot(t, root)
			_, err = runRestore(cfg, nil, true)
			if name == "" {
				// The unchanged journal is fine, so the cases below fail for
				// the reason they name.
				if err == nil || !strings.Contains(err.Error(), "undone first") {
					t.Fatalf("valid journal: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "cannot be used") {
				t.Fatalf("err = %v", err)
			}
			checkSame(t, before, snapshot(t, root))
			if string(readFile(t, filepath.Join(outside, "x"))) != "keep" {
				t.Error("a file outside was changed")
			}
		})
	}

	for name, raw := range map[string]string{"empty": "", "not JSON": "{", "no fields": "{}"} {
		cfg, root := liveConfig(t)
		writeFile(t, filepath.Join(cfg.DataDir, markerName), raw)
		before := snapshot(t, root)
		if _, err := runRestore(cfg, nil, true); err == nil || !strings.Contains(err.Error(), "cannot be used") {
			t.Errorf("%s: err = %v", name, err)
		}
		checkSame(t, before, snapshot(t, root))
	}
}
