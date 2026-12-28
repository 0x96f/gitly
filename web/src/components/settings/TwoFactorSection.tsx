import {
  useCallback,
  useEffect,
  useState,
  type FormEvent,
  type ReactNode,
} from "react";
import { AlertCircle, Check, Copy, Download } from "lucide-react";
import { Badge, Button, Input } from "~/components/ui";
import { api } from "~/lib/api";
import { ApiError } from "~/lib/api/client";
import type { TOTPSetup, TwoFactorStatus } from "~/lib/types/api";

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

function errorMessage(err: unknown, fallback: string): string {
  return err instanceof ApiError ? err.message : fallback;
}

function ErrorBox({ message }: { message: string }) {
  return (
    <div
      role="alert"
      className="flex items-start gap-2 rounded-md border border-foreground-danger/25 bg-background-danger-subtle px-3 py-2 text-xs text-foreground-danger"
    >
      <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
      <span>{message}</span>
    </div>
  );
}

function Field({
  id,
  label,
  children,
}: {
  id: string;
  label: string;
  children: ReactNode;
}) {
  return (
    <div>
      <label
        htmlFor={id}
        className="mb-1.5 block text-xs font-medium text-foreground-default"
      >
        {label}
      </label>
      {children}
    </div>
  );
}

/** A small form with optional password and code fields. */
function CodeForm({
  idPrefix,
  needPassword,
  needCode,
  codeLabel,
  codeHint,
  submitLabel,
  busyLabel,
  danger,
  onSubmit,
  onCancel,
}: {
  idPrefix: string;
  needPassword: boolean;
  needCode: boolean;
  codeLabel?: string;
  codeHint?: string;
  submitLabel: string;
  busyLabel: string;
  danger?: boolean;
  onSubmit: (values: { password: string; code: string }) => Promise<void>;
  onCancel: () => void;
}) {
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (busy) return;
    setError(null);
    setBusy(true);
    try {
      await onSubmit({ password, code: code.trim() });
    } catch (err) {
      setError(errorMessage(err, "Something went wrong. Try again."));
      setBusy(false);
    }
  };

  return (
    <form onSubmit={handleSubmit} className="mt-4 max-w-sm space-y-3">
      {error ? <ErrorBox message={error} /> : null}
      {needPassword ? (
        <Field id={`${idPrefix}-password`} label="Current password">
          <Input
            id={`${idPrefix}-password`}
            type="password"
            autoComplete="current-password"
            autoFocus
            required
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            disabled={busy}
          />
        </Field>
      ) : null}
      {needCode ? (
        <Field id={`${idPrefix}-code`} label={codeLabel ?? "Code"}>
          <Input
            id={`${idPrefix}-code`}
            type="text"
            inputMode="numeric"
            autoComplete="one-time-code"
            autoFocus={!needPassword}
            required
            spellCheck={false}
            className="font-mono"
            value={code}
            onChange={(e) => setCode(e.target.value)}
            disabled={busy}
          />
          {codeHint ? (
            <p className="mt-1 text-xs text-foreground-muted">{codeHint}</p>
          ) : null}
        </Field>
      ) : null}
      <div className="flex items-center gap-2">
        <Button
          type="submit"
          variant={danger ? "danger" : "primary"}
          size="md"
          disabled={busy}
        >
          {busy ? busyLabel : submitLabel}
        </Button>
        <Button
          type="button"
          variant="default"
          size="md"
          onClick={onCancel}
          disabled={busy}
        >
          Cancel
        </Button>
      </div>
    </form>
  );
}

