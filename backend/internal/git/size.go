package git

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
)

// RepoSize returns the size, in bytes, of a repository's objects on disk:
// loose objects, packs, and garbage files in the object store, as reported
// by `git count-objects -v`. It takes no lock, so a push in progress may or
// may not be counted. It returns ErrNotFound when the repo does not exist.
func (e *Engine) RepoSize(ctx context.Context, repoID int64) (int64, error) {
	if _, err := os.Stat(e.RepoPath(repoID)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, ErrNotFound
		}
		return 0, err
	}
	out, err := e.gitRepo(ctx, repoID, "count-objects", "-v")
	if err != nil {
		return 0, err
	}
	return parseCountObjects(out)
}

// countObjectsSizeKeys are the `git count-objects -v` fields that hold disk
// usage, in KiB.
var countObjectsSizeKeys = map[string]bool{
	"size":         true,
	"size-pack":    true,
	"size-garbage": true,
}

// parseCountObjects sums the KiB size fields of `git count-objects -v`
// output and returns bytes. Other fields are ignored. A size field that is
// not a non-negative whole number, or a total that does not fit in int64,
// is an error.
func parseCountObjects(out []byte) (int64, error) {
	var totalKiB int64
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		key, val, ok := strings.Cut(sc.Text(), ":")
		if !ok || !countObjectsSizeKeys[strings.TrimSpace(key)] {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(val), 10, 64)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("count-objects: bad %s value %q", strings.TrimSpace(key), strings.TrimSpace(val))
		}
		if n > math.MaxInt64/1024-totalKiB {
			return 0, fmt.Errorf("count-objects: size overflows")
		}
		totalKiB += n
	}
	if err := sc.Err(); err != nil {
		return 0, fmt.Errorf("count-objects: %w", err)
	}
	return totalKiB * 1024, nil
}
