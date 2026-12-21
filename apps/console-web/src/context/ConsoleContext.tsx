import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import type { FlashbarProps } from "@cloudscape-design/components/flashbar";
import {
  fetchConsolePreferences,
  saveConsolePreferences,
  type ConsoleAccountColor,
  type ConsoleFavoritesDisplay,
  type ConsoleFavoritesSize,
  type ConsolePreferences,
  type HomeWidgetLayout,
  type RoleHistoryEntry,
} from "../api";
import { parseDecodedAccessDenied, setDefaultAwsRegion } from "../awsClient";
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

export type ConsoleContentType = "default" | "table" | "cards" | "form" | "wizard";
export type SplitPanelPosition = "bottom" | "side";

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
  preferences: ConsolePreferences;
  updatePreferences: (patch: Partial<ConsolePreferences>) => void;
  flashItems: FlashbarProps.MessageDefinition[];
  notifySuccess: (header: string, content?: ReactNode) => void;
  notifyError: (header: string, content?: ReactNode) => void;
  notifyInfo: (header: string, content?: ReactNode) => void;
  dismissFlash: (id: string) => void;
  contentType: ConsoleContentType;
  setContentType: (type: ConsoleContentType) => void;
  splitPanel: SplitPanelPayload | null;
  splitPanelOpen: boolean;
  splitPanelPosition: SplitPanelPosition;
  setSplitPanel: (payload: SplitPanelPayload | null) => void;
  setSplitPanelOpen: (open: boolean) => void;
  setSplitPanelPosition: (pos: SplitPanelPosition) => void;
  clearSplitPanel: () => void;
  toolsOpen: boolean;
  setToolsOpen: (open: boolean) => void;
  helpTopic: { service: string; view: string } | null;
  openHelp: (service?: string, view?: string) => void;
}

const ConsoleContext = createContext<ConsoleContextValue | null>(null);

const FAV_KEY = "arena.console.favorites";
const RECENT_KEY = "arena.console.recent";
const SPLIT_PANEL_POS_KEY = "arena.console.splitPanelPosition";
const DEFAULT_FAVS = ["iam", "vpc", "ec2", "s3", "lambda", "cloudwatch"];
const DEFAULT_RECENT = ["ec2", "vpc", "iam", "s3"];
const DEFAULT_LAYOUT: HomeWidgetLayout[] = [
  { id: "recently-visited", columnSpan: 2, rowSpan: 3 },
  { id: "aws-health", columnSpan: 2, rowSpan: 3 },
  { id: "cost-and-usage", columnSpan: 2, rowSpan: 3 },
  { id: "security", columnSpan: 2, rowSpan: 3 },
  { id: "resource-summary", columnSpan: 2, rowSpan: 3 },
  { id: "explore-aws", columnSpan: 2, rowSpan: 3 },
];
const SAVE_DEBOUNCE_MS = 150;

const VALID_THEME_MODES = new Set<ConsoleThemeMode>(["light", "dark", "system"]);
const VALID_DENSITY_MODES = new Set<ConsoleDensityMode>(["comfortable", "compact"]);
const VALID_FAV_DISPLAYS = new Set<ConsoleFavoritesDisplay>(["icon-and-text", "icon-only"]);
const VALID_FAV_SIZES = new Set<ConsoleFavoritesSize>(["small", "large"]);
const VALID_ACCOUNT_COLORS = new Set<ConsoleAccountColor>([
  "none",
  "pink",
  "purple",
  "dark-blue",
  "light-blue",
  "teal",
  "green",
  "yellow",
  "orange",
  "red",
]);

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
  const qIdx = cleaned.indexOf("?");
  const pathPart = qIdx === -1 ? cleaned : cleaned.slice(0, qIdx).trim();
  if (!pathPart || pathPart === "home") {
    return { service: "home", view: "home" };
  }
  const parts = pathPart.split("/").filter(Boolean);
  const first = safeDecode(parts[0]);
  if (first === "settings") {
    const tab = parts[1] ? safeDecode(parts[1]) : "user";
    return { service: "settings", view: tab === "account" ? "account" : "user" };
  }
  if (first === "portal") {
    return { service: "portal", view: "accounts" };
  }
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

