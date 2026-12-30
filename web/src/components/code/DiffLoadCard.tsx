import { Button } from "~/components/ui";

export interface DiffLoadCardProps {
  error?: string;
  onRetry: () => void;
}

/** Stands in for `DiffViewer` while a large diff loads, or after it failed. */
export function DiffLoadCard({ error, onRetry }: DiffLoadCardProps) {
  return (
    <div className="tngl-card px-6 py-10 text-center text-sm text-foreground-subtle">
      {error ? (
        <div role="alert" className="space-y-3">
          <p className="text-foreground-danger">{error}</p>
          <Button size="sm" onClick={onRetry}>
            Retry
          </Button>
        </div>
      ) : (
        <p role="status">Loading diff...</p>
      )}
    </div>
  );
}
