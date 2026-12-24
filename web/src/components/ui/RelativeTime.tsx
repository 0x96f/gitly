import { useEffect, useState } from "react";

const MONTHS = [
  "Jan",
  "Feb",
  "Mar",
  "Apr",
  "May",
  "Jun",
  "Jul",
  "Aug",
  "Sep",
  "Oct",
  "Nov",
  "Dec",
];

function formatAbsoluteUtc(date: Date): string {
  const year = date.getUTCFullYear();
  const month = MONTHS[date.getUTCMonth()];
  const day = date.getUTCDate();
  return `${month} ${day}, ${year}`;
}

function formatFullTitle(date: Date): string {
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${formatAbsoluteUtc(date)} ${pad(date.getUTCHours())}:${pad(date.getUTCMinutes())} UTC`;
}

export function formatRelativeTime(
  isoDate: string,
  nowMs: number = Date.now(),
): string {
  const parsed = new Date(isoDate);
  if (Number.isNaN(parsed.getTime())) {
    return isoDate;
  }

  const diffSec = Math.floor((nowMs - parsed.getTime()) / 1000);

  if (diffSec < 0) {
    return formatAbsoluteUtc(parsed);
  }
  if (diffSec < 45) {
    return "just now";
  }
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) {
    return `${diffMin}m ago`;
  }
  const diffHr = Math.floor(diffMin / 60);
  if (diffHr < 24) {
    return `${diffHr}h ago`;
  }
  const diffDay = Math.floor(diffHr / 24);
  if (diffDay < 30) {
    return `${diffDay}d ago`;
  }
  const diffMonth = Math.floor(diffDay / 30);
  if (diffMonth < 12) {
    return `${diffMonth}mo ago`;
  }
  return formatAbsoluteUtc(parsed);
}

export interface RelativeTimeProps {
  date: string | null | undefined;
  className?: string;
  fallback?: string;
}

export function RelativeTime({
  date,
  className = "",
  fallback = "—",
}: RelativeTimeProps) {
  const parsed = date ? new Date(date) : null;
  const isValid = parsed !== null && !Number.isNaN(parsed.getTime());
  const staticLabel = isValid && parsed ? formatAbsoluteUtc(parsed) : fallback;
  const [label, setLabel] = useState<string>(staticLabel);

  useEffect(() => {
    if (!date || !isValid) return;
    const update = () => setLabel(formatRelativeTime(date));
    update();
    const id = window.setInterval(update, 60_000);
    return () => window.clearInterval(id);
  }, [date, isValid]);

  if (!date || !isValid || !parsed) {
    return <span className={className}>{fallback}</span>;
  }

  return (
    <time
      dateTime={parsed.toISOString()}
      title={formatFullTitle(parsed)}
      suppressHydrationWarning
      className={className}
    >
      {label}
    </time>
  );
}
