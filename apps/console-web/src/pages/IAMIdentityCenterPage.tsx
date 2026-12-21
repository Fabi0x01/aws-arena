import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { fetchAccessPortal, switchRole } from "../api";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface SSOInstance {
  InstanceArn?: string;
  IdentityStoreId?: string;
  Name?: string;
  Status?: string;
}

interface SSOUser {
  UserId?: string;
  UserName?: string;
  DisplayName?: string;
}

interface SSOGroup {
  GroupId?: string;
  DisplayName?: string;
  Description?: string;
}

interface PermissionSet {
  PermissionSetArn?: string;
  Name?: string;
  Description?: string;
  SessionDuration?: string;
  ManagedPolicies?: string[];
}

interface Assignment {
  AccountId?: string;
  PermissionSetArn?: string;
  PrincipalType?: string;
  PrincipalId?: string;
  RoleArn?: string;
}

function assignmentKey(a: Assignment): string {
  return `${a.AccountId || ""}:${a.PermissionSetArn || ""}:${a.PrincipalType || ""}:${a.PrincipalId || ""}`;
}

export function IAMIdentityCenterPage() {
  const { route, activeRegion, navigate, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view || "overview";

  useLayoutContentType("table");

  const instQ = useQuery({
    queryKey: ["sso", "instances"],
    queryFn: () => awsJson<{ Instances?: SSOInstance[] }>("sso", "SWBExternalService", "ListInstances", {}, "1.1", activeRegion),
  });
  const inst = instQ.data?.Instances?.[0];

  const usersQ = useQuery({
    queryKey: ["sso", "users", inst?.IdentityStoreId],
    queryFn: () => awsJson<{ Users?: SSOUser[] }>("identitystore", "AWSIdentityStore", "ListUsers", { IdentityStoreId: inst!.IdentityStoreId }, "1.1", activeRegion),
    enabled: Boolean(inst?.IdentityStoreId),
  });
  const groupsQ = useQuery({
    queryKey: ["sso", "groups", inst?.IdentityStoreId],
    queryFn: () => awsJson<{ Groups?: SSOGroup[] }>("identitystore", "AWSIdentityStore", "ListGroups", { IdentityStoreId: inst!.IdentityStoreId }, "1.1", activeRegion),
    enabled: Boolean(inst?.IdentityStoreId),
  });
  const psQ = useQuery({
    queryKey: ["sso", "permission-sets", inst?.InstanceArn],
    queryFn: async () => {
      const list = await awsJson<{ PermissionSets?: string[] }>("sso", "SWBExternalService", "ListPermissionSets", { InstanceArn: inst!.InstanceArn }, "1.1", activeRegion);
      const details = await Promise.all(
        (list.PermissionSets ?? []).map(async (arn) => {
          const d = await awsJson<{ PermissionSet?: PermissionSet }>("sso", "SWBExternalService", "DescribePermissionSet", { InstanceArn: inst!.InstanceArn, PermissionSetArn: arn }, "1.1", activeRegion);
          return d.PermissionSet ?? { PermissionSetArn: arn, Name: arn };
        }),
      );
      return details;
    },
    enabled: Boolean(inst?.InstanceArn),
  });
  const assignQ = useQuery({
    queryKey: ["sso", "assignments", inst?.InstanceArn],
    queryFn: () => awsJson<{ AccountAssignments?: Assignment[] }>("sso", "SWBExternalService", "ListAccountAssignments", { InstanceArn: inst!.InstanceArn }, "1.1", activeRegion),
    enabled: Boolean(inst?.InstanceArn),
  });
  const portalQ = useQuery({
    queryKey: ["access-portal", "sso-roles"],
    queryFn: () => fetchAccessPortal(),
    retry: false,
  });

  const resolvedRoles = useMemo(() => {
    const map = new Map<string, string>();
    for (const acct of portalQ.data?.accounts ?? []) {
      for (const prof of acct.profiles ?? []) {
        if (prof.permission_set_arn && prof.role_arn) {
          map.set(`${acct.id}::${prof.permission_set_arn}`, prof.role_arn);
        }
      }
    }
    return map;
  }, [portalQ.data?.accounts]);

  const assignmentRoleArn = (a: Assignment): string =>
    a.RoleArn || (a.AccountId && a.PermissionSetArn ? resolvedRoles.get(`${a.AccountId}::${a.PermissionSetArn}`) || "" : "");

  const [createUserOpen, setCreateUserOpen] = useState(false);
  const [userName, setUserName] = useState("");
  const [busy, setBusy] = useState(false);
  const [pbArn, setPbArn] = useState("");
  const [deleteState, setDeleteState] = useState<
    | { kind: "assignments"; items: Assignment[] }
    | { kind: "users"; items: SSOUser[] }
    | { kind: "groups"; items: SSOGroup[] }
    | { kind: "permission-sets"; items: PermissionSet[] }
    | null
  >(null);

  const selectRef = useRef<{
    assign?: (items: readonly Assignment[]) => void;
    user?: (items: readonly SSOUser[]) => void;
    group?: (items: readonly SSOGroup[]) => void;
    ps?: (items: readonly PermissionSet[]) => void;
  }>({});

  const handleEnable = async () => {
    setBusy(true);
    try {
      await awsJson("sso", "SWBExternalService", "CreateInstance", { Name: "arena-sso" }, "1.1", activeRegion);
      notifySuccess("Enabled IAM Identity Center instance");
      qc.invalidateQueries({ queryKey: ["sso"] });
    } catch (e) {
      notifyError("Enable Identity Center failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleCreateUser = async () => {
    if (!inst?.IdentityStoreId) return;
    setBusy(true);
    try {
      await awsJson("identitystore", "AWSIdentityStore", "CreateUser", {
        IdentityStoreId: inst.IdentityStoreId,
        UserName: userName.trim(),
        DisplayName: userName.trim(),
      }, "1.1", activeRegion);
      notifySuccess(`Created SSO user ${userName.trim()}`);
      setCreateUserOpen(false);
      setUserName("");
      qc.invalidateQueries({ queryKey: ["sso"] });
    } catch (e) {
      notifyError("Create user failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleSignInRole = async (roleArn: string) => {
    setBusy(true);
    try {
      await switchRole(roleArn, "sso-user", "", true);
      await qc.invalidateQueries();
      notifySuccess(`Signed in via SSO role ${roleArn}`);
      navigate("home", "home");
    } catch (e) {
      notifyError("SSO sign-in failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const assignColumns = useMemo<AwsColumnDef<Assignment>[]>(
    () => [
      {
        id: "acct",
        header: "Account ID",
        alwaysVisible: true,
        sortValue: (a) => a.AccountId || "",
        cell: (a) => (
          <AwsCopyableValue
            value={a.AccountId}
            copyLabel="Account ID"
            onFollow={() => selectRef.current.assign?.([a])}
          />
        ),
      },
      {
        id: "ps",
        header: "Permission set",
        sortValue: (a) => a.PermissionSetArn?.split("/").pop() || "",
        cell: (a) => a.PermissionSetArn?.split("/").pop() || "—",
      },
      {
        id: "principal",
        header: "Principal",
        sortValue: (a) => `${a.PrincipalType || ""}:${a.PrincipalId || ""}`,
        cell: (a) => (a.PrincipalId ? `${a.PrincipalType || "PRINCIPAL"} / ${a.PrincipalId}` : "—"),
      },
      {
        id: "role",
        header: "Provisioned Role ARN",
        sortValue: (a) => assignmentRoleArn(a),
        cell: (a) => <AwsCopyableValue value={assignmentRoleArn(a)} copyLabel="Role ARN" />,
      },
      {
        id: "actions",
        header: "Sign in",
        cell: (a) => {
          const roleArn = assignmentRoleArn(a);
          return roleArn ? (
            <Button variant="primary" disabled={busy} onClick={() => void handleSignInRole(roleArn)}>
              Sign in via SSO Role
            </Button>
          ) : null;
        },
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [busy, resolvedRoles],
  );

  const userColumns = useMemo<AwsColumnDef<SSOUser>[]>(
    () => [
      {
        id: "name",
        header: "Username",
        alwaysVisible: true,
        sortValue: (u) => u.UserName || "",
        cell: (u) => (
          <Link onFollow={() => selectRef.current.user?.([u])}>
            {u.UserName || "—"}
          </Link>
        ),
      },
      {
        id: "display",
        header: "Display name",
        sortValue: (u) => u.DisplayName || "",
        cell: (u) => u.DisplayName || "—",
      },
      {
        id: "id",
        header: "User ID",
        sortValue: (u) => u.UserId || "",
        cell: (u) => <AwsCopyableValue value={u.UserId} copyLabel="User ID" />,
      },
    ],
    [],
  );

  const groupColumns = useMemo<AwsColumnDef<SSOGroup>[]>(
    () => [
      {
        id: "name",
        header: "Group name",
        alwaysVisible: true,
        sortValue: (g) => g.DisplayName || "",
        cell: (g) => (
          <Link onFollow={() => selectRef.current.group?.([g])}>
            {g.DisplayName || "—"}
          </Link>
        ),
      },
      {
        id: "desc",
        header: "Description",
        sortValue: (g) => g.Description || "",
        cell: (g) => g.Description || "—",
      },
      {
        id: "id",
        header: "Group ID",
        sortValue: (g) => g.GroupId || "",
        cell: (g) => <AwsCopyableValue value={g.GroupId} copyLabel="Group ID" />,
      },
    ],
    [],
  );

  const psColumns = useMemo<AwsColumnDef<PermissionSet>[]>(
    () => [
      {
        id: "name",
        header: "Name",
        alwaysVisible: true,
        sortValue: (p) => p.Name || "",
        cell: (p) => (
          <Link onFollow={() => selectRef.current.ps?.([p])}>
            {p.Name || "—"}
          </Link>
        ),
      },
      {
        id: "desc",
        header: "Description",
        sortValue: (p) => p.Description || "",
        cell: (p) => p.Description || "—",
      },
      {
        id: "session",
        header: "Session duration",
        sortValue: (p) => p.SessionDuration || "",
        cell: (p) => p.SessionDuration || "—",
      },
      {
        id: "arn",
        header: "ARN",
        sortValue: (p) => p.PermissionSetArn || "",
        cell: (p) => <AwsCopyableValue value={p.PermissionSetArn} copyLabel="Permission Set ARN" />,
      },
      {
        id: "policies",
        header: "Managed policies",
        sortValue: (p) => (p.ManagedPolicies ?? []).join(", "),
        cell: (p) => (p.ManagedPolicies ?? []).join(", ") || "—",
      },
    ],
    [],
  );

  const assignCol = useAwsCollection<Assignment>({
    items: assignQ.data?.AccountAssignments ?? [],
    columnDefinitions: assignColumns,
    trackBy: assignmentKey,
    storageKey: "sso.assignments",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter assignments",
    filteringProperties: [
      { key: "accountId", propertyLabel: "Account ID", getValue: (a) => a.AccountId },
      { key: "permissionSet", propertyLabel: "Permission set", getValue: (a) => a.PermissionSetArn?.split("/").pop() },
      { key: "principalType", propertyLabel: "Principal type", getValue: (a) => a.PrincipalType },
      { key: "roleArn", propertyLabel: "Role ARN", getValue: (a) => assignmentRoleArn(a) },
    ],
    resetKey: view,
    stickyHeader: false,
    loading: assignQ.isLoading,
    emptyTitle: "No account assignments",
    emptySubtitle: "No account assignments yet.",
    tableLabel: "Account assignments",
  });

  const usersCol = useAwsCollection<SSOUser>({
    items: usersQ.data?.Users ?? [],
    columnDefinitions: userColumns,
    trackBy: (u) => u.UserId || u.UserName || "",
    storageKey: "sso.users",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter users",
    filteringProperties: [
      { key: "userName", propertyLabel: "UserName", getValue: (u) => u.UserName },
      { key: "displayName", propertyLabel: "DisplayName", getValue: (u) => u.DisplayName },
      { key: "userId", propertyLabel: "UserId", getValue: (u) => u.UserId },
    ],
    resetKey: view,
    stickyHeader: false,
    loading: usersQ.isLoading,
    emptyTitle: "No users",
    emptySubtitle: "No users found.",
    emptyAction: inst ? <Button variant="primary" onClick={() => setCreateUserOpen(true)}>Add user</Button> : undefined,
    tableLabel: "SSO users",
  });

  const groupsCol = useAwsCollection<SSOGroup>({
    items: groupsQ.data?.Groups ?? [],
    columnDefinitions: groupColumns,
    trackBy: (g) => g.GroupId || g.DisplayName || "",
    storageKey: "sso.groups",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter groups",
    filteringProperties: [
      { key: "displayName", propertyLabel: "DisplayName", getValue: (g) => g.DisplayName },
      { key: "description", propertyLabel: "Description", getValue: (g) => g.Description },
      { key: "groupId", propertyLabel: "GroupId", getValue: (g) => g.GroupId },
    ],
    resetKey: view,
    stickyHeader: false,
    loading: groupsQ.isLoading,
    emptyTitle: "No groups",
    emptySubtitle: "No groups found.",
    tableLabel: "SSO groups",
  });

  const psCol = useAwsCollection<PermissionSet>({
    items: psQ.data ?? [],
    columnDefinitions: psColumns,
    trackBy: (p) => p.PermissionSetArn || p.Name || "",
    storageKey: "sso.permission-sets",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter permission sets",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (p) => p.Name },
      { key: "description", propertyLabel: "Description", getValue: (p) => p.Description },
      { key: "arn", propertyLabel: "PermissionSetArn", getValue: (p) => p.PermissionSetArn },
      { key: "sessionDuration", propertyLabel: "SessionDuration", getValue: (p) => p.SessionDuration },
    ],
    resetKey: view,
    stickyHeader: false,
    loading: psQ.isLoading,
    emptyTitle: "No permission sets",
    emptySubtitle: "No permission sets found.",
    tableLabel: "Permission sets",
  });

  selectRef.current = {
    assign: assignCol.setSelectedItems,
    user: usersCol.setSelectedItems,
    group: groupsCol.setSelectedItems,
    ps: psCol.setSelectedItems,
  };

  useEffect(() => {
    if (view === "overview" || view === "accounts") {
      if (assignCol.selectedItems.length !== 1) {
        clearSplitPanel();
        return;
      }
      const a = assignCol.selectedItems[0];
      const roleArn = assignmentRoleArn(a);
      setSplitPanel({
        header: `Assignment: ${a.AccountId || "Account"}`,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs
              columns={2}
              items={[
                { label: "Account ID", value: <AwsCopyableValue value={a.AccountId} copyLabel="Account ID" /> },
                { label: "Permission Set ARN", value: <AwsCopyableValue value={a.PermissionSetArn} copyLabel="Permission Set ARN" /> },
                { label: "Principal Type", value: a.PrincipalType || "—" },
                { label: "Principal ID", value: <AwsCopyableValue value={a.PrincipalId} copyLabel="Principal ID" /> },
                { label: "Resolved Role ARN", value: <AwsCopyableValue value={roleArn} copyLabel="Resolved Role ARN" /> },
              ]}
            />
            {roleArn && (
              <Button variant="primary" disabled={busy} onClick={() => void handleSignInRole(roleArn)}>
                Sign in via SSO Role
              </Button>
            )}
          </SpaceBetween>
        ),
      });
    } else if (view === "users") {
      if (usersCol.selectedItems.length !== 1) {
        clearSplitPanel();
        return;
      }
      const u = usersCol.selectedItems[0];
      setSplitPanel({
        header: `User: ${u.UserName || u.UserId || ""}`,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Username", value: u.UserName || "—" },
              { label: "Display name", value: u.DisplayName || "—" },
              { label: "User ID", value: <AwsCopyableValue value={u.UserId} copyLabel="User ID" /> },
            ]}
          />
        ),
      });
    } else if (view === "groups") {
      if (groupsCol.selectedItems.length !== 1) {
        clearSplitPanel();
        return;
      }
      const g = groupsCol.selectedItems[0];
      setSplitPanel({
        header: `Group: ${g.DisplayName || g.GroupId || ""}`,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Group name", value: g.DisplayName || "—" },
              { label: "Description", value: g.Description || "—" },
              { label: "Group ID", value: <AwsCopyableValue value={g.GroupId} copyLabel="Group ID" /> },
            ]}
          />
        ),
      });
    } else if (view === "permission-sets") {
      if (psCol.selectedItems.length !== 1) {
        clearSplitPanel();
        return;
      }
      const p = psCol.selectedItems[0];
      setSplitPanel({
        header: `Permission set: ${p.Name || ""}`,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs
              columns={2}
              items={[
                { label: "Name", value: p.Name || "—" },
                { label: "Session duration", value: p.SessionDuration || "—" },
                { label: "Description", value: p.Description || "—" },
                { label: "ARN", value: <AwsCopyableValue value={p.PermissionSetArn} copyLabel="Permission Set ARN" /> },
                { label: "Managed policies", value: (p.ManagedPolicies ?? []).join(", ") || "—" },
                { label: "Permissions boundary", value: (p as { PermissionsBoundary?: string }).PermissionsBoundary || "—" },
              ]}
            />
            <SpaceBetween direction="horizontal" size="xs">
              <Input value={pbArn} onChange={({ detail }) => setPbArn(detail.value)} placeholder="arn:aws:iam::aws:policy/ReadOnlyAccess" />
              <Button
                disabled={!pbArn.trim() || !inst?.InstanceArn || busy}
                onClick={async () => {
                  setBusy(true);
                  try {
                    await awsJson("sso", "SWBExternalService", "PutPermissionsBoundaryToPermissionSet", {
                      InstanceArn: inst?.InstanceArn,
                      PermissionSetArn: p.PermissionSetArn,
                      PermissionsBoundary: { ManagedPolicyArn: pbArn.trim() },
                    }, "1.1", activeRegion);
                    notifySuccess("Updated permissions boundary");
                    setPbArn("");
                    await qc.invalidateQueries({ queryKey: ["sso"] });
                  } catch (e) {
                    notifyError("Boundary update failed", e instanceof Error ? e.message : String(e));
                  } finally {
                    setBusy(false);
                  }
                }}
              >
                Set boundary
              </Button>
              <Button
                disabled={!inst?.InstanceArn || busy}
                onClick={async () => {
                  setBusy(true);
                  try {
                    await awsJson("sso", "SWBExternalService", "DeletePermissionsBoundaryFromPermissionSet", {
                      InstanceArn: inst?.InstanceArn,
                      PermissionSetArn: p.PermissionSetArn,
                    }, "1.1", activeRegion);
                    notifySuccess("Removed permissions boundary");
                    await qc.invalidateQueries({ queryKey: ["sso"] });
                  } catch (e) {
                    notifyError("Remove boundary failed", e instanceof Error ? e.message : String(e));
                  } finally {
                    setBusy(false);
                  }
                }}
              >
                Remove boundary
              </Button>
            </SpaceBetween>
          </SpaceBetween>
        ),
      });
    } else {
      clearSplitPanel();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    view,
    assignCol.selectedItems,
    usersCol.selectedItems,
    groupsCol.selectedItems,
    psCol.selectedItems,
    busy,
    pbArn,
    resolvedRoles,
  ]);

  const handleConfirmDelete = async () => {
    if (!deleteState) return;
    setBusy(true);
    try {
      if (deleteState.kind === "assignments" && inst?.InstanceArn) {
        for (const a of deleteState.items) {
          await awsJson(
            "sso",
            "SWBExternalService",
            "DeleteAccountAssignment",
            {
              InstanceArn: inst.InstanceArn,
              TargetId: a.AccountId,
              TargetType: "AWS_ACCOUNT",
              PermissionSetArn: a.PermissionSetArn,
              PrincipalType: a.PrincipalType,
              PrincipalId: a.PrincipalId,
            },
            "1.1",
            activeRegion,
          );
        }
        assignCol.setSelectedItems([]);
        notifySuccess(`Removed ${deleteState.items.length} account assignment(s)`);
      } else if (deleteState.kind === "users" && inst?.IdentityStoreId) {
        for (const u of deleteState.items) {
          await awsJson("identitystore", "AWSIdentityStore", "DeleteUser", { IdentityStoreId: inst.IdentityStoreId, UserId: u.UserId }, "1.1", activeRegion);
        }
        usersCol.setSelectedItems([]);
        notifySuccess(`Deleted ${deleteState.items.length} user(s)`);
      } else if (deleteState.kind === "groups" && inst?.IdentityStoreId) {
        for (const g of deleteState.items) {
          await awsJson("identitystore", "AWSIdentityStore", "DeleteGroup", { IdentityStoreId: inst.IdentityStoreId, GroupId: g.GroupId }, "1.1", activeRegion);
        }
        groupsCol.setSelectedItems([]);
        notifySuccess(`Deleted ${deleteState.items.length} group(s)`);
      } else if (deleteState.kind === "permission-sets" && inst?.InstanceArn) {
        for (const p of deleteState.items) {
          await awsJson("sso-admin", "SWBExternalService", "DeletePermissionSet", { InstanceArn: inst.InstanceArn, PermissionSetArn: p.PermissionSetArn }, "1.1", activeRegion);
        }
        psCol.setSelectedItems([]);
        notifySuccess(`Deleted ${deleteState.items.length} permission set(s)`);
      }
      setDeleteState(null);
      qc.invalidateQueries({ queryKey: ["sso"] });
    } catch (e) {
      notifyError("Delete failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const singleAssignRole =
    assignCol.selectedItems.length === 1 ? assignmentRoleArn(assignCol.selectedItems[0]) : "";

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        info={<AwsInfoLink service="sso" view={view} />}
        description="Manage single sign-on users, groups, permission sets, and multi-account role assignments."
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button onClick={() => navigate("portal", "accounts")}>Open AWS access portal</Button>
            {!inst && <Button variant="primary" loading={busy} onClick={() => void handleEnable()}>Enable</Button>}
            {inst && view === "users" && <Button variant="primary" onClick={() => setCreateUserOpen(true)}>Add user</Button>}
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs">
          <ServiceIcon id="sso" size="sm" />
          <span>IAM Identity Center</span>
        </SpaceBetween>
      </Header>

      {instQ.error && <AccessDeniedAlert error={instQ.error} />}

      {inst && (
        <Container header={<Header variant="h2">Identity Center instance</Header>}>
          <KeyValuePairs
            columns={3}
            items={[
              { label: "Instance ARN", value: <AwsCopyableValue value={inst.InstanceArn} copyLabel="Instance ARN" /> },
              { label: "Identity Store ID", value: <AwsCopyableValue value={inst.IdentityStoreId} copyLabel="Identity Store ID" /> },
              { label: "Status", value: <StatusIndicator type={inst.Status === "ACTIVE" || !inst.Status ? "success" : "info"}>{inst.Status || "ACTIVE"}</StatusIndicator> },
            ]}
          />
        </Container>
      )}

      {(view === "overview" || view === "accounts") && (
        <Table
          {...assignCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h2"
              counter={assignCol.headerCounter}
              info={<AwsInfoLink service="sso" view="accounts" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh assignments" onClick={() => assignQ.refetch()} />
                  <ButtonDropdown
                    disabled={assignCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "signin" && singleAssignRole) {
                        void handleSignInRole(singleAssignRole);
                      } else if (detail.id === "remove") {
                        setDeleteState({ kind: "assignments", items: [...assignCol.selectedItems] });
                      }
                    }}
                    items={[
                      { id: "signin", text: "Sign in via SSO Role", disabled: !singleAssignRole },
                      { id: "remove", text: "Remove assignment", disabled: assignCol.selectedItems.length === 0 },
                    ]}
                  >
                    Actions
                  </ButtonDropdown>
                </SpaceBetween>
              }
            >
              Account assignments
            </Header>
          }
        />
      )}

      {view === "users" && (
        <Table
          {...usersCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h2"
              counter={usersCol.headerCounter}
              info={<AwsInfoLink service="sso" view="users" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh users" onClick={() => usersQ.refetch()} />
                  <ButtonDropdown
                    disabled={usersCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") {
                        setDeleteState({ kind: "users", items: [...usersCol.selectedItems] });
                      }
                    }}
                    items={[{ id: "delete", text: "Delete" }]}
                  >
                    Actions
                  </ButtonDropdown>
                </SpaceBetween>
              }
            >
              Users
            </Header>
          }
        />
      )}

      {view === "groups" && (
        <Table
          {...groupsCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h2"
              counter={groupsCol.headerCounter}
              info={<AwsInfoLink service="sso" view="groups" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh groups" onClick={() => groupsQ.refetch()} />
                  <ButtonDropdown
                    disabled={groupsCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") {
                        setDeleteState({ kind: "groups", items: [...groupsCol.selectedItems] });
                      }
                    }}
                    items={[{ id: "delete", text: "Delete" }]}
                  >
                    Actions
                  </ButtonDropdown>
                </SpaceBetween>
              }
            >
              Groups
            </Header>
          }
        />
      )}

      {view === "permission-sets" && (
        <Table
          {...psCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h2"
              counter={psCol.headerCounter}
              info={<AwsInfoLink service="sso" view="permission-sets" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh permission sets" onClick={() => psQ.refetch()} />
                  <ButtonDropdown
                    disabled={psCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") {
                        setDeleteState({ kind: "permission-sets", items: [...psCol.selectedItems] });
                      }
                    }}
                    items={[{ id: "delete", text: "Delete" }]}
                  >
                    Actions
                  </ButtonDropdown>
                </SpaceBetween>
              }
            >
              Permission sets
            </Header>
          }
        />
      )}

      {createUserOpen && (
        <Modal
          visible
          onDismiss={() => setCreateUserOpen(false)}
          header="Add SSO user"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" onClick={() => setCreateUserOpen(false)}>Cancel</Button>
                <Button variant="primary" loading={busy} disabled={!userName.trim()} onClick={() => void handleCreateUser()}>Create user</Button>
              </SpaceBetween>
            </Box>
          }
        >
          <FormField label="Username">
            <Input value={userName} onChange={({ detail }) => setUserName(detail.value)} placeholder="alice" />
          </FormField>
        </Modal>
      )}

      <AwsConfirmDeleteModal
        visible={deleteState !== null}
        title={
          deleteState?.kind === "assignments"
            ? "Remove account assignment"
            : `Delete ${deleteState?.kind?.replace("-", " ") || "resources"}`
        }
        resourceType={
          deleteState?.kind === "assignments"
            ? "assignment"
            : deleteState?.kind === "users"
              ? "user"
              : deleteState?.kind === "groups"
                ? "group"
                : "permission set"
        }
        resourceNames={
          deleteState?.kind === "assignments"
            ? deleteState.items.map((a) => `${a.AccountId} / ${a.PermissionSetArn?.split("/").pop() || a.PermissionSetArn}`)
            : deleteState?.kind === "users"
              ? deleteState.items.map((u) => u.UserName || u.UserId || "")
              : deleteState?.kind === "groups"
                ? deleteState.items.map((g) => g.DisplayName || g.GroupId || "")
                : deleteState?.kind === "permission-sets"
                  ? deleteState.items.map((p) => p.Name || p.PermissionSetArn || "")
                  : []
        }
        confirmWord="delete"
        confirmLabel={deleteState?.kind === "assignments" ? "Remove" : "Delete"}
        loading={busy}
        onDismiss={() => setDeleteState(null)}
        onConfirm={() => void handleConfirmDelete()}
      />
    </SpaceBetween>
  );
}
