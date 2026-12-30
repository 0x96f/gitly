import { createContext, useCallback, useContext, type ReactNode } from "react";
import {
  HeadContent,
  Link,
  Outlet,
  Scripts,
  createRootRoute,
  redirect,
  useRouter,
  useRouterState,
} from "@tanstack/react-router";
import { PageContainer, Topbar } from "~/components/shell";
import { buttonVariants } from "~/components/ui";
import { getCurrentUserFn } from "~/lib/auth-server";
import { DEFAULT_INSTANCE, InstanceContext } from "~/lib/instance";
import { getInstanceFn } from "~/lib/instance-server";
import { getThemeMode, THEME_INIT_SCRIPT, ThemeProvider } from "~/lib/theme";
import { getThemeModeFn } from "~/lib/theme-server";
import type { InstanceInfo } from "~/lib/types/instance";
import type { User } from "~/lib/types/user";
import "~/styles/app.css";

export interface RootAuthContextValue {
  currentUser: User | null;
  refreshUser: () => Promise<void>;
}

const RootAuthContext = createContext<RootAuthContextValue>({
  currentUser: null,
  refreshUser: async () => {},
});

export function useRootAuth(): RootAuthContextValue {
  return useContext(RootAuthContext);
}

export function useCurrentUser(): User | null {
  return useContext(RootAuthContext).currentUser;
}

// The instance name only changes when the backend restarts, so the browser
// fetches it once and reuses it for every later navigation.
let cachedInstance: InstanceInfo | null = null;

export const Route = createRootRoute({
  beforeLoad: async ({ location }) => {
    const { user, twoFactorSetupRequired } = await getCurrentUserFn();
    // Such a session can only set up two-factor or sign out.
    if (twoFactorSetupRequired && location.pathname !== "/two-factor-setup") {
      throw redirect({ to: "/two-factor-setup" });
    }
    return { currentUser: user, twoFactorSetupRequired };
  },
  loader: async () => {
    const themeMode =
      typeof document !== "undefined" ? getThemeMode() : await getThemeModeFn();
    if (typeof document === "undefined") {
      return { themeMode, instance: await getInstanceFn() };
    }
    // On first hydration the server value is already in the router state, so
    // the browser only calls the server function after client navigation
    // when nothing is cached yet.
    cachedInstance ??= await getInstanceFn().catch(() => DEFAULT_INSTANCE);
    return { themeMode, instance: cachedInstance };
  },
  head: ({ loaderData }) => ({
    meta: [
      { charSet: "utf-8" },
      { name: "viewport", content: "width=device-width, initial-scale=1" },
      { title: loaderData?.instance.name ?? DEFAULT_INSTANCE.name },
    ],
    links: [
      { rel: "icon", type: "image/svg+xml", href: "/logo.svg" },
      { rel: "preconnect", href: "https://fonts.googleapis.com" },
      {
        rel: "preconnect",
        href: "https://fonts.gstatic.com",
        crossOrigin: "anonymous",
      },
      {
        rel: "stylesheet",
        href: "https://fonts.googleapis.com/css2?family=IBM+Plex+Mono:wght@400;500;600&family=Inter:wght@400;500;600;700&display=swap",
      },
    ],
  }),
  component: RootComponent,
  notFoundComponent: RootNotFound,
});

function isAuthStandalonePath(pathname: string): boolean {
  return (
    pathname === "/login" ||
    pathname === "/forgot-password" ||
    pathname === "/two-factor-setup" ||
    pathname.startsWith("/setup/")
  );
}

function RootComponent() {
  const { currentUser } = Route.useRouteContext();
  const { themeMode, instance } = Route.useLoaderData();
  const router = useRouter();
  const pathname = useRouterState({
    select: (state) => state.location.pathname,
  });

  const refreshUser = useCallback(async () => {
    await router.invalidate();
  }, [router]);

  const handleLogout = useCallback(async () => {
    await router.invalidate();
  }, [router]);

  const hideTopbar = isAuthStandalonePath(pathname);

  return (
    <RootDocument>
      <ThemeProvider initialMode={themeMode}>
        <InstanceContext.Provider value={instance}>
          <RootAuthContext.Provider value={{ currentUser, refreshUser }}>
            {!hideTopbar ? (
              <Topbar
                user={currentUser}
                currentPath={pathname}
                onLogout={handleLogout}
              />
            ) : null}
            <main
              className={hideTopbar ? "isolate grow" : "isolate grow pb-12"}
            >
              <Outlet />
            </main>
          </RootAuthContext.Provider>
        </InstanceContext.Provider>
      </ThemeProvider>
    </RootDocument>
  );
}

function RootDocument({ children }: Readonly<{ children: ReactNode }>) {
  return (
    <html lang="en" suppressHydrationWarning>
      <head>
        <script dangerouslySetInnerHTML={{ __html: THEME_INIT_SCRIPT }} />
        <HeadContent />
      </head>
      <body className="min-h-screen flex flex-col bg-background-canvas text-foreground-default antialiased">
        {children}
        <Scripts />
      </body>
    </html>
  );
}

function RootNotFound() {
  const currentUser = useCurrentUser();

  return (
    <PageContainer className="py-16">
      <div className="tngl-card mx-auto max-w-md p-8 text-center">
        <div className="font-mono text-xs font-medium uppercase tracking-wider text-foreground-subtle">
          404
        </div>
        <h1 className="mt-2 text-lg font-semibold text-foreground-default">
          Page not found
        </h1>
        <p className="mt-1.5 text-[13px] text-foreground-muted">
          The page you requested does not exist or you do not have permission to
          view it.
        </p>
        <div className="mt-5 flex items-center justify-center gap-2">
          <Link
            to={currentUser ? "/" : "/login"}
            className={buttonVariants({ variant: "primary", size: "md" })}
          >
            {currentUser ? "Back to repositories" : "Sign in"}
          </Link>
        </div>
      </div>
    </PageContainer>
  );
}
