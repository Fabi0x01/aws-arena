import { applyDensity, applyMode, Density, Mode } from "@cloudscape-design/global-styles";

export type ConsoleThemeMode = "light" | "dark";
export type ConsoleDensityMode = "comfortable" | "compact";

const MODE_KEY = "arena.console.themeMode";
const DENSITY_KEY = "arena.console.densityMode";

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

export function loadThemeMode(): ConsoleThemeMode {
  return safeGet(MODE_KEY) === "dark" ? "dark" : "light";
}

export function loadDensityMode(): ConsoleDensityMode {
  return safeGet(DENSITY_KEY) === "compact" ? "compact" : "comfortable";
}

export function setThemeMode(mode: ConsoleThemeMode): void {
  safeSet(MODE_KEY, mode);
  applyMode(mode === "dark" ? Mode.Dark : Mode.Light);
  if (typeof document !== "undefined") {
    document.documentElement.dataset.arenaTheme = mode;
  }
}

export function setDensityMode(density: ConsoleDensityMode): void {
  safeSet(DENSITY_KEY, density);
  applyDensity(density === "compact" ? Density.Compact : Density.Comfortable);
}

export function initConsoleTheme(): { mode: ConsoleThemeMode; density: ConsoleDensityMode } {
  const mode = loadThemeMode();
  const density = loadDensityMode();
  setThemeMode(mode);
  setDensityMode(density);
  return { mode, density };
}
