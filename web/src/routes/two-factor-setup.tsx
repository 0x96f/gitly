import { useEffect, useState } from "react";
import { createFileRoute, redirect, useRouter } from "@tanstack/react-router";
import { Loader2 } from "lucide-react";
import { ErrorBox, errorMessage, ProofForm } from "~/components/auth";
import { RecoveryCodesPanel, TotpConfirm } from "~/components/settings";
import { GitlyLogo, ThemeToggle } from "~/components/shell";
import { Button } from "~/components/ui";
import { api } from "~/lib/api";
import { pageTitle } from "~/lib/instance";
import type { TOTPSetup, TwoFactorStatus } from "~/lib/types/api";

// Where an admin with no second factor lands until they set up an
// authenticator app. The root route redirects every other page here.
export const Route = createFileRoute("/two-factor-setup")({
  beforeLoad: ({ context, cause }) => {
    if (!context.currentUser) {
      throw redirect({ to: "/login" });
    }
    // "stay" is a reload of the data while already here. Turning the app on
    // lifts the flag, and the recovery codes must stay on screen then.
    if (!context.twoFactorSetupRequired && cause !== "stay") {
      throw redirect({ to: "/" });
    }
  },
  head: ({ matches }) => ({
    meta: [{ title: pageTitle(matches, "Set up two-factor") }],
  }),
  component: TwoFactorSetupPage,
});

function TwoFactorSetupPage() {
  const { currentUser } = Route.useRouteContext();
  const router = useRouter();

  const [status, setStatus] = useState<TwoFactorStatus | null>(null);
  // The secret and the recovery codes stay in memory only.
  const [setup, setSetup] = useState<TOTPSetup | null>(null);
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [signingOut, setSigningOut] = useState(false);

  useEffect(() => {
    api.user.twoFactorStatus().then(setStatus, (err: unknown) => {
      setError(errorMessage(err, "Could not load two-factor settings."));
    });
  }, []);

  const handleSignOut = async () => {
    setSigningOut(true);
    setError(null);
    try {
      await api.auth.logout();
      window.location.assign("/login");
    } catch (err) {
      setError(errorMessage(err, "Could not sign out. Try again."));
      setSigningOut(false);
    }
  };

  const finish = async () => {
    await router.invalidate();
    router.history.push("/");
  };

  let step;
  if (recoveryCodes) {
    step = (
      <RecoveryCodesPanel codes={recoveryCodes} onDone={() => void finish()} />
    );
  } else if (!status) {
    step = error ? null : (
      <Loader2
        className="mx-auto size-5 animate-spin text-foreground-muted"
        aria-label="Loading"
      />
    );
  } else if (!status.totp_available) {
    step = (
      <div className="text-[13px] text-foreground-muted">
        <p>
          This server cannot offer you a second factor yet. Whoever runs the
          server must do one of these:
        </p>
        <ul className="mt-2 list-disc space-y-2 pl-5">
          <li>
            Set up email (<code className="font-mono">GITLY_MAIL_PROVIDER</code>
            , <code className="font-mono">GITLY_MAIL_FROM</code> and the
            provider's keys) and give your account a real address:
            <code className="mt-1 block overflow-x-auto rounded border border-border-default bg-background-default px-2.5 py-1.5 font-mono text-xs text-foreground-default">
              gitly admin set-email --username {currentUser?.username} --email
              &lt;address&gt;
            </code>
          </li>
          <li>
            Set <code className="font-mono">GITLY_SECRET_KEY</code> to at least
            32 characters.
          </li>
        </ul>
        <p className="mt-2">Then reload this page.</p>
      </div>
    );
  } else if (setup) {
    step = (
      <TotpConfirm
        setup={setup}
        onEnabled={setRecoveryCodes}
        onCancel={() => setSetup(null)}
      />
    );
  } else {
    step = (
      <>
        <p className="text-[13px] text-foreground-muted">
          Enter your password to set up an authenticator app.
        </p>
        <ProofForm
          status={status}
          idPrefix="two-factor-setup"
          submitLabel="Continue"
          busyLabel="Checking…"
          onSubmit={async (proof) => {
            setSetup(await api.user.totpSetup(proof));
          }}
        />
      </>
    );
  }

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
            Set up two-factor sign-in
          </h1>
          <p className="mt-1 text-xs text-foreground-muted">
            Admins need a second factor. Set it up to continue.
          </p>
        </div>

        <div className="tngl-card p-6">
          {error ? (
            <div className="mb-4">
              <ErrorBox message={error} />
            </div>
          ) : null}
          {step}
        </div>

        <div className="mt-4 flex justify-center">
          <Button
            variant="ghost"
            size="sm"
            onClick={() => void handleSignOut()}
            disabled={signingOut}
          >
            {signingOut ? "Signing out…" : "Sign out"}
          </Button>
        </div>
      </div>
    </div>
  );
}
