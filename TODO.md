# TODO

Work that is planned but not built yet.

## Required approvals: remaining gaps

Required approvals work, but these edges are known and not handled yet. See [docs/backend/issues-and-pulls.md](docs/backend/issues-and-pulls.md#required-approvals).

- **Race when removing a reviewer.** Only users with write access may remove a reviewer who has already approved or requested changes. `handleSetPRReviewers` checks this against reviewer states it read before calling `SetPRReviewers`. If a review lands between the read and the save, an author without write access can remove that reviewer. Fix: move the check into the `SetPRReviewers` transaction, and pass in whether the caller can write.
- **Approvals are not checked again after the Git merge.** `handleMergePull` checks approvals before the Git work, and `MarkPullRequestMerged` does not check them again. A "changes requested" review that arrives during the merge does not stop it. The window is small. A full fix would need a lock around the merge.
- **No test for the migration backfill.** `003_pr_approvals.sql` adds reviewers from existing approved and changes-requested reviews by eligible users who are not the author. Add a test that seeds reviews from before the migration, applies it, and checks the `pr_reviewers` rows.

## Backlog

- **Mark PRs merged by a plain push.** When someone merges a PR's head into its base branch outside Gitly and pushes, the PR stays open. `OnPush` could mark an open PR as merged when its head commit becomes reachable from the base branch. Squash merges cannot be detected this way.
- **Migrate repositories from GitHub.** Import a repository from GitHub, including pull requests and issues if possible (optional, checkboxes to import them).
