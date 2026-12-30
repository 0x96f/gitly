package api

import (
	"context"
	"log"
	"strings"
	"time"

	"gitly/internal/auth"
	"gitly/internal/mail"
	"gitly/internal/mention"
	"gitly/internal/store"
)

// notifier emails watchers, participants, and @mentioned users about issue
// and pull request events. Recipients are looked up right away; delivery happens on the
// mailer's background queue, so callers never wait on Cloudflare.
type notifier struct {
	store   *store.Store
	mailer  *mail.Mailer
	baseURL string
	brand   mail.Brand
}

// deliverable reports whether Gitly should email addr. The bootstrap admin gets
// a placeholder @gitly.local address when GITLY_ADMIN_EMAIL is unset.
func deliverable(addr string) bool {
	return addr != "" && !strings.HasSuffix(strings.ToLower(addr), "@gitly.local")
}

// DeliverableEmail reports whether Gitly can send codes and links to addr. The
// CLI uses it to check an admin's address.
func DeliverableEmail(addr string) bool { return deliverable(strings.TrimSpace(addr)) }

func (n *notifier) enabled() bool { return n != nil && n.mailer.Enabled() }

// issueEvent emails everyone who should hear about an event on issue.
func (n *notifier) issueEvent(ctx context.Context, repo *store.Repo, issue *store.Issue, actor *store.User, kind mail.EventKind, body string) {
	if !n.enabled() {
		return
	}
	recipients, err := n.store.ListIssueRecipients(ctx, repo.ID, issue.ID, actor.ID)
	if err != nil {
		log.Printf("notify: list recipients for %s/%s#%d: %v", repo.Owner.Username, repo.Name, issue.Number, err)
		return
	}
	n.sendWithMentions(recipients, n.mentioned(ctx, repo, actor, mention.Parse(body)), issueThreadEvent(n.baseURL, repo, issue, actor, kind, body))
}

// issueMentionsAdded emails users that an edit of an issue body or comment
// newly mentions. Nobody else is emailed: edits send no other email.
func (n *notifier) issueMentionsAdded(ctx context.Context, repo *store.Repo, issue *store.Issue, actor *store.User, oldBody, newBody string) {
	if !n.enabled() {
		return
	}
	ev := issueThreadEvent(n.baseURL, repo, issue, actor, mail.IssueMentioned, newBody)
	ev.Mentioned = true
	n.send(n.mentioned(ctx, repo, actor, mention.Added(oldBody, newBody)), ev)
}

func issueThreadEvent(baseURL string, repo *store.Repo, issue *store.Issue, actor *store.User, kind mail.EventKind, body string) mail.ThreadEvent {
	return mail.ThreadEvent{
		Kind:      kind,
		BaseURL:   baseURL,
		RepoOwner: repo.Owner.Username,
		RepoName:  repo.Name,
		Number:    issue.Number,
		Title:     issue.Title,
		Actor:     actor.Username,
		Body:      body,
	}
}

// prEvent emails everyone who should hear about an event on pr. Users
// mentioned in body, or in extraMentionTexts (such as a review's inline
// comments), get the mention version of the email.
func (n *notifier) prEvent(ctx context.Context, repo *store.Repo, pr *store.PullRequest, actor *store.User, kind mail.EventKind, body, reviewState string, extraMentionTexts ...string) {
	if !n.enabled() {
		return
	}
	recipients, err := n.store.ListPRRecipients(ctx, repo.ID, pr.ID, actor.ID)
	if err != nil {
		log.Printf("notify: list recipients for %s/%s#%d: %v", repo.Owner.Username, repo.Name, pr.Number, err)
		return
	}
	ev := prThreadEvent(n.baseURL, repo, pr, actor, kind, body)
	ev.ReviewState = reviewState
	mentioned := n.mentioned(ctx, repo, actor, mention.Parse(append([]string{body}, extraMentionTexts...)...))
	n.sendWithMentions(recipients, mentioned, ev)
}

// prMentionsAdded emails users that an edit of a pull request body or comment
// newly mentions. Nobody else is emailed: edits send no other email.
func (n *notifier) prMentionsAdded(ctx context.Context, repo *store.Repo, pr *store.PullRequest, actor *store.User, oldBody, newBody string) {
	if !n.enabled() {
		return
	}
	ev := prThreadEvent(n.baseURL, repo, pr, actor, mail.PRMentioned, newBody)
	ev.Mentioned = true
	n.send(n.mentioned(ctx, repo, actor, mention.Added(oldBody, newBody)), ev)
}

