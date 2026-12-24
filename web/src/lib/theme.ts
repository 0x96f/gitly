import {
  createContext,
  createElement,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from "react";

export type ThemeMode = "system" | "light" | "dark";
export type ResolvedTheme = "light" | "dark";

export const THEME_COOKIE_NAME = "gitly_theme";
const THEME_CHANGE_EVENT = "themechange";

export const THEME_INIT_SCRIPT = `(function(){try{var m=document.cookie.match(/(?:^|;\\s*)gitly_theme=(system|light|dark)(?:;|$)/);var mode=m?m[1]:'system';var dark=mode==='dark'||(mode==='system'&&window.matchMedia('(prefers-color-scheme: dark)').matches);var el=document.documentElement;el.classList.toggle('dark',dark);el.setAttribute('data-theme',dark?'dark':'light');el.style.colorScheme=dark?'dark':'light';}catch(e){}})();`;

function parseThemeCookie(cookieString: string): ThemeMode {
  const match = cookieString.match(
    /(?:^|;\s*)gitly_theme=(system|light|dark)(?:;|$)/,
  );
  if (
    match &&
    (match[1] === "system" || match[1] === "light" || match[1] === "dark")
  ) {
    return match[1];
  }
  return "system";
}

export function getThemeMode(cookieString?: string): ThemeMode {
  if (typeof cookieString === "string") {
    return parseThemeCookie(cookieString);
  }
  if (typeof document === "undefined") {
    return "system";
  }
  return parseThemeCookie(document.cookie);
}

export function resolveTheme(mode: ThemeMode): ResolvedTheme {
  if (mode === "dark") return "dark";
  if (mode === "light") return "light";
  if (
    typeof window !== "undefined" &&
    typeof window.matchMedia === "function"
  ) {
    return window.matchMedia("(prefers-color-scheme: dark)").matches
      ? "dark"
      : "light";
  }
  return "light";
}

export function applyTheme(mode: ThemeMode): ResolvedTheme {
  const resolved = resolveTheme(mode);
  if (typeof document !== "undefined") {
    const el = document.documentElement;
    const isDark = resolved === "dark";
    el.classList.toggle("dark", isDark);
    el.setAttribute("data-theme", resolved);
    el.style.colorScheme = resolved;
  }
  return resolved;
}

export function setThemeMode(mode: ThemeMode): void {
  if (typeof document !== "undefined") {
    document.cookie = `${THEME_COOKIE_NAME}=${mode}; path=/; max-age=31536000; SameSite=Lax`;
  }
  const resolved = applyTheme(mode);
  if (typeof window !== "undefined") {
    window.dispatchEvent(
      new CustomEvent(THEME_CHANGE_EVENT, {
        detail: { mode, resolved },
      }),
    );
  }
}

interface ThemeContextValue {
  mode: ThemeMode;
  resolved: ResolvedTheme;
  setMode: (mode: ThemeMode) => void;
}

const ThemeContext = createContext<ThemeContextValue>({
  mode: "system",
  resolved: "light",
  setMode: setThemeMode,
});

export interface ThemeProviderProps {
  initialMode?: ThemeMode;
  children: ReactNode;
}

export function ThemeProvider({
  initialMode = "system",
  children,
}: ThemeProviderProps): ReactNode {
  const [mode, setModeState] = useState<ThemeMode>(initialMode);
  const [resolved, setResolved] = useState<ResolvedTheme>(() =>
    initialMode === "dark" ? "dark" : "light",
  );

  useEffect(() => {
    const sync = () => {
      const currentMode = getThemeMode();
      setModeState(currentMode);
      setResolved(applyTheme(currentMode));
    };

    sync();

    const mediaQuery = window.matchMedia("(prefers-color-scheme: dark)");
    const handleMediaChange = () => {
      if (getThemeMode() === "system") {
        setResolved(applyTheme("system"));
      }
    };

    const handleThemeEvent = () => {
      const nextMode = getThemeMode();
      setModeState(nextMode);
      setResolved(resolveTheme(nextMode));
    };

    mediaQuery.addEventListener("change", handleMediaChange);
    window.addEventListener(THEME_CHANGE_EVENT, handleThemeEvent);

    return () => {
      mediaQuery.removeEventListener("change", handleMediaChange);
      window.removeEventListener(THEME_CHANGE_EVENT, handleThemeEvent);
    };
  }, []);

  const setMode = useCallback((nextMode: ThemeMode) => {
    setThemeMode(nextMode);
  }, []);

  const value = useMemo(
    () => ({ mode, resolved, setMode }),
    [mode, resolved, setMode],
  );

  return createElement(ThemeContext.Provider, { value }, children);
}

export function useTheme(): ThemeContextValue {
  return useContext(ThemeContext);
}
