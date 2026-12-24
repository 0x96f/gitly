# Styling and theming

## Theme mode

- Mode is stored in the `gitly_theme` cookie: `system`, `light` or `dark` (`THEME_COOKIE_NAME` in `web/src/lib/theme.ts`). It lasts one year with `SameSite=Lax`.
- `useTheme()` returns `{ mode, resolved, setMode }`. `ThemeProvider` in `__root.tsx` initializes `mode` from the `gitly_theme` cookie (via `getThemeModeFn` on SSR) and keeps `resolved` aligned with SSR on the first render before syncing in an effect. It listens for OS changes and a `themechange` window event.
- `setThemeMode(mode)` writes the cookie, applies the theme to `<html>` and fires the event. `ThemeToggle` cycles system, light, dark.
- Code viewers take `theme: DiffTheme` (`system`, `light`, or `dark`) from `useTheme().mode` ([code-and-diffs.md](code-and-diffs.md)).

## Flash prevention

`__root.tsx` places `THEME_INIT_SCRIPT` inline in `<head>` before `<HeadContent />`. It runs before stylesheets and the body are evaluated. It reads the cookie, checks `prefers-color-scheme` for `system`, and sets the `dark` class, `data-theme`, and `color-scheme` on `<html>`. The `<html>` tag has `suppressHydrationWarning` because of this.

`__root.tsx` imports `~/styles/app.css` as a side-effect import so TanStack Start tracks the stylesheet in its route manifest. In `web/vite.config.ts`, `tanstackStart` enables `server.build.inlineCss`. Production SSR inlines the compiled CSS into `<head>` before first paint, and dev serves it through TanStack Start's SSR dev stylesheet.

## Tailwind v4 setup

Tailwind is loaded through the `@tailwindcss/vite` plugin and `@import "tailwindcss"` in `web/src/styles/app.css`, imported by `web/src/routes/__root.tsx`. There is no Tailwind config file. Design tokens are declared in an `@theme` block as `--color-*` variables, which become utilities such as `bg-background-subtle`, `text-foreground-muted` and `border-border-default`.

- The palette is based on the 0x96f theme (darker variant). Light mode uses the same hues, darkened so text meets WCAG AA contrast.
- Token groups: `background-*`, `foreground-*`, `border-*`. Use tokens, not raw colors, so both themes work.
- Dark values override the same variables under `html.dark`, `html[data-theme="dark"]` and `[data-theme="dark"]`.
- `@custom-variant dark` makes the `dark:` variant match those same selectors.
- Fonts: Inter and IBM Plex Mono, loaded from Google Fonts in the root `head`. `--font-sans` and `--font-mono` point at them.
- Icons come from `lucide-react`.

## Custom classes in `app.css`

- `tngl-card`: bordered surface.
- `tngl-layered-card`: card with an inset inner card (used by `ReadmeCard`).
- `tngl-folder-tabs`, `tngl-folder-tab`, `tngl-folder-tab-active`: folder-style tabs. Use them through the `FolderTabs` component, which the dashboard, repo pages and settings share.
- `.markup`: prose styles for rendered Markdown ([markdown.md](markdown.md)).
