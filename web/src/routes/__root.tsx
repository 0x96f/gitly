import { createContext, useCallback, useContext, type ReactNode } from "react";
import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import {
  HeadContent,
  Link,
  Outlet,
  Scripts,
  createRootRouteWithContext,
  useRouter,
  useRouterState,
} from "@tanstack/react-router";
import { PageContainer, Topbar } from "~/components/shell";
import { buttonVariants } from "~/components/ui";
import { getCurrentUserFn } from "~/lib/auth-server";
import { getThemeMode, THEME_INIT_SCRIPT, ThemeProvider } from "~/lib/theme";
import { getThemeModeFn } from "~/lib/theme-server";
import type { User } from "~/lib/types";
import "~/styles/app.css";

export interface RouterContext {
  queryClient: QueryClient;
}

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

export const Route = createRootRouteWithContext<RouterContext>()({
  beforeLoad: async () => {
    const currentUser = await getCurrentUserFn();
    return { currentUser };
  },
  loader: async () => {
    const themeMode =
      typeof document !== "undefined"
        ? getThemeMode()
        : await getThemeModeFn();
    return { themeMode };
  },
  head: () => ({
    meta: [
      { charSet: "utf-8" },
      { name: "viewport", content: "width=device-width, initial-scale=1" },
      { title: "Gitly" },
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
    pathname.startsWith("/setup/")
  );
}

function RootComponent() {
  const { queryClient, currentUser } = Route.useRouteContext();
  const { themeMode } = Route.useLoaderData();
  const router = useRouter();
  const pathname = useRouterState({
    select: (state) => state.location.pathname,
  });

  const refreshUser = useCallback(async () => {
    await router.invalidate();
  }, [router]);

  const handleLogout = useCallback(async () => {
    queryClient.clear();
    await router.invalidate();
  }, [queryClient, router]);

  const hideTopbar = isAuthStandalonePath(pathname);

  return (
    <RootDocument>
      <ThemeProvider initialMode={themeMode}>
        <QueryClientProvider client={queryClient}>
          <RootAuthContext.Provider value={{ currentUser, refreshUser }}>
            {!hideTopbar ? (
              <Topbar
                user={currentUser}
                currentPath={pathname}
                onLogout={handleLogout}
              />
            ) : null}
            <main className={hideTopbar ? "isolate grow" : "isolate grow pb-12"}>
              <Outlet />
            </main>
          </RootAuthContext.Provider>
        </QueryClientProvider>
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
