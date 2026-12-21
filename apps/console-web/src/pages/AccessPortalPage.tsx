import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Cards from "@cloudscape-design/components/cards";
import Container from "@cloudscape-design/components/container";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
import ExpandableSection from "@cloudscape-design/components/expandable-section";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import Select, { type SelectProps } from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Spinner from "@cloudscape-design/components/spinner";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Tabs from "@cloudscape-design/components/tabs";
import {
  fetchAccessPortal,
  fetchAccessPortalCredentials,
  switchBack,
  switchRole,
  type AccessPortalAccount,
  type AccessPortalCredentials,
  type AccessPortalProfile,
  type SessionInfo,
} from "../api";
import { AwsCopyableValue, AwsInfoLink } from "../components/aws";
import { useConsole } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface AccessPortalPageProps {
  session: SessionInfo;
  onRoleChanged: () => void | Promise<unknown>;
}

const FAV_STORAGE_KEY = "arena.portal.favoriteAccounts";

type SortMode = "name-asc" | "name-desc" | "id-asc" | "ou-asc";

const SORT_OPTIONS: SelectProps.Option[] = [
  { value: "name-asc", label: "Account name (A–Z)" },
  { value: "name-desc", label: "Account name (Z–A)" },
  { value: "id-asc", label: "Account ID" },
  { value: "ou-asc", label: "OU path" },
];

const PORTAL_APPLICATIONS = [
  {
    id: "console",
    serviceIcon: "home",
    title: "AWS Management Console",
    description: "Launch the unified AWS Arena Management Console dashboard.",
    service: "home",
    view: "home",
    category: "Core",
  },
  {
    id: "organizations",
    serviceIcon: "organizations",
    title: "AWS Organizations",
    description: "Manage organizational units, member accounts, and SCPs.",
    service: "organizations",
    view: "hierarchy",
    category: "Governance",
  },
  {
    id: "controltower",
    serviceIcon: "controltower",
    title: "AWS Control Tower",
    description: "Landing zone status, guardrails, and compliance controls.",
    service: "controltower",
    view: "overview",
    category: "Governance",
  },
  {
    id: "sso",
    serviceIcon: "sso",
    title: "IAM Identity Center",
    description: "Workforce users, groups, permission sets, and assignments.",
    service: "sso",
    view: "overview",
    category: "Security",
  },
  {
    id: "cloudtrail",
    serviceIcon: "cloudtrail",
    title: "AWS CloudTrail",
    description: "Audit API calls, assumed role sessions, and denied events.",
    service: "cloudtrail",
    view: "events",
    category: "Security",
  },
  {
    id: "securityhub",
    serviceIcon: "securityhub",
    title: "AWS Security Hub",
    description: "Centralized security findings and standards posture.",
    service: "securityhub",
    view: "findings",
    category: "Security",
  },
];

const PORTAL_SHORTCUTS = [
  {
    id: "home",
    title: "Console Home",
    description: "Open the main AWS Arena dashboard and modular widgets.",
    service: "home",
    view: "home",
  },
  {
    id: "organizations",
    title: "AWS Organizations",
    description: "Inspect OUs, member accounts, and Service Control Policies (SCPs).",
    service: "organizations",
    view: "hierarchy",
  },
  {
    id: "controltower",
    title: "AWS Control Tower",
    description: "Review landing zone status, controls library, and compliance findings.",
    service: "controltower",
    view: "overview",
  },
  {
    id: "sso",
    title: "IAM Identity Center",
    description: "Manage SSO users, groups, permission sets, and account assignments.",
    service: "sso",
    view: "overview",
  },
  {
    id: "cloudtrail",
    title: "CloudTrail Event history",
    description: "Audit API calls, assumed roles, and AccessDenied events.",
    service: "cloudtrail",
    view: "events",
  },
  {
    id: "settings",
    title: "Unified Settings",
    description: "Configure Light/Dark mode, density, account colors, and visible regions.",
    service: "settings",
    view: "user",
  },
];

function ArenaCubeMark() {
  return (
    <svg width="24" height="24" viewBox="0 0 24 24" fill="none" aria-hidden="true">
      <path d="M12 2L21 7V17L12 22L3 17V7L12 2Z" fill="#ff9900" fillOpacity="0.18" stroke="#ff9900" strokeWidth="1.8" />
      <path d="M12 12L21 7M12 12L3 7M12 12V22" stroke="#ff9900" strokeWidth="1.5" strokeLinecap="round" />
    </svg>
  );
}

