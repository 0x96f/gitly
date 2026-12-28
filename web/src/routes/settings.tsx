import {
  useEffect,
  useRef,
  useState,
  type ChangeEvent,
  type FormEvent,
} from "react";
import { pageTitle } from "~/lib/instance";
import { createFileRoute, redirect, useRouter } from "@tanstack/react-router";
import {
  AlertCircle,
  Check,
  CheckCircle2,
  Copy,
  Key,
  KeyRound,
  Plus,
  ShieldCheck,
  Trash2,
  User as UserIcon,
  X,
} from "lucide-react";
import { PageContainer } from "~/components/shell";
import { TwoFactorSection } from "~/components/settings";
import {
  Avatar,
  Badge,
  Button,
  FolderTab,
  FolderTabs,
  Input,
  RelativeTime,
  Textarea,
} from "~/components/ui";
import { api } from "~/lib/api";
import { ApiError } from "~/lib/api/client";
import { getSettingsDataFn } from "~/lib/auth-server";
import type { PersonalAccessToken, SSHKey } from "~/lib/types/user";

type SettingsTab = "profile" | "security" | "ssh-keys" | "tokens";

interface SettingsSearch {
  tab?: SettingsTab;
}

export const Route = createFileRoute("/settings")({
  validateSearch: (search: Record<string, unknown>): SettingsSearch => {
    const raw = search.tab;
    if (
      raw === "profile" ||
      raw === "security" ||
      raw === "ssh-keys" ||
      raw === "tokens"
    ) {
      return { tab: raw };
    }
    return {};
  },
  beforeLoad: ({ context }) => {
    if (!context.currentUser) {
      throw redirect({ to: "/login", search: { return_url: "/settings" } });
    }
  },
  loader: async () => {
    return getSettingsDataFn();
  },
  head: ({ matches }) => ({
    meta: [{ title: pageTitle(matches, "Settings") }],
  }),
  component: SettingsPage,
});

