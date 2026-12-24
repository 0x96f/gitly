import type { Ref, TextareaHTMLAttributes } from "react";

export interface TextareaProps extends TextareaHTMLAttributes<HTMLTextAreaElement> {
  error?: boolean;
  ref?: Ref<HTMLTextAreaElement>;
}

export function Textarea({
  error = false,
  className = "",
  ref,
  ...props
}: TextareaProps) {
  return (
    <textarea
      ref={ref}
      className={[
        "w-full rounded-md border bg-background-default px-2.5 py-2 text-[13px] leading-relaxed text-foreground-default",
        "placeholder:text-foreground-placeholder transition-colors resize-y",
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
