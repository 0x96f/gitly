# Git engine and transports

## Git engine

Package `backend/internal/git`. `Engine` wraps the `git` CLI. There is no Go Git library. Every operation runs `git --git-dir=<repos>/<id>.git ...`.

### Running git safely

- `runGit` and `Engine.gitRepo` use `exec.CommandContext` with no shell. Arguments are passed as a list.
- The environment is replaced (`baseGitEnv`): `PATH`, `HOME` set to the temp dir, `GIT_TERMINAL_PROMPT=0`, `GIT_CONFIG_NOSYSTEM=1`, `GIT_CONFIG_GLOBAL=/dev/null`, `LC_ALL=C`. No user or system Git config applies. Author and committer identity is passed per call through `GIT_AUTHOR_*` and `GIT_COMMITTER_*`.
- Failures become `*gitError` (arguments, stderr, exit code). Some code checks the exit code, for example `merge-tree` exit 1 means "conflict".
- `runGitCapped` is `runGit` for output that a push controls. It reads at most a given number of bytes of stdout. If git writes more, it kills git and returns an error that wraps `ErrOutputTooLarge`. It keeps at most 64 KiB of stderr.

### Validation

- `ValidateRef(ref)`: not empty, at most 256 bytes. Must not start with `-`, `.`, or `/`. Must not end with `/`, `.`, or `.lock`. No `..`, `@{`, `//`, `/.`. No control characters, space, or any of `~ ^ : ? * [ \ ; $ ` | & ( ) < >`. Root pseudo-refs other than `HEAD` are rejected: `AUTO_MERGE` and any name with no `/` that matches `^[A-Z_]+_HEAD$` (`FETCH_HEAD`, `ORIG_HEAD`, `MERGE_HEAD`, and so on). They can point at objects from another repo, so readers must not resolve them. Errors wrap `ErrInvalidRef`.
- `ValidateRelPath(p)`: empty means the repo root. No NUL, no leading `/`, no backslash, and no `.` or `..` or empty segment. One trailing `/` is allowed and stripped by `cleanRelPath`. Errors wrap `ErrInvalidPath`.
- Every public method that takes a ref or path calls these first. `ResolveRef` validates, then runs `rev-parse --verify --quiet <ref>^{commit}` and requires a 40-character result, so SHAs, branches, and tags all work.
- Tree and blob reads use `<sha>:<path>` specs with the already-resolved SHA.
- Symlinks in a repo are never followed on the server filesystem, because content is read with `git cat-file`. `security_test.go` covers symlinks to host files.

### Error types and HTTP mapping

`git/types.go` defines the errors. `api/server.go` `writeGitError` maps them:

| Git error | HTTP |
| --- | --- |
| `ErrNotFound` | 404 `not found` |
| `ErrInvalidRef`, `ErrInvalidPath`, `ErrInvalidArg` | 400 with the error text |
| `ErrConflict` | 409 `merge conflict` |
| `ErrNonFastForward` | 409 `ref changed concurrently, please retry` |
| `ErrOutputTooLarge` | 422 `diff is too large to display` on the commit, compare, and PR diff routes (`writeDiffError` in `api/git.go`). Other routes do not return it. |
| anything else | 500 `git operation failed` |

`ErrEmptyRepo` is declared but not used anywhere. Empty repos are detected with `Engine.IsEmpty` (no refs under `refs/heads/`), and handlers return empty results instead.

### Operations

| Area | Methods | Notes |
| --- | --- | --- |
| Lifecycle | `InitBare`, `InitWithReadme`, `CloneBare`, `DeleteRepo`, `IsEmpty` | `InitWithReadme` makes a temp working dir, commits `README.md`, pushes it into the bare repo, then sets `HEAD`. `CloneBare` uses `git clone --bare --no-hardlinks`, so a fork is fully independent. |
| Refs | `ResolveRef`, `DefaultBranch`, `SetDefaultBranch` | The default branch is the symbolic `HEAD` target. |
| Browse | `ListBranches`, `ListTags`, `CountCommits`, `ListTree`, `ReadBlob`, `ReadRawBlob`, `FindReadme`, `ListCommits`, `GetCommitDiff` | `ListTree` fills `last_commit` for each entry from one `git log` pass over up to 250 commits, then falls back to per-path lookups. `FindReadme` tries `readme.md`, `readme.markdown`, `readme.txt`, `readme` (case-insensitive), up to 512 KiB. `ReadBlob` treats a file as binary if the first 8000 bytes contain a NUL. |
| Archive | `WriteArchive` | `git archive --format=tar.gz|zip --prefix=<repo>-<ref>/`. Streams to the writer. |
| Languages | `ComputeLanguages` | Sums blob sizes from `ls-tree -r -l` by file extension or file name (`extLanguages`, `filenameLanguages` in `languages.go`). Results are cached in memory by `(repoID, commit SHA)`. The cache is cleared when it reaches 1024 entries, and per repo on `DeleteRepo`. |
| PR/merge | `SyncPRHead`, `CheckMergeable`, `Compare`, `MergePR` | See below. |

### Diff size caps

`GetCommitDiff` and `Compare` (and so the commit, compare, and PR diff routes) run each diff three times through `cappedDiff`: name-status, numstat, and patch. Each run uses `runGitCapped`, so a pushed commit with a huge diff cannot exhaust the server's memory.

- The patch is capped at `DefaultPatchLimit` (10 MiB). Over the cap, the result still has every file with its stats, but `Patch` is empty and `PatchTruncated` (JSON `patch_truncated`) is true. Under the cap, `patch_truncated` is false.
- The name-status and numstat outputs have a backstop cap of `DefaultDiffListLimit` (64 MiB). Over it, the call fails with `ErrOutputTooLarge`, which the API returns as 422.
- `Engine.SetDiffLimits(patchBytes, listBytes)` changes the caps. Tests use it to get small caps.

### Compare, mergeability, and PR refs

- `Compare(baseRepoID, baseRef, headRepoID, headRef)` resolves the base in the base repo and the head in the head repo. A same-repo compare runs in that repo. A cross-fork compare never fetches into the base repo, because a fetch would leave the head repo's objects in the base repo's object store, where its readers could read them by SHA until the next gc. Instead, `tempCompareRepo` creates a temporary bare repo (in the OS temp dir) whose `objects/info/alternates` lists both repos' object dirs. The compare, including the `CheckMergeable` merge-tree run, happens in that repo, and it is deleted afterward, also on error. Nothing is written to either real repo.
- The compare lists up to 250 commits in `base..head`, then produces `diff -M` output (name-status, numstat, patch) with the caps from [Diff size caps](#diff-size-caps). It uses `base...head` (merge-base diff), and falls back to `base..head` if there is no merge base.
- `MergePR` still uses `fetchToTempRef` for a cross-fork head that is not in the base repo, because the merge result must be written to the base repo. It fetches the head into `refs/gitly-tmp/<random>` and deletes that ref when done. Every `git fetch` in the engine passes `--no-write-fetch-head`, so a cross-repo fetch leaves no `FETCH_HEAD` in the base repo that would point at the other repo's commit.
- `CheckMergeable` runs `git merge-tree --write-tree --name-only <base> <head>`. Exit 0 means clean. Exit 1 means conflicts, and the file names after the tree line are returned as `conflict_files`. Other failures return an error, and `Compare` reports `mergeable: false` with no conflict files in that case. This needs Git 2.38 or newer.
- `refs/pull/<n>/head` lives in the **base** repo. `SyncPRHead(baseRepoID, headRepoID, n, headBranch)` runs `git fetch --no-tags --force --no-write-fetch-head <head repo path> +refs/heads/<branch>:refs/pull/<n>/head` and returns the new SHA. It holds the base repo's lock. This is how cross-fork PRs get their head commits into the base repo, and how a PR keeps working after the head branch is deleted.

### Merge strategies (`MergePR`)

`MergePR` validates the strategy (`merge`, `squash`, `rebase`), then `mergePRLocked` runs under the base repo's lock:

1. Resolve the base branch SHA and the head SHA. If the head ref is not found in the base repo and the PR is cross-fork, fetch it to a temp ref.
2. Build the commit message: title, plus a blank line and the optional body.
3. By strategy:
   - `merge`: `git merge-tree --write-tree base head` gives a tree. `git commit-tree <tree> -p base -p head` makes a merge commit. A merge-tree exit 1 returns `ErrConflict`.
   - `squash`: the same tree, but `commit-tree` has only `-p base`, so the result is a single commit.
   - `rebase`: if base is already an ancestor of head, the result is the head SHA (fast-forward). Otherwise it creates a temporary `git worktree` at the head, runs `git rebase <base>`, and takes the new `HEAD`. A failed rebase is aborted and returns `ErrConflict`. The worktree is removed afterward.
4. `git update-ref refs/heads/<base> <new> <old>` moves the base branch as a compare-and-swap. If another push moved the branch, it fails with `ErrNonFastForward`.

After the lock is released, if `deleteHeadBranch` is true and a head branch is known, `deleteBranchBestEffort` deletes `refs/heads/<head>` in the head repo. It never deletes the head repo's current default branch, and never deletes the base branch of a same-repo PR. Errors are ignored.

The commit author and committer are the merging user (display name or username, and email). If the name or email is empty, `Gitly` and `noreply@gitly.local` are used.

### Concurrency and locking

- `Engine` keeps a `map[repoID]*sync.Mutex` (guarded by `Engine.mu`). The per-repo lock is taken by `InitBare`, `InitWithReadme`, `DeleteRepo`, `SetDefaultBranch`, `SyncPRHead`, `mergePRLocked`, and `deleteBranchBestEffort`. `CloneBare` takes two locks through `lockTwo`, always in ascending ID order to avoid deadlocks.
- Read operations (browse, compare, archive) take no lock. Git's own ref locking and the compare-and-swap in `update-ref` protect against races with pushes. Pushes over HTTP and SSH also take no engine lock.
- The locks are in-process only. The code assumes one backend process per data directory.
- Lock map entries are never removed.

---

## Git transports

Both transports run `git upload-pack` or `git receive-pack` against the bare repo. They share the same authorization ideas but have separate code.

### Smart HTTP (`backend/internal/githttp/handler.go`)

`api.Server.ServeHTTP` routes to the handler when the path looks like a Git path (`isGitSmartHTTPPath`). A `{repo}` segment may end in `.git`, which is stripped.

| Request | Meaning |
| --- | --- |
| `GET /{owner}/{repo}[.git]/info/refs?service=git-upload-pack` or `git-receive-pack` | Ref advertisement. Returns a `# service=...` pkt-line, a flush, then `git <cmd> --stateless-rpc --advertise-refs` output. |
| `POST /{owner}/{repo}[.git]/git-upload-pack` | Fetch and clone. |
| `POST /{owner}/{repo}[.git]/git-receive-pack` | Push. |

