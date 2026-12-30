import { useMemo, useState, type FormEvent } from "react";
import { pageTitle, useInstance } from "~/lib/instance";
import {
  createFileRoute,
  Link,
  redirect,
  useRouter,
} from "@tanstack/react-router";
import {
  AlertCircle,
  Check,
  Copy,
  KeyRound,
  Link2,
  Mail,
  MoreHorizontal,
  Search,
  Shield,
  ShieldCheck,
  ShieldOff,
  UserCheck,
  UserPlus,
  UserX,
  X,
} from "lucide-react";
import { ProofForm } from "~/components/auth";
import { PageContainer } from "~/components/shell";
import {
  Avatar,
  Badge,
  Button,
  Dropdown,
  DropdownItem,
  DropdownSeparator,
  Input,
  Modal,
  RelativeTime,
} from "~/components/ui";
import { api } from "~/lib/api";
import { ApiError } from "~/lib/api/client";
import { getAdminUsersFn } from "~/lib/auth-server";
import type { TwoFactorStatus } from "~/lib/types/api";
import type { User, UserRole } from "~/lib/types/user";

export const Route = createFileRoute("/admin/users")({
  beforeLoad: ({ context }) => {
    if (!context.currentUser) {
      throw redirect({ to: "/login", search: { return_url: "/admin/users" } });
    }
    if (context.currentUser.role !== "admin") {
      throw redirect({ to: "/" });
    }
  },
  loader: async () => {
    return getAdminUsersFn();
  },
  head: ({ matches }) => ({
    meta: [{ title: pageTitle(matches, "User management - Admin") }],
  }),
  component: AdminUsersPage,
});

interface InviteBannerState {
  username: string;
  /** Set only when the email could not be sent and the admin must share the link. */
  url: string | null;
  reason: "created" | "reset";
}

function buildAbsoluteSetupUrl(setupUrl?: string): string | null {
  if (!setupUrl) return null;
  if (setupUrl.startsWith("http://") || setupUrl.startsWith("https://")) {
    return setupUrl;
  }
  const origin = typeof window !== "undefined" ? window.location.origin : "";
  const normalized = setupUrl.startsWith("/") ? setupUrl : `/${setupUrl}`;
  return origin ? `${origin}${normalized}` : normalized;
}

