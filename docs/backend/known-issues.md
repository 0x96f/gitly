# Known issues and sharp edges

These are facts about the current code that are easy to trip over. "Open issues" are gaps that should be fixed. "By design" lists behavior that is intended but often surprises people.

## Open issues

- **Queued email can be lost.** Notifications wait in an in-memory queue (256 messages). A crash or a full queue drops them, and a failed send is retried only once. Forgot-password email uses the same queue, so a burst of notifications (for example many @mentions) can drop reset emails for other users. Invite and admin reset emails are sent before the response, so the admin sees a failure.
- **Edits can repeat a mention email.** Gitly does not store who was mentioned. An edit compares the old and new text, so removing a mention and adding it back in two edits emails that user again each time ([issues-and-pulls.md](issues-and-pulls.md#email-notifications)).
- **Protected branches can be dodged on a case-insensitive filesystem.** A rule matches the exact, case-sensitive branch name. On a case-insensitive filesystem (for example some macOS dev setups), a push to `MAIN` may write the same loose ref file as `main`, so `MAIN` does not match the rule for `main`. Linux deployments are not affected ([git.md](git.md#protected-branches)).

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
- **Size limits are checked per push and are approximate.** Gitly compares the pack size with the repo's measured size before each push. Disk growth can differ from the pack size. Two pushes or forks that run at the same time can both pass and overshoot together. The next push is checked again ([git.md](git.md#repository-size-limits)).
- **A full repo accepts only pushes that delete refs.** When a repo is at its size limit, or its owner is at the repo quota, each push may send at most 1 byte of pack. Deletes send no pack, so they still work. Git also sends an empty pack for a branch create at an existing commit, so that works too.
- **Forgot-password jobs are dropped above 8 at once.** The reply is the same either way, so no email is sent and the user sees no error. A dropped request does not start the 5-minute reset cooldown, so the user can ask again ([security.md](security.md#sign-in-timing)).
