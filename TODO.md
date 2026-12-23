# TODO

Work that is planned but not built yet.

## Two-factor sign-in by email

The email is ready; the sign-in flow is not.

- Done: `mail.TwoFactorEmail` renders the code email, and `api.Server.SendTwoFactorCode` sends it. Nothing calls them yet.
- To do:
  - Let users turn two-factor sign-in on and off in Settings.
  - After a correct password, create a short-lived random code. Store only its hash, with an expiry and an attempt counter. Email it with `SendTwoFactorCode`.
  - Add a page and an endpoint that check the code and only then create the session. Rate limit them, and limit wrong attempts per code.
  - Decide how two-factor sign-in affects Git over HTTP with a password. Personal access tokens and SSH keys are not affected.
  - Add tests, including hostile ones: reusing a code, an expired code, guessing too many times, and a code from another account.

## Required approvals: remaining gaps

Required approvals work, but these edges are known and not handled yet. See [docs/backend/issues-and-pulls.md](docs/backend/issues-and-pulls.md#required-approvals).

- **Race when removing a reviewer.** Only users with write access may remove a reviewer who has already approved or requested changes. `handleSetPRReviewers` checks this against reviewer states it read before calling `SetPRReviewers`. If a review lands between the read and the save, an author without write access can remove that reviewer. Fix: move the check into the `SetPRReviewers` transaction, and pass in whether the caller can write.
- **Approvals are not checked again after the Git merge.** `handleMergePull` checks approvals before the Git work, and `MarkPullRequestMerged` does not check them again. A "changes requested" review that arrives during the merge does not stop it. The window is small. A full fix would need a lock around the merge.
- **No test for the migration backfill.** `003_pr_approvals.sql` adds reviewers from existing approved and changes-requested reviews by eligible users who are not the author. Add a test that seeds reviews from before the migration, applies it, and checks the `pr_reviewers` rows.

## Email templates with templ

Email wording and markup live in Go string literals in `backend/internal/mail/templates.go`, so changing the copy means editing Go code. Move them to [templ](https://templ.guide/) components so they are easy to update.

- Move the shared `htmlLayout` and `textLayout` into a layout component, for example `templates/layout.templ`. Keep a plain-text version for the text part of each email.
- Give `InviteEmail`, `ResetEmail`, and `TwoFactorEmail` one component each: `invite.templ`, `reset.templ`, and `two_factor.templ`.
- Move the wording for each event in `ThreadEmail` (event lines, footers, and button labels) into `thread.templ`, with one case per `EventKind`.
- Templ is a new dependency (`github.com/a-h/templ`) and needs a `templ generate` build step. Get approval before adding it, and add the step to the `Makefile` and `Dockerfile.backend`.
- Keep the existing tests in `mail_test.go` passing. Add a test that user input such as issue titles and comment bodies stays escaped in the HTML.
