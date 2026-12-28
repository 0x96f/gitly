import {
  createContext,
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type CSSProperties,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";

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
  /**
   * Render the menu in a portal on `document.body` with fixed positioning.
   * Use this when the dropdown sits inside a container with `overflow`
   * set (for example a scrollable table), which would otherwise clip it.
   */
  portal?: boolean;
}

export function Dropdown({
  trigger,
  children,
  align = "right",
  className = "",
  menuClassName = "",
  portal = false,
}: DropdownProps) {
  const [open, setOpen] = useState(false);
  const [menuStyle, setMenuStyle] = useState<CSSProperties | null>(null);
  const containerRef = useRef<HTMLDivElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);

  // In portal mode, place the menu under the trigger using viewport
  // coordinates. Recompute on scroll and resize so it follows the trigger.
  useLayoutEffect(() => {
    if (!open || !portal) {
      setMenuStyle(null);
      return;
    }

    const updatePosition = () => {
      const rect = containerRef.current?.getBoundingClientRect();
      if (!rect) return;
      setMenuStyle(
        align === "right"
          ? { top: rect.bottom, right: window.innerWidth - rect.right }
          : { top: rect.bottom, left: rect.left },
      );
    };

    updatePosition();
    window.addEventListener("resize", updatePosition);
    // Capture phase catches scrolls in any ancestor, not just the window.
    window.addEventListener("scroll", updatePosition, true);
    return () => {
      window.removeEventListener("resize", updatePosition);
      window.removeEventListener("scroll", updatePosition, true);
    };
  }, [open, portal, align]);

  useEffect(() => {
    if (!open) return;

    const handlePointerDown = (event: MouseEvent) => {
      const target = event.target as Node;
      // The portaled menu is outside containerRef in the DOM, so check both.
      if (
        containerRef.current?.contains(target) ||
        menuRef.current?.contains(target)
      ) {
        return;
      }
      setOpen(false);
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

        {open && !portal ? (
          <div
            ref={menuRef}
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

        {open && portal && menuStyle
          ? createPortal(
              <div
                ref={menuRef}
                role="menu"
                style={menuStyle}
                className={[
                  "tngl-card fixed z-40 mt-1.5 min-w-44 py-1 shadow-lg",
                  menuClassName,
                ]
                  .filter(Boolean)
                  .join(" ")}
              >
                {children}
              </div>,
              document.body,
            )
          : null}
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