func prThreadEvent(baseURL string, repo *store.Repo, pr *store.PullRequest, actor *store.User, kind mail.EventKind, body string) mail.ThreadEvent {
	return mail.ThreadEvent{
		Kind:       kind,
		BaseURL:    baseURL,
		RepoOwner:  repo.Owner.Username,
		RepoName:   repo.Name,
		Number:     pr.Number,
		Title:      pr.Title,
		Actor:      actor.Username,
		Body:       body,
		BaseBranch: pr.BaseBranch,
		HeadBranch: pr.HeadBranch,
		HeadSHA:    pr.HeadSHA,
	}
}

// mentioned looks up the users named in names who may be emailed about a
// mention on repo: active users, other than actor, who can read the repo.
// Someone who cannot see a private repo is never told it exists.
func (n *notifier) mentioned(ctx context.Context, repo *store.Repo, actor *store.User, names []string) []store.User {
	if len(names) == 0 {
		return nil
	}
	users, err := n.store.ListMentionRecipients(ctx, repo.ID, actor.ID, names)
	if err != nil {
		log.Printf("notify: list mentioned users for %s/%s: %v", repo.Owner.Username, repo.Name, err)
		return nil
	}
	return users
}

// sendWithMentions sends ev to recipients and mentioned users. Each user gets
// one email: a mentioned user gets the mention version even if they would
// also get the normal one.
func (n *notifier) sendWithMentions(recipients, mentioned []store.User, ev mail.ThreadEvent) {
	isMentioned := make(map[int64]bool, len(mentioned))
	for _, u := range mentioned {
		isMentioned[u.ID] = true
	}
	others := make([]store.User, 0, len(recipients))
	for _, u := range recipients {
		if !isMentioned[u.ID] {
			others = append(others, u)
		}
	}
	n.send(others, ev)
	mentionEv := ev
	mentionEv.Mentioned = true
	n.send(mentioned, mentionEv)
}

// prPushed emails about new commits on pr's head branch. It runs after a push,
// outside any request, so it looks up the repo and the pusher itself.
func (n *notifier) prPushed(ctx context.Context, pr store.PullRequest, pusherID int64) {
	if !n.enabled() || pusherID <= 0 {
		return
	}
	repo, err := n.store.GetRepoByID(ctx, pr.RepoID, nil)
	if err != nil {
		return
	}
	pusher, err := n.store.GetUserByID(ctx, pusherID, false)
	if err != nil {
		return
	}
	n.prEvent(ctx, repo, &pr, pusher, mail.PRPushed, "", "")
}

// reviewRequested emails each newly requested reviewer. It skips the
// requester, inactive users, and placeholder addresses. Requested reviewers
// are owners or write collaborators, so they can read the repo.
func (n *notifier) reviewRequested(repo *store.Repo, pr *store.PullRequest, requester *store.User, added []store.User) {
	if !n.enabled() {
		return
	}
	recipients := make([]store.User, 0, len(added))
	for _, u := range added {
		if u.ID == requester.ID || !u.IsActive {
			continue
		}
		recipients = append(recipients, u)
	}
	n.send(recipients, mail.ThreadEvent{
		Kind:       mail.PRReviewRequested,
		BaseURL:    n.baseURL,
		RepoOwner:  repo.Owner.Username,
		RepoName:   repo.Name,
		Number:     pr.Number,
		Title:      pr.Title,
		Actor:      requester.Username,
		BaseBranch: pr.BaseBranch,
		HeadBranch: pr.HeadBranch,
		HeadSHA:    pr.HeadSHA,
	})
}

// issueAssigned emails each newly assigned user. It skips the actor
// (self-assign) and inactive users. The store already checked that each added
// assignee can read the repo.
func (n *notifier) issueAssigned(repo *store.Repo, issue *store.Issue, actor *store.User, added []store.User) {
	if !n.enabled() {
		return
	}
	n.send(assignable(added, actor), issueThreadEvent(n.baseURL, repo, issue, actor, mail.IssueAssigned, ""))
}

// prAssigned is issueAssigned for a pull request.
func (n *notifier) prAssigned(repo *store.Repo, pr *store.PullRequest, actor *store.User, added []store.User) {
	if !n.enabled() {
		return
	}
	n.send(assignable(added, actor), prThreadEvent(n.baseURL, repo, pr, actor, mail.PRAssigned, ""))
}

// assignable drops the actor and inactive users from added.
func assignable(added []store.User, actor *store.User) []store.User {
	out := make([]store.User, 0, len(added))
	for _, u := range added {
		if u.ID == actor.ID || !u.IsActive {
			continue
		}
		out = append(out, u)
	}
	return out
}

