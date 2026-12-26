# Known issues and sharp edges

These are facts about the current code that are easy to trip over. "Open issues" are gaps that should be fixed. "By design" lists behavior that is intended but often surprises people.

## Open issues

- **Login timing shows which accounts exist.** `handleAuthLogin` runs Argon2id only when the account exists, is active, and has a password. An unknown login answers faster, so timing reveals whether an email or username has an account. Git HTTP Basic auth has the same pattern. Forgot password has a smaller difference: a real account also writes a token row. Its reply body is identical.
- **Queued email can be lost.** Notifications wait in an in-memory queue (256 messages). A crash or a full queue drops them, and a failed send is retried only once. Forgot-password email uses the same queue, so a burst of notifications (for example many @mentions) can drop reset emails for other users. Invite and admin reset emails are sent before the response, so the admin sees a failure.
- **Merge is not atomic across Git and the database.** If the Git merge succeeds and `MarkPullRequestMerged` then fails, the branch has moved but the PR is still open.
- **Repo update is not atomic with `HEAD`.** `handleUpdateRepo` saves the new default branch in the database first, then updates `HEAD`. If the Git step fails, the response is 500 but the database already changed.
- **`OnPush` ignores errors.** Failures while touching `updated_at`, adopting a default branch, or syncing PR heads are dropped without a log line.
- **Expired sessions and used or expired invite tokens are never deleted.** Lookups ignore them, but they stay in the tables. No cleanup job exists.
- **Repo delete order.** The store row is deleted first, then the bare repo. A failure to remove the directory is ignored and leaves an orphan `<id>.git`. IDs are never reused (`AUTOINCREMENT`), so orphans do not collide with new repos.
- **Repos can outgrow the push limit.** `GITLY_MAX_PUSH_SIZE` caps one push, not a repo's total size. Many pushes can still fill the data disk.
- **Edits can repeat a mention email.** Gitly does not store who was mentioned. An edit compares the old and new text, so removing a mention and adding it back in two edits emails that user again each time ([issues-and-pulls.md](issues-and-pulls.md#email-notifications)).

## By design

- **Open contribution on public repos.** Any signed-in user who can read a repo can open issues and PRs, comment, review, and upload attachments. Uploads count against the uploader's `GITLY_ATTACHMENT_QUOTA` (250 MiB by default). Only the owner and collaborators can edit others' content, set labels, assignees, and reviewers, and merge ([issues-and-pulls.md](issues-and-pulls.md)).
- **Admins have no implicit repo access.** An admin who is not a collaborator gets 404 on private repos ([security.md](security.md#repository-visibility-404-never-403)).
- **Admin reset and forgot password do not invalidate the old password.** It keeps working until the user completes the link, so a reset request cannot lock anyone out.
- **Wrong passwords can lock an account's password sign-in.** After 20 failed password checks in 15 minutes, from any IP, login, password change, and Git HTTP password auth for that account return 429 until the window passes. Sessions, tokens, and SSH keys keep working ([security.md](security.md#failed-password-limits-passwordlimits-in-apimiddlewarego)).
- **Rate limits trust `X-Forwarded-For` from private addresses by default.** Anyone who reaches the backend port from a loopback or private address can pick their own rate-limit key. Set `GITLY_TRUSTED_PROXIES` to your proxies' addresses, or keep the port closed to everything else ([security.md](security.md#client-ip-authclientip)).
- **Rate limits and repo locks are per process and in memory.** Limits reset on restart. The per-repo mutexes in `git.Engine` do not protect against a second backend process on the same data directory, and the lock map never shrinks. Run one backend process per data directory.
- **Large diffs show no patch.** When a commit, compare, or PR diff patch is over 10 MiB, the API returns only the file list and stats (`patch_truncated: true`). There is no way to see the patch, even per file.
- **Merging never waits for checks.** Gitly has no CI integration. Required approvals are off by default. When they are off, any writer can merge any open PR that has no conflicts. When they are on, only the repo owner can bypass them ([issues-and-pulls.md](issues-and-pulls.md#required-approvals)).
- **Link scanners that run scripts can spend a setup link.** The setup page claims its link from the browser, so plain link scanners do not spend it, but a scanner that runs page scripts would. The admin can send a new link.
- **Archives and raw blobs stream after sending 200.** An error partway through shows up as a truncated body, not an error status.
