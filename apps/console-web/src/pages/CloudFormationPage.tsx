import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Checkbox from "@cloudscape-design/components/checkbox";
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
import {
  apiGet,
  fetchCFNOverview,
  fetchCFNStackDetail,
  type CFNStack,
} from "../api";
import { awsQuery } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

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

  const [includeDeleted, setIncludeDeleted] = useState(false);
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

  const col = useResourceCollection({
    items: stacks,
    filterText: (s) => `${s.StackName} ${s.StackStatus} ${s.Description ?? ""}`,
    resetKey: `${activeRegion}-${includeDeleted}`,
  });

  const [selectedName, setSelectedName] = useState<string | null>(null);
  const lastDeepLinkRef = useRef<string | null>(null);
  const forceOpenRef = useRef(false);
  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;

  const selectedStack: CFNStack | undefined = selectedName
    ? stacks.find((s) => s.StackName === selectedName)
    : undefined;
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
      setSelectedName(match.StackName);
      setPanelOpenNonce((n) => n + 1);
    }
  }, [route.resourceId, activeRegion, stacks]);

  const detailQ = useQuery({
    queryKey: ["cfn-stack", activeRegion, detailLookupKey],
    queryFn: () => fetchCFNStackDetail(detailLookupKey!, activeRegion),
    enabled: Boolean(detailLookupKey),
  });

  // Create Stack modal
  const [createOpen, setCreateOpen] = useState(false);
  const [stackName, setStackName] = useState("");
  const [templateBody, setTemplateBody] = useState(STARTER_TEMPLATE);
  const [paramsText, setParamsText] = useState("");
  const [roleArn, setRoleArn] = useState("");
  const [validateMsg, setValidateMsg] = useState<string | null>(null);

  // Create Change Set modal
  const [csOpen, setCsOpen] = useState(false);
  const [csName, setCsName] = useState("");
  const [csTemplate, setCsTemplate] = useState("");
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
                setCsName(`cs-${Date.now().toString().slice(-4)}`);
                setCsTemplate(tpl || STARTER_TEMPLATE);
                setCsOpen(true);
              }}
            >
              Create change set
            </Button>
            <Button disabled={busy || stackObj.StackStatus === "DELETE_COMPLETE"} onClick={() => handleDeleteStack(stackObj.StackName)}>
              Delete stack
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
                        { label: "Stack ID", value: stackObj.StackId },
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
                        { id: "val", header: "Value", cell: (o) => o.OutputValue },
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
        TemplateBody: templateBody,
        "Capabilities.member.1": "CAPABILITY_NAMED_IAM",
      };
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

  const handleDeleteStack = async (name: string) => {
    setBusy(true);
    try {
      await awsQuery("cloudformation", "DeleteStack", { Version: "2010-05-15", StackName: name }, activeRegion);
      notifySuccess(`Deleting stack ${name}`);
      if (selectedName === name) setSelectedName(null);
      await refresh();
    } catch (e) {
      notifyError("DeleteStack failed", (e as Error).message);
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

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Infrastructure as code stacks, events, resources, templates, and change sets"
        actions={<Button iconName="refresh" onClick={() => refresh()}>Refresh</Button>}
      >
        <span style={{ display: "inline-flex", alignItems: "center", gap: 10 }}>
          <ServiceIcon id="cloudformation" size="md" />
          AWS CloudFormation
        </span>
      </Header>

      {errors.length > 0 && (
        <Alert type="warning" header="Some CloudFormation API calls returned errors">
          {errors.map(([k, v]) => (
            <div key={k}>
              <strong>{k}:</strong> {v}
            </div>
          ))}
        </Alert>
      )}

      <Table
        loading={q.isLoading}
        items={col.pageItems}
        filter={col.filterControl()} pagination={col.paginationControl()} preferences={col.preferencesControl()}
        selectionType="single"
        selectedItems={selectedStack ? [selectedStack] : []}
        onSelectionChange={({ detail }) => {
          const s = detail.selectedItems[0];
          setSelectedName(s?.StackName ?? null);
          if (s) {
            forceOpenRef.current = true;
            setPanelOpenNonce((n) => n + 1);
          }
        }}
        header={
          <Header
            counter={`(${stacks.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="s">
                <Checkbox checked={includeDeleted} onChange={({ detail }) => setIncludeDeleted(detail.checked)}>
                  Show deleted
                </Checkbox>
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
        columnDefinitions={[
          {
            id: "name",
            header: "Stack name",
            cell: (s) => (
              <Link
                href={`#cloudformation/stacks/${encodeURIComponent(s.StackName)}`}
                onFollow={(e) => {
                  e.preventDefault();
                  forceOpenRef.current = true;
                  setSelectedName(s.StackName);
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
            cell: (s) => (
              <StatusIndicator type={cfnStatusType(s.StackStatus)}>{s.StackStatus}</StatusIndicator>
            ),
          },
          { id: "desc", header: "Description", cell: (s) => s.Description || "—" },
          { id: "created", header: "Created", cell: (s) => s.CreationTime || "—" },
          {
            id: "actions",
            header: "Actions",
            cell: (s) =>
              s.StackStatus === "DELETE_COMPLETE" ? (
                "—"
              ) : (
                <Button variant="inline-link" disabled={busy} onClick={() => handleDeleteStack(s.StackName)}>
                  Delete
                </Button>
              ),
          },
        ]}
        empty={<Box color="text-body-secondary">No CloudFormation stacks found.</Box>}
      />

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create stack"
        size="large"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setCreateOpen(false)}>Cancel</Button>
              <Button onClick={handleValidate} loading={busy}>Validate template</Button>
              <Button variant="primary" loading={busy} disabled={!stackName.trim() || !templateBody.trim()} onClick={handleCreateStack}>
                Create stack
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          {validateMsg && (
            <Alert type={validateMsg.startsWith("Invalid") ? "error" : "success"}>{validateMsg}</Alert>
          )}
          <FormField label="Stack name">
            <Input value={stackName} onChange={({ detail }) => setStackName(detail.value)} placeholder="demo-stack" />
          </FormField>
          <FormField label="Template body (YAML or JSON)">
            <Textarea value={templateBody} onChange={({ detail }) => setTemplateBody(detail.value)} rows={10} />
          </FormField>
          <FormField label="Parameters (optional, one Key=Value per line)">
            <Textarea value={paramsText} onChange={({ detail }) => setParamsText(detail.value)} rows={3} placeholder="Env=dev" />
          </FormField>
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
        </SpaceBetween>
      </Modal>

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
    </SpaceBetween>
  );
}
