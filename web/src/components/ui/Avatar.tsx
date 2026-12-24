import { useEffect, useState } from "react";

export type AvatarSize = "xs" | "sm" | "md" | "lg" | "xl" | "xxl";

const SIZE_CLASSES: Record<AvatarSize, string> = {
  xs: "size-4 text-[9px]",
  sm: "size-5 text-[10px]",
  md: "size-6 text-[11px]",
  lg: "size-8 text-xs",
  xl: "size-12 text-base",
  xxl: "size-24 md:size-32 text-4xl",
};

const AVATAR_PALETTES = [
  "bg-indigo-100 text-indigo-800 dark:bg-indigo-950/90 dark:text-indigo-200",
  "bg-teal-100 text-teal-800 dark:bg-teal-950/90 dark:text-teal-200",
  "bg-amber-100 text-amber-800 dark:bg-amber-950/90 dark:text-amber-200",
  "bg-rose-100 text-rose-800 dark:bg-rose-950/90 dark:text-rose-200",
  "bg-emerald-100 text-emerald-800 dark:bg-emerald-950/90 dark:text-emerald-200",
  "bg-violet-100 text-violet-800 dark:bg-violet-950/90 dark:text-violet-200",
  "bg-sky-100 text-sky-800 dark:bg-sky-950/90 dark:text-sky-200",
  "bg-orange-100 text-orange-800 dark:bg-orange-950/90 dark:text-orange-200",
] as const;

function hashString(input: string): number {
  let hash = 0;
  for (let i = 0; i < input.length; i++) {
    hash = (hash * 31 + input.charCodeAt(i)) | 0;
  }
  return Math.abs(hash);
}

function computeInitials(name?: string, username?: string): string {
  const source = (name || username || "?").trim();
  if (!source) return "?";
  const parts = source.split(/[\s._-]+/).filter(Boolean);
  if (parts.length >= 2) {
    return (parts[0][0] + parts[1][0]).toUpperCase();
  }
  return source.slice(0, 2).toUpperCase();
}

export interface AvatarProps {
  username?: string;
  name?: string;
  size?: AvatarSize;
  className?: string;
  /** Image URL. Falls back to initials if unset or it fails to load. */
  src?: string;
  title?: string;
}

export function Avatar({
  username,
  name,
  size = "md",
  className = "",
  title,
  src,
}: AvatarProps) {
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    setFailed(false);
  }, [src]);
  const seed = (username || name || "gitly").toLowerCase();
  const palette = AVATAR_PALETTES[hashString(seed) % AVATAR_PALETTES.length];
  const initials = computeInitials(name, username);
  const label = title || name || username || "User";

  return (
    <span
      title={label}
      aria-label={label}
      className={[
        "inline-flex shrink-0 items-center justify-center rounded-full font-semibold uppercase select-none",
        "ring-1 ring-inset ring-black/10 dark:ring-white/15",
        SIZE_CLASSES[size],
        palette,
        className,
      ]
        .filter(Boolean)
        .join(" ")}
    >
      {src && !failed ? (
        <img
          src={src}
          alt={label}
          onError={() => setFailed(true)}
          className="size-full rounded-full object-cover"
        />
      ) : (
        initials
      )}
    </span>
  );
}
