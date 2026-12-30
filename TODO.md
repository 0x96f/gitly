# TODO

Work that is planned but not built yet.

## Required approvals: remaining gaps

Required approvals work, but these edges are known and not handled yet. See [docs/backend/issues-and-pulls.md](docs/backend/issues-and-pulls.md#required-approvals).

- **Race when removing a reviewer.** Only users with write access may remove a reviewer who has already approved or requested changes. `handleSetPRReviewers` checks this against reviewer states it read before calling `SetPRReviewers`. If a review lands between the read and the save, an author without write access can remove that reviewer. Fix: move the check into the `SetPRReviewers` transaction, and pass in whether the caller can write.

## Backlog

- **Replace refs can bypass protected branches** (security, fix first). The pre-receive hook in `backend/internal/protect/hook.go` runs `git merge-base --is-ancestor` and `git rev-list --merges`, and both follow `refs/replace/*`. Anyone with push access can push a replace ref that makes a rewritten commit look like a descendant of the branch, and then force-push past `block_force_pushes`. This was reproduced with the same `merge-base` command in a stand-in hook, not with Gitly's own hook. `require_linear_history` probably has the same gap, but that is not tested. Fix: set `GIT_NO_REPLACE_OBJECTS=1` on both hook commands, as `baseGitEnv` in `backend/internal/git/engine.go` does, and add a test for each rule.
- **Mark PRs merged by a plain push.** When someone merges a PR's head into its base branch outside Gitly and pushes, the PR stays open. `OnPush` could mark an open PR as merged when its head commit becomes reachable from the base branch. Squash merges cannot be detected this way.
- **Passkeys (WebAuthn).** Let users sign in with a passkey, and register one as a second factor. Use `go-webauthn/webauthn` in the Go backend, so sessions stay in one place. It needs a new migration for credential rows (credential ID, public key, sign count, user ID), register and sign-in endpoints under `/api/v1/auth` and `/api/v1/user`, and UI in settings and on the login page. A passkey sign-in must skip the TOTP and email challenge, because it is already two factors. Git over HTTP keeps using PATs.
- **OIDC single sign-on.** Add an optional OpenID Connect login (Authentik, Keycloak, Google Workspace, and so on) with `coreos/go-oidc`. A successful OIDC login ends in a normal `gls_` session. The operator configures one provider with env vars (issuer URL, client ID, client secret). Decide how accounts are linked: only to existing users with a matching verified email, or also creating users on first login. Creating them would break the rule that only admins create accounts. OIDC users still need PATs or SSH keys for Git.
- **Migrate repositories from GitHub.** Import a repository from GitHub, including pull requests and issues if possible (optional, checkboxes to import them).
- **Releases.** Add GitHub-style releases to a repository. Every release points to a tag: the user picks an existing tag or creates a new one from a branch or commit. Users with write access can edit the release name and description (Markdown) and upload files as release assets. Each release page also links to source archives of the tag as `.tar.gz` and `.zip`, built with `git archive`. Store assets on disk under the data directory (or the configured storage), and enforce a size limit. Releases and their downloads follow the repo's read rules, so a private repo returns 404. It needs a new migration for releases and assets, REST endpoints, and a releases list and release page in the web UI.
- **Explore an OpenAPI spec with `openapi-typescript`.** Find out whether to describe the REST API in an OpenAPI spec and generate the web types and a typed client from it with `openapi-typescript` (and maybe `openapi-fetch`). Unlike struct codegen, this also types the endpoints, params, and request bodies. Compare the options: hand-written spec, annotations (`swag`), or a spec-first router such as `huma`. Weigh the migration cost against keeping the hand-written mirror in `web/src/lib/types/`, and decide.

## Security audit follow-ups

From the 2026-12-29 security audit (`REPORT.md`). Findings #1 to #6 and #8 to #12 are fixed. These are not. Read the cited code before acting, because the findings were model-generated and model-checked.

- **Deploy script trusts any SSH host key on first contact** (medium, #7). `infra/scripts/sync-and-deploy.sh` uses `StrictHostKeyChecking=accept-new` with an empty known_hosts file, then sends `gitly.env` and `backup.env` (secret key, R2 keys, admin password, mail tokens). A network attacker during the first deploy gets all of them. Fix: generate an ed25519 host key in `infra/sst.config.ts`, install it through cloud-init `ssh_keys`, write its public key into known_hosts before the first connection, and use `StrictHostKeyChecking=yes`. This probably needs `@pulumi/tls`, a new dependency.
- **Close or reopen can overwrite a concurrent merge** (low, #13). `UpdatePullRequest` in `backend/internal/store/pulls.go` reads the state, then runs `UPDATE ... WHERE id = ?` with no state condition. A merge that commits in between is overwritten to closed or open, while `merge_commit_sha` stays set. Fix: add `AND state <> 'merged'` (or `AND state = ?`) and return `ErrConflict` when no row changes.
- **Deactivated users' approvals still count** (low, #14). `hydratePRApprovals` and `eligibleReviewer` in `store/pulls.go` check owner or write-collaborator membership but not `users.is_active`. Fix: require `is_active = 1` there, as `requestableReviewer` does.
- **Finish the audit.** The audit stopped early. The cross-unit, lifecycle, entry-point, history, variant, and dependency passes did not run, so bugs that span several files (for example, a revoked session or key that still works) are not covered. Run those passes, including the variant search for the fixed findings.

## Known issues

Gaps in the current code that should be fixed.

- **Queued email can be lost.** Notifications wait in an in-memory queue (256 messages). A crash or a full queue drops them, and a failed send is retried only once. Forgot-password email uses the same queue, so a burst of notifications (for example many @mentions) can drop reset emails for other users. Invite and admin reset emails are sent before the response, so the admin sees a failure.
- **Edits can repeat a mention email.** Gitly does not store who was mentioned. An edit compares the old and new text, so removing a mention and adding it back in two edits emails that user again each time ([issues-and-pulls.md](docs/backend/issues-and-pulls.md#email-notifications)).
- **Protected branches can be dodged on a case-insensitive filesystem.** A rule matches the exact, case-sensitive branch name. On a case-insensitive filesystem (for example some macOS dev setups), a push to `MAIN` may write the same loose ref file as `main`, so `MAIN` does not match the rule for `main`. Linux deployments are not affected ([git.md](docs/backend/git.md#protected-branches)).
- **Web types are not checked against the backend.** `web/src/lib/types/` is hand-written, with no check against the backend ([recipes.md](docs/frontend/recipes.md)).

### By design

Intended behavior that often surprises people. Revisit only if the trade-off changes.

- **Open contribution on public repos.** Any signed-in user who can read a repo can open issues and PRs, comment, review, and upload attachments. Uploads count against the uploader's `GITLY_ATTACHMENT_QUOTA` (250 MiB by default). Only the owner and collaborators can edit others' content, set labels, assignees, and reviewers, and merge ([issues-and-pulls.md](docs/backend/issues-and-pulls.md)).
- **Admins have no implicit repo access.** An admin who is not a collaborator gets 404 on private repos ([security.md](docs/backend/security.md#repository-visibility-404-never-403)).
- **Admin reset and forgot password do not invalidate the old password.** It keeps working until the user completes the link, so a reset request cannot lock anyone out.
- **Wrong passwords can lock an account's password sign-in.** After 20 failed password checks in 15 minutes, from any IP, login, password change, 2FA settings, admin confirm, and Git HTTP password auth for that account return 429 until the window passes. Sessions, tokens, and SSH keys keep working ([security.md](docs/backend/security.md#failed-password-limits-passwordlimits-in-apimiddlewarego)).
- **Rate limits trust `X-Forwarded-For` from private addresses by default.** Anyone who reaches the backend port from a loopback or private address can pick their own rate-limit key. Set `GITLY_TRUSTED_PROXIES` to your proxies' addresses, or keep the port closed to everything else ([security.md](docs/backend/security.md#client-ip-authclientip)).
- **Rate limits and repo locks are per process and in memory.** Limits reset on restart. The per-repo mutexes in `git.Engine` do not protect against a second backend process on the same data directory, and the lock map never shrinks. Run one backend process per data directory.
- **Large diffs show no patch.** When a commit, compare, or PR diff patch is over 10 MiB, the API returns only the file list and stats (`patch_truncated: true`). There is no way to see the patch, even per file.
- **Merging never waits for checks.** Gitly has no CI integration. Required approvals are off by default. When they are off, any writer can merge any open PR that has no conflicts. When they are on, only the repo owner can bypass them ([issues-and-pulls.md](docs/backend/issues-and-pulls.md#required-approvals)).
- **Link scanners that run scripts can spend a setup link.** The setup page claims its link from the browser, so plain link scanners do not spend it, but a scanner that runs page scripts would. The admin can send a new link.
- **Archives and raw blobs stream after sending 200.** An error partway through shows up as a truncated body, not an error status.
- **Size limits are checked per push and are approximate.** Gitly compares the pack size with the repo's measured size before each push. Disk growth can differ from the pack size. Two pushes or forks that run at the same time can both pass and overshoot together. The next push is checked again ([git.md](docs/backend/git.md#repository-size-limits)).
- **A full repo accepts only pushes that delete refs.** When a repo is at its size limit, or its owner is at the repo quota, each push may send at most 1 byte of pack. Deletes send no pack, so they still work. Git also sends an empty pack for a branch create at an existing commit, so that works too.
- **Forgot-password jobs are dropped above 8 at once.** The reply is the same either way, so no email is sent and the user sees no error. A dropped request does not start the 5-minute reset cooldown, so the user can ask again ([security.md](docs/backend/security.md#sign-in-timing)).
