import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import { fetchAccessPortal, switchRole } from "../api";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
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
}

interface PermissionSet {
  PermissionSetArn?: string;
  Name?: string;
  Description?: string;
  ManagedPolicies?: string[];
}

interface Assignment {
  AccountId?: string;
  PermissionSetArn?: string;
  PrincipalType?: string;
  PrincipalId?: string;
  RoleArn?: string;
}

export function IAMIdentityCenterPage() {
  const { route, activeRegion, navigate } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view || "overview";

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

  const resolvedRoles = new Map<string, string>();
  for (const acct of portalQ.data?.accounts ?? []) {
    for (const prof of acct.profiles ?? []) {
      if (prof.permission_set_arn && prof.role_arn) {
        resolvedRoles.set(`${acct.id}::${prof.permission_set_arn}`, prof.role_arn);
      }
    }
  }
  const assignmentRoleArn = (a: Assignment): string =>
    a.RoleArn || (a.AccountId && a.PermissionSetArn ? resolvedRoles.get(`${a.AccountId}::${a.PermissionSetArn}`) || "" : "");

  const [createUserOpen, setCreateUserOpen] = useState(false);
  const [userName, setUserName] = useState("");
  const [busy, setBusy] = useState(false);

  const usersCol = useResourceCollection({ items: usersQ.data?.Users ?? [], filterText: (u) => `${u.UserName || ""} ${u.DisplayName || ""}`, resetKey: view });
  const groupsCol = useResourceCollection({ items: groupsQ.data?.Groups ?? [], filterText: (g) => g.DisplayName || "", resetKey: view });
  const psCol = useResourceCollection({ items: psQ.data ?? [], filterText: (p) => `${p.Name || ""} ${p.PermissionSetArn || ""}`, resetKey: view });
  const assignCol = useResourceCollection({ items: assignQ.data?.AccountAssignments ?? [], filterText: (a) => `${a.AccountId || ""} ${a.PermissionSetArn || ""} ${assignmentRoleArn(a)}`, resetKey: view });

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

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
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
        <Box variant="p" color="text-body-secondary">
          Instance: <strong>{inst.InstanceArn}</strong> · Identity Store: <strong>{inst.IdentityStoreId}</strong>
        </Box>
      )}

      {(view === "overview" || view === "accounts") && (
        <Table
          header={<Header variant="h2">Account assignments</Header>}
          loading={assignQ.isLoading}
          items={assignCol.pageItems}
          trackBy={(a) => `${a.AccountId || ""}:${a.PermissionSetArn || ""}:${a.PrincipalType || ""}:${a.PrincipalId || ""}`}
          filter={assignCol.filterControl("Filter assignments")}
          pagination={assignCol.paginationControl()}
          preferences={assignCol.preferencesControl()}
          empty={<Box textAlign="center" color="text-body-secondary">No account assignments yet.</Box>}
          columnDefinitions={[
            { id: "acct", header: "Account ID", cell: (a) => a.AccountId || "—" },
            { id: "ps", header: "Permission set", cell: (a) => a.PermissionSetArn?.split("/").pop() || "—" },
            { id: "role", header: "Provisioned Role ARN", cell: (a) => assignmentRoleArn(a) || "—" },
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
          ]}
        />
      )}

      {view === "users" && (
        <Table
          header={<Header variant="h2">Users</Header>}
          loading={usersQ.isLoading}
          items={usersCol.pageItems}
          trackBy="UserId"
          filter={usersCol.filterControl("Filter users")}
          pagination={usersCol.paginationControl()}
          preferences={usersCol.preferencesControl()}
          empty={<Box textAlign="center" color="text-body-secondary">No users found.</Box>}
          columnDefinitions={[
            { id: "name", header: "Username", cell: (u) => u.UserName || "—" },
            { id: "display", header: "Display name", cell: (u) => u.DisplayName || "—" },
            { id: "id", header: "User ID", cell: (u) => u.UserId || "—" },
          ]}
        />
      )}

      {view === "groups" && (
        <Table
          header={<Header variant="h2">Groups</Header>}
          loading={groupsQ.isLoading}
          items={groupsCol.pageItems}
          trackBy="GroupId"
          filter={groupsCol.filterControl("Filter groups")}
          pagination={groupsCol.paginationControl()}
          preferences={groupsCol.preferencesControl()}
          empty={<Box textAlign="center" color="text-body-secondary">No groups found.</Box>}
          columnDefinitions={[
            { id: "name", header: "Group name", cell: (g) => g.DisplayName || "—" },
            { id: "id", header: "Group ID", cell: (g) => g.GroupId || "—" },
          ]}
        />
      )}

      {view === "permission-sets" && (
        <Table
          header={<Header variant="h2">Permission sets</Header>}
          loading={psQ.isLoading}
          items={psCol.pageItems}
          trackBy="PermissionSetArn"
          filter={psCol.filterControl("Filter permission sets")}
          pagination={psCol.paginationControl()}
          preferences={psCol.preferencesControl()}
          empty={<Box textAlign="center" color="text-body-secondary">No permission sets found.</Box>}
          columnDefinitions={[
            { id: "name", header: "Name", cell: (p) => p.Name || "—" },
            { id: "arn", header: "ARN", cell: (p) => p.PermissionSetArn || "—" },
            { id: "policies", header: "Managed policies", cell: (p) => (p.ManagedPolicies ?? []).join(", ") || "—" },
          ]}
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
    </SpaceBetween>
  );
}
