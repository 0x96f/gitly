package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
)

// The names that a backup archive may hold at its top level.
const (
	archiveDB    = "gitly.db"
	archiveKey   = "ssh_host_ed25519_key"
	archiveRepos = "repos"
)

const (
	// maxHostKeySize caps the SSH host key. A real one is under 1 KiB.
	maxHostKeySize = 64 << 10
	// maxEntryName caps the length of a path in the archive. It is the
	// longest path that Linux accepts.
	maxEntryName = 4096
	copyBufSize  = 256 << 10
)

// extracted says which optional parts the archive had.
type extracted struct {
	hasKey   bool
	hasRepos bool
}

// extractor unpacks one archive into the staging directories. It treats the
// archive as hostile. Each part is written through an os.Root, so no name
// can reach a file outside its staging directory.
type extractor struct {
	ctx   context.Context
	db    *os.Root
	repos *os.Root
	key   *os.Root
	buf   []byte

	// implied holds the directories that were created for a file inside
	// them before the archive listed them.
	implied map[string]bool
	hasDB   bool
	out     extracted
}

// extractArchive unpacks the gzipped tar from in. It reads to the end of the
// gzip stream, so a cut-off or damaged archive is always an error.
func extractArchive(ctx context.Context, in io.Reader, st stages) (extracted, error) {
	e := &extractor{ctx: ctx, buf: make([]byte, copyBufSize), implied: map[string]bool{}}
	for _, r := range []struct {
		root **os.Root
		dir  string
	}{{&e.db, st.DB}, {&e.repos, st.Repos}, {&e.key, st.Key}} {
		root, err := os.OpenRoot(r.dir)
		if err != nil {
			return extracted{}, fmt.Errorf("open staging directory: %w", err)
		}
		defer root.Close()
		*r.root = root
	}

	src, stop := cancelableReader(ctx, in)
	defer stop()
	gz, err := gzip.NewReader(src)
	if err != nil {
		return extracted{}, fmt.Errorf("read archive: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return extracted{}, fmt.Errorf("read archive: %w", err)
		}
		if err := e.entry(hdr, tr); err != nil {
			return extracted{}, fmt.Errorf("archive entry %q: %w", clip(hdr.Name), err)
		}
	}
	// The tar ends before the gzip checksum. Read on, so that a cut-off file
	// or a wrong checksum is found.
	if _, err := io.CopyBuffer(struct{ io.Writer }{io.Discard}, gz, e.buf); err != nil {
		return extracted{}, fmt.Errorf("read archive: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return extracted{}, err
	}

	if !e.hasDB {
		return extracted{}, fmt.Errorf("the archive has no %s, so it is not a Gitly backup", archiveDB)
	}
	if !e.out.hasRepos {
		// The live repositories belong to another database, so they must not
		// stay. An empty directory replaces them.
		if err := e.repos.Mkdir(archiveRepos, 0o700); err != nil {
			return extracted{}, fmt.Errorf("create empty repositories directory: %w", err)
		}
	}
	return e.out, nil
}

// entry checks one archive entry and writes it to staging.
func (e *extractor) entry(hdr *tar.Header, body io.Reader) error {
	if err := e.ctx.Err(); err != nil {
		return err
	}
	name, err := entryName(hdr.Name, hdr.Typeflag == tar.TypeDir)
	if err != nil {
		return err
	}
	// A sparse file can claim any size without holding data. backup.py
	// never writes one.
	for k := range hdr.PAXRecords {
		if strings.HasPrefix(k, "GNU.sparse.") {
			return errors.New("sparse files are not allowed")
		}
	}

	switch {
	case name == archiveDB:
		if hdr.Typeflag != tar.TypeReg {
			return errors.New("not a regular file")
		}
		e.hasDB = true
		return e.file(e.db, name, body)
	case name == archiveKey:
		if hdr.Typeflag != tar.TypeReg {
			return errors.New("not a regular file")
		}
		if hdr.Size > maxHostKeySize {
			return fmt.Errorf("the host key is larger than %d bytes", maxHostKeySize)
		}
		e.out.hasKey = true
		return e.file(e.key, name, body)
	case name == archiveRepos && hdr.Typeflag != tar.TypeDir:
		return errors.New("not a directory")
	case !underRepos(name) && name != archiveRepos:
		return errors.New("unexpected file in a Gitly backup")
	}

	e.out.hasRepos = true
	switch hdr.Typeflag {
	case tar.TypeDir:
		return e.dir(name)
	case tar.TypeReg:
		if err := e.parents(name); err != nil {
			return err
		}
		return e.file(e.repos, name, body)
	case tar.TypeLink:
		return e.link(name, hdr.Linkname)
	default:
		return fmt.Errorf("entry type %q is not allowed", hdr.Typeflag)
	}
}

// entryName checks an archive path and returns it without the slash that
// ends a directory name.
func entryName(raw string, isDir bool) (string, error) {
	name := raw
	if isDir {
		name = strings.TrimSuffix(name, "/")
	}
	if len(name) > maxEntryName {
		return "", errors.New("the path is too long")
	}
	if strings.ContainsAny(name, "\\\x00") {
		return "", errors.New("the path has a backslash or NUL byte")
	}
	// An absolute path has an empty first segment.
	for seg := range strings.SplitSeq(name, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", errors.New("the path is absolute or has an empty, . or .. segment")
		}
	}
	return name, nil
}

