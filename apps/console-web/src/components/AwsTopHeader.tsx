import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import type { CapabilityManifest } from "../capabilities";
import {
  ACCOUNT_COLOR_HEX,
  fetchHomeWidgets,
  formatAuditAction,
  searchResources,
  switchBack,
  switchRole,
  type ConsoleAccountColor,
  type SearchResultItem,
  type SessionInfo,
} from "../api";
import { formatAccountId } from "../awsClient";
import { useConsole } from "../context/ConsoleContext";
import { useConsoleEvents } from "../hooks/useConsoleEvents";
import {
  ActivitySvg,
  BellSvg,
  ChevronDownSvg,
  GlobeSvg,
  HelpSvg,
  ResourceIcon,
  SearchSvg,
  SettingsSvg,
  StarSvg,
  TerminalSvg,
} from "../icons/ResourceIcons";
import { ServiceIcon, type ServiceIconSize } from "../icons/ServiceIcons";
import {
  availableServices,
  FEATURE_SEARCH_INDEX,
  findService,
  REGION_GROUPS,
  regionDisplayName,
  SERVICE_CATEGORIES,
} from "../serviceCatalog";

interface AwsTopHeaderProps {
  session: SessionInfo;
  manifest: CapabilityManifest;
  onRoleChanged: (principalARN: string) => void;
  onOpenSwitchRole: () => void;
  onOpenCloudShell: () => void;
}

function ArenaCubeIcon() {
  return (
    <svg width="24" height="24" viewBox="0 0 24 24" fill="none" aria-hidden="true">
      <path d="M12 2L21 7V17L12 22L3 17V7L12 2Z" fill="#ff9900" fillOpacity="0.18" stroke="#ff9900" strokeWidth="1.8" />
      <path d="M12 12L21 7M12 12L3 7M12 12V22" stroke="#ff9900" strokeWidth="1.5" strokeLinecap="round" />
    </svg>
  );
}

function ServicesGridIcon() {
  return (
    <svg width="16" height="16" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true">
      <rect x="1" y="1" width="3.5" height="3.5" rx="0.6" />
      <rect x="6.25" y="1" width="3.5" height="3.5" rx="0.6" />
      <rect x="11.5" y="1" width="3.5" height="3.5" rx="0.6" />
      <rect x="1" y="6.25" width="3.5" height="3.5" rx="0.6" />
      <rect x="6.25" y="6.25" width="3.5" height="3.5" rx="0.6" />
      <rect x="11.5" y="6.25" width="3.5" height="3.5" rx="0.6" />
      <rect x="1" y="11.5" width="3.5" height="3.5" rx="0.6" />
      <rect x="6.25" y="11.5" width="3.5" height="3.5" rx="0.6" />
      <rect x="11.5" y="11.5" width="3.5" height="3.5" rx="0.6" />
    </svg>
  );
}

export function ServiceTile({ id, size = "md" }: { id: string; size?: ServiceIconSize }) {
  return <ServiceIcon id={id} size={size} />;
}

function extractAccountIdFromArn(arn: string): string {
  const parts = arn.split(":");
  return parts.length >= 5 ? parts[4] : "";
}

function extractRoleLabelFromArn(arn: string): string {
  const idx = arn.indexOf(":role/");
  if (idx !== -1) return arn.slice(idx + 6);
  return arn.split("/").pop() || arn;
}

