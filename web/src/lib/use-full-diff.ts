import { useEffect, useRef, useState } from "react";

interface TruncatableDiff {
  patch_truncated: boolean;
  files_truncated: boolean;
}

interface FetchResult<T> {
  source: T;
  data?: T;
  error?: string;
}

/**
 * Loaders only ask for patches small enough for SSR. When the loader's diff
 * (`source`) came back without its patch, this fetches it in the browser
 * without a limit, once `enabled` is true.
 */
export function useFullDiff<T extends TruncatableDiff>(
  source: T | null,
  enabled: boolean,
  fetchFull: (signal: AbortSignal) => Promise<T>,
) {
  const [result, setResult] = useState<FetchResult<T> | null>(null);
  // A result only counts for the diff object it was fetched for.
  const current = result && result.source === source ? result : null;
  const needsFetch = Boolean(
    source?.patch_truncated && !source.files_truncated,
  );
  const shouldFetch = enabled && needsFetch && !current;

  // Callers pass an inline function. Keeping it in a ref stops its changing
  // identity from restarting the fetch. This effect must stay above the next.
  const fetchRef = useRef(fetchFull);
  useEffect(() => {
    fetchRef.current = fetchFull;
  });

  useEffect(() => {
    if (!shouldFetch || !source) return;
    const controller = new AbortController();
    fetchRef.current(controller.signal).then(
      (data) => {
        if (!controller.signal.aborted) setResult({ source, data });
      },
      (err: unknown) => {
        if (controller.signal.aborted) return;
        const error =
          err instanceof Error ? err.message : "Failed to load diff";
        setResult({ source, error });
      },
    );
    return () => controller.abort();
  }, [source, shouldFetch]);

  return {
    diff: current?.data ?? source,
    // Derived, so the server and the first client render both show it.
    loading: shouldFetch,
    error: current?.error,
    retry: () => setResult(null),
  };
}
