import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Checkbox from "@cloudscape-design/components/checkbox";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Modal from "@cloudscape-design/components/modal";
import Multiselect from "@cloudscape-design/components/multiselect";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  AwsSubnetMultiselect,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { useVPCOverview } from "./VPCPage";

interface MDBCluster {
  Name?: string;
  ARN?: string;
  Status?: string;
  NodeType?: string;
  NumberOfShards?: number;
  ACLName?: string;
  TLSEnabled?: boolean;
  ClusterEndpoint?: { Address?: string; Port?: number };
}
interface MDBACL {
  Name?: string;
  Status?: string;
  UserNames?: string[];
}
interface MDBUser {
  Name?: string;
  Status?: string;
  AccessString?: string;
  AuthenticationMode?: { Type?: string; PasswordCount?: number };
}
interface MDBSubnetGroup {
  Name?: string;
  VpcId?: string;
}
interface MDBSnapshot {
  Name?: string;
  ClusterName?: string;
  Status?: string;
}

const NODE_TYPES = [
  { label: "db.t4g.small", value: "db.t4g.small" },
  { label: "db.t4g.medium", value: "db.t4g.medium" },
  { label: "db.r7g.large", value: "db.r7g.large" },
];

export function MemoryDBPage() {
  useLayoutContentType("table");
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const vpcQ = useVPCOverview();
  const subnets = vpcQ.data?.subnets ?? [];
  const view =
    route.view === "acls"
      ? "acls"
      : route.view === "subnet-groups"
        ? "subnet-groups"
        : route.view === "snapshots"
          ? "snapshots"
          : "clusters";

  const clustersQ = useQuery({
    queryKey: ["memorydb", "clusters", activeRegion],
    queryFn: () =>
      awsJson<{ Clusters?: MDBCluster[] }>("memorydb", "AmazonMemoryDB", "DescribeClusters", {}, "1.1", activeRegion),
  });
  const aclsQ = useQuery({
    queryKey: ["memorydb", "acls", activeRegion],
    queryFn: () =>
      awsJson<{ ACLs?: MDBACL[] }>("memorydb", "AmazonMemoryDB", "DescribeACLs", {}, "1.1", activeRegion),
    enabled: view === "acls" || view === "clusters",
  });
  const usersQ = useQuery({
    queryKey: ["memorydb", "users", activeRegion],
    queryFn: () =>
      awsJson<{ Users?: MDBUser[] }>("memorydb", "AmazonMemoryDB", "DescribeUsers", {}, "1.1", activeRegion),
    enabled: view === "acls",
  });
  const sgQ = useQuery({
    queryKey: ["memorydb", "sg", activeRegion],
    queryFn: () =>
      awsJson<{ SubnetGroups?: MDBSubnetGroup[] }>(
        "memorydb",
        "AmazonMemoryDB",
        "DescribeSubnetGroups",
        {},
        "1.1",
        activeRegion,
      ),
    enabled: view === "subnet-groups" || view === "clusters",
  });
  const snapQ = useQuery({
    queryKey: ["memorydb", "snaps", activeRegion],
    queryFn: () =>
      awsJson<{ Snapshots?: MDBSnapshot[] }>(
        "memorydb",
        "AmazonMemoryDB",
        "DescribeSnapshots",
        {},
        "1.1",
        activeRegion,
      ),
    enabled: view === "snapshots" || view === "clusters",
  });

  const clusters = useMemo(() => clustersQ.data?.Clusters ?? [], [clustersQ.data?.Clusters]);
  const acls = useMemo(() => aclsQ.data?.ACLs ?? [], [aclsQ.data?.ACLs]);
  const users = useMemo(() => usersQ.data?.Users ?? [], [usersQ.data?.Users]);
  const sgs = useMemo(() => sgQ.data?.SubnetGroups ?? [], [sgQ.data?.SubnetGroups]);
  const snaps = useMemo(() => snapQ.data?.Snapshots ?? [], [snapQ.data?.Snapshots]);

  const cCols = useMemo<AwsColumnDef<MDBCluster>[]>(
    () => [
      { id: "name", header: "Cluster name", alwaysVisible: true, sortValue: (r) => r.Name || "", cell: (r) => r.Name || "—" },
      { id: "status", header: "Status", sortValue: (r) => r.Status || "", cell: (r) => <StatusIndicator type="success">{r.Status || "available"}</StatusIndicator> },
      { id: "acl", header: "ACL", sortValue: (r) => r.ACLName || "", cell: (r) => r.ACLName || "open-access" },
      { id: "shards", header: "Shards", sortValue: (r) => r.NumberOfShards ?? 1, cell: (r) => String(r.NumberOfShards ?? 1) },
      { id: "ep", header: "Endpoint", cell: (r) => <AwsCopyableValue value={r.ClusterEndpoint?.Address ? `${r.ClusterEndpoint.Address}:${r.ClusterEndpoint.Port || 6379}` : ""} copyLabel="endpoint" /> },
    ],
    [],
  );
  const aCols = useMemo<AwsColumnDef<MDBACL>[]>(
    () => [
      { id: "name", header: "ACL name", alwaysVisible: true, sortValue: (r) => r.Name || "", cell: (r) => r.Name || "—" },
      { id: "status", header: "Status", sortValue: (r) => r.Status || "", cell: (r) => <StatusIndicator type="success">{r.Status || "active"}</StatusIndicator> },
      { id: "users", header: "Users", cell: (r) => (r.UserNames ?? []).join(", ") || "—" },
    ],
    [],
  );
  const uCols = useMemo<AwsColumnDef<MDBUser>[]>(
    () => [
      { id: "name", header: "User name", alwaysVisible: true, sortValue: (r) => r.Name || "", cell: (r) => r.Name || "—" },
      { id: "access", header: "Access string", cell: (r) => r.AccessString || "—" },
      { id: "auth", header: "Auth mode", sortValue: (r) => r.AuthenticationMode?.Type || "", cell: (r) => r.AuthenticationMode?.Type || "no-password" },
    ],
    [],
  );
  const sgCols = useMemo<AwsColumnDef<MDBSubnetGroup>[]>(
    () => [
      { id: "name", header: "Subnet group", alwaysVisible: true, sortValue: (r) => r.Name || "", cell: (r) => r.Name || "—" },
      { id: "vpc", header: "VPC ID", sortValue: (r) => r.VpcId || "", cell: (r) => r.VpcId || "—" },
    ],
    [],
  );
  const snCols = useMemo<AwsColumnDef<MDBSnapshot>[]>(
    () => [
      { id: "name", header: "Snapshot", alwaysVisible: true, sortValue: (r) => r.Name || "", cell: (r) => r.Name || "—" },
      { id: "cl", header: "Cluster", sortValue: (r) => r.ClusterName || "", cell: (r) => r.ClusterName || "—" },
      { id: "st", header: "Status", sortValue: (r) => r.Status || "", cell: (r) => <StatusIndicator type="success">{r.Status || "available"}</StatusIndicator> },
    ],
    [],
  );

  const cCol = useAwsCollection({
    items: clusters,
    columnDefinitions: cCols,
    trackBy: (r) => r.Name || "",
    storageKey: "mdb.clusters",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter MemoryDB clusters",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (r) => r.Name },
      { key: "acl", propertyLabel: "ACL", getValue: (r) => r.ACLName },
      { key: "status", propertyLabel: "Status", getValue: (r) => r.Status },
    ],
    emptyTitle: "No MemoryDB clusters",
    emptySubtitle: "Create a Valkey / Redis-compatible MemoryDB cluster.",
  });
  const aCol = useAwsCollection({
    items: acls,
    columnDefinitions: aCols,
    trackBy: (r) => r.Name || "",
    storageKey: "mdb.acls",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter ACLs",
    filteringProperties: [{ key: "name", propertyLabel: "ACL name", getValue: (r) => r.Name }],
    emptyTitle: "No ACLs",
    emptySubtitle: "Create an access control list to restrict cluster access.",
  });
  const uCol = useAwsCollection({
    items: users,
    columnDefinitions: uCols,
    trackBy: (r) => r.Name || "",
    storageKey: "mdb.users",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter users",
    filteringProperties: [{ key: "name", propertyLabel: "User name", getValue: (r) => r.Name }],
    emptyTitle: "No users",
    emptySubtitle: "Create MemoryDB users and assign them to ACLs.",
  });
  const sgCol = useAwsCollection({
    items: sgs,
    columnDefinitions: sgCols,
    trackBy: (r) => r.Name || "",
    storageKey: "mdb.sg",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter subnet groups",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (r) => r.Name },
      { key: "vpc", propertyLabel: "VPC ID", getValue: (r) => r.VpcId },
    ],
    emptyTitle: "No subnet groups",
    emptySubtitle: "Create a subnet group for deploying MemoryDB clusters.",
  });
  const snCol = useAwsCollection({
    items: snaps,
    columnDefinitions: snCols,
    trackBy: (r) => r.Name || "",
    storageKey: "mdb.snaps",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter snapshots",
    filteringProperties: [
      { key: "name", propertyLabel: "Snapshot", getValue: (r) => r.Name },
      { key: "cluster", propertyLabel: "Cluster", getValue: (r) => r.ClusterName },
    ],
    emptyTitle: "No snapshots",
    emptySubtitle: "Create a manual snapshot of a MemoryDB cluster.",
  });

  const [createOpen, setCreateOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [deleteUserOpen, setDeleteUserOpen] = useState(false);
  const [nameInput, setNameInput] = useState("");
  const [nodeType, setNodeType] = useState("db.t4g.small");
  const [aclName, setAclName] = useState("open-access");
  const [sgName, setSgName] = useState("");
  const [numShards, setNumShards] = useState("1");
  const [tlsEnabled, setTlsEnabled] = useState(false);
  const [restoreSnap, setRestoreSnap] = useState("");
  const [selSubIds, setSelSubIds] = useState<string[]>([]);
  const [aclUsers, setAclUsers] = useState<string[]>([]);
  const [snapCluster, setSnapCluster] = useState("");
  const [userModalOpen, setUserModalOpen] = useState(false);
  const [newUserName, setNewUserName] = useState("");
  const [newUserAccess, setNewUserAccess] = useState("on ~* +@all");
  const [newUserPass, setNewUserPass] = useState("");
  const [busy, setBusy] = useState(false);
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const selCluster = view === "clusters" ? cCol.selectedItems[0] : undefined;
  const selACL = view === "acls" ? aCol.selectedItems[0] : undefined;
  const selSG = view === "subnet-groups" ? sgCol.selectedItems[0] : undefined;
  const selSnap = view === "snapshots" ? snCol.selectedItems[0] : undefined;

  useEffect(() => {
    if (selCluster) {
      const addr = selCluster.ClusterEndpoint?.Address || "";
      const port = selCluster.ClusterEndpoint?.Port || 6379;
      const cli = `valkey-cli -c -h ${addr} -p ${port}${selCluster.TLSEnabled ? " --tls" : ""}`;
      setSplitPanel({
        header: `Cluster: ${selCluster.Name || ""}`,
        open: true,
        content: (
          <Tabs
            tabs={[
              {
                id: "details",
                label: "Details",
                content: (
                  <KeyValuePairs
                    columns={3}
                    items={[
                      { label: "Endpoint", value: <AwsCopyableValue value={`${addr}:${port}`} copyLabel="endpoint" /> },
                      { label: "Node type", value: selCluster.NodeType || "db.t4g.small" },
                      { label: "Shards", value: String(selCluster.NumberOfShards ?? 1) },
                      { label: "ACL", value: selCluster.ACLName || "open-access" },
                      { label: "TLS", value: selCluster.TLSEnabled ? "Enabled" : "Disabled" },
                      { label: "ARN", value: <AwsCopyableValue value={selCluster.ARN} copyLabel="ARN" /> },
                    ]}
                  />
                ),
              },
              {
                id: "connect",
                label: "Connect",
                content: (
                  <FormField label="Connect with valkey-cli">
                    <AwsCopyableValue value={cli} copyLabel="valkey-cli command" />
                  </FormField>
                ),
              },
            ]}
          />
        ),
      });
    } else if (selACL) {
      setSplitPanel({
        header: `ACL: ${selACL.Name || ""}`,
        open: true,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "ACL name", value: selACL.Name || "—" },
              { label: "Status", value: <StatusIndicator type="success">{selACL.Status || "active"}</StatusIndicator> },
              { label: "Users", value: (selACL.UserNames ?? []).join(", ") || "None" },
            ]}
          />
        ),
      });
    } else if (selSG) {
      setSplitPanel({
        header: `Subnet group: ${selSG.Name || ""}`,
        open: true,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Name", value: selSG.Name || "—" },
              { label: "VPC ID", value: selSG.VpcId || "—" },
            ]}
          />
        ),
      });
    } else if (selSnap) {
      setSplitPanel({
        header: `Snapshot: ${selSnap.Name || ""}`,
        open: true,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Snapshot", value: selSnap.Name || "—" },
              { label: "Cluster", value: selSnap.ClusterName || "—" },
              { label: "Status", value: <StatusIndicator type="success">{selSnap.Status || "available"}</StatusIndicator> },
            ]}
          />
        ),
      });
    } else {
      clearSplitPanel();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selCluster, selACL, selSG, selSnap]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  const handleCreate = async () => {
    if (!nameInput.trim()) return;
    setBusy(true);
    try {
      const n = nameInput.trim();
      if (view === "clusters") {
        await awsJson(
          "memorydb",
          "AmazonMemoryDB",
          "CreateCluster",
          {
            ClusterName: n,
            NodeType: nodeType,
            ACLName: aclName || "open-access",
            SubnetGroupName: sgName || undefined,
            NumShards: Math.max(1, parseInt(numShards || "1", 10) || 1),
            TLSEnabled: tlsEnabled,
            SnapshotName: restoreSnap || undefined,
          },
          "1.1",
          activeRegion,
        );
        await qc.invalidateQueries({ queryKey: ["memorydb", "clusters"] });
      } else if (view === "acls") {
        await awsJson("memorydb", "AmazonMemoryDB", "CreateACL", { ACLName: n, UserNames: aclUsers }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["memorydb", "acls"] });
      } else if (view === "subnet-groups") {
        await awsJson(
          "memorydb",
          "AmazonMemoryDB",
          "CreateSubnetGroup",
          { SubnetGroupName: n, SubnetIds: selSubIds },
          "1.1",
          activeRegion,
        );
        await qc.invalidateQueries({ queryKey: ["memorydb", "sg"] });
      } else if (view === "snapshots") {
        await awsJson(
          "memorydb",
          "AmazonMemoryDB",
          "CreateSnapshot",
          { SnapshotName: n, ClusterName: snapCluster || clusters[0]?.Name || "default" },
          "1.1",
          activeRegion,
        );
        await qc.invalidateQueries({ queryKey: ["memorydb", "snaps"] });
      }
      notifySuccess(`Created ${n}`);
      setCreateOpen(false);
      setNameInput("");
    } catch (e) {
      notifyError("Create failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleCreateUser = async () => {
    if (!newUserName.trim()) return;
    setBusy(true);
    try {
      const auth = newUserPass ? { Type: "password", Passwords: [newUserPass] } : { Type: "no-password" };
      await awsJson(
        "memorydb",
        "AmazonMemoryDB",
        "CreateUser",
        {
          UserName: newUserName.trim(),
          AccessString: newUserAccess.trim() || "on ~* +@all",
          AuthenticationMode: auth,
        },
        "1.1",
        activeRegion,
      );
      notifySuccess(`Created user ${newUserName.trim()}`);
      setUserModalOpen(false);
      setNewUserName("");
      setNewUserPass("");
      await qc.invalidateQueries({ queryKey: ["memorydb", "users"] });
    } catch (e) {
      notifyError("Create user failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteUser = async () => {
    const u = uCol.selectedItems[0];
    if (!u?.Name) return;
    setBusy(true);
    try {
      await awsJson("memorydb", "AmazonMemoryDB", "DeleteUser", { UserName: u.Name }, "1.1", activeRegion);
      notifySuccess(`Deleted user ${u.Name}`);
      setDeleteUserOpen(false);
      await qc.invalidateQueries({ queryKey: ["memorydb", "users"] });
    } catch (e) {
      notifyError("Delete user failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    setBusy(true);
    try {
      if (view === "clusters" && selCluster?.Name) {
        await awsJson("memorydb", "AmazonMemoryDB", "DeleteCluster", { ClusterName: selCluster.Name }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["memorydb", "clusters"] });
      } else if (view === "acls" && selACL?.Name) {
        await awsJson("memorydb", "AmazonMemoryDB", "DeleteACL", { ACLName: selACL.Name }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["memorydb", "acls"] });
      } else if (view === "subnet-groups" && selSG?.Name) {
        await awsJson("memorydb", "AmazonMemoryDB", "DeleteSubnetGroup", { SubnetGroupName: selSG.Name }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["memorydb", "sg"] });
      } else if (view === "snapshots" && selSnap?.Name) {
        await awsJson("memorydb", "AmazonMemoryDB", "DeleteSnapshot", { SnapshotName: selSnap.Name }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["memorydb", "snaps"] });
      }
      notifySuccess("Deleted");
      setDeleteOpen(false);
      clearSplitPanel();
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  if (createOpen) {
    const aclOpts = [
      { label: "open-access", value: "open-access" },
      ...acls.filter((a) => a.Name && a.Name !== "open-access").map((a) => ({ label: a.Name!, value: a.Name! })),
    ];
    const sgOpts = [{ label: "Default", value: "" }, ...sgs.map((g) => ({ label: g.Name || "", value: g.Name || "" }))];
    const snapOpts = [
      { label: "None (empty cluster)", value: "" },
      ...snaps.map((s) => ({ label: s.Name || "", value: s.Name || "" })),
    ];
    const userOpts = users.map((u) => ({ label: u.Name || "", value: u.Name || "" }));
    const clOpts = clusters.map((c) => ({ label: c.Name || "", value: c.Name || "" }));
    return (
      <AwsCreatePage
        title={`Create MemoryDB ${view === "acls" ? "ACL" : view.slice(0, -1)}`}
        description="Managed, durable, Valkey- and Redis OSS-compatible in-memory database."
        service="memorydb"
        view={view}
        iconId="memorydb"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!nameInput.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
      >
        <Container header={<Header variant="h2">Details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Name">
              <Input value={nameInput} onChange={({ detail }) => setNameInput(detail.value)} />
            </FormField>
            {view === "clusters" && (
              <>
                <FormField label="Node type">
                  <Select
                    selectedOption={NODE_TYPES.find((o) => o.value === nodeType) ?? NODE_TYPES[0]}
                    onChange={({ detail }) => setNodeType(detail.selectedOption.value || "db.t4g.small")}
                    options={NODE_TYPES}
                  />
                </FormField>
                <FormField label="Number of shards">
                  <Input type="number" value={numShards} onChange={({ detail }) => setNumShards(detail.value)} />
                </FormField>
                <FormField label="ACL">
                  <Select
                    selectedOption={aclOpts.find((o) => o.value === aclName) ?? aclOpts[0]}
                    onChange={({ detail }) => setAclName(detail.selectedOption.value || "open-access")}
                    options={aclOpts}
                  />
                </FormField>
                <FormField label="Subnet group">
                  <Select
                    selectedOption={sgOpts.find((o) => o.value === sgName) ?? sgOpts[0]}
                    onChange={({ detail }) => setSgName(detail.selectedOption.value || "")}
                    options={sgOpts}
                  />
                </FormField>
                <FormField label="Restore from snapshot">
                  <Select
                    selectedOption={snapOpts.find((o) => o.value === restoreSnap) ?? snapOpts[0]}
                    onChange={({ detail }) => setRestoreSnap(detail.selectedOption.value || "")}
                    options={snapOpts}
                  />
                </FormField>
                <Checkbox checked={tlsEnabled} onChange={({ detail }) => setTlsEnabled(detail.checked)}>
                  Enable encryption in transit (TLS)
                </Checkbox>
              </>
            )}
            {view === "acls" && (
              <FormField label="Users">
                <Multiselect
                  selectedOptions={userOpts.filter((o) => aclUsers.includes(o.value))}
                  onChange={({ detail }) => setAclUsers(detail.selectedOptions.map((o) => o.value || "").filter(Boolean))}
                  options={userOpts}
                  placeholder="Select users"
                />
              </FormField>
            )}
            {view === "subnet-groups" && (
              <FormField label="Subnets">
                <AwsSubnetMultiselect subnets={subnets} values={selSubIds} onChange={setSelSubIds} />
              </FormField>
            )}
            {view === "snapshots" && (
              <FormField label="Source cluster">
                <Select
                  selectedOption={clOpts.find((o) => o.value === (snapCluster || clusters[0]?.Name)) ?? null}
                  onChange={({ detail }) => setSnapCluster(detail.selectedOption.value || "")}
                  options={clOpts}
                  placeholder="Select cluster"
                />
              </FormField>
            )}
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  const activeCol = view === "clusters" ? cCol : view === "acls" ? aCol : view === "subnet-groups" ? sgCol : snCol;
  const activeCount =
    view === "clusters" ? clusters.length : view === "acls" ? acls.length : view === "subnet-groups" ? sgs.length : snaps.length;
  const activeLoading =
    view === "clusters"
      ? clustersQ.isLoading
      : view === "acls"
        ? aclsQ.isLoading
        : view === "subnet-groups"
          ? sgQ.isLoading
          : snapQ.isLoading;
  const deleteTargetName =
    view === "clusters" ? selCluster?.Name : view === "acls" ? selACL?.Name : view === "subnet-groups" ? selSG?.Name : selSnap?.Name;

  if (view === "acls") {
    return (
      <SpaceBetween size="l">
        <Header
          variant="h1"
          info={<AwsInfoLink service="memorydb" view={view} />}
          actions={
            <SpaceBetween direction="horizontal" size="xs">
              <Button iconName="refresh" ariaLabel="Refresh" onClick={() => void qc.invalidateQueries({ queryKey: ["memorydb"] })} />
              <ButtonDropdown
                disabled={!selACL}
                items={[{ id: "delete", text: "Delete ACL" }]}
                onItemClick={({ detail }) => {
                  if (detail.id === "delete") setDeleteOpen(true);
                }}
              >
                Actions
              </ButtonDropdown>
              <Button variant="primary" onClick={() => setCreateOpen(true)}>
                Create ACL
              </Button>
            </SpaceBetween>
          }
        >
          Amazon MemoryDB
        </Header>
        <Table {...aCol.tableProps} loading={aclsQ.isLoading} header={<Header variant="h2" counter={`(${acls.length})`}>Access control lists (ACLs)</Header>} />
        <Table
          {...uCol.tableProps}
          loading={usersQ.isLoading}
          header={
            <Header
              variant="h2"
              counter={`(${users.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button disabled={uCol.selectedItems.length === 0} onClick={() => setDeleteUserOpen(true)}>
                    Delete user
                  </Button>
                  <Button onClick={() => setUserModalOpen(true)}>Create user</Button>
                </SpaceBetween>
              }
            >
              Users
            </Header>
          }
        />
        <AwsConfirmDeleteModal
          visible={deleteOpen}
          title="Delete ACL"
          resourceType="ACL"
          resourceNames={selACL?.Name ? [selACL.Name] : []}
          loading={busy}
          onDismiss={() => setDeleteOpen(false)}
          onConfirm={() => void handleDelete()}
        />
        <AwsConfirmDeleteModal
          visible={deleteUserOpen}
          title="Delete MemoryDB user"
          resourceType="user"
          resourceNames={uCol.selectedItems[0]?.Name ? [uCol.selectedItems[0].Name] : []}
          loading={busy}
          onDismiss={() => setDeleteUserOpen(false)}
          onConfirm={() => void handleDeleteUser()}
        />
        <Modal
          visible={userModalOpen}
          onDismiss={() => setUserModalOpen(false)}
          header="Create MemoryDB user"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" onClick={() => setUserModalOpen(false)}>Cancel</Button>
                <Button variant="primary" loading={busy} disabled={!newUserName.trim()} onClick={() => void handleCreateUser()}>
                  Create user
                </Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <FormField label="User name">
              <Input value={newUserName} onChange={({ detail }) => setNewUserName(detail.value)} />
            </FormField>
            <FormField label="Access string">
              <Input value={newUserAccess} onChange={({ detail }) => setNewUserAccess(detail.value)} />
            </FormField>
            <FormField label="Password (optional, leave empty for no-password)">
              <Input type="password" value={newUserPass} onChange={({ detail }) => setNewUserPass(detail.value)} />
            </FormField>
          </SpaceBetween>
        </Modal>
      </SpaceBetween>
    );
  }

  return (
    <>
      {clustersQ.error && (
        <Box padding={{ bottom: "s" }}>
          <AccessDeniedAlert error={clustersQ.error} />
        </Box>
      )}
      <Table
        {...(activeCol.tableProps as Record<string, unknown>)}
        items={activeCol.tableProps.items as never[]}
        columnDefinitions={activeCol.tableProps.columnDefinitions as never[]}
        variant="full-page"
        stickyHeader
        loading={activeLoading}
        header={
          <Header
            variant="awsui-h1-sticky"
            counter={`(${activeCount})`}
            info={<AwsInfoLink service="memorydb" view={view} />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh" onClick={() => void qc.invalidateQueries({ queryKey: ["memorydb"] })} />
                <ButtonDropdown
                  disabled={activeCol.selectedItems.length === 0}
                  items={[{ id: "delete", text: "Delete" }]}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteOpen(true);
                  }}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => setCreateOpen(true)}>
                  Create
                </Button>
              </SpaceBetween>
            }
          >
            Amazon MemoryDB
          </Header>
        }
      />
      <AwsConfirmDeleteModal
        visible={deleteOpen}
        title={`Delete MemoryDB ${view === "subnet-groups" ? "subnet group" : view.slice(0, -1)}`}
        resourceType={view === "subnet-groups" ? "subnet group" : view.slice(0, -1)}
        resourceNames={deleteTargetName ? [deleteTargetName] : []}
        loading={busy}
        onDismiss={() => setDeleteOpen(false)}
        onConfirm={() => void handleDelete()}
      />
    </>
  );
}