export function extractRegionFromHash(rawHash: string): string | undefined {
  const qIdx = rawHash.indexOf("?");
  if (qIdx === -1) return undefined;
  const params = new URLSearchParams(rawHash.slice(qIdx + 1));
  const region = params.get("region")?.trim();
  return region || undefined;
}

function extractRegionFromLocation(): string | undefined {
  const fromHash = extractRegionFromHash(window.location.hash);
  if (fromHash) return fromHash;
  const fromSearch = new URLSearchParams(window.location.search).get("region")?.trim();
  return fromSearch || undefined;
}

function syncRegionInUrl(region: string): void {
  try {
    const url = new URL(window.location.href);
    url.searchParams.set("region", region);
    const hash = url.hash;
    const qIdx = hash.indexOf("?");
    if (qIdx !== -1) {
      const hashPath = hash.slice(0, qIdx);
      const hashParams = new URLSearchParams(hash.slice(qIdx + 1));
      if (hashParams.has("region")) {
        hashParams.set("region", region);
        url.hash = `${hashPath}?${hashParams.toString()}`;
      }
    }
    const nextRelative = `${url.pathname}${url.search}${url.hash}`;
    const curRelative = `${window.location.pathname}${window.location.search}${window.location.hash}`;
    if (nextRelative !== curRelative) {
      window.history.replaceState(null, "", nextRelative);
    }
  } catch {
    // ignore invalid URL environments
  }
}

