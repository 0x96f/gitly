import type { HTMLAttributes, ReactNode } from "react";

export interface PageContainerProps extends HTMLAttributes<HTMLDivElement> {
  wide?: boolean;
  flush?: boolean;
  children: ReactNode;
}

export function PageContainer({
  wide = false,
  flush = false,
  className = "",
  children,
  ...props
}: PageContainerProps) {
  return (
    <div
      className={[
        "mx-auto w-full px-4",
        wide ? "max-w-[84rem]" : "max-w-[64rem]",
        flush ? "" : "py-6",
        className,
      ]
        .filter(Boolean)
        .join(" ")}
      {...props}
    >
      {children}
    </div>
  );
}
