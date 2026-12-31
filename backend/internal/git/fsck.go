package git

import (
	"context"
	"errors"
	"os"
)

// maxFsckOutput caps what CheckConnectivity reads from git fsck. A badly
// damaged repository can list any number of missing objects.
const maxFsckOutput = 1 << 20

// CheckConnectivity runs `git fsck --connectivity-only` on a repository. It
// returns nil when every object that a ref can reach exists, and an error
// when objects are missing or the repository cannot be read. It does not
// compare file contents with their hashes. It returns ErrNotFound when the
// repo does not exist.
func (e *Engine) CheckConnectivity(ctx context.Context, repoID int64) error {
	if _, err := os.Stat(e.RepoPath(repoID)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrNotFound
		}
		return err
	}
	_, err := e.gitRepoCapped(ctx, repoID, maxFsckOutput,
		"fsck", "--connectivity-only", "--no-dangling", "--no-progress")
	return err
}
