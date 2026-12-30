import { useState, type FormEvent } from "react";
import { Button, Input } from "~/components/ui";
import { api } from "~/lib/api";
import { ApiError } from "~/lib/api/client";
import type { TwoFactorStatus } from "~/lib/types/api";
import type { FactorProof } from "~/lib/types/auth";
import { ErrorBox, errorMessage, Field } from "./FormParts";
import { RESEND_COOLDOWN_SECONDS, useCooldown } from "./useCooldown";

/**
 * Asks for the password and, when a two-factor method is on, a code from it.
 * The status decides which code: an app or recovery code, or an emailed one.
 */
export function ProofForm({
  status,
  idPrefix,
  codeHint,
  submitLabel,
  busyLabel,
  danger,
  onSubmit,
  onCancel,
}: {
  status: TwoFactorStatus;
  idPrefix: string;
  codeHint?: string;
  submitLabel: string;
  busyLabel: string;
  danger?: boolean;
  onSubmit: (proof: FactorProof) => Promise<void>;
  /** Without it there is no Cancel button. */
  onCancel?: () => void;
}) {
  const mode = status.totp_enabled
    ? "totp"
    : status.email_enabled
      ? "email"
      : "password";

  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  // The step-up challenge stays in memory only.
  const [challenge, setChallenge] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [sending, setSending] = useState(false);
  const [cooldown, setCooldown] = useCooldown();

  const handleSend = async () => {
    if (sending || busy || cooldown > 0) return;
    if (!password) {
      setError("Enter your password first.");
      return;
    }
    setSending(true);
    setError(null);
    setNotice(null);
    try {
      const res = await api.user.stepUpEmail({ password });
      setChallenge(res.challenge);
      setCode("");
      setCooldown(RESEND_COOLDOWN_SECONDS);
      setNotice("We emailed you a code.");
    } catch (err) {
      setError(errorMessage(err, "Could not send the code."));
    } finally {
      setSending(false);
    }
  };

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (busy || sending) return;
    if (mode === "email" && !challenge) {
      setError("Send a code first.");
      return;
    }
    setError(null);
    setNotice(null);
    setBusy(true);
    try {
      await onSubmit({
        password,
        code: mode === "password" ? undefined : code.trim(),
        challenge: challenge ?? undefined,
      });
      // The proof is spent.
      setPassword("");
      setCode("");
      setChallenge(null);
    } catch (err) {
      if (err instanceof ApiError && err.status === 410) {
        setChallenge(null);
        setCode("");
        setCooldown(0);
      }
      setError(errorMessage(err, "Something went wrong. Try again."));
    } finally {
      setBusy(false);
    }
  };

  return (
    <form onSubmit={handleSubmit} className="mt-4 max-w-sm space-y-3">
      {error ? <ErrorBox message={error} /> : null}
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
      {mode !== "password" ? (
        <Field
          id={`${idPrefix}-code`}
          label={
            mode === "totp"
              ? "Code from your app, or a recovery code"
              : "Code from your email"
          }
        >
          <Input
            id={`${idPrefix}-code`}
            type="text"
            inputMode={mode === "email" ? "numeric" : "text"}
            autoComplete="one-time-code"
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
          {notice ? (
            <p role="status" className="mt-1 text-xs text-foreground-muted">
              {notice}
            </p>
          ) : null}
          {mode === "email" ? (
            <>
              {status.email_available ? (
                <Button
                  type="button"
                  variant="default"
                  size="sm"
                  className="mt-2"
                  onClick={() => void handleSend()}
                  disabled={busy || sending || cooldown > 0}
                >
                  {sending
                    ? "Sending…"
                    : cooldown > 0
                      ? `Resend in ${cooldown}s`
                      : challenge
                        ? "Resend code"
                        : "Send code"}
                </Button>
              ) : null}
              <p className="mt-1.5 text-xs text-foreground-muted">
                {status.required ? (
                  <>
                    Can't get the code? Ask whoever runs the server to run{" "}
                    <code className="font-mono">gitly admin set-email</code> for
                    your account.
                  </>
                ) : (
                  "Can't get the code? Ask your admin to reset your two-factor sign-in."
                )}
              </p>
            </>
          ) : null}
        </Field>
      ) : null}
      <div className="flex items-center gap-2">
        <Button
          type="submit"
          variant={danger ? "danger" : "primary"}
          size="md"
          disabled={busy || sending}
        >
          {busy ? busyLabel : submitLabel}
        </Button>
        {onCancel ? (
          <Button
            type="button"
            variant="default"
            size="md"
            onClick={onCancel}
            disabled={busy}
          >
            Cancel
          </Button>
        ) : null}
      </div>
    </form>
  );
}
