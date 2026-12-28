import { useState, type FormEvent } from "react";
import { pageTitle } from "~/lib/instance";
import { createFileRoute, Link, redirect } from "@tanstack/react-router";
import { AlertCircle, MailCheck } from "lucide-react";
import { ThemeToggle } from "~/components/shell";
import { Button, Input } from "~/components/ui";
import { api } from "~/lib/api";
import { ApiError } from "~/lib/api/client";

export const Route = createFileRoute("/forgot-password")({
  beforeLoad: ({ context }) => {
    if (context.currentUser) {
      throw redirect({ to: "/" });
    }
  },
  head: ({ matches }) => ({
    meta: [{ title: pageTitle(matches, "Reset your password") }],
  }),
  component: ForgotPasswordPage,
});

function ForgotPasswordPage() {
  const [login, setLogin] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [sentMessage, setSentMessage] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (submitting) return;

    const trimmed = login.trim();
    if (!trimmed) {
      setError("Enter your username or email.");
      return;
    }

    setError(null);
    setSubmitting(true);
    try {
      // The reply is the same whether or not the account exists.
      const res = await api.auth.forgotPassword({ login: trimmed });
      setSentMessage(res.message);
    } catch (err) {
      setError(
        err instanceof ApiError
          ? err.message
          : "Could not send a reset link. Please try again.",
      );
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
          <h1 className="text-lg font-semibold tracking-tight text-foreground-default">
            Reset your password
          </h1>
          <p className="mt-1 text-xs text-foreground-muted">
            We will email you a one-time link to choose a new password.
          </p>
        </div>

        <div className="tngl-card p-6">
          {sentMessage ? (
            <div className="text-center">
              <div className="mx-auto inline-flex size-10 items-center justify-center rounded-full bg-background-info-subtle text-foreground-info">
                <MailCheck className="size-5" />
              </div>
              <p className="mt-3 text-[13px] text-foreground-default">
                {sentMessage}
              </p>
              <p className="mt-1.5 text-xs text-foreground-muted">
                The link expires in 1 hour and works once. If nothing arrives,
                check your spam folder or ask an administrator.
              </p>
            </div>
          ) : (
            <>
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
                    htmlFor="forgot-login"
                    className="mb-1.5 block text-xs font-medium text-foreground-default"
                  >
                    Username or email
                  </label>
                  <Input
                    id="forgot-login"
                    type="text"
                    autoComplete="username"
                    autoFocus
                    required
                    value={login}
                    onChange={(e) => setLogin(e.target.value)}
                    placeholder="you@example.com"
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
                  {submitting ? "Sending…" : "Send reset link"}
                </Button>
              </form>
            </>
          )}
        </div>

        <p className="mt-4 text-center text-xs text-foreground-subtle">
          Remembered it?{" "}
          <Link to="/login" className="text-foreground-info hover:underline">
            Sign in
          </Link>
        </p>
      </div>
    </div>
  );
}
