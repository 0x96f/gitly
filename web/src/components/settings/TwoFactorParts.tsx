import { useState, type FormEvent } from "react";
import { Check, Copy, Download } from "lucide-react";
import { ErrorBox, errorMessage, Field } from "~/components/auth";
import { Button, Input } from "~/components/ui";
import { api } from "~/lib/api";
import type { TOTPSetup } from "~/lib/types/api";

/** A small form with one code field. */
export function CodeForm({
  idPrefix,
  codeLabel,
  codeHint,
  submitLabel,
  busyLabel,
  onSubmit,
  onCancel,
}: {
  idPrefix: string;
  codeLabel: string;
  codeHint?: string;
  submitLabel: string;
  busyLabel: string;
  onSubmit: (code: string) => Promise<void>;
  onCancel: () => void;
}) {
  const [code, setCode] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (busy) return;
    setError(null);
    setBusy(true);
    try {
      await onSubmit(code.trim());
    } catch (err) {
      setError(errorMessage(err, "Something went wrong. Try again."));
      setBusy(false);
    }
  };

  return (
    <form onSubmit={handleSubmit} className="mt-4 max-w-sm space-y-3">
      {error ? <ErrorBox message={error} /> : null}
      <Field id={`${idPrefix}-code`} label={codeLabel}>
        <Input
          id={`${idPrefix}-code`}
          type="text"
          inputMode="numeric"
          autoComplete="one-time-code"
          autoFocus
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
      <div className="flex items-center gap-2">
        <Button type="submit" variant="primary" size="md" disabled={busy}>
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

/** Shows the QR code and key, then turns the app on with its first code. */
export function TotpConfirm({
  setup,
  onEnabled,
  onCancel,
}: {
  setup: TOTPSetup;
  onEnabled: (recoveryCodes: string[]) => void | Promise<void>;
  onCancel: () => void;
}) {
  return (
    <div className="mt-4">
      <p className="text-xs text-foreground-muted">
        Scan this QR code with your app, or type the key by hand. Then enter the
        code the app shows.
      </p>
      <img
        src={setup.qr_code}
        alt="QR code for your authenticator app"
        width={176}
        height={176}
        className="mt-3 rounded-md border border-border-default bg-white p-2"
      />
      <p className="mt-3 text-xs text-foreground-muted">Key for manual entry</p>
      <code className="mt-1 block max-w-full overflow-x-auto rounded border border-border-default bg-background-default px-2.5 py-1.5 font-mono text-xs text-foreground-default select-all">
        {setup.secret}
      </code>
      <CodeForm
        idPrefix="totp-confirm"
        codeLabel="Code from your app"
        submitLabel="Turn on"
        busyLabel="Checking…"
        onSubmit={async (code) => {
          const res = await api.user.totpEnable({ code });
          await onEnabled(res.recovery_codes);
        }}
        onCancel={onCancel}
      />
    </div>
  );
}

export function RecoveryCodesPanel({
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
