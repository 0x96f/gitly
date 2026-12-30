# Issues and pull requests UI

Routes: `routes/$owner/$repo/issues/*` and `routes/$owner/$repo/pulls/*` ([routing.md](routing.md)). Shared pieces: `web/src/components/issues-prs`. Backend behavior: [../backend/issues-and-pulls.md](../backend/issues-and-pulls.md).

## List filtering

The lists keep their state in the URL: `?q=...&page=N`. The default query is `is:open`, used when `q` is missing. Changing the query resets `page`.

`QueryFilterBar` shows a text field. On submit it calls `onQueryChange(draft.trim())`, and the route navigates with the new `q`. The status tabs (open and closed, plus merged for PRs) call `setStatusInQuery`. That removes any `is:open`, `is:closed` and `is:merged` token and puts the new `is:<status>` first. The label menu uses `toggleLabelInQuery`, which adds or removes `label:name` and quotes names that contain spaces. `tokenizeQuery` splits on whitespace but keeps quoted values together.

The frontend does not interpret the query. It sends `q` to the backend, which does the filtering. The helpers only edit the string.

## Pagination

`PaginationBar` hides itself when there is a single page. Page size defaults to 25. The route passes `page` to the loader, and `page` is omitted from the URL when it is 1. Lists return `counts` (open and closed, plus merged for PRs) and `total`.

## Detail pages

`issues/$number.tsx` and `pulls/$number.tsx` copy the loader data into local state, and `useEffect` re-syncs it when the loader data changes. Mutations update that state from the response.

- Permission to edit: signed in, and (`repo.viewer_can_write` or the item's author). Signed-out visitors see a sign-in link with `return_url`.
- Comments: `CommentCard` renders Markdown and, when allowed, switches to a `MarkdownEditor` for edit. Save calls `api.issues.updateComment` or `api.pulls.updateComment`. Delete calls the matching delete method.
- Close and reopen call `update` with a `state`. Merged PRs cannot be toggled.

## Metadata sidebar

`MetadataSidebar` shows labels and assignees. Edits call `onChangeLabels(ids)` and `onChangeAssignees(ids, users)`, which the page wires to `setLabels` and `setAssignees` on the API. The label controls show when `canEdit` is set and the callback is passed. The assignee and reviewer controls also need `viewerCanWrite`, and the pages pass their callbacks only when `repo.viewer_can_write` is true, because only writers may set them. The assignee picker lists only users the server accepts: the repo owner, collaborators, and the `participants` prop, skipping inactive users. Detail pages pass the author and commenters (and reviewers on PRs) as participants on public repos and none on private repos. The new issue and new PR pages pass the current user. Current assignees stay listed so they can be removed. The picker filters this list locally and does not search all users. It refuses an 11th assignee, matching the server cap of 10. Labels are managed in repo settings ([routing.md](routing.md)).

It also has a Reviewers section. Each reviewer shows a state badge (pending, approved, or changes requested). The backend reports an approval of an older head commit as pending, so a push resets approvals until the reviewer approves again. Auto-added reviewers get a hint. Reviewers who are no longer eligible are struck through. The reviewer picker offers the owner and active write collaborators, never the PR author, and also lists the current reviewers, so an ineligible reviewer can still be removed. Once removed, they drop out of the list. Only users with write access (`viewer_can_write`, passed as `viewerCanWrite`) see the reviewer controls.

## Pull requests

- Tabs: `?tab=conversation|commits|files`. `conversation` is the default and is dropped from the URL.
- The conversation is a timeline of comments and reviews, sorted by time.
- Reviews: `PRReviewPopover` offers Comment, Approve and Request changes (`commented`, `approved`, `changes_requested`). A comment-only review needs text. The Approve and Request changes buttons are disabled when the viewer cannot approve: they are not an eligible reviewer, or they are the PR author and the repo does not allow author review. The page calls `api.pulls.createReview`. After it succeeds, the page re-fetches the PR and updates `reviewers`, `approval_status` and `reviews_summary`, so the merge box matches the new review without a reload.
- Inline comments: the Files tab renders `DiffViewer` with `canComment` for signed-in users. Clicking the gutter button or a line number opens a composer. The viewer calls `onCreateInlineComment({ path, side, line, body, reply_to_id })`, `onToggleResolve` and `onDeleteInlineComment`. The page maps these to `api.pulls.createInlineComment`, `updateInlineComment` (with `resolved`) and `deleteInlineComment`. `side` is `left` (old file) or `right` (new file). Comments are grouped by `path`, then by line. Replies are comments with `reply_to_id`. Rendering is covered in [code-and-diffs.md](code-and-diffs.md).
- New PR (`pulls/new.tsx`): picks base and head branches, and can pick a fork as the head (`head_repo`). It calls `api.pulls.create`. It keeps a `compare` result (`CompareResponse`) in state.

## Merge box (`PRMergeBox`)

The page computes `mergeable = diff?.mergeable ?? pull.mergeable` and takes `conflict_files` from the diff response (`api.pulls.diff`). The box shows:

- merged: who merged, into which branch, the strategy and a commit link.
- closed: a closed notice.
- open: the approval progress when the repo requires approvals. Merge is disabled while approvals are unmet.
- open and mergeable: a "no conflicts" message.
- open and not mergeable: "Merge conflicts detected" with the conflicting file names. When the diff loaded and `conflict_files` is empty, the title is "Can't be merged here" instead, because the branches may share no history or the change may be too large ([backend git.md](../backend/git.md#merge-size-limit)). Users without `canWrite` are not told to merge locally. The merge button is disabled in both cases. The new PR page makes the same choice for its badge.
- open, not mergeable, and `merge_blocked_reason` is `author_access_lost`: "Can't be merged here". The text says the author can no longer read the head repository or the base repository, so Gitly will not merge it. It gives no advice to merge locally and lists no conflicting files. The backend sends this reason only to writers.

The merge form shows only when `canWrite` (`repo.viewer_can_write`) is true. Strategies are `merge`, `squash` and `rebase`. The default commit title is `<title> (#<number>)`, and an optional message can be added. "Delete branch" is offered only when the head branch is in the same repo. The call is `api.pulls.merge`. On success the updated PR goes to `onMerged`. Errors show inline.

The page passes `pull.base_branch_rules` to the box as `baseBranchRules` (the backend sends it only to signed-in writers, and leaves out rules the viewer bypasses). With `require_linear_history`, the `merge` strategy is disabled, the box falls back to `squash`, and a note says to use squash or rebase. With `restrict_updates`, the merge buttons are disabled and a note says only users with bypass permission can update the branch. The backend enforces both with 403 ([backend git.md](../backend/git.md#merging)).

When approvals are unmet, the repo owner sees a "Merge without required approvals" button. It asks for confirmation, then sends `bypass_approvals: true`. Merged PRs show who bypassed approvals when `approvals_bypassed_by` is set.
