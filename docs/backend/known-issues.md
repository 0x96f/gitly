# Known issues and sharp edges

These are facts about the current code that are easy to trip over. They are not necessarily bugs.

- **`must_change_password` is not enforced** by the backend ([security.md](security.md#must_change_password)).
- **Expired sessions and used or expired invite tokens are never deleted.** They are ignored by lookups but stay in the tables. No cleanup job exists.
- **Deleting a repo leaves its attachment files on disk.** `Store.DeleteRepo` removes the `attachments` rows by cascade, and `handleDeleteRepo` removes only the bare repo directory.
- **Rate limits trust `X-Forwarded-For` from private addresses by default.** Anyone who reaches the backend port from a loopback or private address can pick their own rate-limit key. Set `GITLY_TRUSTED_PROXIES` to your proxies' addresses, or keep the port closed to everything else ([security.md](security.md#client-ip-authclientip)).
- **Wrong passwords can lock an account's password sign-in.** After 20 failed password checks in 15 minutes, from any IP, login, password change, and Git HTTP password auth for that account return 429 until the window passes. Sessions, tokens, and SSH keys keep working ([security.md](security.md#failed-password-limits-passwordlimits-in-apimiddlewarego)).
- **Rate limits are in memory.** They reset on restart.
- **Large diffs show no patch.** When a commit, compare, or PR diff patch is over 10 MiB, the API returns only the file list and stats (`patch_truncated: true`). There is no way to see the patch, even per file.
- **Limited merge gating.** Merging never waits for passing checks. Required approvals are off by default. When they are off, any writer can merge any open PR that has no conflicts. When they are on, only the repo owner can bypass them ([issues-and-pulls.md](issues-and-pulls.md#required-approvals)).
- **Merge is not atomic across Git and the database.** If the Git merge succeeds and `MarkPullRequestMerged` then fails, the branch has moved but the PR is still open.
- **Repo delete order.** The store row is deleted first, then the bare repo. A failure to remove the directory is ignored and leaves an orphan `<id>.git`. IDs are never reused (`AUTOINCREMENT`), so orphans do not collide with new repos.
- **Admin reset and forgot password do not invalidate the old password.** It keeps working until the user completes the link, by design, so a reset request cannot lock anyone out.
- **Queued email is lost on crash.** Notifications wait in an in-memory queue (256 messages). A crash or a full queue drops them, and a failed send is retried only once. Invite and admin reset emails are sent before the response, so the admin sees a failure.
- **Link scanners that run scripts can spend a setup link.** The setup page claims its link from the browser so plain link scanners do not spend it, but a scanner that runs page scripts would. The admin can send a new link.
- **Forgot password timing.** For a real account the request also writes a token row, so it takes slightly longer than for an unknown login. The reply body is identical.
- **Archives and raw blobs stream after sending 200.** Errors partway show up as truncated bodies.
- **`ErrEmptyRepo` and `ErrForbidden` are defined but never produced.**
- **Any reader can open issues, PRs, comments, reviews, and upload attachments** on a repo they can read, including public repos. Only edits to others' content, labels, assignees, and merging need extra rights.
- **No HTTP read or write timeouts.** `http.Server` sets only `ReadHeaderTimeout` (10s) and `IdleTimeout` (120s) in `cmd/gitly/main.go`. SSH Git commands have no timeout either, apart from the handshake (15s) and key lookup (10s).
- **No size limit on Git pushes.** `githttp.serveRPC` copies the request body to `git` without a cap. The 1 MiB and 12 MiB limits apply to the REST API only.
- **Locks are per process.** The per-repo mutexes in `git.Engine` do not protect against a second backend process on the same data directory. The lock map never shrinks.
- **`OnPush` ignores errors.** Failures while touching `updated_at`, adopting a default branch, or syncing PR heads are dropped silently.
- **Repo update is not atomic with `HEAD`.** `handleUpdateRepo` saves the new default branch in the database first, then updates `HEAD`. If the Git step fails the response is 500 but the database already changed.
- **Assignees are not checked against collaborators.** `SetIssueAssignees` and `SetPRAssignees` only require that the user ID exists.
- **No user deletion and no repo listing.** No endpoint deletes users, and no endpoint lists or searches all repositories.
- **Admins have no implicit repo access.** This is by design (see [security.md](security.md#repository-visibility-404-never-403)), but it surprises people: an admin who is not a collaborator gets 404 on private repos.
- **Edits can repeat a mention email.** Gitly does not store who was mentioned. An edit compares the old and new text, so removing a mention and adding it back in two edits emails that user again each time ([issues-and-pulls.md](issues-and-pulls.md#email-notifications)).
