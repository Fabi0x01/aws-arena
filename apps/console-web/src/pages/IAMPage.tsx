import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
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
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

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
  policies: IAMPolicy[];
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

  const { data, isLoading, refetch } = useQuery({
    queryKey: ["iam"],
    queryFn: () => apiGet<IAMOverview>("/api/console/iam/overview"),
  });

  const [selectedArn, setSelectedArn] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  // Create modals
  const [createKind, setCreateKind] = useState<null | "user" | "group" | "role" | "policy" | "profile">(null);
  const [formName, setFormName] = useState("");
  const [formDoc, setFormDoc] = useState(DEFAULT_POLICY_DOC);
  const [createdKey, setCreatedKey] = useState<{ user: string; ak: string; sk: string } | null>(null);

  // Inline policy modal / editor
  const [inlineModal, setInlineModal] = useState<{ kind: "user" | "role"; name: string } | null>(null);
  const [inlineName, setInlineName] = useState("inline-policy");
  const [inlineDoc, setInlineDoc] = useState(DEFAULT_POLICY_DOC);

  // Attach managed policy modal
  const [attachModal, setAttachModal] = useState<{ kind: "user" | "role"; name: string } | null>(null);
  const [attachPolicyArn, setAttachPolicyArn] = useState("");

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

  const usersCol = useResourceCollection({
    items: users,
    filterText: (u) => `${u.name} ${u.arn}`,
  });
  const groupsCol = useResourceCollection({
    items: groups,
    filterText: (g) => `${g.name} ${g.arn}`,
  });
  const rolesCol = useResourceCollection({
    items: roles,
    filterText: (r) => `${r.name} ${r.arn}`,
  });
  const policiesCol = useResourceCollection({
    items: policies,
    filterText: (p) => `${p.name} ${p.arn}`,
  });
  const profilesCol = useResourceCollection({
    items: profiles,
    filterText: (p) => `${p.name} ${p.arn} ${(p.roles || []).join(" ")}`,
  });

  const allPrincipals = useMemo(() => [...roles, ...users], [roles, users]);

  const refresh = () => {
    qc.invalidateQueries({ queryKey: ["iam"] });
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
    setSelectedArn(null);
    clearSplitPanel();
    usersCol.setFilteringText("");
    groupsCol.setFilteringText("");
    rolesCol.setFilteringText("");
    policiesCol.setFilteringText("");
    profilesCol.setFilteringText("");
  }, [view, clearSplitPanel]);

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
                  <SpaceBetween size="s">
                    <Box>ARN: <span className="aws-mono">{u.arn}</span></Box>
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
                        } catch (e) {
                          notifyError("CreateAccessKey failed", e instanceof Error ? e.message : String(e));
                        }
                      }}
                    >
                      Create access key
                    </Button>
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
      setSplitPanel({
        header: `Policy: ${p.name}`,
        content: (
          <SpaceBetween size="s">
            <Box>ARN: <span className="aws-mono">{p.arn}</span></Box>
            <pre className="aws-mono" style={{ margin: 0, fontSize: 12, overflowX: "auto" }}>{prettyJson(p.document)}</pre>
          </SpaceBetween>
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
          <SpaceBetween size="s">
            <Box>Members ({members.length}):</Box>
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
      });
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedArn, view, data]);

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
      {view === "dashboard" && (
        <>
          <Header variant="h1" actions={<Button iconName="refresh" onClick={() => refetch()}>Refresh</Button>}>
            <span className="aws-page-title-wrap"><ServiceIcon id="iam" size="md" /><span>IAM Dashboard</span></span>
          </Header>
          <Container header={<Header variant="h2">IAM resources</Header>}>
            <ColumnLayout columns={5} variant="text-grid">
              <div><Box variant="awsui-key-label">Users</Box><Link fontSize="heading-xl" onFollow={() => navigate("iam", "users")}>{users.length}</Link></div>
              <div><Box variant="awsui-key-label">User groups</Box><Link fontSize="heading-xl" onFollow={() => navigate("iam", "groups")}>{groups.length}</Link></div>
              <div><Box variant="awsui-key-label">Roles</Box><Link fontSize="heading-xl" onFollow={() => navigate("iam", "roles")}>{roles.length}</Link></div>
              <div><Box variant="awsui-key-label">Policies</Box><Link fontSize="heading-xl" onFollow={() => navigate("iam", "policies")}>{policies.length}</Link></div>
              <div><Box variant="awsui-key-label">Instance profiles</Box><Link fontSize="heading-xl" onFollow={() => navigate("iam", "instance-profiles")}>{profiles.length}</Link></div>
            </ColumnLayout>
          </Container>
          <Container header={<Header variant="h2">Access reports</Header>}>
            <SpaceBetween size="s">
              <Box>Test identity policies, inline policies, permissions boundaries, and SCPs with the interactive simulator.</Box>
              <Button variant="primary" onClick={() => navigate("iam", "simulator")}>Open Policy Simulator</Button>
            </SpaceBetween>
          </Container>
        </>
      )}

      {view === "users" && (
        <Table
          loading={isLoading}
          selectionType="single"
          selectedItems={users.filter((u) => u.arn === selectedArn)}
          onSelectionChange={({ detail }) => setSelectedArn(detail.selectedItems[0]?.arn || null)}
          trackBy="arn"
          filter={usersCol.filterControl("Find users")}
          pagination={usersCol.paginationControl()}
          preferences={usersCol.preferencesControl()}
          header={
            <Header
              variant="h1"
              counter={`(${users.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => refetch()} />
                  <Button
                    disabled={!selectedArn}
                    onClick={() => {
                      const u = users.find((x) => x.arn === selectedArn);
                      if (u) runAction(`Deleted user ${u.name}`, () => awsQuery("iam", "DeleteUser", { UserName: u.name }));
                    }}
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
          items={usersCol.pageItems}
          columnDefinitions={[
            { id: "name", header: "User name", cell: (u) => <Link onFollow={() => setSelectedArn(u.arn)}><ResourceLabel type="user" name={u.name} /></Link> },
            { id: "groups", header: "Groups", cell: (u) => u.groups?.length || 0 },
            { id: "policies", header: "Policies", cell: (u) => (u.attached_policies?.length || 0) + Object.keys(u.inline_policies || {}).length },
            { id: "arn", header: "ARN", cell: (u) => <span className="aws-mono">{u.arn}</span> },
          ]}
          empty={<Box textAlign="center">No IAM users yet.</Box>}
        />
      )}

      {view === "groups" && (
        <Table
          loading={isLoading}
          selectionType="single"
          selectedItems={groups.filter((g) => g.arn === selectedArn)}
          onSelectionChange={({ detail }) => setSelectedArn(detail.selectedItems[0]?.arn || null)}
          trackBy="arn"
          filter={groupsCol.filterControl("Find user groups")}
          pagination={groupsCol.paginationControl()}
          preferences={groupsCol.preferencesControl()}
          header={
            <Header
              variant="h1"
              counter={`(${groups.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button
                    disabled={!selectedArn}
                    onClick={() => {
                      const g = groups.find((x) => x.arn === selectedArn);
                      if (g) runAction(`Deleted group ${g.name}`, () => awsQuery("iam", "DeleteGroup", { GroupName: g.name }));
                    }}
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
          items={groupsCol.pageItems}
          columnDefinitions={[
            { id: "name", header: "Group name", cell: (g) => <Link onFollow={() => setSelectedArn(g.arn)}><ResourceLabel type="group" name={g.name} /></Link> },
            { id: "members", header: "Users", cell: (g) => users.filter((u) => (u.groups || []).includes(g.arn)).length },
            { id: "arn", header: "ARN", cell: (g) => <span className="aws-mono">{g.arn}</span> },
          ]}
          empty={<Box textAlign="center">No user groups yet.</Box>}
        />
      )}

      {view === "roles" && (
        <Table
          loading={isLoading}
          selectionType="single"
          selectedItems={roles.filter((r) => r.arn === selectedArn)}
          onSelectionChange={({ detail }) => setSelectedArn(detail.selectedItems[0]?.arn || null)}
          trackBy="arn"
          filter={rolesCol.filterControl("Find roles")}
          pagination={rolesCol.paginationControl()}
          preferences={rolesCol.preferencesControl()}
          header={
            <Header
              variant="h1"
              counter={`(${roles.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button
                    disabled={!selectedArn}
                    onClick={() => {
                      const r = roles.find((x) => x.arn === selectedArn);
                      if (r) runAction(`Deleted role ${r.name}`, () => awsQuery("iam", "DeleteRole", { RoleName: r.name }));
                    }}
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
          items={rolesCol.pageItems}
          columnDefinitions={[
            { id: "name", header: "Role name", cell: (r) => <Link onFollow={() => setSelectedArn(r.arn)}><ResourceLabel type="role" name={r.name} /></Link> },
            { id: "boundary", header: "Permissions boundary", cell: (r) => r.permissions_boundary ? r.permissions_boundary.split("/").pop() : "—" },
            { id: "policies", header: "Policies", cell: (r) => (r.attached_policies?.length || 0) + Object.keys(r.inline_policies || {}).length },
            { id: "arn", header: "ARN", cell: (r) => <span className="aws-mono">{r.arn}</span> },
          ]}
          empty={<Box textAlign="center">No IAM roles yet.</Box>}
        />
      )}

      {view === "policies" && (
        <Table
          loading={isLoading}
          selectionType="single"
          selectedItems={policies.filter((p) => p.arn === selectedArn)}
          onSelectionChange={({ detail }) => setSelectedArn(detail.selectedItems[0]?.arn || null)}
          trackBy="arn"
          filter={policiesCol.filterControl("Find policies")}
          pagination={policiesCol.paginationControl()}
          preferences={policiesCol.preferencesControl()}
          header={
            <Header
              variant="h1"
              counter={`(${policies.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button
                    disabled={!selectedArn}
                    onClick={() => {
                      const p = policies.find((x) => x.arn === selectedArn);
                      if (p) runAction(`Deleted policy ${p.name}`, () => awsQuery("iam", "DeletePolicy", { PolicyArn: p.arn }));
                    }}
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
          items={policiesCol.pageItems}
          columnDefinitions={[
            { id: "name", header: "Policy name", cell: (p) => <Link onFollow={() => setSelectedArn(p.arn)}><ResourceLabel type="policy" name={p.name} /></Link> },
            { id: "arn", header: "ARN", cell: (p) => <span className="aws-mono">{p.arn}</span> },
          ]}
          empty={<Box textAlign="center">No customer managed policies yet.</Box>}
        />
      )}

      {view === "instance-profiles" && (
        <Table
          loading={isLoading}
          selectionType="single"
          selectedItems={profiles.filter((p) => p.arn === selectedArn)}
          onSelectionChange={({ detail }) => setSelectedArn(detail.selectedItems[0]?.arn || null)}
          trackBy="arn"
          filter={profilesCol.filterControl("Find instance profiles")}
          pagination={profilesCol.paginationControl()}
          preferences={profilesCol.preferencesControl()}
          header={
            <Header
              variant="h1"
              counter={`(${profiles.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button
                    disabled={!selectedArn}
                    onClick={() => {
                      const p = profiles.find((x) => x.arn === selectedArn);
                      if (p) runAction(`Deleted profile ${p.name}`, () => awsQuery("iam", "DeleteInstanceProfile", { InstanceProfileName: p.name }));
                    }}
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
          items={profilesCol.pageItems}
          columnDefinitions={[
            { id: "name", header: "Profile name", cell: (p) => <Link onFollow={() => setSelectedArn(p.arn)}><ResourceLabel type="instance-profile" name={p.name} /></Link> },
            { id: "roles", header: "Attached roles", cell: (p) => (p.roles || []).map((r) => r.split("/").pop()).join(", ") || "—" },
            { id: "arn", header: "ARN", cell: (p) => <span className="aws-mono">{p.arn}</span> },
          ]}
          empty={<Box textAlign="center">No instance profiles yet.</Box>}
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
            <FormField label="Policy document JSON">
              <Textarea rows={10} className="aws-code-editor" value={formDoc} onChange={({ detail }) => setFormDoc(detail.value)} />
            </FormField>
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
    </SpaceBetween>
  );
}
