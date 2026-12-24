import {
  cloneElement,
  isValidElement,
  type ButtonHTMLAttributes,
  type ReactElement,
  type Ref,
} from "react";

export type ButtonVariant =
  "default" | "primary" | "emphasis" | "ghost" | "danger" | "success";
export type ButtonSize = "xs" | "sm" | "md";

const VARIANT_CLASSES: Record<ButtonVariant, string> = {
  default:
    "border border-border-default bg-background-default text-foreground-default hover:bg-background-subtle hover:border-border-strong active:bg-background-inset",
  primary:
    "border border-transparent bg-background-info-emphasis text-white hover:opacity-92 active:opacity-85",
  emphasis:
    "border border-transparent bg-background-emphasis text-foreground-on-emphasis hover:opacity-90 active:opacity-80",
  ghost:
    "border border-transparent bg-transparent text-foreground-muted hover:bg-background-inset hover:text-foreground-default active:bg-background-muted",
  danger:
    "border border-transparent bg-background-danger-emphasis text-white hover:opacity-92 active:opacity-85",
  success:
    "border border-transparent bg-background-success-emphasis text-white hover:opacity-92 active:opacity-85",
};

const SIZE_CLASSES: Record<ButtonSize, string> = {
  xs: "h-6 px-2 text-xs gap-1 rounded",
  sm: "h-7 px-2.5 text-xs gap-1.5 rounded-md",
  md: "h-8 px-3 text-[13px] gap-1.5 rounded-md",
};

export function buttonVariants({
  variant = "default",
  size = "md",
  className = "",
}: {
  variant?: ButtonVariant;
  size?: ButtonSize;
  className?: string;
} = {}): string {
  return [
    "inline-flex items-center justify-center font-medium whitespace-nowrap select-none cursor-pointer transition-colors",
    "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-focus/40 focus-visible:border-border-focus",
    "disabled:opacity-50 disabled:pointer-events-none",
    VARIANT_CLASSES[variant],
    SIZE_CLASSES[size],
    className,
  ]
    .filter(Boolean)
    .join(" ");
}

export interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: ButtonVariant;
  size?: ButtonSize;
  asChild?: boolean;
  ref?: Ref<HTMLButtonElement>;
}

export function Button({
  variant = "default",
  size = "md",
  asChild = false,
  type = "button",
  className = "",
  children,
  ref,
  ...props
}: ButtonProps) {
  const classes = buttonVariants({ variant, size, className });

  if (asChild && isValidElement(children)) {
    const child = children as ReactElement<{ className?: string }>;
    return cloneElement(child, {
      ...props,
      className: [classes, child.props.className].filter(Boolean).join(" "),
    } as Record<string, unknown>);
  }

  return (
    <button ref={ref} type={type} className={classes} {...props}>
      {children}
    </button>
  );
}
