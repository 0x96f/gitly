import { useState, type FormEvent, type ReactNode } from 'react'
import { Link, useRouter, useRouterState } from '@tanstack/react-router'
import {
  BookOpen,
  CircleDot,
  Eye,
  ExternalLink,
  GitFork,
  GitPullRequest,
  Lock,
  Settings,
  Star,
} from 'lucide-react'
import { PageContainer } from '~/components/shell'
import { Avatar, Badge, Button, Input, Modal } from '~/components/ui'
import { api, ApiError } from '~/lib/api'
import { DiffWorkerProvider } from '~/lib/diffs'
import type { Repo, User } from '~/lib/types'
import { RepoContext } from './RepoContext'
import { displayWebsiteUrl, formatCount, normalizeWebsiteUrl } from './utils'

export interface RepoFrameProps {
  repo: Repo
  currentUser: User | null
  refreshRepo: () => Promise<void>
  updateRepoLocal: (updater: (prev: Repo) => Repo) => void
  children: ReactNode
}

function getActiveTab(
  pathname: string,
  owner: string,
  repoName: string,
): 'overview' | 'issues' | 'pulls' | 'settings' {
  const base = `/${encodeURIComponent(owner)}/${encodeURIComponent(repoName)}`
  const rawBase = `/${owner}/${repoName}`
  const suffix = pathname.startsWith(base)
    ? pathname.slice(base.length)
    : pathname.startsWith(rawBase)
      ? pathname.slice(rawBase.length)
      : ''

  if (suffix === '/issues' || suffix.startsWith('/issues/')) return 'issues'
  if (suffix === '/pulls' || suffix.startsWith('/pulls/')) return 'pulls'
  if (suffix === '/settings' || suffix.startsWith('/settings/')) return 'settings'
  return 'overview'
}

function isWideRepoPath(pathname: string, owner: string, repoName: string): boolean {
  const base = `/${owner}/${repoName}`
  const encodedBase = `/${encodeURIComponent(owner)}/${encodeURIComponent(repoName)}`
  const suffix = pathname.startsWith(encodedBase)
    ? pathname.slice(encodedBase.length)
    : pathname.startsWith(base)
      ? pathname.slice(base.length)
      : ''

  return (
    /^\/pulls\/\d+/.test(suffix) ||
    suffix.startsWith('/pulls/new') ||
    suffix.startsWith('/commit/')
  )
}

