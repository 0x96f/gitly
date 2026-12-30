import { useEffect, useState } from "react";

export const RESEND_COOLDOWN_SECONDS = 60;

/** Seconds left before another code may be sent. Counts down to zero. */
export function useCooldown(initial = 0) {
  const [cooldown, setCooldown] = useState(initial);

  useEffect(() => {
    if (cooldown <= 0) return;
    const timer = window.setTimeout(() => setCooldown((c) => c - 1), 1000);
    return () => window.clearTimeout(timer);
  }, [cooldown]);

  return [cooldown, setCooldown] as const;
}
