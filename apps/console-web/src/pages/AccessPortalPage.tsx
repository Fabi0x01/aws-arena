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
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Spinner from "@cloudscape-design/components/spinner";
import Tabs from "@cloudscape-design/components/tabs";
import {
  colorBackgroundContainerContent,
  colorBackgroundContainerHeader,
  colorBackgroundLayoutMain,
  colorBorderDividerDefault,
  colorTextBodyDefault,
} from "@cloudscape-design/design-tokens";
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
import { AwsCopyableValue } from "../components/aws";
import { useConsole } from "../context/ConsoleContext";

interface AccessPortalPageProps {
  session: SessionInfo;
  onRoleChanged: () => void | Promise<unknown>;
}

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

export function AccessPortalPage({ session, onRoleChanged }: AccessPortalPageProps) {
  const { navigate, notifyError, notifySuccess } = useConsole();
  const [activeTabId, setActiveTabId] = useState<"accounts" | "shortcuts">("accounts");
  const [filter, setFilter] = useState("");
  const [selectedOu, setSelectedOu] = useState<string>("All");
  const [collapsedIds, setCollapsedIds] = useState<Record<string, boolean>>({});
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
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

  const ouOptions = useMemo(() => {
    const set = new Set<string>();
    for (const a of allAccounts) {
      set.add(a.ou_path || "Root");
    }
    return ["All", ...Array.from(set).sort((a, b) => a.localeCompare(b))];
  }, [allAccounts]);

  const accounts = useMemo(() => {
    const q = filter.trim().toLowerCase();
    return allAccounts.filter((a) => {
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
  }, [allAccounts, filter, selectedOu]);

  const setAllExpanded = (expanded: boolean) => {
    const next: Record<string, boolean> = {};
    for (const a of allAccounts) {
      next[a.id] = !expanded;
    }
    setCollapsedIds(next);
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

  return (
    <div style={{ minHeight: "100vh", background: colorBackgroundLayoutMain }}>
      <header
        style={{
          background: "#0f141a",
          borderBottom: "1px solid #2a3441",
          color: "#ffffff",
          padding: "12px 24px",
          display: "flex",
          alignItems: "center",
          justifyContent: "space-between",
          flexWrap: "wrap",
          gap: 12,
        }}
      >
        <div style={{ display: "flex", alignItems: "center", gap: 16 }}>
          <strong style={{ fontSize: 18, letterSpacing: "0.01em" }}>AWS access portal</strong>
          {org && <Badge color="grey">Org {org.id}</Badge>}
          {lz && (
            <Badge color={lz.status === "ACTIVE" ? "green" : "blue"}>
              Control Tower: {lz.status}
            </Badge>
          )}
        </div>
        <SpaceBetween direction="horizontal" size="xs">
          <Button variant="link" onClick={() => navigate("organizations", "hierarchy")}>
            Organizations
          </Button>
          <Button variant="link" onClick={() => navigate("controltower", "overview")}>
            Control Tower
          </Button>
          <Button variant="link" onClick={() => navigate("sso", "overview")}>
            IAM Identity Center
          </Button>
          <Badge color="blue">{portalUser}</Badge>
        </SpaceBetween>
      </header>

      <main style={{ maxWidth: 1080, margin: "0 auto", padding: "24px 20px" }}>
        <SpaceBetween size="l">
          <Header
            variant="h1"
            description="Choose an AWS account and IAM/SSO role profile to open the Management Console or retrieve CLI credentials."
            actions={
              <Button iconName="refresh" onClick={() => void portalQ.refetch()}>
                Refresh
              </Button>
            }
          >
            Accounts ({accounts.length})
          </Header>

          {errorMsg && (
            <Alert type="error" dismissible onDismiss={() => setErrorMsg(null)}>
              {errorMsg}
            </Alert>
          )}

          <Tabs
            activeTabId={activeTabId}
            onChange={({ detail }) =>
              setActiveTabId(detail.activeTabId === "shortcuts" ? "shortcuts" : "accounts")
            }
            tabs={[
              {
                id: "accounts",
                label: "AWS Account",
                content: (
                  <SpaceBetween size="m">
                    <div
                      style={{
                        display: "flex",
                        alignItems: "center",
                        justifyContent: "space-between",
                        gap: 12,
                        flexWrap: "wrap",
                      }}
                    >
                      <div style={{ flex: "1 1 320px" }}>
                        <Input
                          type="search"
                          value={filter}
                          onChange={({ detail }) => setFilter(detail.value)}
                          placeholder="Filter accounts by name, ID, email, OU, or role..."
                        />
                      </div>
                      <SpaceBetween direction="horizontal" size="xs">
                        <Button onClick={() => setAllExpanded(true)}>Expand all</Button>
                        <Button onClick={() => setAllExpanded(false)}>Collapse all</Button>
                      </SpaceBetween>
                    </div>

                    {ouOptions.length > 1 && (
                      <div className="aws-category-pills" role="group" aria-label="Filter by OU" style={{ marginBottom: 0 }}>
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
                        <Box textAlign="center" color="text-body-secondary">
                          No matching accounts found.
                        </Box>
                      </Container>
                    ) : (
                      <SpaceBetween size="m">
                        {accounts.map((acct) => {
                          const isExpanded = !collapsedIds[acct.id];
                          return (
                            <ExpandableSection
                              key={acct.id}
                              expanded={isExpanded}
                              onChange={({ detail }) =>
                                setCollapsedIds((prev) => ({
                                  ...prev,
                                  [acct.id]: !detail.expanded,
                                }))
                              }
                              variant="container"
                              headerText={`${acct.name} (${acct.id})`}
                              headerDescription={acct.email}
                              headerActions={
                                <SpaceBetween direction="horizontal" size="xs">
                                  <AwsCopyableValue value={acct.id} copyLabel={`Account ID ${acct.id}`}>
                                    <span className="aws-mono">{acct.id}</span>
                                  </AwsCopyableValue>
                                  <Badge color="grey">{acct.ou_path || "Root"}</Badge>
                                  {acct.control_tower_governed && (
                                    <Badge color="green">
                                      Governed · {acct.enabled_controls_count} controls
                                    </Badge>
                                  )}
                                  <Badge color={acct.status === "ACTIVE" ? "blue" : "grey"}>
                                    {acct.status}
                                  </Badge>
                                </SpaceBetween>
                              }
                            >
                              <SpaceBetween size="m">
                                {acct.scps && acct.scps.length > 0 && (
                                  <Box>
                                    <SpaceBetween direction="horizontal" size="xs">
                                      <Box variant="small" color="text-body-secondary">
                                        Active SCPs:
                                      </Box>
                                      {acct.scps.map((scp) => (
                                        <Badge key={scp} color="red">
                                          {scp}
                                        </Badge>
                                      ))}
                                    </SpaceBetween>
                                  </Box>
                                )}
                                {acct.profiles.length === 0 ? (
                                  <Box color="text-body-secondary">
                                    No assumable profiles available for this account.
                                  </Box>
                                ) : (
                                  <SpaceBetween size="xs">
                                    {acct.profiles.map((prof) => {
                                      const consoleBusy = busyKey === `console:${acct.id}:${prof.role_arn}`;
                                      const credsBusy = busyKey === `creds:${acct.id}:${prof.role_arn}`;
                                      return (
                                        <div
                                          key={prof.role_arn}
                                          style={{
                                            display: "flex",
                                            alignItems: "center",
                                            justifyContent: "space-between",
                                            flexWrap: "wrap",
                                            gap: 8,
                                            padding: "10px 12px",
                                            border: `1px solid ${colorBorderDividerDefault}`,
                                            borderRadius: 6,
                                            background: colorBackgroundContainerContent,
                                          }}
                                        >
                                          <SpaceBetween direction="horizontal" size="xs">
                                            <strong>{prof.display_name || prof.role_name}</strong>
                                            <Badge color={sourceBadgeColor(prof.source)}>
                                              {sourceLabel(prof.source)}
                                            </Badge>
                                          </SpaceBetween>
                                          <SpaceBetween direction="horizontal" size="xs">
                                            <Button
                                              variant="link"
                                              loading={credsBusy}
                                              disabled={busyKey !== null}
                                              onClick={() => void handleOpenCreds(acct, prof)}
                                            >
                                              Access keys
                                            </Button>
                                            <Button
                                              variant="primary"
                                              loading={consoleBusy}
                                              disabled={busyKey !== null}
                                              onClick={() => void handleOpenConsole(acct, prof)}
                                            >
                                              Management console
                                            </Button>
                                          </SpaceBetween>
                                        </div>
                                      );
                                    })}
                                  </SpaceBetween>
                                )}
                              </SpaceBetween>
                            </ExpandableSection>
                          );
                        })}
                      </SpaceBetween>
                    )}
                  </SpaceBetween>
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

      {credsModal && (
        <Modal
          visible
          size="large"
          onDismiss={() => setCredsModal(null)}
          header={`Get credentials for ${credsModal.account.name} (${credsModal.account.id}) — ${credsModal.profile.display_name}`}
          footer={
            <Box float="right">
              <Button variant="primary" onClick={() => setCredsModal(null)}>
                Close
              </Button>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <Box>
              <strong>Principal ARN:</strong>{" "}
              <AwsCopyableValue value={credsModal.creds.principal_arn} copyLabel="Principal ARN" />
            </Box>
            <Box>
              <SpaceBetween size="xs">
                <SpaceBetween direction="horizontal" size="xs">
                  <strong>Option 1: Set AWS environment variables</strong>
                  <CopyToClipboard
                    textToCopy={credsModal.creds.cli_env}
                    copyButtonText="Copy"
                    copySuccessText="Copied"
                    copyErrorText="Failed"
                    variant="button"
                  />
                </SpaceBetween>
                <pre
                  style={{
                    background: colorBackgroundContainerHeader,
                    color: colorTextBodyDefault,
                    border: `1px solid ${colorBorderDividerDefault}`,
                    padding: 12,
                    borderRadius: 6,
                    overflowX: "auto",
                    margin: 0,
                  }}
                >
                  {credsModal.creds.cli_env}
                </pre>
              </SpaceBetween>
            </Box>
            <Box>
              <SpaceBetween size="xs">
                <SpaceBetween direction="horizontal" size="xs">
                  <strong>Option 2: Add a profile to ~/.aws/credentials</strong>
                  <CopyToClipboard
                    textToCopy={credsModal.creds.credentials_ini}
                    copyButtonText="Copy"
                    copySuccessText="Copied"
                    copyErrorText="Failed"
                    variant="button"
                  />
                </SpaceBetween>
                <pre
                  style={{
                    background: colorBackgroundContainerHeader,
                    color: colorTextBodyDefault,
                    border: `1px solid ${colorBorderDividerDefault}`,
                    padding: 12,
                    borderRadius: 6,
                    overflowX: "auto",
                    margin: 0,
                  }}
                >
                  {credsModal.creds.credentials_ini}
                </pre>
              </SpaceBetween>
            </Box>
          </SpaceBetween>
        </Modal>
      )}
    </div>
  );
}
