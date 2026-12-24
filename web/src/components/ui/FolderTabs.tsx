import { forwardRef, type AnchorHTMLAttributes, type ReactNode } from "react";
import { createLink } from "@tanstack/react-router";
import type { LucideIcon } from "lucide-react";

// Folder-style tabs that sit on top of a card. The styles live in
// styles/app.css under the tngl-folder-tab classes.

export interface FolderTabsProps {
  label: string;
  // "nav" for tabs that link to pages, "tablist" for tabs that switch
  // content in place.
  variant?: "nav" | "tablist";
  className?: string;
  children: ReactNode;
}

export function FolderTabs({
  label,
  variant = "tablist",
  className,
  children,
}: FolderTabsProps) {
  const cls = ["tngl-folder-tabs overflow-x-auto", className]
    .filter(Boolean)
    .join(" ");
  if (variant === "nav") {
    return (
      <nav aria-label={label} className={cls}>
        {children}
      </nav>
    );
  }
  return (
    <div role="tablist" aria-label={label} className={cls}>
      {children}
    </div>
  );
}

interface FolderTabContentProps {
  icon?: LucideIcon;
  // Shown as a badge after the label when set.
  count?: number | string;
  children: ReactNode;
}

function FolderTabContent({ icon: Icon, count, children }: FolderTabContentProps) {
  return (
    <>
      {Icon ? <Icon className="size-3.5" /> : null}
      <span>{children}</span>
      {count !== undefined ? (
        <span className="rounded-full bg-background-inset leading-none px-1.5 py-0.5 text-[11px] font-medium text-foreground-muted tabular-nums">
          {count}
        </span>
      ) : null}
    </>
  );
}

function folderTabClass(active: boolean) {
  return active ? "tngl-folder-tab tngl-folder-tab-active" : "tngl-folder-tab";
}

export interface FolderTabProps extends FolderTabContentProps {
  active: boolean;
  onClick: () => void;
}

// A tab button that switches content in place. Use inside
// <FolderTabs variant="tablist">.
export function FolderTab({ active, onClick, ...content }: FolderTabProps) {
  return (
    <button
      type="button"
      role="tab"
      aria-selected={active}
      onClick={onClick}
      className={folderTabClass(active)}
    >
      <FolderTabContent {...content} />
    </button>
  );
}

interface FolderTabAnchorProps
  extends Omit<AnchorHTMLAttributes<HTMLAnchorElement>, "children">,
    FolderTabContentProps {
  active: boolean;
}

const FolderTabAnchor = forwardRef<HTMLAnchorElement, FolderTabAnchorProps>(
  function FolderTabAnchor({ active, icon, count, children, ...props }, ref) {
    return (
      <a
        ref={ref}
        {...props}
        aria-current={active ? "page" : undefined}
        className={folderTabClass(active)}
      >
        <FolderTabContent icon={icon} count={count}>
          {children}
        </FolderTabContent>
      </a>
    );
  },
);

// A tab that links to a route. Takes the usual Link props (to, params,
// search) plus active, icon and count. Use inside <FolderTabs variant="nav">.
export const FolderTabLink = createLink(FolderTabAnchor);

export type FolderTabLinkProps = Parameters<typeof FolderTabLink>[0];
