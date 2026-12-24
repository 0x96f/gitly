import type { InputHTMLAttributes, Ref } from "react";

export interface InputProps extends InputHTMLAttributes<HTMLInputElement> {
  error?: boolean;
  ref?: Ref<HTMLInputElement>;
}

export function Input({
  error = false,
  className = "",
  ref,
  ...props
}: InputProps) {
  return (
    <input
      ref={ref}
      className={[
        "w-full h-8 rounded-md border bg-background-default px-2.5 text-[13px] text-foreground-default",
        "placeholder:text-foreground-placeholder transition-colors",
        "focus:outline-none focus:ring-2 focus:ring-border-focus/25 focus:border-border-focus",
        "disabled:opacity-55 disabled:bg-background-subtle disabled:cursor-not-allowed",
        error
          ? "border-foreground-danger focus:border-foreground-danger focus:ring-foreground-danger/25"
          : "border-border-default",
        className,
      ]
        .filter(Boolean)
        .join(" ")}
      {...props}
    />
  );
}
