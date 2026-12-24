import type { HTMLAttributes, ReactNode } from "react";
import { X } from "lucide-react";

export type BadgeVariant =
  "default" | "open" | "closed" | "merged" | "info" | "warning" | "danger";

const BADGE_VARIANTS: Record<BadgeVariant, string> = {
  default: "border-border-default bg-background-inset text-foreground-muted",
  open: "border-foreground-success/25 bg-background-success-subtle text-foreground-success",
  closed:
    "border-foreground-danger/25 bg-background-danger-subtle text-foreground-danger",
  merged:
    "border-foreground-pull-branch/25 bg-background-info-subtle text-foreground-pull-branch",
  info: "border-foreground-info/25 bg-background-info-subtle text-foreground-info",
  warning:
    "border-foreground-warning/25 bg-background-warning-subtle text-foreground-warning",
  danger:
    "border-foreground-danger/25 bg-background-danger-subtle text-foreground-danger",
};

export interface BadgeProps extends HTMLAttributes<HTMLSpanElement> {
  variant?: BadgeVariant;
  children: ReactNode;
}

export function Badge({
  variant = "default",
  className = "",
  children,
  ...props
}: BadgeProps) {
  return (
    <span
      className={[
        "inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] font-medium leading-4 whitespace-nowrap",
        BADGE_VARIANTS[variant],
        className,
      ]
        .filter(Boolean)
        .join(" ")}
      {...props}
    >
      {children}
    </span>
  );
}

function normalizeHex(color: string): string {
  const cleaned = color.trim().replace(/^#/, "");
  if (/^[0-9a-fA-F]{6}$/.test(cleaned)) {
    return cleaned.toLowerCase();
  }
  if (/^[0-9a-fA-F]{3}$/.test(cleaned)) {
    return cleaned
      .toLowerCase()
      .split("")
      .map((c) => c + c)
      .join("");
  }
  return "6e6e6e";
}

function hexToRgb(hex: string): { r: number; g: number; b: number } {
  const n = parseInt(hex, 16);
  return {
    r: (n >> 16) & 255,
    g: (n >> 8) & 255,
    b: n & 255,
  };
}

export interface LabelChipProps {
  name: string;
  color: string;
  description?: string;
  size?: "sm" | "md";
  onRemove?: () => void;
  onClick?: () => void;
  className?: string;
}

export function LabelChip({
  name,
  color,
  description,
  size = "sm",
  onRemove,
  onClick,
  className = "",
}: LabelChipProps) {
  const hex = normalizeHex(color);
  const { r, g, b } = hexToRgb(hex);

  const style = {
    backgroundColor: `rgba(${r}, ${g}, ${b}, 0.14)`,
    borderColor: `rgba(${r}, ${g}, ${b}, 0.35)`,
  };

  const sizeClass =
    size === "md" ? "px-2.5 py-0.5 text-xs" : "px-2 py-0.5 text-[11px]";
  const Tag = onClick ? "button" : "span";

  return (
    <Tag
      type={onClick ? "button" : undefined}
      onClick={onClick}
      title={description || name}
      style={style}
      className={[
        "inline-flex items-center gap-1.5 rounded-full border font-medium leading-4 text-foreground-default whitespace-nowrap",
        onClick ? "cursor-pointer hover:opacity-85 transition-opacity" : "",
        sizeClass,
        className,
      ]
        .filter(Boolean)
        .join(" ")}
    >
      <span
        className="size-2 shrink-0 rounded-full"
        style={{ backgroundColor: `#${hex}` }}
        aria-hidden="true"
      />
      <span>{name}</span>
      {onRemove ? (
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation();
            onRemove();
          }}
          aria-label={`Remove ${name} label`}
          className="-mr-0.5 inline-flex size-3.5 items-center justify-center rounded-full text-foreground-muted hover:bg-black/10 dark:hover:bg-white/15 hover:text-foreground-default cursor-pointer"
        >
          <X className="size-2.5" />
        </button>
      ) : null}
    </Tag>
  );
}
