import { useCallback, useEffect, useState } from "react";
import { ErrorBox, errorMessage, ProofForm } from "~/components/auth";
import { Badge, Button } from "~/components/ui";
import { api } from "~/lib/api";
import { ApiError } from "~/lib/api/client";
import type { TOTPSetup, TwoFactorStatus } from "~/lib/types/api";
import { CodeForm, RecoveryCodesPanel, TotpConfirm } from "./TwoFactorParts";

// Which inline form is open. Secrets and challenges live in this state only.
type Flow =
  | { kind: "idle" }
  | { kind: "totp-password" }
  | { kind: "totp-confirm"; setup: TOTPSetup }
  | { kind: "totp-disable" }
  | { kind: "regenerate" }
  | { kind: "email-password" }
  | { kind: "email-confirm"; challenge: string }
  | { kind: "email-disable" };

export function TwoFactorSection() {
  const [status, setStatus] = useState<TwoFactorStatus | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [flow, setFlow] = useState<Flow>({ kind: "idle" });
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  const refresh = useCallback(async () => {
    try {
      setStatus(await api.user.twoFactorStatus());
      setLoadError(null);
    } catch (err) {
      setLoadError(errorMessage(err, "Could not load two-factor settings."));
    }
  }, []);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  const close = () => setFlow({ kind: "idle" });

  // Run after any change that succeeded. The server signs out other sessions.
  const done = async (message: string) => {
    setNotice(message);
    close();
    await refresh();
  };

  // Without a status there is nothing to show but the error. After a failed
  // refresh we keep the last good status, so one-time recovery codes stay visible.
  if (loadError && !status) {
    return (
      <section className="p-5 sm:p-6">
        <ErrorBox message={loadError} />
      </section>
    );
  }
  if (!status) {
    return (
      <section className="p-5 text-xs text-foreground-muted sm:p-6">
        Loading…
      </section>
    );
  }

  // An admin may not turn the last method off.
  const totpRequired = status.required && !status.email_available;
  const emailRequired = status.required && !status.totp_enabled;

  return (
    <div className="divide-y divide-border-default">
      <section className="p-5 sm:p-6">
        <h2 className="text-sm font-semibold text-foreground-default">
          Two-factor authentication
        </h2>
        <p className="mt-0.5 text-xs text-foreground-muted">
          Ask for a second code when you sign in with your password. Turning a
          method on or off, or making new recovery codes, signs you out of your
          other sessions. Personal access tokens and SSH keys keep working, and
          Git over HTTPS stops accepting your password.
        </p>
        {loadError ? (
          <div className="mt-3">
            <ErrorBox message={loadError} />
          </div>
        ) : null}
        {notice ? (
          <p role="status" className="mt-3 text-xs text-foreground-success">
            {notice}
          </p>
        ) : null}
        {recoveryCodes ? (
          <RecoveryCodesPanel
            codes={recoveryCodes}
            onDone={() => setRecoveryCodes(null)}
          />
        ) : null}
      </section>

      <section className="p-5 sm:p-6">
        <div className="flex flex-wrap items-center gap-2">
          <h3 className="text-sm font-semibold text-foreground-default">
            Authenticator app
          </h3>
          <Badge variant={status.totp_enabled ? "open" : "default"}>
            {status.totp_enabled ? "On" : "Off"}
          </Badge>
        </div>
        <p className="mt-0.5 text-xs text-foreground-muted">
          Use an app such as 1Password, Authy, or Google Authenticator to make
          6-digit codes.
        </p>

        {!status.totp_available && !status.totp_enabled ? (
          <p className="mt-3 text-xs text-foreground-muted">
            Not available: the server administrator has not set up authenticator
            apps.
          </p>
        ) : null}
        {!status.totp_available && status.totp_enabled ? (
          <p className="mt-3 text-xs text-foreground-muted">
            Authenticator apps are not configured on the server right now, so
            changes are unavailable.
          </p>
        ) : null}

        {status.totp_available &&
        !status.totp_enabled &&
        flow.kind === "idle" ? (
          <div className="mt-3">
            <Button
              size="md"
              variant="primary"
              onClick={() => setFlow({ kind: "totp-password" })}
            >
              Set up authenticator app
            </Button>
          </div>
        ) : null}

        {flow.kind === "totp-password" ? (
          <ProofForm
            status={status}
            idPrefix="totp-setup"
            submitLabel="Continue"
            busyLabel="Checking…"
            onSubmit={async (proof) => {
              const setup = await api.user.totpSetup(proof);
              setNotice(null);
              setFlow({ kind: "totp-confirm", setup });
            }}
            onCancel={close}
          />
        ) : null}

        {flow.kind === "totp-confirm" ? (
          <TotpConfirm
            setup={flow.setup}
            onEnabled={async (codes) => {
              setRecoveryCodes(codes);
              await done("Authenticator app is on.");
            }}
            onCancel={close}
          />
        ) : null}

        {status.totp_enabled && flow.kind === "idle" ? (
          <div className="mt-3 flex flex-wrap items-center gap-2">
            <Button
              size="md"
              variant="default"
              onClick={() => setFlow({ kind: "regenerate" })}
              disabled={!status.totp_available}
            >
              New recovery codes
            </Button>
            {totpRequired ? (
              <span className="text-xs text-foreground-muted">
                Required for admins
              </span>
            ) : (
              <Button
                size="md"
                variant="danger"
                onClick={() => setFlow({ kind: "totp-disable" })}
                disabled={!status.totp_available}
              >
                Turn off
              </Button>
            )}
          </div>
        ) : null}

        {status.totp_enabled && status.required && status.email_available ? (
          <p className="mt-3 text-xs text-foreground-muted">
            If you turn it off, email codes take over.
          </p>
        ) : null}

        {status.totp_enabled ? (
          <p className="mt-3 text-xs text-foreground-muted">
            Recovery codes left:{" "}
            <span className="font-mono text-foreground-default">
              {status.recovery_codes_left}
            </span>
          </p>
        ) : null}

        {flow.kind === "totp-disable" ? (
          <ProofForm
            status={status}
            idPrefix="totp-disable"
            submitLabel="Turn off"
            busyLabel="Turning off…"
            danger
            onSubmit={async (proof) => {
              await api.user.totpDisable(proof);
              await done(
                status.required
                  ? "Authenticator app is off. Email codes are now on."
                  : "Authenticator app is off.",
              );
            }}
            onCancel={close}
          />
        ) : null}

        {flow.kind === "regenerate" ? (
          <ProofForm
            status={status}
            idPrefix="recovery"
            codeHint="Your old recovery codes stop working."
            submitLabel="Make new codes"
            busyLabel="Working…"
            onSubmit={async (proof) => {
              const res = await api.user.regenerateRecoveryCodes(proof);
              setRecoveryCodes(res.recovery_codes);
              await done("New recovery codes made.");
            }}
            onCancel={close}
          />
        ) : null}
      </section>

      <section className="p-5 sm:p-6">
        <div className="flex flex-wrap items-center gap-2">
          <h3 className="text-sm font-semibold text-foreground-default">
            Email codes
          </h3>
          <Badge variant={status.email_enabled ? "open" : "default"}>
            {status.email_enabled ? "On" : "Off"}
          </Badge>
        </div>
        <p className="mt-0.5 text-xs text-foreground-muted">
          We email a 6-digit code to your account address each time you sign in.
        </p>

        {!status.email_available && !status.email_enabled ? (
          <p className="mt-3 text-xs text-foreground-muted">
            Not available: email is off on this server, or your address cannot
            receive mail.
          </p>
        ) : null}

        {!status.email_enabled &&
        status.email_available &&
        flow.kind === "idle" ? (
          <div className="mt-3">
            <Button
              size="md"
              variant="primary"
              onClick={() => setFlow({ kind: "email-password" })}
            >
              Turn on email codes
            </Button>
          </div>
        ) : null}

        {status.email_enabled && flow.kind === "idle" ? (
          <div className="mt-3">
            {emailRequired ? (
              <span className="text-xs text-foreground-muted">
                Required for admins
              </span>
            ) : (
              <Button
                size="md"
                variant="danger"
                onClick={() => setFlow({ kind: "email-disable" })}
              >
                Turn off
              </Button>
            )}
          </div>
        ) : null}

        {flow.kind === "email-password" ? (
          <ProofForm
            status={status}
            idPrefix="email-setup"
            submitLabel="Send code"
            busyLabel="Sending…"
            onSubmit={async (proof) => {
              const res = await api.user.emailTwoFactorSetup(proof);
              setNotice(null);
              setFlow({ kind: "email-confirm", challenge: res.challenge });
            }}
            onCancel={close}
          />
        ) : null}

        {flow.kind === "email-confirm" ? (
          <CodeForm
            idPrefix="email-confirm"
            codeLabel="Code from your email"
            codeHint="We sent a code to your account address. It lasts 10 minutes."
            submitLabel="Turn on"
            busyLabel="Checking…"
            onSubmit={async (code) => {
              try {
                await api.user.emailTwoFactorEnable({
                  challenge: flow.challenge,
                  code,
                });
              } catch (err) {
                if (err instanceof ApiError && err.status === 410) {
                  setFlow({ kind: "email-password" });
                  setNotice("That code expired. Start again to get a new one.");
                  return;
                }
                throw err;
              }
              await done("Email codes are on.");
            }}
            onCancel={close}
          />
        ) : null}

        {flow.kind === "email-disable" ? (
          <ProofForm
            status={status}
            idPrefix="email-disable"
            submitLabel="Turn off"
            busyLabel="Turning off…"
            danger
            onSubmit={async (proof) => {
              await api.user.emailTwoFactorDisable(proof);
              await done("Email codes are off.");
            }}
            onCancel={close}
          />
        ) : null}
      </section>
    </div>
  );
}