function AwsAccountGlyph() {
  return (
    <svg width="18" height="18" viewBox="0 0 24 24" fill="none" aria-hidden="true">
      <rect x="3" y="4" width="18" height="16" rx="3" stroke="currentColor" strokeWidth="1.8" />
      <path d="M3 9H21" stroke="currentColor" strokeWidth="1.6" />
      <circle cx="8" cy="14.5" r="2" stroke="currentColor" strokeWidth="1.5" />
      <path d="M12.5 13.5H18M12.5 16H16" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
    </svg>
  );
}

function ChevronRightGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <path d="M6 3.5L10.5 8L6 12.5" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

function sourceBadgeColor(source: string): "blue" | "green" | "grey" | "red" {
  if (source === "sso") return "blue";
  if (source === "management") return "green";
  if (source === "org") return "grey";
  return "grey";
}

function sourceLabel(source: string): string {
  if (source === "sso") return "SSO Permission Set";
  if (source === "management") return "Management Role";
  if (source === "org") return "Org Access Role";
  return "IAM Role";
}

function readFavoriteAccountIds(): string[] {
  try {
    const raw = window.localStorage.getItem(FAV_STORAGE_KEY);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    return Array.isArray(parsed) ? parsed.filter((v): v is string => typeof v === "string") : [];
  } catch {
    return [];
  }
}

function writeFavoriteAccountIds(ids: string[]) {
  try {
    window.localStorage.setItem(FAV_STORAGE_KEY, JSON.stringify(ids));
  } catch {
    // ignore storage quota errors
  }
}

function buildCmdPromptEnv(creds: AccessPortalCredentials): string {
  const lines = [
    `SET AWS_ACCESS_KEY_ID=${creds.access_key_id}`,
    `SET AWS_SECRET_ACCESS_KEY=${creds.secret_access_key}`,
  ];
  if (creds.session_token) {
    lines.push(`SET AWS_SESSION_TOKEN=${creds.session_token}`);
  }
  return lines.join("\n");
}

function buildPowerShellEnv(creds: AccessPortalCredentials): string {
  const lines = [
    `$Env:AWS_ACCESS_KEY_ID="${creds.access_key_id}"`,
    `$Env:AWS_SECRET_ACCESS_KEY="${creds.secret_access_key}"`,
  ];
  if (creds.session_token) {
    lines.push(`$Env:AWS_SESSION_TOKEN="${creds.session_token}"`);
  }
  return lines.join("\n");
}

