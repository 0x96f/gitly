package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitly/internal/store"
)

// Every hostile archive must fail with the live data untouched and no
// staging directory left.
func TestRestoreRejectsHostileArchives(t *testing.T) {
	goodDB := file(archiveDB, string(reposDB(t, 1)))
	outside := filepath.Join(t.TempDir(), "outside")
	with := func(extra ...entry) []byte { return archive(t, append([]entry{goodDB, dir("repos")}, extra...)...) }

	valid := with(file("repos/1.git/HEAD", strings.Repeat("x", 5000)))
	badCRC := bytes.Clone(valid)
	badCRC[len(badCRC)-6] ^= 0xff
	corrupt := bytes.Clone(goodDB.body)
	for i := 4096; i < len(corrupt); i++ {
		corrupt[i] = 0xa5
	}
	otherDB := func(ddl ...string) string {
		path := filepath.Join(t.TempDir(), "other.db")
		conn, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range ddl {
			mustExec(t, conn, q)
		}
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
		return string(readFile(t, path))
	}
	newer := dbBytes(t, func(_ *store.Store, conn *sql.DB) {
		mustExec(t, conn, `INSERT INTO schema_migrations VALUES ('999_future.sql', 'x')`)
	})
	const schemaTable = `CREATE TABLE schema_migrations (version TEXT)`

	for _, tc := range []struct {
		name string
		raw  []byte
		want string
	}{
		{"parent path", with(file("../evil", "x")), "segment"},
		{"absolute path", with(file(outside, "x")), "segment"},
		{"parent inside repos", with(file("repos/../x", "x")), "segment"},
		{"parent at the end", with(dir("repos/1.git/..")), "segment"},
		{"dot segment", with(file("./repos/x", "x")), "segment"},
		{"empty segment", with(file("repos//x", "x")), "segment"},
		{"backslash", with(file(`repos\x`, "x")), "backslash"},
		{"long path", with(file("repos/"+strings.Repeat("a/", 2500)+"b", "x")), "too long"},
		{"symlink", with(entry{name: "repos/l", typ: tar.TypeSymlink, link: outside}), "not allowed"},
		{"file through a symlink", with(entry{name: "repos/l", typ: tar.TypeSymlink, link: filepath.Dir(outside)}, file("repos/l/outside", "x")), "not allowed"},
		{"repos is a symlink", archive(t, goodDB, entry{name: "repos", typ: tar.TypeSymlink, link: filepath.Dir(outside)}), "not a directory"},
		{"repos is a file", archive(t, goodDB, file("repos", "x")), "not a directory"},
		{"database is a symlink", archive(t, entry{name: archiveDB, typ: tar.TypeSymlink, link: "/etc/passwd"}), "not a regular file"},
		{"database is a directory", archive(t, dir(archiveDB)), "not a regular file"},
		{"key is a hard link", with(entry{name: archiveKey, typ: tar.TypeLink, link: archiveDB}), "not a regular file"},
		{"hard link to the database", with(entry{name: "repos/l", typ: tar.TypeLink, link: archiveDB}), "outside repos/"},
		{"hard link to an absolute path", with(entry{name: "repos/l", typ: tar.TypeLink, link: "/etc/passwd"}), "segment"},
		{"hard link up and out", with(entry{name: "repos/l", typ: tar.TypeLink, link: "repos/../../x"}), "segment"},
		{"hard link to nothing", with(entry{name: "repos/l", typ: tar.TypeLink, link: "repos/later"}, file("repos/later", "x")), "not in the archive before"},
		{"hard link to a directory", with(dir("repos/d"), entry{name: "repos/l", typ: tar.TypeLink, link: "repos/d"}), "not a regular file"},
		{"duplicate file", with(file("repos/x", "1"), file("repos/x", "2")), "twice"},
		{"duplicate directory", with(dir("repos/x"), dir("repos/x")), "twice"},
		{"duplicate database", with(goodDB), "twice"},
		{"file under a file", with(file("repos/x", "1"), file("repos/x/y", "2")), "not a directory"},
		{"device", with(entry{name: "repos/d", typ: tar.TypeChar}), "not allowed"},
		{"block device", with(entry{name: "repos/d", typ: tar.TypeBlock}), "not allowed"},
		{"fifo", with(entry{name: "repos/f", typ: tar.TypeFifo}), "not allowed"},
		{"unexpected file", with(file("gitly.db-wal", "x")), "unexpected file"},
		{"unexpected directory", with(dir("attachments")), "unexpected file"},
		{"cut off", valid[:len(valid)/2], "unexpected EOF"},
		{"cut off in the gzip checksum", valid[:len(valid)-4], "unexpected EOF"},
		{"bad checksum", badCRC, "checksum"},
		{"not gzip", []byte("hello, this is not a gzip file"), "invalid header"},
		{"empty input", nil, "EOF"},
		{"no database", archive(t, dir("repos")), "no gitly.db"},
		{"empty tar", archive(t), "no gitly.db"},
		{"database is text", archive(t, file(archiveDB, strings.Repeat("text ", 2000))), "cannot be read"},
		{"corrupt database", archive(t, file(archiveDB, string(corrupt))), "the database in the archive"},
		{"empty database", archive(t, file(archiveDB, "")), "not a Gitly database"},
		{"other database", archive(t, file(archiveDB, otherDB(`CREATE TABLE t (x)`))), "not a Gitly database"},
		{"no migrations recorded", archive(t, file(archiveDB, otherDB(schemaTable))), "not a Gitly database"},
		{"migrations of another app", archive(t, file(archiveDB, otherDB(schemaTable, `INSERT INTO schema_migrations VALUES ('20240101')`))), "not a Gitly database"},
		{"newer database", archive(t, file(archiveDB, string(newer))), `newer Gitly: this version does not know migration "999_future.sql"`},
		{"bad host key", with(file(archiveKey, "not a key")), "host key in the archive is not valid"},
		{"huge host key", with(file(archiveKey, strings.Repeat("k", maxHostKeySize+1))), "larger than"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, root := liveConfig(t)
			before := snapshot(t, root)
			_, err := runRestore(cfg, tc.raw, true)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want one with %q", err, tc.want)
			}
			checkSame(t, before, snapshot(t, root))
			if _, err := os.Lstat(outside); err == nil {
				t.Error("a file was written outside the data directory")
			}
		})
	}
}

