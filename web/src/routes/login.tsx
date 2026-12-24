import { useState, type FormEvent } from "react";
import {
  createFileRoute,
  Link,
  redirect,
  useRouter,
} from "@tanstack/react-router";
import { AlertCircle } from "lucide-react";
import { TwoFactorStep } from "~/components/auth";
import { ThemeToggle } from "~/components/shell";
import { Button, Input } from "~/components/ui";
import { api, ApiError } from "~/lib/api";
import type { TwoFactorChallengeReply } from "~/lib/types";

interface LoginSearch {
  return_url?: string;
}

export function sanitizeReturnUrl(value: unknown): string {
  if (typeof value !== "string") return "/";
  const trimmed = value.trim();
  if (
    !trimmed.startsWith("/") ||
    trimmed.startsWith("//") ||
    trimmed.includes("\\") ||
    /[\u0000-\u001f\u007f]/.test(trimmed)
  ) {
    return "/";
  }
  return trimmed;
}

export const Route = createFileRoute("/login")({
  validateSearch: (search: Record<string, unknown>): LoginSearch => ({
    return_url:
      typeof search.return_url === "string" && search.return_url.length > 0
        ? search.return_url
        : undefined,
  }),
  beforeLoad: ({ context, search }) => {
    if (context.currentUser) {
      const target = sanitizeReturnUrl(search.return_url);
      if (target === "/") {
        throw redirect({ to: "/" });
      }
      throw redirect({ href: target });
    }
  },
  head: () => ({
    meta: [{ title: "Sign in — Gitly" }],
  }),
  component: LoginPage,
});

function GitlyLogoMark() {
  return (
    <svg
      width="28"
      height="28"
      viewBox="0 0 24 24"
      fill="none"
      aria-hidden="true"
      className="text-foreground-default"
    >
      <circle
        cx="7"
        cy="6.5"
        r="2.25"
        stroke="currentColor"
        strokeWidth="1.9"
      />
      <circle
        cx="7"
        cy="17.5"
        r="2.25"
        stroke="currentColor"
        strokeWidth="1.9"
      />
      <circle
        cx="17"
        cy="10.5"
        r="2.25"
        stroke="currentColor"
        strokeWidth="1.9"
      />
      <path
        d="M7 8.75V15.25M17 12.75C17 15.6 14.7 17.5 11.75 17.5H9.25"
        stroke="currentColor"
        strokeWidth="1.9"
        strokeLinecap="round"
      />
    </svg>
  );
}

function LoginPage() {
  const { return_url } = Route.useSearch();
  const router = useRouter();

  const [identifier, setIdentifier] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  // The challenge stays in memory only. It is never stored or put in the URL.
  const [challenge, setChallenge] = useState<TwoFactorChallengeReply | null>(
    null,
  );

  const finishLogin = async () => {
    const target = sanitizeReturnUrl(return_url);
    await router.invalidate();
    if (
      typeof window !== "undefined" &&
      window.location.pathname === "/login"
    ) {
      router.history.push(target);
    }
  };

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (submitting) return;

    const trimmedId = identifier.trim();
    if (!trimmedId || !password) {
      setError("Please enter both your username or email and your password.");
      return;
    }

    setError(null);
    setSubmitting(true);

    try {
      const reply = await api.auth.login({ identifier: trimmedId, password });
      if ("two_factor_required" in reply) {
        setPassword("");
        setChallenge(reply);
        return;
      }
      await finishLogin();
    } catch (err) {
      if (err instanceof ApiError) {
        setError(err.message);
      } else {
        setError("Unable to sign in right now. Please try again.");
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
            <GitlyLogoMark />
          </div>
          <h1 className="mt-3.5 text-lg font-semibold tracking-tight text-foreground-default">
            {challenge ? "Two-factor authentication" : "Sign in to Gitly"}
          </h1>
          <p className="mt-1 text-xs text-foreground-muted">
            {challenge
              ? "Confirm it is you to finish signing in"
              : "Self-hosted git server and code collaboration"}
          </p>
        </div>

        <div className="tngl-card p-6">
          {challenge ? (
            <TwoFactorStep
              challenge={challenge.challenge}
              methods={challenge.methods}
              emailSent={challenge.email_sent}
              onVerified={finishLogin}
              onExpired={(message) => {
                setChallenge(null);
                setError(message);
              }}
              onCancel={() => {
                setChallenge(null);
                setError(null);
              }}
            />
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
                    htmlFor="login-identifier"
                    className="mb-1.5 block text-xs font-medium text-foreground-default"
                  >
                    Username or email
                  </label>
                  <Input
                    id="login-identifier"
                    type="text"
                    autoComplete="username"
                    autoFocus
                    required
                    value={identifier}
                    onChange={(e) => setIdentifier(e.target.value)}
                    placeholder="you@example.com"
                    disabled={submitting}
                  />
                </div>

                <div>
                  <div className="mb-1.5 flex items-center justify-between">
                    <label
                      htmlFor="login-password"
                      className="block text-xs font-medium text-foreground-default"
                    >
                      Password
                    </label>
                    <Link
                      to="/forgot-password"
                      className="text-xs text-foreground-info hover:underline"
                    >
                      Forgot password?
                    </Link>
                  </div>
                  <Input
                    id="login-password"
                    type="password"
                    autoComplete="current-password"
                    required
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    placeholder="••••••••"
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
                  {submitting ? "Signing in…" : "Sign in"}
                </Button>
              </form>
            </>
          )}
        </div>

        <p className="mt-4 text-center text-xs text-foreground-subtle">
          Accounts are created by an administrator.
        </p>
      </div>
    </div>
  );
}
