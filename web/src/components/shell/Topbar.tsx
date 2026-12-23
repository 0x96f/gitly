import { useState, type MouseEvent, type ReactNode } from 'react'
import { useRouter } from '@tanstack/react-router'
import { ChevronDown, LogOut, Plus, Settings, Shield, User as UserIcon } from 'lucide-react'
import { api } from '~/lib/api'
import type { User } from '~/lib/types'
import { Avatar } from '~/components/ui/Avatar'
import { buttonVariants } from '~/components/ui/Button'
import {
  Dropdown,
  DropdownItem,
  DropdownLabel,
  DropdownSeparator,
} from '~/components/ui/Dropdown'
import { ThemeToggle } from './ThemeToggle'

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
      <circle cx="7" cy="6.5" r="2.25" stroke="currentColor" strokeWidth="1.9" />
      <circle cx="7" cy="17.5" r="2.25" stroke="currentColor" strokeWidth="1.9" />
      <circle cx="17" cy="10.5" r="2.25" stroke="currentColor" strokeWidth="1.9" />
      <path
        d="M7 8.75V15.25M17 12.75C17 15.6 14.7 17.5 11.75 17.5H9.25"
        stroke="currentColor"
        strokeWidth="1.9"
        strokeLinecap="round"
      />
    </svg>
  )
}

interface NavLinkProps {
  href: string
  className?: string
  children: ReactNode
}

function NavLink({ href, className = '', children }: NavLinkProps) {
  const router = useRouter({ warn: false })

  const handleClick = (event: MouseEvent<HTMLAnchorElement>) => {
    if (
      event.defaultPrevented ||
      event.button !== 0 ||
      event.metaKey ||
      event.ctrlKey ||
      event.shiftKey ||
      event.altKey
    ) {
      return
    }
    if (router) {
      event.preventDefault()
      router.history.push(href)
    }
  }

  return (
    <a href={href} onClick={handleClick} className={className}>
      {children}
    </a>
  )
}

export interface TopbarProps {
  user: User | null
  currentPath?: string
  onLogout?: () => void | Promise<void>
}

export function Topbar({ user, currentPath, onLogout }: TopbarProps) {
  const router = useRouter({ warn: false })
  const [signingOut, setSigningOut] = useState(false)

  const navigateTo = (href: string) => {
    if (router) {
      router.history.push(href)
    } else if (typeof window !== 'undefined') {
      window.location.assign(href)
    }
  }

  const handleSignOut = async () => {
    if (signingOut) return
    setSigningOut(true)
    try {
      await api.auth.logout()
      await onLogout?.()
      if (typeof window !== 'undefined') {
        window.location.assign('/login')
      }
    } finally {
      setSigningOut(false)
    }
  }

  const navItemClass = (active: boolean) =>
    [
      'inline-flex items-center gap-1.5 rounded-md px-2 py-1 text-[13px] font-medium transition-colors',
      active
        ? 'bg-background-inset text-foreground-default'
        : 'text-foreground-muted hover:bg-background-subtle hover:text-foreground-default',
    ].join(' ')

  return (
    <header className="sticky top-0 z-30 min-h-11 w-full border-b border-border-default bg-background-default">
      <div className="mx-auto flex min-h-11 w-full max-w-[84rem] items-center justify-between gap-4 px-4">
        <div className="flex items-center gap-3 min-w-0">
          <NavLink
            href="/"
            className="inline-flex items-center gap-2 text-foreground-default hover:opacity-85 transition-opacity"
          >
            <GitlyMark />
            <span className="text-[15px] font-semibold tracking-tight">gitly</span>
          </NavLink>

          {user ? (
            <nav aria-label="Primary" className="flex items-center gap-1 ml-1">
              <NavLink href="/" className={navItemClass(currentPath === '/')}>
                Repositories
              </NavLink>
              {user.role === 'admin' ? (
                <NavLink
                  href="/admin/users"
                  className={navItemClass(Boolean(currentPath?.startsWith('/admin')))}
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
                className={buttonVariants({ variant: 'default', size: 'sm' })}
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
                    <Avatar username={user.username} name={user.display_name} size="md" />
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
                  onClick={() => navigateTo('/settings')}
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
                  {signingOut ? 'Signing out…' : 'Sign out'}
                </DropdownItem>
              </Dropdown>
            </>
          ) : (
            <>
              <ThemeToggle />
              <NavLink
                href="/login"
                className={buttonVariants({ variant: 'emphasis', size: 'sm' })}
              >
                Sign in
              </NavLink>
            </>
          )}
        </div>
      </div>
    </header>
  )
}
