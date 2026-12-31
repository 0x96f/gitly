# Git engine and transports

## Git engine

Package `backend/internal/git`. `Engine` wraps the `git` CLI. There is no Go Git library. Every operation runs `git --git-dir=<repos>/<id>.git ...`.

### Running git safely

- `runGit` and `Engine.gitRepo` use `exec.CommandContext` with no shell. Arguments are passed as a list.
- The environment is replaced (`baseGitEnv`): `PATH`, `HOME` set to the temp dir, `GIT_TERMINAL_PROMPT=0`, `GIT_CONFIG_NOSYSTEM=1`, `GIT_CONFIG_GLOBAL=/dev/null`, `GIT_NO_REPLACE_OBJECTS=1`, `LC_ALL=C`. No user or system Git config applies. Author and committer identity is passed per call through `GIT_AUTHOR_*` and `GIT_COMMITTER_*`.
- Engine calls ignore replace refs. A push can create `refs/replace/*`, which would otherwise change what a commit seems to contain, or swap in a tree after the [size check](#diff-size-caps).
- Failures become `*gitError` (arguments, stderr, exit code). Some code checks the exit code, for example `merge-tree` exit 1 means "conflict".
- Every git run keeps at most 64 KiB of stderr. `runGit` keeps at most 256 MiB of stdout (`maxGitOutput`). This is a hard ceiling so that no buffered call is unbounded, and no legitimate buffered call comes close to it. Over it, git is stopped and the call fails with an error that wraps `ErrOutputTooLarge`.
- `runGitCapped` (and `gitDirCapped`, `Engine.gitRepoCapped`) is `runGit` with a smaller cap, for output that a push controls. `streamGit` (and `Engine.streamRepo`) hands stdout to a parser as it arrives, with the same kind of cap, and stops git early when the parser has what it needs. See [Output caps](#output-caps).
- Git started by `streamGit`, and so also by `runGit`, is stopped with SIGTERM to its process group, then SIGKILL after 5 seconds if it is still there (`StopGracefully` in `process.go`). This lets git remove its lock files.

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
| `ErrNonFastForward` | 409 `ref changed concurrently, please retry`. From a merge, it means the base branch moved after the merge commit was built. Nothing changed, so retry. |
| `ErrOutputTooLarge` | 422 `diff is too large to display` on the commit, compare, and PR diff routes (`writeDiffError` in `api/git.go`). 422 `directory is too large to display` on the overview and tree routes (`writeTreeError`). 422 `repository has too many files to archive` on the archive route. The overview drops it for languages and returns an empty list. Other routes do not return it. |
| `ErrMergeTooLarge` | It wraps `ErrOutputTooLarge`. The merge route answers 422 with its own message ([api.md](api.md#pull-requests)). See [Merge size limit](#merge-size-limit). |
| anything else | 500 `git operation failed` |

`ErrEmptyRepo` is declared but not used anywhere. Empty repos are detected with `Engine.IsEmpty` (no refs under `refs/heads/`), and handlers return empty results instead.

### Operations

| Area | Methods | Notes |
| --- | --- | --- |
| Lifecycle | `InitBare`, `InitWithReadme`, `CloneBare`, `TrashRepo`, `RestoreRepo`, `PurgeTrash`, `SweepTrash`, `IsEmpty` | `InitWithReadme` makes a temp working dir, commits `README.md`, pushes it into the bare repo, then sets `HEAD`. `CloneBare` uses `git clone --bare --no-hardlinks`, so a fork is fully independent. Deleting a repo uses the trash functions, see [Repository delete and trash](#repository-delete-and-trash). |
| Size | `RepoSize` | Sums the size fields of `git count-objects -v`, see [Repository size limits](#repository-size-limits). |
| Refs | `ResolveRef`, `BranchExists`, `DefaultBranch`, `SetDefaultBranch` | The default branch is the symbolic `HEAD` target. A repo update sets it inside the database transaction ([database.md](database.md#store-methods-that-also-change-git)). |
| Browse | `ListBranches`, `ListTags`, `CountCommits`, `ListTree`, `ReadBlob`, `ReadRawBlob`, `FindReadme`, `ListCommits`, `GetCommitDiff` | `ListTree` fills `last_commit` for each entry from one pass over up to 250 commits (`git log` limited to the directory), then falls back to per-path `git log -1` lookups. The pass does not use `git log --name-only`, see [Output caps](#output-caps). For each non-merge commit it reads the directory's tree in the commit and in its parent through one `git cat-file --batch` process, and gives the commit to each entry whose mode or object ID differs. A root commit gets every entry it has. Merge commits are skipped, as `git log` shows no changes for them by default. `FindReadme` tries `readme.md`, `readme.markdown`, `readme.txt`, `readme` (case-insensitive), up to 512 KiB. `ReadBlob` treats a file as binary if the first 8000 bytes contain a NUL. |
| Archive | `WriteArchive` | `git archive --format=tar.gz|zip --prefix=<repo>-<ref>/`. Streams to the writer. First it counts the files with a streamed `ls-tree -r`. Over 1,000,000 files (`maxArchiveEntries`) or 256 MiB of listing, it writes nothing and fails with `ErrOutputTooLarge`. |
| Languages | `ComputeLanguages` | Streams `ls-tree -r` (without sizes) and counts, by file extension or file name (`extLanguages`, `filenameLanguages` in `languages.go`), the files that use each blob. Then one `git cat-file --batch-check` gets each distinct blob's size once, and a blob counts once per file. `ls-tree -l` is not used: it looks up the size for every file, which is slow when one loose blob appears many times. Over 500,000 files (`maxLanguageEntries`) or 128 MiB of listing, the stats are unavailable: it fails with an error that wraps `ErrOutputTooLarge`, and the overview shows no languages. Results, including "unavailable", are cached in memory by `(repoID, commit SHA)`, so a repeat request runs no git. Other failures, such as a canceled request, are not cached. The cache is cleared when it reaches 1024 entries, and per repo on `TrashRepo` (and `DeleteRepo`). |
| PR/merge | `SyncPRHead`, `CheckMergeable`, `Compare`, `PrepareMerge`, `UpdateBranch`, `DeleteHeadBranch`, `MergePR` | See below. The API calls the three merge steps itself, so it can move the base branch inside the database transaction. `MergePR` runs them in order for callers without a database step. |

### Repository delete and trash

`TrashRepo` renames `repos/<id>.git` to `repos/<id>.git.deleting-<16 hex chars>` in the same directory, so the repo leaves its path in one step. `DELETE /repos/{owner}/{repo}` (`handleDeleteRepo`) then runs in this order:

1. `TrashRepo`. If the rename fails, nothing has changed, and the response is 500 `failed to delete repository`.
2. `Store.DeleteRepo` deletes the database row. If that fails, `RestoreRepo` renames the trash back to `<id>.git`, and the store error is returned.
3. `PurgeTrash` removes the trash directory. If that fails, it is logged. The maintenance sweep removes the trash later.

The database delete and the trash cleanup use a context that a client disconnect does not cancel, so the delete is not left half done.

`SweepTrash` runs at startup and hourly from the [maintenance job](architecture.md#background-work). For each trash directory, it asks the store whether the repo row still exists:

- Row gone: the trash is removed.
- Row exists and `<id>.git` is missing: the server stopped between steps 1 and 2. The newest trash directory for that ID is restored. Any other trash for the ID is left alone.
- Row exists and `<id>.git` exists: the trash is left alone.
- Lookup error: the trash is left alone, and the error is returned.

The sweep skips trash that this process still holds, and it never touches a plain `<id>.git` directory. Backups can contain `*.git.deleting-*` directories; see [setup.md](setup.md#backup-and-restore). `gitly restore` drops every repo directory and trash directory with no database row. It keeps the trash of repos that have a row for this sweep. It also removes stale git `*.lock` files ([why](security.md#restoring-a-backup)).

`DeleteRepo` is the older delete. It removes `<id>.git` in place and ignores errors. The only caller now is the fork rollback in `handleForkRepo`, which deletes the new fork's row first, then the directory.

### Repository size limits

Repo size limits are set with `GITLY_MAX_REPO_SIZE` and `GITLY_REPO_QUOTA` (defaults 3 GiB and 10 GiB, `0` for no limit; see the [README](../../README.md)). The size of a repo is the sum of the `size`, `size-pack`, and `size-garbage` fields of `git count-objects -v` (`RepoSize`). Its last value is saved in `repositories.disk_size` ([schema](database.md#schema-overview)).

When is the size measured:

- On each Git request from a user with write access, pushes and fetches alike. The repo is measured fresh for the push limit (`TransportAdapter.pushLimit`).
- After each successful push (`OnPush`), after a fork, and once at startup for repos created before this column existed (`BackfillRepoSizes`). These values are what the quota adds up.

The push limit for a writer is the smallest of:

- `GITLY_MAX_REPO_SIZE` minus the repo's measured size.
- `GITLY_REPO_QUOTA` minus the sizes saved for the owner's other repos, minus this repo's measured size. Pushes by collaborators count against the owner's quota.

The limit is never below 1 byte. It is 0, which means no extra limit, when neither setting is on, or when the size cannot be measured or read from the database. The Git transports use it as `receive.maxInputSize`, lowered from `GITLY_MAX_PUSH_SIZE` if it is smaller ([Smart HTTP](#smart-http-backendinternalgithttphandlergo), [SSH](#ssh-backendinternalgitsshservergo)). Read requests do not use it.

A repo that is at its size limit, or whose owner is at the quota, gets a limit of 1 byte. Only pushes with no pack data pass. Deletes send no pack, so they work. Git also sends an empty pack for a branch create at an existing commit.

Forks (`checkForkSize`, before the clone) get 413 when:

- The source repo is over `GITLY_MAX_REPO_SIZE`: `repository too large to fork: each repository may be at most <n> bytes`.
- The fork would take the forking user's repos over `GITLY_REPO_QUOTA`: `repository quota exceeded: each user may own at most <n> bytes of repositories`.

If the source cannot be measured, the fork gets 500 `failed to fork git repository`.

The limits are approximate. The check compares the pack size with the repo's size on disk, and packing or `git gc` can change the disk size by more than the pack. Pushes and forks that run at the same time can overshoot. The next push is checked again.

### Output caps

A push controls what many read commands print, and a small push can make that output huge:

- A tree bomb is a tree whose entries point at the same subtree many times, nested a few levels deep. Ten levels of ten entries name 10^10 files with a dozen tiny objects.
- A commit message or author name can be hundreds of MiB of one repeated byte, which compresses to almost nothing.

So every command whose output a push controls is capped or streamed. Most caps are in `browse.go` and `languages.go`:

| Command | Used by | Cap | Over the cap |
| --- | --- | --- | --- |
| `git log` with `commitLogFormat` or `commitSummaryFormat` | `ListCommits`, `GetCommitDiff`, `Compare`, `ListTree` last commits | Streamed. At most 64 MiB of output (`maxLogOutput`), and 1 MiB per field (`maxLogField`), such as a subject, body, or author. | A longer field is cut to 1 MiB. Past 64 MiB, the commits read so far are kept, plus the commit being read if its SHA was read, with its later fields (parents included) empty. `ListCommits` then reports `has_more`. The `ListTree` pass leaves the cut commit out, so it is not taken for a root commit. Nothing fails. |
| `git log -1 -- <path>` | Per-path last commit for `ListTree` and `ReadBlob` | 1 MiB (`maxLastCommitOutput`), because it runs once per entry | As above. |
| `for-each-ref` | `ListBranches`, `ListTags` | Streamed. 64 MiB (`maxRefListOutput`), 1 MiB per field. | The refs read so far are returned. |
| `ls-tree -l` of one directory | `ListTree`, `FindReadme` | 64 MiB (`maxTreeListOutput`), about 700,000 entries | `ErrOutputTooLarge`, which the overview and tree routes return as 422. |
| `cat-file --batch` tree reads | `ListTree` last commits | 64 MiB of tree data per listing (`maxLastCommitTreeBytes`) | The pass stops. Entries it did not reach use the per-path fallback. |
| `ls-tree -r` | `ComputeLanguages`, `WriteArchive` | See the Languages and Archive rows in [Operations](#operations). | Stats unavailable, or archive refused. |
| Diff commands | `GetCommitDiff`, `Compare` | See [Diff size caps](#diff-size-caps). | |
| `merge-tree` | Mergeability and merges | 64 MiB (`maxMergeTreeOutput`). It runs with `--no-messages`. | `ErrMergeTooLarge` |
| Anything else through `runGit` | | 256 MiB (`maxGitOutput`) | `ErrOutputTooLarge` |

Capping stdout is not enough for every command. Git builds the whole list of changed paths in memory before it prints a diff or merges, so `git log --name-only`, `git diff`, or `git merge-tree` on a tree bomb grows the git process by hundreds of MiB and prints nothing. That is why `ListTree` compares one tree level at a time, and why diffs and merges count the changed files before git starts ([Diff size caps](#diff-size-caps), [Merge size limit](#merge-size-limit)).

`maxLogOutput`, `maxLogField`, and `maxTreeListOutput` are package variables so tests can lower them. `output_cap_test.go` covers tree bombs and huge messages.

### Diff size caps

`GetCommitDiff` and `Compare` (and so the commit, compare, and PR diff routes) go through `cappedDiff`. It first counts the changed files. Then it runs the diff three times: name-status, numstat, and patch. Each run uses `runGitCapped`, so a pushed commit with a huge diff cannot exhaust the server's memory.

A merge commit is diffed against its first parent only (`--diff-merges=first-parent`).

The count (`countChangedFiles` in `changecount.go`) reads the two trees level by level through one `git cat-file --batch-command` process. It skips folders that have the same object ID on both sides.

- The limit is `GITLY_MAX_DIFF_FILES` (default 5000, from 1 to 10000, see the [README](../../README.md)).
- The count also stops at 100,000 folder pairs or 64 MiB of tree data, and on a malformed tree.
- When the count stops for any of these reasons, `git diff` does not run. The result has empty `files` and `patch`, with `files_truncated` and `patch_truncated` true. The commit, the commit list, and mergeability are still filled in.
- When the changed paths add up to more than the file list cap below, the call fails with `ErrOutputTooLarge`.

- The patch is capped at `DefaultPatchLimit` (10 MiB). Over the cap, the result still has every file with its stats (unless `files_truncated` is true), but `Patch` is empty and `PatchTruncated` (JSON `patch_truncated`) is true. Under the cap, `patch_truncated` is false.
- `WithPatchLimit(n)` is an option of `GetCommitDiff` and `Compare` that lowers the patch cap for one call. The effective cap is the lower of `n` and the engine's cap. Zero or less keeps the engine's cap. The commit and PR diff routes pass the `max_patch_bytes` query parameter to it. The PR detail and update routes use only the commits and mergeability, so they pass 1 byte to stop git early.
- The name-status and numstat outputs have a backstop cap of `DefaultDiffListLimit` (64 MiB). Over it, the call fails with `ErrOutputTooLarge`, which the API returns as 422.
- `Engine.SetDiffLimits(patchBytes, listBytes)` changes the byte caps. Tests use it to get small caps. `Engine.SetMaxDiffFiles` sets the file limit at startup.

### Merge size limit

`git merge-tree` also keeps every changed path in memory. So before every `merge-tree` run (mergeability, `merge`, `squash`, and each rebase step), the engine counts the files that changed between a merge base and each side.

- The limit is fixed at 100,000 changed files per side (`maxMergeFiles`). It is separate from the diff limit, so a pull request too large to show can still be merged. The folder, tree data, malformed tree, and path size stops of the [diff count](#diff-size-caps) apply too.
- When there are several merge bases, `checkMergeSize` checks all of them, and also the bases of the bases. A history that needs more than 32 `git merge-base` runs is refused.
- A rebase step checks the trees it merges: the replayed commit's parent against the tip and against the commit.
- Over the limit, the result is `ErrMergeTooLarge`. `merge-tree` does not run.
- A rebase that fast-forwards runs no merge, so it has no limit.

### Compare, mergeability, and PR refs

- `Compare(baseRepoID, baseRef, headRepoID, headRef)` resolves the base in the base repo and the head in the head repo. A same-repo compare runs in that repo. A cross-fork compare never fetches into the base repo, because a fetch would leave the head repo's objects in the base repo's object store, where its readers could read them by SHA until the next gc. Instead, `tempCompareRepo` creates a temporary bare repo (in the OS temp dir) whose `objects/info/alternates` lists both repos' object dirs. The compare, including the mergeability `merge-tree` run, happens in that repo, and it is deleted afterward, also on error. Nothing is written to either real repo.
- The compare lists up to 250 commits in `base..head`, streamed and capped ([Output caps](#output-caps)). Then it produces `diff -M` output with the caps from [Diff size caps](#diff-size-caps). It diffs the merge base against head, as `base...head` does, and diffs base against head when there is no merge base.
- `PrepareMerge` still uses `fetchToTempRef` for a cross-fork head that is not in the base repo, because the merge result must be written to the base repo. It fetches the head into `refs/gitly-tmp/<random>` and deletes that ref when done. Every `git fetch` in the engine passes `--no-write-fetch-head`, so a cross-repo fetch leaves no `FETCH_HEAD` in the base repo that would point at the other repo's commit.
- `CheckMergeable` resolves both refs, checks the [merge size limit](#merge-size-limit), and runs `git merge-tree --write-tree --name-only --no-messages <base> <head>`. Exit 0 means clean. Exit 1 means conflicts, and the file names after the tree line are returned as `conflict_files`. Other failures, including `ErrMergeTooLarge`, return an error, and `Compare` reports `mergeable: false` with no conflict files in that case. This needs Git 2.38 or newer. Rebase merges need Git 2.40 or newer (see below).
- `refs/pull/<n>/head` lives in the **base** repo. `SyncPRHead(baseRepoID, headRepoID, n, headBranch)` runs `git fetch --no-tags --force --no-write-fetch-head <head repo path> +refs/heads/<branch>:refs/pull/<n>/head` and returns the new SHA. It holds the base repo's lock. This is how cross-fork PRs get their head commits into the base repo, and how a PR keeps working after the head branch is deleted.

### Merge strategies (`PrepareMerge`, `UpdateBranch`, `DeleteHeadBranch`)

A merge has three steps, and the base branch moves only in the second one. The API handler (`handleMergePull`) runs the three steps itself, so the branch can move inside the database transaction that marks the PR merged ([store methods that also change Git](database.md#store-methods-that-also-change-git)). `MergePR` runs all three in order for callers that have no database step. The API does not use it.

**`PrepareMerge`** validates the strategy (`merge`, `squash`, `rebase`) and the refs, then builds the commit under the base repo's lock (`prepareMergeLocked`). It moves no branch. It returns the new SHA and the base SHA the commit was built on:

1. Resolve the base branch SHA and the head SHA. If the head ref is not found in the base repo and the PR is cross-fork, fetch it to a temp ref.
2. Build the commit message: title, plus a blank line and the optional body.
3. By strategy:
   - `merge`: after the [merge size check](#merge-size-limit), `git merge-tree --write-tree base head` gives a tree. `git commit-tree <tree> -p base -p head` makes a merge commit. A merge-tree exit 1 returns `ErrConflict`.
   - `squash`: the same tree, but `commit-tree` has only `-p base`, so the result is a single commit.
   - `rebase`: if base is already an ancestor of head, the result is the head SHA (fast-forward). Otherwise `rebaseCommits` replays the commits in the object store and never checks out files, so a pushed tree that would expand to a huge checkout costs no disk space outside the repo. It works like this:
     1. `git rev-list --reverse --topo-order --no-merges base..head` lists the commits. Merge commits are dropped, as `git rebase` does by default, so the result is linear. Over `maxRebaseCommits` (1000) commits, the merge fails with `ErrTooManyRebaseCommits`. That error wraps `ErrInvalidArg`, so the API answers 400.
     2. For each commit C, with the tip starting at base, the size check runs and then `git merge-tree --write-tree --merge-base=C^ <tip> C` gives the new tree. For a root commit (unrelated histories), the merge base is a parentless commit of the empty tree. A merge-tree exit 1 returns `ErrConflict`. This needs Git 2.40 or newer.
     3. If the new tree equals the tip's tree, C became empty and is dropped. A commit that was empty to begin with is kept, as `git rebase` does.
     4. Otherwise `git commit-tree <tree> -p <tip>` makes the new tip. It keeps C's author name, email, and date, and its full message, read from the raw commit object (capped at 1 MiB) and passed on stdin. The committer is the merging user.

     If every commit becomes empty, the result is the base SHA.
The new commit objects stay in the object store, unreferenced, until something points at them or `git gc` prunes them.

**`UpdateBranch`** runs `git update-ref refs/heads/<base> <new> <old>` under the repo lock. It is a compare-and-swap: if the branch no longer points at the SHA the commit was built on, it fails with `ErrNonFastForward`. A merge returns that as 409 `ref changed concurrently, please retry`. Nothing has changed, so the client can retry. The handler calls `UpdateBranch` inside `MarkPullRequestMergedThen`, right before the database commit:

- If the Git move fails, the transaction rolls back. The PR stays open, and the branch has not moved.
- If the commit fails after the move (`ErrCommitFailed`), the handler calls `UpdateBranch` again with the two SHAs swapped, which moves the branch back. If that also fails, the handler logs it. The branch then stays on the merge commit while the PR is open.

**`DeleteHeadBranch`** runs after the commit, only when the merger may delete the head branch. It deletes `refs/heads/<head>` in the head repo and ignores errors. It never deletes the head repo's default branch, or the base branch of a same-repo PR.

The commit author and committer are the merging user (display name or username, and email). A rebase keeps each commit's original author, and only the committer is the merging user. If the name or email is empty, `Gitly` and `noreply@gitly.local` are used.

### Concurrency and locking

- `Engine` keeps a `map[repoID]*sync.Mutex` (guarded by `Engine.mu`). The per-repo lock is taken by `InitBare`, `InitWithReadme`, `DeleteRepo`, `TrashRepo`, `RestoreRepo`, `SetDefaultBranch`, `SyncPRHead`, `prepareMergeLocked`, `UpdateBranch`, and `deleteBranchBestEffort`. `CloneBare` takes two locks through `lockTwo`, always in ascending ID order to avoid deadlocks.
- Read operations (browse, compare, archive) take no lock. Git's own ref locking and the compare-and-swap in `update-ref` protect against races with pushes. Pushes over HTTP and SSH also take no engine lock.
- The locks are in-process only. The code assumes one backend process per data directory.
- Lock map entries are never removed.

---

## Protected branches

Package `backend/internal/protect`. The repo owner protects existing branches. A rule names one branch and turns on options. The rules are stored in `protected_branches` and `protected_branch_bypass` ([schema](database.md#schema-overview)), and managed through [the API](api.md#protected-branches). Git enforces them for pushes in a `pre-receive` hook. The merge endpoint checks them for pull request merges.

### Rules

- A rule matches one branch by exact, case-sensitive name, such as `main`. There are no patterns and no globs. A repo has at most one rule per branch. The branch must exist when the rule is made (`Engine.BranchExists`, which lists refs, so a tag with the same name does not count). `protect.ValidateBranch` rejects an empty name, one over 255 bytes, spaces, control characters, any of `* ? [ ] \ ~ ^ :`, `@`, a `refs/` prefix, a leading `/` or `-`, a trailing `/` or `.`, `..`, `//`, `@{`, and path parts that start with `.` or end in `.lock`.
- A rule has six options. At least one must be on.

| Option | What it blocks |
| --- | --- |
| `restrict_creations` | Creating the branch by push. |
| `restrict_updates` | Every update of the branch by push, and every pull request merge into it. |
| `restrict_deletions` | Deleting the branch. |
| `require_linear_history` | A push that adds a merge commit, and the `merge` strategy for pull requests. Squash and rebase merges are allowed. |
| `block_force_pushes` | An update that is not a fast-forward, and deleting the branch. |
| `require_pull_request` | Direct push updates of an existing branch, and deleting the branch. Pull request merges are allowed. |

- Only `refs/heads/*` is checked. Tags are never protected.
- A rule has a bypass list of users. A listed user skips that rule. The repo owner is not exempt unless on the list.
- `Check` looks at the update type. A deletion is blocked by `restrict_deletions`, `require_pull_request`, or `block_force_pushes`, with the reason `deleting this branch is not allowed`. A deletion skips a pull request and is the most extreme force push. If it were allowed, a pusher could delete the branch and then push it again with any history, because creation rules do not check history against the old branch. A creation consults `restrict_creations`, then `require_linear_history`. An update consults `restrict_updates`, `require_pull_request`, `block_force_pushes`, then `require_linear_history`. The first violation blocks the update.

### The hook

- At `serve` start, `cmdServe` calls `protect.InstallHook` on `<GITLY_DATA_DIR>/git-hooks` (made absolute). It creates `pre-receive` there as a symlink to the running binary, swapped in with a rename so a running push never sees a missing hook. If this fails, startup fails. `SetHooksDir` then gives the path to the transport adapter.
- When rules apply to a pusher, both transports start `git receive-pack` with `-c core.hooksPath=<dir>` and put the rules in the environment as JSON in `GITLYHOOK_RULES`. Rules the pusher bypasses are left out. The name has no `GITLY_` prefix on purpose. It is set per push and is not a deploy setting, so the [env coverage test](../../AGENTS.md#cross-app-rules) must ignore it. With no rules, no hook runs.
- `main` checks `protect.IsHookInvocation(os.Args[0])` before anything else. When the binary is started as `pre-receive`, it runs `protect.RunPreReceive` and exits. It reads no config and no database.
- The hook reads `<old> <new> <ref>` lines from stdin and runs `Check` on each. An all-zero new ID is a deletion, and an all-zero old ID is a create. It asks git only what a rule needs, once per ref, in git's own environment so it sees the pushed objects in the quarantine:
  - Force push: `git merge-base --is-ancestor <old> <new>`. Not an ancestor means a force push.
  - Merge commits: `git rev-list --merges -n 1`. For an update it looks at `old..new`. For a create it looks at `new --not --all`, because the refs have not moved yet.
- Both commands ignore replace refs (`hookGitEnv` sets `GIT_NO_REPLACE_OBJECTS=1`). Otherwise a pusher could first push a `refs/replace/*` ref that makes a rewritten commit look like a descendant of the branch, or hides a merge commit, and then push past the rule. Pushing replace refs is still allowed. They have no effect on the server.
- The hook reports every blocked ref, then exits 1, so one blocked ref rejects the whole push. The client sees:

```text
remote: gitly: branch "main" is protected: force pushes are not allowed
 ! [remote rejected] main -> main (pre-receive hook declined)
```

The reasons are:

- `creating this branch is not allowed`
- `updating this branch is not allowed`
- `deleting this branch is not allowed`
- `changes must be made through a pull request`
- `force pushes are not allowed`
- `merge commits are not allowed; the history must be linear`

### Fails closed

The push is rejected when:

- The rules in `GITLYHOOK_RULES` cannot be decoded (not one JSON array, unknown fields, trailing data, a bad branch name, or a rule with no option on): `gitly: protected branch rules are unreadable; push rejected`.
- The stdin is malformed (a line that is not three fields with hex IDs, a line over 4096 bytes, or more than 100000 lines), or a git check fails: `gitly: could not check protected branch rules: push rejected`.
- The server cannot load the rules, or has no absolute hooks directory. The [HTTP](#smart-http-backendinternalgithttphandlergo) and [SSH](#ssh-backendinternalgitsshservergo) sections give the status each transport returns.

An unset `GITLYHOOK_RULES` means no rules apply and the hook accepts the push. The server sets the variable on every push that has rules, and builds the git child's environment from scratch, so a client cannot clear or change it. Over SSH, `env` requests cannot set it either.

### Merging

A pull request merge does not go through `receive-pack`, so the hook does not see it. `handleMergePull` checks the rules itself with `protect.CheckMerge`, after the strategy check and before any Git work. The approvals check runs later, after the head is synced ([issues-and-pulls.md](issues-and-pulls.md#required-approvals)). An empty strategy counts as `merge`.

- `restrict_updates` blocks the merge: 403 `branch "main" is protected: updating this branch is not allowed`.
- `require_linear_history` blocks the `merge` strategy: 403 `branch "main" is protected: merge commits are not allowed; use squash or rebase`.
- `require_pull_request` and `block_force_pushes` do not block a merge. The merge is the pull request path, and it never rewrites the base branch.
- Rules the merger bypasses do not apply. If the rules cannot be loaded, the merge fails with 500.

`GET /pulls/{number}` returns `base_branch_rules` for signed-in viewers with write access, so the web UI can show this before the merge ([api.md](api.md#pull-requests)).

The "delete head branch" step is skipped when the head branch is protected against deletion for the merger in the head repo (by `restrict_deletions`, `require_pull_request`, or `block_force_pushes`), or when the rules cannot be loaded. The merge still succeeds ([issues-and-pulls.md](issues-and-pulls.md#pull-requests)).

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
3. The username (username or email) and password as account credentials. Inactive users and users with no password fail, after one password check against a dummy hash, so the reply takes as long as a wrong password ([Sign-in timing](security.md#sign-in-timing)). Admins and users with two-factor on are refused here, and must use a PAT ([security.md](security.md#two-factor-sign-in)). Password auth returns nil scopes, which means full access.

**Authorization (`authorize`):**

| Service | Rule |
| --- | --- |
| `git-upload-pack` | Public repo: anyone. Private repo, anonymous: 401 (so clients prompt for credentials). Private, signed in without read access, or repo missing: 404 `repository not found`. Private repo with a PAT: needs `repo:read` or `repo:write`, else 403. |
| `git-receive-pack` | Anonymous: 401. No read access or repo missing: 404. Read but no write access: 403 `forbidden`. PAT without `repo:write`: 403. |

A nonexistent repo and an unreadable private repo look the same to anonymous callers (401) and to signed-in users (404).

**Protocol.** `info/refs` runs git with the request's `Git-Protocol` header as `GIT_PROTOCOL`, but only if it contains just letters, digits, and `= : . - _` (max 128 chars). The POST body can be gzip-encoded (`Content-Encoding: gzip`). The handler streams git's stdout to the response. If writing the response fails, it drains the rest of git's output so git can finish its ref updates ([Pushes that outlive the client](#pushes-that-outlive-the-client)). After every `receive-pack` that started, it calls `Backend.OnPush`, even when the response write failed or git exited with an error, because refs may have moved anyway. `OnPush` runs under a context that is not canceled when the client disconnects, with a 1 minute timeout (`onPushTimeout`). When no ref changed, for example because the pre-receive hook declined the push, `OnPush` finds nothing to do.

**Protected branches.** For a user with write access, `RepoAccess` also carries `PushRules` and `HooksDir`. When `PushRules` is not empty, `receive-pack` runs as `git -c core.hooksPath=<HooksDir> ... receive-pack` with the rules in `GITLYHOOK_RULES` ([Protected branches](#protected-branches)). If the rules apply but `HooksDir` is empty or not absolute, the handler logs the problem and answers 500 `internal server error` without starting git. The git child's environment is built from scratch (`gitEnv`), so the client cannot add variables to it.

**Replace refs.** `gitEnv` sets `GIT_NO_REPLACE_OBJECTS=1` in both transports. Without it, `receive-pack` would follow `refs/replace/*` when it checks that a push brings every object it needs, and could accept a branch whose history is missing objects. Such a push is refused with `missing necessary objects`.

**Size limits.** The push size limit comes from `GITLY_MAX_PUSH_SIZE` (default and maximum 1 GiB), passed in with `WithMaxPushSize`. For a user with write access, the handler uses the lower of that and `RepoAccess.PushLimit`, which is set from the repo size limits ([Repository size limits](#repository-size-limits)).

- `receive-pack` runs as `git -c receive.maxInputSize=<limit> receive-pack`. Once the pack passes the limit, git stops reading and rejects the push before any ref is updated. The client sees `remote: fatal: pack exceeds maximum allowed size` and `! [remote rejected] ... (unpacker error)`.
- The request body is capped too, both as sent and after gzip decoding, so a gzip bomb cannot inflate past the cap. The cap is the push size limit plus 16 MiB (`pushBodySlack`) for `receive-pack`, which leaves room for the ref update commands before the pack. For `upload-pack` it is 64 MiB (`defaultUploadPackLimit`), which holds over a million `have` lines. A `Content-Length` over the cap gets 413 before git starts. A body that passes the cap while streaming is cut off, and git fails on the broken input.

**Concurrency.** Each caller may run at most 32 git processes at once (`defaultMaxCallerCommands`). A signed-in caller is counted by user ID. An anonymous caller is counted by [client IP](security.md#client-ip-authclientip), and IPv6 addresses in the same /64 count as one. All anonymous requests together may run at most 128 (`defaultMaxAnonCommands`). Signed-in requests do not count toward that total, so anonymous traffic cannot use up their slots. The slot is taken after authorization and held until the handler returns, so it also covers `OnPush` and a push whose client is gone. A caller over its own cap gets 429, and an anonymous request over the total gets 503. Both have a `Retry-After` header and no `WWW-Authenticate` header, so git reports the error and keeps the stored credentials. The counting is in `backend/internal/limit`.

**Timeouts.** Each Git HTTP request has an idle deadline of 60 seconds (`defaultIdleTimeout`): every read of the request body and every write of the response moves the connection's read and write deadlines 60 seconds ahead. A request is also capped at 1 hour (`defaultMaxDuration`) in total. `upload-pack` runs under a context with the same deadline, and `receive-pack` gets some extra time ([Pushes that outlive the client](#pushes-that-outlive-the-client)). Git sends side-band keepalives every 5 seconds while it works without output, so a healthy transfer never stalls for 60 seconds. Both deadlines move together because, once the body is read, net/http keeps a background read pending and cancels the request if that read times out.

### SSH (`backend/internal/gitssh/server.go`)

- **Host key:** see [architecture.md](architecture.md#data-directory-layout). `ServerVersion` is `SSH-2.0-Gitly`.
- **Authentication:** public key only. `PublicKeyCallback` computes `ssh.FingerprintSHA256(key)` and calls `Backend.AuthenticateSSHKey`. The store looks up `ssh_keys.fingerprint`, requires an active user, and updates `last_used_at`. On success the user ID is stored in the connection's permissions. There is no password or keyboard-interactive auth.
- **Timeouts:** 15 seconds for the SSH handshake, 10 seconds for the key lookup. After the handshake, the connection is closed when nothing is read or written for 5 minutes (`defaultIdleTimeout`). Each read or write moves the deadline ahead. Each git command runs under its own context, canceled after 1 hour (`defaultCommandTimeout`) or when the connection ends. A push gets some extra time ([Pushes that outlive the client](#pushes-that-outlive-the-client)).
- **Channels:** only `session` channels. Other types are rejected. One connection may have at most 10 session channels open at once (`defaultMaxSessions`). More are rejected with `too many open sessions`.
- **Connections:** at most 512 open connections (`defaultMaxConns`), and 64 per client address (`defaultMaxConnsPerIP`). IPv6 addresses in the same /64 count as one. Connections count from accept, so clients that never sign in count too. A connection over a cap is closed at once with no message, and logged at most once a minute. The address is the direct peer's. If a proxy or Docker hides the client address, all users behind it share one per-address cap.
- **Commands per user:** at most 32 git commands at once per user, over all their connections (`defaultMaxUserCommands`). The slot is taken before the repo lookup and held until git and `OnPush` are done, so a push that outlives its connection still counts. Over the cap: `ERROR: too many git commands running for your account, try again later`, with exit status 1.
- **Accept errors:** a temporary error, such as too many open files, is retried after 5 ms, doubling up to 1 second. Any other accept error ends `Serve`, which stops the whole process.
- **Push size:** `receive-pack` runs as `git -c receive.maxInputSize=<limit> receive-pack`, with the limit from `GITLY_MAX_PUSH_SIZE` (`WithMaxPushSize`). A larger push is rejected before any ref is updated, as over HTTP. For a user with write access, the limit is also lowered by `RepoAccess.PushLimit` ([Repository size limits](#repository-size-limits)).
- **Protected branches:** when `RepoAccess.PushRules` is not empty, `receive-pack` runs with `-c core.hooksPath=<HooksDir>` and `GITLYHOOK_RULES` set, as over HTTP ([Protected branches](#protected-branches)). If `HooksDir` is empty or not absolute, the server logs it, writes `ERROR: internal server error` to stderr, and exits with status 1 without starting git. The `env` request cannot set `GITLYHOOK_RULES`, because only `GIT_PROTOCOL` is accepted.
- **Session requests:**
  - `env`: only `GIT_PROTOCOL` with a safe value is accepted. Others are refused.
  - `pty-req`: refused.
  - `shell`: replies, writes `Gitly SSH only supports Git operations.` to stderr, exits with status 1.
  - `exec`: handled by `handleExec`.
  - everything else: refused.
- **Command parsing (`parseGitCommand`):** the command must be `git-upload-pack` or `git-receive-pack`, followed by one path argument. The path may be in single quotes, double quotes, or bare, with optional leading `/`, and must be exactly `owner/repo` with an optional `.git` suffix. Segments are limited to letters, digits, `-`, `_`, `.`, at most 128 characters, no `..`, and no leading `-`. Anything else is `ERROR: invalid git command`.
- **No shell.** The server never starts a shell. It runs `git upload-pack <path>` or `git receive-pack <path>` directly with `exec.CommandContext`, where `<path>` is `Engine.RepoPath(repoID)` from the database lookup. The client's path text is only used to look up the owner and repo name.
- **Authorization:** `Backend.ResolveRepoAccess` (the adapter also checks `IsActive` on every command). Unknown repo or no read access: `ERROR: repository not found`. `receive-pack` without write: `ERROR: permission denied: you do not have write access to this repository`. SSH keys carry no scopes.
- After every `receive-pack` that started, it calls `Backend.OnPush`, whatever `Wait` returned. A client that closes the channel after sending the pack makes the report-status write fail, so `Wait` returns an error even though git updated the refs and exited 0. `OnPush` runs under a context that the closed connection cannot cancel, with a 1 minute timeout (`onPushTimeout`). The exit status sent to the client is unchanged.

### Pushes that outlive the client

Stopping `receive-pack` at once could leave a push half done, or leave a ref lock that blocks later pushes. So both transports treat a push differently from a fetch.

- A fetch stops at once when the client goes away.
- A push that the client sent in full keeps running after the client disconnects, or after the 1 hour cap. It gets up to 5 more minutes (`GraceContext`). Then git gets a graceful stop (`StopGracefully`, see [Running git safely](#running-git-safely)).
- A push cut off mid-pack ends at once and changes no ref, because git's input ends early.
- During [shutdown](architecture.md#shutdown), the 5 minutes become 5 seconds. `OnPush` then gets 5 seconds too.
- Over SSH, output to a client that is gone is dropped (`lossyWriter`), so git does not die of a broken pipe. Over HTTP, the handler drains git's output.
- `OnPush` runs once in every case.

### `TransportAdapter` and `OnPush`

`api.TransportAdapter` (`transport_adapter.go`) is built once in `NewServer`. `HTTPBackend()` and `SSHBackend()` return thin wrappers around it. Their `OnPush` methods call `TransportAdapter.OnPush(ctx, repoID, pusherID)`. Both transports pass the authenticated user who pushed, and call it after every `receive-pack` that started, even when the client went away. The `ctx` argument is ignored. `OnPush` creates its own context with a 30 second timeout (`onPushTimeout`), so a client disconnect does not cancel the sync.

[Shutdown](architecture.md#shutdown) does cut `OnPush` short. It ends 5 seconds after shutdown began, or 5 seconds after it started if shutdown had already begun (`defaultOnPushShutdownGrace`). The tradeoff: PR heads that were not synced by then stay behind until the next push to the same head repo, or until the PR is merged, which syncs the head first. One log line says how many: `post-push: repo <id>: stopped early, <n> of <total> open PRs not synced`.

The adapter also loads the pusher's protected branch rules. In `ResolveRepoAccess` (HTTP and SSH), a user with write access gets `PushRules` from `TransportAdapter.PushRules`, which calls `Store.PushRulesForUser`, and `HooksDir` from `SetHooksDir`. Like `PushLimit`, this runs on every request from a writer, fetches included. If the rules cannot be loaded, the request fails: HTTP answers 500, and SSH answers `ERROR: repository not found`. The push never runs without its rules.

`OnPush` does, in order. Each step is best effort. A failure is logged as `post-push: repo <id>: ...` (with `PR <id>` for a PR step), and the next step still runs:

1. `TouchRepoUpdatedAt`.
2. Measures the repo and saves its size to `repositories.disk_size` ([Repository size limits](#repository-size-limits)).
3. If `refs/heads/<default_branch>` does not exist (for example, the first push used a different branch name), takes the newest branch from `ListBranches`, sets `HEAD` to it with `SetDefaultBranch`, and saves it with `UpdateRepo`. If the save fails, `HEAD` is set back to the old default branch.
4. For every open PR whose **head repo** is the pushed repo (`ListOpenPRsForHeadRepo`), skips the PR when it is cross-fork and its author is inactive or can no longer read the head repo (`prHeadAccessible`). Otherwise it runs `SyncPRHead` into the PR's base repo, resolves the base branch SHA, and saves both with `UpdatePRSHAs`. When the PR's head commit changed, it emails the PR's watchers and participants that the pusher pushed ([issues-and-pulls.md](issues-and-pulls.md#email-notifications)).

Three cases are not logged. A PR skipped by the access check (including when the author or access lookup fails). A PR whose head branch was deleted. A base branch that cannot be resolved, where the stored base SHA is kept.

`handleMergePull` also calls `OnPush` after a successful merge, with the merger as the pusher, because the base branch moved.
