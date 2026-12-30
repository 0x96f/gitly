import type { ReactNode } from "react";
import { AlertCircle } from "lucide-react";
import { ApiError } from "~/lib/api/client";

export function errorMessage(err: unknown, fallback: string): string {
  return err instanceof ApiError ? err.message : fallback;
}

export function ErrorBox({ message }: { message: string }) {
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

export function Field({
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
