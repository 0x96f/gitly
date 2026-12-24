import { Monitor, Moon, Sun } from "lucide-react";
import { useTheme, type ThemeMode } from "~/lib/theme";

const NEXT_MODE: Record<ThemeMode, ThemeMode> = {
  system: "light",
  light: "dark",
  dark: "system",
};

const MODE_LABELS: Record<ThemeMode, string> = {
  system: "Theme: System (click for Light)",
  light: "Theme: Light (click for Dark)",
  dark: "Theme: Dark (click for System)",
};

export interface ThemeToggleProps {
  className?: string;
}

export function ThemeToggle({ className = "" }: ThemeToggleProps) {
  const { mode, setMode } = useTheme();

  const handleCycle = () => {
    setMode(NEXT_MODE[mode]);
  };

  return (
    <button
      type="button"
      onClick={handleCycle}
      title={MODE_LABELS[mode]}
      aria-label={MODE_LABELS[mode]}
      className={[
        "inline-flex size-7 items-center justify-center rounded-md border border-transparent",
        "text-foreground-muted hover:bg-background-inset hover:text-foreground-default",
        "transition-colors cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-focus/40",
        className,
      ]
        .filter(Boolean)
        .join(" ")}
    >
      {mode === "light" ? (
        <Sun className="size-4" />
      ) : mode === "dark" ? (
        <Moon className="size-4" />
      ) : (
        <Monitor className="size-4" />
      )}
    </button>
  );
}
