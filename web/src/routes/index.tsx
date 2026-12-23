import { useMemo, useState, type MouseEvent, type ReactNode } from 'react'
import { createFileRoute, Link, redirect, useRouter } from '@tanstack/react-router'
import {
  BookMarked,
  CircleDot,
  GitFork,
  GitPullRequest,
  Lock,
  MessageSquare,
  Plus,
  Search,
  Star,
} from 'lucide-react'
import { PageContainer } from '~/components/shell'
import { Badge, buttonVariants, Input, LabelChip, RelativeTime } from '~/components/ui'
import { getDashboardFn } from '~/lib/auth-server'
import type { DashboardIssue, DashboardPR, Repo } from '~/lib/types'

export const Route = createFileRoute('/')({
  beforeLoad: ({ context }) => {
    if (!context.currentUser) {
      throw redirect({ to: '/login' })
    }
  },
  loader: async () => {
    return getDashboardFn()
  },
  head: () => ({
    meta: [{ title: 'Repositories — Gitly' }],
  }),
  component: DashboardPage,
})

function DynamicLink({
  href,
  className = '',
  children,
}: {
  href: string
  className?: string
  children: ReactNode
}) {
  const router = useRouter()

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
    event.preventDefault()
    router.history.push(href)
  }

  return (
    <a href={href} onClick={handleClick} className={className}>
      {children}
    </a>
  )
}

