# Issues, pull requests, and attachments

## Issues

- States: `open` and `closed`. `UpdateIssue` sets `closed_by_id` and `closed_at` when closing and clears them when reopening.
- Numbers come from the per-repo counter shared with PRs.
- Labels belong to a repo. `validateRepoLabelsTx` rejects label IDs from other repos with 400 `one or more labels do not belong to this repository`. `SetIssueLabels` and `SetIssueAssignees` replace the whole set.
- Assignees: see [Assignees](#assignees) below. Issues and PRs follow the same rules.
- Comments: any reader can comment. Editing or deleting needs the comment author or a writer. The handler also checks that the comment belongs to the issue in the URL (404 if not).
- Creating items updates `repositories.updated_at`.

## Pull requests

- States: `open`, `closed`, `merged`. `merged` is terminal: `UpdatePullRequest` returns a conflict error if you try to change its state. The update repeats this check in its `WHERE` clause. If a merge lands at the same time, the merge wins and the close or reopen gets the conflict error. `MarkPullRequestMerged` only matches `state = 'open'`.
- A PR stores `base_branch`, `head_repo_id`, `head_branch`, and the SHAs seen at creation or last sync. Same-repo and cross-fork PRs use the same code. Cross-fork means `head_repo_id != repo_id`.
- **Creation** (`handleCreatePull`): validates both branch names, resolves the head repo (the viewer must be able to read it, with PAT scope rules), resolves `refs/heads/<base>` in the base repo and `refs/heads/<head>` in the head repo, creates the row, then runs `SyncPRHead` so `refs/pull/<n>/head` exists in the base repo, then computes `mergeable`.
- **Head sync.** The head commit is re-synced in three places: on push (`OnPush`), when an open PR's diff is computed and `refs/pull/<n>/head` is missing (`computePRDiff`), and just before merging.
- **Head access.** A cross-fork PR syncs its head only while its author is active and can read both the head repo and the base repo (`TransportAdapter.prHeadAccessible`). The read check at creation is not enough, because the author can later be removed as a collaborator of either repo, or the head repo can become private. Without the base check, an author removed from a private base repo could keep pushing to their own fork and have the commits copied into the base repo, emailed to watchers, and merged. When the author loses access, `OnPush` skips the PR, and `computePRDiff` never fetches from the head repo. The PR shows its last synced `refs/pull/<n>/head` (or the stored `head_sha`) and reports `mergeable: false`. Merging it returns 409 `the pull request author can no longer read the head repository or the base repository`, before any sync. Same-repo PRs are not affected.
- **Diff and mergeability** (`computePRDiff`): for open PRs, base is `refs/heads/<base_branch>` (falling back to the stored `base_sha`) and head is `refs/pull/<n>/head` (falling back to `head_sha`). For merged and closed PRs it compares the stored `base_sha` with the stored `head_sha`. `mergeable` is reported only for open PRs (it is false otherwise). `mergeable` is not stored in the database.
- **Reviews.** A review has a state (`approved`, `changes_requested`, `commented`), an optional body, the PR head SHA at the time, and optional inline comments that are created in the same transaction. `pull.reviews_summary` counts, per reviewer, only the latest `approved` or `changes_requested` review, and only approvals of the current head commit (see [Required approvals](#required-approvals)). Reviews gate merging only when the repo turns on required approvals (see [Required approvals](#required-approvals)). By default they do not, and anyone who can read the repo may approve.
- **Required approvals.** See the section below.
- **Inline comments.** Anchored to `path`, `side` (`left` or `right`), `line`, and an optional `start_line` (1 to `line`) for ranges. Each stores the `commit_sha` it was made on. `reply_to_id` must refer to a comment in the same PR. A comment can be standalone (no `review_id`) or part of a review. `resolved` is a flag any permitted user can toggle.
- **Merge flow** (`handleMergePull`):
  1. Requires write access. Only `open` PRs. 409 otherwise. Then, before any Git work, the merge checks the base branch's protected branch rules for the merger: `restrict_updates` refuses every merge, and `require_linear_history` refuses the `merge` strategy (403) ([git.md](git.md#merging)). `GET` of a pull request returns `base_branch_rules` for writers, so the UI can warn first.
  2. For a cross-fork PR whose author can no longer read the head repo or the base repo, returns 409 (see **Head access** above).
  3. Best-effort `SyncPRHead`, then updates `base_sha` and `head_sha`. The merge pins the head commit here: the synced SHA, or `refs/pull/<n>/head` if the sync failed, or the stored `head_sha` as a last resort.
  4. If the repo requires approvals, the approval gate runs for the pinned head commit before `PrepareMerge` to fail fast. Only approvals of that commit count (see [Required approvals](#required-approvals)).
  5. Decides whether the head branch may be deleted. If `delete_branch` is true, it is allowed when the PR is same-repo, or when the merger has write access to the head repo (`Store.CanWriteRepo`). It is also skipped when the head branch is protected against deletion for the merger in the head repo, or when the rules cannot be loaded (`headBranchDeletable`). The merge still succeeds.
  6. `Engine.PrepareMerge` builds the merge commit from the pinned head SHA without moving any branch. It never falls back to fetching the head branch tip, so a push that lands after step 3 is not merged. Default title: `Merge pull request #<n>: <title>`.
  7. `MarkPullRequestMergedThen` runs one database transaction. Inside the transaction, it checks required approvals again for the pinned head commit, including owner bypass and `record_approval_bypass`, right before `UpdateBranch`. A review, reviewer edit, collaborator change, or approval setting change that lands during `PrepareMerge` stops the merge without moving the base branch. Otherwise it marks the PR merged (merge SHA, strategy, merger, and time) and moves the base branch with `UpdateBranch` right before the commit. If the Git move or the commit fails, the PR stays open and the base branch is back where it was ([git.md](git.md#merge-strategies-preparemerge-updatebranch-deleteheadbranch)).
  8. `DeleteHeadBranch` if step 5 allowed it, then `TouchRepoUpdatedAt`, the merge email, and `OnPush`, so other PRs that use the base repo as head repo are re-synced.
- Deleting a head repo does not delete PRs in other repos. They are repointed to their base repo ([database.md](database.md#schema-overview)).

## Assignees

- **Who may set them.** Only users with write access (the repo owner and write collaborators). `PUT .../issues/{number}/assignees` and `PUT .../pulls/{number}/assignees` use `resolveRepo` with `requireWrite`, so a reader gets 403 `repository write permission required`, even the item's author, and a viewer who cannot read a private repo gets 404. Readers may still open issues and PRs, but sending a non-empty `assignee_ids` on create gives 403 `only users with write access can set assignees`, and nothing is created.
- **Who may be assigned.** Active users who are the repo owner, a collaborator (any permission), or, on a public repo only, a participant: the item's author or someone who commented on it (for PRs, a comment, review, or inline comment counts). On a private repo only the owner and collaborators can read it, so only they qualify. At creation the only participant is the author. Anyone else gives 400 `user cannot be assigned: assignees must be active users who are the repository owner, a collaborator, the author, or a commenter`.
- **Limit.** At most 10 assignees (`store.MaxAssignees`). More gives 400 `at most 10 assignees are allowed`.
- **Existing assignees.** Only newly added users are checked. A user who lost eligibility (deactivated, or removed as a collaborator) can stay on the list and can always be removed.
- **Where.** The store checks this in SQL in every write path: `CreateIssue`, `SetIssueAssignees`, `CreatePullRequest`, and `SetPRAssignees` (`eligibleIssueAssignee`, `eligiblePRAssignee`, `checkNewAssignees`). The handlers check write access.

## Required approvals

Four owner-only repo settings control this: `require_approvals` (default off), `required_approval_pct` (1 to 100, default 100, 400 otherwise), `allow_author_review` (default off), and `record_approval_bypass` (default off). They are set with `PATCH /repos/{owner}/{repo}`.

- **Eligible reviewer.** The repo owner, or a collaborator with `write` permission. The PR author counts only when `allow_author_review` is on, even if the author is the owner. Eligibility is checked when the PR is read, not stored. A collaborator who is removed or downgraded to read stops counting, and no cleanup is needed.
- **Requested reviewers.** Stored in `pr_reviewers`. `PUT .../pulls/{number}/reviewers` with `{user_ids}` replaces the set. Only users with write access may call it. Others get 403 `repository write permission required`, including a PR author without write access, and a viewer who cannot read a private repo gets 404. Because only writers can change the list, a reviewer whose verdict counts can only be removed by a writer. A newly requested user must be requestable (`requestableReviewer`): an active repo owner or write collaborator who is not the PR author. The author is never requestable, even when `allow_author_review` is on. They can still review, and their verdict then counts and auto-adds them. Anyone else gives 400 `user cannot be requested as a reviewer: reviewers must be active users who are the repository owner or a write collaborator, and not the pull request author`. It returns 409 if the PR is not open. Reviewers already on the PR are not checked again. A reviewer who lost eligibility can stay on the list, and can always be removed.
- **Auto-add.** When an eligible user submits an `approved` or `changes_requested` review, they are added as a reviewer with `auto_added = true`. This raises N (below).
- **Who may review.** When `require_approvals` is on, a user who is not an eligible reviewer gets 403 for `approved` and `changes_requested` reviews. `commented` reviews are always allowed. When it is off, anyone who can read may approve.
- **Math.** N is the number of eligible requested reviewers. `needed = ceil(N * pct / 100)`. For example, 75% of 4 is 3, 50% of 2 is 1, and 50% of 3 is 2. A reviewer's state is their latest `approved` or `changes_requested` review. A `commented` review never overrides it. With no such review the state is `pending`.
- **Stale approvals.** An approval counts only for the commit it was given on. Each review stores the PR's `head_sha` at review time in `pr_reviews.commit_sha`. When the reviewer's latest verdict is an approval whose `commit_sha` is not the PR's current `head_sha` (or is empty), their state is `pending`. It never falls back to an earlier verdict. The reviewer must approve again after a push. A `changes_requested` verdict keeps blocking after new pushes until that reviewer reviews again. The rule lives in `currentVerdict` in `store/pulls.go`, and it applies to `reviewers`, `approval_status`, and `reviews_summary`.
- **Merge gate.** When `require_approvals` is on, `handleMergePull` runs this gate after syncing and pinning the head commit, before building the merge commit. `MarkPullRequestMergedThen` runs the same gate again for the pinned head commit inside the merge transaction, right before moving the base branch. Either check returns 409 if:
  - N is 0 (`no reviewers requested`),
  - any eligible reviewer's latest verdict is `changes_requested` (`changes requested`), or
  - approvals are below `needed` (`X of Y required approvals`).
- **Owner bypass.** The merge body may include `bypass_approvals: true`. If approvals are already met, the flag is ignored for every user and nothing is recorded. If approvals are unmet, only the repo owner may use it. Anyone else gets 403, and site admins get no special rights. An owner bypass lets the merge go ahead and is logged. When `record_approval_bypass` is on, the PR stores `approvals_bypassed_by_id` and the JSON shows `approvals_bypassed_by`. Bypass eligibility, `record_approval_bypass`, and bypass logging follow the final in-transaction check. If approvals become satisfied during `PrepareMerge`, no bypass is recorded or logged. If a non-owner's merge starts satisfied with `bypass_approvals: true` and loses approvals during `PrepareMerge`, it fails with 403.
- **JSON.** The PR gains `reviewers` (`{user, state, auto_added, eligible}`, with `state` of `pending`, `approved`, or `changes_requested`), `approval_status` (`{required, required_pct, reviewers_count, approvals, needed, changes_requested, satisfied, reason}`), and `approvals_bypassed_by` (a user or null).
- **Migration.** `003_pr_approvals.sql` adds the columns and `pr_reviewers`. It also backfills `pr_reviewers` from existing `approved` and `changes_requested` reviews by eligible users who are not the PR author, so past verdicts count when approvals are turned on later.

## Attachments (`api/attachments.go`)

**Upload** (`POST /repos/{owner}/{repo}/attachments`), checked in this order:

1. `resolveRepo` (read access) and a signed-in user. Rate limit 60 per minute per IP.
2. Body capped at 12 MiB, multipart form field `file`. Empty files are rejected. Over 10 MiB gives 413.
3. The file name is sanitized: base name only, backslashes treated as separators, control characters and `"` removed, `"attachment"` if empty, at most 200 bytes.
4. Blocked extensions (400): `.svg .svgz .html .htm .xhtml .xml .js .mjs .cjs .swf`.
5. The type comes from the bytes with `http.DetectContentType`, not from the client. Allowed: `image/png`, `image/jpeg`, `image/gif`, `image/webp`, `application/pdf`, `text/plain`.
6. If the extension is `.png .jpg .jpeg .gif .webp .pdf`, the detected type must match it (400 `file content does not match extension`).
7. Plain text is accepted only with extensions `""`, `.txt .log .md .csv .json .yaml .yml .patch .diff`, and only if the first 4 KiB do not look like active markup (`<svg`, `<script`, `<html`, `<iframe`, `onerror=`, `javascript:`, and similar, see `looksLikeActiveMarkup`).
8. Quota: if `GITLY_ATTACHMENT_QUOTA` is above 0 and the uploader's stored attachments plus this file would exceed it, 413 `attachment quota exceeded: …`. The quota counts all of the user's attachments in all repos.
9. The object is put in storage under a new UUID key, then the row is inserted. The quota is checked again in the same SQL statement as the insert, so parallel uploads cannot go over it. If the insert is refused or fails, the object is deleted. Storage is local disk (`attachments/<uuid>`, 0600) or S3, see [architecture.md](architecture.md#data-directory-layout).

Attachments belong to a repo, not to an issue or PR. Deleting a repo also deletes its attachment objects from storage, best effort (failures are logged). The editor in the UI stores the returned `url` in Markdown.

**Download** (`GET /attachments/{id}`):

- IDs containing `/`, `\`, or `..` get 404 before any lookup.
- Access follows the repo: `CanReadRepo` for the attachment's repo, plus the PAT scope check for private repos. Failures return 404.
- The stored `storage_path` must pass `storage.ValidateKey`, otherwise 404. A missing object is also 404.
- Downloads always stream through the backend. There are no presigned or redirect URLs, so the private repo 404 rule holds with S3 too.
- Headers: `Content-Type` is the stored type, `X-Content-Type-Options: nosniff`, `Content-Security-Policy: sandbox`, `Cache-Control: private, max-age=3600`, and `Content-Length`.
- `Content-Disposition` is `inline` only for png, jpeg, gif, and webp. PDFs and text files are served as `attachment`. The file name in the header is sanitized again.

## Email notifications

`api/notify.go` emails people about issue and pull request events, and about being added as a collaborator, GitHub style. It does nothing when email is off (`GITLY_MAIL_PROVIDER` empty; see the [root README](../../README.md) for the `GITLY_MAIL_PROVIDER`, `GITLY_CF_*`, and `GITLY_RESEND_API_KEY` settings).

| Event | Sent from |
| --- | --- |
| Issue opened | `handleCreateIssue` |
| Issue commented | `handleCreateIssueComment` |
| Issue closed or reopened | `handleUpdateIssue`, only when `state` changes. Title and body edits send nothing, except mention emails (see below). |
| PR opened | `handleCreatePull` |
| PR commented | `handleCreatePRComment`, `handleCreatePRInlineComment` |
| PR reviewed | `handleCreatePRReview`. One email per review, however many inline comments it has. |
| Review requested | The reviewers `PUT` handler. Sent only to newly added reviewers: not to the requester, not to auto-added reviewers, and not when the same list is saved again. |
| Assigned | The issue and PR assignees `PUT` handlers. Sent only to newly added assignees: not to the actor, not to inactive users, and not when the same set is saved again. Assignees set while creating an issue or PR get the "opened" email instead. |
| Added as collaborator | `handleAddCollaborator`. Sent only to the added user, and only when they are new: not on a permission change, and not to the actor. Nobody else is emailed. |
| PR merged | `handleMergePull` |
| PR closed | `handleUpdatePull`, only when an open PR is closed. Title and body edits send nothing, except mention emails (see below). |
| PR updated | `TransportAdapter.OnPush`, only when a push moves the PR's head commit |

**Recipients** (`ListIssueRecipients`, `ListPRRecipients`) are everyone who watches the repo plus everyone taking part in the thread: the author, the assignees, and everyone who commented. On pull requests, reviewers and inline commenters count too. Requested reviewers are participants, so they get every PR email (commented, reviewed, merged, closed, updated) even if they do not watch the repo. A removed reviewer stops getting them unless they take part in another way. From that list Gitly drops:

- the user who caused the event,
- inactive users,
- users who can no longer read the repo. On a private repo, only the owner and collaborators get email, so a removed collaborator gets nothing even if they watched or commented before,
- `@gitly.local` placeholder addresses.

**@mentions** (`internal/mention`, `ListMentionRecipients`). A user mentioned as `@username` gets an email for that event, worded "alice mentioned you in issue #3", with a "you were mentioned" footer. A mention does not make them a participant, so they get later emails only if they watch the repo or take part in the thread.

- Mentions count in issue and PR bodies, comments, review bodies, and inline comments. Mentions in a review's inline comments count as mentions in the review, which still sends one email.
- A user who is a recipient anyway and is also mentioned gets one email, the mention version.
- Edits of an issue or PR body, a comment, or an inline comment email only users the edit newly mentions (`mention.Added`), with the `issue_mentioned` or `pr_mentioned` event. Nobody else gets email for an edit. Saving the same mentions again sends nothing.
- Mentioned users pass the same filters as other recipients: never the actor, never inactive users, never placeholder addresses, and never someone who cannot read the repo. On a private repo, mentioning a stranger or a removed collaborator sends nothing, so the repo stays hidden. On a public repo, anyone can mention any active user.
- Parsing rules: the `@` must start the text or follow a character that is not a letter, digit, `_`, `.`, `-`, `/`, `@`, or non-ASCII. So `a@b.com` and `owner/@bob` are not mentions. A name that runs into `/`, `@`, or a non-ASCII character is skipped, so `@bob/repo` is not a mention. A trailing `.` is dropped (`thanks @bob.`). Names follow the username slug rules and are matched in lowercase. Fenced code blocks (``` and ~~~, an unclosed fence runs to the end) and inline code spans are ignored. At most 50 names per event (`mention.MaxMentions`) are looked up. The web UI links mentions with the same rules, but only for the existing, active users that the issue and PR APIs list in `mentioned_users` ([api.md](api.md), [frontend markdown](../frontend/markdown.md)).

**Watching.** `PUT` and `DELETE /repos/{owner}/{repo}/watch` turn watching on and off. The repo's creator watches it from the start. Collaborators do not start watching when added. `Repo.viewer_watching` tells the UI whether the viewer watches.

**Delivery.** Each recipient gets their own email, so addresses are never shared. Recipients are looked up during the request; sending happens on the mailer's background queue (`mail.Mailer.Enqueue`), so requests never wait for the email provider. The subject is `[owner/repo] Title (#N)`, and `In-Reply-To`/`References` headers group a thread's emails in mail clients. Bodies longer than 4000 characters are cut off.

**Email package** (`internal/mail`). `GITLY_MAIL_PROVIDER` picks the sender: `CloudflareSender` or `ResendSender`. When it is empty, there is no sender and email is off. `CloudflareSender` posts to `POST /accounts/{account_id}/email/sending/send` with a Bearer API token. `ResendSender` posts to `POST https://api.resend.com/emails` with a Bearer API key and a plain address as the recipient. Both use plain `net/http`. With either, a 429 or 5xx reply, or a network error, is retried once after 2 seconds. Each message carries an idempotency key, reused on the retry. Resend sends it as the `Idempotency-Key` header so a retry cannot send a duplicate. Cloudflare ignores it. Before sending, `Mailer` rejects a recipient that is not one plain email address, and strips line breaks and control characters from the subject, the recipient name, and extra headers. HTML bodies come from templ components, which escape user text. The queue holds 256 messages; when it is full, new email is dropped and logged.

## Dashboard

`GET /user/dashboard` returns:

- `repos`: repos you own or collaborate on, newest `updated_at` first.
- `starred`: repos you starred and can see.
- `recent_issues`: up to 15 open issues, newest `updated_at` first, in repos you own or collaborate on. These are not filtered to issues you wrote or are assigned to. Each has `repo_owner` and `repo_name`.
- `recent_prs`: same rule for open PRs.
