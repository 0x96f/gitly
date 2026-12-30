# Auth flows in the UI

The session is the `__Host-gitly_session` cookie over HTTPS, or `gitly_session` in local http dev. The backend sets it. The name depends on whether cookies are Secure ([security.md](../backend/security.md)). The UI never reads it. It only learns who is signed in from `getCurrentUserFn` ([routing.md](routing.md)). Backend side: [../backend/security.md](../backend/security.md).

## Login (`login.tsx`)

Posts `identifier` (username or email) and `password` through `api.auth.login`, then `router.invalidate()`, then goes to `sanitizeReturnUrl(return_url)`. That function accepts only paths that start with a single `/` and contain no backslash or control characters. Anything else becomes `/`. `server.mjs` repeats the check for `GET /login` and redirects to bare `/login` if the value is unsafe ([architecture.md](architecture.md)).

If the password is right but the account has two-factor on, the reply is `{two_factor_required, challenge, methods, expires_at, email_sent?}` and no session. The page then swaps the form for the shared `TwoFactorStep` component (`components/auth/TwoFactorStep.tsx`) on the same `/login` URL. The challenge token stays in component state only: never in storage or the URL.

`TwoFactorStep` shows one code input (numeric, `autocomplete="one-time-code"`) and links to switch between the returned methods: authenticator app (`totp`), email code (`email`), and recovery code (`recovery`). The email method has a "Send code" or "Resend" button with a 60 second countdown, and a 429 shows a short wait message. It posts to `api.auth.verifyTwoFactor`. A 401 shows "not valid" inline and clears the input. A 429 (too many failed codes) shows the server's message inline and keeps the user on the step. A 410 (expired, used, or too many tries) returns to the password step with the server's message. A success runs the same refresh and redirect as a normal login.

