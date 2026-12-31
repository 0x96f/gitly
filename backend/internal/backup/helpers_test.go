package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/pem"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"gitly/internal/config"
	"gitly/internal/db"
	"gitly/internal/store"
)

// entry is one archive entry.
type entry struct {
	name string
	body []byte
	typ  byte
	link string
	mode int64
}

func file(name, body string) entry { return entry{name: name, body: []byte(body), typ: tar.TypeReg} }
func dir(name string) entry        { return entry{name: name + "/", typ: tar.TypeDir, mode: 0o755} }

func tarBytes(t *testing.T, entries []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		mode := e.mode
		if mode == 0 {
			mode = 0o644
		}
		hdr := &tar.Header{Name: e.name, Typeflag: e.typ, Linkname: e.link, Mode: mode, Size: int64(len(e.body)), Format: tar.FormatPAX}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write header %q: %v", e.name, err)
		}
		if _, err := tw.Write(e.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func gzipBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func archive(t *testing.T, entries ...entry) []byte {
	t.Helper()
	return gzipBytes(t, tarBytes(t, entries))
}

// dbBytes builds a Gitly database, lets seed fill it, and returns the file.
func dbBytes(t *testing.T, seed func(st *store.Store, conn *sql.DB)) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "src.db")
	conn, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if seed != nil {
		seed(store.New(conn), conn)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	return readFile(t, path)
}

// addRepos inserts one user who owns repositories with these IDs.
func addRepos(t *testing.T, st *store.Store, conn *sql.DB, ids ...int64) *store.User {
	t.Helper()
	ctx := context.Background()
	hash := "x"
	u, err := st.CreateUser(ctx, "alice", "alice@example.com", "Alice", &hash, "user", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		r, err := st.CreateRepo(ctx, u.ID, fmt.Sprintf("repo%d", id), "", "", true, "main", nil)
		if err != nil {
			t.Fatal(err)
		}
		mustExec(t, conn, `DELETE FROM watches`)
		mustExec(t, conn, `UPDATE repositories SET id = ? WHERE id = ?`, id, r.ID)
	}
	return u
}

func reposDB(t *testing.T, ids ...int64) []byte {
	t.Helper()
	return dbBytes(t, func(st *store.Store, conn *sql.DB) { addRepos(t, st, conn, ids...) })
}

func mustExec(t *testing.T, conn *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func hostKey(t *testing.T) string {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(block))
}

// emptyConfig is laid out like production: the database and the data have
// separate directories. Neither exists yet.
func emptyConfig(t *testing.T) (cfg config.Config, root string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return config.Config{
		DataDir: filepath.Join(root, "data"),
		DBFile:  filepath.Join(root, "db", "gitly.db"),
	}, root
}

// liveConfig is emptyConfig with old data in place. A restore never reads
// the old data, so it is plain text.
func liveConfig(t *testing.T) (cfg config.Config, root string) {
	t.Helper()
	cfg, root = emptyConfig(t)
	writeFile(t, cfg.DBPath(), "old db")
	writeFile(t, cfg.DBPath()+"-wal", "old wal")
	writeFile(t, cfg.DBPath()+"-shm", "old shm")
	writeFile(t, filepath.Join(cfg.ReposDir(), "1.git", "HEAD"), "old head")
	writeFile(t, cfg.SSHHostKeyPath(), "old key")
	writeFile(t, filepath.Join(cfg.DataDir, "attachments", "a"), "attachment")
	return cfg, root
}

// snapshot maps every path under root to its mode and content. It leaves out
// the lock file, which every run creates.
func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == lockName {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		body := ""
		if info.Mode().IsRegular() {
			body = string(readFile(t, path))
		}
		rel, _ := filepath.Rel(root, path)
		out[rel] = info.Mode().String() + " " + body
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// checkSame fails when two snapshots differ.
func checkSame(t *testing.T, before, after map[string]string) {
	t.Helper()
	for p, v := range before {
		if after[p] != v {
			t.Errorf("%s changed: %.80q, was %.80q", p, after[p], v)
		}
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			t.Errorf("%s was left behind", p)
		}
	}
}

func runRestore(cfg config.Config, raw []byte, force bool) (*Report, error) {
	return Restore(context.Background(), cfg, bytes.NewReader(raw), force)
}

func mustRestore(t *testing.T, cfg config.Config, raw []byte) *Report {
	t.Helper()
	rep, err := runRestore(cfg, raw, true)
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	return rep
}

func hasWarning(rep *Report, part string) bool {
	return strings.Contains(strings.Join(rep.Warnings, "\n"), part)
}

func openLive(t *testing.T, cfg config.Config) (*store.Store, *sql.DB) {
	t.Helper()
	conn, err := db.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return store.New(conn), conn
}

func gitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// makeRepo creates a bare repository with one commit and returns the commit ID.
func makeRepo(t *testing.T, path, content string) (sha string) {
	t.Helper()
	work := t.TempDir()
	gitCmd(t, work, "init", "-q", "--initial-branch=main")
	writeFile(t, filepath.Join(work, "file.txt"), content)
	gitCmd(t, work, "add", ".")
	gitCmd(t, work, "commit", "-q", "-m", "first")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, work, "clone", "-q", "--bare", work, path)
	return gitCmd(t, work, "rev-parse", "HEAD")
}

// treeEntries lists dir as archive entries below prefix.
func treeEntries(t *testing.T, root, prefix string) []entry {
	t.Helper()
	var out []entry
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		name := filepath.ToSlash(filepath.Join(prefix, rel))
		if d.IsDir() {
			out = append(out, dir(name))
			return nil
		}
		out = append(out, entry{name: name, body: readFile(t, path), typ: tar.TypeReg, mode: 0o755})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func fixedNow() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }
