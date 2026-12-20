import { applyTheme } from "@cloudscape-design/components/theming";
import { applyDensity, applyMode, Density, Mode } from "@cloudscape-design/global-styles";

export type ConsoleThemeMode = "light" | "dark" | "system";
export type ConsoleEffectiveThemeMode = "light" | "dark";
export type ConsoleDensityMode = "comfortable" | "compact";

const MODE_KEY = "arena.console.themeMode";
const DENSITY_KEY = "arena.console.densityMode";
const DARK_MEDIA_QUERY = "(prefers-color-scheme: dark)";

function safeGet(key: string): string | null {
  try {
    return window.localStorage.getItem(key);
  } catch {
    return null;
  }
}

function safeSet(key: string, val: string): void {
  try {
    window.localStorage.setItem(key, val);
  } catch {
    // ignore storage errors in restricted contexts
  }
}

function getDarkMediaQuery(): MediaQueryList | null {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
    return null;
  }
  return window.matchMedia(DARK_MEDIA_QUERY);
}

export function resolveEffectiveMode(mode: ConsoleThemeMode): ConsoleEffectiveThemeMode {
  if (mode === "dark" || mode === "light") {
    return mode;
  }
  return getDarkMediaQuery()?.matches ? "dark" : "light";
}

export function applyEffectiveTheme(effective: ConsoleEffectiveThemeMode): void {
  applyMode(effective === "dark" ? Mode.Dark : Mode.Light);
  if (typeof document !== "undefined") {
    document.documentElement.dataset.arenaTheme = effective;
  }
}

export function subscribeSystemTheme(
  onChange: (effective: ConsoleEffectiveThemeMode) => void,
): () => void {
  const mql = getDarkMediaQuery();
  if (!mql) {
    return () => {};
  }
  const handleChange = (event: MediaQueryListEvent | MediaQueryList) => {
    onChange(event.matches ? "dark" : "light");
  };
  if (typeof mql.addEventListener === "function") {
    mql.addEventListener("change", handleChange as (e: MediaQueryListEvent) => void);
    return () => mql.removeEventListener("change", handleChange as (e: MediaQueryListEvent) => void);
  }
  if (typeof mql.addListener === "function") {
    mql.addListener(handleChange as (e: MediaQueryListEvent) => void);
    return () => mql.removeListener(handleChange as (e: MediaQueryListEvent) => void);
  }
  return () => {};
}

export function applyAwsConsoleTheme(): () => void {
  const result = applyTheme({
    theme: {
      tokens: {
        colorBackgroundButtonPrimaryDefault: { light: "#ec7211", dark: "#ec7211" },
        colorBackgroundButtonPrimaryHover: { light: "#eb5f07", dark: "#eb5f07" },
        colorBackgroundButtonPrimaryActive: { light: "#d55805", dark: "#d55805" },
        colorTextButtonPrimaryDefault: { light: "#0f141a", dark: "#0f141a" },
        colorTextButtonPrimaryHover: { light: "#0f141a", dark: "#0f141a" },
        colorTextButtonPrimaryActive: { light: "#0f141a", dark: "#0f141a" },
      },
    },
  });
  return () => result.reset();
}

export function loadThemeMode(): ConsoleThemeMode {
  const raw = safeGet(MODE_KEY);
  if (raw === "dark" || raw === "light" || raw === "system") {
    return raw;
  }
  return "light";
}

export function loadDensityMode(): ConsoleDensityMode {
  return safeGet(DENSITY_KEY) === "compact" ? "compact" : "comfortable";
}

export function setThemeMode(mode: ConsoleThemeMode): ConsoleEffectiveThemeMode {
  safeSet(MODE_KEY, mode);
  const effective = resolveEffectiveMode(mode);
  applyEffectiveTheme(effective);
  return effective;
}

export function setDensityMode(density: ConsoleDensityMode): void {
  safeSet(DENSITY_KEY, density);
  applyDensity(density === "compact" ? Density.Compact : Density.Comfortable);
}

export function initConsoleTheme(): {
  mode: ConsoleThemeMode;
  effectiveMode: ConsoleEffectiveThemeMode;
  density: ConsoleDensityMode;
} {
  const mode = loadThemeMode();
  const density = loadDensityMode();
  const effectiveMode = setThemeMode(mode);
  setDensityMode(density);
  return { mode, effectiveMode, density };
}