Admins always have a second factor when email works, so they see the code step. An admin with no method and no email gets a session, and the app sends them to [two-factor setup](#two-factor-setup-two-factor-setup).

Protected routes send users here with `return_url` ([routing.md](routing.md)). Next to the password label, "Forgot password?" links to `/forgot-password`.

## Forgot password (`forgot-password.tsx`)

One field, username or email. Submit calls `api.auth.forgotPassword` and shows the backend's message, which is the same whether or not the account exists. The email holds a one-time link to `/setup/<token>` that lasts 1 hour. Signed-in users are sent to `/`.

## Setup and reset links (`setup.$token.tsx`)

Invite emails and reset emails both link to `/setup/<token>`. The link works once, the first time the page opens it:

- The route has no loader, so server rendering never touches the token. After the page mounts, it calls `api.auth.claimSetup(token)` once. A module-level map shares one request per token, so React's double effects in development do not spend the link twice.
- The claim returns `kind` (`invite` or `reset`), the username, the email, and a one-time `ticket`. The ticket stays in component state only. Closing or reloading the page loses it, and the link is already spent.
- A spent, expired, or unknown link shows "This link no longer works", with buttons to reset the password or sign in.
- The form asks for a password (at least 8 characters, with confirmation). Invites also ask for an optional display name. Submit calls `api.auth.completeSetup({ticket, password, display_name})`, which signs the user in. Then the page invalidates the router and goes to `/`.
- If the account has an authenticator app on, `completeSetup` does not save the password yet. It returns `two_factor_required` with no session, and the server applies the password when `POST /auth/2fa/verify` succeeds. The page shows `TwoFactorStep` (methods `totp` and `recovery`) and goes to `/` after the code is accepted. Email-only users are signed in directly, except admins. For an admin whose only method is email, the password is already saved, and the page asks for the emailed code. On a 410 or "Start over", that admin sees "Your password is saved" with a link to `/login`. In the authenticator app case, the page stays on `/setup/<token>` and shows "Your password was not changed" with the message and a link to `/forgot-password` to request a new reset link. The link is already spent.
- The page sets `<meta name="referrer" content="no-referrer">` so the token in the URL is not sent to other sites.

Backend side: [../backend/security.md](../backend/security.md#invite-setup-and-reset).

## Two-factor setup (`/two-factor-setup`)

`GET /auth/me` returns `two_factor_setup_required: true` for an admin who must set up an authenticator app. The app redirects that admin to `/two-factor-setup`. The backend refuses almost everything else for this session with 403 `two_factor_setup_required` ([security.md](../backend/security.md#admins-and-two-factor)).

The redirect is in the root `beforeLoad`, so it covers server rendering and client navigation. The page has no top bar, only "Sign out". It asks for the password, shows the QR code, checks the first code, and shows the recovery codes. "I have saved them" goes to `/`. Turning the app on lifts the flag at once, so the page does not redirect on a data reload (`cause === "stay"`). Otherwise the recovery codes would disappear.

When the server has no `GITLY_SECRET_KEY` either, the page shows no form. It lists what the operator must set. Without the flag, the page redirects to `/`, or to `/login` when signed out.

## Must-change-password

There is no forced password-change screen. `User.pending_setup` (admin-only, true when the user has not set a password) is only read in `admin.users.tsx`, where it shows a "Pending setup" badge. Users change their password in Settings.

## Logout (`Topbar.tsx`)

Calls `api.auth.logout`, runs `onLogout` from the root route (`queryClient.clear()` and `router.invalidate()`), then does a full `window.location.assign('/login')`.

## Settings (`settings.tsx`)

Signed-in only. The tab is in `?tab=`.

- `profile`: avatar (`api.user.uploadAvatar` and `deleteAvatar`), display name (`api.user.updateProfile`) and change password (`api.auth.changePassword`, with current and new password). A "Choose file" button opens a hidden file input. The avatar section checks the file in the browser first (PNG or JPEG, at most 1 MiB), then shows it in the avatar as a preview (an object URL, revoked when the file changes) until it is uploaded. Upload and Remove call `router.invalidate()` so the Topbar and other avatars refresh. Remove only shows when `avatar_url` is set.
- `ssh-keys`: add (title and public key) and delete keys.
- `tokens`: create personal access tokens with scopes `repo:read` and `repo:write` and an optional expiry in days, and delete them. The token string is returned once, in `plaintext_token`.

- `security` ("Two-factor"): `components/settings/TwoFactorSection.tsx`. It loads `GET /user/2fa` in the browser (`api.user.twoFactorStatus`) and shows two blocks.
  - Every change asks for a [factor proof](../backend/security.md#factor-proof): the password, plus an authenticator or recovery code when TOTP is on, or a freshly emailed code when only email codes are on.
  - Authenticator app: the proof, then the QR image (`qr_code` data URI) and the secret for manual entry, then a confirm code. The recovery codes show once, even if the status refresh after the change fails (the page keeps the last status and shows the error above them), with Copy and "Download .txt" and a "save these now" note. When on, it shows `recovery_codes_left`, "New recovery codes" and "Turn off".
  - Email codes: the proof, then a code is emailed, then enter it to turn on. "Turn off" needs the proof. A 410 on the code asks the user to start again. A 429 (too many failed codes) shows the server's message inline in the form.
  - When `totp_available` or `email_available` is false, the matching button is hidden or disabled and a short note says why.
  - An admin cannot turn off their last method (409).
  - Changes sign out the user's other sessions. The server keeps this browser signed in with a fresh cookie.

Keys and tokens come from `getSettingsDataFn` on load. Changes update local state.

## Admin console (`admin.users.tsx`)

Admins only. It is checked in `beforeLoad`, and again by the backend.

- Creating a user, changing a role or status, "Send reset link", and "Reset two-factor" need a confirmed session. On 403 `confirmation_required`, a "Confirm it's you" dialog asks for the [factor proof](../backend/security.md#factor-proof), calls `POST /admin/confirm`, and retries the action. A confirmation lasts 10 minutes.
- Filter users by username, display name or email.
- Create a user with a username, email, optional display name, and role. Admins do not set passwords: Gitly emails the user a one-time link to choose one.
- "Send reset link" signs the user out and emails a new link. The old password keeps working until the user uses it.
- "Reset two-factor" (row menu) opens a confirm dialog and calls `api.admin.resetTwoFactor`, which turns off all of the user's second factors and recovery codes.
- Toggle the admin role and enable or disable an account. You cannot change your own role or status.
- After create or reset, a banner says the email was sent. When `email_sent` is false (email off or sending failed), the banner shows `setup_url` with a copy button instead, and warns the admin not to open it, since opening spends it.
- Badges: Admin or User, and Active, Disabled or Pending setup.
- Changes call `router.invalidate()`.
