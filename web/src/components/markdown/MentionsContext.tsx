import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useState,
} from "react";

const noMentions: ReadonlySet<string> = new Set();

// MentionsContext holds the lowercase usernames that MarkdownView may link as
// @mentions. Issue and pull request pages provide the `mentioned_users` the
// API returned. Elsewhere (READMEs, file previews) it is empty, so no mention
// is linked.
const MentionsContext = createContext<ReadonlySet<string>>(noMentions);

export const MentionsProvider = MentionsContext.Provider;

export function useMentions(): ReadonlySet<string> {
  return useContext(MentionsContext);
}

// useMentionedUsers keeps the set of linkable usernames for a page. It starts
// from the names the page loaded with, resets when those change (navigating
// to another thread), and add() merges names from later API responses, such
// as a new or edited comment.
export function useMentionedUsers(initial: readonly string[] | undefined) {
  const [names, setNames] = useState<ReadonlySet<string>>(
    () => new Set(initial ?? []),
  );
  useEffect(() => {
    setNames(new Set(initial ?? []));
  }, [initial]);
  const add = useCallback((more: readonly string[] | undefined) => {
    if (!more?.length) return;
    setNames((prev) =>
      more.every((n) => prev.has(n)) ? prev : new Set([...prev, ...more]),
    );
  }, []);
  return [names, add] as const;
}