function AdminUsersPage() {
  const instance = useInstance();
  const { currentUser } = Route.useRouteContext();
  const initialData = Route.useLoaderData();
  const router = useRouter();

  const [users, setUsers] = useState<User[]>(initialData.users);
  const [searchQuery, setSearchQuery] = useState("");
  const [pageError, setPageError] = useState<string | null>(null);
  const [inviteBanner, setInviteBanner] = useState<InviteBannerState | null>(
    null,
  );
  const [copiedBanner, setCopiedBanner] = useState(false);
  const [busyUserId, setBusyUserId] = useState<number | null>(null);

  // Add user modal state
  const [addModalOpen, setAddModalOpen] = useState(false);
  const [newUsername, setNewUsername] = useState("");
  const [newEmail, setNewEmail] = useState("");
  const [newDisplayName, setNewDisplayName] = useState("");
  const [newRole, setNewRole] = useState<UserRole>("user");
  const [addError, setAddError] = useState<string | null>(null);
  const [addSubmitting, setAddSubmitting] = useState(false);

  // Reset user modal state
  const [resetTarget, setResetTarget] = useState<User | null>(null);
  const [twoFactorTarget, setTwoFactorTarget] = useState<User | null>(null);
  const [twoFactorSubmitting, setTwoFactorSubmitting] = useState(false);
  const [twoFactorError, setTwoFactorError] = useState<string | null>(null);
  const [resetError, setResetError] = useState<string | null>(null);
  const [resetSubmitting, setResetSubmitting] = useState(false);

  // Set while the "Confirm it's you" dialog is open. The other dialogs hide
  // meanwhile, so only one is open at a time. Their input stays in state.
  const [confirmRequest, setConfirmRequest] = useState<{
    status: TwoFactorStatus;
    finish: (confirmed: boolean) => void;
  } | null>(null);

  const finishConfirm = (confirmed: boolean) => {
    confirmRequest?.finish(confirmed);
    setConfirmRequest(null);
  };

  // Runs a change to users. When the server asks the admin to confirm their
  // identity, shows the dialog and tries once more. Null means cancelled.
  const withConfirmation = async <T,>(
    action: () => Promise<T>,
  ): Promise<T | null> => {
    try {
      return await action();
    } catch (err) {
      if (!(err instanceof ApiError && err.code === "confirmation_required")) {
        throw err;
      }
    }
    const status = await api.user.twoFactorStatus();
    const confirmed = await new Promise<boolean>((finish) => {
      setConfirmRequest({ status, finish });
    });
    return confirmed ? action() : null;
  };

  const filteredUsers = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    if (!q) return users;
    return users.filter(
      (u) =>
        u.username.toLowerCase().includes(q) ||
        u.display_name.toLowerCase().includes(q) ||
        (u.email ?? "").toLowerCase().includes(q),
    );
  }, [users, searchQuery]);

  const openAddModal = () => {
    setNewUsername("");
    setNewEmail("");
    setNewDisplayName("");
    setNewRole("user");
    setAddError(null);
    setAddModalOpen(true);
  };

  const openResetModal = (user: User) => {
    setResetTarget(user);
    setResetError(null);
  };

  const handleCopyInviteUrl = async (url: string) => {
    try {
      await navigator.clipboard.writeText(url);
      setCopiedBanner(true);
      window.setTimeout(() => setCopiedBanner(false), 2000);
    } catch {
      // Clipboard fallback ignored if blocked
    }
  };

  const handleCreateUser = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (addSubmitting) return;

    const username = newUsername.trim();
    const email = newEmail.trim();
    const displayName = newDisplayName.trim() || username;

    if (!username || !email) {
      setAddError("Username and email are required.");
      return;
    }
    setAddError(null);
    setAddSubmitting(true);

    try {
      const res = await withConfirmation(() =>
        api.admin.createUser({
          username,
          email,
          display_name: displayName,
          role: newRole,
        }),
      );
      if (!res) return;

      setUsers((prev) => [res.user, ...prev]);
      setAddModalOpen(false);

      setInviteBanner({
        username: res.user.username,
        url: res.email_sent ? null : buildAbsoluteSetupUrl(res.setup_url),
        reason: "created",
      });
      setCopiedBanner(false);
      void router.invalidate();
    } catch (err) {
      setAddError(
        err instanceof ApiError ? err.message : "Failed to create user.",
      );
    } finally {
      setAddSubmitting(false);
    }
  };

  const handleResetUser = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!resetTarget || resetSubmitting) return;

    setResetError(null);
    setResetSubmitting(true);

    try {
      const res = await withConfirmation(() =>
        api.admin.resetUser(resetTarget.id),
      );
      if (!res) return;

      const targetUsername = resetTarget.username;
      setResetTarget(null);

      setInviteBanner({
        username: targetUsername,
        url: res.email_sent ? null : buildAbsoluteSetupUrl(res.setup_url),
        reason: "reset",
      });
      setCopiedBanner(false);
      void router.invalidate();
    } catch (err) {
      setResetError(
        err instanceof ApiError ? err.message : "Failed to send a reset link.",
      );
    } finally {
      setResetSubmitting(false);
    }
  };

  const handleResetTwoFactor = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!twoFactorTarget || twoFactorSubmitting) return;

    setTwoFactorError(null);
    setTwoFactorSubmitting(true);
    try {
      const res = await withConfirmation(() =>
        api.admin.resetTwoFactor(twoFactorTarget.id),
      );
      if (!res) return;
      setTwoFactorTarget(null);
      void router.invalidate();
    } catch (err) {
      setTwoFactorError(
        err instanceof ApiError
          ? err.message
          : "Failed to reset two-factor authentication.",
      );
    } finally {
      setTwoFactorSubmitting(false);
    }
  };

  const handleToggleRole = async (user: User) => {
    if (busyUserId !== null) return;
    setPageError(null);
    setBusyUserId(user.id);

    try {
      const nextRole: UserRole = user.role === "admin" ? "user" : "admin";
      const res = await withConfirmation(() =>
        api.admin.updateUser(user.id, { role: nextRole }),
      );
      if (!res) return;
      setUsers((prev) => prev.map((u) => (u.id === user.id ? res.user : u)));
      void router.invalidate();
    } catch (err) {
      setPageError(
        err instanceof ApiError ? err.message : "Failed to update user role.",
      );
    } finally {
      setBusyUserId(null);
    }
  };

  const handleToggleActive = async (user: User) => {
    if (busyUserId !== null) return;
    setPageError(null);
    setBusyUserId(user.id);

    try {
      const res = await withConfirmation(() =>
        api.admin.updateUser(user.id, { is_active: !user.is_active }),
      );
      if (!res) return;
      setUsers((prev) => prev.map((u) => (u.id === user.id ? res.user : u)));
      void router.invalidate();
    } catch (err) {
      setPageError(
        err instanceof ApiError
          ? err.message
          : "Failed to update account status.",
      );
    } finally {
      setBusyUserId(null);
    }
  };

  return (
    <PageContainer wide>
      <div className="mb-5 flex flex-wrap items-center justify-between gap-3">
        <div>
          <div className="flex items-center gap-2">
            <h1 className="text-lg font-semibold tracking-tight text-foreground-default">
              User management
            </h1>
            <Badge variant="default" className="font-mono">
              {users.length}
            </Badge>
          </div>
          <p className="mt-0.5 text-xs text-foreground-muted">
            Provision accounts, issue one-time setup links, and manage
            administrator roles.
          </p>
        </div>

        <Button variant="primary" size="md" onClick={openAddModal}>
          <UserPlus className="size-3.5" />
          <span>Add user</span>
        </Button>
      </div>

      {inviteBanner ? (
        <div className="tngl-card mb-5 border-foreground-info/35 bg-background-info-subtle p-4">
          <div className="flex items-start justify-between gap-3">
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-1.5 text-xs font-semibold text-foreground-info">
                {inviteBanner.url ? (
                  <Link2 className="size-3.5 shrink-0" />
                ) : (
                  <Mail className="size-3.5 shrink-0" />
                )}
                <span>
                  {inviteBanner.url
                    ? `Email could not be sent. Share this link with @${inviteBanner.username}`
                    : `${inviteBanner.reason === "created" ? "Invite" : "Password reset"} email sent to @${inviteBanner.username}`}
                </span>
              </div>
              <p className="mt-1 text-xs text-foreground-muted">
                {inviteBanner.url
                  ? "Send it securely and do not open it yourself: the link stops working the first time it is opened."
                  : "The email holds a one-time link to choose a password. It stops working the first time it is opened."}
              </p>
              {inviteBanner.url ? (
                <div className="mt-2.5 flex flex-wrap items-center gap-2">
                  <code className="block max-w-full overflow-x-auto rounded border border-border-default bg-background-default px-2.5 py-1.5 font-mono text-xs text-foreground-default select-all">
                    {inviteBanner.url}
                  </code>
                  <Button
                    size="sm"
                    variant="default"
                    onClick={() =>
                      inviteBanner.url && handleCopyInviteUrl(inviteBanner.url)
                    }
                  >
                    {copiedBanner ? (
                      <>
                        <Check className="size-3.5 text-foreground-success" />
                        <span>Copied</span>
                      </>
                    ) : (
                      <>
                        <Copy className="size-3.5" />
                        <span>Copy link</span>
                      </>
                    )}
                  </Button>
                </div>
              ) : null}
            </div>
            <button
              type="button"
              onClick={() => setInviteBanner(null)}
              aria-label="Dismiss setup link"
              className="inline-flex size-6 shrink-0 items-center justify-center rounded text-foreground-muted hover:bg-background-default/60 hover:text-foreground-default cursor-pointer"
            >
              <X className="size-3.5" />
            </button>
          </div>
        </div>
      ) : null}

      {pageError ? (
        <div
          role="alert"
          className="mb-4 flex items-center justify-between gap-2 rounded-md border border-foreground-danger/25 bg-background-danger-subtle px-3.5 py-2.5 text-xs text-foreground-danger"
        >
          <div className="flex items-center gap-2">
            <AlertCircle className="size-3.5 shrink-0" />
            <span>{pageError}</span>
          </div>
          <button
            type="button"
            onClick={() => setPageError(null)}
            className="text-foreground-danger/80 hover:text-foreground-danger cursor-pointer"
          >
            <X className="size-3.5" />
          </button>
        </div>
      ) : null}

      <div className="tngl-card overflow-hidden">
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border-default bg-background-subtle px-4 py-2.5">
          <div className="relative w-full max-w-xs">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-foreground-placeholder" />
            <Input
              value={searchQuery}
              onChange={(e) => setSearchQuery(e.target.value)}
              placeholder="Search users…"
              aria-label="Search users"
              className="pl-8"
            />
          </div>
          <span className="text-xs text-foreground-subtle">
            Showing {filteredUsers.length} of {users.length}
          </span>
        </div>

        <div className="overflow-x-auto">
          <table className="w-full border-collapse text-left text-[13px]">
            <thead>
              <tr className="border-b border-border-default bg-background-subtle/50 text-[11px] font-semibold uppercase tracking-wide text-foreground-subtle">
                <th className="px-4 py-2.5">User</th>
                <th className="px-4 py-2.5">Email</th>
                <th className="px-4 py-2.5">Role</th>
                <th className="px-4 py-2.5">Status</th>
                <th className="px-4 py-2.5">Created</th>
                <th className="px-4 py-2.5 text-right">Actions</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-border-subtle">
              {filteredUsers.length === 0 ? (
                <tr>
                  <td
                    colSpan={6}
                    className="px-4 py-10 text-center text-xs text-foreground-muted"
                  >
                    No users match your search.
                  </td>
                </tr>
              ) : (
                filteredUsers.map((user) => {
                  const isSelf = currentUser?.id === user.id;
                  const isBusy = busyUserId === user.id;
                  return (
                    <tr
                      key={user.id}
                      className="transition-colors hover:bg-background-subtle/60"
                    >
                      <td className="px-4 py-3">
                        <div className="flex items-center gap-2.5">
                          <Avatar
                            username={user.username}
                            src={user.avatar_url}
                            name={user.display_name}
                            size="md"
                          />
                          <div className="min-w-0">
                            <div className="flex items-center gap-1.5">
                              <Link
                                to="/$owner"
                                params={{ owner: user.username }}
                                className="truncate font-medium text-foreground-default hover:text-foreground-info"
                              >
                                {user.display_name || user.username}
                              </Link>
                              {isSelf ? (
                                <span className="rounded bg-background-inset px-1.5 py-0 text-[10px] font-medium text-foreground-subtle">
                                  you
                                </span>
                              ) : null}
                            </div>
                            <div className="font-mono text-xs text-foreground-subtle">
                              @{user.username}
                            </div>
                          </div>
                        </div>
                      </td>

                      <td className="px-4 py-3 font-mono text-xs text-foreground-muted">
                        {user.email || "-"}
                      </td>

                      <td className="px-4 py-3">
                        {user.role === "admin" ? (
                          <Badge variant="info">
                            <Shield className="size-2.5" />
                            <span>Admin</span>
                          </Badge>
                        ) : (
                          <Badge variant="default">User</Badge>
                        )}
                      </td>

                      <td className="px-4 py-3">
                        {!user.is_active ? (
                          <Badge variant="danger">Disabled</Badge>
                        ) : user.pending_setup ? (
                          <Badge variant="warning">Pending setup</Badge>
                        ) : (
                          <Badge variant="open">Active</Badge>
                        )}
                      </td>

                      <td className="px-4 py-3 text-xs text-foreground-subtle whitespace-nowrap">
                        <RelativeTime date={user.created_at} />
                      </td>

                      <td className="px-4 py-3 text-right">
                        <Dropdown
                          align="right"
                          portal
                          trigger={
                            <Button
                              variant="ghost"
                              size="xs"
                              disabled={isBusy}
                              aria-label={`Actions for ${user.username}`}
                            >
                              <MoreHorizontal className="size-4" />
                            </Button>
                          }
                        >
                          <DropdownItem
                            icon={<KeyRound className="size-3.5" />}
                            onClick={() => openResetModal(user)}
                          >
                            Send reset link
                          </DropdownItem>
                          <DropdownItem
                            icon={<ShieldCheck className="size-3.5" />}
                            onClick={() => {
                              setTwoFactorError(null);
                              setTwoFactorTarget(user);
                            }}
                          >
                            Reset two-factor
                          </DropdownItem>
                          <DropdownItem
                            disabled={isSelf}
                            icon={
                              user.role === "admin" ? (
                                <ShieldOff className="size-3.5" />
                              ) : (
                                <Shield className="size-3.5" />
                              )
                            }
                            onClick={() => void handleToggleRole(user)}
                          >
                            {user.role === "admin"
                              ? "Revoke admin"
                              : "Make admin"}
                          </DropdownItem>
                          <DropdownSeparator />
                          <DropdownItem
                            danger={user.is_active}
                            disabled={isSelf}
                            icon={
                              user.is_active ? (
                                <UserX className="size-3.5" />
                              ) : (
                                <UserCheck className="size-3.5" />
                              )
                            }
                            onClick={() => void handleToggleActive(user)}
                          >
                            {user.is_active
                              ? "Disable account"
                              : "Enable account"}
                          </DropdownItem>
                        </Dropdown>
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
      </div>

      {/* Confirm identity modal */}
      <Modal
        open={confirmRequest !== null}
        onClose={() => finishConfirm(false)}
        title="Confirm it's you"
        description="Changing users needs a fresh check. It lasts 10 minutes."
        size="sm"
      >
        {confirmRequest ? (
          <ProofForm
            status={confirmRequest.status}
            idPrefix="admin-confirm"
            submitLabel="Confirm"
            busyLabel="Checking…"
            onSubmit={async (proof) => {
              await api.admin.confirm(proof);
              finishConfirm(true);
            }}
            onCancel={() => finishConfirm(false)}
          />
        ) : null}
      </Modal>

      {/* Add User Modal */}
      <Modal
        open={addModalOpen && !confirmRequest}
        onClose={() => !addSubmitting && setAddModalOpen(false)}
        title="Add user"
        description={`Create a ${instance.name} account. The user chooses their own password from an invite email.`}
        size="md"
      >
        <form
          id="admin-add-user-form"
          onSubmit={handleCreateUser}
          className="space-y-4"
        >
          {addError ? (
            <div
              role="alert"
              className="flex items-start gap-2 rounded-md border border-foreground-danger/25 bg-background-danger-subtle px-3 py-2 text-xs text-foreground-danger"
            >
              <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
              <span>{addError}</span>
            </div>
          ) : null}

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label
                htmlFor="add-username"
                className="mb-1 block text-xs font-medium text-foreground-default"
              >
                Username
              </label>
              <Input
                id="add-username"
                required
                autoFocus
                value={newUsername}
                onChange={(e) => setNewUsername(e.target.value)}
                placeholder="alice"
                className="font-mono"
                disabled={addSubmitting}
              />
            </div>

            <div>
              <label
                htmlFor="add-display-name"
                className="mb-1 block text-xs font-medium text-foreground-default"
              >
                Display name
              </label>
              <Input
                id="add-display-name"
                value={newDisplayName}
                onChange={(e) => setNewDisplayName(e.target.value)}
                placeholder="Alice Lovelace"
                disabled={addSubmitting}
              />
            </div>
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label
                htmlFor="add-email"
                className="mb-1 block text-xs font-medium text-foreground-default"
              >
                Email
              </label>
              <Input
                id="add-email"
                type="email"
                required
                value={newEmail}
                onChange={(e) => setNewEmail(e.target.value)}
                placeholder="alice@example.com"
                disabled={addSubmitting}
              />
            </div>

            <div>
              <label
                htmlFor="add-role"
                className="mb-1 block text-xs font-medium text-foreground-default"
              >
                Role
              </label>
              <select
                id="add-role"
                value={newRole}
                onChange={(e) => setNewRole(e.target.value as UserRole)}
                disabled={addSubmitting}
                className="h-8 w-full rounded-md border border-border-default bg-background-default px-2.5 text-[13px] text-foreground-default focus:border-border-focus focus:outline-none focus:ring-2 focus:ring-border-focus/25"
              >
                <option value="user">User</option>
                <option value="admin">Admin</option>
              </select>
            </div>
          </div>

          <p className="text-[11px] text-foreground-muted">
            {instance.name} emails the user their username and a one-time link
            to choose a password.
          </p>

          <div className="flex items-center justify-end gap-2 pt-2">
            <Button
              variant="default"
              size="md"
              onClick={() => setAddModalOpen(false)}
              disabled={addSubmitting}
            >
              Cancel
            </Button>
            <Button
              type="submit"
              variant="primary"
              size="md"
              disabled={addSubmitting}
            >
              {addSubmitting ? "Creating…" : "Create user"}
            </Button>
          </div>
        </form>
      </Modal>

      {/* Reset Password / Invite Modal */}
      <Modal
        open={resetTarget !== null && !confirmRequest}
        onClose={() => !resetSubmitting && setResetTarget(null)}
        title={
          resetTarget
            ? `Reset access for @${resetTarget.username}`
            : "Reset access"
        }
        description="Sign the user out everywhere and email them a new one-time link to choose a password."
        size="md"
      >
        <form onSubmit={handleResetUser} className="space-y-4">
          {resetError ? (
            <div
              role="alert"
              className="flex items-start gap-2 rounded-md border border-foreground-danger/25 bg-background-danger-subtle px-3 py-2 text-xs text-foreground-danger"
            >
              <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
              <span>{resetError}</span>
            </div>
          ) : null}

          <p className="text-xs text-foreground-muted">
            Their current password keeps working until they use the new link.
          </p>

          <div className="flex items-center justify-end gap-2 pt-2">
            <Button
              variant="default"
              size="md"
              onClick={() => setResetTarget(null)}
              disabled={resetSubmitting}
            >
              Cancel
            </Button>
            <Button
              type="submit"
              variant="primary"
              size="md"
              disabled={resetSubmitting}
            >
              {resetSubmitting ? "Sending…" : "Send reset link"}
            </Button>
          </div>
        </form>
      </Modal>

      {/* Reset two-factor modal */}
      <Modal
        open={twoFactorTarget !== null && !confirmRequest}
        onClose={() => !twoFactorSubmitting && setTwoFactorTarget(null)}
        title={
          twoFactorTarget
            ? `Reset two-factor for @${twoFactorTarget.username}`
            : "Reset two-factor"
        }
        description="Turn off the authenticator app, email codes, and recovery codes for this user."
        size="md"
      >
        <form onSubmit={handleResetTwoFactor} className="space-y-4">
          {twoFactorError ? (
            <div
              role="alert"
              className="flex items-start gap-2 rounded-md border border-foreground-danger/25 bg-background-danger-subtle px-3 py-2 text-xs text-foreground-danger"
            >
              <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
              <span>{twoFactorError}</span>
            </div>
          ) : null}

          <p className="text-xs text-foreground-muted">
            The user can then sign in with just a password. Only do this after
            you have confirmed who is asking. They can turn two-factor on again
            in Settings.
          </p>

          <div className="flex items-center justify-end gap-2 pt-2">
            <Button
              variant="default"
              size="md"
              onClick={() => setTwoFactorTarget(null)}
              disabled={twoFactorSubmitting}
            >
              Cancel
            </Button>
            <Button
              type="submit"
              variant="primary"
              size="md"
              disabled={twoFactorSubmitting}
            >
              {twoFactorSubmitting ? "Resetting…" : "Reset two-factor"}
            </Button>
          </div>
        </form>
      </Modal>
    </PageContainer>
  );
}