export function AwsTopHeader({
  session,
  manifest,
  onRoleChanged,
  onOpenSwitchRole,
  onOpenCloudShell,
}: AwsTopHeaderProps) {
  const {
    route,
    navigate,
    activeRegion,
    setActiveRegion,
    favorites,
    toggleFavorite,
    recentlyVisited,
    themeMode,
    toggleThemeMode,
    densityMode,
    toggleDensityMode,
    preferences,
    updatePreferences,
    openHelp,
    notifySuccess,
    notifyError,
  } = useConsole();
  const qc = useQueryClient();
  const {
    status: sseStatus,
    unreadDeniedCount,
    drawerOpen: activityOpen,
    setDrawerOpen: setActivityOpen,
    resetUnreadDenied,
  } = useConsoleEvents();

  const [megaOpen, setMegaOpen] = useState(false);
  const [activeCat, setActiveCat] = useState<string>("All");
  const [megaFilter, setMegaFilter] = useState("");
  const [searchTerm, setSearchTerm] = useState("");
  const [searchOpen, setSearchOpen] = useState(false);
  const [searchScope, setSearchScope] = useState<"all" | "services" | "features" | "resources">("all");
  const [activeSearchIdx, setActiveSearchIdx] = useState(0);
  const [regionFilter, setRegionFilter] = useState("");
  const [dragFavId, setDragFavId] = useState<string | null>(null);
  const [liveResults, setLiveResults] = useState<SearchResultItem[]>([]);
  const [openPopover, setOpenPopover] = useState<"notif" | "help" | "settings" | "region" | "account" | null>(null);
  const [nowMs, setNowMs] = useState(() => Date.now());

  useEffect(() => {
    setMegaOpen(false);
    setSearchOpen(false);
    setOpenPopover(null);
    setRegionFilter("");
  }, [route.service, route.view, route.resourceId]);

  useEffect(() => {
    setActiveSearchIdx(0);
  }, [searchTerm, searchScope, searchOpen]);

  useEffect(() => {
    const id = window.setInterval(() => setNowMs(Date.now()), 30_000);
    return () => window.clearInterval(id);
  }, []);

  useEffect(() => {
    const q = searchTerm.trim();
    if (!searchOpen || q.length < 2) {
      setLiveResults([]);
      return;
    }
    setLiveResults([]);
    let cancelled = false;
    const ac = new AbortController();
    const timer = window.setTimeout(() => {
      searchResources(q, activeRegion, ac.signal)
        .then((res) => {
          if (!cancelled) setLiveResults(res.items ?? []);
        })
        .catch(() => {
          if (!cancelled) setLiveResults([]);
        });
    }, 180);
    return () => {
      cancelled = true;
      ac.abort();
      window.clearTimeout(timer);
    };
  }, [searchTerm, searchOpen, activeRegion]);

  const searchInputRef = useRef<HTMLInputElement | null>(null);
  const headerRef = useRef<HTMLElement | null>(null);

  const svcs = useMemo(() => availableServices(manifest), [manifest]);
  const currentService = route.service !== "home" && route.service !== "settings" ? findService(route.service) : undefined;
  const isGlobalView = Boolean(currentService?.isGlobal);

  // Keyboard shortcuts: Alt+S / Option+S or "/" focuses Unified Search; Escape closes overlays
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const target = e.target as HTMLElement | null;
      const typing = target && ["INPUT", "TEXTAREA", "SELECT"].includes(target.tagName);
      if ((e.altKey && (e.key === "s" || e.key === "S")) || (!typing && e.key === "/")) {
        e.preventDefault();
        searchInputRef.current?.focus();
        setSearchOpen(true);
        setMegaOpen(false);
        setOpenPopover(null);
      } else if (e.key === "Escape") {
        setMegaOpen(false);
        setSearchOpen(false);
        setOpenPopover(null);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  // Close popovers on outside click
  useEffect(() => {
    const onClick = (e: MouseEvent) => {
      if (headerRef.current && !headerRef.current.contains(e.target as Node)) {
        setOpenPopover(null);
        setSearchOpen(false);
      }
    };
    document.addEventListener("mousedown", onClick);
    return () => document.removeEventListener("mousedown", onClick);
  }, []);

  const categoriesPresent = useMemo(() => {
    const set = new Set(svcs.map((s) => s.category));
    return ["All", ...SERVICE_CATEGORIES.filter((c) => set.has(c))];
  }, [svcs]);

  const megaServices = useMemo(() => {
    const q = megaFilter.trim().toLowerCase();
    return svcs.filter((s) => {
      if (activeCat !== "All" && s.category !== activeCat) return false;
      if (!q) return true;
      return (
        s.name.toLowerCase().includes(q) ||
        s.id.toLowerCase().includes(q) ||
        s.description.toLowerCase().includes(q)
      );
    });
  }, [svcs, activeCat, megaFilter]);

  const recentServices = useMemo(
    () =>
      recentlyVisited
        .map((id) => svcs.find((s) => s.id === id))
        .filter((s): s is NonNullable<typeof s> => Boolean(s)),
    [recentlyVisited, svcs],
  );

  // Unified search results: Services + Feature deep-links + cached live resources
  const searchResults = useMemo(() => {
    const q = searchTerm.trim().toLowerCase();
    if (!q) {
      return {
        services: svcs.slice(0, 6),
        features: FEATURE_SEARCH_INDEX.slice(0, 5),
        resources: [] as Array<{ label: string; sub: string; go: () => void }>,
      };
    }
    const svcIds = new Set(svcs.map((s) => s.id));
    const services = svcs
      .filter(
        (s) =>
          s.name.toLowerCase().includes(q) ||
          s.shortName.toLowerCase().includes(q) ||
          s.id.toLowerCase().includes(q) ||
          s.description.toLowerCase().includes(q),
      )
      .slice(0, 8);
    const features = FEATURE_SEARCH_INDEX.filter(
      (f) =>
        svcIds.has(f.serviceId) &&
        (f.title.toLowerCase().includes(q) || f.keywords.toLowerCase().includes(q)),
    ).slice(0, 8);

    const resources: Array<{ label: string; sub: string; go: () => void }> = [];
    const ec2Cache = qc.getQueryData<{ instances?: Array<{ id: string; state: string; private_ip: string }> }>(["ec2-instances", activeRegion]);
    for (const inst of ec2Cache?.instances ?? []) {
      if (inst.id.toLowerCase().includes(q) || inst.private_ip.includes(q)) {
        resources.push({ label: inst.id, sub: `EC2 Instance (${inst.state})`, go: () => navigate("ec2", "instances", inst.id) });
      }
    }
    const vpcCache = qc.getQueryData<{ vpcs?: Array<{ id: string; cidr_block: string }>; security_groups?: Array<{ id: string; name: string }> }>(["vpc", activeRegion]);
    for (const v of vpcCache?.vpcs ?? []) {
      if (v.id.toLowerCase().includes(q) || v.cidr_block.includes(q)) {
        resources.push({ label: v.id, sub: `VPC (${v.cidr_block})`, go: () => navigate("vpc", "vpcs", v.id) });
      }
    }
    for (const sg of vpcCache?.security_groups ?? []) {
      if (sg.id.toLowerCase().includes(q) || sg.name.toLowerCase().includes(q)) {
        resources.push({ label: `${sg.name} (${sg.id})`, sub: "Security Group", go: () => navigate("vpc", "security-groups", sg.id) });
      }
    }
    const iamCache = qc.getQueryData<{ roles?: Array<{ name: string }>; users?: Array<{ name: string }> }>(["iam"]);
    for (const r of iamCache?.roles ?? []) {
      if (r.name.toLowerCase().includes(q)) {
        resources.push({ label: r.name, sub: "IAM Role", go: () => navigate("iam", "roles", r.name) });
      }
    }
    for (const u of iamCache?.users ?? []) {
      if (u.name.toLowerCase().includes(q)) {
        resources.push({ label: u.name, sub: "IAM User", go: () => navigate("iam", "users", u.name) });
      }
    }
    return { services, features, resources: resources.slice(0, 6) };
  }, [searchTerm, svcs, qc, navigate, activeRegion]);

  // Reactive Notifications bell backed by GET /api/console/home-widgets
  const homeWidgetsQ = useQuery({
    queryKey: ["home-widgets", activeRegion],
    queryFn: () => fetchHomeWidgets(activeRegion),
    retry: false,
  });
  const hw = homeWidgetsQ.data;
  const healthIssues = hw?.health?.open_issues ?? 0;
  const healthItems = hw?.health?.items ?? [];
  const securityFailed = hw?.security?.failed_controls ?? 0;
  const alarmCount = hw?.alarms?.alarm ?? 0;
  const deniedEvents = hw?.denied_events ?? [];
  const notifCount = healthIssues + securityFailed + alarmCount + deniedEvents.length;

  const mgmtID = session.management_account_id || session.account_id;
  const memberAccounts = (session.accounts || []).filter((a) => a.id !== mgmtID);
  const isSwitched = session.account_id !== mgmtID || session.principal_arn.includes(":assumed-role/");
  const roleShort = session.principal_arn.split("/").pop() || session.principal_arn;

  // Account Color strip from server-persisted preferences
  const configuredColor: ConsoleAccountColor | undefined = preferences.account_colors[session.account_id];
  const accountColorKey: ConsoleAccountColor = configuredColor ?? (isSwitched ? "orange" : "green");
  const accountColorHex =
    configuredColor === "none"
      ? undefined
      : configuredColor
        ? ACCOUNT_COLOR_HEX[configuredColor]
        : isSwitched
          ? "#ff9900"
          : "#2ea043";

  // Session expiration countdown (< 15 minutes remaining)
  const expiresMs = Date.parse(session.expires_at);
  const remainingMs = Number.isFinite(expiresMs) ? expiresMs - nowMs : Infinity;
  const remainingMinutes =
    remainingMs > 0 && remainingMs < 15 * 60 * 1000 ? Math.max(1, Math.ceil(remainingMs / 60_000)) : null;

  // Grouped region visibility calculations
  const hiddenSet = useMemo(() => new Set(preferences.hidden_regions), [preferences.hidden_regions]);
  const sessionSet = useMemo(() => new Set(session.regions), [session.regions]);
  const regionQuery = regionFilter.trim().toLowerCase();
  const matchesRegion = (code: string, label: string) =>
    !regionQuery || code.toLowerCase().includes(regionQuery) || label.toLowerCase().includes(regionQuery);

  const groupedEnabledRegions = useMemo(
    () =>
      REGION_GROUPS.map((g) => ({
        group: g.group,
        regions: g.regions.filter(
          (r) => sessionSet.has(r.code) && !hiddenSet.has(r.code) && matchesRegion(r.code, r.label),
        ),
      })).filter((g) => g.regions.length > 0),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [sessionSet, hiddenSet, regionQuery],
  );
  const extraSessionRegions = useMemo(() => {
    const catalogSet = new Set(REGION_GROUPS.flatMap((g) => g.regions.map((r) => r.code)));
    return session.regions.filter(
      (r) => !catalogSet.has(r) && !hiddenSet.has(r) && matchesRegion(r, regionDisplayName(r)),
    );
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session.regions, hiddenSet, regionQuery]);
  const disabledOrOptInRegions = useMemo(
    () =>
      REGION_GROUPS.flatMap((g) =>
        g.regions
          .filter(
            (r) =>
              (!sessionSet.has(r.code) || hiddenSet.has(r.code)) &&
              matchesRegion(r.code, r.label),
          )
          .map((r) => ({
            ...r,
            group: g.group,
            statusLabel: hiddenSet.has(r.code) && sessionSet.has(r.code) ? "Hidden" : r.optIn ? "Opt-in" : "Disabled",
          })),
      ),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [sessionSet, hiddenSet, regionQuery],
  );

  // Scoped unified search items for display + keyboard navigation
  const visibleServices = searchScope === "all" || searchScope === "services" ? searchResults.services : [];
  const visibleFeatures = searchScope === "all" || searchScope === "features" ? searchResults.features : [];
  const visibleLiveResources = searchScope === "all" || searchScope === "resources" ? liveResults : [];
  const visibleCachedResources =
    (searchScope === "all" || searchScope === "resources") && liveResults.length === 0
      ? searchResults.resources
      : [];

  const selectableResults = useMemo(() => {
    const list: Array<{ go: () => void }> = [];
    for (const s of visibleServices) {
      list.push({ go: () => navigate(s.id, s.defaultView) });
    }
    for (const f of visibleFeatures) {
      list.push({ go: () => navigate(f.serviceId, f.view) });
    }
    for (const lr of visibleLiveResources) {
      const resourceId = lr.service === "s3" || lr.service === "lambda" ? lr.name : lr.id || lr.name;
      list.push({ go: () => navigate(lr.service, lr.view, resourceId || undefined) });
    }
    for (const res of visibleCachedResources) {
      list.push({ go: res.go });
    }
    return list;
  }, [visibleServices, visibleFeatures, visibleLiveResources, visibleCachedResources, navigate]);

  const handleReorderFavorite = (fromId: string, toId: string) => {
    if (!fromId || !toId || fromId === toId) return;
    const fromIdx = favorites.indexOf(fromId);
    const toIdx = favorites.indexOf(toId);
    if (fromIdx === -1 || toIdx === -1) return;
    const next = [...favorites];
    const [moved] = next.splice(fromIdx, 1);
    next.splice(toIdx, 0, moved);
    updatePreferences({ favorites: next });
  };

  const copyText = async (text: string, label: string) => {
    try {
      await navigator.clipboard.writeText(text);
      notifySuccess(`Copied ${label}`);
    } catch {
      notifyError(`Unable to copy ${label}`);
    }
  };

  const handleAssumeAccount = async (acctId: string, roleName: string) => {
    try {
      const res = await switchRole(`arn:aws:iam::${acctId}:role/${roleName}`, "console-user", "", isSwitched);
      onRoleChanged(res.principal_arn);
      setOpenPopover(null);
      notifySuccess(`Switched to ${res.principal_arn}`);
    } catch (e) {
      notifyError("Failed to switch account", e instanceof Error ? e.message : String(e));
    }
  };

  const handleAssumeRoleArn = async (roleArn: string) => {
    try {
      const res = await switchRole(roleArn, "console-user", "", isSwitched);
      onRoleChanged(res.principal_arn);
      setOpenPopover(null);
      notifySuccess(`Switched to ${res.principal_arn}`);
    } catch (e) {
      notifyError("Failed to switch role", e instanceof Error ? e.message : String(e));
    }
  };

  const handleSwitchBack = async () => {
    try {
      await switchBack();
      onRoleChanged("");
      setOpenPopover(null);
      notifySuccess(`Returned to management account ${formatAccountId(mgmtID)}`);
    } catch (e) {
      notifyError("Failed to switch back", e instanceof Error ? e.message : String(e));
    }
  };

  const favServices = favorites
    .map((id) => svcs.find((s) => s.id === id))
    .filter((s): s is NonNullable<typeof s> => Boolean(s));

  const favDisplay = preferences.favorites_display;
  const favSize = preferences.favorites_size;
  const favIconSize: ServiceIconSize = favSize === "large" ? "md" : "sm";

  return (
    <header id="aws-arena-top-chrome" ref={headerRef}>
      <div className="aws-global-bar" role="banner">
        {/* Left: Home Logo + 9-dot Services */}
        <div className="aws-global-left">
          <button
            type="button"
            className="aws-home-btn"
            aria-label="AWS Arena Console Home"
            onClick={() => {
              navigate("home");
              setMegaOpen(false);
            }}
          >
            <ArenaCubeIcon />
            <span>AWS Arena</span>
          </button>

          <button
            type="button"
            className={`aws-bar-btn ${megaOpen ? "active" : ""}`}
            aria-expanded={megaOpen}
            aria-label="Services"
            onClick={() => {
              setMegaOpen((v) => !v);
              setOpenPopover(null);
              setSearchOpen(false);
            }}
          >
            <ServicesGridIcon />
            <span>Services</span>
          </button>
        </div>

        {/* Center-left: Unified Search Bar [Alt+S] */}
        <div className="aws-search-wrap">
          <div className="aws-search-input-box">
            <span aria-hidden="true" style={{ color: "#9ba7b6", display: "inline-flex" }}><SearchSvg /></span>
            <input
              ref={searchInputRef}
              type="text"
              className="aws-search-input"
              aria-label="Search for services, features, and resources"
              placeholder="Search for services, features, resources..."
              value={searchTerm}
              onFocus={() => {
                setSearchOpen(true);
                setMegaOpen(false);
                setOpenPopover(null);
              }}
              onChange={(e) => {
                setSearchTerm(e.target.value);
                setSearchOpen(true);
              }}
              onKeyDown={(e) => {
                if (!searchOpen && (e.key === "ArrowDown" || e.key === "ArrowUp")) {
                  setSearchOpen(true);
                  return;
                }
                if (e.key === "ArrowDown" && selectableResults.length > 0) {
                  e.preventDefault();
                  setActiveSearchIdx((idx) => (idx + 1) % selectableResults.length);
                } else if (e.key === "ArrowUp" && selectableResults.length > 0) {
                  e.preventDefault();
                  setActiveSearchIdx((idx) => (idx - 1 + selectableResults.length) % selectableResults.length);
                } else if (e.key === "Enter" && selectableResults.length > 0) {
                  e.preventDefault();
                  const clampedIdx = activeSearchIdx % selectableResults.length;
                  selectableResults[clampedIdx]?.go();
                  setSearchOpen(false);
                  setSearchTerm("");
                }
              }}
            />
            {searchTerm ? (
              <button
                type="button"
                aria-label="Clear search"
                onClick={() => setSearchTerm("")}
                style={{ border: "none", background: "transparent", color: "#9ba7b6", cursor: "pointer" }}
              >
                ×
              </button>
            ) : (
              <span className="aws-keycap">Alt+S</span>
            )}
          </div>
          {searchOpen && (
            <div className="aws-search-dropdown" role="listbox" aria-label="Search results">
              <div className="aws-search-tabs" role="tablist" aria-label="Search scope">
                {(
                  [
                    { id: "all", label: "All" },
                    { id: "services", label: "Services" },
                    { id: "features", label: "Features" },
                    { id: "resources", label: "Resources" },
                  ] as const
                ).map((tab) => (
                  <button
                    key={tab.id}
                    type="button"
                    role="tab"
                    aria-selected={searchScope === tab.id}
                    className={`aws-search-tab ${searchScope === tab.id ? "active" : ""}`}
                    onClick={() => setSearchScope(tab.id)}
                  >
                    {tab.label}
                  </button>
                ))}
              </div>
              {(() => {
                let optionCursor = 0;
                const clampedActive =
                  selectableResults.length > 0 ? activeSearchIdx % selectableResults.length : -1;
                return (
                  <>
                    {visibleServices.length > 0 && (
                      <>
                        <div className="aws-search-group-label">Services</div>
                        {visibleServices.map((s) => {
                          const myIdx = optionCursor++;
                          const isActive = myIdx === clampedActive;
                          return (
                            <button
                              key={s.id}
                              type="button"
                              role="option"
                              aria-selected={isActive}
                              className={`aws-search-result ${isActive ? "active" : ""}`}
                              onMouseEnter={() => setActiveSearchIdx(myIdx)}
                              onClick={() => {
                                navigate(s.id, s.defaultView);
                                setSearchOpen(false);
                                setSearchTerm("");
                              }}
                            >
                              <ServiceTile id={s.id} />
                              <div style={{ flex: 1 }}>
                                <div style={{ fontWeight: 700, fontSize: 13 }}>{s.name}</div>
                                <div style={{ fontSize: 11, opacity: 0.75 }}>{s.description}</div>
                              </div>
                            </button>
                          );
                        })}
                      </>
                    )}
                    {visibleFeatures.length > 0 && (
                      <>
                        <div className="aws-search-group-label">Features</div>
                        {visibleFeatures.map((f) => {
                          const myIdx = optionCursor++;
                          const isActive = myIdx === clampedActive;
                          return (
                            <button
                              key={`${f.serviceId}:${f.view}`}
                              type="button"
                              role="option"
                              aria-selected={isActive}
                              className={`aws-search-result ${isActive ? "active" : ""}`}
                              onMouseEnter={() => setActiveSearchIdx(myIdx)}
                              onClick={() => {
                                navigate(f.serviceId, f.view);
                                setSearchOpen(false);
                                setSearchTerm("");
                              }}
                            >
                              <ServiceTile id={f.serviceId} size="sm" />
                              <span style={{ fontSize: 13 }}>{f.title}</span>
                            </button>
                          );
                        })}
                      </>
                    )}
                    {visibleLiveResources.length > 0 && (
                      <>
                        <div className="aws-search-group-label">Live resources ({activeRegion})</div>
                        {visibleLiveResources.map((lr) => {
                          const myIdx = optionCursor++;
                          const isActive = myIdx === clampedActive;
                          return (
                            <button
                              key={`${lr.service}:${lr.resource_type}:${lr.id}`}
                              type="button"
                              role="option"
                              aria-selected={isActive}
                              className={`aws-search-result ${isActive ? "active" : ""}`}
                              onMouseEnter={() => setActiveSearchIdx(myIdx)}
                              onClick={() => {
                                const resourceId =
                                  lr.service === "s3" || lr.service === "lambda" ? lr.name : lr.id || lr.name;
                                navigate(lr.service, lr.view, resourceId || undefined);
                                setSearchOpen(false);
                                setSearchTerm("");
                              }}
                            >
                              <ResourceIcon type={lr.resource_type} size={18} />
                              <div style={{ flex: 1, minWidth: 0 }}>
                                <div className="aws-mono" style={{ fontWeight: 600, fontSize: 12 }}>
                                  {lr.name}
                                </div>
                                <div style={{ fontSize: 11, opacity: 0.72 }}>
                                  {lr.service.toUpperCase()}
                                  {lr.id && lr.id !== lr.name ? ` · ${lr.id}` : ""}
                                  {lr.detail ? ` · ${lr.detail}` : ""}
                                </div>
                              </div>
                            </button>
                          );
                        })}
                      </>
                    )}
                    {visibleCachedResources.length > 0 && (
                      <>
                        <div className="aws-search-group-label">Session Resources</div>
                        {visibleCachedResources.map((res, idx) => {
                          const myIdx = optionCursor++;
                          const isActive = myIdx === clampedActive;
                          return (
                            <button
                              key={idx}
                              type="button"
                              role="option"
                              aria-selected={isActive}
                              className={`aws-search-result ${isActive ? "active" : ""}`}
                              onMouseEnter={() => setActiveSearchIdx(myIdx)}
                              onClick={() => {
                                res.go();
                                setSearchOpen(false);
                                setSearchTerm("");
                              }}
                            >
                              <span className="aws-mono" style={{ fontWeight: 600, fontSize: 12 }}>
                                {res.label}
                              </span>
                              <span style={{ fontSize: 11, opacity: 0.7 }}>{res.sub}</span>
                            </button>
                          );
                        })}
                      </>
                    )}
                    {selectableResults.length === 0 && (
                      <div style={{ padding: "12px 14px", fontSize: 12, opacity: 0.75 }}>
                        No matches{searchTerm ? <> for &ldquo;{searchTerm}&rdquo;</> : ""}.
                      </div>
                    )}
                  </>
                );
              })()}
            </div>
          )}
        </div>

        {/* Right utilities: CloudShell, Notifications, Help, Settings, Region, Account */}
        <div className="aws-global-right">
          {remainingMinutes !== null && (
            <span className="aws-expiry-pill" title={`Session expires at ${session.expires_at}`}>
              Expires in {remainingMinutes}m
            </span>
          )}

          <button
            type="button"
            className="aws-bar-btn"
            title="CloudShell"
            aria-label="CloudShell"
            onClick={onOpenCloudShell}
          >
            <TerminalSvg />
            <span>CloudShell</span>
          </button>

          <button
            type="button"
            className={`aws-bar-btn ${activityOpen ? "active" : ""}`}
            title={`Live Activity (${sseStatus})`}
            aria-label="Activity"
            aria-pressed={activityOpen}
            onClick={() => {
              const next = !activityOpen;
              setActivityOpen(next);
              if (next) resetUnreadDenied();
            }}
          >
            <span className="aws-activity-btn-icon">
              <ActivitySvg />
              <span
                className={`aws-sse-dot ${sseStatus}`}
                aria-hidden="true"
                data-testid="activity-sse-dot"
              />
            </span>
            <span>Activity</span>
            {unreadDeniedCount > 0 && (
              <span className="aws-badge-dot" data-testid="activity-denied-badge">
                {unreadDeniedCount}
              </span>
            )}
          </button>

          <div className="aws-popover-anchor">
            <button
              type="button"
              className={`aws-bar-btn ${openPopover === "notif" ? "active" : ""}`}
              aria-label="Notifications"
              title="Notifications"
              onClick={() => {
                setOpenPopover((p) => (p === "notif" ? null : "notif"));
                setMegaOpen(false);
              }}
            >
              <BellSvg />
              {notifCount > 0 && <span className="aws-badge-dot">{notifCount}</span>}
            </button>
            {openPopover === "notif" && (
              <div className="aws-popover-panel" role="dialog" aria-label="Notifications">
                <div style={{ fontWeight: 700, marginBottom: 8 }}>Notifications ({notifCount})</div>
                {notifCount === 0 ? (
                  <div style={{ fontSize: 12, color: "#9ba7b6" }}>No active health issues, alarms, findings, or denied API calls.</div>
                ) : (
                  <>
                    {healthIssues > 0 && (
                      <button
                        type="button"
                        className="aws-popover-item"
                        onClick={() => {
                          navigate("home");
                          setOpenPopover(null);
                        }}
                      >
                        <span style={{ color: "#ff9900" }}>
                          ● {healthItems[0]?.title || `${healthIssues} open issue${healthIssues === 1 ? "" : "s"}`}
                        </span>
                        <span style={{ fontSize: 11, color: "#9ba7b6" }}>Health ({healthIssues})</span>
                      </button>
                    )}
                    {securityFailed > 0 && (
                      <button
                        type="button"
                        className="aws-popover-item"
                        onClick={() => {
                          navigate("controltower", "findings");
                          setOpenPopover(null);
                        }}
                      >
                        <span style={{ color: "#ff7a7a" }}>● {securityFailed} failed controls</span>
                        <span style={{ fontSize: 11, color: "#9ba7b6" }}>Security</span>
                      </button>
                    )}
                    {alarmCount > 0 && (
                      <button
                        type="button"
                        className="aws-popover-item"
                        onClick={() => {
                          navigate("cloudwatch", "alarms");
                          setOpenPopover(null);
                        }}
                      >
                        <span style={{ color: "#ff7a7a" }}>● {alarmCount} alarms in ALARM state</span>
                        <span style={{ fontSize: 11, color: "#9ba7b6" }}>CloudWatch</span>
                      </button>
                    )}
                    {deniedEvents.slice(0, 5).map((ev, idx) => (
                      <button
                        key={`ev-${ev.id ?? idx}`}
                        type="button"
                        className="aws-popover-item"
                        onClick={() => {
                          navigate("cloudtrail", "events");
                          setOpenPopover(null);
                        }}
                      >
                        <span>Denied: {formatAuditAction(ev)}</span>
                        <span style={{ fontSize: 11, color: "#ff7a7a" }}>{ev.error_code}</span>
                      </button>
                    ))}
                  </>
                )}
              </div>
            )}
          </div>

          <div className="aws-popover-anchor">
            <button
              type="button"
              className={`aws-bar-btn ${openPopover === "help" ? "active" : ""}`}
              aria-label="Help"
              title="Support & help"
              onClick={() => {
                setOpenPopover((p) => (p === "help" ? null : "help"));
                setMegaOpen(false);
              }}
            >
              <HelpSvg />
            </button>
            {openPopover === "help" && (
              <div className="aws-popover-panel" role="dialog" aria-label="Help and support">
                <div style={{ fontWeight: 700, marginBottom: 8 }}>Support &amp; Help</div>
                <button
                  type="button"
                  className="aws-popover-item"
                  onClick={() => {
                    openHelp(currentService?.id, route.view);
                    setOpenPopover(null);
                  }}
                >
                  <span>Contextual help panel</span>
                </button>
                <button
                  type="button"
                  className="aws-popover-item"
                  onClick={() => {
                    navigate("iam", "sts");
                    setOpenPopover(null);
                  }}
                >
                  <span>STS Decoder</span>
                </button>
                <button
                  type="button"
                  className="aws-popover-item"
                  onClick={() => {
                    navigate("iam", "simulator");
                    setOpenPopover(null);
                  }}
                >
                  <span>IAM Policy Simulator</span>
                </button>
                <div className="aws-popover-sep" />
                <button
                  type="button"
                  className="aws-popover-item"
                  onClick={() => {
                    onOpenCloudShell();
                    setOpenPopover(null);
                  }}
                >
                  <span>Open CloudShell</span>
                </button>
                <button
                  type="button"
                  className="aws-popover-item"
                  onClick={() => {
                    navigate("settings", "user");
                    setOpenPopover(null);
                  }}
                >
                  <span>Unified Settings</span>
                </button>
              </div>
            )}
          </div>

          <div className="aws-popover-anchor">
            <button
              type="button"
              className={`aws-bar-btn ${openPopover === "settings" ? "active" : ""}`}
              aria-label="Settings"
              title="Display settings"
              onClick={() => {
                setOpenPopover((p) => (p === "settings" ? null : "settings"));
                setMegaOpen(false);
              }}
            >
              <SettingsSvg />
            </button>
            {openPopover === "settings" && (
              <div className="aws-popover-panel" role="dialog" aria-label="Console Settings">
                <div style={{ fontWeight: 700, marginBottom: 8 }}>Visual mode</div>
                <button
                  type="button"
                  className="aws-popover-item"
                  onClick={() => toggleThemeMode("light")}
                >
                  <span>Light mode</span>
                  <span>{themeMode === "light" ? "✓" : ""}</span>
                </button>
                <button
                  type="button"
                  className="aws-popover-item"
                  onClick={() => toggleThemeMode("dark")}
                >
                  <span>Dark mode</span>
                  <span>{themeMode === "dark" ? "✓" : ""}</span>
                </button>
                <button
                  type="button"
                  className="aws-popover-item"
                  onClick={() => toggleThemeMode("system")}
                >
                  <span>Browser default</span>
                  <span>{themeMode === "system" ? "✓" : ""}</span>
                </button>
                <div className="aws-popover-sep" />
                <div style={{ fontWeight: 700, marginBottom: 8 }}>Information density</div>
                <button
                  type="button"
                  className="aws-popover-item"
                  onClick={() => toggleDensityMode("comfortable")}
                >
                  <span>Comfortable</span>
                  <span>{densityMode === "comfortable" ? "✓" : ""}</span>
                </button>
                <button
                  type="button"
                  className="aws-popover-item"
                  onClick={() => toggleDensityMode("compact")}
                >
                  <span>Compact</span>
                  <span>{densityMode === "compact" ? "✓" : ""}</span>
                </button>
                <div className="aws-popover-sep" />
                <button
                  type="button"
                  className="aws-popover-item"
                  onClick={() => {
                    navigate("settings", "user");
                    setOpenPopover(null);
                  }}
                >
                  <span style={{ color: "#539fe5", fontWeight: 600 }}>See all user settings</span>
                </button>
              </div>
            )}
          </div>

          <div className="aws-bar-divider" />

          {/* Region Selector */}
          <div className="aws-popover-anchor">
            <button
              type="button"
              className={`aws-bar-btn ${openPopover === "region" ? "active" : ""}`}
              aria-label="Region selector"
              onClick={() => {
                setOpenPopover((p) => {
                  const next = p === "region" ? null : "region";
                  if (next === null) setRegionFilter("");
                  return next;
                });
                setMegaOpen(false);
              }}
            >
              <GlobeSvg />
              <span>{isGlobalView ? "Global" : regionDisplayName(activeRegion).replace(/^United States \((.+)\)$/, "$1")}</span>
              <ChevronDownSvg />
            </button>
            {openPopover === "region" && (
              <div className="aws-popover-panel aws-region-panel" role="menu" aria-label="Regions">
                <div style={{ fontWeight: 700, marginBottom: 4 }}>
                  {isGlobalView ? "Global service" : "Session regions"}
                </div>
                <div style={{ fontSize: 11, color: "#9ba7b6", marginBottom: 8 }}>
                  {isGlobalView
                    ? `${currentService?.name} does not require region selection.`
                    : "Locked to regions enabled for this session."}
                </div>
                <input
                  type="text"
                  className="aws-region-search"
                  aria-label="Filter regions"
                  placeholder="Filter regions..."
                  value={regionFilter}
                  onChange={(e) => setRegionFilter(e.target.value)}
                />

                {groupedEnabledRegions.map((g) => (
                  <div key={g.group} className="aws-region-group">
                    <div className="aws-region-group-label">{g.group}</div>
                    {g.regions.map((r) => (
                      <button
                        key={r.code}
                        type="button"
                        role="menuitem"
                        className="aws-popover-item"
                        onClick={() => {
                          setActiveRegion(r.code);
                          setOpenPopover(null);
                        }}
                      >
                        <span>
                          {r.label}{" "}
                          <span className="aws-mono" style={{ color: "#9ba7b6" }}>{r.code}</span>
                        </span>
                        <span>{r.code === activeRegion ? "✓" : ""}</span>
                      </button>
                    ))}
                  </div>
                ))}

                {extraSessionRegions.length > 0 && (
                  <div className="aws-region-group">
                    <div className="aws-region-group-label">Other session regions</div>
                    {extraSessionRegions.map((r) => (
                      <button
                        key={r}
                        type="button"
                        role="menuitem"
                        className="aws-popover-item"
                        onClick={() => {
                          setActiveRegion(r);
                          setOpenPopover(null);
                        }}
                      >
                        <span>
                          {regionDisplayName(r)}{" "}
                          <span className="aws-mono" style={{ color: "#9ba7b6" }}>{r}</span>
                        </span>
                        <span>{r === activeRegion ? "✓" : ""}</span>
                      </button>
                    ))}
                  </div>
                )}

                {disabledOrOptInRegions.length > 0 && (
                  <>
                    <div className="aws-popover-sep" />
                    <div style={{ fontSize: 11, fontWeight: 700, color: "#9ba7b6", marginBottom: 4 }}>
                      Disabled / Opt-in ({disabledOrOptInRegions.length})
                    </div>
                    {disabledOrOptInRegions.map((r) => (
                      <button
                        key={r.code}
                        type="button"
                        className="aws-popover-item"
                        disabled
                        aria-disabled="true"
                        title={
                          r.statusLabel === "Hidden"
                            ? "Hidden in Account settings"
                            : "Start a session with this region enabled to use it"
                        }
                        style={{ opacity: 0.45, cursor: "not-allowed" }}
                      >
                        <span>
                          {r.label}{" "}
                          <span className="aws-mono" style={{ color: "#9ba7b6" }}>{r.code}</span>
                        </span>
                        <span style={{ fontSize: 10, color: "#9ba7b6" }}>{r.statusLabel}</span>
                      </button>
                    ))}
                  </>
                )}

                <div className="aws-popover-sep" />
                <button
                  type="button"
                  className="aws-popover-item"
                  onClick={() => {
                    navigate("settings", "account");
                    setOpenPopover(null);
                  }}
                >
                  <span style={{ color: "#539fe5", fontWeight: 600 }}>Manage region visibility</span>
                </button>
              </div>
            )}
          </div>

          {/* Account / Role Dropdown */}
          <div className="aws-popover-anchor">
            <button
              type="button"
              className={`aws-bar-btn aws-acct-btn ${openPopover === "account" ? "active" : ""}`}
              aria-label="Account menu"
              data-account-color={accountColorKey}
              style={
                accountColorHex
                  ? { borderBottomWidth: 3, borderBottomStyle: "solid", borderBottomColor: accountColorHex }
                  : undefined
              }
              onClick={() => {
                setOpenPopover((p) => (p === "account" ? null : "account"));
                setMegaOpen(false);
              }}
            >
              {accountColorHex && (
                <span
                  className="aws-acct-swatch"
                  style={{ backgroundColor: accountColorHex }}
                />
              )}
              <span>
                {roleShort} @ {formatAccountId(session.account_id)}
              </span>
              <ChevronDownSvg />
            </button>
            {openPopover === "account" && (
              <div className="aws-popover-panel" role="menu" aria-label="Account details">
                {accountColorHex && (
                  <div
                    className="aws-acct-strip"
                    style={{ backgroundColor: accountColorHex }}
                    aria-hidden="true"
                  />
                )}
                <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", marginBottom: 4 }}>
                  <span style={{ fontSize: 11, color: "#9ba7b6" }}>Account ID</span>
                  <button
                    type="button"
                    className="aws-bar-btn"
                    style={{ height: 22, padding: "0 6px", fontSize: 11 }}
                    onClick={() => copyText(session.account_id, "Account ID")}
                  >
                    Copy
                  </button>
                </div>
                <div className="aws-mono" style={{ fontWeight: 700, fontSize: 13, marginBottom: 6 }}>
                  {formatAccountId(session.account_id)}
                </div>
                <div style={{ fontSize: 11, color: "#9ba7b6", wordBreak: "break-all", marginBottom: 6 }}>
                  {session.principal_arn}
                </div>
                {remainingMinutes !== null && (
                  <div style={{ fontSize: 11, color: "#ff9900", marginBottom: 8 }}>
                    Session expires in {remainingMinutes}m
                  </div>
                )}
                <button
                  type="button"
                  className="aws-popover-item"
                  onClick={() =>
                    copyText(
                      session.cli_env.replace(/AWS_DEFAULT_REGION=\S+/, `AWS_DEFAULT_REGION=${activeRegion}`),
                      "CLI credentials",
                    )
                  }
                >
                  <span>Copy CLI environment exports</span>
                  <span>Copy</span>
                </button>
                <div className="aws-popover-sep" />
                <button
                  type="button"
                  className="aws-popover-item"
                  onClick={() => {
                    navigate("billing", "cost-explorer");
                    setOpenPopover(null);
                  }}
                >
                  <span>Billing and Cost Management</span>
                </button>
                <button
                  type="button"
                  className="aws-popover-item"
                  onClick={() => {
                    navigate("iam", "users");
                    setOpenPopover(null);
                  }}
                >
                  <span>Security credentials</span>
                </button>
                <button
                  type="button"
                  className="aws-popover-item"
                  onClick={() => {
                    navigate("organizations", "accounts");
                    setOpenPopover(null);
                  }}
                >
                  <span>Organization</span>
                </button>
                {memberAccounts.length > 0 && (
                  <>
                    <div className="aws-popover-sep" />
                    <div style={{ fontSize: 11, fontWeight: 700, color: "#9ba7b6", marginBottom: 4 }}>
                      Organization Accounts
                    </div>
                    {memberAccounts.map((a) => (
                      <button
                        key={a.id}
                        type="button"
                        className="aws-popover-item"
                        onClick={() => handleAssumeAccount(a.id, a.role)}
                      >
                        <span>
                          {a.name}{" "}
                          <span className="aws-mono" style={{ color: "#9ba7b6" }}>
                            ({formatAccountId(a.id)})
                          </span>
                        </span>
                        <span style={{ fontSize: 11, color: "#539fe5" }}>Assume</span>
                      </button>
                    ))}
                  </>
                )}
                {preferences.role_history.length > 0 && (
                  <>
                    <div className="aws-popover-sep" />
                    <div style={{ fontSize: 11, fontWeight: 700, color: "#9ba7b6", marginBottom: 4 }}>
                      Role history
                    </div>
                    {preferences.role_history.slice(0, 5).map((entry) => {
                      const entryAcct = entry.account_id || extractAccountIdFromArn(entry.role_arn);
                      const swatchHex = entry.color && entry.color !== "none" ? ACCOUNT_COLOR_HEX[entry.color] : "#8d99a6";
                      return (
                        <button
                          key={entry.role_arn}
                          type="button"
                          className="aws-popover-item"
                          onClick={() => handleAssumeRoleArn(entry.role_arn)}
                        >
                          <span style={{ display: "inline-flex", alignItems: "center", gap: 6, minWidth: 0 }}>
                            <span className="aws-acct-swatch" style={{ backgroundColor: swatchHex }} />
                            <span style={{ overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>
                              {entry.display_name || extractRoleLabelFromArn(entry.role_arn)}
                              {entryAcct ? ` (${formatAccountId(entryAcct)})` : ""}
                            </span>
                          </span>
                          <span style={{ fontSize: 11, color: "#539fe5" }}>Switch</span>
                        </button>
                      );
                    })}
                  </>
                )}
                <div className="aws-popover-sep" />
                <button
                  type="button"
                  className="aws-popover-item"
                  onClick={() => {
                    navigate("portal", "accounts");
                    setOpenPopover(null);
                  }}
                >
                  <span>AWS access portal</span>
                </button>
                <button
                  type="button"
                  className="aws-popover-item"
                  onClick={() => {
                    onOpenSwitchRole();
                    setOpenPopover(null);
                  }}
                >
                  <span>Switch role...</span>
                </button>
                <button
                  type="button"
                  className="aws-popover-item"
                  onClick={() => {
                    navigate("settings", "account");
                    setOpenPopover(null);
                  }}
                >
                  <span>Account settings</span>
                </button>
                {isSwitched && (
                  <button
                    type="button"
                    className="aws-popover-item"
                    onClick={handleSwitchBack}
                  >
                    <span style={{ color: "#ff9900" }}>
                      Back to Management ({formatAccountId(mgmtID)})
                    </span>
                  </button>
                )}
              </div>
            )}
          </div>
        </div>
      </div>

      {/* Favorites Bar (supports icon-and-text / icon-only and small / large) */}
      <nav
        className={`aws-favorites-bar display-${favDisplay} size-${favSize}`}
        aria-label="Favorite services"
      >
        {favServices.length === 0 ? (
          <span className="aws-fav-empty">
            Star services inside the Services menu to pin shortcuts here.
          </span>
        ) : (
          favServices.map((s) => (
            <button
              key={s.id}
              type="button"
              draggable
              className={`aws-fav-chip ${route.service === s.id ? "active" : ""} ${dragFavId === s.id ? "dragging" : ""}`}
              title={`${s.name} (drag to reorder)`}
              aria-label={s.name}
              onDragStart={(e) => {
                setDragFavId(s.id);
                e.dataTransfer?.setData("text/plain", s.id);
              }}
              onDragOver={(e) => {
                e.preventDefault();
              }}
              onDrop={(e) => {
                e.preventDefault();
                const fromId = dragFavId || e.dataTransfer?.getData("text/plain") || "";
                handleReorderFavorite(fromId, s.id);
                setDragFavId(null);
              }}
              onDragEnd={() => setDragFavId(null)}
              onClick={() => {
                setOpenPopover(null);
                setMegaOpen(false);
                navigate(s.id, s.defaultView);
              }}
            >
              <ServiceTile id={s.id} size={favIconSize} />
              {favDisplay !== "icon-only" && <span>{s.shortName}</span>}
            </button>
          ))
        )}
      </nav>

      {/* Services 2-Column Mega-Menu Overlay */}
      {megaOpen && (
        <>
          <div className="aws-megamenu-backdrop" onClick={() => setMegaOpen(false)} />
          <div className="aws-megamenu-panel" role="dialog" aria-label="All services">
            <div className="aws-megamenu-cats">
              {categoriesPresent.map((cat) => (
                <button
                  key={cat}
                  type="button"
                  className={`aws-megamenu-cat ${activeCat === cat ? "active" : ""}`}
                  onClick={() => setActiveCat(cat)}
                >
                  {cat === "All" ? "All services" : cat}
                </button>
              ))}
            </div>
            <div className="aws-megamenu-services">
              {recentServices.length > 0 && !megaFilter.trim() && activeCat === "All" && (
                <section className="aws-megamenu-recent" aria-label="Recently visited services">
                  <div className="aws-megamenu-section-title">Recently visited</div>
                  <div className="aws-megamenu-recent-row">
                    {recentServices.slice(0, 6).map((s) => (
                      <button
                        key={`recent-${s.id}`}
                        type="button"
                        className="aws-megamenu-recent-chip"
                        onClick={() => {
                          navigate(s.id, s.defaultView);
                          setMegaOpen(false);
                        }}
                      >
                        <ServiceTile id={s.id} size="sm" />
                        <span>{s.shortName}</span>
                      </button>
                    ))}
                  </div>
                </section>
              )}

              <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 12 }}>
                <div style={{ fontWeight: 700, fontSize: 15 }}>
                  {activeCat === "All" ? "All services" : activeCat} ({megaServices.length})
                </div>
                <input
                  type="text"
                  placeholder="Filter services..."
                  value={megaFilter}
                  onChange={(e) => setMegaFilter(e.target.value)}
                  style={{
                    background: "#161d26",
                    border: "1px solid #5f6b7a",
                    borderRadius: 6,
                    color: "#fff",
                    padding: "5px 10px",
                    fontSize: 12,
                    width: 220,
                  }}
                />
              </div>
              <div className="aws-megamenu-grid">
                {megaServices.map((s) => {
                  const starred = favorites.includes(s.id);
                  return (
                    <div key={s.id} className="aws-megamenu-item">
                      <button
                        type="button"
                        className="aws-megamenu-link"
                        onClick={() => {
                          navigate(s.id, s.defaultView);
                          setMegaOpen(false);
                        }}
                      >
                        <ServiceTile id={s.id} />
                        <div>
                          <div style={{ fontWeight: 600, fontSize: 13, color: "#e9ebed" }}>{s.name}</div>
                          <div style={{ fontSize: 11, color: "#9ba7b6" }}>{s.description}</div>
                        </div>
                      </button>
                      <button
                        type="button"
                        className={`aws-star-btn ${starred ? "starred" : ""}`}
                        aria-label={starred ? `Remove ${s.name} from favorites` : `Add ${s.name} to favorites`}
                        title={starred ? "Remove from favorites" : "Add to favorites"}
                        onClick={() => toggleFavorite(s.id)}
                      >
                        <StarSvg filled={starred} />
                      </button>
                    </div>
                  );
                })}
              </div>
            </div>
          </div>
        </>
      )}
    </header>
  );
}
