import { createContext, useContext } from "react";
import type { InstanceInfo } from "./types/instance";

/** Used when the env vars are empty or invalid. Matches the backend defaults. */
export const DEFAULT_INSTANCE: InstanceInfo = {
  name: "Gitly",
  description: "Self-hosted git server and code collaboration",
};

export const InstanceContext = createContext<InstanceInfo>(DEFAULT_INSTANCE);

/** Returns the instance name and tagline loaded by the root route. */
export function useInstance(): InstanceInfo {
  return useContext(InstanceContext);
}

/**
 * Builds a document title like "Settings - The Forge" inside a route `head`
 * function. It reads the instance name from the root match. Pass no page to
 * get just the instance name.
 */
export function pageTitle(
  matches: ReadonlyArray<{ routeId: string; loaderData?: unknown }>,
  page?: string,
): string {
  const root = matches.find((m) => m.routeId === "__root__");
  const data = root?.loaderData as { instance?: InstanceInfo } | undefined;
  const name = data?.instance?.name || DEFAULT_INSTANCE.name;
  return page ? `${page} - ${name}` : name;
}
