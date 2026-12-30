import { useEffect, useState, type FormEvent } from "react";
import { pageTitle } from "~/lib/instance";
import { createFileRoute, Link, useRouter } from "@tanstack/react-router";
import { AlertCircle, Loader2, ShieldAlert } from "lucide-react";
import { TwoFactorStep } from "~/components/auth";
import { GitlyLogo, ThemeToggle } from "~/components/shell";
import { Button, buttonVariants, Input } from "~/components/ui";
import { api } from "~/lib/api";
import { ApiError } from "~/lib/api/client";
import type { AuthSetupClaimResponse, TwoFactorChallengeReply } from "~/lib/types/api";

// The page does not load anything on the server. Opening a setup or reset
// link spends it, so the claim happens once, in the browser, after the page
// mounts. Link previews and most mail scanners do not run scripts, so they do
// not spend the link. The ticket from the claim lives only in component
// state: closing or reloading the page loses it, and the link stays spent.
export const Route = createFileRoute("/setup/$token")({
  head: ({ matches }) => ({
    meta: [
      { title: pageTitle(matches, "Set your password") },
      { name: "referrer", content: "no-referrer" },
    ],
  }),
  component: SetupAccountPage,
});

// React runs effects twice in development. Sharing one request per token
// keeps that from spending the link twice.
const claims = new Map<string, Promise<AuthSetupClaimResponse>>();

function claimOnce(token: string): Promise<AuthSetupClaimResponse> {
  let pending = claims.get(token);
  if (!pending) {
    pending = api.auth.claimSetup(token);
    claims.set(token, pending);
  }
  return pending;
}

type ClaimState =
  | { status: "loading" }
  | { status: "ready"; claim: AuthSetupClaimResponse }
  | { status: "invalid"; message: string };

