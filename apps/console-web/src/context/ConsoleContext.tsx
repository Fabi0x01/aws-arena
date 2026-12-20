import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import type { FlashbarProps } from "@cloudscape-design/components/flashbar";
import { setDefaultAwsRegion } from "../awsClient";
import { findService } from "../serviceCatalog";
import {
  applyEffectiveTheme,
  initConsoleTheme,
  setDensityMode,
  setThemeMode,
  subscribeSystemTheme,
  type ConsoleDensityMode,
  type ConsoleEffectiveThemeMode,
  type ConsoleThemeMode,
} from "../theme";

export interface ConsoleRoute {
  service: string;
  view: string;
  resourceId?: string;
}

export interface SplitPanelPayload {
  header: string;
  content: ReactNode;
  open?: boolean;
}

interface ConsoleContextValue {
  route: ConsoleRoute;
  navigate: (target: string, view?: string, resourceId?: string) => void;
  activeRegion: string;
  setActiveRegion: (region: string) => void;
  regions: string[];
  favorites: string[];
  toggleFavorite: (serviceId: string) => void;
  recentlyVisited: string[];
  themeMode: ConsoleThemeMode;
  effectiveThemeMode: ConsoleEffectiveThemeMode;
  toggleThemeMode: (mode: ConsoleThemeMode) => void;
  densityMode: ConsoleDensityMode;
  toggleDensityMode: (density: ConsoleDensityMode) => void;
  flashItems: FlashbarProps.MessageDefinition[];
  notifySuccess: (header: string, content?: ReactNode) => void;
  notifyError: (header: string, content?: ReactNode) => void;
  notifyInfo: (header: string, content?: ReactNode) => void;
  dismissFlash: (id: string) => void;
  splitPanel: SplitPanelPayload | null;
  splitPanelOpen: boolean;
  setSplitPanel: (payload: SplitPanelPayload | null) => void;
  setSplitPanelOpen: (open: boolean) => void;
  clearSplitPanel: () => void;
  toolsOpen: boolean;
  setToolsOpen: (open: boolean) => void;
  helpTopic: { service: string; view: string } | null;
  openHelp: (service?: string, view?: string) => void;
}

const ConsoleContext = createContext<ConsoleContextValue | null>(null);

const FAV_KEY = "arena.console.favorites";
const RECENT_KEY = "arena.console.recent";
const DEFAULT_FAVS = ["iam", "vpc", "ec2", "s3", "lambda", "cloudwatch"];

const LEGACY_ALIASES: Record<string, ConsoleRoute> = {
  edge: { service: "apigateway", view: "rest" },
  data: { service: "dynamodb", view: "tables" },
  ops: { service: "cloudtrail", view: "events" },
};

function safeDecode(s: string): string {
  try {
    return decodeURIComponent(s);
  } catch {
    return s;
  }
}

