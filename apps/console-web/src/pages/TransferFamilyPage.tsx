import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Multiselect from "@cloudscape-design/components/multiselect";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import { fetchSession } from "../api";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
  type AwsPropertyFilterDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";

interface TFServer {
  ServerId?: string;
  Arn?: string;
  State?: string;
  EndpointType?: string;
  Protocols?: string[];
  IdentityProviderType?: string;
  _endpoint?: string;
  _port?: number;
  _hostKeyFingerprint?: string;
}
interface TFUser {
  UserName?: string;
  Arn?: string;
  HomeDirectory?: string;
  Role?: string;
  SshPublicKeys?: Array<{ SshPublicKeyId: string; SshPublicKeyBody: string }>;
}

const PROTOCOL_OPTIONS = [
  { label: "SFTP", value: "SFTP" },
  { label: "FTPS", value: "FTPS" },
  { label: "FTP", value: "FTP" },
];

export function TransferFamilyPage() {
  useLayoutContentType("table");
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "users" ? "users" : "servers";

  const sessQ = useQuery({ queryKey: ["session"], queryFn: () => fetchSession(), retry: false });
  const accountId = sessQ.data?.account_id || "000000000000";

  const serversQ = useQuery({
    queryKey: ["transfer", "servers", activeRegion],
    queryFn: () => awsJson<{ Servers?: TFServer[] }>("transfer", "TransferService", "ListServers", {}, "1.1", activeRegion),
  });
  const servers = useMemo(() => serversQ.data?.Servers ?? [], [serversQ.data?.Servers]);
  const [serverId, setServerId] = useState("");
  const effServerId = serverId || servers[0]?.ServerId || "";

  const usersQ = useQuery({
    queryKey: ["transfer", "users", activeRegion, effServerId],
    queryFn: () =>
      awsJson<{ Users?: TFUser[] }>("transfer", "TransferService", "ListUsers", { ServerId: effServerId }, "1.1", activeRegion),
    enabled: view === "users" && Boolean(effServerId),
  });
  const users = useMemo(() => usersQ.data?.Users ?? [], [usersQ.data?.Users]);

  const sCols = useMemo<AwsColumnDef<TFServer>[]>(
    () => [
      {
        id: "id",
        header: "Server ID",
        alwaysVisible: true,
        sortValue: (r) => r.ServerId || "",
        cell: (r) => <AwsCopyableValue value={r.ServerId} copyLabel="server ID" />,
      },
      {
        id: "state",
        header: "State",
        sortValue: (r) => r.State || "ONLINE",
        cell: (r) => (
          <StatusIndicator type={r.State === "ONLINE" ? "success" : "stopped"}>{r.State || "ONLINE"}</StatusIndicator>
        ),
      },
      { id: "ep", header: "Endpoint", cell: (r) => <AwsCopyableValue value={r._endpoint || "—"} copyLabel="endpoint" /> },
      { id: "proto", header: "Protocols", cell: (r) => (r.Protocols?.length ? r.Protocols.join(", ") : "SFTP") },
      { id: "type", header: "Endpoint type", cell: (r) => r.EndpointType || "PUBLIC" },
    ],
    [],
  );
  const sFilters = useMemo<AwsPropertyFilterDef<TFServer>[]>(
    () => [
      { key: "id", propertyLabel: "Server ID", getValue: (r) => r.ServerId },
      { key: "state", propertyLabel: "State", getValue: (r) => r.State || "ONLINE" },
      { key: "type", propertyLabel: "Endpoint type", getValue: (r) => r.EndpointType || "PUBLIC" },
    ],
    [],
  );

  const uCols = useMemo<AwsColumnDef<TFUser>[]>(
    () => [
      { id: "name", header: "Username", alwaysVisible: true, sortValue: (r) => r.UserName || "", cell: (r) => r.UserName || "—" },
      { id: "home", header: "Home directory", cell: (r) => r.HomeDirectory || "—" },
      { id: "keys", header: "SSH public keys", cell: (r) => String(r.SshPublicKeys?.length ?? 0) },
      { id: "arn", header: "ARN", defaultVisible: false, cell: (r) => <AwsCopyableValue value={r.Arn} copyLabel="ARN" /> },
    ],
    [],
  );
  const uFilters = useMemo<AwsPropertyFilterDef<TFUser>[]>(
    () => [
      { key: "name", propertyLabel: "Username", getValue: (r) => r.UserName },
      { key: "home", propertyLabel: "Home directory", getValue: (r) => r.HomeDirectory },
    ],
    [],
  );

  const sCol = useAwsCollection({
    items: servers,
    columnDefinitions: sCols,
    filteringProperties: sFilters,
    trackBy: (r) => r.ServerId || "",
    storageKey: "tf.servers",
    selectionType: "single",
    emptyTitle: "No servers",
    emptySubtitle: "Create a Transfer Family server to transfer files directly into Amazon S3.",
  });
  const uCol = useAwsCollection({
    items: users,
    columnDefinitions: uCols,
    filteringProperties: uFilters,
    trackBy: (r) => r.UserName || "",
    storageKey: "tf.users",
    selectionType: "single",
    emptyTitle: "No users",
    emptySubtitle: "Add a user with an S3 home directory and SSH public key.",
  });

  const [newKeyBody, setNewKeyBody] = useState("");
  const [busy, setBusy] = useState(false);
  const [createServerOpen, setCreateServerOpen] = useState(false);
  const [srvProtocols, setSrvProtocols] = useState<string[]>(["SFTP"]);
  const [srvEndpointType, setSrvEndpointType] = useState<"PUBLIC" | "VPC">("PUBLIC");
  const [srvIdpType, setSrvIdpType] = useState<"SERVICE_MANAGED" | "API_GATEWAY">("SERVICE_MANAGED");

  const [createUserOpen, setCreateUserOpen] = useState(false);
  const [userName, setUserName] = useState("");
  const [homeDir, setHomeDir] = useState("");
  const [sshKey, setSshKey] = useState("");
  const [roleArn, setRoleArn] = useState("");
  const [deleteTarget, setDeleteTarget] = useState<{
    kind: "server" | "user" | "ssh-key";
    id: string;
    label: string;
    userName?: string;
  } | null>(null);

  const selectedServer = sCol.selectedItems[0];
  const selectedUser = uCol.selectedItems[0];
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleImportKey = async (uName: string) => {
    if (!effServerId || !newKeyBody.trim()) return;
    setBusy(true);
    try {
      await awsJson(
        "transfer",
        "TransferService",
        "ImportSshPublicKey",
        { ServerId: effServerId, UserName: uName, SshPublicKeyBody: newKeyBody.trim() },
        "1.1",
        activeRegion,
      );
      notifySuccess("SSH public key imported");
      setNewKeyBody("");
      await qc.invalidateQueries({ queryKey: ["transfer", "users"] });
    } catch (e) {
      notifyError("Import key failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (view === "servers" && selectedServer) {
      setSplitPanel({
        header: `Server: ${selectedServer.ServerId}`,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs
              columns={2}
              items={[
                { label: "State", value: selectedServer.State || "ONLINE" },
                { label: "Endpoint", value: <AwsCopyableValue value={selectedServer._endpoint} copyLabel="Endpoint" /> },
                {
                  label: "Host key fingerprint",
                  value: <AwsCopyableValue value={selectedServer._hostKeyFingerprint} copyLabel="Fingerprint" />,
                },
                { label: "Identity provider", value: selectedServer.IdentityProviderType || "SERVICE_MANAGED" },
                { label: "ARN", value: <AwsCopyableValue value={selectedServer.Arn} copyLabel="ARN" /> },
              ]}
            />
            {selectedServer._port ? (
              <AwsCopyableValue
                value={`sftp -P ${selectedServer._port} <username>@${selectedServer._endpoint?.split(":")[0] || "localhost"}`}
                copyLabel="SFTP command"
              />
            ) : null}
          </SpaceBetween>
        ),
      });
    } else if (view === "users" && selectedUser) {
      const keys = selectedUser.SshPublicKeys ?? [];
      setSplitPanel({
        header: `User: ${selectedUser.UserName}`,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs
              columns={2}
              items={[
                { label: "Home directory", value: selectedUser.HomeDirectory || "/" },
                { label: "IAM Role", value: <AwsCopyableValue value={selectedUser.Role} copyLabel="Role ARN" /> },
                { label: "ARN", value: <AwsCopyableValue value={selectedUser.Arn} copyLabel="User ARN" /> },
              ]}
            />
            <Table
              variant="embedded"
              header={<Header variant="h3" counter={`(${keys.length})`}>SSH public keys</Header>}
              items={keys}
              columnDefinitions={[
                { id: "id", header: "Key ID", cell: (k) => <AwsCopyableValue value={k.SshPublicKeyId} copyLabel="Key ID" /> },
                { id: "body", header: "Public key", cell: (k) => <span className="aws-mono">{k.SshPublicKeyBody.slice(0, 48)}…</span> },
                {
                  id: "act",
                  header: "Action",
                  cell: (k) => (
                    <Button
                      onClick={() =>
                        setDeleteTarget({
                          kind: "ssh-key",
                          id: k.SshPublicKeyId,
                          userName: selectedUser.UserName,
                          label: k.SshPublicKeyId,
                        })
                      }
                    >
                      Delete
                    </Button>
                  ),
                },
              ]}
              empty={<Box color="text-body-secondary">No SSH public keys registered for this user.</Box>}
            />
            <FormField label="Add SSH public key">
              <Textarea
                rows={2}
                value={newKeyBody}
                onChange={({ detail }) => setNewKeyBody(detail.value)}
                placeholder="ssh-ed25519 AAAA..."
              />
            </FormField>
            <Button
              disabled={!newKeyBody.trim() || !selectedUser.UserName}
              loading={busy}
              onClick={() => selectedUser.UserName && void handleImportKey(selectedUser.UserName)}
            >
              Add key
            </Button>
          </SpaceBetween>
        ),
      });
    } else {
      clearSplitPanel();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, selectedServer, selectedUser, newKeyBody, busy]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  const handleCreateServer = async () => {
    setBusy(true);
    try {
      const res = await awsJson<{ ServerId?: string }>(
        "transfer",
        "TransferService",
        "CreateServer",
        {
          Protocols: srvProtocols.length > 0 ? srvProtocols : ["SFTP"],
          EndpointType: srvEndpointType,
          IdentityProviderType: srvIdpType,
        },
        "1.1",
        activeRegion,
      );
      if (res.ServerId) setServerId(res.ServerId);
      notifySuccess(`Created server ${res.ServerId || ""}`);
      setCreateServerOpen(false);
      await qc.invalidateQueries({ queryKey: ["transfer", "servers"] });
    } catch (e) {
      notifyError("CreateServer failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const toggleServer = async (action: "StartServer" | "StopServer") => {
    const id = selectedServer?.ServerId;
    if (!id) return;
    try {
      await awsJson("transfer", "TransferService", action, { ServerId: id }, "1.1", activeRegion);
      notifySuccess(`${action} completed for ${id}`);
      await qc.invalidateQueries({ queryKey: ["transfer", "servers"] });
    } catch (e) {
      notifyError(`${action} failed`, errMsg(e));
    }
  };

  const handleCreateUser = async () => {
    if (!effServerId || !userName.trim()) return;
    setBusy(true);
    try {
      const resolvedRole = roleArn.trim() || `arn:aws:iam::${accountId}:role/TransferRole`;
      await awsJson(
        "transfer",
        "TransferService",
        "CreateUser",
        {
          ServerId: effServerId,
          UserName: userName.trim(),
          HomeDirectory: homeDir.trim() || "/",
          Role: resolvedRole,
        },
        "1.1",
        activeRegion,
      );
      if (sshKey.trim()) {
        await awsJson(
          "transfer",
          "TransferService",
          "ImportSshPublicKey",
          { ServerId: effServerId, UserName: userName.trim(), SshPublicKeyBody: sshKey.trim() },
          "1.1",
          activeRegion,
        );
      }
      notifySuccess(`Created user ${userName.trim()}`);
      setCreateUserOpen(false);
      setUserName("");
      setSshKey("");
      await qc.invalidateQueries({ queryKey: ["transfer", "users"] });
    } catch (e) {
      notifyError("CreateUser failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const confirmDelete = async () => {
    if (!deleteTarget) return;
    setBusy(true);
    try {
      if (deleteTarget.kind === "server") {
        await awsJson("transfer", "TransferService", "DeleteServer", { ServerId: deleteTarget.id }, "1.1", activeRegion);
        sCol.setSelectedItems([]);
        clearSplitPanel();
      } else if (deleteTarget.kind === "user" && effServerId) {
        await awsJson(
          "transfer",
          "TransferService",
          "DeleteUser",
          { ServerId: effServerId, UserName: deleteTarget.id },
          "1.1",
          activeRegion,
        );
        uCol.setSelectedItems([]);
        clearSplitPanel();
      } else if (deleteTarget.kind === "ssh-key" && effServerId && deleteTarget.userName) {
        await awsJson(
          "transfer",
          "TransferService",
          "DeleteSshPublicKey",
          { ServerId: effServerId, UserName: deleteTarget.userName, SshPublicKeyId: deleteTarget.id },
          "1.1",
          activeRegion,
        );
      }
      notifySuccess(`Deleted ${deleteTarget.label}`);
      setDeleteTarget(null);
      await qc.invalidateQueries({ queryKey: ["transfer"] });
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  if (createServerOpen) {
    return (
      <AwsCreatePage
        title="Create server"
        description="Configure protocols, identity provider, and endpoint type for an AWS Transfer Family server."
        service="transfer"
        view="servers"
        iconId="transfer"
        submitLabel="Create server"
        loading={busy}
        submitDisabled={srvProtocols.length === 0}
        onCancel={() => setCreateServerOpen(false)}
        onSubmit={() => void handleCreateServer()}
      >
        <Container header={<Header variant="h2">Server configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Protocols">
              <Multiselect
                selectedOptions={PROTOCOL_OPTIONS.filter((o) => srvProtocols.includes(o.value))}
                onChange={({ detail }) =>
                  setSrvProtocols(detail.selectedOptions.map((o) => o.value || "SFTP").filter(Boolean))
                }
                options={PROTOCOL_OPTIONS}
                placeholder="Choose protocols"
              />
            </FormField>
            <FormField label="Identity provider">
              <Select
                selectedOption={{
                  label: srvIdpType === "SERVICE_MANAGED" ? "Service managed" : "Amazon API Gateway",
                  value: srvIdpType,
                }}
                onChange={({ detail }) =>
                  setSrvIdpType((detail.selectedOption.value as "SERVICE_MANAGED" | "API_GATEWAY") || "SERVICE_MANAGED")
                }
                options={[
                  { label: "Service managed", value: "SERVICE_MANAGED" },
                  { label: "Amazon API Gateway", value: "API_GATEWAY" },
                ]}
              />
            </FormField>
            <FormField label="Endpoint type">
              <Select
                selectedOption={{ label: srvEndpointType === "PUBLIC" ? "Publicly accessible" : "VPC hosted", value: srvEndpointType }}
                onChange={({ detail }) =>
                  setSrvEndpointType((detail.selectedOption.value as "PUBLIC" | "VPC") || "PUBLIC")
                }
                options={[
                  { label: "Publicly accessible", value: "PUBLIC" },
                  { label: "VPC hosted", value: "VPC" },
                ]}
              />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  if (createUserOpen) {
    return (
      <AwsCreatePage
        title="Add user"
        description="Create a Transfer Family user with an Amazon S3 home directory and optional SSH public key."
        service="transfer"
        view="users"
        iconId="transfer"
        submitLabel="Add"
        loading={busy}
        submitDisabled={!userName.trim() || !effServerId}
        onCancel={() => setCreateUserOpen(false)}
        onSubmit={() => void handleCreateUser()}
      >
        <Container header={<Header variant="h2">User details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Username">
              <Input value={userName} onChange={({ detail }) => setUserName(detail.value)} placeholder="sftp-user" />
            </FormField>
            <FormField label="Home directory (S3)" description="Format: /bucket-name or /bucket-name/prefix">
              <Input value={homeDir} onChange={({ detail }) => setHomeDir(detail.value)} placeholder="/my-bucket/uploads" />
            </FormField>
            <FormField label="IAM Role ARN">
              <Input
                value={roleArn}
                onChange={({ detail }) => setRoleArn(detail.value)}
                placeholder={`arn:aws:iam::${accountId}:role/TransferRole`}
              />
            </FormField>
            <FormField label="SSH public key (optional)">
              <Textarea rows={3} value={sshKey} onChange={({ detail }) => setSshKey(detail.value)} placeholder="ssh-ed25519 AAAA..." />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  const srvOpts = servers.map((s) => ({ label: `${s.ServerId} (${s._endpoint || s.State})`, value: s.ServerId || "" }));

  return (
    <SpaceBetween size="l">
      {serversQ.error && <AccessDeniedAlert error={serversQ.error} />}
      {view === "servers" && (
        <Table
          {...sCol.tableProps}
          variant="full-page"
          loading={serversQ.isLoading}
          header={
            <Header
              variant="h1"
              counter={`(${servers.length})`}
              info={<AwsInfoLink service="transfer" view="servers" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh servers" onClick={() => void serversQ.refetch()} />
                  <ButtonDropdown
                    disabled={!selectedServer?.ServerId}
                    onItemClick={({ detail }) => {
                      if (!selectedServer?.ServerId) return;
                      if (detail.id === "start") void toggleServer("StartServer");
                      if (detail.id === "stop") void toggleServer("StopServer");
                      if (detail.id === "delete") {
                        setDeleteTarget({
                          kind: "server",
                          id: selectedServer.ServerId,
                          label: selectedServer.ServerId,
                        });
                      }
                    }}
                    items={[
                      { id: "start", text: "Start", disabled: !selectedServer },
                      { id: "stop", text: "Stop", disabled: !selectedServer },
                      { id: "delete", text: "Delete", disabled: !selectedServer },
                    ]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => setCreateServerOpen(true)}>
                    Create server
                  </Button>
                </SpaceBetween>
              }
            >
              Servers
            </Header>
          }
        />
      )}
      {view === "users" && (
        <Table
          {...uCol.tableProps}
          variant="full-page"
          loading={usersQ.isLoading}
          header={
            <Header
              variant="h1"
              counter={`(${users.length})`}
              info={<AwsInfoLink service="transfer" view="users" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh users" onClick={() => void usersQ.refetch()} />
                  <Button
                    disabled={!selectedUser?.UserName}
                    onClick={() =>
                      selectedUser?.UserName &&
                      setDeleteTarget({ kind: "user", id: selectedUser.UserName, label: selectedUser.UserName })
                    }
                  >
                    Delete
                  </Button>
                  <Button
                    variant="primary"
                    disabled={!effServerId}
                    onClick={() => {
                      if (!roleArn) setRoleArn(`arn:aws:iam::${accountId}:role/TransferRole`);
                      setCreateUserOpen(true);
                    }}
                  >
                    Add user
                  </Button>
                </SpaceBetween>
              }
            >
              Users
            </Header>
          }
          filter={
            <FormField label="Server">
              <Select
                selectedOption={srvOpts.find((o) => o.value === effServerId) ?? null}
                onChange={({ detail }) => setServerId(detail.selectedOption.value || "")}
                options={srvOpts}
                placeholder="Select server"
              />
            </FormField>
          }
        />
      )}
      <AwsConfirmDeleteModal
        visible={deleteTarget !== null}
        title={`Delete ${deleteTarget?.kind === "ssh-key" ? "SSH public key" : deleteTarget?.kind || "resource"}`}
        resourceType={deleteTarget?.kind === "ssh-key" ? "SSH public key" : deleteTarget?.kind || "resource"}
        resourceNames={deleteTarget ? [deleteTarget.label] : []}
        loading={busy}
        onDismiss={() => setDeleteTarget(null)}
        onConfirm={() => void confirmDelete()}
      />
    </SpaceBetween>
  );
}
