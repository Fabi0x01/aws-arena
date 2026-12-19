import { useEffect, useMemo, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import type { CapabilityManifest } from "../capabilities";
import { searchResources, switchBack, switchRole, type CTOverview, type OpsOverview, type SearchResultItem, type SessionInfo } from "../api";
import { formatAccountId } from "../awsClient";
import { useConsole } from "../context/ConsoleContext";
import {
  BellSvg,
  ChevronDownSvg,
  GlobeSvg,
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
  REGION_LABELS,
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
    themeMode,
    toggleThemeMode,
    densityMode,
    toggleDensityMode,
    notifySuccess,
    notifyError,
  } = useConsole();
  const qc = useQueryClient();

  const [megaOpen, setMegaOpen] = useState(false);
  const [activeCat, setActiveCat] = useState<string>("All");
  const [megaFilter, setMegaFilter] = useState("");
  const [searchTerm, setSearchTerm] = useState("");
  const [searchOpen, setSearchOpen] = useState(false);
  const [liveResults, setLiveResults] = useState<SearchResultItem[]>([]);
  const [openPopover, setOpenPopover] = useState<"notif" | "settings" | "region" | "account" | null>(null);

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
  const currentService = route.service !== "home" ? findService(route.service) : undefined;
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
        resources.push({ label: inst.id, sub: `EC2 Instance (${inst.state})`, go: () => navigate("ec2", "instances") });
      }
    }
    const vpcCache = qc.getQueryData<{ vpcs?: Array<{ id: string; cidr_block: string }>; security_groups?: Array<{ id: string; name: string }> }>(["vpc", activeRegion]);
    for (const v of vpcCache?.vpcs ?? []) {
      if (v.id.toLowerCase().includes(q) || v.cidr_block.includes(q)) {
        resources.push({ label: v.id, sub: `VPC (${v.cidr_block})`, go: () => navigate("vpc", "vpcs") });
      }
    }
    for (const sg of vpcCache?.security_groups ?? []) {
      if (sg.id.toLowerCase().includes(q) || sg.name.toLowerCase().includes(q)) {
        resources.push({ label: `${sg.name} (${sg.id})`, sub: "Security Group", go: () => navigate("vpc", "security-groups") });
      }
    }
    const iamCache = qc.getQueryData<{ roles?: Array<{ name: string }>; users?: Array<{ name: string }> }>(["iam"]);
    for (const r of iamCache?.roles ?? []) {
      if (r.name.toLowerCase().includes(q)) {
        resources.push({ label: r.name, sub: "IAM Role", go: () => navigate("iam", "roles") });
      }
    }
    for (const u of iamCache?.users ?? []) {
      if (u.name.toLowerCase().includes(q)) {
        resources.push({ label: u.name, sub: "IAM User", go: () => navigate("iam", "users") });
      }
    }
    return { services, features, resources: resources.slice(0, 6) };
  }, [searchTerm, svcs, qc, navigate, activeRegion]);

  // Pull cached findings & denied CloudTrail events for the Notifications bell
  const ctCache = qc.getQueryData<CTOverview>(["controltower"]);
  const opsCache = qc.getQueryData<OpsOverview>(["ops", activeRegion]);
  const nonCompliant = (ctCache?.findings ?? []).filter((f) => f.status === "NON_COMPLIANT");
  const deniedEvents = (opsCache?.audit_events ?? []).filter((e) => !e.allowed).slice(0, 5);
  const notifCount = nonCompliant.length + deniedEvents.length;

  const mgmtID = session.management_account_id || session.account_id;
  const memberAccounts = (session.accounts || []).filter((a) => a.id !== mgmtID);
  const isSwitched = session.account_id !== mgmtID || session.principal_arn.includes(":assumed-role/");
  const roleShort = session.principal_arn.split("/").pop() || session.principal_arn;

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

  return (
    <header id="aws-arena-top-chrome" ref={headerRef}>
      <div className="aws-global-bar" role="banner">
        {/* Left: Home Logo + 9-dot Services */}
        <div className="aws-global-left">
          <button
            type="button"
            className="aws-home-btn"
            aria-label="Arena Cloud Console Home"
            onClick={() => {
              navigate("home");
              setMegaOpen(false);
            }}
          >
            <ArenaCubeIcon />
            <span>Arena Cloud</span>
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
              {searchResults.services.length > 0 && (
                <>
                  <div className="aws-search-group-label">Services</div>
                  {searchResults.services.map((s) => (
                    <button
                      key={s.id}
                      type="button"
                      role="option"
                      aria-selected="false"
                      className="aws-search-result"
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
                  ))}
                </>
              )}
              {searchResults.features.length > 0 && (
                <>
                  <div className="aws-search-group-label">Features</div>
                  {searchResults.features.map((f) => (
                    <button
                      key={`${f.serviceId}:${f.view}`}
                      type="button"
                      role="option"
                      aria-selected="false"
                      className="aws-search-result"
                      onClick={() => {
                        navigate(f.serviceId, f.view);
                        setSearchOpen(false);
                        setSearchTerm("");
                      }}
                    >
                      <ServiceTile id={f.serviceId} size="sm" />
                      <span style={{ fontSize: 13 }}>{f.title}</span>
                    </button>
                  ))}
                </>
              )}
              {liveResults.length > 0 && (
                <>
                  <div className="aws-search-group-label">Live resources ({activeRegion})</div>
                  {liveResults.map((lr) => (
                    <button
                      key={`${lr.service}:${lr.resource_type}:${lr.id}`}
                      type="button"
                      role="option"
                      aria-selected="false"
                      className="aws-search-result"
                      onClick={() => {
                        if (lr.service === "s3" || lr.service === "lambda") {
                          navigate(lr.service, lr.view, lr.name);
                        } else {
                          navigate(lr.service, lr.view);
                        }
                        setSearchOpen(false);
                        setSearchTerm("");
                      }}
                    >
                      <ResourceIcon type={lr.resource_type} size={18} />
                      <div style={{ flex: 1, minWidth: 0 }}>
                        <div className="aws-mono" style={{ fontWeight: 600, fontSize: 12 }}>{lr.name}</div>
                        <div style={{ fontSize: 11, opacity: 0.72 }}>
                          {lr.service.toUpperCase()}
                          {lr.id && lr.id !== lr.name ? ` · ${lr.id}` : ""}
                          {lr.detail ? ` · ${lr.detail}` : ""}
                        </div>
                      </div>
                    </button>
                  ))}
                </>
              )}
              {liveResults.length === 0 && searchResults.resources.length > 0 && (
                <>
                  <div className="aws-search-group-label">Session Resources</div>
                  {searchResults.resources.map((res, idx) => (
                    <button
                      key={idx}
                      type="button"
                      role="option"
                      aria-selected="false"
                      className="aws-search-result"
                      onClick={() => {
                        res.go();
                        setSearchOpen(false);
                        setSearchTerm("");
                      }}
                    >
                      <span className="aws-mono" style={{ fontWeight: 600, fontSize: 12 }}>{res.label}</span>
                      <span style={{ fontSize: 11, opacity: 0.7 }}>{res.sub}</span>
                    </button>
                  ))}
                </>
              )}
              {searchResults.services.length === 0 &&
                searchResults.features.length === 0 &&
                searchResults.resources.length === 0 &&
                liveResults.length === 0 && (
                  <div style={{ padding: "12px 14px", fontSize: 12, opacity: 0.75 }}>
                    No matches for &ldquo;{searchTerm}&rdquo;.
                  </div>
                )}
            </div>
          )}
        </div>

        {/* Right utilities: CloudShell, Notifications, Settings, Region, Account */}
        <div className="aws-global-right">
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
                  <div style={{ fontSize: 12, color: "#9ba7b6" }}>No active compliance findings or denied API calls loaded.</div>
                ) : (
                  <>
                    {nonCompliant.slice(0, 4).map((f, i) => (
                      <button
                        key={`ct-${i}`}
                        type="button"
                        className="aws-popover-item"
                        onClick={() => {
                          navigate("controltower", "findings");
                          setOpenPopover(null);
                        }}
                      >
                        <span style={{ color: "#ff7a7a" }}>● {f.control_name}</span>
                        <span style={{ fontSize: 11, color: "#9ba7b6" }}>{f.account_id}</span>
                      </button>
                    ))}
                    {deniedEvents.map((ev) => (
                      <button
                        key={`ev-${ev.id}`}
                        type="button"
                        className="aws-popover-item"
                        onClick={() => {
                          navigate("cloudtrail", "events");
                          setOpenPopover(null);
                        }}
                      >
                        <span>Denied: {ev.service}:{ev.action}</span>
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
                setOpenPopover((p) => (p === "region" ? null : "region"));
                setMegaOpen(false);
              }}
            >
              <GlobeSvg />
              <span>{isGlobalView ? "Global" : regionDisplayName(activeRegion).replace(/^United States \((.+)\)$/, "$1")}</span>
              <ChevronDownSvg />
            </button>
            {openPopover === "region" && (
              <div className="aws-popover-panel" role="menu" aria-label="Regions">
                <div style={{ fontWeight: 700, marginBottom: 4 }}>
                  {isGlobalView ? "Global service" : "Session regions"}
                </div>
                <div style={{ fontSize: 11, color: "#9ba7b6", marginBottom: 8 }}>
                  {isGlobalView
                    ? `${currentService?.name} does not require region selection.`
                    : "Locked to regions enabled for this session."}
                </div>
                {session.regions.map((r) => (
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
                {Object.keys(REGION_LABELS).some((r) => !session.regions.includes(r)) && (
                  <>
                    <div className="aws-popover-sep" />
                    <div style={{ fontSize: 11, fontWeight: 700, color: "#9ba7b6", marginBottom: 4 }}>
                      Other AWS regions
                    </div>
                    {Object.keys(REGION_LABELS)
                      .filter((r) => !session.regions.includes(r))
                      .map((r) => (
                        <button
                          key={r}
                          type="button"
                          className="aws-popover-item"
                          disabled
                          aria-disabled="true"
                          title="Start a session with this region enabled to use it"
                          style={{ opacity: 0.45, cursor: "not-allowed" }}
                        >
                          <span>
                            {regionDisplayName(r)}{" "}
                            <span className="aws-mono" style={{ color: "#9ba7b6" }}>{r}</span>
                          </span>
                          <span style={{ fontSize: 10, color: "#9ba7b6" }}>Disabled</span>
                        </button>
                      ))}
                  </>
                )}
              </div>
            )}
          </div>

          {/* Account / Role Dropdown */}
          <div className="aws-popover-anchor">
            <button
              type="button"
              className={`aws-bar-btn ${openPopover === "account" ? "active" : ""}`}
              aria-label="Account menu"
              onClick={() => {
                setOpenPopover((p) => (p === "account" ? null : "account"));
                setMegaOpen(false);
              }}
            >
              <span
                className="aws-acct-swatch"
                style={{ backgroundColor: isSwitched ? "#ff9900" : "#2ea043" }}
              />
              <span>
                {roleShort} @ {formatAccountId(session.account_id)}
              </span>
              <ChevronDownSvg />
            </button>
            {openPopover === "account" && (
              <div className="aws-popover-panel" role="menu" aria-label="Account details">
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
                <div style={{ fontSize: 11, color: "#9ba7b6", wordBreak: "break-all", marginBottom: 8 }}>
                  {session.principal_arn}
                </div>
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
                  <span>⎘</span>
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
                <div className="aws-popover-sep" />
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

      {/* 32px Favorites Bar */}
      <nav className="aws-favorites-bar" aria-label="Favorite services">
        {favServices.length === 0 ? (
          <span className="aws-fav-empty">
            Star services inside the Services menu to pin shortcuts here.
          </span>
        ) : (
          favServices.map((s) => (
            <button
              key={s.id}
              type="button"
              className={`aws-fav-chip ${route.service === s.id ? "active" : ""}`}
              onClick={() => {
                setOpenPopover(null);
                setMegaOpen(false);
                navigate(s.id, s.defaultView);
              }}
            >
              <ServiceTile id={s.id} size="sm" />
              <span>{s.shortName}</span>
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
