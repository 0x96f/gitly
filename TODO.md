# TODO

TITLE: Pin the SSH host key on first deploy
SIZE: M
SEVERITY: Medium
DESC: Security (audit #7). `infra/scripts/sync-and-deploy.sh` uses `StrictHostKeyChecking=accept-new` with an empty known_hosts file, then sends `gitly.env` and `backup.env` (secret key, R2 keys, admin password, mail tokens). A network attacker during the first deploy gets all of them. Generate an ed25519 host key in `infra/sst.config.ts`, install it through cloud-init `ssh_keys`, write its public key into known_hosts before the first connection, and use `StrictHostKeyChecking=yes`. The `@pulumi/tls` provider this needs is already in use. Plan for existing VMs first: the key goes into cloud-init user data, and changing that makes the Hetzner provider replace the VM.

---

TITLE: Stop losing queued email
SIZE: M
SEVERITY: Medium
DESC: Notifications wait in an in-memory queue of 256 messages (`backend/internal/mail/mail.go`). A crash or a full queue drops them, and a failed send is retried only once. Forgot-password email uses the same queue, so a burst of notifications (for example many @mentions) can drop reset emails for other users. Invite and admin reset emails are not affected: they are sent before the response, so the admin sees a failure.

---

TITLE: Finish the security audit
SIZE: L
SEVERITY: Medium
DESC: The 2026-12-29 audit (`REPORT.md`) stopped early. The cross-unit, lifecycle, entry-point, history, variant, and dependency passes did not run, so bugs that span several files (for example, a revoked session or key that still works) are not covered. Run those passes, including the variant search for the fixed findings. Read the cited code before acting on a finding, because findings are model-generated and model-checked.

---

TITLE: Ignore approvals from deactivated users
SIZE: S
SEVERITY: Low
DESC: Security (audit #14). A deactivated owner or write collaborator still counts toward required approvals. Neither `computePRApprovalStatus` (the merge check) nor `hydratePRApprovals` (what the UI shows) in `backend/internal/store/pulls.go` looks at `users.is_active` when it decides who is eligible. `eligibleReviewer` has the same gap. Require an active user in all three, as `requestableReviewer` does.

---

TITLE: Do not repeat mention emails after edits
SIZE: S
SEVERITY: Low
DESC: Gitly does not store who was already emailed about a mention. An edit only compares the old and new text (`mention.Added`), so removing a mention and adding it back in two edits emails that user again each time. See [issues-and-pulls.md](docs/backend/issues-and-pulls.md#email-notifications).

---

TITLE: Protect branches on case-insensitive filesystems
SIZE: S
SEVERITY: Low
DESC: A protected branch rule matches the exact, case-sensitive name. On a case-insensitive filesystem (for example some macOS dev setups), `MAIN` and `main` share one loose ref file, so a push to `MAIN` can move a protected `main`. Git rejects a normal push to `MAIN` while `main` is a loose ref, but accepts it when `main` exists only in `packed-refs`. Deployments on a case-sensitive filesystem, the Linux default, are not affected. See [git.md](docs/backend/git.md#protected-branches).

---

TITLE: Check web types against the backend
SIZE: M
SEVERITY: Low
DESC: `web/src/lib/types/` is written by hand, and nothing checks it against the backend's JSON, so the two can drift. Add a check or generate the types. Decide the OpenAPI item first, because it could replace this one. See [recipes.md](docs/frontend/recipes.md).

---

TITLE: Mark PRs merged by a plain push
SIZE: M
SEVERITY: Low
DESC: When someone merges a PR's head into its base branch outside Gitly and pushes, the PR stays open. `OnPush` only syncs PRs whose head is in the pushed repo. It could also mark an open PR as merged when its head commit becomes reachable from the base branch. Squash merges cannot be detected this way.

---

TITLE: Explore an OpenAPI spec with openapi-typescript
SIZE: M
SEVERITY: N/A
DESC: Find out whether to describe the REST API in an OpenAPI spec and generate the web types and a typed client from it with `openapi-typescript` (and maybe `openapi-fetch`). Unlike struct codegen, this also types the endpoints, params, and request bodies. Compare a hand-written spec, annotations (`swag`), and a spec-first router such as `huma`. Weigh the migration cost against keeping the hand-written types, and decide. The size covers the research and decision, not a migration.

---

TITLE: Passkeys (WebAuthn)
SIZE: L
SEVERITY: N/A
DESC: Let users sign in with a passkey, and register one as a second factor. Use `go-webauthn/webauthn` in the Go backend, so sessions stay in one place. It needs a new migration for credential rows (credential ID, public key, sign count, user ID), register and sign-in endpoints under `/api/v1/auth` and `/api/v1/user`, and UI in settings and on the login page. A passkey sign-in must skip the TOTP and email challenge, because it is already two factors. Git over HTTP keeps using PATs.

---

TITLE: OIDC single sign-on
SIZE: L
SEVERITY: N/A
DESC: Add an optional OpenID Connect login (Authentik, Keycloak, Google Workspace, and so on) with `coreos/go-oidc`. A successful OIDC login ends in a normal `gls_` session. The operator configures one provider with env vars (issuer URL, client ID, client secret). Decide how accounts are linked: only to existing users with a matching verified email, or also creating users on first login. Creating them would break the rule that only admins create accounts. OIDC users still need PATs or SSH keys for Git.

---

TITLE: Releases
SIZE: L
SEVERITY: N/A
DESC: Add GitHub-style releases to a repository. Every release points to a tag: the user picks an existing tag or creates a new one from a branch or commit. Users with write access can edit the release name and description (Markdown) and upload files as release assets. Each release page links to source archives of the tag as `.tar.gz` and `.zip`, which the existing archive endpoint already serves. Store assets on disk under the data directory (or the configured storage), and enforce a size limit. Releases and their downloads follow the repo's read rules, so a private repo returns 404. It needs a new migration for releases and assets, REST endpoints, and a releases list and release page in the web UI.

---

TITLE: Migrate repositories from GitHub
SIZE: XL
SEVERITY: N/A
DESC: Import a repository from GitHub. Offer checkboxes to also import its pull requests and issues, if possible.