function SettingsPage() {
  const { currentUser } = Route.useRouteContext();
  const { tab: initialTab } = Route.useSearch();
  const initialData = Route.useLoaderData();
  const router = useRouter();

  const [activeTab, setActiveTab] = useState<SettingsTab>(
    initialTab ?? "profile",
  );

  // Profile state
  const [displayName, setDisplayName] = useState(
    currentUser?.display_name ?? "",
  );
  const [profileSaving, setProfileSaving] = useState(false);
  const [profileStatus, setProfileStatus] = useState<{
    type: "ok" | "error";
    message: string;
  } | null>(null);

  // Avatar state
  const avatarInputRef = useRef<HTMLInputElement>(null);
  const [avatarFile, setAvatarFile] = useState<File | null>(null);
  const [avatarBusy, setAvatarBusy] = useState<"upload" | "remove" | null>(
    null,
  );
  const [avatarStatus, setAvatarStatus] = useState<{
    type: "ok" | "error";
    message: string;
  } | null>(null);
  // Object URL for the picked file, so the avatar shows it before upload.
  const [avatarPreview, setAvatarPreview] = useState<string | null>(null);
  useEffect(() => {
    if (!avatarFile) {
      setAvatarPreview(null);
      return;
    }
    const url = URL.createObjectURL(avatarFile);
    setAvatarPreview(url);
    return () => URL.revokeObjectURL(url);
  }, [avatarFile]);

  // Password state
  const [currentPassword, setCurrentPassword] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [passwordSaving, setPasswordSaving] = useState(false);
  const [passwordStatus, setPasswordStatus] = useState<{
    type: "ok" | "error";
    message: string;
  } | null>(null);

  // SSH keys state
  const [sshKeys, setSshKeys] = useState<SSHKey[]>(initialData.keys);
  const [keyTitle, setKeyTitle] = useState("");
  const [keyBody, setKeyBody] = useState("");
  const [keySubmitting, setKeySubmitting] = useState(false);
  const [keyError, setKeyError] = useState<string | null>(null);
  const [deletingKeyId, setDeletingKeyId] = useState<number | null>(null);

  // Access tokens state
  const [tokens, setTokens] = useState<PersonalAccessToken[]>(
    initialData.tokens,
  );
  const [tokenName, setTokenName] = useState("");
  const [scopeRead, setScopeRead] = useState(true);
  const [scopeWrite, setScopeWrite] = useState(false);
  const [expiryDays, setExpiryDays] = useState<string>("90");
  const [tokenSubmitting, setTokenSubmitting] = useState(false);
  const [tokenError, setTokenError] = useState<string | null>(null);
  const [revokingTokenId, setRevokingTokenId] = useState<number | null>(null);
  const [createdPlaintextToken, setCreatedPlaintextToken] = useState<{
    name: string;
    value: string;
  } | null>(null);
  const [copiedToken, setCopiedToken] = useState(false);

  if (!currentUser) {
    return null;
  }

  const handleSaveProfile = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (profileSaving) return;

    const trimmed = displayName.trim();
    if (!trimmed) {
      setProfileStatus({
        type: "error",
        message: "Display name cannot be empty.",
      });
      return;
    }

    setProfileSaving(true);
    setProfileStatus(null);

    try {
      await api.user.updateProfile({ display_name: trimmed });
      await router.invalidate();
      setProfileStatus({ type: "ok", message: "Profile updated." });
    } catch (err) {
      setProfileStatus({
        type: "error",
        message:
          err instanceof ApiError ? err.message : "Failed to update profile.",
      });
    } finally {
      setProfileSaving(false);
    }
  };

  const handleAvatarPick = (event: ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0] ?? null;
    setAvatarStatus(null);
    if (
      file &&
      ((file.type !== "image/png" && file.type !== "image/jpeg") ||
        file.size > 1024 * 1024)
    ) {
      setAvatarFile(null);
      event.target.value = "";
      setAvatarStatus({
        type: "error",
        message: "Avatar must be a PNG or JPEG under 1 MB",
      });
      return;
    }
    setAvatarFile(file);
  };

  const handleAvatarUpload = async () => {
    if (!avatarFile || avatarBusy) return;
    setAvatarBusy("upload");
    setAvatarStatus(null);
    try {
      await api.user.uploadAvatar(avatarFile);
      await router.invalidate();
      setAvatarFile(null);
      if (avatarInputRef.current) avatarInputRef.current.value = "";
      setAvatarStatus({ type: "ok", message: "Avatar updated." });
    } catch (err) {
      setAvatarStatus({
        type: "error",
        message:
          err instanceof ApiError ? err.message : "Failed to upload avatar.",
      });
    } finally {
      setAvatarBusy(null);
    }
  };

  const handleAvatarRemove = async () => {
    if (avatarBusy) return;
    setAvatarBusy("remove");
    setAvatarStatus(null);
    try {
      await api.user.deleteAvatar();
      await router.invalidate();
      setAvatarFile(null);
      if (avatarInputRef.current) avatarInputRef.current.value = "";
      setAvatarStatus({ type: "ok", message: "Avatar removed." });
    } catch (err) {
      setAvatarStatus({
        type: "error",
        message:
          err instanceof ApiError ? err.message : "Failed to remove avatar.",
      });
    } finally {
      setAvatarBusy(null);
    }
  };

  const handleChangePassword = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (passwordSaving) return;

    if (newPassword.length < 8) {
      setPasswordStatus({
        type: "error",
        message: "New password must be at least 8 characters long.",
      });
      return;
    }
    if (newPassword !== confirmPassword) {
      setPasswordStatus({
        type: "error",
        message: "New passwords do not match.",
      });
      return;
    }

    setPasswordSaving(true);
    setPasswordStatus(null);

    try {
      await api.auth.changePassword({
        current_password: currentPassword,
        new_password: newPassword,
      });
      setCurrentPassword("");
      setNewPassword("");
      setConfirmPassword("");
      setPasswordStatus({
        type: "ok",
        message: "Password updated successfully.",
      });
    } catch (err) {
      setPasswordStatus({
        type: "error",
        message:
          err instanceof ApiError ? err.message : "Failed to update password.",
      });
    } finally {
      setPasswordSaving(false);
    }
  };

  const handleAddSSHKey = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (keySubmitting) return;

    const title = keyTitle.trim();
    const publicKey = keyBody.trim();
    if (!title || !publicKey) {
      setKeyError("Title and SSH public key are required.");
      return;
    }

    setKeySubmitting(true);
    setKeyError(null);

    try {
      const res = await api.user.addSSHKey({ title, public_key: publicKey });
      setSshKeys((prev) => [res.key, ...prev]);
      setKeyTitle("");
      setKeyBody("");
    } catch (err) {
      setKeyError(
        err instanceof ApiError ? err.message : "Failed to add SSH key.",
      );
    } finally {
      setKeySubmitting(false);
    }
  };

  const handleDeleteSSHKey = async (id: number) => {
    if (deletingKeyId !== null) return;
    setDeletingKeyId(id);
    setKeyError(null);
    try {
      await api.user.deleteSSHKey(id);
      setSshKeys((prev) => prev.filter((k) => k.id !== id));
    } catch (err) {
      setKeyError(
        err instanceof ApiError ? err.message : "Failed to delete SSH key.",
      );
    } finally {
      setDeletingKeyId(null);
    }
  };

  const handleCreateToken = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (tokenSubmitting) return;

    const name = tokenName.trim();
    const scopes: string[] = [];
    if (scopeRead) scopes.push("repo:read");
    if (scopeWrite) scopes.push("repo:write");

    if (!name) {
      setTokenError("Token name is required.");
      return;
    }
    if (scopes.length === 0) {
      setTokenError("Select at least one scope.");
      return;
    }

    const parsedExpiry =
      expiryDays === "never" ? undefined : Number(expiryDays);
    if (
      parsedExpiry !== undefined &&
      (!Number.isFinite(parsedExpiry) || parsedExpiry <= 0)
    ) {
      setTokenError("Expiration must be a positive number of days.");
      return;
    }

    setTokenSubmitting(true);
    setTokenError(null);

    try {
      const res = await api.user.createToken({
        name,
        scopes,
        ...(parsedExpiry !== undefined
          ? { expires_in_days: parsedExpiry }
          : {}),
      });
      setTokens((prev) => [res.token, ...prev]);
      setCreatedPlaintextToken({
        name: res.token.name,
        value: res.plaintext_token,
      });
      setCopiedToken(false);
      setTokenName("");
    } catch (err) {
      setTokenError(
        err instanceof ApiError
          ? err.message
          : "Failed to create access token.",
      );
    } finally {
      setTokenSubmitting(false);
    }
  };

  const handleRevokeToken = async (id: number) => {
    if (revokingTokenId !== null) return;
    setRevokingTokenId(id);
    setTokenError(null);
    try {
      await api.user.deleteToken(id);
      setTokens((prev) => prev.filter((t) => t.id !== id));
    } catch (err) {
      setTokenError(
        err instanceof ApiError
          ? err.message
          : "Failed to revoke access token.",
      );
    } finally {
      setRevokingTokenId(null);
    }
  };

  const handleCopyPlaintextToken = async (value: string) => {
    try {
      await navigator.clipboard.writeText(value);
      setCopiedToken(true);
      window.setTimeout(() => setCopiedToken(false), 2000);
    } catch {
      // Ignore clipboard failures
    }
  };

  return (
    <PageContainer>
      <div className="mb-5 flex items-center gap-3">
        <Avatar
          username={currentUser.username}
          src={currentUser.avatar_url}
          name={currentUser.display_name}
          size="lg"
        />
        <div className="min-w-0">
          <h1 className="text-lg font-semibold tracking-tight text-foreground-default">
            Account settings
          </h1>
          <p className="text-xs text-foreground-muted">
            <span className="font-mono">@{currentUser.username}</span>
            {currentUser.email ? ` · ${currentUser.email}` : ""}
          </p>
        </div>
      </div>

      <FolderTabs label="Settings sections">
        <FolderTab
          active={activeTab === "profile"}
          onClick={() => setActiveTab("profile")}
          icon={UserIcon}
        >
          Profile &amp; Password
        </FolderTab>
        <FolderTab
          active={activeTab === "security"}
          onClick={() => setActiveTab("security")}
          icon={ShieldCheck}
        >
          Two-factor
        </FolderTab>
        <FolderTab
          active={activeTab === "ssh-keys"}
          onClick={() => setActiveTab("ssh-keys")}
          icon={Key}
          count={sshKeys.length}
        >
          SSH Keys
        </FolderTab>
        <FolderTab
          active={activeTab === "tokens"}
          onClick={() => setActiveTab("tokens")}
          icon={KeyRound}
          count={tokens.length}
        >
          Access Tokens
        </FolderTab>
      </FolderTabs>

      <div className="tngl-card">
        {activeTab === "profile" ? (
          <div className="divide-y divide-border-default">
            <section className="p-5 sm:p-6">
              <h2 className="text-sm font-semibold text-foreground-default">
                Profile
              </h2>
              <p className="mt-0.5 text-xs text-foreground-muted">
                Update how your name appears across repositories, commits, and
                discussions.
              </p>

              <form
                onSubmit={handleSaveProfile}
                className="mt-4 max-w-md space-y-3.5"
              >
                {profileStatus ? (
                  <div
                    role="status"
                    className={[
                      "flex items-center gap-2 rounded-md border px-3 py-2 text-xs",
                      profileStatus.type === "ok"
                        ? "border-foreground-success/25 bg-background-success-subtle text-foreground-success"
                        : "border-foreground-danger/25 bg-background-danger-subtle text-foreground-danger",
                    ].join(" ")}
                  >
                    {profileStatus.type === "ok" ? (
                      <CheckCircle2 className="size-3.5 shrink-0" />
                    ) : (
                      <AlertCircle className="size-3.5 shrink-0" />
                    )}
                    <span>{profileStatus.message}</span>
                  </div>
                ) : null}

                <div>
                  <label
                    htmlFor="settings-username"
                    className="mb-1 block text-xs font-medium text-foreground-default"
                  >
                    Username
                  </label>
                  <Input
                    id="settings-username"
                    value={currentUser.username}
                    disabled
                    className="font-mono"
                  />
                </div>

                <div>
                  <label
                    htmlFor="settings-display-name"
                    className="mb-1 block text-xs font-medium text-foreground-default"
                  >
                    Display name
                  </label>
                  <Input
                    id="settings-display-name"
                    value={displayName}
                    onChange={(e) => setDisplayName(e.target.value)}
                    placeholder="Your display name"
                    disabled={profileSaving}
                  />
                </div>

                <div>
                  <Button
                    type="submit"
                    variant="primary"
                    size="md"
                    disabled={profileSaving}
                  >
                    {profileSaving ? "Saving…" : "Save profile"}
                  </Button>
                </div>
              </form>
            </section>

            <section className="p-5 sm:p-6">
              <h2 className="text-sm font-semibold text-foreground-default">
                Avatar
              </h2>
              <p className="mt-0.5 text-xs text-foreground-muted">
                Upload a PNG or JPEG image under 1 MB.
              </p>

              <div className="mt-4 max-w-md space-y-3.5">
                {avatarStatus ? (
                  <div
                    role="status"
                    className={[
                      "flex items-center gap-2 rounded-md border px-3 py-2 text-xs",
                      avatarStatus.type === "ok"
                        ? "border-foreground-success/25 bg-background-success-subtle text-foreground-success"
                        : "border-foreground-danger/25 bg-background-danger-subtle text-foreground-danger",
                    ].join(" ")}
                  >
                    {avatarStatus.type === "ok" ? (
                      <CheckCircle2 className="size-3.5 shrink-0" />
                    ) : (
                      <AlertCircle className="size-3.5 shrink-0" />
                    )}
                    <span>{avatarStatus.message}</span>
                  </div>
                ) : null}

                <div className="flex items-center gap-4">
                  <Avatar
                    username={currentUser.username}
                    src={avatarPreview ?? currentUser.avatar_url}
                    name={currentUser.display_name}
                    size="xl"
                  />
                  <input
                    ref={avatarInputRef}
                    type="file"
                    accept="image/png,image/jpeg"
                    aria-label="Avatar image"
                    onChange={handleAvatarPick}
                    disabled={avatarBusy !== null}
                    className="hidden"
                  />
                  {avatarFile ? (
                    <span className="min-w-0 truncate text-xs text-foreground-muted">
                      {avatarFile.name}
                    </span>
                  ) : null}
                </div>

                <div className="flex items-center gap-2">
                  <Button
                    type="button"
                    size="md"
                    onClick={() => avatarInputRef.current?.click()}
                    disabled={avatarBusy !== null}
                  >
                    Choose file
                  </Button>
                  <Button
                    type="button"
                    variant="primary"
                    size="md"
                    onClick={handleAvatarUpload}
                    disabled={!avatarFile || avatarBusy !== null}
                  >
                    {avatarBusy === "upload" ? "Uploading…" : "Upload"}
                  </Button>
                  {currentUser.avatar_url ? (
                    <Button
                      type="button"
                      size="md"
                      onClick={handleAvatarRemove}
                      disabled={avatarBusy !== null}
                    >
                      {avatarBusy === "remove" ? "Removing…" : "Remove"}
                    </Button>
                  ) : null}
                </div>
              </div>
            </section>

            <section className="p-5 sm:p-6">
              <h2 className="text-sm font-semibold text-foreground-default">
                Change password
              </h2>
              <p className="mt-0.5 text-xs text-foreground-muted">
                Use a strong password of at least 8 characters.
              </p>

              <form
                onSubmit={handleChangePassword}
                className="mt-4 max-w-md space-y-3.5"
              >
                {passwordStatus ? (
                  <div
                    role="status"
                    className={[
                      "flex items-center gap-2 rounded-md border px-3 py-2 text-xs",
                      passwordStatus.type === "ok"
                        ? "border-foreground-success/25 bg-background-success-subtle text-foreground-success"
                        : "border-foreground-danger/25 bg-background-danger-subtle text-foreground-danger",
                    ].join(" ")}
                  >
                    {passwordStatus.type === "ok" ? (
                      <CheckCircle2 className="size-3.5 shrink-0" />
                    ) : (
                      <AlertCircle className="size-3.5 shrink-0" />
                    )}
                    <span>{passwordStatus.message}</span>
                  </div>
                ) : null}

                <div>
                  <label
                    htmlFor="settings-current-password"
                    className="mb-1 block text-xs font-medium text-foreground-default"
                  >
                    Current password
                  </label>
                  <Input
                    id="settings-current-password"
                    type="password"
                    autoComplete="current-password"
                    required
                    value={currentPassword}
                    onChange={(e) => setCurrentPassword(e.target.value)}
                    disabled={passwordSaving}
                  />
                </div>

                <div>
                  <label
                    htmlFor="settings-new-password"
                    className="mb-1 block text-xs font-medium text-foreground-default"
                  >
                    New password
                  </label>
                  <Input
                    id="settings-new-password"
                    type="password"
                    autoComplete="new-password"
                    required
                    minLength={8}
                    value={newPassword}
                    onChange={(e) => setNewPassword(e.target.value)}
                    placeholder="At least 8 characters"
                    disabled={passwordSaving}
                  />
                </div>

                <div>
                  <label
                    htmlFor="settings-confirm-password"
                    className="mb-1 block text-xs font-medium text-foreground-default"
                  >
                    Confirm new password
                  </label>
                  <Input
                    id="settings-confirm-password"
                    type="password"
                    autoComplete="new-password"
                    required
                    minLength={8}
                    value={confirmPassword}
                    onChange={(e) => setConfirmPassword(e.target.value)}
                    disabled={passwordSaving}
                  />
                </div>

                <div>
                  <Button
                    type="submit"
                    variant="default"
                    size="md"
                    disabled={passwordSaving}
                  >
                    {passwordSaving ? "Updating…" : "Update password"}
                  </Button>
                </div>
              </form>
            </section>
          </div>
        ) : null}

        {activeTab === "security" ? <TwoFactorSection /> : null}

        {activeTab === "ssh-keys" ? (
          <div className="divide-y divide-border-default">
            <section className="p-5 sm:p-6">
              <div className="flex items-center justify-between gap-2">
                <div>
                  <h2 className="text-sm font-semibold text-foreground-default">
                    SSH keys
                  </h2>
                  <p className="mt-0.5 text-xs text-foreground-muted">
                    Authenticate Git operations over SSH using your public keys.
                  </p>
                </div>
              </div>

              {keyError ? (
                <div
                  role="alert"
                  className="mt-4 flex items-center gap-2 rounded-md border border-foreground-danger/25 bg-background-danger-subtle px-3 py-2 text-xs text-foreground-danger"
                >
                  <AlertCircle className="size-3.5 shrink-0" />
                  <span>{keyError}</span>
                </div>
              ) : null}

              {sshKeys.length === 0 ? (
                <div className="mt-4 rounded-md border border-dashed border-border-default bg-background-subtle/50 px-4 py-7 text-center text-xs text-foreground-muted">
                  No SSH keys added yet. Add a key below to push and pull over
                  SSH.
                </div>
              ) : (
                <ul className="mt-4 divide-y divide-border-subtle rounded-md border border-border-default">
                  {sshKeys.map((key) => (
                    <li
                      key={key.id}
                      className="flex flex-wrap items-center justify-between gap-3 px-3.5 py-3"
                    >
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-2">
                          <Key className="size-3.5 shrink-0 text-foreground-subtle" />
                          <span className="truncate text-[13px] font-medium text-foreground-default">
                            {key.title}
                          </span>
                        </div>
                        <div className="mt-1 truncate font-mono text-[11px] text-foreground-muted">
                          {key.fingerprint}
                        </div>
                        <div className="mt-1 flex flex-wrap items-center gap-x-3 text-[11px] text-foreground-subtle">
                          <span>
                            Added <RelativeTime date={key.created_at} />
                          </span>
                          <span>
                            Last used{" "}
                            <RelativeTime
                              date={key.last_used_at}
                              fallback="never"
                            />
                          </span>
                        </div>
                      </div>

                      <Button
                        variant="ghost"
                        size="sm"
                        disabled={deletingKeyId === key.id}
                        onClick={() => void handleDeleteSSHKey(key.id)}
                        className="text-foreground-danger hover:bg-background-danger-subtle hover:text-foreground-danger"
                      >
                        <Trash2 className="size-3.5" />
                        <span>
                          {deletingKeyId === key.id ? "Removing…" : "Delete"}
                        </span>
                      </Button>
                    </li>
                  ))}
                </ul>
              )}
            </section>

            <section className="p-5 sm:p-6">
              <h3 className="text-sm font-semibold text-foreground-default">
                Add SSH key
              </h3>
              <form
                onSubmit={handleAddSSHKey}
                className="mt-3.5 max-w-xl space-y-3.5"
              >
                <div>
                  <label
                    htmlFor="ssh-key-title"
                    className="mb-1 block text-xs font-medium text-foreground-default"
                  >
                    Title
                  </label>
                  <Input
                    id="ssh-key-title"
                    required
                    value={keyTitle}
                    onChange={(e) => setKeyTitle(e.target.value)}
                    placeholder="Work laptop"
                    disabled={keySubmitting}
                  />
                </div>

                <div>
                  <label
                    htmlFor="ssh-key-body"
                    className="mb-1 block text-xs font-medium text-foreground-default"
                  >
                    Public key
                  </label>
                  <Textarea
                    id="ssh-key-body"
                    required
                    rows={4}
                    value={keyBody}
                    onChange={(e) => setKeyBody(e.target.value)}
                    placeholder="ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI... user@host"
                    className="font-mono text-xs"
                    disabled={keySubmitting}
                  />
                </div>

                <div>
                  <Button
                    type="submit"
                    variant="primary"
                    size="md"
                    disabled={keySubmitting}
                  >
                    <Plus className="size-3.5" />
                    <span>{keySubmitting ? "Adding key…" : "Add SSH key"}</span>
                  </Button>
                </div>
              </form>
            </section>
          </div>
        ) : null}

        {activeTab === "tokens" ? (
          <div className="divide-y divide-border-default">
            <section className="p-5 sm:p-6">
              <h2 className="text-sm font-semibold text-foreground-default">
                Personal access tokens
              </h2>
              <p className="mt-0.5 text-xs text-foreground-muted">
                Use personal access tokens instead of your password for HTTPS
                Git operations and API requests.
              </p>

              {createdPlaintextToken ? (
                <div className="mt-4 rounded-md border border-foreground-info/35 bg-background-info-subtle p-4">
                  <div className="flex items-start justify-between gap-3">
                    <div className="min-w-0 flex-1">
                      <div className="text-xs font-semibold text-foreground-info">
                        New token created: {createdPlaintextToken.name}
                      </div>
                      <p className="mt-0.5 text-xs text-foreground-muted">
                        Copy this token now - for security, it will not be
                        displayed again.
                      </p>
                      <div className="mt-2.5 flex flex-wrap items-center gap-2">
                        <code className="block max-w-full overflow-x-auto rounded border border-border-default bg-background-default px-2.5 py-1.5 font-mono text-xs text-foreground-default select-all">
                          {createdPlaintextToken.value}
                        </code>
                        <Button
                          size="sm"
                          variant="default"
                          onClick={() =>
                            handleCopyPlaintextToken(
                              createdPlaintextToken.value,
                            )
                          }
                        >
                          {copiedToken ? (
                            <>
                              <Check className="size-3.5 text-foreground-success" />
                              <span>Copied</span>
                            </>
                          ) : (
                            <>
                              <Copy className="size-3.5" />
                              <span>Copy</span>
                            </>
                          )}
                        </Button>
                      </div>
                    </div>
                    <button
                      type="button"
                      onClick={() => setCreatedPlaintextToken(null)}
                      aria-label="Dismiss token"
                      className="inline-flex size-6 shrink-0 items-center justify-center rounded text-foreground-muted hover:bg-background-default/60 hover:text-foreground-default cursor-pointer"
                    >
                      <X className="size-3.5" />
                    </button>
                  </div>
                </div>
              ) : null}

              {tokenError ? (
                <div
                  role="alert"
                  className="mt-4 flex items-center gap-2 rounded-md border border-foreground-danger/25 bg-background-danger-subtle px-3 py-2 text-xs text-foreground-danger"
                >
                  <AlertCircle className="size-3.5 shrink-0" />
                  <span>{tokenError}</span>
                </div>
              ) : null}

              {tokens.length === 0 ? (
                <div className="mt-4 rounded-md border border-dashed border-border-default bg-background-subtle/50 px-4 py-7 text-center text-xs text-foreground-muted">
                  No personal access tokens yet.
                </div>
              ) : (
                <ul className="mt-4 divide-y divide-border-subtle rounded-md border border-border-default">
                  {tokens.map((token) => (
                    <li
                      key={token.id}
                      className="flex flex-wrap items-center justify-between gap-3 px-3.5 py-3"
                    >
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="text-[13px] font-medium text-foreground-default">
                            {token.name}
                          </span>
                          <code className="rounded bg-background-inset px-1.5 py-0.5 font-mono text-[11px] text-foreground-muted">
                            {token.token_prefix}…
                          </code>
                          {token.scopes.map((scope) => (
                            <Badge
                              key={scope}
                              variant="default"
                              className="font-mono"
                            >
                              {scope}
                            </Badge>
                          ))}
                        </div>
                        <div className="mt-1 flex flex-wrap items-center gap-x-3 text-[11px] text-foreground-subtle">
                          <span>
                            Created <RelativeTime date={token.created_at} />
                          </span>
                          <span>
                            {token.expires_at ? (
                              <>
                                Expires <RelativeTime date={token.expires_at} />
                              </>
                            ) : (
                              "No expiration"
                            )}
                          </span>
                          <span>
                            Last used{" "}
                            <RelativeTime
                              date={token.last_used_at}
                              fallback="never"
                            />
                          </span>
                        </div>
                      </div>

                      <Button
                        variant="ghost"
                        size="sm"
                        disabled={revokingTokenId === token.id}
                        onClick={() => void handleRevokeToken(token.id)}
                        className="text-foreground-danger hover:bg-background-danger-subtle hover:text-foreground-danger"
                      >
                        <Trash2 className="size-3.5" />
                        <span>
                          {revokingTokenId === token.id
                            ? "Revoking…"
                            : "Revoke"}
                        </span>
                      </Button>
                    </li>
                  ))}
                </ul>
              )}
            </section>

            <section className="p-5 sm:p-6">
              <h3 className="text-sm font-semibold text-foreground-default">
                Generate new token
              </h3>
              <form
                onSubmit={handleCreateToken}
                className="mt-3.5 max-w-xl space-y-4"
              >
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div>
                    <label
                      htmlFor="token-name"
                      className="mb-1 block text-xs font-medium text-foreground-default"
                    >
                      Token name
                    </label>
                    <Input
                      id="token-name"
                      required
                      value={tokenName}
                      onChange={(e) => setTokenName(e.target.value)}
                      placeholder="CI deploy or CLI"
                      disabled={tokenSubmitting}
                    />
                  </div>

                  <div>
                    <label
                      htmlFor="token-expiry"
                      className="mb-1 block text-xs font-medium text-foreground-default"
                    >
                      Expiration
                    </label>
                    <select
                      id="token-expiry"
                      value={expiryDays}
                      onChange={(e) => setExpiryDays(e.target.value)}
                      disabled={tokenSubmitting}
                      className="h-8 w-full rounded-md border border-border-default bg-background-default px-2.5 text-[13px] text-foreground-default focus:border-border-focus focus:outline-none focus:ring-2 focus:ring-border-focus/25"
                    >
                      <option value="7">7 days</option>
                      <option value="30">30 days</option>
                      <option value="90">90 days</option>
                      <option value="365">1 year</option>
                      <option value="never">No expiration</option>
                    </select>
                  </div>
                </div>

                <div>
                  <span className="mb-1.5 block text-xs font-medium text-foreground-default">
                    Scopes
                  </span>
                  <div className="space-y-2 rounded-md border border-border-default bg-background-subtle/50 p-3">
                    <label className="flex cursor-pointer items-start gap-2.5">
                      <input
                        type="checkbox"
                        checked={scopeRead}
                        onChange={(e) => setScopeRead(e.target.checked)}
                        className="mt-0.5 accent-[var(--color-background-info-emphasis)]"
                      />
                      <div>
                        <div className="font-mono text-xs font-medium text-foreground-default">
                          repo:read
                        </div>
                        <div className="text-[11px] text-foreground-muted">
                          Clone repositories, browse code, and read issues and
                          pull requests.
                        </div>
                      </div>
                    </label>

                    <label className="flex cursor-pointer items-start gap-2.5">
                      <input
                        type="checkbox"
                        checked={scopeWrite}
                        onChange={(e) => {
                          setScopeWrite(e.target.checked);
                          if (e.target.checked) setScopeRead(true);
                        }}
                        className="mt-0.5 accent-[var(--color-background-info-emphasis)]"
                      />
                      <div>
                        <div className="font-mono text-xs font-medium text-foreground-default">
                          repo:write
                        </div>
                        <div className="text-[11px] text-foreground-muted">
                          Push commits, create repositories, and manage issues
                          and pull requests.
                        </div>
                      </div>
                    </label>
                  </div>
                </div>

                <div>
                  <Button
                    type="submit"
                    variant="primary"
                    size="md"
                    disabled={tokenSubmitting}
                  >
                    <Plus className="size-3.5" />
                    <span>
                      {tokenSubmitting ? "Generating…" : "Generate token"}
                    </span>
                  </Button>
                </div>
              </form>
            </section>
          </div>
        ) : null}
      </div>
    </PageContainer>
  );
}