export function formatHashRoute(route: ConsoleRoute, region?: string): string {
  const base = (() => {
    if (route.service === "home") return "#home";
    let h = `#${encodeURIComponent(route.service)}`;
    if (route.view) h += `/${encodeURIComponent(route.view)}`;
    if (route.resourceId) h += `/${encodeURIComponent(route.resourceId)}`;
    return h;
  })();
  if (region && region.trim()) {
    return `${base}?region=${encodeURIComponent(region.trim())}`;
  }
  return base;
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

function isStringArray(v: unknown): v is string[] {
  return Array.isArray(v) && v.every((item) => typeof item === "string");
}

function sanitizeAccountColors(v: unknown): Record<string, ConsoleAccountColor> | null {
  if (!v || typeof v !== "object" || Array.isArray(v)) return null;
  const out: Record<string, ConsoleAccountColor> = {};
  for (const [k, rawColor] of Object.entries(v as Record<string, unknown>)) {
    if (typeof rawColor === "string" && VALID_ACCOUNT_COLORS.has(rawColor as ConsoleAccountColor)) {
      out[k] = rawColor as ConsoleAccountColor;
    }
  }
  return out;
}

function sanitizeHomeLayout(v: unknown): HomeWidgetLayout[] | null {
  if (!Array.isArray(v)) return null;
  return v.filter(
    (item): item is HomeWidgetLayout =>
      Boolean(item) &&
      typeof item === "object" &&
      typeof (item as HomeWidgetLayout).id === "string" &&
      typeof (item as HomeWidgetLayout).columnSpan === "number" &&
      typeof (item as HomeWidgetLayout).rowSpan === "number",
  );
}

let flashSeq = 0;

export function ConsoleProvider({
  regions,
  children,
}: {
  regions: string[];
  children: ReactNode;
}) {
  const initialRouteRef = useRef<ConsoleRoute | null>(null);
  if (initialRouteRef.current === null) {
    initialRouteRef.current = parseHashRoute(window.location.hash);
  }
  const [route, setRoute] = useState<ConsoleRoute>(() => initialRouteRef.current!);
  const [activeRegion, setActiveRegionState] = useState(() => {
    const urlRegion = extractRegionFromLocation();
    const initial =
      urlRegion && (regions.length === 0 || regions.includes(urlRegion))
        ? urlRegion
        : regions[0] || "us-east-1";
    setDefaultAwsRegion(initial);
    return initial;
  });
  const setActiveRegion = useCallback((region: string) => {
    setDefaultAwsRegion(region);
    setActiveRegionState(region);
    setSplitPanelState(null);
    setSplitPanelOpen(false);
    syncRegionInUrl(region);
  }, []);
  const [favorites, setFavorites] = useState<string[]>(() => readList(FAV_KEY, DEFAULT_FAVS));
  const [recentlyVisited, setRecentlyVisited] = useState<string[]>(() => {
    const base = readList(RECENT_KEY, DEFAULT_RECENT);
    const initialSvc = initialRouteRef.current!.service;
    if (initialSvc && initialSvc !== "home" && initialSvc !== "settings" && initialSvc !== "portal") {
      const updated = [initialSvc, ...base.filter((s) => s !== initialSvc)].slice(0, 8);
      writeList(RECENT_KEY, updated);
      return updated;
    }
    return base;
  });
  const [themeState, setThemeState] = useState(() => initConsoleTheme());
  const [extraPrefs, setExtraPrefs] = useState<
    Omit<ConsolePreferences, "theme_mode" | "density_mode" | "favorites" | "recently_visited">
  >(() => ({
    favorites_display: "icon-and-text",
    favorites_size: "small",
    account_colors: { "111111111111": "teal" },
    home_layout: DEFAULT_LAYOUT,
    hidden_regions: [],
    default_region: regions[0] || "us-east-1",
    role_history: [],
  }));
  const [flashItems, setFlashItems] = useState<FlashbarProps.MessageDefinition[]>([]);
  const [contentType, setContentType] = useState<ConsoleContentType>("default");
  const [splitPanel, setSplitPanelState] = useState<SplitPanelPayload | null>(null);
  const [splitPanelOpen, setSplitPanelOpen] = useState(false);
  const [splitPanelPosition, setSplitPanelPositionState] = useState<SplitPanelPosition>(() => {
    try {
      const saved = window.localStorage.getItem(SPLIT_PANEL_POS_KEY);
      return saved === "side" ? "side" : "bottom";
    } catch {
      return "bottom";
    }
  });
  const setSplitPanelPosition = useCallback((pos: SplitPanelPosition) => {
    setSplitPanelPositionState(pos);
    try {
      window.localStorage.setItem(SPLIT_PANEL_POS_KEY, pos);
    } catch {
      // ignore storage quota errors
    }
  }, []);
  const [toolsOpen, setToolsOpen] = useState(false);
  const [helpTopic, setHelpTopic] = useState<{ service: string; view: string } | null>(null);

  const dirtyKeysRef = useRef<Set<keyof ConsolePreferences>>(new Set());
  const pendingPatchRef = useRef<Partial<ConsolePreferences>>({});
  const saveTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const favoritesRef = useRef<string[]>(favorites);
  const recentlyVisitedRef = useRef<string[]>(recentlyVisited);

  useEffect(() => {
    favoritesRef.current = favorites;
  }, [favorites]);
  useEffect(() => {
    recentlyVisitedRef.current = recentlyVisited;
  }, [recentlyVisited]);

  const scheduleSave = useCallback((patch: Partial<ConsolePreferences>) => {
    const nextPending: Partial<ConsolePreferences> = { ...pendingPatchRef.current };
    for (const [k, val] of Object.entries(patch) as Array<[keyof ConsolePreferences, unknown]>) {
      dirtyKeysRef.current.add(k);
      if (k === "account_colors" && val && typeof val === "object") {
        nextPending.account_colors = {
          ...(nextPending.account_colors ?? {}),
          ...(val as Record<string, ConsoleAccountColor>),
        };
      } else {
        (nextPending as Record<string, unknown>)[k] = val;
      }
    }
    pendingPatchRef.current = nextPending;

    if (saveTimerRef.current !== null) {
      clearTimeout(saveTimerRef.current);
    }
    saveTimerRef.current = setTimeout(() => {
      saveTimerRef.current = null;
      const toSend = pendingPatchRef.current;
      pendingPatchRef.current = {};
      if (Object.keys(toSend).length === 0) return;
      Promise.resolve()
        .then(() => saveConsolePreferences(toSend))
        .catch(() => {
          // Degrade silently if preferences endpoint is unavailable or unmocked in tests.
        });
    }, SAVE_DEBOUNCE_MS);
  }, []);

  useEffect(() => {
    return () => {
      if (saveTimerRef.current !== null) {
        clearTimeout(saveTimerRef.current);
        saveTimerRef.current = null;
      }
      const toSend = pendingPatchRef.current;
      pendingPatchRef.current = {};
      if (Object.keys(toSend).length > 0) {
        Promise.resolve()
          .then(() => saveConsolePreferences(toSend))
          .catch(() => {
            // Degrade silently on unmount if preferences endpoint is unavailable.
          });
      }
    };
  }, []);

  useEffect(() => {
    let active = true;
    Promise.resolve()
      .then(() => fetchConsolePreferences())
      .then((data) => {
        if (!active || !data || typeof data !== "object") return;
        const dirty = dirtyKeysRef.current;

        if (!dirty.has("theme_mode") && VALID_THEME_MODES.has(data.theme_mode)) {
          const effectiveMode = setThemeMode(data.theme_mode);
          setThemeState((prev) => ({ ...prev, mode: data.theme_mode, effectiveMode }));
        }
        if (!dirty.has("density_mode") && VALID_DENSITY_MODES.has(data.density_mode)) {
          setDensityMode(data.density_mode);
          setThemeState((prev) => ({ ...prev, density: data.density_mode }));
        }
        if (!dirty.has("favorites") && isStringArray(data.favorites)) {
          favoritesRef.current = data.favorites;
          setFavorites(data.favorites);
          writeList(FAV_KEY, data.favorites);
        }
        if (!dirty.has("recently_visited") && isStringArray(data.recently_visited)) {
          const initialSvc = initialRouteRef.current?.service;
          const nextRecent =
            initialSvc && initialSvc !== "home" && initialSvc !== "settings" && initialSvc !== "portal"
              ? [initialSvc, ...data.recently_visited.filter((s) => s !== initialSvc)].slice(0, 8)
              : data.recently_visited;
          recentlyVisitedRef.current = nextRecent;
          setRecentlyVisited(nextRecent);
          writeList(RECENT_KEY, nextRecent);
        }

        setExtraPrefs((prev) => {
          const next = { ...prev };
          if (!dirty.has("favorites_display") && VALID_FAV_DISPLAYS.has(data.favorites_display)) {
            next.favorites_display = data.favorites_display;
          }
          if (!dirty.has("favorites_size") && VALID_FAV_SIZES.has(data.favorites_size)) {
            next.favorites_size = data.favorites_size;
          }
          if (!dirty.has("account_colors")) {
            const sanitizedColors = sanitizeAccountColors(data.account_colors);
            if (sanitizedColors) next.account_colors = sanitizedColors;
          }
          if (!dirty.has("home_layout")) {
            const sanitizedLayout = sanitizeHomeLayout(data.home_layout);
            if (sanitizedLayout) next.home_layout = sanitizedLayout;
          }
          if (!dirty.has("hidden_regions") && isStringArray(data.hidden_regions)) {
            next.hidden_regions = data.hidden_regions;
          }
          if (!dirty.has("default_region") && typeof data.default_region === "string" && data.default_region) {
            next.default_region = data.default_region;
          }
          if (!dirty.has("role_history") && Array.isArray(data.role_history)) {
            next.role_history = data.role_history.filter(
              (item): item is RoleHistoryEntry =>
                Boolean(item) &&
                typeof item === "object" &&
                typeof (item as RoleHistoryEntry).role_arn === "string" &&
                (item as RoleHistoryEntry).role_arn.trim().length > 0,
            );
          }
          return next;
        });
      })
      .catch(() => {
        // Degrade silently when backend preferences endpoint is unavailable or unmocked.
      });
    return () => {
      active = false;
    };
  }, []);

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

  const recordRecentService = useCallback(
    (service: string) => {
      if (!service || service === "home" || service === "settings" || service === "portal") return;
      const prev = recentlyVisitedRef.current;
      if (prev[0] === service) return;
      const updated = [service, ...prev.filter((s) => s !== service)].slice(0, 8);
      recentlyVisitedRef.current = updated;
      setRecentlyVisited(updated);
      writeList(RECENT_KEY, updated);
      scheduleSave({ recently_visited: updated });
    },
    [scheduleSave],
  );

  useEffect(() => {
    const onHashChange = () => {
      const next = parseHashRoute(window.location.hash);
      setRoute(next);
      const hashRegion = extractRegionFromHash(window.location.hash);
      if (hashRegion && (regions.length === 0 || regions.includes(hashRegion))) {
        setDefaultAwsRegion(hashRegion);
        setActiveRegionState(hashRegion);
        syncRegionInUrl(hashRegion);
      }
      setContentType("default");
      setSplitPanelState(null);
      setSplitPanelOpen(false);
      setHelpTopic(null);
      recordRecentService(next.service);
    };
    window.addEventListener("hashchange", onHashChange);
    return () => window.removeEventListener("hashchange", onHashChange);
  }, [regions, recordRecentService]);

  const navigate = useCallback(
    (target: string, view?: string, resourceId?: string) => {
      let next: ConsoleRoute;
      const rawForRegion =
        view !== undefined
          ? `#${target}/${view}${resourceId ? `/${encodeURIComponent(resourceId)}` : ""}`
          : `#${target}`;
      next = parseHashRoute(rawForRegion);
      const targetRegion = extractRegionFromHash(rawForRegion);
      if (targetRegion && (regions.length === 0 || regions.includes(targetRegion))) {
        setDefaultAwsRegion(targetRegion);
        setActiveRegionState(targetRegion);
        syncRegionInUrl(targetRegion);
      }
      setRoute(next);
      setContentType("default");
      setSplitPanelState(null);
      setSplitPanelOpen(false);
      setHelpTopic(null);
      const nextHash = formatHashRoute(next, targetRegion);
      if (window.location.hash !== nextHash) {
        window.location.hash = nextHash;
      }
      recordRecentService(next.service);
    },
    [regions, recordRecentService],
  );

  const toggleFavorite = useCallback(
    (serviceId: string) => {
      const prev = favoritesRef.current;
      const updated = prev.includes(serviceId)
        ? prev.filter((s) => s !== serviceId)
        : [...prev, serviceId];
      favoritesRef.current = updated;
      setFavorites(updated);
      writeList(FAV_KEY, updated);
      scheduleSave({ favorites: updated });
    },
    [scheduleSave],
  );

  const toggleThemeMode = useCallback(
    (mode: ConsoleThemeMode) => {
      const effectiveMode = setThemeMode(mode);
      setThemeState((prev) => ({ ...prev, mode, effectiveMode }));
      scheduleSave({ theme_mode: mode });
    },
    [scheduleSave],
  );

  const toggleDensityMode = useCallback(
    (density: ConsoleDensityMode) => {
      setDensityMode(density);
      setThemeState((prev) => ({ ...prev, density }));
      scheduleSave({ density_mode: density });
    },
    [scheduleSave],
  );

  const updatePreferences = useCallback(
    (patch: Partial<ConsolePreferences>) => {
      if (patch.theme_mode !== undefined && VALID_THEME_MODES.has(patch.theme_mode)) {
        const effectiveMode = setThemeMode(patch.theme_mode);
        setThemeState((prev) => ({ ...prev, mode: patch.theme_mode!, effectiveMode }));
      }
      if (patch.density_mode !== undefined && VALID_DENSITY_MODES.has(patch.density_mode)) {
        setDensityMode(patch.density_mode);
        setThemeState((prev) => ({ ...prev, density: patch.density_mode! }));
      }
      if (patch.favorites !== undefined) {
        setFavorites(patch.favorites);
        writeList(FAV_KEY, patch.favorites);
      }
      if (patch.recently_visited !== undefined) {
        setRecentlyVisited(patch.recently_visited);
        writeList(RECENT_KEY, patch.recently_visited);
      }
      setExtraPrefs((prev) => ({
        favorites_display: patch.favorites_display ?? prev.favorites_display,
        favorites_size: patch.favorites_size ?? prev.favorites_size,
        account_colors: patch.account_colors
          ? { ...prev.account_colors, ...patch.account_colors }
          : prev.account_colors,
        home_layout: patch.home_layout ?? prev.home_layout,
        hidden_regions: patch.hidden_regions ?? prev.hidden_regions,
        default_region: patch.default_region ?? prev.default_region,
        role_history: patch.role_history ?? prev.role_history,
      }));
      scheduleSave(patch);
    },
    [scheduleSave],
  );

  const preferences = useMemo<ConsolePreferences>(
    () => ({
      theme_mode: themeState.mode,
      density_mode: themeState.density,
      favorites,
      favorites_display: extraPrefs.favorites_display,
      favorites_size: extraPrefs.favorites_size,
      recently_visited: recentlyVisited,
      account_colors: extraPrefs.account_colors,
      home_layout: extraPrefs.home_layout,
      hidden_regions: extraPrefs.hidden_regions,
      default_region: extraPrefs.default_region,
      role_history: extraPrefs.role_history,
    }),
    [themeState.mode, themeState.density, favorites, recentlyVisited, extraPrefs],
  );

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
  const notifyError = useCallback(
    (header: string, content?: ReactNode) => {
      const rawText = typeof content === "string" ? content : typeof header === "string" ? header : "";
      const decoded = rawText ? parseDecodedAccessDenied(rawText) : null;
      if (decoded) {
        pushFlash(
          "error",
          header,
          <div style={{ display: "flex", flexDirection: "column", gap: 4 }}>
            <div>
              <strong>Action:</strong> {decoded.action || "—"}
              {decoded.resource ? (
                <>
                  {" · "}
                  <strong>Resource:</strong> <span className="aws-mono">{decoded.resource}</span>
                </>
              ) : null}
            </div>
            <div>
              {decoded.source ? (
                <>
                  <strong>Source:</strong> {decoded.source}
                  {" · "}
                </>
              ) : null}
              <strong>Reason:</strong> {decoded.reason || "Access denied"}
            </div>
            <div>
              <button
                type="button"
                className="aws-flash-link-btn"
                onClick={() => navigate("iam", "sts")}
              >
                Decode in STS Decoder
              </button>
            </div>
          </div>,
        );
        return;
      }
      pushFlash("error", header, content);
    },
    [pushFlash, navigate],
  );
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
      preferences,
      updatePreferences,
      flashItems,
      notifySuccess,
      notifyError,
      notifyInfo,
      dismissFlash,
      contentType,
      setContentType,
      splitPanel,
      splitPanelOpen,
      splitPanelPosition,
      setSplitPanel,
      setSplitPanelOpen,
      setSplitPanelPosition,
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
      preferences,
      updatePreferences,
      flashItems,
      notifySuccess,
      notifyError,
      notifyInfo,
      dismissFlash,
      contentType,
      splitPanel,
      splitPanelOpen,
      splitPanelPosition,
      setSplitPanel,
      setSplitPanelPosition,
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

export function useOptionalConsole(): ConsoleContextValue | null {
  return useContext(ConsoleContext);
}

export function useFlash() {
  const { notifySuccess, notifyError, notifyInfo } = useConsole();
  return { notifySuccess, notifyError, notifyInfo };
}

export function useLayoutContentType(type: ConsoleContentType): void {
  const ctx = useOptionalConsole();
  const setContentType = ctx?.setContentType;
  useEffect(() => {
    if (!setContentType) return;
    setContentType(type);
    return () => {
      setContentType("default");
    };
  }, [setContentType, type]);
}