export function RepoFrame({
  repo,
  currentUser,
  refreshRepo,
  updateRepoLocal,
  children,
}: RepoFrameProps) {
  const router = useRouter()
  const location = useRouterState({ select: (s) => s.location })
  const pathname = location.pathname

  const owner = repo.owner.username
  const repoName = repo.name

  const activeTab = getActiveTab(pathname, owner, repoName)
  const wide = isWideRepoPath(pathname, owner, repoName)

  const [starBusy, setStarBusy] = useState(false)
  const [watchBusy, setWatchBusy] = useState(false)
  const [forkOpen, setForkOpen] = useState(false)
  const [forkName, setForkName] = useState(repo.name)
  const [forkBusy, setForkBusy] = useState(false)
  const [forkError, setForkError] = useState<string | null>(null)

  const redirectToLogin = () => {
    const returnUrl = `${location.pathname}${location.searchStr || ''}`
    router.history.push(`/login?return_url=${encodeURIComponent(returnUrl)}`)
  }

  const handleToggleStar = async () => {
    if (!currentUser) {
      redirectToLogin()
      return
    }
    if (starBusy) return

    const wasStarred = repo.viewer_starred
    setStarBusy(true)
    updateRepoLocal((prev) => ({
      ...prev,
      viewer_starred: !wasStarred,
      stars_count: Math.max(0, prev.stars_count + (wasStarred ? -1 : 1)),
    }))

    try {
      const res = wasStarred
        ? await api.repos.unstar(owner, repoName)
        : await api.repos.star(owner, repoName)
      updateRepoLocal((prev) => ({
        ...prev,
        viewer_starred: res.starred,
        stars_count: res.stars_count,
      }))
    } catch {
      updateRepoLocal((prev) => ({
        ...prev,
        viewer_starred: wasStarred,
        stars_count: Math.max(0, prev.stars_count + (wasStarred ? 1 : -1)),
      }))
    } finally {
      setStarBusy(false)
    }
  }

  // Watching sends email about every issue and pull request in the repo.
  const handleToggleWatch = async () => {
    if (!currentUser) {
      redirectToLogin()
      return
    }
    if (watchBusy) return

    const wasWatching = repo.viewer_watching
    setWatchBusy(true)
    updateRepoLocal((prev) => ({ ...prev, viewer_watching: !wasWatching }))

    try {
      const res = wasWatching
        ? await api.repos.unwatch(owner, repoName)
        : await api.repos.watch(owner, repoName)
      updateRepoLocal((prev) => ({ ...prev, viewer_watching: res.watching }))
    } catch {
      updateRepoLocal((prev) => ({ ...prev, viewer_watching: wasWatching }))
    } finally {
      setWatchBusy(false)
    }
  }

  const handleOpenFork = () => {
    if (!currentUser) {
      redirectToLogin()
      return
    }
    setForkName(repo.name)
    setForkError(null)
    setForkOpen(true)
  }

  const handleForkSubmit = async (e: FormEvent) => {
    e.preventDefault()
    if (forkBusy) return
    setForkBusy(true)
    setForkError(null)
    try {
      const trimmed = forkName.trim()
      const res = await api.repos.fork(
        owner,
        repoName,
        trimmed ? { name: trimmed } : undefined,
      )
      setForkOpen(false)
      updateRepoLocal((prev) => ({
        ...prev,
        forks_count: prev.forks_count + 1,
      }))
      router.history.push(
        `/${encodeURIComponent(res.repo.owner.username)}/${encodeURIComponent(res.repo.name)}`,
      )
    } catch (err) {
      setForkError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : 'Failed to fork repository',
      )
    } finally {
      setForkBusy(false)
    }
  }

  const websiteHref = repo.website ? normalizeWebsiteUrl(repo.website) : ''

  return (
    <RepoContext.Provider
      value={{ repo, currentUser, refreshRepo, updateRepoLocal }}
    >
      <DiffWorkerProvider>
        <PageContainer wide={wide} className="pt-5 pb-10">
          {/* Tangled Repo Header */}
          <header className="tngl-repo-header mb-4">
            <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <Link
                    to="/$owner"
                    params={{ owner }}
                    className="inline-flex items-center gap-2 text-foreground-muted transition-colors hover:text-foreground-default"
                  >
                    <Avatar
                      username={owner}
                      name={repo.owner.display_name || owner}
                      size="md"
                    />
                    <span className="text-[15px] font-medium hover:underline">
                      {owner}
                    </span>
                  </Link>
                  <span className="text-foreground-subtle select-none">/</span>
                  <Link
                    to="/$owner/$repo"
                    params={{ owner, repo: repoName }}
                    className="text-[15px] font-semibold text-foreground-default hover:underline"
                  >
                    {repoName}
                  </Link>
                  {repo.is_private ? (
                    <Badge variant="default" className="ml-0.5">
                      <Lock className="size-2.5" />
                      <span>Private</span>
                    </Badge>
                  ) : null}
                </div>

                {repo.forked_from ? (
                  <p className="mt-1 flex items-center gap-1.5 text-xs text-foreground-subtle">
                    <GitFork className="size-3 shrink-0" />
                    <span>forked from</span>
                    <Link
                      to="/$owner/$repo"
                      params={{
                        owner: repo.forked_from.owner_username,
                        repo: repo.forked_from.name,
                      }}
                      className="font-medium text-foreground-muted hover:text-foreground-default hover:underline"
                    >
                      {repo.forked_from.owner_username}/{repo.forked_from.name}
                    </Link>
                  </p>
                ) : null}

                {repo.description ? (
                  <p className="mt-1.5 max-w-2xl text-[13px] leading-relaxed text-foreground-muted">
                    {repo.description}
                  </p>
                ) : null}

                {websiteHref ? (
                  <div className="mt-1.5">
                    <a
                      href={websiteHref}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="inline-flex items-center gap-1 text-xs font-medium text-foreground-info hover:underline"
                    >
                      <ExternalLink className="size-3" />
                      <span>{displayWebsiteUrl(repo.website)}</span>
                    </a>
                  </div>
                ) : null}
              </div>

              {/* Tangled Split Action Buttons */}
              <div className="flex shrink-0 items-center gap-2">
                {/* Watch Button */}
                <button
                  type="button"
                  disabled={watchBusy}
                  onClick={() => void handleToggleWatch()}
                  title={
                    repo.viewer_watching
                      ? 'You get email about issues and pull requests in this repository'
                      : 'Get email about issues and pull requests in this repository'
                  }
                  className="inline-flex h-8 items-center gap-1.5 rounded-md border border-border-default bg-background-default px-2.5 text-xs font-medium text-foreground-default transition-colors hover:bg-background-subtle disabled:opacity-60 cursor-pointer"
                >
                  <Eye
                    className={
                      repo.viewer_watching
                        ? 'size-3.5 text-foreground-info'
                        : 'size-3.5 text-foreground-muted'
                    }
                  />
                  <span>{repo.viewer_watching ? 'Unwatch' : 'Watch'}</span>
                </button>

                {/* Star Split Button */}
                <div className="inline-flex h-8 items-stretch overflow-hidden rounded-md border border-border-default bg-background-default text-xs font-medium">
                  <button
                    type="button"
                    disabled={starBusy}
                    onClick={() => void handleToggleStar()}
                    className="inline-flex items-center gap-1.5 px-2.5 text-foreground-default transition-colors hover:bg-background-subtle disabled:opacity-60 cursor-pointer"
                  >
                    <Star
                      className={
                        repo.viewer_starred
                          ? 'size-3.5 fill-amber-400 text-amber-500'
                          : 'size-3.5 text-foreground-muted'
                      }
                    />
                    <span>{repo.viewer_starred ? 'Starred' : 'Star'}</span>
                  </button>
                  <Link
                    to="/$owner/$repo/stars"
                    params={{ owner, repo: repoName }}
                    className="inline-flex items-center border-l border-border-default bg-background-subtle px-2.5 text-foreground-muted tabular-nums transition-colors hover:bg-background-inset hover:text-foreground-default"
                    title={`${repo.stars_count} stars`}
                  >
                    {formatCount(repo.stars_count)}
                  </Link>
                </div>

                {/* Fork Split Button */}
                <div className="inline-flex h-8 items-stretch overflow-hidden rounded-md border border-border-default bg-background-default text-xs font-medium">
                  <button
                    type="button"
                    onClick={handleOpenFork}
                    className="inline-flex items-center gap-1.5 px-2.5 text-foreground-default transition-colors hover:bg-background-subtle cursor-pointer"
                  >
                    <GitFork className="size-3.5 text-foreground-muted" />
                    <span>Fork</span>
                  </button>
                  <Link
                    to="/$owner/$repo/forks"
                    params={{ owner, repo: repoName }}
                    className="inline-flex items-center border-l border-border-default bg-background-subtle px-2.5 text-foreground-muted tabular-nums transition-colors hover:bg-background-inset hover:text-foreground-default"
                    title={`${repo.forks_count} forks`}
                  >
                    {formatCount(repo.forks_count)}
                  </Link>
                </div>
              </div>
            </div>
          </header>

          {/* Tangled Curved Folder Tabs */}
          <nav aria-label="Repository sections" className="tngl-folder-tabs overflow-x-auto">
            <Link
              to="/$owner/$repo"
              params={{ owner, repo: repoName }}
              className={
                activeTab === 'overview'
                  ? 'tngl-folder-tab tngl-folder-tab-active'
                  : 'tngl-folder-tab'
              }
            >
              <BookOpen className="size-3.5" />
              <span>Overview</span>
            </Link>

            <Link
              to="/$owner/$repo/issues"
              params={{ owner, repo: repoName }}
              className={
                activeTab === 'issues'
                  ? 'tngl-folder-tab tngl-folder-tab-active'
                  : 'tngl-folder-tab'
              }
            >
              <CircleDot className="size-3.5" />
              <span>Issues</span>
              {repo.open_issues_count > 0 ? (
                <span className="rounded-full bg-background-inset px-1.5 py-0.5 text-[11px] font-medium text-foreground-muted tabular-nums">
                  {formatCount(repo.open_issues_count)}
                </span>
              ) : null}
            </Link>

            <Link
              to="/$owner/$repo/pulls"
              params={{ owner, repo: repoName }}
              className={
                activeTab === 'pulls'
                  ? 'tngl-folder-tab tngl-folder-tab-active'
                  : 'tngl-folder-tab'
              }
            >
              <GitPullRequest className="size-3.5" />
              <span>Pulls</span>
              {repo.open_prs_count > 0 ? (
                <span className="rounded-full bg-background-inset px-1.5 py-0.5 text-[11px] font-medium text-foreground-muted tabular-nums">
                  {formatCount(repo.open_prs_count)}
                </span>
              ) : null}
            </Link>

            {repo.viewer_is_owner ? (
              <Link
                to="/$owner/$repo/settings"
                params={{ owner, repo: repoName }}
                className={
                  activeTab === 'settings'
                    ? 'tngl-folder-tab tngl-folder-tab-active'
                    : 'tngl-folder-tab'
                }
              >
                <Settings className="size-3.5" />
                <span>Settings</span>
              </Link>
            ) : null}
          </nav>

          {/* Main Tab Content */}
          <div className="relative z-1">{children}</div>

          {/* Fork Modal */}
          <Modal
            open={forkOpen}
            onClose={() => !forkBusy && setForkOpen(false)}
            title={`Fork ${owner}/${repoName}`}
            description="Create your own editable copy of this repository."
            size="sm"
            footer={
              <>
                <Button
                  variant="default"
                  size="sm"
                  disabled={forkBusy}
                  onClick={() => setForkOpen(false)}
                >
                  Cancel
                </Button>
                <Button
                  variant="primary"
                  size="sm"
                  disabled={forkBusy || !forkName.trim()}
                  onClick={handleForkSubmit}
                >
                  {forkBusy ? 'Forking...' : 'Create fork'}
                </Button>
              </>
            }
          >
            <form onSubmit={handleForkSubmit} className="space-y-3">
              <div>
                <label className="mb-1 block text-xs font-medium text-foreground-default">
                  Repository name
                </label>
                <div className="flex items-center gap-1.5">
                  <span className="shrink-0 font-mono text-xs text-foreground-muted">
                    {currentUser?.username}/
                  </span>
                  <Input
                    value={forkName}
                    onChange={(e) => setForkName(e.target.value)}
                    placeholder={repo.name}
                    disabled={forkBusy}
                    autoFocus
                  />
                </div>
                <p className="mt-1 text-[11px] text-foreground-subtle">
                  Leave as default or choose a different name under your account.
                </p>
              </div>
              {forkError ? (
                <p className="rounded-md border border-foreground-danger/30 bg-background-danger-subtle px-2.5 py-1.5 text-xs text-foreground-danger">
                  {forkError}
                </p>
              ) : null}
            </form>
          </Modal>
        </PageContainer>
      </DiffWorkerProvider>
    </RepoContext.Provider>
  )
}
