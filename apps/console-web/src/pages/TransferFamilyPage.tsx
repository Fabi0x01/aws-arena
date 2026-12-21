import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { AwsCopyableValue, AwsCreatePage, AwsInfoLink, useAwsCollection, type AwsColumnDef } from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface TFServer { ServerId?: string; Arn?: string; State?: string; EndpointType?: string; _endpoint?: string; _port?: number; _hostKeyFingerprint?: string; }
interface TFUser { UserName?: string; Arn?: string; HomeDirectory?: string; Role?: string; SshPublicKeys?: Array<{ SshPublicKeyId: string; SshPublicKeyBody: string }>; }

export function TransferFamilyPage() {
  useLayoutContentType("table");
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "users" ? "users" : "servers";

  const serversQ = useQuery({ queryKey: ["transfer", "servers", activeRegion], queryFn: () => awsJson<{ Servers?: TFServer[] }>("transfer", "TransferService", "ListServers", {}, "1.1", activeRegion) });
  const servers = useMemo(() => serversQ.data?.Servers ?? [], [serversQ.data?.Servers]);
  const [serverId, setServerId] = useState("");
  const effServerId = serverId || servers[0]?.ServerId || "";

  const usersQ = useQuery({ queryKey: ["transfer", "users", activeRegion, effServerId], queryFn: () => awsJson<{ Users?: TFUser[] }>("transfer", "TransferService", "ListUsers", { ServerId: effServerId }, "1.1", activeRegion), enabled: view === "users" && !!effServerId });
  const users = useMemo(() => usersQ.data?.Users ?? [], [usersQ.data?.Users]);

  const sCols = useMemo<AwsColumnDef<TFServer>[]>(() => [
    { id: "id", header: "Server ID", alwaysVisible: true, cell: (r) => <AwsCopyableValue value={r.ServerId} copyLabel="server ID" /> },
    { id: "state", header: "State", cell: (r) => <StatusIndicator type={r.State === "ONLINE" ? "success" : "stopped"}>{r.State || "ONLINE"}</StatusIndicator> },
    { id: "ep", header: "SFTP endpoint", cell: (r) => <AwsCopyableValue value={r._endpoint || "—"} copyLabel="endpoint" /> },
    { id: "type", header: "Endpoint type", cell: (r) => r.EndpointType || "PUBLIC" },
  ], []);
  const uCols = useMemo<AwsColumnDef<TFUser>[]>(() => [
    { id: "name", header: "Username", alwaysVisible: true, cell: (r) => r.UserName || "—" },
    { id: "home", header: "Home directory", cell: (r) => r.HomeDirectory || "—" },
    { id: "keys", header: "SSH keys", cell: (r) => String(r.SshPublicKeys?.length ?? 0) },
    { id: "arn", header: "ARN", defaultVisible: false, cell: (r) => <AwsCopyableValue value={r.Arn} copyLabel="ARN" /> },
  ], []);

  const sCol = useAwsCollection({ items: servers, columnDefinitions: sCols, trackBy: (r) => r.ServerId || "", storageKey: "tf.servers", selectionType: "single", emptyTitle: "No Transfer Family servers" });
  const uCol = useAwsCollection({ items: users, columnDefinitions: uCols, trackBy: (r) => r.UserName || "", storageKey: "tf.users", selectionType: "single", emptyTitle: "No SFTP users" });

  const [newKeyBody, setNewKeyBody] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (view === "servers" && sCol.selectedItems[0]) {
      const sv = sCol.selectedItems[0];
      setSplitPanel({
        header: `SFTP Server: ${sv.ServerId}`,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs columns={2} items={[
              { label: "State", value: sv.State || "ONLINE" },
              { label: "Endpoint", value: <AwsCopyableValue value={sv._endpoint} copyLabel="SFTP endpoint" /> },
              { label: "Host key fingerprint", value: <AwsCopyableValue value={sv._hostKeyFingerprint} copyLabel="fingerprint" /> },
              { label: "ARN", value: <AwsCopyableValue value={sv.Arn} copyLabel="ARN" /> },
            ]} />
            {sv._port && (
              <Box variant="code">{`sftp -P ${sv._port} <username>@127.0.0.1`}</Box>
            )}
          </SpaceBetween>
        ),
      });
    } else if (view === "users" && uCol.selectedItems[0]) {
      const u = uCol.selectedItems[0];
      setSplitPanel({
        header: `SFTP User: ${u.UserName}`,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs columns={2} items={[
              { label: "Home directory (S3)", value: u.HomeDirectory || "/" },
              { label: "IAM Role", value: u.Role || "—" },
              { label: "SSH keys", value: String(u.SshPublicKeys?.length ?? 0) },
            ]} />
            <FormField label="Import SSH public key">
              <Textarea rows={2} value={newKeyBody} onChange={({ detail }) => setNewKeyBody(detail.value)} placeholder="ssh-ed25519 AAAA..." />
            </FormField>
            <Button disabled={!newKeyBody.trim()} loading={busy} onClick={async () => {
              setBusy(true);
              try {
                await awsJson("transfer", "TransferService", "ImportSshPublicKey", { ServerId: effServerId, UserName: u.UserName, SshPublicKeyBody: newKeyBody.trim() }, "1.1", activeRegion);
                notifySuccess("SSH public key imported");
                setNewKeyBody("");
                await qc.invalidateQueries({ queryKey: ["transfer", "users"] });
              } catch (e) {
                notifyError("Import key failed", (e as Error).message);
              } finally {
                setBusy(false);
              }
            }}>Add SSH key</Button>
          </SpaceBetween>
        ),
      });
    } else {
      clearSplitPanel();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, sCol.selectedItems, uCol.selectedItems, newKeyBody, busy]);

  const [createOpen, setCreateOpen] = useState(false);
  const [userName, setUserName] = useState("");
  const [homeDir, setHomeDir] = useState("/my-bucket");
  const [sshKey, setSshKey] = useState("");
  const [roleArn, setRoleArn] = useState("arn:aws:iam::111111111111:role/TransferRole");
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const createServer = async () => {
    setBusy(true);
    try {
      const res = await awsJson<{ ServerId?: string }>("transfer", "TransferService", "CreateServer", { Protocols: ["SFTP"], EndpointType: "PUBLIC" }, "1.1", activeRegion);
      if (res.ServerId) setServerId(res.ServerId);
      notifySuccess(`Created live SFTP server ${res.ServerId || ""}`);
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
      await awsJson("transfer", "TransferService", "CreateUser", { ServerId: effServerId, UserName: userName.trim(), HomeDirectory: homeDir.trim() || "/", Role: roleArn.trim() }, "1.1", activeRegion);
      if (sshKey.trim()) {
        await awsJson("transfer", "TransferService", "ImportSshPublicKey", { ServerId: effServerId, UserName: userName.trim(), SshPublicKeyBody: sshKey.trim() }, "1.1", activeRegion);
      }
      notifySuccess(`Created SFTP user ${userName.trim()}`);
      setCreateOpen(false);
      setUserName("");
      setSshKey("");
      await qc.invalidateQueries({ queryKey: ["transfer", "users"] });
    } catch (e) {
      notifyError("CreateUser failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    try {
      if (view === "servers" && sCol.selectedItems[0]?.ServerId) await awsJson("transfer", "TransferService", "DeleteServer", { ServerId: sCol.selectedItems[0].ServerId }, "1.1", activeRegion);
      else if (view === "users" && uCol.selectedItems[0]?.UserName && effServerId) await awsJson("transfer", "TransferService", "DeleteUser", { ServerId: effServerId, UserName: uCol.selectedItems[0].UserName }, "1.1", activeRegion);
      notifySuccess("Deleted");
      await qc.invalidateQueries({ queryKey: ["transfer"] });
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Add SFTP user"
        description="Create a Transfer Family user backed by an S3 home directory and OpenSSH public key."
        service="transfer"
        view="users"
        iconId="transfer"
        submitLabel="Add user"
        loading={busy}
        submitDisabled={!userName.trim() || !effServerId}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreateUser()}
      >
        <Container header={<Header variant="h2">User details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Username"><Input value={userName} onChange={({ detail }) => setUserName(detail.value)} placeholder="sftp-user" /></FormField>
            <FormField label="Home directory (S3)" description="Format: /bucket-name or /bucket-name/prefix"><Input value={homeDir} onChange={({ detail }) => setHomeDir(detail.value)} placeholder="/my-bucket/uploads" /></FormField>
            <FormField label="IAM Role ARN"><Input value={roleArn} onChange={({ detail }) => setRoleArn(detail.value)} /></FormField>
            <FormField label="SSH public key (optional)"><Textarea rows={3} value={sshKey} onChange={({ detail }) => setSshKey(detail.value)} placeholder="ssh-ed25519 AAAA..." /></FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  const srvOpts = servers.map((s) => ({ label: `${s.ServerId} (${s._endpoint || s.State})`, value: s.ServerId || "" }));

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        info={<AwsInfoLink service="transfer" view={view} />}
        description="Real OpenSSH/SFTP servers backed by Amazon S3 buckets."
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            {view === "servers" && (
              <>
                <Button disabled={sCol.selectedItems.length === 0} onClick={() => void toggleServer("StartServer")}>Start</Button>
                <Button disabled={sCol.selectedItems.length === 0} onClick={() => void toggleServer("StopServer")}>Stop</Button>
              </>
            )}
            <Button disabled={(view === "servers" ? sCol : uCol).selectedItems.length === 0} onClick={() => void handleDelete()}>Delete</Button>
            {view === "servers" ? (
              <Button variant="primary" loading={busy} onClick={() => void createServer()}>Create server</Button>
            ) : (
              <Button variant="primary" disabled={!effServerId} onClick={() => setCreateOpen(true)}>Add user</Button>
            )}
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs" alignItems="center"><ServiceIcon id="transfer" size="md" /><span>AWS Transfer Family</span></SpaceBetween>
      </Header>
      {serversQ.error && <AccessDeniedAlert error={serversQ.error} />}
      {view === "servers" && <Table {...sCol.tableProps} header={<Header variant="h2" counter={`(${servers.length})`}>Servers</Header>} loading={serversQ.isLoading} />}
      {view === "users" && (
        <SpaceBetween size="m">
          <Container><FormField label="Server"><Select selectedOption={srvOpts.find((o) => o.value === effServerId) ?? null} onChange={({ detail }) => setServerId(detail.selectedOption.value || "")} options={srvOpts} placeholder="Select server" /></FormField></Container>
          <Table {...uCol.tableProps} header={<Header variant="h2" counter={`(${users.length})`}>Users</Header>} loading={usersQ.isLoading} />
        </SpaceBetween>
      )}
    </SpaceBetween>
  );
}
