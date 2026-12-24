import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type MouseEvent,
  type ReactNode,
} from "react";
import { useRouter } from "@tanstack/react-router";
import {
  ChevronDown,
  LogOut,
  Menu,
  Plus,
  Settings,
  Shield,
  User as UserIcon,
  X,
} from "lucide-react";
import { api } from "~/lib/api";
import type { User } from "~/lib/types";
import { Avatar } from "~/components/ui/Avatar";
import { buttonVariants } from "~/components/ui/Button";
import {
  Dropdown,
  DropdownItem,
  DropdownLabel,
  DropdownSeparator,
} from "~/components/ui/Dropdown";
import { ThemeToggle } from "./ThemeToggle";

function GitlyMark() {
  return (
    <svg
      width="20"
      height="20"
      viewBox="0 0 24 24"
      fill="none"
      aria-hidden="true"
      className="shrink-0 text-foreground-default"
    >
      <circle
        cx="7"
        cy="6.5"
        r="2.25"
        stroke="currentColor"
        strokeWidth="1.9"
      />
      <circle
        cx="7"
        cy="17.5"
        r="2.25"
        stroke="currentColor"
        strokeWidth="1.9"
      />
      <circle
        cx="17"
        cy="10.5"
        r="2.25"
        stroke="currentColor"
        strokeWidth="1.9"
      />
      <path
        d="M7 8.75V15.25M17 12.75C17 15.6 14.7 17.5 11.75 17.5H9.25"
        stroke="currentColor"
        strokeWidth="1.9"
        strokeLinecap="round"
      />
    </svg>
  );
}

interface NavLinkProps {
  href: string;
  className?: string;
  // Called on every click, before navigation. The mobile menu uses it to
  // close itself.
  onNavigate?: () => void;
  children: ReactNode;
}

function NavLink({ href, className = "", onNavigate, children }: NavLinkProps) {
  const router = useRouter({ warn: false });

  const handleClick = (event: MouseEvent<HTMLAnchorElement>) => {
    onNavigate?.();
    if (
      event.defaultPrevented ||
      event.button !== 0 ||
      event.metaKey ||
      event.ctrlKey ||
      event.shiftKey ||
      event.altKey
    ) {
      return;
    }
    if (router) {
      event.preventDefault();
      router.history.push(href);
    }
  };

  return (
    <a href={href} onClick={handleClick} className={className}>
      {children}
    </a>
  );
}

const MOBILE_NAV_ID = "mobile-nav";

// Same look as the ThemeToggle icon button.
const iconButtonClass =
  "inline-flex size-7 items-center justify-center rounded-md border border-transparent text-foreground-muted hover:bg-background-inset hover:text-foreground-default transition-colors cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-focus/40";

interface MobileNavProps {
  user: User;
  currentPath?: string;
  open: boolean;
  onClose: () => void;
  navItemClass: (active: boolean) => string;
}

