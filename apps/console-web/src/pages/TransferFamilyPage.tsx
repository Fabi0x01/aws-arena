import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { AwsCopyableValue, AwsCreatePage, AwsInfoLink, useAwsCollection, type AwsColumnDef } from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface TFServer { ServerId?: string; Arn?: string; State?: string; EndpointType?: string; }
interface TFUser { UserName?: string; Arn?: string; HomeDirectory?: string; }

export function TransferFamilyPage() {
  useLayoutContentType("table");
  const { route, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "users" ? "users" : "servers";

  const serversQ = useQuery({
    queryKey: ["transfer", "servers", activeRegion],
    queryFn: () => awsJson<{ Servers?: TFServer[] }>("transfer", "TransferService", "ListServers", {}, "1.1", activeRegion),
  });
  const servers = useMemo(() => serversQ.data?.Servers ?? [], [serversQ.data?.Servers]);
  const [serverId, setServerId] = useState("");
  const effServerId = serverId || servers[0]?.ServerId || "";

  const usersQ = useQuery({
    queryKey: ["transfer", "users", activeRegion, effServerId],
    queryFn: () => awsJson<{ Users?: TFUser[] }>("transfer", "TransferService", "ListUsers", { ServerId: effServerId }, "1.1", activeRegion),
    enabled: view === "users" && !!effServerId,
  });
  const users = useMemo(() => usersQ.data?.Users ?? [], [usersQ.data?.Users]);

  const sCols = useMemo<AwsColumnDef<TFServer>[]>(() => [
    { id: "id", header: "Server ID", alwaysVisible: true, cell: (r) => <AwsCopyableValue value={r.ServerId} copyLabel="server ID" /> },
    { id: "state", header: "State", cell: (r) => <StatusIndicator type={r.State === "ONLINE" ? "success" : "stopped"}>{r.State || "ONLINE"}</StatusIndicator> },
    { id: "ep", header: "Endpoint type", cell: (r) => r.EndpointType || "PUBLIC" },
    { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.Arn} copyLabel="ARN" /> },
  ], []);
  const uCols = useMemo<AwsColumnDef<TFUser>[]>(() => [
    { id: "name", header: "Username", alwaysVisible: true, cell: (r) => r.UserName || "—" },
    { id: "home", header: "Home directory", cell: (r) => r.HomeDirectory || "—" },
    { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.Arn} copyLabel="ARN" /> },
  ], []);

  const sCol = useAwsCollection({ items: servers, columnDefinitions: sCols, trackBy: (r) => r.ServerId || "", storageKey: "tf.servers", selectionType: "single", emptyTitle: "No Transfer Family servers" });
  const uCol = useAwsCollection({ items: users, columnDefinitions: uCols, trackBy: (r) => r.UserName || "", storageKey: "tf.users", selectionType: "single", emptyTitle: "No SFTP users" });

  const [createOpen, setCreateOpen] = useState(false);
  const [userName, setUserName] = useState("");
  const [roleArn, setRoleArn] = useState("arn:aws:iam::111111111111:role/TransferRole");
  const [busy, setBusy] = useState(false);
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const createServer = async () => {
    setBusy(true);
    try {
      const res = await awsJson<{ ServerId?: string }>("transfer", "TransferService", "CreateServer", { Protocols: ["SFTP"], EndpointType: "PUBLIC" }, "1.1", activeRegion);
      if (res.ServerId) setServerId(res.ServerId);
      notifySuccess(`Created server ${res.ServerId || ""}`);
      await qc.invalidateQueries({ queryKey: ["transfer", "servers"] });
    } catch (e) {
      notifyError("CreateServer failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const toggleServer = async (action: "StartServer" | "StopServer") => {
    const id = sCol.selectedItems[0]?.ServerId;
    if (!id) return;
    try {
      await awsJson("transfer", "TransferService", action, { ServerId: id }, "1.1", activeRegion);
      notifySuccess(`${action} requested for ${id}`);
      await qc.invalidateQueries({ queryKey: ["transfer", "servers"] });
    } catch (e) {
      notifyError(`${action} failed`, errMsg(e));
    }
  };

  const handleCreateUser = async () => {
    if (!effServerId || !userName.trim()) return;
    setBusy(true);
    try {
      await awsJson("transfer", "TransferService", "CreateUser", { ServerId: effServerId, UserName: userName.trim(), Role: roleArn.trim() }, "1.1", activeRegion);
      notifySuccess(`Created user ${userName.trim()}`);
      setCreateOpen(false);
      setUserName("");
      await qc.invalidateQueries({ queryKey: ["transfer", "users"] });
    } catch (e) {
      notifyError("CreateUser failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    try {
      if (view === "servers" && sCol.selectedItems[0]?.ServerId) {
        await awsJson("transfer", "TransferService", "DeleteServer", { ServerId: sCol.selectedItems[0].ServerId }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["transfer", "servers"] });
      } else if (view === "users" && uCol.selectedItems[0]?.UserName && effServerId) {
        await awsJson("transfer", "TransferService", "DeleteUser", { ServerId: effServerId, UserName: uCol.selectedItems[0].UserName }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["transfer", "users"] });
      }
      notifySuccess("Deleted");
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Add SFTP user"
        description="Create a Transfer Family user mapped to an IAM role."
        breadcrumbs={[{ text: "Transfer Family", href: "#transfer/servers" }, { text: "Users", href: "#transfer/users" }, { text: "Create", href: "#transfer/users" }]}
        submitText="Add user"
        submitting={busy}
        disableSubmit={!userName.trim() || !effServerId}
        onCancel={() => setCreateOpen(false)}
        onSubmit={handleCreateUser}
      >
        <Container header={<Header variant="h2">User details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Username"><Input value={userName} onChange={({ detail }) => setUserName(detail.value)} placeholder="sftp-user" /></FormField>
            <FormField label="IAM Role ARN"><Input value={roleArn} onChange={({ detail }) => setRoleArn(detail.value)} /></FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        info={<AwsInfoLink service="transfer" view={view} />}
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            {view === "servers" && (
              <>
                <Button disabled={sCol.selectedItems.length === 0} onClick={() => toggleServer("StartServer")}>Start</Button>
                <Button disabled={sCol.selectedItems.length === 0} onClick={() => toggleServer("StopServer")}>Stop</Button>
              </>
            )}
            <Button disabled={(view === "servers" ? sCol : uCol).selectedItems.length === 0} onClick={handleDelete}>Delete</Button>
            {view === "servers" ? (
              <Button variant="primary" loading={busy} onClick={createServer}>Create server</Button>
            ) : (
              <Button variant="primary" disabled={!effServerId} onClick={() => setCreateOpen(true)}>Add user</Button>
            )}
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs" alignItems="center">
          <ServiceIcon id="transfer" size="md" />
          <span>AWS Transfer Family</span>
        </SpaceBetween>
      </Header>
      {serversQ.error && <AccessDeniedAlert error={serversQ.error} />}
      {view === "servers" && <Table {...sCol.tableProps} header={<Header variant="h2" counter={`(${servers.length})`}>Servers</Header>} loading={serversQ.isLoading} />}
      {view === "users" && (
        <SpaceBetween size="m">
          <Container><FormField label="Server ID"><Input value={effServerId} onChange={({ detail }) => setServerId(detail.value)} /></FormField></Container>
          <Table {...uCol.tableProps} header={<Header variant="h2" counter={`(${users.length})`}>Users</Header>} loading={usersQ.isLoading} />
        </SpaceBetween>
      )}
    </SpaceBetween>
  );
}