export function parseHashRoute(rawHash: string): ConsoleRoute {
  const cleaned = rawHash.replace(/^#\/?/, "").trim();
  if (!cleaned || cleaned === "home") {
    return { service: "home", view: "home" };
  }
  const parts = cleaned.split("/").filter(Boolean);
  const first = safeDecode(parts[0]);
  if (LEGACY_ALIASES[first]) {
    return LEGACY_ALIASES[first];
  }
  const svc = findService(first);
  if (!svc) {
    return { service: "home", view: "home" };
  }
  const view = parts[1] ? safeDecode(parts[1]) : svc.defaultView;
  const resourceId = parts[2] ? safeDecode(parts.slice(2).join("/")) : undefined;
  return { service: svc.id, view, resourceId };
}

export function formatHashRoute(route: ConsoleRoute): string {
  if (route.service === "home") return "#home";
  let h = `#${encodeURIComponent(route.service)}`;
  if (route.view) h += `/${encodeURIComponent(route.view)}`;
  if (route.resourceId) h += `/${encodeURIComponent(route.resourceId)}`;
  return h;
}

function readList(key: string, fallback: string[]): string[] {
  try {
    const raw = window.localStorage.getItem(key);
    if (!raw) return fallback;
    const parsed = JSON.parse(raw);
    return Array.isArray(parsed) ? parsed.filter((x) => typeof x === "string") : fallback;
  } catch {
    return fallback;
  }
}

function writeList(key: string, list: string[]): void {
  try {
    window.localStorage.setItem(key, JSON.stringify(list));
  } catch {
    // ignore storage quota errors
  }
}

let flashSeq = 0;

export function ConsoleProvider({
  regions,
  children,
}: {
  regions: string[];
  children: ReactNode;
}) {
  const [route, setRoute] = useState<ConsoleRoute>(() => parseHashRoute(window.location.hash));
  const [activeRegion, setActiveRegionState] = useState(() => {
    const initial = regions[0] || "us-east-1";
    setDefaultAwsRegion(initial);
    return initial;
  });
  const setActiveRegion = useCallback((region: string) => {
    setDefaultAwsRegion(region);
    setActiveRegionState(region);
    setSplitPanelState(null);
    setSplitPanelOpen(false);
  }, []);
  const [favorites, setFavorites] = useState<string[]>(() => readList(FAV_KEY, DEFAULT_FAVS));
  const [recentlyVisited, setRecentlyVisited] = useState<string[]>(() => readList(RECENT_KEY, ["ec2", "vpc", "iam", "s3"]));
  const [themeState, setThemeState] = useState(() => initConsoleTheme());
  const [flashItems, setFlashItems] = useState<FlashbarProps.MessageDefinition[]>([]);
  const [splitPanel, setSplitPanelState] = useState<SplitPanelPayload | null>(null);
  const [splitPanelOpen, setSplitPanelOpen] = useState(false);
  const [toolsOpen, setToolsOpen] = useState(false);
  const [helpTopic, setHelpTopic] = useState<{ service: string; view: string } | null>(null);

  useEffect(() => {
    if (themeState.mode !== "system") return;
    return subscribeSystemTheme((effectiveMode) => {
      applyEffectiveTheme(effectiveMode);
      setThemeState((prev) =>
        prev.mode === "system" && prev.effectiveMode !== effectiveMode
          ? { ...prev, effectiveMode }
          : prev,
      );
    });
  }, [themeState.mode]);

  useEffect(() => {
    setDefaultAwsRegion(activeRegion);
  }, [activeRegion]);

  useEffect(() => {
    return () => setDefaultAwsRegion(undefined);
  }, []);

  useEffect(() => {
    if (regions.length > 0 && !regions.includes(activeRegion)) {
      setActiveRegion(regions[0]);
    }
  }, [regions, activeRegion, setActiveRegion]);

  useEffect(() => {
    const onHashChange = () => {
      setRoute(parseHashRoute(window.location.hash));
      setSplitPanelState(null);
      setSplitPanelOpen(false);
      setHelpTopic(null);
    };
    window.addEventListener("hashchange", onHashChange);
    return () => window.removeEventListener("hashchange", onHashChange);
  }, []);

  const navigate = useCallback((target: string, view?: string, resourceId?: string) => {
    let next: ConsoleRoute;
    if (view !== undefined) {
      next = parseHashRoute(`#${target}/${view}${resourceId ? `/${encodeURIComponent(resourceId)}` : ""}`);
    } else if (target.includes("/")) {
      next = parseHashRoute(`#${target}`);
    } else {
      next = parseHashRoute(`#${target}`);
    }
    setRoute(next);
    setSplitPanelState(null);
    setSplitPanelOpen(false);
    setHelpTopic(null);
    const nextHash = formatHashRoute(next);
    if (window.location.hash !== nextHash) {
      window.location.hash = nextHash;
    }
    if (next.service !== "home") {
      setRecentlyVisited((prev) => {
        const updated = [next.service, ...prev.filter((s) => s !== next.service)].slice(0, 8);
        writeList(RECENT_KEY, updated);
        return updated;
      });
    }
  }, []);

  const toggleFavorite = useCallback((serviceId: string) => {
    setFavorites((prev) => {
      const updated = prev.includes(serviceId)
        ? prev.filter((s) => s !== serviceId)
        : [...prev, serviceId];
      writeList(FAV_KEY, updated);
      return updated;
    });
  }, []);

  const toggleThemeMode = useCallback((mode: ConsoleThemeMode) => {
    const effectiveMode = setThemeMode(mode);
    setThemeState((prev) => ({ ...prev, mode, effectiveMode }));
  }, []);

  const toggleDensityMode = useCallback((density: ConsoleDensityMode) => {
    setDensityMode(density);
    setThemeState((prev) => ({ ...prev, density }));
  }, []);

  const dismissFlash = useCallback((id: string) => {
    setFlashItems((prev) => prev.filter((item) => item.id !== id));
  }, []);

  const pushFlash = useCallback((type: FlashbarProps.Type, header: string, content?: ReactNode) => {
    flashSeq += 1;
    const id = `flash-${flashSeq}`;
    setFlashItems((prev) => {
      const item: FlashbarProps.MessageDefinition = {
        id,
        type,
        header,
        content,
        dismissible: true,
        onDismiss: () => setFlashItems((cur) => cur.filter((x) => x.id !== id)),
      };
      return [item, ...prev].slice(0, 5);
    });
  }, []);

  const notifySuccess = useCallback((header: string, content?: ReactNode) => pushFlash("success", header, content), [pushFlash]);
  const notifyError = useCallback((header: string, content?: ReactNode) => pushFlash("error", header, content), [pushFlash]);
  const notifyInfo = useCallback((header: string, content?: ReactNode) => pushFlash("info", header, content), [pushFlash]);

  const setSplitPanel = useCallback((payload: SplitPanelPayload | null) => {
    setSplitPanelState(payload);
    if (payload && payload.open !== undefined) {
      setSplitPanelOpen(payload.open);
    } else if (payload) {
      setSplitPanelOpen(true);
    } else {
      setSplitPanelOpen(false);
    }
  }, []);

  const clearSplitPanel = useCallback(() => {
    setSplitPanelState(null);
    setSplitPanelOpen(false);
  }, []);

  const openHelp = useCallback((service?: string, view?: string) => {
    if (service !== undefined) {
      setHelpTopic({ service, view: view ?? "overview" });
    } else {
      setHelpTopic(null);
    }
    setToolsOpen(true);
  }, []);

  const value = useMemo<ConsoleContextValue>(
    () => ({
      route,
      navigate,
      activeRegion,
      setActiveRegion,
      regions,
      favorites,
      toggleFavorite,
      recentlyVisited,
      themeMode: themeState.mode,
      effectiveThemeMode: themeState.effectiveMode,
      toggleThemeMode,
      densityMode: themeState.density,
      toggleDensityMode,
      flashItems,
      notifySuccess,
      notifyError,
      notifyInfo,
      dismissFlash,
      splitPanel,
      splitPanelOpen,
      setSplitPanel,
      setSplitPanelOpen,
      clearSplitPanel,
      toolsOpen,
      setToolsOpen,
      helpTopic,
      openHelp,
    }),
    [
      route,
      navigate,
      activeRegion,
      regions,
      favorites,
      toggleFavorite,
      recentlyVisited,
      themeState,
      toggleThemeMode,
      toggleDensityMode,
      flashItems,
      notifySuccess,
      notifyError,
      notifyInfo,
      dismissFlash,
      splitPanel,
      splitPanelOpen,
      setSplitPanel,
      clearSplitPanel,
      toolsOpen,
      helpTopic,
      openHelp,
    ],
  );

  return <ConsoleContext.Provider value={value}>{children}</ConsoleContext.Provider>;
}

export function useConsole(): ConsoleContextValue {
  const ctx = useContext(ConsoleContext);
  if (!ctx) throw new Error("useConsole must be used inside ConsoleProvider");
  return ctx;
}

export function useFlash() {
  const { notifySuccess, notifyError, notifyInfo } = useConsole();
  return { notifySuccess, notifyError, notifyInfo };
}