function DashboardPage() {
  const { currentUser } = Route.useRouteContext()
  const { repos, starred, recent_issues, recent_prs } = Route.useLoaderData()

  const [activeTab, setActiveTab] = useState<'mine' | 'starred'>('mine')
  const [query, setQuery] = useState('')
  const [visibility, setVisibility] = useState<'all' | 'public' | 'private'>('all')

  const displayedRepos = useMemo(() => {
    const source = activeTab === 'mine' ? repos : starred
    const q = query.trim().toLowerCase()

    return source.filter((repo) => {
      if (activeTab === 'mine') {
        if (visibility === 'public' && repo.is_private) return false
        if (visibility === 'private' && !repo.is_private) return false
      }
      if (!q) return true
      const fullName = `${repo.owner.username}/${repo.name}`.toLowerCase()
      return (
        fullName.includes(q) ||
        repo.description.toLowerCase().includes(q)
      )
    })
  }, [activeTab, repos, starred, query, visibility])

  return (
    <PageContainer wide>
      <div className="mb-5 flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-lg font-semibold tracking-tight text-foreground-default">
            Repositories
          </h1>
          {currentUser ? (
            <p className="mt-0.5 text-xs text-foreground-muted">
              Signed in as{' '}
              <Link
                to="/$owner"
                params={{ owner: currentUser.username }}
                className="font-mono text-foreground-default hover:underline"
              >
                @{currentUser.username}
              </Link>
            </p>
          ) : null}
        </div>

        <Link
          to="/new"
          className={buttonVariants({ variant: 'primary', size: 'md' })}
        >
          <Plus className="size-3.5" />
          <span>New repository</span>
        </Link>
      </div>

      <div className="grid grid-cols-1 gap-6 lg:grid-cols-[2fr_1fr] items-start">
        <section className="min-w-0">
          <div className="tngl-folder-tabs" role="tablist" aria-label="Repository collections">
            <button
              type="button"
              role="tab"
              aria-selected={activeTab === 'mine'}
              onClick={() => setActiveTab('mine')}
              className={[
                'tngl-folder-tab',
                activeTab === 'mine' ? 'tngl-folder-tab-active' : '',
              ]
                .filter(Boolean)
                .join(' ')}
            >
              <BookMarked className="size-3.5" />
              <span>Your repositories</span>
              <span className="rounded-full bg-background-inset px-1.5 py-0 text-[11px] font-mono text-foreground-muted">
                {repos.length}
              </span>
            </button>

            <button
              type="button"
              role="tab"
              aria-selected={activeTab === 'starred'}
              onClick={() => setActiveTab('starred')}
              className={[
                'tngl-folder-tab',
                activeTab === 'starred' ? 'tngl-folder-tab-active' : '',
              ]
                .filter(Boolean)
                .join(' ')}
            >
              <Star className="size-3.5" />
              <span>Starred</span>
              <span className="rounded-full bg-background-inset px-1.5 py-0 text-[11px] font-mono text-foreground-muted">
                {starred.length}
              </span>
            </button>
          </div>

          <div className="tngl-card overflow-hidden">
            <div className="flex flex-wrap items-center gap-2 border-b border-border-default bg-background-subtle px-3.5 py-2.5">
              <div className="relative flex-1 min-w-[12rem]">
                <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-foreground-placeholder" />
                <Input
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                  placeholder={
                    activeTab === 'mine'
                      ? 'Filter your repositories…'
                      : 'Filter starred repositories…'
                  }
                  aria-label="Filter repositories"
                  className="pl-8"
                />
              </div>

              {activeTab === 'mine' ? (
                <div
                  role="group"
                  aria-label="Filter by visibility"
                  className="inline-flex items-center rounded-md border border-border-default bg-background-default p-0.5 text-xs"
                >
                  {(['all', 'public', 'private'] as const).map((option) => (
                    <button
                      key={option}
                      type="button"
                      onClick={() => setVisibility(option)}
                      className={[
                        'rounded px-2 py-1 font-medium capitalize transition-colors cursor-pointer',
                        visibility === option
                          ? 'bg-background-inset text-foreground-default'
                          : 'text-foreground-muted hover:text-foreground-default',
                      ].join(' ')}
                    >
                      {option}
                    </button>
                  ))}
                </div>
              ) : null}
            </div>

            {displayedRepos.length === 0 ? (
              <div className="px-6 py-12 text-center">
                <BookMarked className="mx-auto size-7 text-foreground-subtle/70" />
                <p className="mt-2.5 text-sm font-medium text-foreground-default">
                  {query || visibility !== 'all'
                    ? 'No matching repositories'
                    : activeTab === 'mine'
                      ? 'No repositories yet'
                      : 'No starred repositories'}
                </p>
                <p className="mt-1 text-xs text-foreground-muted">
                  {query || visibility !== 'all'
                    ? 'Try adjusting your search query or visibility filter.'
                    : activeTab === 'mine'
                      ? 'Create a repository to start pushing code, tracking issues, and reviewing pull requests.'
                      : 'Star repositories you want to keep close at hand.'}
                </p>
                {activeTab === 'mine' && !query && visibility === 'all' ? (
                  <div className="mt-4">
                    <Link
                      to="/new"
                      className={buttonVariants({ variant: 'primary', size: 'sm' })}
                    >
                      <Plus className="size-3.5" />
                      <span>Create repository</span>
                    </Link>
                  </div>
                ) : null}
              </div>
            ) : (
              <ul className="divide-y divide-border-subtle">
                {displayedRepos.map((repo) => (
                  <RepoRow key={repo.id} repo={repo} />
                ))}
              </ul>
            )}
          </div>
        </section>

        <aside className="min-w-0 space-y-5">
          <div className="tngl-card overflow-hidden">
            <div className="flex items-center justify-between border-b border-border-default bg-background-subtle px-3.5 py-2.5">
              <div className="flex items-center gap-2 text-xs font-semibold text-foreground-default">
                <GitPullRequest className="size-3.5 text-foreground-info" />
                <span>Recent pull requests</span>
              </div>
              <span className="font-mono text-[11px] text-foreground-subtle">
                {recent_prs.length}
              </span>
            </div>

            {recent_prs.length === 0 ? (
              <p className="px-3.5 py-6 text-center text-xs text-foreground-muted">
                No recent open pull requests across your repositories.
              </p>
            ) : (
              <ul className="divide-y divide-border-subtle">
                {recent_prs.map((pr) => (
                  <RecentPRRow key={pr.id} pr={pr} />
                ))}
              </ul>
            )}
          </div>

          <div className="tngl-card overflow-hidden">
            <div className="flex items-center justify-between border-b border-border-default bg-background-subtle px-3.5 py-2.5">
              <div className="flex items-center gap-2 text-xs font-semibold text-foreground-default">
                <CircleDot className="size-3.5 text-foreground-success" />
                <span>Recent open issues</span>
              </div>
              <span className="font-mono text-[11px] text-foreground-subtle">
                {recent_issues.length}
              </span>
            </div>

            {recent_issues.length === 0 ? (
              <p className="px-3.5 py-6 text-center text-xs text-foreground-muted">
                No recent open issues across your repositories.
              </p>
            ) : (
              <ul className="divide-y divide-border-subtle">
                {recent_issues.map((issue) => (
                  <RecentIssueRow key={issue.id} issue={issue} />
                ))}
              </ul>
            )}
          </div>
        </aside>
      </div>
    </PageContainer>
  )
}

