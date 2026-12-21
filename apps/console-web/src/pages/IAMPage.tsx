import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Checkbox from "@cloudscape-design/components/checkbox";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import { apiGet } from "../api";
import { awsQuery, extractXmlBlocks, extractXmlFirst, prettyJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { OIDCProvidersView, STSDecoderView, VisualPolicyBuilder, type OIDCPrincipal } from "../components/IAMExtras";
import { ResourceLabel } from "../components/ResourceTable";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface IAMAccessKey {
  access_key_id: string;
  status: string;
  created_at: string;
}

interface IAMPrincipal {
  arn: string;
  account_id: string;
  kind: string;
  name: string;
  trust_policy?: unknown;
  inline_policies?: Record<string, unknown>;
  attached_policies?: string[];
  permissions_boundary?: string;
  groups?: string[];
  roles?: string[];
  access_keys?: IAMAccessKey[];
  tags?: Record<string, string>;
}

interface PolicyVersionItem {
  version_id: string;
  document: unknown;
  is_default: boolean;
  created_at: string;
}

interface PolicyDetailResp {
  policy?: IAMPolicy;
  versions: PolicyVersionItem[];
  entities: { users: IAMPrincipal[]; groups: IAMPrincipal[]; roles: IAMPrincipal[] };
}

interface IAMPolicy {
  arn: string;
  account_id: string;
  name: string;
  document: unknown;
}

interface IAMOverview {
  users: IAMPrincipal[];
  groups: IAMPrincipal[];
  roles: IAMPrincipal[];
  instance_profiles: IAMPrincipal[];
  oidc_providers?: OIDCPrincipal[];
  policies: IAMPolicy[];
  account_summary?: Record<string, number>;
  errors?: Record<string, string>;
}

const TRUST_PRESETS: Record<string, string> = {
  ec2: prettyJson({
    Version: "2012-10-17",
    Statement: [{ Effect: "Allow", Principal: { Service: "ec2.amazonaws.com" }, Action: "sts:AssumeRole" }],
  }),
  lambda: prettyJson({
    Version: "2012-10-17",
    Statement: [{ Effect: "Allow", Principal: { Service: "lambda.amazonaws.com" }, Action: "sts:AssumeRole" }],
  }),
  account: prettyJson({
    Version: "2012-10-17",
    Statement: [{ Effect: "Allow", Principal: { AWS: "*" }, Action: "sts:AssumeRole" }],
  }),
};

const DEFAULT_POLICY_DOC = prettyJson({
  Version: "2012-10-17",
  Statement: [{ Effect: "Allow", Action: ["s3:ListAllMyBuckets"], Resource: "*" }],
});

export function IAMPage() {
  const { route, navigate, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view || "dashboard";

  const { data, isLoading, error, refetch } = useQuery({
    queryKey: ["iam"],
    queryFn: () => apiGet<IAMOverview>("/api/console/iam/overview"),
  });

  const lastDeepLinkRef = useRef<string | null>(null);
  const [busy, setBusy] = useState(false);

  // Bulk delete modal state
  const [credReportModal, setCredReportModal] = useState<{ open: boolean; csv: string; generatedAt: string; loading: boolean }>({
    open: false,
    csv: "",
    generatedAt: "",
    loading: false,
  });
  const [pwPolicyModal, setPwPolicyModal] = useState<{
    open: boolean;
    exists: boolean;
    minLen: string;
    requireSymbols: boolean;
    requireNumbers: boolean;
    requireUpper: boolean;
    requireLower: boolean;
    maxAge: string;
  }>({
    open: false,
    exists: false,
    minLen: "14",
    requireSymbols: true,
    requireNumbers: true,
    requireUpper: true,
    requireLower: true,
    maxAge: "90",
  });

  const openCredentialReport = async () => {
    setCredReportModal({ open: true, csv: "", generatedAt: "", loading: true });
    try {
      await awsQuery("iam", "GenerateCredentialReport", {});
      const xml = await awsQuery("iam", "GetCredentialReport", {});
      const b64 = extractXmlFirst(xml, "Content") || "";
      const ts = extractXmlFirst(xml, "GeneratedTime") || "";
      setCredReportModal({ open: true, csv: b64 ? atob(b64) : "", generatedAt: ts, loading: false });
    } catch (e) {
      setCredReportModal({ open: true, csv: String(e), generatedAt: "", loading: false });
    }
  };

  const openPasswordPolicy = async () => {
    try {
      const xml = await awsQuery("iam", "GetAccountPasswordPolicy", {});
      setPwPolicyModal({
        open: true,
        exists: true,
        minLen: extractXmlFirst(xml, "MinimumPasswordLength") || "8",
        requireSymbols: (extractXmlFirst(xml, "RequireSymbols") || "").toLowerCase() === "true",
        requireNumbers: (extractXmlFirst(xml, "RequireNumbers") || "").toLowerCase() === "true",
        requireUpper: (extractXmlFirst(xml, "RequireUppercaseCharacters") || "").toLowerCase() === "true",
        requireLower: (extractXmlFirst(xml, "RequireLowercaseCharacters") || "").toLowerCase() === "true",
        maxAge: extractXmlFirst(xml, "MaxPasswordAge") || "",
      });
    } catch {
      setPwPolicyModal({
        open: true,
        exists: false,
        minLen: "14",
        requireSymbols: true,
        requireNumbers: true,
        requireUpper: true,
        requireLower: true,
        maxAge: "90",
      });
    }
  };

  const [deleteModal, setDeleteModal] = useState<{
    kind: "user" | "group" | "role" | "policy" | "profile";
    items: Array<{ arn: string; name: string }>;
  } | null>(null);

  useLayoutContentType(
    view === "dashboard" || view === "simulator" || view === "sts" ? "default" : "table",
  );

  // Create modals
  const [createKind, setCreateKind] = useState<null | "user" | "group" | "role" | "policy" | "profile">(null);
  const [formName, setFormName] = useState("");
  const [formDoc, setFormDoc] = useState(DEFAULT_POLICY_DOC);
  const [createdKey, setCreatedKey] = useState<{ user: string; ak: string; sk: string } | null>(null);

  // Inline policy modal / editor
  const [inlineModal, setInlineModal] = useState<{ kind: "user" | "role" | "group"; name: string } | null>(null);
  const [inlineName, setInlineName] = useState("inline-policy");
  const [inlineDoc, setInlineDoc] = useState(DEFAULT_POLICY_DOC);

  // Attach managed policy modal
  const [attachModal, setAttachModal] = useState<{ kind: "user" | "role" | "group"; name: string } | null>(null);
  const [attachPolicyArn, setAttachPolicyArn] = useState("");

  // Tag & Policy Version state
  const [tagKey, setTagKey] = useState("");
  const [tagVal, setTagVal] = useState("");
  const [polVerModal, setPolVerModal] = useState<{ policyArn: string; doc: string; setDefault: boolean } | null>(null);

  // Trust policy modal
  const [trustModal, setTrustModal] = useState<{ roleName: string; doc: string } | null>(null);

  // Boundary modal
  const [boundaryModal, setBoundaryModal] = useState<{ roleName: string; arn: string } | null>(null);

  // Add user to group modal
  const [groupModal, setGroupModal] = useState<{ userName: string; groupName: string } | null>(null);

  // Add role to profile modal
  const [profileRoleModal, setProfileRoleModal] = useState<{ profileName: string; roleName: string } | null>(null);

  // Policy Simulator state
  const [simPrincipal, setSimPrincipal] = useState("");
  const [simActions, setSimActions] = useState("s3:GetObject\ns3:PutObject\nec2:RunInstances");
  const [simResources, setSimResources] = useState("*");
  const [simResults, setSimResults] = useState<Array<{ action: string; resource: string; decision: string }>>([]);

  const users = data?.users ?? [];
  const groups = data?.groups ?? [];
  const roles = data?.roles ?? [];
  const profiles = data?.instance_profiles ?? [];
  const policies = data?.policies ?? [];

  const accountId =
    users[0]?.account_id ||
    roles[0]?.account_id ||
    groups[0]?.account_id ||
    policies[0]?.account_id ||
    "111111111111";

  const selectRef = useRef<{
    user?: (items: readonly IAMPrincipal[]) => void;
    group?: (items: readonly IAMPrincipal[]) => void;
    role?: (items: readonly IAMPrincipal[]) => void;
    policy?: (items: readonly IAMPolicy[]) => void;
    profile?: (items: readonly IAMPrincipal[]) => void;
  }>({});

  const userColumns = useMemo<AwsColumnDef<IAMPrincipal>[]>(
    () => [
      {
        id: "name",
        header: "User name",
        alwaysVisible: true,
        sortValue: (u) => u.name,
        cell: (u) => <Link onFollow={() => selectRef.current.user?.([u])}><ResourceLabel type="user" name={u.name} /></Link>,
      },
      {
        id: "groups",
        header: "Groups",
        sortValue: (u) => u.groups?.length || 0,
        cell: (u) => u.groups?.length || 0,
      },
      {
        id: "policies",
        header: "Policies",
        sortValue: (u) => (u.attached_policies?.length || 0) + Object.keys(u.inline_policies || {}).length,
        cell: (u) => (u.attached_policies?.length || 0) + Object.keys(u.inline_policies || {}).length,
      },
      {
        id: "arn",
        header: "ARN",
        sortValue: (u) => u.arn,
        cell: (u) => <AwsCopyableValue value={u.arn} copyLabel="User ARN" />,
      },
    ],
    [],
  );

  const groupColumns = useMemo<AwsColumnDef<IAMPrincipal>[]>(
    () => [
      {
        id: "name",
        header: "Group name",
        alwaysVisible: true,
        sortValue: (g) => g.name,
        cell: (g) => <Link onFollow={() => selectRef.current.group?.([g])}><ResourceLabel type="group" name={g.name} /></Link>,
      },
      {
        id: "members",
        header: "Users",
        sortValue: (g) => users.filter((u) => (u.groups || []).includes(g.arn)).length,
        cell: (g) => users.filter((u) => (u.groups || []).includes(g.arn)).length,
      },
      {
        id: "arn",
        header: "ARN",
        sortValue: (g) => g.arn,
        cell: (g) => <AwsCopyableValue value={g.arn} copyLabel="Group ARN" />,
      },
    ],
    [users],
  );

  const roleColumns = useMemo<AwsColumnDef<IAMPrincipal>[]>(
    () => [
      {
        id: "name",
        header: "Role name",
        alwaysVisible: true,
        sortValue: (r) => r.name,
        cell: (r) => <Link onFollow={() => selectRef.current.role?.([r])}><ResourceLabel type="role" name={r.name} /></Link>,
      },
      {
        id: "boundary",
        header: "Permissions boundary",
        sortValue: (r) => (r.permissions_boundary ? r.permissions_boundary.split("/").pop() || "" : ""),
        cell: (r) => (r.permissions_boundary ? r.permissions_boundary.split("/").pop() : "—"),
      },
      {
        id: "policies",
        header: "Policies",
        sortValue: (r) => (r.attached_policies?.length || 0) + Object.keys(r.inline_policies || {}).length,
        cell: (r) => (r.attached_policies?.length || 0) + Object.keys(r.inline_policies || {}).length,
      },
      {
        id: "arn",
        header: "ARN",
        sortValue: (r) => r.arn,
        cell: (r) => <AwsCopyableValue value={r.arn} copyLabel="Role ARN" />,
      },
    ],
    [],
  );

  const policyType = (p: IAMPolicy) => (p.arn.includes("::aws:policy/") ? "AWS managed" : "Customer managed");

  const policyColumns = useMemo<AwsColumnDef<IAMPolicy>[]>(
    () => [
      {
        id: "name",
        header: "Policy name",
        alwaysVisible: true,
        sortValue: (p) => p.name,
        cell: (p) => <Link onFollow={() => selectRef.current.policy?.([p])}><ResourceLabel type="policy" name={p.name} /></Link>,
      },
      {
        id: "type",
        header: "Type",
        sortValue: (p) => policyType(p),
        cell: (p) => policyType(p),
      },
      {
        id: "arn",
        header: "ARN",
        sortValue: (p) => p.arn,
        cell: (p) => <AwsCopyableValue value={p.arn} copyLabel="Policy ARN" />,
      },
    ],
    [],
  );

  const profileColumns = useMemo<AwsColumnDef<IAMPrincipal>[]>(
    () => [
      {
        id: "name",
        header: "Profile name",
        alwaysVisible: true,
        sortValue: (p) => p.name,
        cell: (p) => <Link onFollow={() => selectRef.current.profile?.([p])}><ResourceLabel type="instance-profile" name={p.name} /></Link>,
      },
      {
        id: "roles",
        header: "Attached roles",
        sortValue: (p) => (p.roles || []).map((r) => r.split("/").pop()).join(", "),
        cell: (p) => (p.roles || []).map((r) => r.split("/").pop()).join(", ") || "—",
      },
      {
        id: "arn",
        header: "ARN",
        sortValue: (p) => p.arn,
        cell: (p) => <AwsCopyableValue value={p.arn} copyLabel="Instance profile ARN" />,
      },
    ],
    [],
  );

  const usersCol = useAwsCollection<IAMPrincipal>({
    items: users,
    columnDefinitions: userColumns,
    trackBy: (u) => u.arn,
    storageKey: "iam.users",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Find users",
    filteringProperties: [
      { key: "name", propertyLabel: "User name", getValue: (u) => u.name },
      { key: "arn", propertyLabel: "ARN", getValue: (u) => u.arn },
      { key: "groups", propertyLabel: "Groups count", getValue: (u) => u.groups?.length || 0 },
    ],
    extractTags: (u) => u.tags,
    initialPageSize: 10,
    stickyHeader: false,
    loading: isLoading,
    emptyTitle: "No users",
    emptySubtitle: "No IAM users yet.",
    emptyAction: <Button variant="primary" onClick={() => { setFormName(""); setCreateKind("user"); }}>Create user</Button>,
    tableLabel: "IAM users",
  });

  const groupsCol = useAwsCollection<IAMPrincipal>({
    items: groups,
    columnDefinitions: groupColumns,
    trackBy: (g) => g.arn,
    storageKey: "iam.groups",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Find user groups",
    filteringProperties: [
      { key: "name", propertyLabel: "Group name", getValue: (g) => g.name },
      { key: "arn", propertyLabel: "ARN", getValue: (g) => g.arn },
    ],
    initialPageSize: 10,
    stickyHeader: false,
    loading: isLoading,
    emptyTitle: "No user groups",
    emptySubtitle: "No user groups yet.",
    emptyAction: <Button variant="primary" onClick={() => { setFormName(""); setCreateKind("group"); }}>Create group</Button>,
    tableLabel: "User groups",
  });

  const rolesCol = useAwsCollection<IAMPrincipal>({
    items: roles,
    columnDefinitions: roleColumns,
    trackBy: (r) => r.arn,
    storageKey: "iam.roles",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Find roles",
    filteringProperties: [
      { key: "name", propertyLabel: "Role name", getValue: (r) => r.name },
      { key: "arn", propertyLabel: "ARN", getValue: (r) => r.arn },
      { key: "boundary", propertyLabel: "Permissions boundary", getValue: (r) => r.permissions_boundary?.split("/").pop() || "None" },
    ],
    extractTags: (r) => r.tags,
    initialPageSize: 10,
    stickyHeader: false,
    loading: isLoading,
    emptyTitle: "No roles",
    emptySubtitle: "No IAM roles yet.",
    emptyAction: <Button variant="primary" onClick={() => { setFormName(""); setFormDoc(TRUST_PRESETS.ec2); setCreateKind("role"); }}>Create role</Button>,
    tableLabel: "IAM roles",
  });

  const policiesCol = useAwsCollection<IAMPolicy>({
    items: policies,
    columnDefinitions: policyColumns,
    trackBy: (p) => p.arn,
    storageKey: "iam.policies",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Find policies",
    filteringProperties: [
      { key: "name", propertyLabel: "Policy name", getValue: (p) => p.name },
      { key: "type", propertyLabel: "Type", getValue: (p) => policyType(p) },
      { key: "arn", propertyLabel: "ARN", getValue: (p) => p.arn },
    ],
    initialPageSize: 10,
    stickyHeader: false,
    loading: isLoading,
    emptyTitle: "No policies",
    emptySubtitle: "No customer managed policies yet.",
    emptyAction: <Button variant="primary" onClick={() => { setFormName(""); setFormDoc(DEFAULT_POLICY_DOC); setCreateKind("policy"); }}>Create policy</Button>,
    tableLabel: "IAM policies",
  });

  const profilesCol = useAwsCollection<IAMPrincipal>({
    items: profiles,
    columnDefinitions: profileColumns,
    trackBy: (p) => p.arn,
    storageKey: "iam.instance-profiles",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Find instance profiles",
    filteringProperties: [
      { key: "name", propertyLabel: "Profile name", getValue: (p) => p.name },
      { key: "arn", propertyLabel: "ARN", getValue: (p) => p.arn },
      { key: "roles", propertyLabel: "Attached role", getValue: (p) => (p.roles || []).map((r) => r.split("/").pop() || r) },
    ],
    initialPageSize: 10,
    stickyHeader: false,
    loading: isLoading,
    emptyTitle: "No instance profiles",
    emptySubtitle: "No instance profiles yet.",
    emptyAction: <Button variant="primary" onClick={() => { setFormName(""); setCreateKind("profile"); }}>Create instance profile</Button>,
    tableLabel: "Instance profiles",
  });

  selectRef.current = {
    user: usersCol.setSelectedItems,
    group: groupsCol.setSelectedItems,
    role: rolesCol.setSelectedItems,
    policy: policiesCol.setSelectedItems,
    profile: profilesCol.setSelectedItems,
  };

  const selectedArn =
    view === "users"
      ? (usersCol.selectedItems.length === 1 ? usersCol.selectedItems[0].arn : null)
      : view === "groups"
        ? (groupsCol.selectedItems.length === 1 ? groupsCol.selectedItems[0].arn : null)
        : view === "roles"
          ? (rolesCol.selectedItems.length === 1 ? rolesCol.selectedItems[0].arn : null)
          : view === "policies"
            ? (policiesCol.selectedItems.length === 1 ? policiesCol.selectedItems[0].arn : null)
            : view === "instance-profiles"
              ? (profilesCol.selectedItems.length === 1 ? profilesCol.selectedItems[0].arn : null)
              : null;

  const polDetailQ = useQuery({
    queryKey: ["iam-policy-detail", selectedArn],
    queryFn: () => apiGet<PolicyDetailResp>(`/api/console/iam/policy/detail?arn=${encodeURIComponent(selectedArn!)}`),
    enabled: view === "policies" && Boolean(selectedArn && selectedArn.includes(":policy/")),
  });

  const allPrincipals = useMemo(() => [...roles, ...users], [roles, users]);

  const refresh = () => {
    qc.invalidateQueries({ queryKey: ["iam"] });
    qc.invalidateQueries({ queryKey: ["iam-policy-detail"] });
    qc.invalidateQueries({ queryKey: ["home-counts"] });
  };

  const runAction = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      refresh();
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  // Clear selection when switching sub-views
  useEffect(() => {
    setTagKey("");
    setTagVal("");
    clearSplitPanel();
    usersCol.setSelectedItems([]);
    groupsCol.setSelectedItems([]);
    rolesCol.setSelectedItems([]);
    policiesCol.setSelectedItems([]);
    profilesCol.setSelectedItems([]);
    usersCol.clearFilters();
    groupsCol.clearFilters();
    rolesCol.clearFilters();
    policiesCol.clearFilters();
    profilesCol.clearFilters();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, clearSplitPanel]);

  useEffect(() => {
    const rid = route.resourceId;
    if (!rid) {
      lastDeepLinkRef.current = null;
      return;
    }
    const key = `${view}:${rid}`;
    if (lastDeepLinkRef.current === key) return;
    if (view === "users") {
      const m = users.find((x) => x.arn === rid || x.name === rid);
      if (m) { lastDeepLinkRef.current = key; usersCol.setSelectedItems([m]); }
    } else if (view === "groups") {
      const m = groups.find((x) => x.arn === rid || x.name === rid);
      if (m) { lastDeepLinkRef.current = key; groupsCol.setSelectedItems([m]); }
    } else if (view === "roles") {
      const m = roles.find((x) => x.arn === rid || x.name === rid);
      if (m) { lastDeepLinkRef.current = key; rolesCol.setSelectedItems([m]); }
    } else if (view === "policies") {
      const m = policies.find((x) => x.arn === rid || x.name === rid);
      if (m) { lastDeepLinkRef.current = key; policiesCol.setSelectedItems([m]); }
    } else if (view === "instance-profiles") {
      const m = profiles.find((x) => x.arn === rid || x.name === rid);
      if (m) { lastDeepLinkRef.current = key; profilesCol.setSelectedItems([m]); }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [route.resourceId, view, users, groups, roles, policies, profiles]);

  useEffect(() => {
    setTagKey("");
    setTagVal("");
  }, [selectedArn]);

  // Populate bottom SplitPanel for selected resource
  useEffect(() => {
    if (!selectedArn) {
      clearSplitPanel();
      return;
    }
    if (view === "roles") {
      const r = roles.find((x) => x.arn === selectedArn);
      if (!r) { clearSplitPanel(); return; }
      setSplitPanel({
        header: `Role: ${r.name}`,
        content: (
          <Tabs
            tabs={[
              {
                id: "perms",
                label: "Permissions",
                content: (
                  <SpaceBetween size="m">
                    <KeyValuePairs
                      columns={2}
                      items={[
                        { label: "ARN", value: <CopyToClipboard textToCopy={r.arn} copyButtonText={r.arn} copySuccessText="Copied" copyErrorText="Failed" variant="inline" /> },
                        {
                          label: "Permissions boundary",
                          value: (
                            <SpaceBetween direction="horizontal" size="xs">
                              <span>{r.permissions_boundary || "None"}</span>
                              <Button onClick={() => setBoundaryModal({ roleName: r.name, arn: r.permissions_boundary || "" })}>
                                Set boundary
                              </Button>
                              {r.permissions_boundary && (
                                <Button
                                  onClick={() =>
                                    runAction("Removed permissions boundary", () =>
                                      awsQuery("iam", "DeleteRolePermissionsBoundary", { RoleName: r.name }),
                                    )
                                  }
                                >
                                  Remove
                                </Button>
                              )}
                            </SpaceBetween>
                          ),
                        },
                      ]}
                    />
                    <SpaceBetween direction="horizontal" size="xs">
                      <Button onClick={() => { setAttachPolicyArn(policies[0]?.arn || ""); setAttachModal({ kind: "role", name: r.name }); }}>
                        Attach managed policy
                      </Button>
                      <Button onClick={() => { setInlineName("inline-policy"); setInlineDoc(DEFAULT_POLICY_DOC); setInlineModal({ kind: "role", name: r.name }); }}>
                        Add inline policy
                      </Button>
                    </SpaceBetween>
                    <Header variant="h3">Attached managed policies ({r.attached_policies?.length || 0})</Header>
                    {(r.attached_policies || []).length === 0 ? (
                      <Box color="text-body-secondary">No managed policies attached.</Box>
                    ) : (
                      (r.attached_policies || []).map((pArn) => (
                        <div key={pArn} style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
                          <span className="aws-mono">{pArn}</span>
                          <Button
                            onClick={() =>
                              runAction("Detached role policy", () =>
                                awsQuery("iam", "DetachRolePolicy", { RoleName: r.name, PolicyArn: pArn }),
                              )
                            }
                          >
                            Detach
                          </Button>
                        </div>
                      ))
                    )}
                    <Header variant="h3">Inline policies ({Object.keys(r.inline_policies || {}).length})</Header>
                    {Object.entries(r.inline_policies || {}).map(([pName, doc]) => (
                      <Container
                        key={pName}
                        header={
                          <Header
                            variant="h3"
                            actions={
                              <Button
                                onClick={() =>
                                  runAction("Deleted inline policy", () =>
                                    awsQuery("iam", "DeleteRolePolicy", { RoleName: r.name, PolicyName: pName }),
                                  )
                                }
                              >
                                Delete
                              </Button>
                            }
                          >
                            {pName}
                          </Header>
                        }
                      >
                        <pre className="aws-mono" style={{ margin: 0, fontSize: 12, overflowX: "auto" }}>{prettyJson(doc)}</pre>
                      </Container>
                    ))}
                  </SpaceBetween>
                ),
              },
              {
                id: "trust",
                label: "Trust relationships",
                content: (
                  <SpaceBetween size="s">
                    <Button
                      onClick={() => setTrustModal({ roleName: r.name, doc: prettyJson(r.trust_policy || {}) })}
                    >
                      Edit trust policy
                    </Button>
                    <pre className="aws-mono" style={{ margin: 0, fontSize: 12, overflowX: "auto" }}>
                      {prettyJson(r.trust_policy || {})}
                    </pre>
                  </SpaceBetween>
                ),
              },
              {
                id: "tags",
                label: `Tags (${Object.keys(r.tags || {}).length})`,
                content: (
                  <SpaceBetween size="s">
                    <SpaceBetween direction="horizontal" size="xs">
                      <Input value={tagKey} onChange={({ detail }) => setTagKey(detail.value)} placeholder="Key" />
                      <Input value={tagVal} onChange={({ detail }) => setTagVal(detail.value)} placeholder="Value" />
                      <Button
                        disabled={!tagKey.trim() || busy}
                        onClick={() =>
                          runAction("Tagged role", async () => {
                            await awsQuery("iam", "TagRole", { RoleName: r.name, "Tags.member.1.Key": tagKey.trim(), "Tags.member.1.Value": tagVal });
                            setTagKey("");
                            setTagVal("");
                          })
                        }
                      >
                        Add tag
                      </Button>
                    </SpaceBetween>
                    <Table
                      variant="embedded"
                      items={Object.entries(r.tags || {}).map(([k, v]) => ({ k, v }))}
                      columnDefinitions={[
                        { id: "k", header: "Key", cell: (t) => <span className="aws-mono">{t.k}</span> },
                        { id: "v", header: "Value", cell: (t) => t.v },
                        { id: "rm", header: "Action", cell: (t) => <Button variant="inline-link" onClick={() => runAction("Removed tag", () => awsQuery("iam", "UntagRole", { RoleName: r.name, "TagKeys.member.1": t.k }))}>Remove</Button> },
                      ]}
                      empty={<Box>No tags.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
            ]}
          />
        ),
      });
    } else if (view === "users") {
      const u = users.find((x) => x.arn === selectedArn);
      if (!u) { clearSplitPanel(); return; }
      setSplitPanel({
        header: `User: ${u.name}`,
        content: (
          <Tabs
            tabs={[
              {
                id: "perms",
                label: "Permissions",
                content: (
                  <SpaceBetween size="m">
                    <SpaceBetween direction="horizontal" size="xs">
                      <Button onClick={() => { setAttachPolicyArn(policies[0]?.arn || ""); setAttachModal({ kind: "user", name: u.name }); }}>
                        Attach managed policy
                      </Button>
                      <Button onClick={() => { setInlineName("inline-policy"); setInlineDoc(DEFAULT_POLICY_DOC); setInlineModal({ kind: "user", name: u.name }); }}>
                        Add inline policy
                      </Button>
                    </SpaceBetween>
                    <Header variant="h3">Attached policies</Header>
                    {(u.attached_policies || []).map((pArn) => (
                      <div key={pArn} style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
                        <span className="aws-mono">{pArn}</span>
                        <Button
                          onClick={() =>
                            runAction("Detached user policy", () =>
                              awsQuery("iam", "DetachUserPolicy", { UserName: u.name, PolicyArn: pArn }),
                            )
                          }
                        >
                          Detach
                        </Button>
                      </div>
                    ))}
                    <Header variant="h3">Inline policies</Header>
                    {Object.entries(u.inline_policies || {}).map(([pName, doc]) => (
                      <Container
                        key={pName}
                        header={
                          <Header
                            variant="h3"
                            actions={
                              <Button
                                onClick={() =>
                                  runAction("Deleted user inline policy", () =>
                                    awsQuery("iam", "DeleteUserPolicy", { UserName: u.name, PolicyName: pName }),
                                  )
                                }
                              >
                                Delete
                              </Button>
                            }
                          >
                            {pName}
                          </Header>
                        }
                      >
                        <pre className="aws-mono" style={{ margin: 0, fontSize: 12 }}>{prettyJson(doc)}</pre>
                      </Container>
                    ))}
                  </SpaceBetween>
                ),
              },
              {
                id: "groups",
                label: "Groups",
                content: (
                  <SpaceBetween size="s">
                    <Button onClick={() => setGroupModal({ userName: u.name, groupName: groups[0]?.name || "" })}>
                      Add to group
                    </Button>
                    {(u.groups || []).map((gArn) => {
                      const gName = gArn.split("/").pop() || gArn;
                      return (
                        <div key={gArn} style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
                          <span className="aws-mono">{gArn}</span>
                          <Button
                            onClick={() =>
                              runAction("Removed user from group", () =>
                                awsQuery("iam", "RemoveUserFromGroup", { UserName: u.name, GroupName: gName }),
                              )
                            }
                          >
                            Remove
                          </Button>
                        </div>
                      );
                    })}
                  </SpaceBetween>
                ),
              },
              {
                id: "creds",
                label: "Security credentials",
                content: (
                  <SpaceBetween size="m">
                    <KeyValuePairs
                      columns={1}
                      items={[{ label: "ARN", value: <AwsCopyableValue value={u.arn} copyLabel="User ARN" /> }]}
                    />
                    <Button
                      variant="primary"
                      onClick={async () => {
                        try {
                          const xml = await awsQuery("iam", "CreateAccessKey", { UserName: u.name });
                          setCreatedKey({
                            user: u.name,
                            ak: extractXmlFirst(xml, "AccessKeyId"),
                            sk: extractXmlFirst(xml, "SecretAccessKey"),
                          });
                          notifySuccess(`Created access key for ${u.name}`);
                          refresh();
                        } catch (e) {
                          notifyError("CreateAccessKey failed", e instanceof Error ? e.message : String(e));
                        }
                      }}
                    >
                      Create access key
                    </Button>
                    <Table
                      variant="embedded"
                      items={u.access_keys ?? []}
                      columnDefinitions={[
                        { id: "ak", header: "Access key ID", cell: (k) => <span className="aws-mono">{k.access_key_id}</span> },
                        { id: "st", header: "Status", cell: (k) => <Badge color={k.status === "Active" ? "green" : "grey"}>{k.status}</Badge> },
                        { id: "dt", header: "Created", cell: (k) => k.created_at || "—" },
                        {
                          id: "act",
                          header: "Actions",
                          cell: (k) => (
                            <SpaceBetween direction="horizontal" size="xs">
                              <Button
                                variant="inline-link"
                                onClick={() =>
                                  runAction(k.status === "Active" ? "Deactivated access key" : "Activated access key", () =>
                                    awsQuery("iam", "UpdateAccessKey", {
                                      UserName: u.name,
                                      AccessKeyId: k.access_key_id,
                                      Status: k.status === "Active" ? "Inactive" : "Active",
                                    }),
                                  )
                                }
                              >
                                {k.status === "Active" ? "Deactivate" : "Activate"}
                              </Button>
                              <Button
                                variant="inline-link"
                                onClick={() =>
                                  runAction("Deleted access key", () =>
                                    awsQuery("iam", "DeleteAccessKey", { UserName: u.name, AccessKeyId: k.access_key_id }),
                                  )
                                }
                              >
                                Delete
                              </Button>
                            </SpaceBetween>
                          ),
                        },
                      ]}
                      empty={<Box>No access keys for this user.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
              {
                id: "tags",
                label: `Tags (${Object.keys(u.tags || {}).length})`,
                content: (
                  <SpaceBetween size="s">
                    <SpaceBetween direction="horizontal" size="xs">
                      <Input value={tagKey} onChange={({ detail }) => setTagKey(detail.value)} placeholder="Key" />
                      <Input value={tagVal} onChange={({ detail }) => setTagVal(detail.value)} placeholder="Value" />
                      <Button
                        disabled={!tagKey.trim() || busy}
                        onClick={() =>
                          runAction("Tagged user", async () => {
                            await awsQuery("iam", "TagUser", { UserName: u.name, "Tags.member.1.Key": tagKey.trim(), "Tags.member.1.Value": tagVal });
                            setTagKey("");
                            setTagVal("");
                          })
                        }
                      >
                        Add tag
                      </Button>
                    </SpaceBetween>
                    <Table
                      variant="embedded"
                      items={Object.entries(u.tags || {}).map(([k, v]) => ({ k, v }))}
                      columnDefinitions={[
                        { id: "k", header: "Key", cell: (t) => <span className="aws-mono">{t.k}</span> },
                        { id: "v", header: "Value", cell: (t) => t.v },
                        { id: "rm", header: "Action", cell: (t) => <Button variant="inline-link" onClick={() => runAction("Removed tag", () => awsQuery("iam", "UntagUser", { UserName: u.name, "TagKeys.member.1": t.k }))}>Remove</Button> },
                      ]}
                      empty={<Box>No tags.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
            ]}
          />
        ),
      });
    } else if (view === "policies") {
      const p = policies.find((x) => x.arn === selectedArn);
      if (!p) { clearSplitPanel(); return; }
      const versions = polDetailQ.data?.versions ?? [];
      const entities = polDetailQ.data?.entities ?? { users: [], groups: [], roles: [] };
      const entityCount = entities.users.length + entities.groups.length + entities.roles.length;
      setSplitPanel({
        header: `Policy: ${p.name}`,
        content: (
          <Tabs
            tabs={[
              {
                id: "doc",
                label: "Permissions",
                content: (
                  <SpaceBetween size="s">
                    <KeyValuePairs columns={2} items={[
                      { label: "ARN", value: <AwsCopyableValue value={p.arn} copyLabel="Policy ARN" /> },
                      { label: "Type", value: policyType(p) },
                    ]} />
                    <pre className="aws-mono" style={{ margin: 0, fontSize: 12, overflowX: "auto" }}>{prettyJson(p.document)}</pre>
                  </SpaceBetween>
                ),
              },
              {
                id: "versions",
                label: `Policy versions (${versions.length})`,
                content: (
                  <SpaceBetween size="s">
                    <Button
                      variant="primary"
                      onClick={() => setPolVerModal({ policyArn: p.arn, doc: prettyJson(p.document), setDefault: true })}
                    >
                      Create new version
                    </Button>
                    <Table
                      variant="embedded"
                      items={versions}
                      columnDefinitions={[
                        { id: "vid", header: "Version", cell: (v) => <SpaceBetween direction="horizontal" size="xs"><span className="aws-mono">{v.version_id}</span>{v.is_default && <Badge color="green">Default</Badge>}</SpaceBetween> },
                        { id: "dt", header: "Created", cell: (v) => v.created_at || "—" },
                        {
                          id: "act",
                          header: "Actions",
                          cell: (v) => (
                            <SpaceBetween direction="horizontal" size="xs">
                              <Button
                                disabled={v.is_default || busy}
                                onClick={() => runAction(`Set ${v.version_id} as default`, () => awsQuery("iam", "SetDefaultPolicyVersion", { PolicyArn: p.arn, VersionId: v.version_id }))}
                              >
                                Set default
                              </Button>
                              <Button
                                disabled={v.is_default || busy}
                                onClick={() => runAction(`Deleted ${v.version_id}`, () => awsQuery("iam", "DeletePolicyVersion", { PolicyArn: p.arn, VersionId: v.version_id }))}
                              >
                                Delete
                              </Button>
                            </SpaceBetween>
                          ),
                        },
                      ]}
                      empty={
                        <Box>
                          {polDetailQ.isError
                            ? `Failed to load versions: ${polDetailQ.error instanceof Error ? polDetailQ.error.message : String(polDetailQ.error)}`
                            : polDetailQ.isLoading
                              ? "Loading versions..."
                              : "No policy versions found."}
                        </Box>
                      }
                    />
                  </SpaceBetween>
                ),
              },
              {
                id: "entities",
                label: `Entities attached (${entityCount})`,
                content: (
                  <SpaceBetween size="s">
                    {entityCount === 0 ? (
                      <Box color="text-body-secondary">Not attached to any users, groups, or roles.</Box>
                    ) : (
                      <>
                        {entities.users.length > 0 && <Box><strong>Users:</strong> {entities.users.map((x) => x.name).join(", ")}</Box>}
                        {entities.groups.length > 0 && <Box><strong>Groups:</strong> {entities.groups.map((x) => x.name).join(", ")}</Box>}
                        {entities.roles.length > 0 && <Box><strong>Roles:</strong> {entities.roles.map((x) => x.name).join(", ")}</Box>}
                      </>
                    )}
                  </SpaceBetween>
                ),
              },
            ]}
          />
        ),
      });
    } else if (view === "instance-profiles") {
      const ip = profiles.find((x) => x.arn === selectedArn);
      if (!ip) { clearSplitPanel(); return; }
      setSplitPanel({
        header: `Instance profile: ${ip.name}`,
        content: (
          <SpaceBetween size="s">
            <Button onClick={() => setProfileRoleModal({ profileName: ip.name, roleName: roles[0]?.name || "" })}>
              Add role
            </Button>
            {(ip.roles || []).map((rArn) => {
              const rName = rArn.split("/").pop() || rArn;
              return (
                <div key={rArn} style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
                  <span className="aws-mono">{rArn}</span>
                  <Button
                    onClick={() =>
                      runAction("Removed role from profile", () =>
                        awsQuery("iam", "RemoveRoleFromInstanceProfile", { InstanceProfileName: ip.name, RoleName: rName }),
                      )
                    }
                  >
                    Remove
                  </Button>
                </div>
              );
            })}
          </SpaceBetween>
        ),
      });
    } else if (view === "groups") {
      const g = groups.find((x) => x.arn === selectedArn);
      if (!g) { clearSplitPanel(); return; }
      const members = users.filter((u) => (u.groups || []).includes(g.arn));
      setSplitPanel({
        header: `Group: ${g.name}`,
        content: (
          <Tabs
            tabs={[
              {
                id: "users",
                label: `Users (${members.length})`,
                content: (
                  <SpaceBetween size="s">
                    {members.length === 0 && <Box color="text-body-secondary">No users in this group.</Box>}
                    {members.map((m) => (
                      <div key={m.arn} style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
                        <span>{m.name}</span>
                        <Button
                          onClick={() =>
                            runAction("Removed user from group", () =>
                              awsQuery("iam", "RemoveUserFromGroup", { UserName: m.name, GroupName: g.name }),
                            )
                          }
                        >
                          Remove
                        </Button>
                      </div>
                    ))}
                  </SpaceBetween>
                ),
              },
              {
                id: "perms",
                label: "Permissions",
                content: (
                  <SpaceBetween size="m">
                    <SpaceBetween direction="horizontal" size="xs">
                      <Button onClick={() => { setAttachPolicyArn(policies[0]?.arn || ""); setAttachModal({ kind: "group", name: g.name }); }}>
                        Attach managed policy
                      </Button>
                      <Button onClick={() => { setInlineName("inline-policy"); setInlineDoc(DEFAULT_POLICY_DOC); setInlineModal({ kind: "group", name: g.name }); }}>
                        Add inline policy
                      </Button>
                    </SpaceBetween>
                    <Header variant="h3">Attached managed policies ({g.attached_policies?.length || 0})</Header>
                    {(g.attached_policies || []).map((pArn) => (
                      <div key={pArn} style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
                        <span className="aws-mono">{pArn}</span>
                        <Button onClick={() => runAction("Detached group policy", () => awsQuery("iam", "DetachGroupPolicy", { GroupName: g.name, PolicyArn: pArn }))}>
                          Detach
                        </Button>
                      </div>
                    ))}
                    <Header variant="h3">Inline policies ({Object.keys(g.inline_policies || {}).length})</Header>
                    {Object.entries(g.inline_policies || {}).map(([pName, doc]) => (
                      <Container
                        key={pName}
                        header={
                          <Header
                            variant="h3"
                            actions={
                              <Button onClick={() => runAction("Deleted group inline policy", () => awsQuery("iam", "DeleteGroupPolicy", { GroupName: g.name, PolicyName: pName }))}>
                                Delete
                              </Button>
                            }
                          >
                            {pName}
                          </Header>
                        }
                      >
                        <pre className="aws-mono" style={{ margin: 0, fontSize: 12 }}>{prettyJson(doc)}</pre>
                      </Container>
                    ))}
                  </SpaceBetween>
                ),
              },
            ]}
          />
        ),
      });
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedArn, view, data, polDetailQ.data, polDetailQ.isLoading, polDetailQ.isError, polDetailQ.error, tagKey, tagVal, busy]);

  const handleCreateSubmit = async () => {
    const name = formName.trim();
    if (!name || !createKind) return;
    await runAction(`Created ${createKind} ${name}`, async () => {
      if (createKind === "user") {
        await awsQuery("iam", "CreateUser", { UserName: name });
      } else if (createKind === "group") {
        await awsQuery("iam", "CreateGroup", { GroupName: name });
      } else if (createKind === "role") {
        JSON.parse(formDoc);
        await awsQuery("iam", "CreateRole", { RoleName: name, AssumeRolePolicyDocument: formDoc });
      } else if (createKind === "policy") {
        JSON.parse(formDoc);
        await awsQuery("iam", "CreatePolicy", { PolicyName: name, PolicyDocument: formDoc });
      } else if (createKind === "profile") {
        await awsQuery("iam", "CreateInstanceProfile", { InstanceProfileName: name });
      }
      setCreateKind(null);
      setFormName("");
    });
  };

  const runSimulation = async () => {
    const actions = simActions.split(/[\n,]+/).map((s) => s.trim()).filter(Boolean);
    const resources = simResources.split(/[\n,]+/).map((s) => s.trim()).filter(Boolean);
    if (!simPrincipal || actions.length === 0) {
      notifyError("Select a principal and enter at least one action");
      return;
    }
    setBusy(true);
    try {
      const params: Record<string, string> = { PolicySourceArn: simPrincipal };
      actions.forEach((a, i) => { params[`ActionNames.member.${i + 1}`] = a; });
      (resources.length > 0 ? resources : ["*"]).forEach((r, i) => { params[`ResourceArns.member.${i + 1}`] = r; });
      const xml = await awsQuery("iam", "SimulatePrincipalPolicy", params);
      const rows = extractXmlBlocks(xml, "member", ["EvalActionName", "EvalResourceName", "EvalDecision"]).map((b) => ({
        action: b.EvalActionName,
        resource: b.EvalResourceName,
        decision: b.EvalDecision,
      }));
      setSimResults(rows);
      notifySuccess(`Simulated ${rows.length} evaluation(s)`);
    } catch (e) {
      notifyError("Simulation failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };


  return (
    <SpaceBetween size="l">
      <AccessDeniedAlert error={error} errors={data?.errors} />
      {view === "dashboard" && (
        <>
          <Header
            variant="h1"
            info={<AwsInfoLink service="iam" view="dashboard" />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button onClick={() => void openCredentialReport()}>Credential report</Button>
                <Button onClick={() => void openPasswordPolicy()}>Password policy</Button>
                <Button iconName="refresh" ariaLabel="Refresh dashboard" onClick={() => refetch()}>Refresh</Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="iam" size="md" /><span>IAM Dashboard</span></span>
          </Header>
          <Container header={<Header variant="h2">AWS Account</Header>}>
            <KeyValuePairs
              columns={2}
              items={[
                { label: "Account ID", value: <AwsCopyableValue value={accountId} copyLabel="Account ID" /> },
                { label: "Scope", value: "Global" },
              ]}
            />
          </Container>
          <Container header={<Header variant="h2">IAM resources</Header>}>
            <ColumnLayout columns={5} variant="text-grid">
              <div><Box variant="awsui-key-label">Users</Box><Link fontSize="heading-xl" onFollow={() => navigate("iam", "users")}>{users.length}</Link></div>
              <div><Box variant="awsui-key-label">User groups</Box><Link fontSize="heading-xl" onFollow={() => navigate("iam", "groups")}>{groups.length}</Link></div>
              <div><Box variant="awsui-key-label">Roles</Box><Link fontSize="heading-xl" onFollow={() => navigate("iam", "roles")}>{roles.length}</Link></div>
              <div><Box variant="awsui-key-label">Policies</Box><Link fontSize="heading-xl" onFollow={() => navigate("iam", "policies")}>{policies.length}</Link></div>
              <div><Box variant="awsui-key-label">Instance profiles</Box><Link fontSize="heading-xl" onFollow={() => navigate("iam", "instance-profiles")}>{profiles.length}</Link></div>
            </ColumnLayout>
            {data?.account_summary && (
              <Box margin={{ top: "m" }} variant="small" color="text-body-secondary">
                Access keys present: <strong>{data.account_summary.AccountAccessKeysPresent ?? 0}</strong> · OIDC providers: <strong>{data.account_summary.Providers ?? 0}</strong> · Attached policies: <strong>{data.account_summary.AttachedPoliciesPerUser ?? 0}</strong>
              </Box>
            )}
          </Container>
          <Container header={<Header variant="h2">Access reports &amp; builder</Header>}>
            <SpaceBetween size="s">
              <Box>Test identity policies, inline policies, permissions boundaries, and SCPs with the interactive simulator.</Box>
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="primary" onClick={() => navigate("iam", "simulator")}>Open Policy Simulator</Button>
                <Button onClick={() => navigate("iam", "oidc")}>Manage OIDC Providers</Button>
                <Button onClick={() => navigate("iam", "sts")}>Open STS Decoder</Button>
              </SpaceBetween>
            </SpaceBetween>
          </Container>
        </>
      )}

      {view === "oidc" && <OIDCProvidersView providers={data?.oidc_providers ?? []} />}
      {view === "sts" && <STSDecoderView />}

      {view === "users" && (
        <Table
          {...usersCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={usersCol.headerCounter}
              info={<AwsInfoLink service="iam" view="users" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh users" onClick={() => refetch()} />
                  <Button
                    disabled={usersCol.selectedItems.length === 0 || busy}
                    onClick={() => setDeleteModal({ kind: "user", items: usersCol.selectedItems.map((u) => ({ arn: u.arn, name: u.name })) })}
                  >
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => { setFormName(""); setCreateKind("user"); }}>
                    Create user
                  </Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="iam" size="md" /><span>Users</span></span>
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
              variant="h1"
              counter={groupsCol.headerCounter}
              info={<AwsInfoLink service="iam" view="groups" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh groups" onClick={() => refetch()} />
                  <Button
                    disabled={groupsCol.selectedItems.length === 0 || busy}
                    onClick={() => setDeleteModal({ kind: "group", items: groupsCol.selectedItems.map((g) => ({ arn: g.arn, name: g.name })) })}
                  >
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => { setFormName(""); setCreateKind("group"); }}>
                    Create group
                  </Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="iam" size="md" /><span>User groups</span></span>
            </Header>
          }
        />
      )}

      {view === "roles" && (
        <Table
          {...rolesCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={rolesCol.headerCounter}
              info={<AwsInfoLink service="iam" view="roles" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh roles" onClick={() => refetch()} />
                  <Button
                    disabled={rolesCol.selectedItems.length === 0 || busy}
                    onClick={() => setDeleteModal({ kind: "role", items: rolesCol.selectedItems.map((r) => ({ arn: r.arn, name: r.name })) })}
                  >
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => { setFormName(""); setFormDoc(TRUST_PRESETS.ec2); setCreateKind("role"); }}>
                    Create role
                  </Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="iam" size="md" /><span>Roles</span></span>
            </Header>
          }
        />
      )}

      {view === "policies" && (
        <Table
          {...policiesCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={policiesCol.headerCounter}
              info={<AwsInfoLink service="iam" view="policies" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh policies" onClick={() => refetch()} />
                  <Button
                    disabled={policiesCol.selectedItems.length === 0 || busy}
                    onClick={() => setDeleteModal({ kind: "policy", items: policiesCol.selectedItems.map((p) => ({ arn: p.arn, name: p.name })) })}
                  >
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => { setFormName(""); setFormDoc(DEFAULT_POLICY_DOC); setCreateKind("policy"); }}>
                    Create policy
                  </Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="iam" size="md" /><span>Policies</span></span>
            </Header>
          }
        />
      )}

      {view === "instance-profiles" && (
        <Table
          {...profilesCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={profilesCol.headerCounter}
              info={<AwsInfoLink service="iam" view="instance-profiles" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh instance profiles" onClick={() => refetch()} />
                  <Button
                    disabled={profilesCol.selectedItems.length === 0 || busy}
                    onClick={() => setDeleteModal({ kind: "profile", items: profilesCol.selectedItems.map((p) => ({ arn: p.arn, name: p.name })) })}
                  >
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => { setFormName(""); setCreateKind("profile"); }}>
                    Create instance profile
                  </Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="iam" size="md" /><span>Instance profiles</span></span>
            </Header>
          }
        />
      )}

      {view === "simulator" && (
        <SpaceBetween size="l">
          <Header variant="h1" description="Evaluate effective IAM permissions using iam:SimulatePrincipalPolicy">
            <span className="aws-page-title-wrap"><ServiceIcon id="iam" size="md" /><span>IAM Policy Simulator</span></span>
          </Header>
          <Container>
            <SpaceBetween size="m">
              <FormField label="Principal (Role or User)">
                <Select
                  selectedOption={simPrincipal ? { value: simPrincipal, label: simPrincipal } : null}
                  onChange={({ detail }) => setSimPrincipal(detail.selectedOption.value || "")}
                  options={allPrincipals.map((p) => ({ value: p.arn, label: `${p.kind}: ${p.name} (${p.arn})` }))}
                  placeholder="Select a principal"
                />
              </FormField>
              <ColumnLayout columns={2}>
                <FormField label="Actions (one per line or comma-separated)">
                  <Textarea rows={4} className="aws-code-editor" value={simActions} onChange={({ detail }) => setSimActions(detail.value)} />
                </FormField>
                <FormField label="Resource ARNs (one per line, default *)">
                  <Textarea rows={4} className="aws-code-editor" value={simResources} onChange={({ detail }) => setSimResources(detail.value)} />
                </FormField>
              </ColumnLayout>
              <Button variant="primary" loading={busy} onClick={runSimulation}>
                Run Simulation
              </Button>
            </SpaceBetween>
          </Container>
          <Table
            header={<Header variant="h2" counter={`(${simResults.length})`}>Evaluation results</Header>}
            items={simResults}
            columnDefinitions={[
              { id: "action", header: "Action", cell: (r) => <span className="aws-mono">{r.action}</span> },
              { id: "resource", header: "Resource", cell: (r) => <span className="aws-mono">{r.resource}</span> },
              {
                id: "decision",
                header: "Permission",
                cell: (r) => (
                  <StatusIndicator type={r.decision === "allowed" ? "success" : "error"}>
                    {r.decision}
                  </StatusIndicator>
                ),
              },
            ]}
            empty={<Box textAlign="center">Run a simulation to inspect decisions.</Box>}
          />
        </SpaceBetween>
      )}

      {/* Create Resource Modal */}
      <Modal
        visible={createKind !== null}
        onDismiss={() => setCreateKind(null)}
        header={`Create ${createKind === "profile" ? "instance profile" : createKind || ""}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCreateKind(null)}>Cancel</Button>
              <Button variant="primary" loading={busy} onClick={handleCreateSubmit}>Create</Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Name">
            <Input value={formName} onChange={({ detail }) => setFormName(detail.value)} placeholder={`my-${createKind}`} />
          </FormField>
          {createKind === "role" && (
            <>
              <SpaceBetween direction="horizontal" size="xs">
                <Button onClick={() => setFormDoc(TRUST_PRESETS.ec2)}>EC2 preset</Button>
                <Button onClick={() => setFormDoc(TRUST_PRESETS.lambda)}>Lambda preset</Button>
                <Button onClick={() => setFormDoc(TRUST_PRESETS.account)}>Cross-account preset</Button>
              </SpaceBetween>
              <FormField label="Trust policy JSON">
                <Textarea rows={10} className="aws-code-editor" value={formDoc} onChange={({ detail }) => setFormDoc(detail.value)} />
              </FormField>
            </>
          )}
          {createKind === "policy" && (
            <>
              <FormField label="Visual Policy Builder (optional)">
                <VisualPolicyBuilder onApply={(doc) => setFormDoc(doc)} />
              </FormField>
              <FormField label="Policy document JSON">
                <Textarea rows={10} className="aws-code-editor" value={formDoc} onChange={({ detail }) => setFormDoc(detail.value)} />
              </FormField>
            </>
          )}
        </SpaceBetween>
      </Modal>

      {/* Created Access Key One-Time Display */}
      <Modal visible={createdKey !== null} onDismiss={() => setCreatedKey(null)} header={`Access key created for ${createdKey?.user}`}>
        {createdKey && (
          <SpaceBetween size="m">
            <Box color="text-status-warning">Copy the Secret Access Key now — it is shown only once.</Box>
            <KeyValuePairs
              columns={1}
              items={[
                { label: "Access key ID", value: <CopyToClipboard textToCopy={createdKey.ak} copyButtonText={createdKey.ak} copySuccessText="Copied" copyErrorText="Failed" variant="inline" /> },
                { label: "Secret access key", value: <CopyToClipboard textToCopy={createdKey.sk} copyButtonText={createdKey.sk} copySuccessText="Copied" copyErrorText="Failed" variant="inline" /> },
              ]}
            />
          </SpaceBetween>
        )}
      </Modal>

      {/* Inline Policy Modal */}
      <Modal
        visible={inlineModal !== null}
        onDismiss={() => setInlineModal(null)}
        header={`Add inline policy to ${inlineModal?.name}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setInlineModal(null)}>Cancel</Button>
              <Button
                variant="primary"
                onClick={async () => {
                  if (!inlineModal) return;
                  await runAction("Saved inline policy", async () => {
                    JSON.parse(inlineDoc);
                    if (inlineModal.kind === "user") {
                      await awsQuery("iam", "PutUserPolicy", { UserName: inlineModal.name, PolicyName: inlineName, PolicyDocument: inlineDoc });
                    } else if (inlineModal.kind === "group") {
                      await awsQuery("iam", "PutGroupPolicy", { GroupName: inlineModal.name, PolicyName: inlineName, PolicyDocument: inlineDoc });
                    } else {
                      await awsQuery("iam", "PutRolePolicy", { RoleName: inlineModal.name, PolicyName: inlineName, PolicyDocument: inlineDoc });
                    }
                    setInlineModal(null);
                  });
                }}
              >
                Save policy
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Policy name"><Input value={inlineName} onChange={({ detail }) => setInlineName(detail.value)} /></FormField>
          <FormField label="Visual Policy Builder (optional)">
            <VisualPolicyBuilder onApply={(doc) => setInlineDoc(doc)} />
          </FormField>
        <FormField label="Policy JSON"><Textarea rows={10} className="aws-code-editor" value={inlineDoc} onChange={({ detail }) => setInlineDoc(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>

      {/* Attach Managed Policy Modal */}
      <Modal
        visible={attachModal !== null}
        onDismiss={() => setAttachModal(null)}
        header={`Attach policy to ${attachModal?.name}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setAttachModal(null)}>Cancel</Button>
              <Button
                variant="primary"
                onClick={async () => {
                  if (!attachModal || !attachPolicyArn) return;
                  await runAction("Attached managed policy", async () => {
                    if (attachModal.kind === "user") {
                      await awsQuery("iam", "AttachUserPolicy", { UserName: attachModal.name, PolicyArn: attachPolicyArn });
                    } else if (attachModal.kind === "group") {
                      await awsQuery("iam", "AttachGroupPolicy", { GroupName: attachModal.name, PolicyArn: attachPolicyArn });
                    } else {
                      await awsQuery("iam", "AttachRolePolicy", { RoleName: attachModal.name, PolicyArn: attachPolicyArn });
                    }
                    setAttachModal(null);
                  });
                }}
              >
                Attach
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="Managed policy">
          <Select
            selectedOption={attachPolicyArn ? { value: attachPolicyArn, label: attachPolicyArn } : null}
            onChange={({ detail }) => setAttachPolicyArn(detail.selectedOption.value || "")}
            options={policies.map((p) => ({ value: p.arn, label: `${p.name} (${p.arn})` }))}
          />
        </FormField>
      </Modal>

      {/* Edit Trust Policy Modal */}
      <Modal
        visible={trustModal !== null}
        onDismiss={() => setTrustModal(null)}
        header={`Edit trust policy: ${trustModal?.roleName}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setTrustModal(null)}>Cancel</Button>
              <Button
                variant="primary"
                onClick={async () => {
                  if (!trustModal) return;
                  await runAction("Updated trust policy", async () => {
                    JSON.parse(trustModal.doc);
                    await awsQuery("iam", "UpdateAssumeRolePolicy", { RoleName: trustModal.roleName, PolicyDocument: trustModal.doc });
                    setTrustModal(null);
                  });
                }}
              >
                Update trust policy
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="Trust policy JSON">
          <Textarea
            rows={12}
            className="aws-code-editor"
            value={trustModal?.doc || ""}
            onChange={({ detail }) => setTrustModal((prev) => (prev ? { ...prev, doc: detail.value } : null))}
          />
        </FormField>
      </Modal>

      {/* Permissions Boundary Modal */}
      <Modal
        visible={boundaryModal !== null}
        onDismiss={() => setBoundaryModal(null)}
        header={`Set permissions boundary: ${boundaryModal?.roleName}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setBoundaryModal(null)}>Cancel</Button>
              <Button
                variant="primary"
                disabled={!boundaryModal?.arn}
                onClick={async () => {
                  if (!boundaryModal || !boundaryModal.arn) return;
                  await runAction("Updated permissions boundary", async () => {
                    await awsQuery("iam", "PutRolePermissionsBoundary", { RoleName: boundaryModal.roleName, PermissionsBoundary: boundaryModal.arn });
                    setBoundaryModal(null);
                  });
                }}
              >
                Set boundary
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="Boundary policy">
          <Select
            selectedOption={boundaryModal?.arn ? { value: boundaryModal.arn, label: boundaryModal.arn } : null}
            onChange={({ detail }) => setBoundaryModal((p) => (p ? { ...p, arn: detail.selectedOption.value || "" } : null))}
            options={policies.map((p) => ({ value: p.arn, label: `${p.name} (${p.arn})` }))}
          />
        </FormField>
      </Modal>

      {/* Add User to Group Modal */}
      <Modal
        visible={groupModal !== null}
        onDismiss={() => setGroupModal(null)}
        header={`Add ${groupModal?.userName} to group`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setGroupModal(null)}>Cancel</Button>
              <Button
                variant="primary"
                onClick={async () => {
                  if (!groupModal?.groupName) return;
                  await runAction("Added user to group", async () => {
                    await awsQuery("iam", "AddUserToGroup", { UserName: groupModal.userName, GroupName: groupModal.groupName });
                    setGroupModal(null);
                  });
                }}
              >
                Add
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="Group">
          <Select
            selectedOption={groupModal?.groupName ? { value: groupModal.groupName, label: groupModal.groupName } : null}
            onChange={({ detail }) => setGroupModal((p) => (p ? { ...p, groupName: detail.selectedOption.value || "" } : null))}
            options={groups.map((g) => ({ value: g.name, label: g.name }))}
          />
        </FormField>
      </Modal>

      {/* Add Role to Instance Profile Modal */}
      <Modal
        visible={profileRoleModal !== null}
        onDismiss={() => setProfileRoleModal(null)}
        header={`Add role to ${profileRoleModal?.profileName}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setProfileRoleModal(null)}>Cancel</Button>
              <Button
                variant="primary"
                onClick={async () => {
                  if (!profileRoleModal?.roleName) return;
                  await runAction("Added role to instance profile", async () => {
                    await awsQuery("iam", "AddRoleToInstanceProfile", {
                      InstanceProfileName: profileRoleModal.profileName,
                      RoleName: profileRoleModal.roleName,
                    });
                    setProfileRoleModal(null);
                  });
                }}
              >
                Add role
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="Role">
          <Select
            selectedOption={profileRoleModal?.roleName ? { value: profileRoleModal.roleName, label: profileRoleModal.roleName } : null}
            onChange={({ detail }) => setProfileRoleModal((p) => (p ? { ...p, roleName: detail.selectedOption.value || "" } : null))}
            options={roles.map((r) => ({ value: r.name, label: r.name }))}
          />
        </FormField>
      </Modal>
      {/* Create Policy Version Modal */}
      <Modal
        visible={polVerModal !== null}
        onDismiss={() => setPolVerModal(null)}
        header="Create policy version"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setPolVerModal(null)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={async () => {
                  if (!polVerModal) return;
                  await runAction("Created policy version", async () => {
                    JSON.parse(polVerModal.doc);
                    await awsQuery("iam", "CreatePolicyVersion", {
                      PolicyArn: polVerModal.policyArn,
                      PolicyDocument: polVerModal.doc,
                      SetAsDefault: polVerModal.setDefault ? "true" : "false",
                    });
                    setPolVerModal(null);
                  });
                }}
              >
                Create version
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Visual Policy Builder (optional)">
            <VisualPolicyBuilder onApply={(doc) => setPolVerModal((prev) => (prev ? { ...prev, doc } : null))} />
          </FormField>
          <FormField label="Policy document JSON">
            <Textarea
              rows={10}
              className="aws-code-editor"
              value={polVerModal?.doc || ""}
              onChange={({ detail }) => setPolVerModal((prev) => (prev ? { ...prev, doc: detail.value } : null))}
            />
          </FormField>
          <Checkbox
            checked={polVerModal?.setDefault ?? true}
            onChange={({ detail }) => setPolVerModal((prev) => (prev ? { ...prev, setDefault: detail.checked } : null))}
          >
            Set as default version
          </Checkbox>
        </SpaceBetween>
      </Modal>
      {/* Bulk Delete Confirmation Modal */}
      <AwsConfirmDeleteModal
        visible={deleteModal !== null}
        title={`Delete ${
          deleteModal?.kind === "profile"
            ? (deleteModal.items.length === 1 ? "instance profile" : "instance profiles")
            : deleteModal?.kind === "policy"
              ? (deleteModal.items.length === 1 ? "policy" : "policies")
              : `${deleteModal?.kind || "resource"}${(deleteModal?.items.length ?? 0) === 1 ? "" : "s"}`
        }`}
        resourceType={deleteModal?.kind === "profile" ? "instance profile" : deleteModal?.kind || "resource"}
        resourceNames={(deleteModal?.items ?? []).map((x) => x.name)}
        confirmWord={(deleteModal?.items.length ?? 0) === 1 ? deleteModal!.items[0].name : "delete"}
        loading={busy}
        onDismiss={() => setDeleteModal(null)}
        onConfirm={() => {
          if (!deleteModal) return;
          const { kind, items } = deleteModal;
          void runAction(`Deleted ${items.length} ${kind}(s)`, async () => {
            for (const item of items) {
              if (kind === "user") {
                await awsQuery("iam", "DeleteUser", { UserName: item.name });
              } else if (kind === "group") {
                await awsQuery("iam", "DeleteGroup", { GroupName: item.name });
              } else if (kind === "role") {
                await awsQuery("iam", "DeleteRole", { RoleName: item.name });
              } else if (kind === "policy") {
                await awsQuery("iam", "DeletePolicy", { PolicyArn: item.arn });
              } else if (kind === "profile") {
                await awsQuery("iam", "DeleteInstanceProfile", { InstanceProfileName: item.name });
              }
            }
            if (kind === "user") usersCol.setSelectedItems([]);
            if (kind === "group") groupsCol.setSelectedItems([]);
            if (kind === "role") rolesCol.setSelectedItems([]);
            if (kind === "policy") policiesCol.setSelectedItems([]);
            if (kind === "profile") profilesCol.setSelectedItems([]);
            setDeleteModal(null);
          });
        }}
      />

      <Modal
        visible={credReportModal.open}
        onDismiss={() => setCredReportModal((m) => ({ ...m, open: false }))}
        header="IAM Credential Report (CSV)"
        size="large"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <CopyToClipboard textToCopy={credReportModal.csv} copyButtonText="Copy CSV" copySuccessText="Copied" copyErrorText="Failed" />
              <Button onClick={() => setCredReportModal((m) => ({ ...m, open: false }))}>Close</Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="s">
          {credReportModal.generatedAt && <Box variant="small" color="text-body-secondary">Generated at {credReportModal.generatedAt}</Box>}
          <pre className="aws-mono" style={{ maxHeight: 380, overflow: "auto", background: "#f4f6f8", padding: 12, borderRadius: 6, margin: 0 }}>
            {credReportModal.loading ? "Generating credential report…" : credReportModal.csv}
          </pre>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={pwPolicyModal.open}
        onDismiss={() => setPwPolicyModal((m) => ({ ...m, open: false }))}
        header="Account password policy"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              {pwPolicyModal.exists && (
                <Button
                  onClick={() =>
                    void runAction("Deleted account password policy", async () => {
                      await awsQuery("iam", "DeleteAccountPasswordPolicy", {});
                      setPwPolicyModal((m) => ({ ...m, open: false, exists: false }));
                    })
                  }
                >
                  Delete policy
                </Button>
              )}
              <Button onClick={() => setPwPolicyModal((m) => ({ ...m, open: false }))}>Cancel</Button>
              <Button
                variant="primary"
                onClick={() =>
                  void runAction("Saved account password policy", async () => {
                    await awsQuery("iam", "UpdateAccountPasswordPolicy", {
                      MinimumPasswordLength: pwPolicyModal.minLen || "8",
                      RequireSymbols: String(pwPolicyModal.requireSymbols),
                      RequireNumbers: String(pwPolicyModal.requireNumbers),
                      RequireUppercaseCharacters: String(pwPolicyModal.requireUpper),
                      RequireLowercaseCharacters: String(pwPolicyModal.requireLower),
                      ...(pwPolicyModal.maxAge.trim() ? { MaxPasswordAge: pwPolicyModal.maxAge.trim() } : {}),
                    });
                    setPwPolicyModal((m) => ({ ...m, open: false, exists: true }));
                  })
                }
              >
                Save changes
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Minimum password length (6–128)">
            <Input value={pwPolicyModal.minLen} onChange={({ detail }) => setPwPolicyModal((m) => ({ ...m, minLen: detail.value }))} />
          </FormField>
          <Checkbox checked={pwPolicyModal.requireUpper} onChange={({ detail }) => setPwPolicyModal((m) => ({ ...m, requireUpper: detail.checked }))}>
            Require at least one uppercase letter
          </Checkbox>
          <Checkbox checked={pwPolicyModal.requireLower} onChange={({ detail }) => setPwPolicyModal((m) => ({ ...m, requireLower: detail.checked }))}>
            Require at least one lowercase letter
          </Checkbox>
          <Checkbox checked={pwPolicyModal.requireNumbers} onChange={({ detail }) => setPwPolicyModal((m) => ({ ...m, requireNumbers: detail.checked }))}>
            Require at least one number
          </Checkbox>
          <Checkbox checked={pwPolicyModal.requireSymbols} onChange={({ detail }) => setPwPolicyModal((m) => ({ ...m, requireSymbols: detail.checked }))}>
            Require at least one symbol
          </Checkbox>
          <FormField label="Password expiration period (days, optional)">
            <Input value={pwPolicyModal.maxAge} onChange={({ detail }) => setPwPolicyModal((m) => ({ ...m, maxAge: detail.value }))} placeholder="90" />
          </FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