Wrong methods return 405. Any other `service` value returns 403 `service not allowed`. Owner and repo segments must be safe (no `..`, slashes, control characters, max 128 bytes), else 404.

**Authentication.** Optional. With no `Authorization` header the request is anonymous. With a header, `Backend.AuthenticateBasic` must succeed, or the response is 401 with `WWW-Authenticate: Basic realm="Gitly"`. The adapter (`api/transport_adapter.go` `httpTransportBackend.AuthenticateBasic`) tries in order:

1. The password as a PAT, with the given username (the token's owner must match the username).
2. If the password starts with `glp_` and the username is empty, `x-access-token`, `token`, `oauth2`, or `git` (case-insensitive), the PAT without the username check.
3. The username (username or email) and password as account credentials. Inactive users and users with no password fail. Password auth returns nil scopes, which means full access.

**Authorization (`authorize`):**

| Service | Rule |
| --- | --- |
| `git-upload-pack` | Public repo: anyone. Private repo, anonymous: 401 (so clients prompt for credentials). Private, signed in without read access, or repo missing: 404 `repository not found`. Private repo with a PAT: needs `repo:read` or `repo:write`, else 403. |
| `git-receive-pack` | Anonymous: 401. No read access or repo missing: 404. Read but no write access: 403 `forbidden`. PAT without `repo:write`: 403. |

A nonexistent repo and an unreadable private repo look the same to anonymous callers (401) and to signed-in users (404).

**Protocol.** `info/refs` runs git with the request's `Git-Protocol` header as `GIT_PROTOCOL`, but only if it contains just letters, digits, and `= : . - _` (max 128 chars). The POST body can be gzip-encoded (`Content-Encoding: gzip`). The handler streams git's stdout to the response. After a successful `receive-pack` (no copy error and git exited cleanly) it calls `Backend.OnPush`.

**Size limits.** The push size limit comes from `GITLY_MAX_PUSH_SIZE` (default and maximum 1 GiB), passed in with `WithMaxPushSize`.

- `receive-pack` runs as `git -c receive.maxInputSize=<limit> receive-pack`. Once the pack passes the limit, git stops reading and rejects the push before any ref is updated. The client sees `remote: fatal: pack exceeds maximum allowed size` and `! [remote rejected] ... (unpacker error)`.
- The request body is capped too, both as sent and after gzip decoding, so a gzip bomb cannot inflate past the cap. The cap is the push size limit plus 16 MiB (`pushBodySlack`) for `receive-pack`, which leaves room for the ref update commands before the pack. For `upload-pack` it is 64 MiB (`defaultUploadPackLimit`), which holds over a million `have` lines. A `Content-Length` over the cap gets 413 before git starts. A body that passes the cap while streaming is cut off, and git fails on the broken input.

**Timeouts.** Each Git HTTP request has an idle deadline of 60 seconds (`defaultIdleTimeout`): every read of the request body and every write of the response moves the connection's read and write deadlines 60 seconds ahead. A request is also capped at 1 hour (`defaultMaxDuration`) in total, and git runs under a context with the same deadline. Git sends side-band keepalives every 5 seconds while it works without output, so a healthy transfer never stalls for 60 seconds. Both deadlines move together because, once the body is read, net/http keeps a background read pending and cancels the request if that read times out.

### SSH (`backend/internal/gitssh/server.go`)

- **Host key:** see [architecture.md](architecture.md#data-directory-layout). `ServerVersion` is `SSH-2.0-Gitly`.
- **Authentication:** public key only. `PublicKeyCallback` computes `ssh.FingerprintSHA256(key)` and calls `Backend.AuthenticateSSHKey`. The store looks up `ssh_keys.fingerprint`, requires an active user, and updates `last_used_at`. On success the user ID is stored in the connection's permissions. There is no password or keyboard-interactive auth.
- **Timeouts:** 15 seconds for the SSH handshake, 10 seconds for the key lookup. After the handshake, the connection is closed when nothing is read or written for 5 minutes (`defaultIdleTimeout`). Each read or write moves the deadline ahead. Each git command runs under its own context, canceled after 1 hour (`defaultCommandTimeout`) or when the connection ends.
- **Channels:** only `session` channels. Other types are rejected. One connection may have at most 10 session channels open at once (`defaultMaxSessions`). More are rejected with `too many open sessions`.
- **Push size:** `receive-pack` runs as `git -c receive.maxInputSize=<limit> receive-pack`, with the limit from `GITLY_MAX_PUSH_SIZE` (`WithMaxPushSize`). A larger push is rejected before any ref is updated, as over HTTP.
- **Session requests:**
  - `env`: only `GIT_PROTOCOL` with a safe value is accepted. Others are refused.
  - `pty-req`: refused.
  - `shell`: replies, writes `Gitly SSH only supports Git operations.` to stderr, exits with status 1.
  - `exec`: handled by `handleExec`.
  - everything else: refused.
- **Command parsing (`parseGitCommand`):** the command must be `git-upload-pack` or `git-receive-pack`, followed by one path argument. The path may be in single quotes, double quotes, or bare, with optional leading `/`, and must be exactly `owner/repo` with an optional `.git` suffix. Segments are limited to letters, digits, `-`, `_`, `.`, at most 128 characters, no `..`, and no leading `-`. Anything else is `ERROR: invalid git command`.
- **No shell.** The server never starts a shell. It runs `git upload-pack <path>` or `git receive-pack <path>` directly with `exec.CommandContext`, where `<path>` is `Engine.RepoPath(repoID)` from the database lookup. The client's path text is only used to look up the owner and repo name.
- **Authorization:** `Backend.ResolveRepoAccess` (the adapter also checks `IsActive` on every command). Unknown repo or no read access: `ERROR: repository not found`. `receive-pack` without write: `ERROR: permission denied: you do not have write access to this repository`. SSH keys carry no scopes.
- After a clean `receive-pack` exit, it calls `Backend.OnPush`.

### `TransportAdapter` and `OnPush`

`api.TransportAdapter` (`transport_adapter.go`) is built once in `NewServer`. `HTTPBackend()` and `SSHBackend()` return thin wrappers around it. Their `OnPush` methods call `TransportAdapter.OnPush(ctx, repoID, pusherID)`. Both transports pass the authenticated user who pushed. The `ctx` argument is ignored. `OnPush` creates its own context with a 30 second timeout, so a client disconnect does not cancel the sync.

`OnPush` does, in order. All errors are ignored (best effort):

1. `TouchRepoUpdatedAt`.
2. If `refs/heads/<default_branch>` does not exist (for example, the first push used a different branch name), takes the newest branch from `ListBranches`, sets `HEAD` to it with `SetDefaultBranch`, and saves it with `UpdateRepo`.
3. For every open PR whose **head repo** is the pushed repo (`ListOpenPRsForHeadRepo`), skips the PR when it is cross-fork and its author is inactive or can no longer read the head repo (`prHeadAccessible`). Otherwise it runs `SyncPRHead` into the PR's base repo, resolves the base branch SHA, and saves both with `UpdatePRSHAs`. When the PR's head commit changed, it emails the PR's watchers and participants that the pusher pushed ([issues-and-pulls.md](issues-and-pulls.md#email-notifications)).

`handleMergePull` also calls `OnPush` after a successful merge, with the merger as the pusher, because the base branch moved.
