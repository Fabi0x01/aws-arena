import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import { fetchCognitoPoolDetail, fetchEdgeOverview } from "../api";
import { awsJson, prettyJson } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

function decodeJwtClaims(token: string): string {
  try {
    const parts = token.split(".");
    if (parts.length < 2) return "";
    let b64 = parts[1].replace(/-/g, "+").replace(/_/g, "/");
    while (b64.length % 4 !== 0) b64 += "=";
    const bin = atob(b64);
    const bytes = Uint8Array.from(bin, (c) => c.charCodeAt(0));
    return prettyJson(new TextDecoder().decode(bytes));
  } catch {
    return "";
  }
}

export function CognitoPage() {
  const { activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["edge", activeRegion], queryFn: () => fetchEdgeOverview(activeRegion) });
  const pools = q.data?.user_pools ?? [];
  const col = useResourceCollection({
    items: pools,
    filterText: (p) => `${p.Name || ""} ${p.Id || ""}`,
  });

  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [poolName, setPoolName] = useState("");
  const [busy, setBusy] = useState(false);

  const detailQ = useQuery({
    queryKey: ["cognito-pool-detail", activeRegion, selectedId],
    queryFn: () => fetchCognitoPoolDetail(selectedId!, activeRegion),
    enabled: Boolean(selectedId) && pools.some((p) => p.Id === selectedId),
  });

  // Form states
  const [clientName, setClientName] = useState("web-client");
  const [newUsername, setNewUsername] = useState("");
  const [newPassword, setNewPassword] = useState("ArenaPass123!");
  const [newGroupName, setNewGroupName] = useState("");
  const [assignUser, setAssignUser] = useState("");
  const [assignGroup, setAssignGroup] = useState("");
  const [authClientId, setAuthClientId] = useState("");
  const [authUser, setAuthUser] = useState("");
  const [authPass, setAuthPass] = useState("ArenaPass123!");
  const [authResult, setAuthResult] = useState<{ idToken: string; claims: string } | null>(null);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      qc.invalidateQueries({ queryKey: ["edge"] });
      qc.invalidateQueries({ queryKey: ["cognito-pool-detail"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    setSelectedId(null);
    setAuthClientId("");
    setAuthResult(null);
    clearSplitPanel();
  }, [activeRegion, clearSplitPanel]);

  useEffect(() => {
    setAuthClientId("");
    setAuthResult(null);
  }, [selectedId]);

  useEffect(() => {
    const firstClient = detailQ.data?.clients?.[0]?.ClientId || "";
    if (firstClient && !authClientId) setAuthClientId(firstClient);
  }, [detailQ.data, authClientId]);

  useEffect(() => {
    if (!selectedId) {
      clearSplitPanel();
      return;
    }
    const pool = pools.find((p) => p.Id === selectedId);
    if (!pool?.Id) { clearSplitPanel(); return; }
    const detail = detailQ.data;
    const users = detail?.users ?? [];
    const groups = detail?.groups ?? [];
    const clients = detail?.clients ?? [];
    const cogCall = (action: string, payload: Record<string, unknown>) =>
      awsJson("cognito-idp", "AWSCognitoIdentityProviderService", action, payload, "1.1", activeRegion);

    setSplitPanel({
      header: `User pool: ${pool.Name || pool.Id}`,
      content: (
        <Tabs
          tabs={[
            {
              id: "overview",
              label: "Overview",
              content: (
                <KeyValuePairs
                  columns={3}
                  items={[
                    { label: "User pool ID", value: <span className="aws-mono">{pool.Id}</span> },
                    { label: "Name", value: detail?.pool?.Name || pool.Name || "—" },
                    { label: "ARN", value: <span className="aws-mono">{detail?.pool?.Arn || "—"}</span> },
                    { label: "Users", value: users.length },
                    { label: "Groups", value: groups.length },
                    { label: "App clients", value: clients.length },
                  ]}
                />
              ),
            },
            {
              id: "users",
              label: `Users (${users.length})`,
              content: (
                <SpaceBetween size="m">
                  <ColumnLayout columns={3}>
                    <FormField label="Username"><Input value={newUsername} onChange={({ detail: d }) => setNewUsername(d.value)} placeholder="alice" /></FormField>
                    <FormField label="Permanent password"><Input type="password" value={newPassword} onChange={({ detail: d }) => setNewPassword(d.value)} /></FormField>
                    <FormField label="Action">
                      <Button
                        variant="primary"
                        disabled={!newUsername.trim()}
                        onClick={() =>
                          run("Created user", async () => {
                            await cogCall("AdminCreateUser", { UserPoolId: pool.Id, Username: newUsername.trim(), MessageAction: "SUPPRESS" });
                            if (newPassword) {
                              await cogCall("AdminSetUserPassword", { UserPoolId: pool.Id, Username: newUsername.trim(), Password: newPassword, Permanent: true });
                            }
                            setNewUsername("");
                          })
                        }
                      >
                        Create user
                      </Button>
                    </FormField>
                  </ColumnLayout>
                  <Table
                    variant="embedded"
                    items={users}
                    columnDefinitions={[
                      { id: "u", header: "Username", cell: (u) => <span className="aws-mono">{u.Username || "—"}</span> },
                      { id: "st", header: "Status", cell: (u) => u.UserStatus || "—" },
                      { id: "en", header: "Enabled", cell: (u) => (u.Enabled === false ? "No" : "Yes") },
                      {
                        id: "act",
                        header: "Action",
                        cell: (u) => u.Username && (
                          <Button variant="inline-link" onClick={() => run("Deleted user", () => cogCall("AdminDeleteUser", { UserPoolId: pool.Id, Username: u.Username }))}>
                            Delete
                          </Button>
                        ),
                      },
                    ]}
                    empty={<Box textAlign="center">No users in this pool.</Box>}
                  />
                </SpaceBetween>
              ),
            },
            {
              id: "groups",
              label: `Groups (${groups.length})`,
              content: (
                <SpaceBetween size="m">
                  <SpaceBetween direction="horizontal" size="xs">
                    <Input value={newGroupName} onChange={({ detail: d }) => setNewGroupName(d.value)} placeholder="admins" />
                    <Button variant="primary" disabled={!newGroupName.trim()} onClick={() => run("Created group", async () => { await cogCall("CreateGroup", { UserPoolId: pool.Id, GroupName: newGroupName.trim() }); setNewGroupName(""); })}>
                      Create group
                    </Button>
                  </SpaceBetween>
                  <ColumnLayout columns={3}>
                    <Select selectedOption={assignUser ? { value: assignUser, label: assignUser } : null} onChange={({ detail: d }) => setAssignUser(d.selectedOption.value || "")} options={users.map((u) => ({ value: u.Username || "", label: u.Username || "" }))} placeholder="Select user" />
                    <Select selectedOption={assignGroup ? { value: assignGroup, label: assignGroup } : null} onChange={({ detail: d }) => setAssignGroup(d.selectedOption.value || "")} options={groups.map((g) => ({ value: g.GroupName || "", label: g.GroupName || "" }))} placeholder="Select group" />
                    <SpaceBetween direction="horizontal" size="xs">
                      <Button disabled={!assignUser || !assignGroup} onClick={() => run("Added user to group", () => cogCall("AdminAddUserToGroup", { UserPoolId: pool.Id, Username: assignUser, GroupName: assignGroup }))}>Add</Button>
                      <Button disabled={!assignUser || !assignGroup} onClick={() => run("Removed user from group", () => cogCall("AdminRemoveUserFromGroup", { UserPoolId: pool.Id, Username: assignUser, GroupName: assignGroup }))}>Remove</Button>
                    </SpaceBetween>
                  </ColumnLayout>
                  <Table
                    variant="embedded"
                    items={groups}
                    columnDefinitions={[
                      { id: "name", header: "Group name", cell: (g) => g.GroupName || "—" },
                      {
                        id: "act",
                        header: "Action",
                        cell: (g) => g.GroupName && (
                          <Button variant="inline-link" onClick={() => run("Deleted group", () => cogCall("DeleteGroup", { UserPoolId: pool.Id, GroupName: g.GroupName }))}>
                            Delete
                          </Button>
                        ),
                      },
                    ]}
                    empty={<Box textAlign="center">No groups configured.</Box>}
                  />
                </SpaceBetween>
              ),
            },
            {
              id: "clients",
              label: `App clients (${clients.length})`,
              content: (
                <SpaceBetween size="m">
                  <SpaceBetween direction="horizontal" size="xs">
                    <Input value={clientName} onChange={({ detail: d }) => setClientName(d.value)} placeholder="web-client" />
                    <Button
                      variant="primary"
                      onClick={() =>
                        run("Created app client", () =>
                          cogCall("CreateUserPoolClient", {
                            UserPoolId: pool.Id,
                            ClientName: clientName.trim(),
                            ExplicitAuthFlows: ["ALLOW_ADMIN_USER_PASSWORD_AUTH", "ALLOW_REFRESH_TOKEN_AUTH"],
                          }),
                        )
                      }
                    >
                      Create app client
                    </Button>
                  </SpaceBetween>
                  <Table
                    variant="embedded"
                    items={clients}
                    columnDefinitions={[
                      { id: "name", header: "Client name", cell: (c) => c.ClientName || "—" },
                      { id: "id", header: "Client ID", cell: (c) => <span className="aws-mono">{c.ClientId || "—"}</span> },
                      {
                        id: "act",
                        header: "Action",
                        cell: (c) => c.ClientId && (
                          <Button variant="inline-link" onClick={() => run("Deleted app client", () => cogCall("DeleteUserPoolClient", { UserPoolId: pool.Id, ClientId: c.ClientId }))}>
                            Delete
                          </Button>
                        ),
                      },
                    ]}
                    empty={<Box textAlign="center">No app clients yet.</Box>}
                  />
                </SpaceBetween>
              ),
            },
            {
              id: "auth",
              label: "Auth & JWT Tester",
              content: (
                <SpaceBetween size="m">
                  <ColumnLayout columns={3}>
                    <FormField label="App client ID"><Input value={authClientId} onChange={({ detail: d }) => setAuthClientId(d.value)} /></FormField>
                    <FormField label="Username"><Input value={authUser} onChange={({ detail: d }) => setAuthUser(d.value)} placeholder="alice" /></FormField>
                    <FormField label="Password"><Input type="password" value={authPass} onChange={({ detail: d }) => setAuthPass(d.value)} /></FormField>
                  </ColumnLayout>
                  <Button
                    variant="primary"
                    loading={busy}
                    disabled={!authClientId.trim() || !authUser.trim()}
                    onClick={() =>
                      run("Authenticated user", async () => {
                        const res = await awsJson<{ AuthenticationResult?: { IdToken?: string } }>(
                          "cognito-idp",
                          "AWSCognitoIdentityProviderService",
                          "AdminInitiateAuth",
                          {
                            UserPoolId: pool.Id,
                            ClientId: authClientId.trim(),
                            AuthFlow: "ADMIN_USER_PASSWORD_AUTH",
                            AuthParameters: { USERNAME: authUser.trim(), PASSWORD: authPass },
                          },
                          "1.1",
                          activeRegion,
                        );
                        const idToken = res.AuthenticationResult?.IdToken || "";
                        setAuthResult({ idToken, claims: decodeJwtClaims(idToken) });
                      })
                    }
                  >
                    Sign in & inspect JWT
                  </Button>
                  {authResult && (
                    <SpaceBetween size="s">
                      <FormField label="Decoded IdToken claims">
                        <Textarea readOnly rows={8} value={authResult.claims || "Unable to decode JWT"} className="aws-code-editor" />
                      </FormField>
                    </SpaceBetween>
                  )}
                </SpaceBetween>
              ),
            },
          ]}
        />
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedId, q.data, detailQ.data, clientName, newUsername, newPassword, newGroupName, assignUser, assignGroup, authClientId, authUser, authPass, authResult, busy, activeRegion]);

  return (
    <SpaceBetween size="l">
      <Table
        loading={q.isLoading}
        selectionType="single"
        selectedItems={pools.filter((p) => p.Id === selectedId)}
        onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.Id || null)}
        trackBy="Id"
        header={
          <Header
            variant="h1"
            counter={`(${col.filteredItems.length}/${pools.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <Button
                  disabled={!selectedId}
                  onClick={() =>
                    selectedId &&
                    run("Deleted user pool", async () => {
                      await awsJson("cognito-idp", "AWSCognitoIdentityProviderService", "DeleteUserPool", { UserPoolId: selectedId }, "1.1", activeRegion);
                      setSelectedId(null);
                    })
                  }
                >
                  Delete
                </Button>
                <Button variant="primary" onClick={() => { setPoolName(""); setCreateOpen(true); }}>
                  Create user pool
                </Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="cognito" size="md" /><span>User pools</span></span>
          </Header>
        }
        filter={col.filterControl("Filter user pools")}
        pagination={col.paginationControl()}
        preferences={col.preferencesControl()}
        items={col.pageItems}
        columnDefinitions={[
          { id: "name", header: "Name", cell: (p) => <ResourceLabel type="user-pool"><Link onFollow={() => setSelectedId(p.Id || null)}>{p.Name || p.Id}</Link></ResourceLabel> },
          { id: "id", header: "User pool ID", cell: (p) => <span className="aws-mono">{p.Id || "—"}</span> },
        ]}
        empty={<Box textAlign="center">No Cognito user pools yet.</Box>}
      />

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create user pool"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCreateOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  run("Created user pool", async () => {
                    await awsJson("cognito-idp", "AWSCognitoIdentityProviderService", "CreateUserPool", { PoolName: poolName.trim() }, "1.1", activeRegion);
                    setCreateOpen(false);
                  })
                }
              >
                Create
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="Pool name"><Input value={poolName} onChange={({ detail }) => setPoolName(detail.value)} placeholder="arena-users" /></FormField>
      </Modal>
    </SpaceBetween>
  );
}
