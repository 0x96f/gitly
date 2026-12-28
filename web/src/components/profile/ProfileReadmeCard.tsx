import { lazy, Suspense, useMemo, useState } from "react";
import { Pencil } from "lucide-react";
import { MarkdownView, MentionsProvider } from "~/components/markdown";
import { Button } from "~/components/ui";
import type { ProfileReadmeResponse } from "~/lib/types/api";

// The editor pulls in Lexical, so it loads only after the owner clicks Edit.
const ProfileReadmeEditor = lazy(() => import("./ProfileReadmeEditor"));

interface ProfileReadmeCardProps {
  username: string;
  readme: string;
  mentionedUsers: string[];
  isSelf: boolean;
  onSaved: (res: ProfileReadmeResponse) => void;
}

// The profile README card. Visitors see it only when a README exists. The
// owner can also add or edit it in place.
export function ProfileReadmeCard({
  username,
  readme,
  mentionedUsers,
  isSelf,
  onSaved,
}: ProfileReadmeCardProps) {
  const [editing, setEditing] = useState(false);
  const mentions = useMemo(() => new Set(mentionedUsers), [mentionedUsers]);
  const hasReadme = readme.trim().length > 0;

  if (editing && isSelf) {
    return (
      <div className="tngl-card mb-6 p-4">
        <Suspense
          fallback={
            <div className="py-6 text-center text-[13px] text-foreground-muted">
              Loading editor…
            </div>
          }
        >
          <ProfileReadmeEditor
            initialValue={readme}
            onSaved={(res) => {
              onSaved(res);
              setEditing(false);
            }}
            onCancel={() => setEditing(false)}
          />
        </Suspense>
      </div>
    );
  }

  if (!hasReadme) {
    if (!isSelf) return null;
    return (
      <div className="mb-6 flex flex-wrap items-center justify-between gap-3 rounded-md border border-dashed border-border-default px-4 py-5">
        <p className="text-[13px] text-foreground-muted">
          Add a README to introduce yourself on your profile.
        </p>
        <Button variant="default" size="sm" onClick={() => setEditing(true)}>
          Add README
        </Button>
      </div>
    );
  }

  return (
    <div className="tngl-card mb-6 overflow-hidden">
      <div className="flex items-center justify-between gap-2 border-b border-border-default bg-background-subtle px-4 py-2">
        <span className="font-mono text-xs text-foreground-muted">
          {username} / README.md
        </span>
        {isSelf ? (
          <Button
            variant="default"
            size="sm"
            aria-label="Edit profile README"
            onClick={() => setEditing(true)}
          >
            <Pencil className="size-3.5" />
          </Button>
        ) : null}
      </div>
      <div className="p-4">
        <MentionsProvider value={mentions}>
          <MarkdownView content={readme} />
        </MentionsProvider>
      </div>
    </div>
  );
}