function RepoRow({ repo }: { repo: Repo }) {
  const repoHref = `/${repo.owner.username}/${repo.name}`

  return (
    <li className="px-4 py-3.5 transition-colors hover:bg-background-subtle/70">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <DynamicLink
              href={repoHref}
              className="group inline-flex items-baseline gap-1 text-[14px] leading-snug text-foreground-default"
            >
              <span className="text-foreground-muted group-hover:text-foreground-default">
                {repo.owner.username}
              </span>
              <span className="text-foreground-subtle">/</span>
              <span className="font-semibold text-foreground-default group-hover:text-foreground-info">
                {repo.name}
              </span>
            </DynamicLink>

            {repo.is_private ? (
              <Badge variant="default">
                <Lock className="size-2.5" />
                <span>Private</span>
              </Badge>
            ) : null}

            {repo.forked_from ? (
              <span className="text-[11px] text-foreground-subtle">
                forked from{' '}
                <DynamicLink
                  href={`/${repo.forked_from.owner_username}/${repo.forked_from.name}`}
                  className="hover:text-foreground-default hover:underline"
                >
                  {repo.forked_from.owner_username}/{repo.forked_from.name}
                </DynamicLink>
              </span>
            ) : null}
          </div>

          {repo.description ? (
            <p className="mt-1 line-clamp-2 text-[13px] text-foreground-muted">
              {repo.description}
            </p>
          ) : null}

          <div className="mt-2 flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-foreground-subtle">
            <span className="inline-flex items-center gap-1">
              <Star className="size-3.5" />
              <span className="font-mono">{repo.stars_count}</span>
            </span>

            <span className="inline-flex items-center gap-1">
              <GitFork className="size-3.5" />
              <span className="font-mono">{repo.forks_count}</span>
            </span>

            {repo.open_issues_count > 0 ? (
              <DynamicLink
                href={`${repoHref}/issues`}
                className="inline-flex items-center gap-1 hover:text-foreground-default"
              >
                <CircleDot className="size-3.5" />
                <span className="font-mono">{repo.open_issues_count}</span>
              </DynamicLink>
            ) : null}

            {repo.open_prs_count > 0 ? (
              <DynamicLink
                href={`${repoHref}/pulls`}
                className="inline-flex items-center gap-1 hover:text-foreground-default"
              >
                <GitPullRequest className="size-3.5" />
                <span className="font-mono">{repo.open_prs_count}</span>
              </DynamicLink>
            ) : null}

            <span>
              Updated <RelativeTime date={repo.updated_at} />
            </span>
          </div>
        </div>
      </div>
    </li>
  )
}

function RecentIssueRow({ issue }: { issue: DashboardIssue }) {
  const href = `/${issue.repo_owner}/${issue.repo_name}/issues/${issue.number}`

  return (
    <li className="px-3.5 py-2.5 transition-colors hover:bg-background-subtle/70">
      <DynamicLink href={href} className="block group">
        <div className="flex items-start gap-2">
          <CircleDot className="mt-0.5 size-3.5 shrink-0 text-foreground-success" />
          <div className="min-w-0 flex-1">
            <div className="truncate text-[13px] font-medium text-foreground-default group-hover:text-foreground-info">
              {issue.title}
            </div>
            <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px] text-foreground-subtle">
              <span className="font-mono truncate">
                {issue.repo_owner}/{issue.repo_name}#{issue.number}
              </span>
              {issue.comments_count > 0 ? (
                <span className="inline-flex items-center gap-0.5">
                  <MessageSquare className="size-3" />
                  {issue.comments_count}
                </span>
              ) : null}
              <RelativeTime date={issue.updated_at} />
            </div>
            {issue.labels.length > 0 ? (
              <div className="mt-1.5 flex flex-wrap gap-1">
                {issue.labels.slice(0, 2).map((label) => (
                  <LabelChip key={label.id} name={label.name} color={label.color} />
                ))}
              </div>
            ) : null}
          </div>
        </div>
      </DynamicLink>
    </li>
  )
}

function RecentPRRow({ pr }: { pr: DashboardPR }) {
  const href = `/${pr.repo_owner}/${pr.repo_name}/pulls/${pr.number}`

  return (
    <li className="px-3.5 py-2.5 transition-colors hover:bg-background-subtle/70">
      <DynamicLink href={href} className="block group">
        <div className="flex items-start gap-2">
          <GitPullRequest
            className={[
              'mt-0.5 size-3.5 shrink-0',
              pr.state === 'merged'
                ? 'text-foreground-pull-branch'
                : pr.state === 'closed'
                  ? 'text-foreground-danger'
                  : 'text-foreground-success',
            ].join(' ')}
          />
          <div className="min-w-0 flex-1">
            <div className="truncate text-[13px] font-medium text-foreground-default group-hover:text-foreground-info">
              {pr.title}
            </div>
            <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px] text-foreground-subtle">
              <span className="font-mono truncate">
                {pr.repo_owner}/{pr.repo_name}#{pr.number}
              </span>
              {pr.comments_count > 0 ? (
                <span className="inline-flex items-center gap-0.5">
                  <MessageSquare className="size-3" />
                  {pr.comments_count}
                </span>
              ) : null}
              <RelativeTime date={pr.updated_at} />
            </div>
            {pr.labels.length > 0 ? (
              <div className="mt-1.5 flex flex-wrap gap-1">
                {pr.labels.slice(0, 2).map((label) => (
                  <LabelChip key={label.id} name={label.name} color={label.color} />
                ))}
              </div>
            ) : null}
          </div>
        </div>
      </DynamicLink>
    </li>
  )
}
