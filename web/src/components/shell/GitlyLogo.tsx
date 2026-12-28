export interface GitlyLogoProps {
  className?: string;
  "aria-hidden"?: boolean;
  /** Accessible name when not hidden. Defaults to "Gitly". */
  label?: string;
}

export function GitlyLogo({
  className = "h-4 w-auto",
  "aria-hidden": ariaHidden = true,
  label = "Gitly",
}: GitlyLogoProps) {
  return (
    <svg
      width={29}
      height={16}
      viewBox="0 0 82 46"
      fill="none"
      aria-hidden={ariaHidden}
      role={ariaHidden ? undefined : "img"}
      aria-label={ariaHidden ? undefined : label}
      className={["shrink-0 text-foreground-default", className]
        .filter(Boolean)
        .join(" ")}
    >
      <g fill="currentColor">
        {/* Row 1: Anvil face & horn */}
        <rect x="0" y="0" width="10" height="10" rx="1.5" fill="#ff7272" />
        <rect x="12" y="0" width="10" height="10" rx="1.5" />
        <rect x="24" y="0" width="10" height="10" rx="1.5" />
        <rect x="36" y="0" width="10" height="10" rx="1.5" />
        <rect x="48" y="0" width="10" height="10" rx="1.5" />
        <rect x="60" y="0" width="10" height="10" rx="1.5" />
        <rect x="72" y="0" width="10" height="10" rx="1.5" fill="#ffca58" />

        {/* Row 2: Upper body */}
        <rect x="24" y="12" width="10" height="10" rx="1.5" />
        <rect x="36" y="12" width="10" height="10" rx="1.5" />
        <rect x="48" y="12" width="10" height="10" rx="1.5" />
        <rect x="60" y="12" width="10" height="10" rx="1.5" />

        {/* Row 3: Waist */}
        <rect x="36" y="24" width="10" height="10" rx="1.5" />
        <rect x="48" y="24" width="10" height="10" rx="1.5" />

        {/* Row 4: Base */}
        <rect x="24" y="36" width="10" height="10" rx="1.5" fill="#bcdf59" />
        <rect x="36" y="36" width="10" height="10" rx="1.5" />
        <rect x="48" y="36" width="10" height="10" rx="1.5" />
        <rect x="60" y="36" width="10" height="10" rx="1.5" fill="#49cae4" />
      </g>
    </svg>
  );
}
