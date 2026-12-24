import {
  createContext,
  useContext,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";

interface DropdownContextValue {
  close: () => void;
}

const DropdownContext = createContext<DropdownContextValue | null>(null);

export interface DropdownProps {
  trigger: ReactNode | ((open: boolean) => ReactNode);
  children: ReactNode;
  align?: "left" | "right";
  className?: string;
  menuClassName?: string;
}

export function Dropdown({
  trigger,
  children,
  align = "right",
  className = "",
  menuClassName = "",
}: DropdownProps) {
  const [open, setOpen] = useState(false);
  const containerRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!open) return;

    const handlePointerDown = (event: MouseEvent) => {
      if (
        containerRef.current &&
        !containerRef.current.contains(event.target as Node)
      ) {
        setOpen(false);
      }
    };

    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        setOpen(false);
      }
    };

    document.addEventListener("mousedown", handlePointerDown);
    document.addEventListener("keydown", handleKeyDown);
    return () => {
      document.removeEventListener("mousedown", handlePointerDown);
      document.removeEventListener("keydown", handleKeyDown);
    };
  }, [open]);

  return (
    <DropdownContext.Provider value={{ close: () => setOpen(false) }}>
      <div
        ref={containerRef}
        className={["relative inline-flex", className]
          .filter(Boolean)
          .join(" ")}
      >
        <div
          onClick={() => setOpen((prev) => !prev)}
          aria-expanded={open}
          aria-haspopup="menu"
          className="inline-flex"
        >
          {typeof trigger === "function" ? trigger(open) : trigger}
        </div>

        {open ? (
          <div
            role="menu"
            className={[
              "tngl-card absolute top-full z-40 mt-1.5 min-w-44 py-1 shadow-lg",
              align === "right" ? "right-0" : "left-0",
              menuClassName,
            ]
              .filter(Boolean)
              .join(" ")}
          >
            {children}
          </div>
        ) : null}
      </div>
    </DropdownContext.Provider>
  );
}

export interface DropdownItemProps {
  children: ReactNode;
  icon?: ReactNode;
  onClick?: () => void;
  href?: string;
  danger?: boolean;
  active?: boolean;
  disabled?: boolean;
  className?: string;
}

export function DropdownItem({
  children,
  icon,
  onClick,
  href,
  danger = false,
  active = false,
  disabled = false,
  className = "",
}: DropdownItemProps) {
  const ctx = useContext(DropdownContext);

  const baseClass = [
    "flex w-full items-center gap-2 px-3 py-1.5 text-left text-[13px] transition-colors cursor-pointer",
    disabled ? "opacity-50 pointer-events-none" : "",
    danger
      ? "text-foreground-danger hover:bg-background-danger-subtle"
      : active
        ? "bg-background-inset text-foreground-default font-medium"
        : "text-foreground-default hover:bg-background-subtle",
    className,
  ]
    .filter(Boolean)
    .join(" ");

  if (href) {
    return (
      <a
        href={href}
        role="menuitem"
        onClick={() => {
          onClick?.();
          ctx?.close();
        }}
        className={baseClass}
      >
        {icon ? (
          <span className="shrink-0 text-foreground-muted">{icon}</span>
        ) : null}
        <span className="truncate">{children}</span>
      </a>
    );
  }

  return (
    <button
      type="button"
      role="menuitem"
      disabled={disabled}
      onClick={() => {
        onClick?.();
        ctx?.close();
      }}
      className={baseClass}
    >
      {icon ? (
        <span
          className={
            danger
              ? "shrink-0 text-foreground-danger"
              : "shrink-0 text-foreground-muted"
          }
        >
          {icon}
        </span>
      ) : null}
      <span className="truncate">{children}</span>
    </button>
  );
}

export function DropdownSeparator() {
  return <div className="my-1 h-px bg-border-default" role="separator" />;
}

export function DropdownLabel({
  children,
  className = "",
}: {
  children: ReactNode;
  className?: string;
}) {
  return (
    <div
      className={["px-3 py-1.5 text-xs text-foreground-muted", className]
        .filter(Boolean)
        .join(" ")}
    >
      {children}
    </div>
  );
}