function RecoveryCodesPanel({
  codes,
  onDone,
}: {
  codes: string[];
  onDone: () => void;
}) {
  const [copied, setCopied] = useState(false);
  const text = codes.join("\n") + "\n";

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 2000);
    } catch {
      // Clipboard can be blocked. The codes are still selectable on screen.
    }
  };

  const download = () => {
    const url = URL.createObjectURL(new Blob([text], { type: "text/plain" }));
    const link = document.createElement("a");
    link.href = url;
    link.download = "gitly-recovery-codes.txt";
    link.click();
    URL.revokeObjectURL(url);
  };

  return (
    <div className="mt-4 rounded-md border border-foreground-warning/35 bg-background-warning-subtle p-4">
      <div className="text-xs font-semibold text-foreground-default">
        Save these recovery codes now
      </div>
      <p className="mt-1 text-xs text-foreground-muted">
        We show them only once. Each code works one time if you lose your
        authenticator app. Store them somewhere safe.
      </p>
      <ul className="mt-3 grid grid-cols-1 gap-1 font-mono text-xs text-foreground-default select-all sm:grid-cols-2">
        {codes.map((c) => (
          <li key={c}>{c}</li>
        ))}
      </ul>
      <div className="mt-3 flex flex-wrap items-center gap-2">
        <Button size="sm" variant="default" onClick={() => void copy()}>
          {copied ? (
            <>
              <Check className="size-3.5 text-foreground-success" />
              <span>Copied</span>
            </>
          ) : (
            <>
              <Copy className="size-3.5" />
              <span>Copy</span>
            </>
          )}
        </Button>
        <Button size="sm" variant="default" onClick={download}>
          <Download className="size-3.5" />
          <span>Download .txt</span>
        </Button>
        <Button size="sm" variant="primary" onClick={onDone}>
          I have saved them
        </Button>
      </div>
    </div>
  );
}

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
          <CodeForm
            idPrefix="totp-setup"
            needPassword
            needCode={false}
            submitLabel="Continue"
            busyLabel="Checking…"
            onSubmit={async ({ password }) => {
              const setup = await api.user.totpSetup({ password });
              setNotice(null);
              setFlow({ kind: "totp-confirm", setup });
            }}
            onCancel={close}
          />
        ) : null}

        {flow.kind === "totp-confirm" ? (
          <div className="mt-4">
            <p className="text-xs text-foreground-muted">
              Scan this QR code with your app, or type the key by hand. Then
              enter the code the app shows.
            </p>
            <img
              src={flow.setup.qr_code}
              alt="QR code for your authenticator app"
              width={176}
              height={176}
              className="mt-3 rounded-md border border-border-default bg-white p-2"
            />
            <p className="mt-3 text-xs text-foreground-muted">
              Key for manual entry
            </p>
            <code className="mt-1 block max-w-full overflow-x-auto rounded border border-border-default bg-background-default px-2.5 py-1.5 font-mono text-xs text-foreground-default select-all">
              {flow.setup.secret}
            </code>
            <CodeForm
              idPrefix="totp-confirm"
              needPassword={false}
              needCode
              codeLabel="Code from your app"
              submitLabel="Turn on"
              busyLabel="Checking…"
              onSubmit={async ({ code }) => {
                const res = await api.user.totpEnable({ code });
                setRecoveryCodes(res.recovery_codes);
                await done("Authenticator app is on.");
              }}
              onCancel={close}
            />
          </div>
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
            <Button
              size="md"
              variant="danger"
              onClick={() => setFlow({ kind: "totp-disable" })}
              disabled={!status.totp_available}
            >
              Turn off
            </Button>
          </div>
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
          <CodeForm
            idPrefix="totp-disable"
            needPassword
            needCode
            codeLabel="Code from your app, or a recovery code"
            submitLabel="Turn off"
            busyLabel="Turning off…"
            danger
            onSubmit={async ({ password, code }) => {
              await api.user.totpDisable({ password, code });
              await done("Authenticator app is off.");
            }}
            onCancel={close}
          />
        ) : null}

        {flow.kind === "regenerate" ? (
          <CodeForm
            idPrefix="recovery"
            needPassword
            needCode
            codeLabel="Code from your app, or a recovery code"
            codeHint="Your old recovery codes stop working."
            submitLabel="Make new codes"
            busyLabel="Working…"
            onSubmit={async ({ password, code }) => {
              const res = await api.user.regenerateRecoveryCodes({
                password,
                code,
              });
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
            <Button
              size="md"
              variant="danger"
              onClick={() => setFlow({ kind: "email-disable" })}
            >
              Turn off
            </Button>
          </div>
        ) : null}

        {flow.kind === "email-password" ? (
          <CodeForm
            idPrefix="email-setup"
            needPassword
            needCode={false}
            submitLabel="Send code"
            busyLabel="Sending…"
            onSubmit={async ({ password }) => {
              const res = await api.user.emailTwoFactorSetup({ password });
              setNotice(null);
              setFlow({ kind: "email-confirm", challenge: res.challenge });
            }}
            onCancel={close}
          />
        ) : null}

        {flow.kind === "email-confirm" ? (
          <CodeForm
            idPrefix="email-confirm"
            needPassword={false}
            needCode
            codeLabel="Code from your email"
            codeHint="We sent a code to your account address. It lasts 10 minutes."
            submitLabel="Turn on"
            busyLabel="Checking…"
            onSubmit={async ({ code }) => {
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
          <CodeForm
            idPrefix="email-disable"
            needPassword
            needCode={false}
            submitLabel="Turn off"
            busyLabel="Turning off…"
            danger
            onSubmit={async ({ password }) => {
              await api.user.emailTwoFactorDisable({ password });
              await done("Email codes are off.");
            }}
            onCancel={close}
          />
        ) : null}
      </section>
    </div>
  );
}