// Go's tar writer refuses to write these, so they are tested on the header.
func TestExtractorRejectsRawHeaders(t *testing.T) {
	for name, hdr := range map[string]*tar.Header{
		"NUL":          {Name: "repos/a\x00b", Typeflag: tar.TypeReg},
		"sparse":       {Name: "repos/a", Typeflag: tar.TypeReg, PAXRecords: map[string]string{"GNU.sparse.major": "1"}},
		"old sparse":   {Name: "repos/a", Typeflag: tar.TypeGNUSparse},
		"slash suffix": {Name: "repos/a/", Typeflag: tar.TypeReg},
		"no name":      {Name: "", Typeflag: tar.TypeReg},
	} {
		root, err := os.OpenRoot(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		e := &extractor{ctx: context.Background(), repos: root, buf: make([]byte, 64), implied: map[string]bool{}}
		if err := e.entry(hdr, strings.NewReader("")); err == nil {
			t.Errorf("%s: accepted", name)
		}
		_ = root.Close()
	}
}

// blockingReader gives out data, then calls blocked and never returns.
type blockingReader struct {
	data    io.Reader
	blocked func()
}

func (r *blockingReader) Read(p []byte) (int, error) {
	if n, err := r.data.Read(p); err == nil {
		return n, nil
	}
	r.blocked()
	select {}
}

func TestRestoreCanceledDuringExtraction(t *testing.T) {
	cfg, root := liveConfig(t)
	before := snapshot(t, root)
	raw := archive(t, file(archiveDB, string(reposDB(t))), file("repos/1.git/HEAD", "x"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Restore(ctx, cfg, &blockingReader{bytes.NewReader(raw[:len(raw)-20]), cancel}, true)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "live data was not changed") {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the restore did not stop")
	}
	checkSame(t, before, snapshot(t, root))
}