// Left slide-in menu for small screens. It stays mounted so that both
// opening and closing animate. When closed it is invisible and inert, so
// it takes no clicks and no focus.
function MobileNav({
  user,
  currentPath,
  open,
  onClose,
  navItemClass,
}: MobileNavProps) {
  const closeRef = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    if (!open) return;
    closeRef.current?.focus();

    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") onClose();
    };
    document.addEventListener("keydown", onKeyDown);

    // Stop the page behind the menu from scrolling.
    const previousOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";

    return () => {
      document.removeEventListener("keydown", onKeyDown);
      document.body.style.overflow = previousOverflow;
    };
  }, [open, onClose]);

  const rowClass = (active: boolean) => `${navItemClass(active)} w-full py-2`;

  return (
    <div
      className={[
        "fixed inset-0 z-40 md:hidden transition-[visibility] duration-200 motion-reduce:transition-none",
        open ? "visible" : "invisible pointer-events-none",
      ].join(" ")}
      inert={!open}
    >
      <div
        aria-hidden="true"
        onClick={onClose}
        className={[
          "absolute inset-0 bg-black/40 transition-opacity duration-200 ease-out motion-reduce:transition-none",
          open ? "opacity-100" : "opacity-0",
        ].join(" ")}
      />
      <div
        id={MOBILE_NAV_ID}
        role="dialog"
        aria-modal="true"
        aria-label="Menu"
        className={[
          "absolute inset-y-0 left-0 flex w-72 max-w-[85vw] flex-col border-r border-border-default bg-background-default shadow-xl transition-transform duration-200 ease-out motion-reduce:transition-none",
          open ? "translate-x-0" : "-translate-x-full",
        ].join(" ")}
      >
        <div className="flex min-h-11 items-center justify-between gap-2 border-b border-border-default px-4">
          <NavLink
            href="/"
            onNavigate={onClose}
            className="inline-flex items-center gap-2 text-foreground-default"
          >
            <GitlyMark />
            <span className="text-[15px] font-semibold tracking-tight">
              gitly
            </span>
          </NavLink>
          <button
            ref={closeRef}
            type="button"
            aria-label="Close menu"
            onClick={onClose}
            className={iconButtonClass}
          >
            <X className="size-4" />
          </button>
        </div>

        <nav
          aria-label="Mobile primary"
          className="flex flex-col gap-0.5 overflow-y-auto p-2"
        >
          <NavLink
            href="/"
            onNavigate={onClose}
            className={rowClass(currentPath === "/")}
          >
            Repositories
          </NavLink>
          {user.role === "admin" ? (
            <NavLink
              href="/admin/users"
              onNavigate={onClose}
              className={rowClass(Boolean(currentPath?.startsWith("/admin")))}
            >
              <Shield className="size-3.5 text-foreground-subtle" />
              Admin
            </NavLink>
          ) : null}
          <NavLink
            href="/new"
            onNavigate={onClose}
            className={rowClass(currentPath === "/new")}
          >
            <Plus className="size-3.5 text-foreground-subtle" />
            New repository
          </NavLink>

          <div className="my-1.5 border-t border-border-default" />

          <NavLink
            href={`/${user.username}`}
            onNavigate={onClose}
            className={rowClass(currentPath === `/${user.username}`)}
          >
            <UserIcon className="size-3.5 text-foreground-subtle" />
            Profile
          </NavLink>
          <NavLink
            href="/settings"
            onNavigate={onClose}
            className={rowClass(Boolean(currentPath?.startsWith("/settings")))}
          >
            <Settings className="size-3.5 text-foreground-subtle" />
            Settings
          </NavLink>
        </nav>
      </div>
    </div>
  );
}

export interface TopbarProps {
  user: User | null;
  currentPath?: string;
  onLogout?: () => void | Promise<void>;
}

