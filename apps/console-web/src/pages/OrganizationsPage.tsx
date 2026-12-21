import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import ExpandableSection from "@cloudscape-design/components/expandable-section";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import {
  createOrgAccount,
  createOU,
  createSCP,
  fetchOrgsOverview,
  moveOrgAccount,
  setupOrganization,
  updateSCPAttachment,
} from "../api";
import { awsJson } from "../awsClient";
import { ResourceLabel } from "../components/ResourceTable";
import {
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

export function OrganizationsPage() {
  const qc = useQueryClient();
  const { route, navigate, setSplitPanel, clearSplitPanel } = useConsole();
  const q = useQuery({ queryKey: ["organizations"], queryFn: fetchOrgsOverview });
  const activeView = route.view === "policies" ? "policies" : route.view === "hierarchy" ? "hierarchy" : route.view === "delegated" ? "delegated" : "accounts";
  useLayoutContentType("default");
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [renameDraft, setRenameDraft] = useState("");
  const [trustedExpanded, setTrustedExpanded] = useState(false);
  const [servicePrincipalDraft, setServicePrincipalDraft] = useState("cloudtrail.amazonaws.com");

  const trustedQ = useQuery({
    queryKey: ["orgs-service-access"],
    queryFn: async () => {
      const res = await awsJson<{ EnabledServicePrincipals?: Array<{ ServicePrincipal: string; DateEnabled?: number }> }>(
        "organizations", "AWSOrganizationsV20161128", "ListAWSServiceAccessForOrganization", {},
      );
      return res.EnabledServicePrincipals ?? [];
    },
    enabled: trustedExpanded,
  });
  const lastDeepLinkRef = useRef<string | null>(null);

  useEffect(() => {
    setSelectedId(null);
    clearSplitPanel();
  }, [activeView, clearSplitPanel]);

  useEffect(() => {
    const rid = route.resourceId;
    if (!rid) {
      lastDeepLinkRef.current = null;
      return;
    }
    const key = `${activeView}:${rid}`;
    if (lastDeepLinkRef.current === key) return;
    if (activeView === "policies") {
      const match = (q.data?.policies ?? []).find(
        (p) => p.PolicySummary?.Id === rid || p.PolicySummary?.Name === rid,
      );
      if (match?.PolicySummary?.Id) {
        lastDeepLinkRef.current = key;
        setSelectedId(match.PolicySummary.Id);
      }
    } else if (activeView === "accounts" || activeView === "hierarchy") {
      const acct = (q.data?.accounts ?? []).find((a) => a.id === rid || a.name === rid);
      if (acct) {
        lastDeepLinkRef.current = key;
        setSelectedId(acct.id);
        return;
      }
      const ou = (q.data?.ous ?? []).find((o) => o.id === rid || o.name === rid);
      if (ou) {
        lastDeepLinkRef.current = key;
        setSelectedId(ou.id);
      }
    }
  }, [route.resourceId, activeView, q.data]);

  useEffect(() => {
    if (!selectedId || !q.data) {
      clearSplitPanel();
      return;
    }
    if (activeView === "policies") {
      const p = (q.data.policies ?? []).find((x) => x.PolicySummary?.Id === selectedId);
      if (!p) {
        clearSplitPanel();
        return;
      }
      const attachedTargets = (q.data.attachments ?? [])
        .filter((a) => a.policy_id === p.PolicySummary.Id)
        .map((a) => a.target_id);
      setSplitPanel({
        header: `SCP: ${p.PolicySummary.Name} (${p.PolicySummary.Id})`,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Policy ID", value: <span className="aws-mono">{p.PolicySummary.Id}</span> },
              { label: "Type", value: p.PolicySummary.Type || "SERVICE_CONTROL_POLICY" },
              { label: "Managed", value: p.PolicySummary.AwsManaged ? "AWS" : "Customer" },
              { label: "Attached Targets", value: attachedTargets.length ? attachedTargets.join(", ") : "None" },
            ]}
          />
        ),
      });
      return;
    }
    const acct = (q.data.accounts ?? []).find((a) => a.id === selectedId);
    if (acct) {
      const isMgmt = acct.id === q.data.organization?.MasterAccountId;
      setSplitPanel({
        header: `Account: ${acct.name} (${acct.id})`,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs
              columns={2}
              items={[
                { label: "Account ID", value: <span className="aws-mono">{acct.id}</span> },
                { label: "Email", value: acct.email },
                { label: "Parent", value: <span className="aws-mono">{acct.parent_id}</span> },
                { label: "Status", value: acct.status },
              ]}
            />
            {!isMgmt && acct.status !== "SUSPENDED" && (
              <Button
                onClick={() =>
                  setConfirmAction({
                    title: `Close account ${acct.name}?`,
                    message: `This will mark member account ${acct.id} as SUSPENDED.`,
                    fn: () => awsJson("organizations", "AWSOrganizationsV20161128", "CloseAccount", { AccountId: acct.id }),
                  })
                }
              >
                Close account
              </Button>
            )}
          </SpaceBetween>
        ),
      });
      return;
    }
    const ou = (q.data.ous ?? []).find((o) => o.id === selectedId);
    if (ou) {
      setSplitPanel({
        header: `OU: ${ou.name} (${ou.id})`,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs
              columns={2}
              items={[
                { label: "OU ID", value: <span className="aws-mono">{ou.id}</span> },
                { label: "Name", value: ou.name },
                { label: "Parent", value: <span className="aws-mono">{ou.parent_id}</span> },
              ]}
            />
            <SpaceBetween direction="horizontal" size="xs">
              <Input
                value={renameDraft}
                onChange={({ detail }) => setRenameDraft(detail.value)}
                placeholder="New OU name"
              />
              <Button
                disabled={!renameDraft.trim()}
                onClick={async () => {
                  const ok = await run(() =>
                    awsJson("organizations", "AWSOrganizationsV20161128", "UpdateOrganizationalUnit", {
                      OrganizationalUnitId: ou.id,
                      Name: renameDraft.trim(),
                    }),
                  );
                  if (ok) setRenameDraft("");
                }}
              >
                Rename OU
              </Button>
            </SpaceBetween>
          </SpaceBetween>
        ),
      });
    }
  }, [selectedId, activeView, q.data, setSplitPanel, clearSplitPanel, renameDraft]);
  const masterAcctId = q.data?.organization?.MasterAccountId;
  const acctColumns = useMemo<AwsColumnDef<{ id: string; name: string; email: string; parent_id: string; status: string }>[]>(
    () => [
      { id: "id", header: "Account ID", alwaysVisible: true, sortValue: (a) => a.id, cell: (a) => <ResourceLabel type="account"><AwsCopyableValue value={a.id} copyLabel="Account ID" /></ResourceLabel> },
      { id: "name", header: "Name", sortValue: (a) => a.name, cell: (a) => a.name },
      { id: "email", header: "Email", sortValue: (a) => a.email, cell: (a) => a.email },
      { id: "parent", header: "Parent", sortValue: (a) => a.parent_id, cell: (a) => <AwsCopyableValue value={a.parent_id} copyLabel="Parent ID" /> },
      { id: "status", header: "Status", sortValue: (a) => a.status, cell: (a) => <StatusIndicator type={a.status === "SUSPENDED" ? "stopped" : "success"}>{a.status}</StatusIndicator> },
      {
        id: "actions",
        header: "Actions",
        cell: (a) => (
          <SpaceBetween direction="horizontal" size="xs">
            <Button onClick={() => { setMoveAcct(a.id); setMoveTarget(a.parent_id); }}>
              Move
            </Button>
            <Button onClick={() => setTagRes({ id: a.id, key: "", val: "" })}>
              Tag
            </Button>
            {a.id !== masterAcctId && a.status !== "SUSPENDED" && (
              <Button onClick={() => setConfirmAction({ title: `Close account ${a.id}`, message: `Are you sure you want to close account ${a.name} (${a.id})? Its status will become SUSPENDED.`, fn: () => awsJson("organizations", "AWSOrganizationsV20161128", "CloseAccount", { AccountId: a.id }, "1.1") })}>
                Close
              </Button>
            )}
          </SpaceBetween>
        ),
      },
    ],
    [masterAcctId],
  );
  const ouColumns = useMemo<AwsColumnDef<{ id: string; name: string; parent_id: string }>[]>(
    () => [
      { id: "id", header: "OU ID", alwaysVisible: true, sortValue: (o) => o.id, cell: (o) => <ResourceLabel type="ou"><AwsCopyableValue value={o.id} copyLabel="OU ID" /></ResourceLabel> },
      { id: "name", header: "Name", sortValue: (o) => o.name, cell: (o) => o.name },
      { id: "parent", header: "Parent", sortValue: (o) => o.parent_id, cell: (o) => o.parent_id },
      {
        id: "actions",
        header: "Actions",
        cell: (o) => (
          <SpaceBetween direction="horizontal" size="xs">
            <Button onClick={() => setRenameOU({ id: o.id, name: o.name })}>Rename</Button>
            <Button onClick={() => setTagRes({ id: o.id, key: "", val: "" })}>Tag</Button>
            <Button onClick={() => setConfirmAction({ title: `Delete OU ${o.name}`, message: `Are you sure you want to delete organizational unit ${o.name} (${o.id})?`, fn: () => awsJson("organizations", "AWSOrganizationsV20161128", "DeleteOrganizationalUnit", { OrganizationalUnitId: o.id }, "1.1") })}>Delete</Button>
          </SpaceBetween>
        ),
      },
    ],
    [],
  );
  const orgAttachments = q.data?.attachments ?? [];
  const orgRootId = q.data?.roots?.[0]?.Id ?? "";
  type PolicyRow = { PolicySummary: { Id: string; Name: string; Type?: string; AwsManaged?: boolean; Description?: string }; Content?: string };
  const scpColumns = useMemo<AwsColumnDef<PolicyRow>[]>(
    () => [
      { id: "id", header: "Policy ID", alwaysVisible: true, sortValue: (p) => p.PolicySummary.Id, cell: (p) => <ResourceLabel type="scp"><AwsCopyableValue value={p.PolicySummary.Id} copyLabel="Policy ID" /></ResourceLabel> },
      { id: "name", header: "Name", sortValue: (p) => p.PolicySummary.Name, cell: (p) => p.PolicySummary.Name },
      { id: "managed", header: "Managed", sortValue: (p) => (p.PolicySummary.AwsManaged ? "AWS" : "Customer"), cell: (p) => (p.PolicySummary.AwsManaged ? "AWS" : "Customer") },
      {
        id: "targets",
        header: "Attached Targets",
        cell: (p) => {
          const tids = orgAttachments.filter((a) => a.policy_id === p.PolicySummary.Id).map((a) => a.target_id);
          return tids.length ? tids.join(", ") : "None";
        },
      },
      {
        id: "actions",
        header: "Actions",
        cell: (p) => (
          <SpaceBetween direction="horizontal" size="xs">
            <Button onClick={() => { setAttachPolicy(p.PolicySummary.Id); setAttachTarget(orgRootId); }}>
              Manage
            </Button>
            {!p.PolicySummary.AwsManaged && (
              <>
                <Button onClick={() => setEditScp({ id: p.PolicySummary.Id, name: p.PolicySummary.Name, description: p.PolicySummary.Description || "", content: p.Content || "{}" })}>
                  Edit
                </Button>
                <Button onClick={() => setConfirmAction({ title: `Delete SCP ${p.PolicySummary.Name}`, message: `Are you sure you want to delete SCP ${p.PolicySummary.Name} (${p.PolicySummary.Id})?`, fn: () => awsJson("organizations", "AWSOrganizationsV20161128", "DeletePolicy", { PolicyId: p.PolicySummary.Id }, "1.1") })}>
                  Delete
                </Button>
              </>
            )}
          </SpaceBetween>
        ),
      },
    ],
    [orgAttachments, orgRootId],
  );
  const acctCol = useAwsCollection({
    items: q.data?.accounts ?? [],
    columnDefinitions: acctColumns,
    trackBy: (a) => a.id,
    storageKey: "orgs.accounts",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter accounts",
    filteringProperties: [
      { key: "id", propertyLabel: "Account ID", getValue: (a) => a.id },
      { key: "name", propertyLabel: "Name", getValue: (a) => a.name },
      { key: "email", propertyLabel: "Email", getValue: (a) => a.email },
      { key: "status", propertyLabel: "Status", getValue: (a) => a.status },
    ],
    stickyHeader: false,
    emptyTitle: "No accounts",
    emptySubtitle: "No accounts in this organization.",
    tableLabel: "Organization accounts",
  });
  const ouCol = useAwsCollection({
    items: q.data?.ous ?? [],
    columnDefinitions: ouColumns,
    trackBy: (o) => o.id,
    storageKey: "orgs.ous",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter OUs",
    filteringProperties: [
      { key: "id", propertyLabel: "OU ID", getValue: (o) => o.id },
      { key: "name", propertyLabel: "Name", getValue: (o) => o.name },
    ],
    stickyHeader: false,
    emptyTitle: "No OUs",
    emptySubtitle: "No organizational units created.",
    tableLabel: "Organizational units",
  });
  const scpCol = useAwsCollection<PolicyRow>({
    items: (q.data?.policies ?? []) as PolicyRow[],
    columnDefinitions: scpColumns,
    trackBy: (p) => p.PolicySummary.Id,
    storageKey: "orgs.policies",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter policies",
    filteringProperties: [
      { key: "id", propertyLabel: "Policy ID", getValue: (p) => p.PolicySummary?.Id },
      { key: "name", propertyLabel: "Name", getValue: (p) => p.PolicySummary?.Name },
      { key: "type", propertyLabel: "Type", getValue: (p) => p.PolicySummary?.Type },
    ],
    stickyHeader: false,
    emptyTitle: "No policies",
    emptySubtitle: "No service control policies found.",
    tableLabel: "Service control policies",
  });
  const [err, setErr] = useState("");
  const [ouOpen, setOuOpen] = useState(false);
  const [ouName, setOuName] = useState("");
  const [acctOpen, setAcctOpen] = useState(false);
  const [acctName, setAcctName] = useState("");
  const [acctEmail, setAcctEmail] = useState("");
  const [scpOpen, setScpOpen] = useState(false);
  const [scpName, setScpName] = useState("");
  const [scpJson, setScpJson] = useState(
    '{\n  "Version": "2012-10-17",\n  "Statement": [{"Effect": "Deny", "Action": "ec2:TerminateInstances", "Resource": "*"}]\n}'
  );
  const [moveTarget, setMoveTarget] = useState<string>("");
  const [moveAcct, setMoveAcct] = useState<string>("");
  const [attachPolicy, setAttachPolicy] = useState<string>("");
  const [attachTarget, setAttachTarget] = useState<string>("");
  const [renameOU, setRenameOU] = useState<{ id: string; name: string } | null>(null);
  const [daAcct, setDaAcct] = useState("");
  const [daSvc, setDaSvc] = useState("guardduty.amazonaws.com");
  const [tagRes, setTagRes] = useState<{ id: string; key: string; val: string } | null>(null);
  const [editScp, setEditScp] = useState<{ id: string; name: string; description: string; content: string } | null>(null);
  const [confirmAction, setConfirmAction] = useState<{ title: string; message: string; fn: () => Promise<unknown> } | null>(null);

  const refresh = async () => {
    await qc.invalidateQueries({ queryKey: ["organizations"] });
    await qc.invalidateQueries({ queryKey: ["session"] });
  };

  const run = async (fn: () => Promise<unknown>): Promise<boolean> => {
    setErr("");
    try {
      await fn();
      await refresh();
      return true;
    } catch (e) {
      setErr(e instanceof Error ? e.message : "Operation failed");
      return false;
    }
  };

  if (q.isLoading) return <Box padding="l">Loading Organizations…</Box>;
  if (q.isError) {
    return (
      <Container header={<Header variant="h1">AWS Organizations</Header>}>
        <SpaceBetween size="m">
          <Alert type="error">
            {q.error instanceof Error ? q.error.message : "Failed to load Organizations overview"}
          </Alert>
          <Button onClick={() => q.refetch()}>Retry</Button>
        </SpaceBetween>
      </Container>
    );
  }
  const data = q.data;
  if (!data || !data.organization) {
    return (
      <Container header={<Header variant="h1">AWS Organizations</Header>}>
        <SpaceBetween size="m">
          {err && <Alert type="error">{err}</Alert>}
          <Box>No organization is enabled in this session yet.</Box>
          <Button variant="primary" onClick={() => run(setupOrganization)}>
            Create Organization
          </Button>
        </SpaceBetween>
      </Container>
    );
  }

  const rootID = data.roots[0]?.Id ?? "";
  const parentOptions = [
    { label: `Root (${rootID})`, value: rootID },
    ...data.ous.map((o) => ({ label: `OU: ${o.name} (${o.id})`, value: o.id })),
  ];
  const allTargets = [
    ...parentOptions,
    ...data.accounts.map((a) => ({ label: `Account: ${a.name} (${a.id})`, value: a.id })),
  ];

  if (acctOpen) {
    return (
      <AwsCreatePage
        title="Add an AWS account"
        description="Create a new member account in your AWS Organization."
        service="organizations"
        view="accounts"
        iconId="organizations"
        submitLabel="Create"
        submitDisabled={!acctName.trim() || !acctEmail.trim()}
        errorText={err || undefined}
        onCancel={() => { setAcctOpen(false); setErr(""); }}
        onSubmit={() => {
          void (async () => {
            if (await run(() => createOrgAccount(acctName, acctEmail))) {
              setAcctOpen(false);
              setAcctName("");
              setAcctEmail("");
            }
          })();
        }}
        summary={
          <Container header={<Header variant="h2">Account summary</Header>}>
            <KeyValuePairs
              items={[
                { label: "Account name", value: acctName.trim() || "—" },
                { label: "Email", value: acctEmail.trim() || "—" },
                { label: "Organization", value: data.organization.Id },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Member account details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Account Name">
              <Input value={acctName} onChange={({ detail }) => setAcctName(detail.value)} placeholder="Workload" />
            </FormField>
            <FormField label="Email" description="Must be unique across AWS Organizations.">
              <Input value={acctEmail} onChange={({ detail }) => setAcctEmail(detail.value)} placeholder="workload@arena.local" />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  if (scpOpen) {
    return (
      <AwsCreatePage
        title="Create Service Control Policy"
        description="Define guardrails that apply to accounts and OUs in your organization."
        service="organizations"
        view="policies"
        iconId="organizations"
        submitLabel="Create"
        submitDisabled={!scpName.trim()}
        errorText={err || undefined}
        onCancel={() => { setScpOpen(false); setErr(""); }}
        onSubmit={() => {
          void (async () => {
            if (await run(() => createSCP(scpName, "Custom SCP", scpJson))) {
              setScpOpen(false);
              setScpName("");
            }
          })();
        }}
      >
        <Container header={<Header variant="h2">Policy details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Policy Name">
              <Input value={scpName} onChange={({ detail }) => setScpName(detail.value)} placeholder="DenyTerminate" />
            </FormField>
            <FormField label="JSON Policy Document">
              <Textarea rows={12} className="aws-code-editor" value={scpJson} onChange={({ detail }) => setScpJson(detail.value)} />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  const anyModalOpen =
    ouOpen ||
    acctOpen ||
    scpOpen ||
    Boolean(moveAcct) ||
    Boolean(attachPolicy) ||
    renameOU !== null ||
    tagRes !== null ||
    editScp !== null ||
    confirmAction !== null;

  return (
    <SpaceBetween size="l">
      {err && !anyModalOpen && <Alert type="error" dismissible onDismiss={() => setErr("")}>{err}</Alert>}
      <Container
        header={
          <Header
            variant="h1"
            info={<AwsInfoLink service="organizations" view={activeView} />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant={activeView === "accounts" ? "primary" : "normal"} onClick={() => navigate("organizations", "accounts")}>
                  Accounts &amp; OUs
                </Button>
                <Button variant={activeView === "hierarchy" ? "primary" : "normal"} onClick={() => navigate("organizations", "hierarchy")}>
                  OU Tree
                </Button>
                <Button variant={activeView === "policies" ? "primary" : "normal"} onClick={() => navigate("organizations", "policies")}>
                  Policies (SCPs)
                </Button>
                <Button variant={activeView === "delegated" ? "primary" : "normal"} onClick={() => navigate("organizations", "delegated")}>
                  Delegated Admins
                </Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap">
              <ServiceIcon id="organizations" size="md" />
              <span>AWS Organizations</span>
            </span>
          </Header>
        }
      >
        <KeyValuePairs
          columns={3}
          items={[
            { label: "Organization ID", value: data.organization.Id },
            { label: "Management Account", value: data.organization.MasterAccountId },
            { label: "Root ID", value: rootID },
          ]}
        />
      </Container>

      {activeView === "accounts" && (
      <Table
        {...acctCol.tableProps}
        stickyHeader={false}
        selectedItems={data.accounts.filter((a) => a.id === selectedId)}
        onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.id ?? null)}
        header={
          <Header
            counter={acctCol.headerCounter}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button onClick={() => setOuOpen(true)}>Create OU</Button>
                <Button variant="primary" onClick={() => setAcctOpen(true)}>Create Account</Button>
              </SpaceBetween>
            }
          >
            Accounts
          </Header>
        }
      />
      )}

      {activeView === "accounts" && (
      <Table
        {...ouCol.tableProps}
        stickyHeader={false}
        selectedItems={data.ous.filter((o) => o.id === selectedId)}
        onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.id ?? null)}
        header={<Header counter={ouCol.headerCounter}>Organizational Units</Header>}
      />
      )}

      {activeView === "hierarchy" && (() => {
        const renderChildren = (parentID: string, visited = new Set<string>()): ReactNode => {
          if (visited.has(parentID)) return null;
          const nextVisited = new Set(visited);
          nextVisited.add(parentID);
          const childAccts = data.accounts.filter((a) => a.parent_id === parentID);
          const childOUs = data.ous.filter((o) => o.parent_id === parentID);
          return (
            <div className="org-tree-children">
              {childAccts.map((a) => (
                <div key={a.id} className="org-tree-node">
                  <ResourceLabel type="account" name={`${a.name} (${a.id})`} />
                  <Badge color={a.status === "SUSPENDED" ? "grey" : "green"}>{a.status}</Badge>
                </div>
              ))}
              {childOUs.map((o) => (
                <div key={o.id} className="org-tree-branch">
                  <div className="org-tree-node">
                    <ResourceLabel type="ou" name={`${o.name} (${o.id})`} />
                    {(data.attachments ?? []).filter((a) => a.target_id === o.id).map((a) => (
                      <Badge key={a.policy_id} color="blue">{a.policy_id}</Badge>
                    ))}
                  </div>
                  {renderChildren(o.id, nextVisited)}
                </div>
              ))}
            </div>
          );
        };
        return (
          <Container header={<Header variant="h2">Organization Hierarchy</Header>}>
            <div className="org-tree">
              <div className="org-tree-node org-tree-root">
                <ResourceLabel type="ou" name={`Root (${rootID})`} />
                {(data.attachments ?? []).filter((a) => a.target_id === rootID).map((a) => (
                  <Badge key={a.policy_id} color="blue">{a.policy_id}</Badge>
                ))}
              </div>
              {renderChildren(rootID)}
            </div>
          </Container>
        );
      })()}

      {activeView === "delegated" && (
        <Container header={<Header variant="h2">Delegated Administrators</Header>}>
          <SpaceBetween size="m">
            <SpaceBetween direction="horizontal" size="xs">
              <Select
                selectedOption={daAcct ? { value: daAcct, label: daAcct } : null}
                onChange={({ detail }) => setDaAcct(detail.selectedOption.value || "")}
                options={data.accounts.filter((a) => a.id !== data.organization?.MasterAccountId).map((a) => ({ value: a.id, label: `${a.name} (${a.id})` }))}
                placeholder="Select member account"
              />
              <div style={{ minWidth: 260 }}>
                <Input value={daSvc} onChange={({ detail }) => setDaSvc(detail.value)} placeholder="guardduty.amazonaws.com" />
              </div>
              <Button variant="primary" disabled={!daAcct || !daSvc.trim()} onClick={() => run(() => awsJson("organizations", "AWSOrganizationsV20161128", "RegisterDelegatedAdministrator", { AccountId: daAcct, ServicePrincipal: daSvc.trim() }, "1.1"))}>
                Register
              </Button>
            </SpaceBetween>
            <Table
              variant="embedded"
              items={data.delegated_admins ?? []}
              columnDefinitions={[
                { id: "id", header: "Account ID", cell: (d) => d.Id },
                { id: "name", header: "Name", cell: (d) => d.Name || "—" },
                { id: "svc", header: "Service principal", cell: (d) => <span className="aws-mono">{d.ServicePrincipal}</span> },
                { id: "rm", header: "Action", cell: (d) => <Button variant="inline-link" onClick={() => run(() => awsJson("organizations", "AWSOrganizationsV20161128", "DeregisterDelegatedAdministrator", { AccountId: d.Id, ServicePrincipal: d.ServicePrincipal }, "1.1"))}>Deregister</Button> },
              ]}
              empty={<Box>No delegated administrators registered.</Box>}
            />
          </SpaceBetween>
        </Container>
      )}

      <Modal
        visible={renameOU !== null}
        onDismiss={() => setRenameOU(null)}
        header={`Rename OU: ${renameOU?.id || ""}`}
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setRenameOU(null)}>Cancel</Button><Button variant="primary" disabled={!renameOU?.name.trim()} onClick={async () => { if (renameOU && await run(() => awsJson("organizations", "AWSOrganizationsV20161128", "UpdateOrganizationalUnit", { OrganizationalUnitId: renameOU.id, Name: renameOU.name.trim() }, "1.1"))) setRenameOU(null); }}>Save</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          {err && renameOU !== null && <Alert type="error" dismissible onDismiss={() => setErr("")}>{err}</Alert>}
          <FormField label="New OU name"><Input value={renameOU?.name || ""} onChange={({ detail }) => setRenameOU((x) => x ? { ...x, name: detail.value } : null)} /></FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={tagRes !== null}
        onDismiss={() => setTagRes(null)}
        header={`Tag resource: ${tagRes?.id || ""}`}
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setTagRes(null)}>Close</Button><Button variant="primary" disabled={!tagRes?.key.trim()} onClick={async () => { if (tagRes && await run(() => awsJson("organizations", "AWSOrganizationsV20161128", "TagResource", { ResourceId: tagRes.id, Tags: [{ Key: tagRes.key.trim(), Value: tagRes.val }] }, "1.1"))) setTagRes((t) => t ? { ...t, key: "", val: "" } : null); }}>Save tag</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          {err && tagRes !== null && <Alert type="error" dismissible onDismiss={() => setErr("")}>{err}</Alert>}
          <Table
            variant="embedded"
            items={tagRes ? (data.tags?.[tagRes.id] ?? []) : []}
            columnDefinitions={[
              { id: "k", header: "Key", cell: (t) => <span className="aws-mono">{t.Key}</span> },
              { id: "v", header: "Value", cell: (t) => t.Value },
              { id: "rm", header: "Action", cell: (t) => <Button variant="inline-link" onClick={() => tagRes && run(() => awsJson("organizations", "AWSOrganizationsV20161128", "UntagResource", { ResourceId: tagRes.id, TagKeys: [t.Key] }, "1.1"))}>Remove</Button> },
            ]}
            empty={<Box>No tags on this resource.</Box>}
          />
          <FormField label="Key"><Input value={tagRes?.key || ""} onChange={({ detail }) => setTagRes((t) => t ? { ...t, key: detail.value } : null)} /></FormField>
          <FormField label="Value"><Input value={tagRes?.val || ""} onChange={({ detail }) => setTagRes((t) => t ? { ...t, val: detail.value } : null)} /></FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={editScp !== null}
        onDismiss={() => setEditScp(null)}
        header={`Edit SCP: ${editScp?.id || ""}`}
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setEditScp(null)}>Cancel</Button><Button variant="primary" disabled={!editScp?.name.trim()} onClick={async () => { if (editScp && await run(async () => { JSON.parse(editScp.content); await awsJson("organizations", "AWSOrganizationsV20161128", "UpdatePolicy", { PolicyId: editScp.id, Name: editScp.name.trim(), Description: editScp.description, Content: editScp.content }, "1.1"); })) setEditScp(null); }}>Save changes</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          {err && editScp !== null && <Alert type="error" dismissible onDismiss={() => setErr("")}>{err}</Alert>}
          <FormField label="Policy Name"><Input value={editScp?.name || ""} onChange={({ detail }) => setEditScp((p) => p ? { ...p, name: detail.value } : null)} /></FormField>
          <FormField label="Description"><Input value={editScp?.description || ""} onChange={({ detail }) => setEditScp((p) => p ? { ...p, description: detail.value } : null)} /></FormField>
          <FormField label="JSON Policy Document"><Textarea rows={8} className="aws-code-editor" value={editScp?.content || ""} onChange={({ detail }) => setEditScp((p) => p ? { ...p, content: detail.value } : null)} /></FormField>
        </SpaceBetween>
      </Modal>

      {activeView === "policies" && (
      <Table
        {...scpCol.tableProps}
        stickyHeader={false}
        selectedItems={data.policies.filter((p) => p.PolicySummary.Id === selectedId)}
        onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.PolicySummary.Id ?? null)}
        header={
          <Header
            counter={scpCol.headerCounter}
            actions={<Button variant="primary" onClick={() => setScpOpen(true)}>Create SCP</Button>}
          >
            Service Control Policies
          </Header>
        }
      />
      )}

      <Modal
        visible={ouOpen}
        onDismiss={() => setOuOpen(false)}
        header="Create Organizational Unit"
        footer={
          <SpaceBetween direction="horizontal" size="xs">
            <Button onClick={() => setOuOpen(false)}>Cancel</Button>
            <Button
              variant="primary"
              onClick={async () => {
                if (await run(() => createOU(rootID, ouName))) {
                  setOuOpen(false);
                  setOuName("");
                }
              }}
            >
              Create
            </Button>
          </SpaceBetween>
        }
      >
        <SpaceBetween size="m">
          {err && ouOpen && <Alert type="error" dismissible onDismiss={() => setErr("")}>{err}</Alert>}
          <FormField label="OU Name">
            <Input value={ouName} onChange={({ detail }) => setOuName(detail.value)} placeholder="Production" />
          </FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={Boolean(moveAcct)}
        onDismiss={() => setMoveAcct("")}
        header={`Move Account ${moveAcct}`}
        footer={
          <SpaceBetween direction="horizontal" size="xs">
            <Button onClick={() => setMoveAcct("")}>Cancel</Button>
            <Button
              variant="primary"
              onClick={async () => {
                if (await run(() => moveOrgAccount(moveAcct, moveTarget))) {
                  setMoveAcct("");
                }
              }}
            >
              Move
            </Button>
          </SpaceBetween>
        }
      >
        <FormField label="Destination Parent">
          <Select
            options={parentOptions}
            selectedOption={parentOptions.find((o) => o.value === moveTarget) ?? null}
            onChange={({ detail }) => setMoveTarget(detail.selectedOption.value || "")}
          />
        </FormField>
      </Modal>

      <Modal
        visible={Boolean(attachPolicy)}
        onDismiss={() => setAttachPolicy("")}
        header={`Attach / Detach ${attachPolicy}`}
        footer={
          <SpaceBetween direction="horizontal" size="xs">
            <Button onClick={() => setAttachPolicy("")}>Close</Button>
            <Button
              onClick={async () => {
                if (await run(() => updateSCPAttachment("detach", attachPolicy, attachTarget))) {
                  setAttachPolicy("");
                }
              }}
            >
              Detach
            </Button>
            <Button
              variant="primary"
              onClick={async () => {
                if (await run(() => updateSCPAttachment("attach", attachPolicy, attachTarget))) {
                  setAttachPolicy("");
                }
              }}
            >
              Attach
            </Button>
          </SpaceBetween>
        }
      >
        <FormField label="Target">
          <Select
            options={allTargets}
            selectedOption={allTargets.find((o) => o.value === attachTarget) ?? null}
            onChange={({ detail }) => setAttachTarget(detail.selectedOption.value || "")}
          />
        </FormField>
      </Modal>
      <Modal
        visible={confirmAction !== null}
        onDismiss={() => setConfirmAction(null)}
        header={confirmAction?.title || "Confirm action"}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setConfirmAction(null)}>Cancel</Button>
              <Button
                variant="primary"
                onClick={async () => {
                  if (confirmAction && await run(confirmAction.fn)) {
                    setConfirmAction(null);
                  }
                }}
              >
                Confirm
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="s">
          {err && confirmAction !== null && <Alert type="error" dismissible onDismiss={() => setErr("")}>{err}</Alert>}
          <Box>{confirmAction?.message}</Box>
        </SpaceBetween>
      </Modal>

      <ExpandableSection
        headerText={`Trusted access for AWS services (${trustedQ.data?.length ?? 0})`}
        variant="container"
        expanded={trustedExpanded}
        onChange={({ detail }) => setTrustedExpanded(detail.expanded)}
      >
        <SpaceBetween size="m">
          <SpaceBetween direction="horizontal" size="xs">
            <Input
              value={servicePrincipalDraft}
              onChange={({ detail }) => setServicePrincipalDraft(detail.value)}
              placeholder="cloudtrail.amazonaws.com"
            />
            <Button
              variant="primary"
              disabled={!servicePrincipalDraft.trim()}
              onClick={async () => {
                if (
                  await run(() =>
                    awsJson("organizations", "AWSOrganizationsV20161128", "EnableAWSServiceAccess", {
                      ServicePrincipal: servicePrincipalDraft.trim(),
                    }),
                  )
                ) {
                  await trustedQ.refetch();
                }
              }}
            >
              Enable trusted access
            </Button>
          </SpaceBetween>
          <Table
            variant="embedded"
            loading={trustedQ.isFetching}
            items={trustedQ.data ?? []}
            trackBy="ServicePrincipal"
            columnDefinitions={[
              { id: "sp", header: "Service principal", cell: (s) => <span className="aws-mono">{s.ServicePrincipal}</span> },
              {
                id: "dt",
                header: "Enabled at",
                cell: (s) => (s.DateEnabled ? new Date(s.DateEnabled * 1000).toLocaleString() : "—"),
              },
              {
                id: "act",
                header: "Action",
                cell: (s) => (
                  <Button
                    onClick={async () => {
                      if (
                        await run(() =>
                          awsJson("organizations", "AWSOrganizationsV20161128", "DisableAWSServiceAccess", {
                            ServicePrincipal: s.ServicePrincipal,
                          }),
                        )
                      ) {
                        await trustedQ.refetch();
                      }
                    }}
                  >
                    Disable
                  </Button>
                ),
              },
            ]}
            empty={<Box textAlign="center">No trusted service principals enabled.</Box>}
          />
        </SpaceBetween>
      </ExpandableSection>
    </SpaceBetween>
  );
}