func underRepos(name string) bool {
	return strings.HasPrefix(name, archiveRepos+"/")
}

// file writes a new file. The mode in the archive is ignored: nothing in a
// bare repository needs to be executable, and a planted hook cannot run
// without its execute bit.
func (e *extractor) file(root *os.Root, name string, body io.Reader) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return createErr(err)
	}
	// The wrapper hides ReadFrom, so every file shares one buffer.
	_, err = io.CopyBuffer(struct{ io.Writer }{f}, body, e.buf)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// dir creates a directory. The archive may list a directory after files
// inside it, but only once.
func (e *extractor) dir(name string) error {
	if e.implied[name] {
		delete(e.implied, name)
		return nil
	}
	if err := e.parents(name); err != nil {
		return err
	}
	return createErr(e.repos.Mkdir(name, 0o700))
}

// link creates a hard link to a file that was already extracted. tar writes
// these for files that share their data, as local git clones do.
func (e *extractor) link(name, rawTarget string) error {
	target, err := entryName(rawTarget, false)
	if err != nil {
		return fmt.Errorf("hard link target %q: %w", clip(rawTarget), err)
	}
	if !underRepos(target) {
		return fmt.Errorf("hard link target %q is outside %s/", clip(target), archiveRepos)
	}
	info, err := e.repos.Lstat(target)
	if err != nil {
		return fmt.Errorf("hard link target %q is not in the archive before this entry", clip(target))
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("hard link target %q is not a regular file", clip(target))
	}
	if err := e.parents(name); err != nil {
		return err
	}
	return createErr(e.repos.Link(target, name))
}

// parents creates the directories above name that do not exist yet.
func (e *extractor) parents(name string) error {
	parent := path.Dir(name)
	if parent == "." {
		return nil
	}
	info, err := e.repos.Lstat(parent)
	switch {
	case err == nil && info.IsDir():
		return nil
	case err == nil:
		return fmt.Errorf("%q is a file, not a directory", clip(parent))
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	if err := e.parents(parent); err != nil {
		return err
	}
	if err := e.repos.Mkdir(parent, 0o700); err != nil {
		return err
	}
	e.implied[parent] = true
	return nil
}

// createErr explains the error of a create call that found the name taken.
func createErr(err error) error {
	if errors.Is(err, fs.ErrExist) {
		return errors.New("the archive has this path twice")
	}
	return err
}

// cancelableReader returns a reader of in whose Read returns as soon as ctx
// is canceled, even while in blocks, as a pipe on stdin can. The caller must
// call stop. A read of in that still blocks then ends with the process.
func cancelableReader(ctx context.Context, in io.Reader) (r io.Reader, stop func()) {
	pr, pw := io.Pipe()
	unhook := context.AfterFunc(ctx, func() { pw.CloseWithError(ctx.Err()) })
	go func() {
		_, err := io.CopyBuffer(struct{ io.Writer }{pw}, struct{ io.Reader }{in}, make([]byte, copyBufSize))
		// A nil error ends the reader with io.EOF.
		pw.CloseWithError(err)
	}()
	return pr, func() {
		unhook()
		_ = pr.Close()
	}
}

// clip shortens text from an archive before it goes into a message.
func clip(s string) string {
	const limit = 200
	if len(s) > limit {
		return s[:limit] + "..."
	}
	return s
}

// stages holds the staging directories of one restore. Each one is on the
// same file system as the data it replaces, so the swap only renames.
type stages struct {
	DB    string `json:"db"`
	Repos string `json:"repos"`
	Key   string `json:"key"`
}

func (s stages) all() []string { return []string{s.DB, s.Repos, s.Key} }

func (s stages) dbPath() string    { return filepath.Join(s.DB, archiveDB) }
func (s stages) reposPath() string { return filepath.Join(s.Repos, archiveRepos) }
func (s stages) keyPath() string   { return filepath.Join(s.Key, archiveKey) }