export function Topbar({ user, currentPath, onLogout }: TopbarProps) {
  const router = useRouter({ warn: false });
  const [signingOut, setSigningOut] = useState(false);
  const [menuOpen, setMenuOpen] = useState(false);
  const menuButtonRef = useRef<HTMLButtonElement>(null);
  const menuWasOpen = useRef(false);

  const closeMenu = useCallback(() => setMenuOpen(false), []);

  // Close the mobile menu after any navigation.
  useEffect(() => {
    setMenuOpen(false);
  }, [currentPath]);

  // Give focus back to the menu button when the menu closes.
  useEffect(() => {
    if (menuOpen) {
      menuWasOpen.current = true;
    } else if (menuWasOpen.current) {
      menuWasOpen.current = false;
      menuButtonRef.current?.focus();
    }
  }, [menuOpen]);

  const navigateTo = (href: string) => {
    if (router) {
      router.history.push(href);
    } else if (typeof window !== "undefined") {
      window.location.assign(href);
    }
  };

  const handleSignOut = async () => {
    if (signingOut) return;
    setSigningOut(true);
    try {
      await api.auth.logout();
      await onLogout?.();
      if (typeof window !== "undefined") {
        window.location.assign("/login");
      }
    } finally {
      setSigningOut(false);
    }
  };

  const navItemClass = (active: boolean) =>
    [
      "inline-flex items-center gap-1.5 rounded-md px-2 py-1 text-[13px] font-medium transition-colors",
      active
        ? "bg-background-inset text-foreground-default"
        : "text-foreground-muted hover:bg-background-subtle hover:text-foreground-default",
    ].join(" ");

  return (
    <>
      <header className="sticky top-0 z-30 min-h-11 w-full border-b border-border-default bg-background-default">
        <div className="mx-auto flex min-h-11 w-full max-w-[84rem] items-center justify-between gap-4 px-4">
          <div className="flex items-center gap-3 min-w-0">
            {user ? (
              <button
                ref={menuButtonRef}
                type="button"
                aria-label="Open menu"
                aria-expanded={menuOpen}
                aria-controls={MOBILE_NAV_ID}
                onClick={() => setMenuOpen(true)}
                className={`${iconButtonClass} -ml-1.5 md:hidden`}
              >
                <Menu className="size-4" />
              </button>
            ) : null}
            <NavLink
              href="/"
              className="inline-flex items-center gap-2 text-foreground-default hover:opacity-85 transition-opacity"
            >
              <GitlyMark />
              <span className="text-[15px] font-semibold tracking-tight">
                gitly
              </span>
            </NavLink>

            {user ? (
              <nav
                aria-label="Primary"
                className="hidden items-center gap-1 ml-1 md:flex"
              >
                <NavLink href="/" className={navItemClass(currentPath === "/")}>
                  Repositories
                </NavLink>
                {user.role === "admin" ? (
                  <NavLink
                    href="/admin/users"
                    className={navItemClass(
                      Boolean(currentPath?.startsWith("/admin")),
                    )}
                  >
                    <Shield className="size-3.5 text-foreground-subtle" />
                    Admin
                  </NavLink>
                ) : null}
              </nav>
            ) : null}
          </div>

          <div className="flex items-center gap-2 shrink-0">
            {user ? (
              <>
                <NavLink
                  href="/new"
                  className={buttonVariants({
                    variant: "default",
                    size: "sm",
                    className: "max-md:hidden",
                  })}
                >
                  <Plus className="size-3.5" />
                  <span>New</span>
                </NavLink>

                <ThemeToggle />

                <Dropdown
                  align="right"
                  trigger={
                    <button
                      type="button"
                      aria-label="User menu"
                      className="inline-flex items-center gap-1.5 rounded-full py-0.5 pl-0.5 pr-1.5 hover:bg-background-inset transition-colors cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-focus/40"
                    >
                      <Avatar
                        username={user.username}
                        src={user.avatar_url}
                        name={user.display_name}
                        size="md"
                      />
                      <ChevronDown className="size-3.5 text-foreground-subtle" />
                    </button>
                  }
                >
                  <DropdownLabel>
                    <div className="font-medium text-foreground-default truncate">
                      {user.display_name || user.username}
                    </div>
                    <div className="font-mono text-[11px] text-foreground-subtle truncate">
                      @{user.username}
                    </div>
                  </DropdownLabel>
                  <DropdownSeparator />
                  <DropdownItem
                    icon={<UserIcon className="size-3.5" />}
                    onClick={() => navigateTo(`/${user.username}`)}
                  >
                    Profile
                  </DropdownItem>
                  <DropdownItem
                    icon={<Settings className="size-3.5" />}
                    onClick={() => navigateTo("/settings")}
                  >
                    Settings
                  </DropdownItem>
                  <DropdownSeparator />
                  <DropdownItem
                    danger
                    disabled={signingOut}
                    icon={<LogOut className="size-3.5" />}
                    onClick={handleSignOut}
                  >
                    {signingOut ? "Signing out…" : "Sign out"}
                  </DropdownItem>
                </Dropdown>
              </>
            ) : (
              <>
                <ThemeToggle />
                <NavLink
                  href="/login"
                  className={buttonVariants({
                    variant: "emphasis",
                    size: "sm",
                  })}
                >
                  Sign in
                </NavLink>
              </>
            )}
          </div>
        </div>
      </header>
      {user ? (
        <MobileNav
          user={user}
          currentPath={currentPath}
          open={menuOpen}
          onClose={closeMenu}
          navItemClass={navItemClass}
        />
      ) : null}
    </>
  );
}