export function AccessPortalPage({ session, onRoleChanged }: AccessPortalPageProps) {
  const { navigate, notifyError, notifySuccess, themeMode, toggleThemeMode } = useConsole();
  const [activeTabId, setActiveTabId] = useState<"accounts" | "applications" | "shortcuts">("accounts");
  const [accountScope, setAccountScope] = useState<"all" | "favorites">("all");
  const [filter, setFilter] = useState("");
  const [sortMode, setSortMode] = useState<SortMode>("name-asc");
  const [selectedOu, setSelectedOu] = useState<string>("All");
  const [collapsedIds, setCollapsedIds] = useState<Record<string, boolean>>({});
  const [favoriteIds, setFavoriteIds] = useState<string[]>(() => readFavoriteAccountIds());
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [credsTabId, setCredsTabId] = useState<"unix" | "cmd" | "powershell">("unix");
  const [credsModal, setCredsModal] = useState<{
    account: AccessPortalAccount;
    profile: AccessPortalProfile;
    creds: AccessPortalCredentials;
  } | null>(null);

  const portalQ = useQuery({
    queryKey: ["console", "access-portal"],
    queryFn: fetchAccessPortal,
    retry: false,
  });

  const mgmtId = session.management_account_id || session.account_id;
  const allAccounts = portalQ.data?.accounts ?? [];

  const favoriteSet = useMemo(() => new Set(favoriteIds), [favoriteIds]);
  const favoriteCount = useMemo(
    () => allAccounts.filter((a) => favoriteSet.has(a.id)).length,
    [allAccounts, favoriteSet],
  );

  const toggleFavoriteAccount = (accountId: string) => {
    setFavoriteIds((prev) => {
      const next = prev.includes(accountId)
        ? prev.filter((id) => id !== accountId)
        : [...prev, accountId];
      writeFavoriteAccountIds(next);
      return next;
    });
  };

  const ouOptions = useMemo(() => {
    const set = new Set<string>();
    for (const a of allAccounts) {
      set.add(a.ou_path || "Root");
    }
    return ["All", ...Array.from(set).sort((a, b) => a.localeCompare(b))];
  }, [allAccounts]);

  const accounts = useMemo(() => {
    const q = filter.trim().toLowerCase();
    const filtered = allAccounts.filter((a) => {
      if (accountScope === "favorites" && !favoriteSet.has(a.id)) return false;
      const ou = a.ou_path || "Root";
      if (selectedOu !== "All" && ou !== selectedOu) return false;
      if (!q) return true;
      return (
        a.name.toLowerCase().includes(q) ||
        a.id.toLowerCase().includes(q) ||
        a.email.toLowerCase().includes(q) ||
        ou.toLowerCase().includes(q) ||
        a.profiles.some(
          (p) =>
            p.display_name.toLowerCase().includes(q) ||
            p.role_name.toLowerCase().includes(q),
        )
      );
    });
    return [...filtered].sort((a, b) => {
      if (sortMode === "name-desc") return b.name.localeCompare(a.name);
      if (sortMode === "id-asc") return a.id.localeCompare(b.id);
      if (sortMode === "ou-asc") {
        const cmp = (a.ou_path || "Root").localeCompare(b.ou_path || "Root");
        return cmp !== 0 ? cmp : a.name.localeCompare(b.name);
      }
      return a.name.localeCompare(b.name);
    });
  }, [allAccounts, accountScope, favoriteSet, filter, selectedOu, sortMode]);

  const setAllExpanded = (expanded: boolean) => {
    const next: Record<string, boolean> = {};
    for (const a of allAccounts) {
      next[a.id] = !expanded;
    }
    setCollapsedIds(next);
  };

  const toggleExpanded = (accountId: string) => {
    setCollapsedIds((prev) => ({
      ...prev,
      [accountId]: !prev[accountId],
    }));
  };

  const handleOpenConsole = async (acct: AccessPortalAccount, prof: AccessPortalProfile) => {
    const key = `console:${acct.id}:${prof.role_arn}`;
    setBusyKey(key);
    setErrorMsg(null);
    try {
      const isMgmtAdmin =
        acct.id === mgmtId &&
        prof.role_name === "ArenaAdmin" &&
        !prof.role_arn.includes("AWSReservedSSO_");
      if (isMgmtAdmin) {
        await switchBack();
      } else {
        await switchRole(prof.role_arn, "access-portal", "", true);
      }
      await onRoleChanged();
      notifySuccess(`Signed in to ${acct.name} (${acct.id}) as ${prof.display_name}`);
      navigate("home", "home");
    } catch (e) {
      const msg = e instanceof Error ? e.message : String(e);
      setErrorMsg(msg);
      notifyError("Failed to open Management Console", msg);
    } finally {
      setBusyKey(null);
    }
  };

  const handleOpenCreds = async (acct: AccessPortalAccount, prof: AccessPortalProfile) => {
    const key = `creds:${acct.id}:${prof.role_arn}`;
    setBusyKey(key);
    setErrorMsg(null);
    try {
      const creds = await fetchAccessPortalCredentials({
        account_id: acct.id,
        role_arn: prof.role_arn,
        role_name: prof.role_name,
      });
      setCredsTabId("unix");
      setCredsModal({ account: acct, profile: prof, creds });
    } catch (e) {
      const msg = e instanceof Error ? e.message : String(e);
      setErrorMsg(msg);
      notifyError("Failed to get access keys", msg);
    } finally {
      setBusyKey(null);
    }
  };

  const org = portalQ.data?.organization;
  const lz = portalQ.data?.landing_zone;
  const portalUser = portalQ.data?.portal_user || "arena-admin";
  const identityStoreId = portalQ.data?.identity_store_id || "d-arena";
  const startUrl = `https://${identityStoreId}.awsapps.com/start`;
  const selectedSortOption = SORT_OPTIONS.find((opt) => opt.value === sortMode) ?? SORT_OPTIONS[0];

  const renderCredsSnippet = (label: string, code: string) => (
    <Box>
      <SpaceBetween size="xs">
        <SpaceBetween direction="horizontal" size="xs">
          <strong>{label}</strong>
          <CopyToClipboard
            textToCopy={code}
            copyButtonText="Copy"
            copySuccessText="Copied"
            copyErrorText="Failed"
            variant="button"
          />
        </SpaceBetween>
        <pre className="aws-portal-code-block">{code}</pre>
      </SpaceBetween>
    </Box>
  );

  return (
    <div className="aws-portal-shell">
      <header className="aws-portal-topbar">
        <div className="aws-portal-topbar-left">
          <div className="aws-portal-brand">
            <ArenaCubeMark />
            <span>AWS access portal</span>
          </div>
          <span className="aws-portal-url-pill" title="IAM Identity Center start URL">
            <span className="aws-mono">{startUrl}</span>
            <CopyToClipboard
              variant="icon"
              textToCopy={startUrl}
              copyButtonAriaLabel="Copy portal start URL"
              copySuccessText="Copied"
              copyErrorText="Failed"
            />
          </span>
          {org && <Badge color="grey">Org {org.id}</Badge>}
          {lz && (
            <Badge color={lz.status === "ACTIVE" ? "green" : "blue"}>
              Control Tower: {lz.status}
            </Badge>
          )}
        </div>
        <div className="aws-portal-topbar-right">
          <button
            type="button"
            className="aws-bar-btn"
            onClick={() => navigate("organizations", "hierarchy")}
          >
            Organizations
          </button>
          <button
            type="button"
            className="aws-bar-btn"
            onClick={() => navigate("controltower", "overview")}
          >
            Control Tower
          </button>
          <button
            type="button"
            className="aws-bar-btn"
            onClick={() => navigate("sso", "overview")}
          >
            IAM Identity Center
          </button>
          <span className="aws-bar-divider" aria-hidden="true" />
          <button
            type="button"
            className="aws-bar-btn"
            onClick={() => toggleThemeMode(themeMode === "dark" ? "light" : "dark")}
            aria-label={`Switch to ${themeMode === "dark" ? "light" : "dark"} mode`}
            title={`Theme: ${themeMode}`}
          >
            {themeMode === "dark" ? "Light mode" : "Dark mode"}
          </button>
          <button
            type="button"
            className="aws-bar-btn"
            onClick={() => navigate("settings", "user")}
            title="Open Unified Settings"
          >
            Settings
          </button>
          <Badge color="blue">{portalUser}</Badge>
        </div>
      </header>

      <main className="aws-portal-container">
        <SpaceBetween size="l">
          <Header
            variant="h1"
            counter={`(${accounts.length})`}
            info={<AwsInfoLink service="sso" view="accounts" ariaLabel="AWS access portal info" />}
            description="Choose an AWS account and IAM/SSO role profile to open the Management Console or retrieve CLI credentials."
            actions={
              <Button iconName="refresh" onClick={() => void portalQ.refetch()}>
                Refresh
              </Button>
            }
          >
            Accounts
          </Header>

          {errorMsg && (
            <Alert type="error" dismissible onDismiss={() => setErrorMsg(null)}>
              {errorMsg}
            </Alert>
          )}

          <Tabs
            activeTabId={activeTabId}
            onChange={({ detail }) => {
              if (detail.activeTabId === "applications") setActiveTabId("applications");
              else if (detail.activeTabId === "shortcuts") setActiveTabId("shortcuts");
              else setActiveTabId("accounts");
            }}
            tabs={[
              {
                id: "accounts",
                label: "Accounts",
                content: (
                  <SpaceBetween size="m">
                    <div className="aws-portal-toolbar">
                      <div className="aws-portal-subtabs" role="group" aria-label="Account view">
                        <button
                          type="button"
                          aria-pressed={accountScope === "all"}
                          className={`aws-portal-subtab ${accountScope === "all" ? "active" : ""}`}
                          onClick={() => setAccountScope("all")}
                        >
                          All accounts ({allAccounts.length})
                        </button>
                        <button
                          type="button"
                          aria-pressed={accountScope === "favorites"}
                          className={`aws-portal-subtab ${accountScope === "favorites" ? "active" : ""}`}
                          onClick={() => setAccountScope("favorites")}
                        >
                          Favorites ({favoriteCount})
                        </button>
                      </div>

                      <SpaceBetween direction="horizontal" size="xs">
                        <div style={{ minWidth: 200 }}>
                          <Select
                            ariaLabel="Sort accounts"
                            selectedOption={selectedSortOption}
                            options={SORT_OPTIONS}
                            onChange={({ detail }) =>
                              setSortMode((detail.selectedOption.value as SortMode) || "name-asc")
                            }
                          />
                        </div>
                        <Button onClick={() => setAllExpanded(true)}>Expand all</Button>
                        <Button onClick={() => setAllExpanded(false)}>Collapse all</Button>
                      </SpaceBetween>
                    </div>

                    <Input
                      type="search"
                      value={filter}
                      onChange={({ detail }) => setFilter(detail.value)}
                      placeholder="Search by account name, ID, email, OU, or role..."
                    />

                    {ouOptions.length > 1 && (
                      <div
                        className="aws-category-pills"
                        role="group"
                        aria-label="Filter by OU"
                        style={{ marginBottom: 0 }}
                      >
                        {ouOptions.map((ou) => (
                          <button
                            key={ou}
                            type="button"
                            aria-pressed={selectedOu === ou}
                            className={`aws-category-pill ${selectedOu === ou ? "active" : ""}`}
                            onClick={() => setSelectedOu(ou)}
                          >
                            {ou === "All" ? "All OUs" : `OU: ${ou}`}
                          </button>
                        ))}
                      </div>
                    )}

                    {portalQ.isLoading ? (
                      <Box padding="xl" textAlign="center">
                        <Spinner size="large" />
                      </Box>
                    ) : portalQ.isError ? (
                      <Alert type="error" header="Unable to load AWS access portal">
                        {portalQ.error instanceof Error ? portalQ.error.message : String(portalQ.error)}
                      </Alert>
                    ) : accounts.length === 0 ? (
                      <Container>
                        <Box padding="l" textAlign="center" color="text-body-secondary">
                          {accountScope === "favorites"
                            ? "No favorite accounts yet. Star an account to pin it here."
                            : "No matching accounts found."}
                        </Box>
                      </Container>
                    ) : (
                      <div className="aws-portal-list" role="list" aria-label="AWS Organization accounts">
                        {accounts.map((acct) => {
                          const isExpanded = !collapsedIds[acct.id];
                          const isFav = favoriteSet.has(acct.id);
                          const roleCount = acct.profiles.length;
                          return (
                            <div key={acct.id} className="aws-portal-acct-item" role="listitem">
                              <div className="aws-portal-acct-header">
                                <div className="aws-portal-acct-left">
                                  <button
                                    type="button"
                                    className={`aws-portal-acct-toggle ${isExpanded ? "expanded" : ""}`}
                                    aria-expanded={isExpanded}
                                    aria-label={`Toggle ${acct.name}`}
                                    onClick={() => toggleExpanded(acct.id)}
                                  >
                                    <ChevronRightGlyph />
                                  </button>
                                  <button
                                    type="button"
                                    className={`aws-star-btn ${isFav ? "starred" : ""}`}
                                    aria-pressed={isFav}
                                    aria-label={
                                      isFav
                                        ? `Remove ${acct.name} from favorites`
                                        : `Add ${acct.name} to favorites`
                                    }
                                    title={isFav ? "Remove from favorites" : "Add to favorites"}
                                    onClick={() => toggleFavoriteAccount(acct.id)}
                                  >
                                    {isFav ? "★" : "☆"}
                                  </button>
                                  <div className="aws-portal-acct-icon" aria-hidden="true">
                                    <AwsAccountGlyph />
                                  </div>
                                  <div className="aws-portal-acct-info">
                                    <button
                                      type="button"
                                      className="aws-portal-acct-title"
                                      onClick={() => toggleExpanded(acct.id)}
                                    >
                                      {`${acct.name} (${acct.id})`}
                                    </button>
                                    <div className="aws-portal-acct-meta">
                                      <span>{acct.email}</span>
                                      <span aria-hidden="true">·</span>
                                      <AwsCopyableValue value={acct.id} copyLabel={`Account ID ${acct.id}`}>
                                        <span className="aws-mono">{acct.id}</span>
                                      </AwsCopyableValue>
                                      <span aria-hidden="true">·</span>
                                      <span>
                                        {roleCount} {roleCount === 1 ? "role" : "roles"}
                                      </span>
                                    </div>
                                  </div>
                                </div>

                                <div className="aws-portal-acct-right">
                                  <Badge color="grey">{acct.ou_path || "Root"}</Badge>
                                  {acct.control_tower_governed && (
                                    <Badge color="green">
                                      Governed · {acct.enabled_controls_count} controls
                                    </Badge>
                                  )}
                                  <StatusIndicator type={acct.status === "ACTIVE" ? "success" : "stopped"}>
                                    {acct.status}
                                  </StatusIndicator>
                                </div>
                              </div>

                              {isExpanded && (
                                <div className="aws-portal-roles-wrap">
                                  <div className="aws-portal-roles-tree">
                                    {acct.scps && acct.scps.length > 0 && (
                                      <div className="aws-portal-scp-strip">
                                        <Box variant="small" color="text-body-secondary">
                                          Active SCPs:
                                        </Box>
                                        {acct.scps.map((scp) => (
                                          <Badge key={scp} color="red">
                                            {scp}
                                          </Badge>
                                        ))}
                                      </div>
                                    )}

                                    {acct.profiles.length === 0 ? (
                                      <Box padding={{ vertical: "xs" }} color="text-body-secondary">
                                        No assumable profiles available for this account.
                                      </Box>
                                    ) : (
                                      acct.profiles.map((prof) => {
                                        const consoleBusy = busyKey === `console:${acct.id}:${prof.role_arn}`;
                                        const credsBusy = busyKey === `creds:${acct.id}:${prof.role_arn}`;
                                        const roleTitle = prof.display_name || prof.role_name;
                                        return (
                                          <div key={prof.role_arn} className="aws-portal-role-row">
                                            <div className="aws-portal-role-meta">
                                              <div className="aws-portal-role-title">
                                                <strong>{roleTitle}</strong>
                                                <Badge color={sourceBadgeColor(prof.source)}>
                                                  {sourceLabel(prof.source)}
                                                </Badge>
                                              </div>
                                              {prof.role_name !== roleTitle && (
                                                <Box variant="small" color="text-body-secondary">
                                                  <span className="aws-mono">{prof.role_name}</span>
                                                </Box>
                                              )}
                                            </div>
                                            <div className="aws-portal-role-actions">
                                              <Button
                                                variant="link"
                                                iconName="key"
                                                loading={credsBusy}
                                                disabled={busyKey !== null}
                                                onClick={() => void handleOpenCreds(acct, prof)}
                                              >
                                                Access keys
                                              </Button>
                                              <span className="aws-portal-action-divider" aria-hidden="true" />
                                              <Button
                                                variant="primary"
                                                iconName="external"
                                                iconAlign="right"
                                                loading={consoleBusy}
                                                disabled={busyKey !== null}
                                                onClick={() => void handleOpenConsole(acct, prof)}
                                              >
                                                Management console
                                              </Button>
                                            </div>
                                          </div>
                                        );
                                      })
                                    )}
                                  </div>
                                </div>
                              )}
                            </div>
                          );
                        })}
                      </div>
                    )}
                  </SpaceBetween>
                ),
              },
              {
                id: "applications",
                label: "Applications",
                content: (
                  <Cards
                    items={PORTAL_APPLICATIONS}
                    trackBy="id"
                    cardsPerRow={[{ cards: 1 }, { minWidth: 500, cards: 2 }, { minWidth: 900, cards: 3 }]}
                    cardDefinition={{
                      header: (item) => (
                        <div style={{ display: "flex", alignItems: "center", gap: 10 }}>
                          <ServiceIcon id={item.serviceIcon} size="md" />
                          <Link
                            fontSize="heading-m"
                            onFollow={(e) => {
                              e.preventDefault();
                              navigate(item.service, item.view);
                            }}
                          >
                            {item.title}
                          </Link>
                        </div>
                      ),
                      sections: [
                        {
                          id: "desc",
                          content: (item) => item.description,
                        },
                        {
                          id: "category",
                          content: (item) => <Badge color="grey">{item.category}</Badge>,
                        },
                      ],
                    }}
                  />
                ),
              },
              {
                id: "shortcuts",
                label: "Shortcuts",
                content: (
                  <Cards
                    items={PORTAL_SHORTCUTS}
                    trackBy="id"
                    cardsPerRow={[{ cards: 1 }, { minWidth: 500, cards: 2 }, { minWidth: 900, cards: 3 }]}
                    cardDefinition={{
                      header: (item) => (
                        <Link
                          fontSize="heading-m"
                          onFollow={(e) => {
                            e.preventDefault();
                            navigate(item.service, item.view);
                          }}
                        >
                          {item.title}
                        </Link>
                      ),
                      sections: [
                        {
                          id: "desc",
                          content: (item) => item.description,
                        },
                      ],
                    }}
                  />
                ),
              },
            ]}
          />
        </SpaceBetween>
      </main>

      <footer className="aws-console-footer">
        <div className="aws-console-footer-left">
          <span>&copy; AWS Arena (Local Simulator)</span>
          <span className="aws-console-footer-sep">&middot;</span>
          <span className="aws-mono">{startUrl}</span>
        </div>
        <div className="aws-console-footer-right">
          <button
            type="button"
            className="aws-console-footer-link"
            onClick={() => navigate("settings", "user")}
          >
            Console settings
          </button>
        </div>
      </footer>

      {credsModal && (
        <Modal
          visible
          size="large"
          closeAriaLabel="Close modal"
          onDismiss={() => setCredsModal(null)}
          header={`Get credentials for ${credsModal.account.name} (${credsModal.account.id})`}
          footer={
            <Box float="right">
              <Button variant="primary" onClick={() => setCredsModal(null)}>
                Close
              </Button>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <KeyValuePairs
              columns={2}
              items={[
                { label: "Role / Permission set", value: credsModal.profile.display_name || credsModal.profile.role_name },
                {
                  label: "Principal ARN",
                  value: <AwsCopyableValue value={credsModal.creds.principal_arn} copyLabel="Principal ARN" />,
                },
                ...(credsModal.creds.expires_at
                  ? [{ label: "Expires at", value: credsModal.creds.expires_at }]
                  : []),
              ]}
            />

            <Tabs
              activeTabId={credsTabId}
              onChange={({ detail }) => {
                if (detail.activeTabId === "cmd") setCredsTabId("cmd");
                else if (detail.activeTabId === "powershell") setCredsTabId("powershell");
                else setCredsTabId("unix");
              }}
              tabs={[
                {
                  id: "unix",
                  label: "macOS and Linux",
                  content: (
                    <SpaceBetween size="m">
                      {renderCredsSnippet("Option 1: Set AWS environment variables", credsModal.creds.cli_env)}
                      {renderCredsSnippet("Option 2: Add a profile to your AWS credentials file", credsModal.creds.credentials_ini)}
                    </SpaceBetween>
                  ),
                },
                {
                  id: "cmd",
                  label: "Windows command prompt",
                  content: (
                    <SpaceBetween size="m">
                      {renderCredsSnippet("Option 1: Set AWS environment variables", buildCmdPromptEnv(credsModal.creds))}
                      {renderCredsSnippet("Option 2: Add a profile to your AWS credentials file", credsModal.creds.credentials_ini)}
                    </SpaceBetween>
                  ),
                },
                {
                  id: "powershell",
                  label: "PowerShell",
                  content: (
                    <SpaceBetween size="m">
                      {renderCredsSnippet("Option 1: Set AWS environment variables", buildPowerShellEnv(credsModal.creds))}
                      {renderCredsSnippet("Option 2: Add a profile to your AWS credentials file", credsModal.creds.credentials_ini)}
                    </SpaceBetween>
                  ),
                },
              ]}
            />

            <ExpandableSection headerText="Option 3: Individual credential values">
              <KeyValuePairs
                columns={1}
                items={[
                  {
                    label: "Access key ID",
                    value: <AwsCopyableValue value={credsModal.creds.access_key_id} copyLabel="Access key ID" />,
                  },
                  {
                    label: "Secret access key",
                    value: <AwsCopyableValue value={credsModal.creds.secret_access_key} copyLabel="Secret access key" />,
                  },
                  ...(credsModal.creds.session_token
                    ? [
                        {
                          label: "Session token",
                          value: <AwsCopyableValue value={credsModal.creds.session_token} copyLabel="Session token" />,
                        },
                      ]
                    : []),
                ]}
              />
            </ExpandableSection>
          </SpaceBetween>
        </Modal>
      )}
    </div>
  );
}
