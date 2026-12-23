import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Checkbox from "@cloudscape-design/components/checkbox";
import Container from "@cloudscape-design/components/container";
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
import Wizard from "@cloudscape-design/components/wizard";
import {
  apiGet,
  fetchCFNOverview,
  fetchCFNStackDetail,
  type CFNStack,
} from "../api";
import { awsQuery } from "../awsClient";
import { CodeEditorPanel } from "../components/CodeEditorPanel";
import { ResourceLabel } from "../components/ResourceTable";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";

const STARTER_TEMPLATE = `AWSTemplateFormatVersion: '2010-09-09'
Description: Demo S3 bucket stack
Resources:
  DemoBucket:
    Type: AWS::S3::Bucket
    Properties:
      BucketName: arena-cfn-demo-bucket
Outputs:
  BucketName:
    Value: !Ref DemoBucket
`;

function cfnStatusType(status?: string): "success" | "error" | "in-progress" | "pending" {
  const s = status || "";
  if (s.endsWith("COMPLETE") && !s.includes("FAILED") && !s.includes("ROLLBACK")) return "success";
  if (s.includes("FAILED") || s.includes("ROLLBACK")) return "error";
  if (s.includes("IN_PROGRESS")) return "in-progress";
  return "pending";
}

export function CloudFormationPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel, splitPanelOpen } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  useLayoutContentType("table");

  const [includeDeleted, setIncludeDeleted] = useState(false);
  const [createStep, setCreateStep] = useState(0);
  const q = useQuery({
    queryKey: ["cfn-overview", activeRegion, includeDeleted],
    queryFn: () => fetchCFNOverview(includeDeleted, activeRegion),
    refetchInterval: (query) => {
      const list = query.state.data?.stacks ?? [];
      return list.some((s) => (s.StackStatus || "").endsWith("_IN_PROGRESS")) ? 2000 : false;
    },
  });
  const iamQ = useQuery({
    queryKey: ["iam-roles"],
    queryFn: () => apiGet<{ roles?: Array<{ arn: string; name: string }> }>("/api/console/iam/overview"),
  });

  const stacks = q.data?.stacks ?? [];
  const roles = iamQ.data?.roles ?? [];

  const lastDeepLinkRef = useRef<string | null>(null);
  const forceOpenRef = useRef(false);
  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;
  const selectStackRef = useRef<((items: readonly CFNStack[]) => void) | null>(null);
  const [deleteStacksModal, setDeleteStacksModal] = useState<CFNStack[] | null>(null);

  const stackColumns = useMemo<AwsColumnDef<CFNStack>[]>(
    () => [
      {
        id: "name",
        header: "Stack name",
        alwaysVisible: true,
        sortValue: (s) => s.StackName,
        cell: (s) => (
          <Link
            href={`#cloudformation/stacks/${encodeURIComponent(s.StackName)}`}
            onFollow={(e) => {
              e.preventDefault();
              forceOpenRef.current = true;
              selectStackRef.current?.([s]);
              setPanelOpenNonce((n) => n + 1);
            }}
          >
            <ResourceLabel type="cfn-stack" name={s.StackName} />
          </Link>
        ),
      },
      {
        id: "status",
        header: "Status",
        sortValue: (s) => s.StackStatus || "",
        cell: (s) => (
          <StatusIndicator type={cfnStatusType(s.StackStatus)}>{s.StackStatus}</StatusIndicator>
        ),
      },
      { id: "desc", header: "Description", sortValue: (s) => s.Description || "", cell: (s) => s.Description || "—" },
      { id: "created", header: "Created", sortValue: (s) => s.CreationTime || "", cell: (s) => s.CreationTime || "—" },
      { id: "id", header: "Stack ID", defaultVisible: false, sortValue: (s) => s.StackId || "", cell: (s) => <AwsCopyableValue value={s.StackId} copyLabel="Stack ID" /> },
    ],
    [],
  );

  const col = useAwsCollection<CFNStack>({
    items: stacks,
    columnDefinitions: stackColumns,
    trackBy: (s) => s.StackName,
    storageKey: "cfn.stacks",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter stacks",
    filteringProperties: [
      { key: "name", propertyLabel: "Stack name", getValue: (s) => s.StackName },
      { key: "status", propertyLabel: "Status", getValue: (s) => s.StackStatus },
      { key: "description", propertyLabel: "Description", getValue: (s) => s.Description },
    ],
    resetKey: `${activeRegion}-${includeDeleted}`,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No stacks",
    emptySubtitle: "No CloudFormation stacks found.",
    emptyAction: (
      <Button
        variant="primary"
        onClick={() => {
          setStackName("");
          setTemplateBody(STARTER_TEMPLATE);
          setParamsText("");
          setRoleArn("");
          setValidateMsg(null);
          setCreateOpen(true);
        }}
      >
        Create stack
      </Button>
    ),
    tableLabel: "CloudFormation stacks",
  });
  selectStackRef.current = col.setSelectedItems;

  const selectedStack: CFNStack | undefined = col.selectedItems.length === 1 ? col.selectedItems[0] : undefined;
  const selectedName = selectedStack?.StackName ?? null;
  const detailLookupKey = selectedStack?.StackId || selectedName;

  useEffect(() => {
    const rid = route.resourceId;
    if (!rid) {
      lastDeepLinkRef.current = null;
      return;
    }
    const key = `${activeRegion}:${rid}`;
    if (lastDeepLinkRef.current === key) return;
    const match = stacks.find((s) => s.StackName === rid || s.StackId === rid);
    if (match) {
      lastDeepLinkRef.current = key;
      forceOpenRef.current = true;
      col.setSelectedItems([match]);
      setPanelOpenNonce((n) => n + 1);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [route.resourceId, activeRegion, stacks]);

  const detailQ = useQuery({
    queryKey: ["cfn-stack", activeRegion, detailLookupKey],
    queryFn: () => fetchCFNStackDetail(detailLookupKey!, activeRegion),
    enabled: Boolean(detailLookupKey),
  });

  // Create Stack modal
  const [createOpen, setCreateOpen] = useState(false);
  const [stackName, setStackName] = useState("");
  const [drifts, setDrifts] = useState<Array<{ logicalId: string; physicalId: string; type: string; status: string }>>([]);
  const [termProtMap, setTermProtMap] = useState<Record<string, boolean>>({});
  const [templateBody, setTemplateBody] = useState(STARTER_TEMPLATE);
  const [paramsText, setParamsText] = useState("");
  const [roleArn, setRoleArn] = useState("");
  const [validateMsg, setValidateMsg] = useState<string | null>(null);

  // Create Change Set modal
  const [csOpen, setCsOpen] = useState(false);
  const [csName, setCsName] = useState("");
  const [csTemplate, setCsTemplate] = useState("");
  const [templateURL, setTemplateURL] = useState("");
  const [updOpen, setUpdOpen] = useState(false);
  const [updTemplate, setUpdTemplate] = useState(STARTER_TEMPLATE);
  const [updURL, setUpdURL] = useState("");
  const [busy, setBusy] = useState(false);

  const refresh = () => {
    qc.invalidateQueries({ queryKey: ["cfn-overview"] });
    qc.invalidateQueries({ queryKey: ["cfn-stack"] });
  };

  useEffect(() => {
    if (!selectedStack) {
      clearSplitPanel();
      return;
    }
    const det = detailQ.data;
    const stackObj = det?.stack || selectedStack;
    const resources = det?.resources ?? [];
    const events = det?.events ?? [];
    const tpl = det?.template_body ?? "";
    const changeSets = det?.change_sets ?? [];

    const shouldOpen = splitOpenRef.current || forceOpenRef.current;
    forceOpenRef.current = false;

    setSplitPanel({
      header: stackObj.StackName,
      open: shouldOpen,
      content: (
        <SpaceBetween size="m">
          {detailQ.isError && (
            <Alert type="error">Failed to load stack details: {(detailQ.error as Error)?.message}</Alert>
          )}
          {det?.errors && Object.keys(det.errors).length > 0 && (
            <Alert type="warning" header="Some CloudFormation detail calls returned errors">
              {Object.entries(det.errors).map(([k, v]) => (
                <div key={k}>
                  <strong>{k}:</strong> {v}
                </div>
              ))}
            </Alert>
          )}
          <SpaceBetween direction="horizontal" size="xs">
            <Button
              disabled={stackObj.StackStatus === "DELETE_COMPLETE"}
              onClick={() => {
                setUpdTemplate(tpl || STARTER_TEMPLATE);
                setUpdURL("");
                setUpdOpen(true);
              }}
            >
              Update stack
            </Button>
            <Button
              disabled={stackObj.StackStatus === "DELETE_COMPLETE"}
              onClick={() => {
                setCsName(`cs-${Date.now().toString().slice(-4)}`);
                setCsTemplate(tpl || STARTER_TEMPLATE);
                setCsOpen(true);
              }}
            >
              Create change set
            </Button>
            <Button disabled={busy || stackObj.StackStatus === "DELETE_COMPLETE"} onClick={() => setDeleteStacksModal([stackObj])}>
              Delete stack
            </Button>
            <Button
              disabled={busy || stackObj.StackStatus === "DELETE_COMPLETE"}
              onClick={async () => {
                setBusy(true);
                try {
                  await awsQuery("cloudformation", "DetectStackDrift", { StackName: stackObj.StackName }, activeRegion);
                  const xml = await awsQuery("cloudformation", "DescribeStackResourceDrifts", { StackName: stackObj.StackName }, activeRegion);
                  const members = xml.match(/<member>[\s\S]*?<\/member>/g) ?? [];
                  const tag = (m: string, name: string) => m.match(new RegExp(`<${name}>([\\s\\S]*?)</${name}>`))?.[1]?.trim() ?? "";
                  setDrifts(members.map((m) => ({
                    logicalId: tag(m, "LogicalResourceId"),
                    physicalId: tag(m, "PhysicalResourceId"),
                    type: tag(m, "ResourceType"),
                    status: tag(m, "StackResourceDriftStatus"),
                  })).filter((d) => d.logicalId));
                  notifySuccess(`Drift detection complete for ${stackObj.StackName}`);
                } catch (e) {
                  notifyError("Detect drift failed", String(e));
                } finally {
                  setBusy(false);
                }
              }}
            >
              Detect drift
            </Button>
            <Button
              disabled={busy || stackObj.StackStatus === "DELETE_COMPLETE"}
              onClick={async () => {
                const next = !termProtMap[stackObj.StackName];
                setBusy(true);
                try {
                  await awsQuery("cloudformation", "UpdateTerminationProtection", {
                    StackName: stackObj.StackName,
                    EnableTerminationProtection: next ? "true" : "false",
                  }, activeRegion);
                  setTermProtMap((prev) => ({ ...prev, [stackObj.StackName]: next }));
                  notifySuccess(`${next ? "Enabled" : "Disabled"} termination protection for ${stackObj.StackName}`);
                } catch (e) {
                  notifyError("Update termination protection failed", String(e));
                } finally {
                  setBusy(false);
                }
              }}
            >
              {termProtMap[stackObj.StackName] ? "Disable termination protection" : "Enable termination protection"}
            </Button>
          </SpaceBetween>
          <Tabs
            tabs={[
              {
                id: "info",
                label: "Stack info & Outputs",
                content: (
                  <SpaceBetween size="m">
                    <KeyValuePairs
                      columns={2}
                      items={[
                        { label: "Stack ID", value: <AwsCopyableValue value={stackObj.StackId} copyLabel="Stack ID" /> },
                        {
                          label: "Status",
                          value: (
                            <StatusIndicator type={cfnStatusType(stackObj.StackStatus)}>
                              {stackObj.StackStatus}
                            </StatusIndicator>
                          ),
                        },
                        { label: "Description", value: stackObj.Description || "—" },
                        { label: "Status reason", value: stackObj.StackStatusReason || "—" },
                      ]}
                    />
                    <Table
                      variant="embedded"
                      header={<Header counter={`(${stackObj.Outputs?.length ?? 0})`}>Outputs</Header>}
                      items={stackObj.Outputs ?? []}
                      columnDefinitions={[
                        { id: "key", header: "Key", cell: (o) => o.OutputKey },
                        { id: "val", header: "Value", cell: (o) => <AwsCopyableValue value={o.OutputValue} copyLabel="Output value" /> },
                        { id: "exp", header: "Export", cell: (o) => o.ExportName || "—" },
                      ]}
                      empty={<Box color="text-body-secondary">No stack outputs.</Box>}
                    />
                    <Table
                      variant="embedded"
                      header={<Header counter={`(${stackObj.Parameters?.length ?? 0})`}>Parameters</Header>}
                      items={stackObj.Parameters ?? []}
                      columnDefinitions={[
                        { id: "key", header: "Key", cell: (p) => p.ParameterKey },
                        { id: "val", header: "Value", cell: (p) => p.ParameterValue },
                      ]}
                      empty={<Box color="text-body-secondary">No parameters.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
              {
                id: "events",
                label: `Events (${events.length})`,
                content: (
                  <Table
                    variant="embedded"
                    items={events}
                    columnDefinitions={[
                      { id: "ts", header: "Timestamp", cell: (e) => e.Timestamp || "—" },
                      { id: "lid", header: "Logical ID", cell: (e) => e.LogicalResourceId },
                      { id: "type", header: "Type", cell: (e) => e.ResourceType || "—" },
                      {
                        id: "status",
                        header: "Status",
                        cell: (e) => (
                          <StatusIndicator type={cfnStatusType(e.ResourceStatus)}>
                            {e.ResourceStatus || "—"}
                          </StatusIndicator>
                        ),
                      },
                      { id: "reason", header: "Reason", cell: (e) => e.ResourceStatusReason || "—" },
                    ]}
                    empty={<Box color="text-body-secondary">No events recorded.</Box>}
                  />
                ),
              },
              {
                id: "resources",
                label: `Resources (${resources.length})`,
                content: (
                  <Table
                    variant="embedded"
                    items={resources}
                    columnDefinitions={[
                      { id: "lid", header: "Logical ID", cell: (r) => r.LogicalResourceId },
                      { id: "pid", header: "Physical ID", cell: (r) => r.PhysicalResourceId || "—" },
                      { id: "type", header: "Type", cell: (r) => r.ResourceType },
                      {
                        id: "status",
                        header: "Status",
                        cell: (r) => (
                          <StatusIndicator type={cfnStatusType(r.ResourceStatus)}>
                            {r.ResourceStatus}
                          </StatusIndicator>
                        ),
                      },
                    ]}
                    empty={<Box color="text-body-secondary">No resources in stack.</Box>}
                  />
                ),
              },
              {
                id: "drift",
                label: `Drift (${drifts.length})`,
                content: (
                  <Table
                    variant="embedded"
                    items={drifts}
                    trackBy="logicalId"
                    columnDefinitions={[
                      { id: "lid", header: "Logical ID", cell: (d) => d.logicalId },
                      { id: "pid", header: "Physical ID", cell: (d) => d.physicalId || "—" },
                      { id: "type", header: "Type", cell: (d) => d.type },
                      {
                        id: "st",
                        header: "Drift status",
                        cell: (d) => (
                          <StatusIndicator type={d.status === "IN_SYNC" ? "success" : "warning"}>
                            {d.status}
                          </StatusIndicator>
                        ),
                      },
                    ]}
                    empty={<Box color="text-body-secondary">Run Detect drift to check resource state.</Box>}
                  />
                ),
              },
              {
                id: "template",
                label: "Template",
                content: (
                  <SpaceBetween size="xs">
                    <Button
                      onClick={async () => {
                        try {
                          if (!navigator.clipboard?.writeText) {
                            throw new Error("Clipboard API unavailable");
                          }
                          await navigator.clipboard.writeText(tpl);
                          notifySuccess("Copied template to clipboard");
                        } catch (e) {
                          notifyError("Copy failed", (e as Error).message);
                        }
                      }}
                    >
                      Copy template
                    </Button>
                    <Box variant="code">
                      <pre style={{ margin: 0, maxHeight: 320, overflow: "auto", whiteSpace: "pre-wrap" }}>
                        {tpl || "(empty template)"}
                      </pre>
                    </Box>
                  </SpaceBetween>
                ),
              },
              {
                id: "changesets",
                label: `Change sets (${changeSets.length})`,
                content: (
                  <SpaceBetween size="m">
                    {changeSets.length === 0 ? (
                      <Box color="text-body-secondary">No change sets created for this stack.</Box>
                    ) : (
                      changeSets.map((cs) => (
                        <Box key={cs.ChangeSetId || cs.ChangeSetName} padding="s">
                          <SpaceBetween size="xs">
                            <Header
                              variant="h3"
                              actions={
                                <SpaceBetween direction="horizontal" size="xs">
                                  <Button
                                    variant="primary"
                                    disabled={busy || cs.Status !== "CREATE_COMPLETE"}
                                    onClick={() => handleExecuteCS(stackObj.StackName, cs.ChangeSetName)}
                                  >
                                    Execute
                                  </Button>
                                  <Button
                                    disabled={busy}
                                    onClick={() => handleDeleteCS(stackObj.StackName, cs.ChangeSetName)}
                                  >
                                    Delete
                                  </Button>
                                </SpaceBetween>
                              }
                            >
                              <ResourceLabel type="cfn-changeset" name={cs.ChangeSetName} />
                            </Header>
                            <StatusIndicator type={cfnStatusType(cs.Status)}>
                              {cs.Status || "UNKNOWN"} {cs.StatusReason ? `— ${cs.StatusReason}` : ""}
                            </StatusIndicator>
                            <Table
                              variant="embedded"
                              items={cs.Changes ?? []}
                              columnDefinitions={[
                                { id: "action", header: "Action", cell: (c) => c.Action },
                                { id: "lid", header: "Logical ID", cell: (c) => c.LogicalResourceId },
                                { id: "type", header: "Resource type", cell: (c) => c.ResourceType },
                                { id: "repl", header: "Replacement", cell: (c) => c.Replacement || "—" },
                              ]}
                              empty={<Box color="text-body-secondary">No resource changes detected.</Box>}
                            />
                          </SpaceBetween>
                        </Box>
                      ))
                    )}
                  </SpaceBetween>
                ),
              },
            ]}
          />
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedName, stacks, detailQ.data, detailQ.isError, panelOpenNonce, busy, activeRegion]);

  const handleValidate = async () => {
    setBusy(true);
    setValidateMsg(null);
    try {
      await awsQuery(
        "cloudformation",
        "ValidateTemplate",
        { Version: "2010-05-15", TemplateBody: templateBody },
        activeRegion,
      );
      setValidateMsg("Template is valid.");
    } catch (e) {
      setValidateMsg(`Invalid: ${(e as Error).message}`);
    } finally {
      setBusy(false);
    }
  };

  const handleCreateStack = async () => {
    setBusy(true);
    try {
      const params: Record<string, string> = {
        Version: "2010-05-15",
        StackName: stackName.trim(),
        "Capabilities.member.1": "CAPABILITY_NAMED_IAM",
      };
      if (templateURL.trim()) {
        params.TemplateURL = templateURL.trim();
      } else {
        params.TemplateBody = templateBody;
      }
      if (roleArn) params.RoleARN = roleArn;
      const lines = paramsText
        .split("\n")
        .map((l) => l.trim())
        .filter(Boolean);
      let paramIdx = 1;
      lines.forEach((line) => {
        const eq = line.indexOf("=");
        if (eq > 0) {
          params[`Parameters.member.${paramIdx}.ParameterKey`] = line.slice(0, eq).trim();
          params[`Parameters.member.${paramIdx}.ParameterValue`] = line.slice(eq + 1).trim();
          paramIdx += 1;
        }
      });
      await awsQuery("cloudformation", "CreateStack", params, activeRegion);
      notifySuccess(`Creating stack ${stackName.trim()}`);
      setCreateOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateStack failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleCreateCS = async () => {
    if (!selectedName) return;
    setBusy(true);
    try {
      await awsQuery(
        "cloudformation",
        "CreateChangeSet",
        {
          Version: "2010-05-15",
          StackName: selectedName,
          ChangeSetName: csName.trim(),
          TemplateBody: csTemplate,
          "Capabilities.member.1": "CAPABILITY_NAMED_IAM",
        },
        activeRegion,
      );
      notifySuccess(`Created change set ${csName.trim()}`);
      setCsOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateChangeSet failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleExecuteCS = async (sName: string, cName: string) => {
    setBusy(true);
    try {
      await awsQuery(
        "cloudformation",
        "ExecuteChangeSet",
        { Version: "2010-05-15", StackName: sName, ChangeSetName: cName },
        activeRegion,
      );
      notifySuccess(`Executed change set ${cName}`);
      await refresh();
    } catch (e) {
      notifyError("ExecuteChangeSet failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteCS = async (sName: string, cName: string) => {
    setBusy(true);
    try {
      await awsQuery(
        "cloudformation",
        "DeleteChangeSet",
        { Version: "2010-05-15", StackName: sName, ChangeSetName: cName },
        activeRegion,
      );
      notifySuccess(`Deleted change set ${cName}`);
      await refresh();
    } catch (e) {
      notifyError("DeleteChangeSet failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const errors = Object.entries(q.data?.errors ?? {});
  const deletableSelected = col.selectedItems.filter((s) => s.StackStatus !== "DELETE_COMPLETE");

  if (createOpen) {
    return (
      <Wizard
        activeStepIndex={createStep}
        onNavigate={({ detail }) => setCreateStep(detail.requestedStepIndex)}
        onCancel={() => { setCreateOpen(false); setCreateStep(0); }}
        onSubmit={() => { setCreateStep(0); void handleCreateStack(); }}
        isLoadingNextStep={busy}
        submitButtonText="Create stack"
        i18nStrings={{
          stepNumberLabel: (n) => `Step ${n}`,
          collapsedStepsLabel: (n, total) => `Step ${n} of ${total}`,
          cancelButton: "Cancel",
          previousButton: "Previous",
          nextButton: "Next",
          submitButton: "Create stack",
          optional: "optional",
        }}
        steps={[
          {
            title: "Specify template",
            description: "Provide a CloudFormation YAML or JSON template.",
            content: (
              <Container
                header={
                  <Header
                    variant="h2"
                    actions={<Button onClick={handleValidate} loading={busy}>Validate template</Button>}
                  >
                    Template source
                  </Header>
                }
              >
                <SpaceBetween size="m">
                  {validateMsg && (
                    <Alert type={validateMsg.startsWith("Invalid") ? "error" : "success"}>{validateMsg}</Alert>
                  )}
                  <FormField label="Amazon S3 template URL (optional — overrides template body)">
                    <Input value={templateURL} onChange={({ detail }) => setTemplateURL(detail.value)} placeholder="s3://my-bucket/template.yaml" />
                  </FormField>
                  <FormField label="Template body (YAML or JSON)">
                    <CodeEditorPanel value={templateBody} language={templateBody.trim().startsWith("{") ? "json" : "yaml"} onChange={setTemplateBody} rows={14} ariaLabel="CloudFormation template body" />
                  </FormField>
                </SpaceBetween>
              </Container>
            ),
          },
          {
            title: "Specify stack details",
            description: "Enter a stack name and template parameters.",
            content: (
              <Container header={<Header variant="h2">Stack details</Header>}>
                <SpaceBetween size="m">
                  <FormField label="Stack name">
                    <Input value={stackName} onChange={({ detail }) => setStackName(detail.value)} placeholder="demo-stack" />
                  </FormField>
                  <FormField label="Parameters (optional, one Key=Value per line)">
                    <Textarea value={paramsText} onChange={({ detail }) => setParamsText(detail.value)} rows={5} placeholder="Env=dev" />
                  </FormField>
                </SpaceBetween>
              </Container>
            ),
          },
          {
            title: "Configure stack options",
            isOptional: true,
            description: "Choose an IAM service role for CloudFormation operations.",
            content: (
              <Container header={<Header variant="h2">Permissions</Header>}>
                <FormField label="IAM service role (optional)">
                  <Select
                    selectedOption={roleArn ? { value: roleArn, label: roleArn } : { value: "", label: "(none)" }}
                    onChange={({ detail }) => setRoleArn(detail.selectedOption.value || "")}
                    options={[
                      { value: "", label: "(none)" },
                      ...roles.map((r) => ({ value: r.arn, label: `${r.name} (${r.arn})` })),
                    ]}
                  />
                </FormField>
              </Container>
            ),
          },
          {
            title: "Review and submit",
            description: "Review your stack configuration before creating.",
            content: (
              <Container header={<Header variant="h2">Stack review</Header>}>
                <KeyValuePairs
                  columns={2}
                  items={[
                    { label: "Stack name", value: stackName.trim() || "—" },
                    { label: "IAM service role", value: roleArn || "(none)" },
                    { label: "Template size", value: `${templateBody.length} bytes` },
                    { label: "Parameters", value: paramsText.trim() ? `${paramsText.trim().split(/\r?\n/).length} defined` : "None" },
                  ]}
                />
              </Container>
            ),
          },
        ]}
      />
    );
  }

  return (
    <SpaceBetween size="l">
      {errors.length > 0 && (
        <Alert type="warning" header="Some CloudFormation API calls returned errors">
          {errors.map(([k, v]) => (
            <div key={k}>
              <strong>{k}:</strong> {v}
            </div>
          ))}
        </Alert>
      )}

      <Table<CFNStack>
        {...col.tableProps}
        stickyHeader={false}
        onSelectionChange={({ detail }) => {
          col.setSelectedItems(detail.selectedItems);
          if (detail.selectedItems.length === 1) {
            forceOpenRef.current = true;
            setPanelOpenNonce((n) => n + 1);
          }
        }}
        header={
          <Header
            variant="h1"
            counter={col.headerCounter}
            info={<AwsInfoLink service="cloudformation" view="stacks" />}
            description="Infrastructure as code stacks, events, resources, templates, and change sets"
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Checkbox checked={includeDeleted} onChange={({ detail }) => setIncludeDeleted(detail.checked)}>
                  Show deleted
                </Checkbox>
                <Button iconName="refresh" onClick={() => refresh()} />
                <ButtonDropdown
                  disabled={deletableSelected.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteStacksModal([...deletableSelected]);
                  }}
                  items={[{ id: "delete", text: deletableSelected.length > 1 ? `Delete stacks (${deletableSelected.length})` : "Delete" }]}
                >
                  Actions
                </ButtonDropdown>
                <Button
                  variant="primary"
                  onClick={() => {
                    setStackName("");
                    setTemplateBody(STARTER_TEMPLATE);
                    setParamsText("");
                    setRoleArn("");
                    setValidateMsg(null);
                    setCreateOpen(true);
                  }}
                >
                  Create stack
                </Button>
              </SpaceBetween>
            }
          >
            Stacks
          </Header>
        }
      />

      <Modal
        visible={csOpen}
        onDismiss={() => setCsOpen(false)}
        header={`Create change set for ${selectedName ?? ""}`}
        size="large"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setCsOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} disabled={!csName.trim() || !csTemplate.trim()} onClick={handleCreateCS}>
                Create change set
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Change set name">
            <Input value={csName} onChange={({ detail }) => setCsName(detail.value)} />
          </FormField>
          <FormField label="Updated template body">
            <Textarea value={csTemplate} onChange={({ detail }) => setCsTemplate(detail.value)} rows={10} />
          </FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={updOpen}
        onDismiss={() => setUpdOpen(false)}
        size="large"
        header={`Update stack: ${selectedName || ""}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setUpdOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!selectedName || (!updURL.trim() && !updTemplate.trim())}
                onClick={async () => {
                  if (!selectedName) return;
                  setBusy(true);
                  try {
                    const params: Record<string, string> = {
                      Version: "2010-05-15",
                      StackName: selectedName,
                      "Capabilities.member.1": "CAPABILITY_NAMED_IAM",
                    };
                    if (updURL.trim()) params.TemplateURL = updURL.trim();
                    else params.TemplateBody = updTemplate;
                    await awsQuery("cloudformation", "UpdateStack", params, activeRegion);
                    notifySuccess(`Updated stack ${selectedName}`);
                    setUpdOpen(false);
                    await refresh();
                  } catch (e) {
                    notifyError("UpdateStack failed", (e as Error).message);
                  } finally {
                    setBusy(false);
                  }
                }}
              >
                Update stack
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Amazon S3 template URL (optional — overrides template body)">
            <Input value={updURL} onChange={({ detail }) => setUpdURL(detail.value)} placeholder="s3://my-bucket/template.yaml" />
          </FormField>
          <FormField label="Updated template body (YAML or JSON)">
            <CodeEditorPanel value={updTemplate} language={updTemplate.trim().startsWith("{") ? "json" : "yaml"} onChange={setUpdTemplate} rows={12} ariaLabel="Updated CloudFormation template" />
          </FormField>
        </SpaceBetween>
      </Modal>

      <AwsConfirmDeleteModal
        visible={deleteStacksModal !== null}
        title={`Delete stack${(deleteStacksModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="stack"
        resourceNames={(deleteStacksModal ?? []).map((s) => s.StackName)}
        confirmWord={(deleteStacksModal?.length ?? 0) === 1 ? deleteStacksModal![0].StackName : "delete"}
        loading={busy}
        onDismiss={() => setDeleteStacksModal(null)}
        onConfirm={async () => {
          const items = deleteStacksModal ?? [];
          if (items.length === 0) return;
          setBusy(true);
          try {
            for (const s of items) {
              await awsQuery("cloudformation", "DeleteStack", { Version: "2010-05-15", StackName: s.StackName }, activeRegion);
            }
            notifySuccess(`Deleting ${items.length} stack(s)`);
            col.setSelectedItems([]);
            setDeleteStacksModal(null);
            await refresh();
          } catch (e) {
            notifyError("DeleteStack failed", (e as Error).message);
          } finally {
            setBusy(false);
          }
        }}
      />
    </SpaceBetween>
  );
}