function SetupAccountPage() {
  const { token } = Route.useParams();
  const router = useRouter();

  const [state, setState] = useState<ClaimState>({ status: "loading" });
  const [displayName, setDisplayName] = useState("");
  const [password, setPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  // Set when the account has two-factor on. The challenge stays in memory only.
  const [challenge, setChallenge] = useState<TwoFactorChallengeReply | null>(
    null,
  );
  // Set when the second step ended without a sign-in.
  const [abandoned, setAbandoned] = useState<{
    message: string;
    passwordSaved: boolean;
  } | null>(null);

  useEffect(() => {
    let active = true;
    claimOnce(token).then(
      (claim) => {
        if (!active) return;
        setDisplayName(claim.display_name || claim.username);
        setState({ status: "ready", claim });
      },
      (err: unknown) => {
        if (!active) return;
        const message =
          err instanceof ApiError && err.status !== 404
            ? err.message
            : "This link was already used or has expired. Links work once: if you opened it before, it no longer works.";
        setState({ status: "invalid", message });
      },
    );
    return () => {
      active = false;
    };
  }, [token]);

  if (state.status === "loading") {
    return (
      <div className="flex min-h-screen items-center justify-center px-4 py-12 text-foreground-muted">
        <Loader2 className="size-5 animate-spin" aria-label="Checking link" />
      </div>
    );
  }

  if (state.status === "invalid") {
    return (
      <div className="relative flex min-h-screen flex-col items-center justify-center px-4 py-12">
        <div className="absolute right-4 top-4">
          <ThemeToggle />
        </div>

        <div className="w-full max-w-[26rem]">
          <div className="mb-6 flex flex-col items-center text-center">
            <div className="inline-flex size-11 items-center justify-center rounded-lg border border-border-default bg-background-default shadow-xs">
              <GitlyLogo className="h-auto w-7" />
            </div>
          </div>

          <div className="tngl-card p-6 text-center">
            <div className="mx-auto inline-flex size-10 items-center justify-center rounded-full bg-background-danger-subtle text-foreground-danger">
              <ShieldAlert className="size-5" />
            </div>
            <h1 className="mt-3 text-base font-semibold text-foreground-default">
              This link no longer works
            </h1>
            <p className="mt-1.5 text-[13px] text-foreground-muted">
              {state.message}
            </p>
            <p className="mt-1.5 text-[13px] text-foreground-muted">
              Ask an administrator for a new invite, or request a new password
              reset link.
            </p>
            <div className="mt-5 flex justify-center gap-2">
              <Link
                to="/forgot-password"
                className={buttonVariants({ variant: "default", size: "md" })}
              >
                Reset password
              </Link>
              <Link
                to="/login"
                className={buttonVariants({ variant: "default", size: "md" })}
              >
                Go to sign in
              </Link>
            </div>
          </div>
        </div>
      </div>
    );
  }

  const { claim } = state;
  const isReset = claim.kind === "reset";

  if (abandoned?.passwordSaved) {
    return (
      <div className="relative flex min-h-screen flex-col items-center justify-center px-4 py-12">
        <div className="absolute right-4 top-4">
          <ThemeToggle />
        </div>

        <div className="w-full max-w-[26rem]">
          <div className="tngl-card p-6 text-center">
            <h1 className="text-base font-semibold text-foreground-default">
              Your password is saved
            </h1>
            <p
              role="alert"
              className="mt-1.5 text-[13px] text-foreground-muted"
            >
              {abandoned.message}
            </p>
            <p className="mt-1.5 text-[13px] text-foreground-muted">
              Sign in with your new password to finish.
            </p>
            <div className="mt-5 flex justify-center">
              <Link
                to="/login"
                className={buttonVariants({ variant: "primary", size: "md" })}
              >
                Go to sign in
              </Link>
            </div>
          </div>
        </div>
      </div>
    );
  }

  if (abandoned) {
    return (
      <div className="relative flex min-h-screen flex-col items-center justify-center px-4 py-12">
        <div className="absolute right-4 top-4">
          <ThemeToggle />
        </div>

        <div className="w-full max-w-[26rem]">
          <div className="tngl-card p-6 text-center">
            <div className="mx-auto inline-flex size-10 items-center justify-center rounded-full bg-background-danger-subtle text-foreground-danger">
              <ShieldAlert className="size-5" />
            </div>
            <h1 className="mt-3 text-base font-semibold text-foreground-default">
              Your password was not changed
            </h1>
            <p
              role="alert"
              className="mt-1.5 text-[13px] text-foreground-muted"
            >
              {abandoned.message}
            </p>
            <p className="mt-1.5 text-[13px] text-foreground-muted">
              This link is already used. Request a new reset link to try again.
            </p>
            <div className="mt-5 flex justify-center gap-2">
              <Link
                to="/forgot-password"
                className={buttonVariants({ variant: "primary", size: "md" })}
              >
                Request a new reset link
              </Link>
              <Link
                to="/login"
                className={buttonVariants({ variant: "default", size: "md" })}
              >
                Go to sign in
              </Link>
            </div>
          </div>
        </div>
      </div>
    );
  }

  if (challenge) {
    // Email is offered only after the password is saved. An authenticator
    // app is checked before that.
    const passwordSaved = challenge.methods.includes("email");
    return (
      <div className="relative flex min-h-screen flex-col items-center justify-center px-4 py-12">
        <div className="absolute right-4 top-4">
          <ThemeToggle />
        </div>

        <div className="w-full max-w-[26rem]">
          <div className="mb-6 flex flex-col items-center text-center">
            <div className="inline-flex size-11 items-center justify-center rounded-lg border border-border-default bg-background-default shadow-xs">
              <GitlyLogo className="h-auto w-7" />
            </div>
            <h1 className="mt-3.5 text-lg font-semibold tracking-tight text-foreground-default">
              Two-factor authentication
            </h1>
            <p className="mt-1 text-xs text-foreground-muted">
              {passwordSaved
                ? "Your password is saved. One more step: enter a code to sign in."
                : "Your new password is saved only after you enter a code."}
            </p>
          </div>

          <div className="tngl-card p-6">
            <TwoFactorStep
              challenge={challenge.challenge}
              methods={challenge.methods}
              emailSent={challenge.email_sent}
              onVerified={async () => {
                await router.invalidate();
                router.history.push("/");
              }}
              onExpired={(message) => {
                setChallenge(null);
                setAbandoned({ message, passwordSaved });
              }}
              onCancel={() => {
                setChallenge(null);
                setAbandoned({
                  message: "You stopped before entering a code.",
                  passwordSaved,
                });
              }}
            />
          </div>
        </div>
      </div>
    );
  }

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (submitting) return;

    if (password.length < 8) {
      setError("Password must be at least 8 characters long.");
      return;
    }
    if (password !== confirmPassword) {
      setError("Passwords do not match.");
      return;
    }

    setError(null);
    setSubmitting(true);

    try {
      const reply = await api.auth.completeSetup({
        ticket: claim.ticket,
        password,
        display_name: isReset ? undefined : displayName.trim() || undefined,
      });
      if ("two_factor_required" in reply) {
        // With an authenticator app, the server saves the password only after
        // the code. With email codes, it is already saved.
        setPassword("");
        setConfirmPassword("");
        setChallenge(reply);
        return;
      }
      await router.invalidate();
      router.history.push("/");
    } catch (err) {
      if (err instanceof ApiError) {
        setError(err.message);
      } else {
        setError("Could not complete account setup. Please try again.");
      }
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="relative flex min-h-screen flex-col items-center justify-center px-4 py-12">
      <div className="absolute right-4 top-4">
        <ThemeToggle />
      </div>

      <div className="w-full max-w-[26rem]">
        <div className="mb-6 flex flex-col items-center text-center">
          <div className="inline-flex size-11 items-center justify-center rounded-lg border border-border-default bg-background-default shadow-xs">
            <GitlyLogo className="h-auto w-7" />
          </div>
          <h1 className="mt-3.5 text-lg font-semibold tracking-tight text-foreground-default">
            {isReset ? "Reset your password" : "Welcome"},{" "}
            <span className="font-mono">@{claim.username}</span>
          </h1>
          <p className="mt-1 text-xs text-foreground-muted">
            {isReset
              ? "Choose a new password"
              : "Set a password to activate your account"}
            {claim.email ? ` (${claim.email})` : ""}
          </p>
          <p className="mt-1 text-xs text-foreground-subtle">
            Finish now: this link already stopped working, and leaving or
            reloading this page ends the setup.
          </p>
        </div>

        <div className="tngl-card p-6">
          {error ? (
            <div
              role="alert"
              className="mb-4 flex items-start gap-2 rounded-md border border-foreground-danger/25 bg-background-danger-subtle px-3 py-2.5 text-xs text-foreground-danger"
            >
              <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
              <span>{error}</span>
            </div>
          ) : null}

          <form onSubmit={handleSubmit} className="space-y-4">
            {isReset ? null : (
              <div>
                <label
                  htmlFor="setup-display-name"
                  className="mb-1.5 block text-xs font-medium text-foreground-default"
                >
                  Display name
                </label>
                <Input
                  id="setup-display-name"
                  type="text"
                  autoComplete="name"
                  value={displayName}
                  onChange={(e) => setDisplayName(e.target.value)}
                  placeholder="Your name"
                  disabled={submitting}
                />
              </div>
            )}

            <div>
              <label
                htmlFor="setup-password"
                className="mb-1.5 block text-xs font-medium text-foreground-default"
              >
                New password
              </label>
              <Input
                id="setup-password"
                type="password"
                autoComplete="new-password"
                autoFocus
                required
                minLength={8}
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder="At least 8 characters"
                disabled={submitting}
              />
            </div>

            <div>
              <label
                htmlFor="setup-confirm-password"
                className="mb-1.5 block text-xs font-medium text-foreground-default"
              >
                Confirm password
              </label>
              <Input
                id="setup-confirm-password"
                type="password"
                autoComplete="new-password"
                required
                minLength={8}
                value={confirmPassword}
                onChange={(e) => setConfirmPassword(e.target.value)}
                placeholder="Repeat your password"
                disabled={submitting}
              />
            </div>

            <Button
              type="submit"
              variant="primary"
              size="md"
              disabled={submitting}
              className="w-full"
            >
              {submitting
                ? "Saving…"
                : isReset
                  ? "Save new password & sign in"
                  : "Set password & sign in"}
            </Button>
          </form>
        </div>

        <p className="mt-4 text-center text-xs text-foreground-subtle">
          Already configured?{" "}
          <Link to="/login" className="text-foreground-info hover:underline">
            Sign in
          </Link>
        </p>
      </div>
    </div>
  );
}
