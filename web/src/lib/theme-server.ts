import { createServerFn } from "@tanstack/react-start";
import { getRequestHeader } from "@tanstack/react-start/server";
import { getThemeMode, type ThemeMode } from "./theme";

export const getThemeModeFn = createServerFn({ method: "GET" }).handler(
  async (): Promise<ThemeMode> => {
    const cookie = getRequestHeader("cookie") ?? undefined;
    return getThemeMode(cookie);
  },
);
