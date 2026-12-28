import { createContext, useContext } from "react";
import type { Repo } from "~/lib/types/repo";
import type { User } from "~/lib/types/user";

export interface RepoContextValue {
  repo: Repo;
  currentUser: User | null;
  refreshRepo: () => Promise<void>;
  updateRepoLocal: (updater: (prev: Repo) => Repo) => void;
}

export const RepoContext = createContext<RepoContextValue | null>(null);

export function useRepoContext(): RepoContextValue {
  const ctx = useContext(RepoContext);
  if (!ctx) {
    throw new Error("useRepoContext must be used inside RepoFrame");
  }
  return ctx;
}

export function useRepo(): Repo {
  return useRepoContext().repo;
}