// collaboratorAdded emails target that actor added them as a collaborator on
// repo. It skips self-adds, inactive users, and placeholder addresses.
// target must be loaded with private fields so its email is set.
func (n *notifier) collaboratorAdded(repo *store.Repo, actor, target *store.User, permission string) {
	if !n.enabled() || target.ID == actor.ID || !target.IsActive || !deliverable(target.Email) {
		return
	}
	n.mailer.Enqueue(n.brand.CollaboratorEmail(mail.Recipient{Email: target.Email, Name: target.DisplayName}, mail.CollaboratorEvent{
		BaseURL:    n.baseURL,
		RepoOwner:  repo.Owner.Username,
		RepoName:   repo.Name,
		Actor:      actor.Username,
		Permission: permission,
	}))
}

func (n *notifier) send(recipients []store.User, ev mail.ThreadEvent) {
	for _, u := range recipients {
		if !deliverable(u.Email) {
			continue
		}
		n.mailer.Enqueue(n.brand.ThreadEmail(mail.Recipient{Email: u.Email, Name: u.DisplayName}, ev))
	}
}

// authLinkEmail builds the invite or password reset email for a link token.
func (s *Server) authLinkEmail(user *store.User, kind, token string, validFor time.Duration, byAdmin bool) mail.Message {
	to := mail.Recipient{Email: user.Email, Name: user.DisplayName}
	link := s.buildSetupURL(token)
	if kind == store.AuthTokenReset {
		return s.brand().ResetEmail(to, user.Username, link, validFor, byAdmin)
	}
	return s.brand().InviteEmail(to, user.Username, link, s.buildForgotPasswordURL(), validFor)
}

// issueAuthLink creates a one-time link token of kind for user and emails it.
// The email is delivered before returning. When it cannot be sent (email is
// off, the address is a placeholder, or Cloudflare fails), the link is
// returned instead so an admin can pass it on by hand. Otherwise setupURL is
// empty: the link only works once, so the admin must not open it.
func (s *Server) issueAuthLink(ctx context.Context, user *store.User, kind string, validFor time.Duration, byAdmin bool) (emailSent bool, setupURL string, err error) {
	prefix := "gli_"
	if kind == store.AuthTokenReset {
		prefix = "glr_"
	}
	plaintext, hash, err := auth.GenerateToken(prefix)
	if err != nil {
		return false, "", err
	}
	if _, err := s.store.CreateAuthToken(ctx, user.ID, kind, hash, time.Now().UTC().Add(validFor)); err != nil {
		return false, "", err
	}
	if s.mailer.Enabled() && deliverable(user.Email) {
		sendCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		sendErr := s.mailer.SendNow(sendCtx, s.authLinkEmail(user, kind, plaintext, validFor, byAdmin))
		if sendErr == nil {
			return true, "", nil
		}
		log.Printf("mail: %s email for user %d failed: %v", kind, user.ID, sendErr)
	}
	return false, s.buildSetupURL(plaintext), nil
}

// SendTwoFactorCode emails user a one-time sign-in code. It returns
// mail.ErrDisabled when email is off.
func (s *Server) SendTwoFactorCode(ctx context.Context, user *store.User, code string, validFor time.Duration) error {
	return s.sendCode(ctx, user, s.brand().TwoFactorEmail, code, validFor)
}

// SendSecurityCode emails user a one-time code that confirms a change to
// security settings. It returns mail.ErrDisabled when email is off.
func (s *Server) SendSecurityCode(ctx context.Context, user *store.User, code string, validFor time.Duration) error {
	return s.sendCode(ctx, user, s.brand().SecurityCodeEmail, code, validFor)
}

// codeEmail builds the email that carries a one-time code.
type codeEmail func(to mail.Recipient, username, code string, validFor time.Duration) mail.Message

// sendCode delivers the email that build makes for code before returning.
func (s *Server) sendCode(ctx context.Context, user *store.User, build codeEmail, code string, validFor time.Duration) error {
	if !s.mailer.Enabled() {
		return mail.ErrDisabled
	}
	if !deliverable(user.Email) {
		return mail.ErrInvalidAddress
	}
	return s.mailer.SendNow(ctx, build(mail.Recipient{Email: user.Email, Name: user.DisplayName}, user.Username, code, validFor))
}

// mentionedUsers returns the usernames of active users mentioned in bodies,
// so the web UI can link them. Unknown and inactive names are left out. It
// never fails a request: on a lookup error it logs and returns no names, and
// the mentions show as plain text.
func (s *Server) mentionedUsers(ctx context.Context, bodies ...string) []string {
	names := mention.ParseAll(bodies...)
	if len(names) == 0 {
		return []string{}
	}
	found, err := s.store.ListActiveUsernames(ctx, names)
	if err != nil {
		log.Printf("mentions: look up users: %v", err)
		return []string{}
	}
	return found
}
