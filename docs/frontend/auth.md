# Auth flows in the UI

The session is the `gitly_session` cookie, set by the backend. The UI never reads it. It only learns who is signed in from `getCurrentUserFn` ([routing.md](routing.md)). Backend side: [../backend/security.md](../backend/security.md).

## Login (`login.tsx`)

Posts `identifier` (username or email) and `password` through `api.auth.login`, then `router.invalidate()`, then goes to `sanitizeReturnUrl(return_url)`. That function accepts only paths that start with a single `/` and contain no backslash or control characters. Anything else becomes `/`. `server.mjs` repeats the check for `GET /login` and redirects to bare `/login` if the value is unsafe ([architecture.md](architecture.md)).

Protected routes send users here with `return_url` ([routing.md](routing.md)). Next to the password label, "Forgot password?" links to `/forgot-password`.

## Forgot password (`forgot-password.tsx`)

One field, username or email. Submit calls `api.auth.forgotPassword` and shows the backend's message, which is the same whether or not the account exists. The email holds a one-time link to `/setup/<token>` that lasts 1 hour. Signed-in users are sent to `/`.

## Setup and reset links (`setup.$token.tsx`)

Invite emails and reset emails both link to `/setup/<token>`. The link works once, the first time the page opens it:

- The route has no loader, so server rendering never touches the token. After the page mounts, it calls `api.auth.claimSetup(token)` once. A module-level map shares one request per token, so React's double effects in development do not spend the link twice.
- The claim returns `kind` (`invite` or `reset`), the username, the email, and a one-time `ticket`. The ticket stays in component state only. Closing or reloading the page loses it, and the link is already spent.
- A spent, expired, or unknown link shows "This link no longer works", with buttons to reset the password or sign in.
- The form asks for a password (at least 8 characters, with confirmation). Invites also ask for an optional display name. Submit calls `api.auth.completeSetup({ticket, password, display_name})`, which signs the user in. Then the page invalidates the router and goes to `/`.
- The page sets `<meta name="referrer" content="no-referrer">` so the token in the URL is not sent to other sites.

Backend side: [../backend/security.md](../backend/security.md#invite-setup-and-reset).

## Must-change-password

There is no forced password-change screen. `User.must_change_password` is only read in `admin.users.tsx`, where it shows a "Pending setup" badge. Users change their password in Settings.

## Logout (`Topbar.tsx`)

Calls `api.auth.logout`, runs `onLogout` from the root route (`queryClient.clear()` and `router.invalidate()`), then does a full `window.location.assign('/login')`.

## Settings (`settings.tsx`)

Signed-in only. The tab is in `?tab=`.

- `profile`: display name (`api.user.updateProfile`) and change password (`api.auth.changePassword`, with current and new password).
- `ssh-keys`: add (title and public key) and delete keys.
- `tokens`: create personal access tokens with scopes `repo:read` and `repo:write` and an optional expiry in days, and delete them. The token string is returned once, in `plaintext_token`.

Keys and tokens come from `getSettingsDataFn` on load. Changes update local state.

## Admin console (`admin.users.tsx`)

Admins only. It is checked in `beforeLoad`, and again by the backend.

- Filter users by username, display name or email.
- Create a user with a username, email, optional display name, and role. Admins do not set passwords: Gitly emails the user a one-time link to choose one.
- "Send reset link" signs the user out and emails a new link. The old password keeps working until the user uses it.
- Toggle the admin role and enable or disable an account. You cannot change your own role or status.
- After create or reset, a banner says the email was sent. When `email_sent` is false (email off or sending failed), the banner shows `setup_url` with a copy button instead, and warns the admin not to open it, since opening spends it.
- Badges: Admin or User, and Active, Disabled or Pending setup.
- Changes call `router.invalidate()`.
