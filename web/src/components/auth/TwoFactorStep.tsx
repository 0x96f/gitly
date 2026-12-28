import { useEffect, useState, type FormEvent } from "react";
import { AlertCircle } from "lucide-react";
import { Button, Input } from "~/components/ui";
import { api } from "~/lib/api";
import { ApiError } from "~/lib/api/client";
import type { TwoFactorMethod } from "~/lib/types/auth";

const METHOD_LABELS: Record<TwoFactorMethod, string> = {
  totp: "Authenticator app",
  email: "Email code",
  recovery: "Recovery code",
};

const RESEND_COOLDOWN_SECONDS = 60;

export interface TwoFactorStepProps {
  /** Challenge token. The caller keeps it in memory only. */
  challenge: string;
  methods: TwoFactorMethod[];
  /** True when the server already emailed a code. */
  emailSent?: boolean;
  /** Called after the server accepts the code and sets the session. */
  onVerified: () => void | Promise<void>;
  /** Called when the challenge is dead (HTTP 410). A 429 stays on the step. */
  onExpired: (message: string) => void;
  /** Called when the user chooses to start over. */
  onCancel: () => void;
}

/** Second sign-in step: one code input with a switcher between methods. */
export function TwoFactorStep({
  challenge,
  methods,
  emailSent = false,
  onVerified,
  onExpired,
  onCancel,
}: TwoFactorStepProps) {
  // Prefer the app, then email, then recovery.
  const firstMethod = (["totp", "email", "recovery"] as const).find((m) =>
    methods.includes(m),
  );
  const [method, setMethod] = useState<TwoFactorMethod>(firstMethod ?? "totp");
  const [code, setCode] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(
    emailSent ? "We emailed you a sign-in code." : null,
  );
  const [submitting, setSubmitting] = useState(false);
  const [sending, setSending] = useState(false);
  const [cooldown, setCooldown] = useState(
    emailSent ? RESEND_COOLDOWN_SECONDS : 0,
  );
  const [sentOnce, setSentOnce] = useState(emailSent);

  useEffect(() => {
    if (cooldown <= 0) return;
    const timer = window.setTimeout(() => setCooldown((c) => c - 1), 1000);
    return () => window.clearTimeout(timer);
  }, [cooldown]);

  const switchMethod = (next: TwoFactorMethod) => {
    setMethod(next);
    setCode("");
    setError(null);
    setNotice(null);
  };

  const handleSend = async () => {
    if (sending || cooldown > 0) return;
    setSending(true);
    setError(null);
    setNotice(null);
    try {
      await api.auth.sendTwoFactorEmail(challenge);
      setSentOnce(true);
      setCooldown(RESEND_COOLDOWN_SECONDS);
      setNotice("We emailed you a sign-in code.");
    } catch (err) {
      if (err instanceof ApiError && err.status === 410) {
        onExpired(err.message);
        return;
      }
      if (err instanceof ApiError && err.status === 429) {
        setCooldown((c) => (c > 0 ? c : RESEND_COOLDOWN_SECONDS));
        setNotice("Wait a moment before asking for another code.");
        return;
      }
      setError(
        err instanceof ApiError ? err.message : "Could not send the code.",
      );
    } finally {
      setSending(false);
    }
  };

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (submitting) return;
    const trimmed = code.trim();
    if (!trimmed) {
      setError("Enter a code.");
      return;
    }
    setError(null);
    setSubmitting(true);
    try {
      await api.auth.verifyTwoFactor({ challenge, method, code: trimmed });
      await onVerified();
    } catch (err) {
      if (err instanceof ApiError && err.status === 410) {
        onExpired(err.message);
        return;
      }
      if (err instanceof ApiError && err.status === 429) {
        // Too many failed codes. Stay on the step and keep what was typed.
        setError(err.message || "Too many attempts. Try again later.");
      } else if (err instanceof ApiError && err.status === 401) {
        setError("That code is not valid. Try again.");
        setCode("");
      } else {
        setError(
          err instanceof ApiError ? err.message : "Unable to verify the code.",
        );
      }
    } finally {
      setSubmitting(false);
    }
  };

  const isRecovery = method === "recovery";
  const hint =
    method === "totp"
      ? "Enter the 6-digit code from your authenticator app."
      : method === "email"
        ? "Enter the code we emailed you."
        : "Enter one of your recovery codes. Each code works once.";

  return (
    <div>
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
        <div>
          <label
            htmlFor="two-factor-code"
            className="mb-1.5 block text-xs font-medium text-foreground-default"
          >
            {METHOD_LABELS[method]}
          </label>
          <Input
            id="two-factor-code"
            key={method}
            type="text"
            inputMode={isRecovery ? "text" : "numeric"}
            autoComplete="one-time-code"
            autoFocus
            required
            spellCheck={false}
            value={code}
            onChange={(e) => setCode(e.target.value)}
            placeholder={isRecovery ? "abcd-efgh-ijkl-mnop" : "123456"}
            className="font-mono"
            disabled={submitting}
          />
          <p className="mt-1.5 text-xs text-foreground-muted">{hint}</p>
          {notice ? (
            <p role="status" className="mt-1.5 text-xs text-foreground-muted">
              {notice}
            </p>
          ) : null}
        </div>

        {method === "email" ? (
          <Button
            type="button"
            variant="default"
            size="sm"
            onClick={() => void handleSend()}
            disabled={sending || cooldown > 0}
          >
            {sending
              ? "Sending…"
              : cooldown > 0
                ? `Resend in ${cooldown}s`
                : sentOnce
                  ? "Resend code"
                  : "Send code"}
          </Button>
        ) : null}

        <Button
          type="submit"
          variant="primary"
          size="md"
          disabled={submitting}
          className="w-full"
        >
          {submitting ? "Verifying…" : "Verify"}
        </Button>
      </form>

      <div className="mt-4 flex flex-wrap items-center justify-between gap-2 text-xs">
        {methods.length > 1 ? (
          <div className="flex flex-wrap gap-x-3 gap-y-1">
            {methods
              .filter((m) => m !== method)
              .map((m) => (
                <button
                  key={m}
                  type="button"
                  onClick={() => switchMethod(m)}
                  className="text-foreground-info hover:underline"
                >
                  Use {METHOD_LABELS[m].toLowerCase()}
                </button>
              ))}
          </div>
        ) : (
          <span />
        )}
        <button
          type="button"
          onClick={onCancel}
          className="text-foreground-muted hover:underline"
        >
          Start over
        </button>
      </div>
    </div>
  );
}
