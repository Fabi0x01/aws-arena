import { useEffect, useState } from "react";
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
import Multiselect from "@cloudscape-design/components/multiselect";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import {
  apiGet,
  apiPost,
  createLambdaFunction,
  deleteLambdaFunction,
  fetchLambdaFunctions,
  invokeLambdaFunction,
} from "../api";
import { awsRest, prettyJson } from "../awsClient";
import type { CapabilityManifest } from "../capabilities";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";
import { useVPCOverview } from "./VPCPage";

const STARTER_PY = `def handler(event, context):\n    return {"statusCode": 200, "body": f"Hello {event.get('name', 'AWS Arena')}!"}\n`;
const STARTER_JS = `export const handler = async (event) => {\n  return { statusCode: 200, body: "Hello from Node.js!" };\n};\n`;

interface LambdaDetailResp {
  detail?: {
    Configuration?: {
      FunctionName?: string;
      FunctionArn?: string;
      Runtime?: string;
      Handler?: string;
      Role?: string;
      Timeout?: number;
      MemorySize?: number;
      Environment?: { Variables?: Record<string, string> };
      VpcConfig?: { SubnetIds?: string[]; SecurityGroupIds?: string[] };
    };
  };
  policy?: string;
  code_files?: Record<string, string>;
}

export function LambdaPage({ manifest: _manifest }: { manifest?: CapabilityManifest }) {
  const { route, navigate, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view || "functions";
  const activeFnName = route.resourceId;

  const listQ = useQuery({ queryKey: ["lambda", activeRegion], queryFn: () => fetchLambdaFunctions(activeRegion) });
  const iamQ = useQuery({
    queryKey: ["iam"],
    queryFn: () => apiGet<{ roles?: Array<{ arn: string; name: string }> }>("/api/console/iam/overview"),
  });
  const vpcQ = useVPCOverview();

  const functions = listQ.data?.functions ?? [];
  const esms = listQ.data?.event_sources ?? [];
  const esmCol = useResourceCollection({
    items: esms,
    filterText: (e) => `${e.FunctionName} ${e.EventSourceArn} ${e.State}`,
    resetKey: activeRegion,
  });
  const fnCol = useResourceCollection({
    items: functions,
    filterText: (f) => `${f.FunctionName} ${f.Runtime} ${f.State || ""}`,
    resetKey: activeRegion,
  });
  const roles = iamQ.data?.roles ?? [];
  const subnets = vpcQ.data?.subnets ?? [];
  const sgs = vpcQ.data?.security_groups ?? [];

  const [selectedName, setSelectedName] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  // Create function modal
  const [createOpen, setCreateOpen] = useState(false);
  const [fnName, setFnName] = useState("");
  const [fnRuntime, setFnRuntime] = useState("python3.12");
  const [fnHandler, setFnHandler] = useState("index.handler");
  const [fnRole, setFnRole] = useState("");
  const [fnCode, setFnCode] = useState(STARTER_PY);

  // Detail state
  const detailQ = useQuery({
    queryKey: ["lambda-detail", activeRegion, activeFnName],
    queryFn: () => apiGet<LambdaDetailResp>(`/api/console/lambda/functions/${encodeURIComponent(activeFnName!)}/detail?region=${encodeURIComponent(activeRegion)}`),
    enabled: Boolean(activeFnName),
  });
  const logsQ = useQuery({
    queryKey: ["lambda-logs", activeRegion, activeFnName],
    queryFn: async () => {
      const lg = `/aws/lambda/${activeFnName}`;
      const streamsResp = await apiGet<{ logStreams?: Array<{ logStreamName?: string }> }>(
        `/api/console/logs/streams?logGroupName=${encodeURIComponent(lg)}&region=${encodeURIComponent(activeRegion)}`,
      );
      const stream = streamsResp.logStreams?.[0]?.logStreamName;
      if (!stream) return { logGroup: lg, stream: "", events: [] as Array<{ timestamp?: number; message?: string }> };
      const evResp = await apiGet<{ events?: Array<{ timestamp?: number; message?: string }> }>(
        `/api/console/logs/events?logGroupName=${encodeURIComponent(lg)}&logStreamName=${encodeURIComponent(stream)}&region=${encodeURIComponent(activeRegion)}`,
      );
      return { logGroup: lg, stream, events: evResp.events ?? [] };
    },
    enabled: Boolean(activeFnName),
    retry: false,
  });

  const [codeDraft, setCodeDraft] = useState("");
  const [activeFilename, setActiveFilename] = useState("");
  const [testPayload, setTestPayload] = useState('{"name":"Fabio"}');
  const [testResult, setTestResult] = useState<{ status: number; body: string } | null>(null);
  const [cfgHandler, setCfgHandler] = useState("index.handler");
  const [cfgTimeout, setCfgTimeout] = useState("3");
  const [cfgMem, setCfgMem] = useState("128");
  const [cfgEnvJson, setCfgEnvJson] = useState("{}");
  const [cfgSubs, setCfgSubs] = useState<string[]>([]);
  const [cfgSgs, setCfgSgs] = useState<string[]>([]);

  // Permissions / ESM modals
  const [permOpen, setPermOpen] = useState(false);
  const [permSid, setPermSid] = useState("AllowInvoke");
  const [permPrincipal, setPermPrincipal] = useState("apigateway.amazonaws.com");
  const [esmOpen, setEsmOpen] = useState(false);
  const [esmFn, setEsmFn] = useState("");
  const [esmArn, setEsmArn] = useState("");
  const [esmBatch, setEsmBatch] = useState("10");

  useEffect(() => {
    setCodeDraft("");
    setActiveFilename("");
    setTestResult(null);
    setCfgHandler("index.handler");
    setCfgTimeout("3");
    setCfgMem("128");
    setCfgEnvJson("{}");
    setCfgSubs([]);
    setCfgSgs([]);
  }, [activeFnName]);

  useEffect(() => {
    const cfg = detailQ.data?.detail?.Configuration;
    if (!cfg) return;
    setCfgHandler(cfg.Handler || "index.handler");
    setCfgTimeout(String(cfg.Timeout || 3));
    setCfgMem(String(cfg.MemorySize || 128));
    setCfgEnvJson(prettyJson(cfg.Environment?.Variables || {}));
    setCfgSubs(cfg.VpcConfig?.SubnetIds || []);
    setCfgSgs(cfg.VpcConfig?.SecurityGroupIds || []);
    const files = detailQ.data?.code_files || {};
    const firstEntry = Object.entries(files)[0];
    if (firstEntry) {
      setActiveFilename(firstEntry[0]);
      setCodeDraft(firstEntry[1]);
    }
  }, [detailQ.data]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      qc.invalidateQueries({ queryKey: ["lambda"] });
      qc.invalidateQueries({ queryKey: ["lambda-detail", activeRegion, activeFnName] });
      qc.invalidateQueries({ queryKey: ["home-counts"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  if (activeFnName) {
    const fn = functions.find((f) => f.FunctionName === activeFnName);
    const fnEsms = esms.filter((e) => e.FunctionName === activeFnName);
    const cfg = detailQ.data?.detail?.Configuration;
    return (
      <SpaceBetween size="l">
        <Header
          variant="h1"
          actions={
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => navigate("lambda", "functions")}>Back to functions</Button>
              <Button iconName="refresh" onClick={() => { detailQ.refetch(); logsQ.refetch(); }} />
            </SpaceBetween>
          }
        >
          <span className="aws-page-title-wrap"><ServiceIcon id="lambda" size="md" /><span>{activeFnName}</span></span>
        </Header>

        {/* AWS-style Function overview */}
        <Container header={<Header variant="h2">Function overview</Header>}>
          <KeyValuePairs
            columns={4}
            items={[
              { label: "Function ARN", value: <CopyToClipboard textToCopy={cfg?.FunctionArn || fn?.FunctionArn || ""} copyButtonText={cfg?.FunctionArn || fn?.FunctionArn || "—"} copySuccessText="Copied" copyErrorText="Failed" variant="inline" /> },
              { label: "Runtime", value: cfg?.Runtime || fn?.Runtime || "—" },
              { label: "Triggers (ESM)", value: fnEsms.length },
              { label: "State", value: <StatusIndicator type="success">{fn?.State || "Active"}</StatusIndicator> },
            ]}
          />
        </Container>

        <Tabs
          tabs={[
            {
              id: "code",
              label: "Code",
              content: (
                <Container
                  header={
                    <Header
                      variant="h2"
                      actions={
                        <Button
                          variant="primary"
                          loading={busy}
                          onClick={() =>
                            run("Deployed updated code", () =>
                              apiPost(`/api/console/lambda/functions/${encodeURIComponent(activeFnName)}/code?region=${encodeURIComponent(activeRegion)}`, {
                                code_text: codeDraft,
                                filename: activeFilename || undefined,
                                runtime: cfg?.Runtime || fn?.Runtime || "python3.12",
                              }),
                            )
                          }
                        >
                          Deploy
                        </Button>
                      }
                    >
                      Code source
                    </Header>
                  }
                >
                  <Textarea rows={16} className="aws-code-editor" value={codeDraft} onChange={({ detail }) => setCodeDraft(detail.value)} />
                </Container>
              ),
            },
            {
              id: "test",
              label: "Test",
              content: (
                <Container
                  header={
                    <Header
                      variant="h2"
                      actions={
                        <Button
                          variant="primary"
                          loading={busy}
                          onClick={async () => {
                            setBusy(true);
                            try {
                              const res = await invokeLambdaFunction(activeFnName, testPayload, activeRegion);
                              setTestResult({ status: res.status_code, body: res.payload });
                              notifySuccess(`Invoked ${activeFnName} (HTTP ${res.status_code})`);
                              logsQ.refetch();
                            } catch (e) {
                              notifyError("Invoke failed", e instanceof Error ? e.message : String(e));
                            } finally {
                              setBusy(false);
                            }
                          }}
                        >
                          Test
                        </Button>
                      }
                    >
                      Test event
                    </Header>
                  }
                >
                  <SpaceBetween size="m">
                    <FormField label="Event JSON">
                      <Textarea rows={6} className="aws-code-editor" value={testPayload} onChange={({ detail }) => setTestPayload(detail.value)} />
                    </FormField>
                    {testResult && (
                      <Container header={<Header variant="h3">Execution result (HTTP {testResult.status})</Header>}>
                        <pre className="aws-mono" style={{ margin: 0, fontSize: 12, whiteSpace: "pre-wrap" }}>{prettyJson(testResult.body)}</pre>
                      </Container>
                    )}
                  </SpaceBetween>
                </Container>
              ),
            },
            {
              id: "monitor",
              label: "Monitor",
              content: (
                <Container
                  header={
                    <Header variant="h2" actions={<Button iconName="refresh" onClick={() => logsQ.refetch()}>Refresh logs</Button>}>
                      CloudWatch Logs (/aws/lambda/{activeFnName})
                    </Header>
                  }
                >
                  {logsQ.isError ? (
                    <Box color="text-body-secondary">No log stream yet or logs unavailable. Invoke the function to emit logs.</Box>
                  ) : (logsQ.data?.events ?? []).length === 0 ? (
                    <Box color="text-body-secondary">No log events recorded yet.</Box>
                  ) : (
                    <Table
                      variant="embedded"
                      items={logsQ.data?.events ?? []}
                      columnDefinitions={[
                        { id: "ts", header: "Timestamp", cell: (e) => e.timestamp ? new Date(e.timestamp).toISOString() : "—" },
                        { id: "msg", header: "Message", cell: (e) => <span className="aws-mono">{e.message}</span> },
                      ]}
                    />
                  )}
                </Container>
              ),
            },
            {
              id: "config",
              label: "Configuration",
              content: (
                <Tabs
                  tabs={[
                    {
                      id: "general",
                      label: "General configuration",
                      content: (
                        <Container>
                          <SpaceBetween size="m">
                            <ColumnLayout columns={3}>
                              <FormField label="Handler"><Input value={cfgHandler} onChange={({ detail }) => setCfgHandler(detail.value)} /></FormField>
                              <FormField label="Timeout (sec)"><Input value={cfgTimeout} onChange={({ detail }) => setCfgTimeout(detail.value)} /></FormField>
                              <FormField label="Memory (MB)"><Input value={cfgMem} onChange={({ detail }) => setCfgMem(detail.value)} /></FormField>
                            </ColumnLayout>
                            <Button
                              variant="primary"
                              loading={busy}
                              onClick={() =>
                                run("Updated general configuration", () =>
                                  awsRest("lambda", "UpdateFunctionConfiguration", "PUT", `/2015-03-31/functions/${encodeURIComponent(activeFnName)}/configuration`, {
                                    region: activeRegion,
                                    body: { Handler: cfgHandler, Timeout: Number(cfgTimeout), MemorySize: Number(cfgMem) },
                                  }),
                                )
                              }
                            >
                              Save configuration
                            </Button>
                          </SpaceBetween>
                        </Container>
                      ),
                    },
                    {
                      id: "triggers",
                      label: `Triggers (${fnEsms.length})`,
                      content: (
                        <SpaceBetween size="s">
                          <Button onClick={() => { setEsmFn(activeFnName); setEsmOpen(true); }}>Add trigger</Button>
                          <Table
                            variant="embedded"
                            items={fnEsms}
                            columnDefinitions={[
                              { id: "src", header: "Event source ARN", cell: (e) => <span className="aws-mono">{e.EventSourceArn}</span> },
                              { id: "batch", header: "Batch size", cell: (e) => e.BatchSize },
                              { id: "st", header: "State", cell: (e) => e.State },
                              {
                                id: "del",
                                header: "Action",
                                cell: (e) => (
                                  <Button
                                    variant="inline-link"
                                    onClick={() => run("Deleted trigger", () => awsRest("lambda", "DeleteEventSourceMapping", "DELETE", `/2015-03-31/event-source-mappings/${encodeURIComponent(e.UUID)}`, { region: activeRegion }))}
                                  >
                                    Delete
                                  </Button>
                                ),
                              },
                            ]}
                            empty={<Box textAlign="center">No event source mappings.</Box>}
                          />
                        </SpaceBetween>
                      ),
                    },
                    {
                      id: "perms",
                      label: "Permissions",
                      content: (
                        <SpaceBetween size="m">
                          <Box>Execution role: <span className="aws-mono">{cfg?.Role || fn?.Role}</span></Box>
                          <Header variant="h3" actions={<Button onClick={() => setPermOpen(true)}>Add permission</Button>}>Resource-based policy</Header>
                          <pre className="aws-mono" style={{ margin: 0, fontSize: 12, overflowX: "auto" }}>
                            {detailQ.data?.policy ? prettyJson(detailQ.data.policy) : "No resource-based policy statements."}
                          </pre>
                        </SpaceBetween>
                      ),
                    },
                    {
                      id: "env",
                      label: "Environment variables",
                      content: (
                        <SpaceBetween size="s">
                          <FormField label="Variables (JSON map)">
                            <Textarea rows={6} className="aws-code-editor" value={cfgEnvJson} onChange={({ detail }) => setCfgEnvJson(detail.value)} />
                          </FormField>
                          <Button
                            variant="primary"
                            loading={busy}
                            onClick={() =>
                              run("Updated environment variables", async () => {
                                const parsed = JSON.parse(cfgEnvJson);
                                await awsRest("lambda", "UpdateFunctionConfiguration", "PUT", `/2015-03-31/functions/${encodeURIComponent(activeFnName)}/configuration`, {
                                  region: activeRegion,
                                  body: { Environment: { Variables: parsed } },
                                });
                              })
                            }
                          >
                            Save variables
                          </Button>
                        </SpaceBetween>
                      ),
                    },
                    {
                      id: "vpc",
                      label: "VPC",
                      content: (
                        <SpaceBetween size="m">
                          <FormField label="Subnets">
                            <Multiselect selectedOptions={cfgSubs.map((id) => ({ value: id, label: id }))} onChange={({ detail }) => setCfgSubs(detail.selectedOptions.map((o) => o.value || ""))} options={subnets.map((s) => ({ value: s.id, label: `${s.id} (${s.cidr_block})` }))} />
                          </FormField>
                          <FormField label="Security groups">
                            <Multiselect selectedOptions={cfgSgs.map((id) => ({ value: id, label: id }))} onChange={({ detail }) => setCfgSgs(detail.selectedOptions.map((o) => o.value || ""))} options={sgs.map((g) => ({ value: g.id, label: `${g.name} (${g.id})` }))} />
                          </FormField>
                          <Button
                            variant="primary"
                            loading={busy}
                            onClick={() =>
                              run("Updated Lambda VPC config", () =>
                                awsRest("lambda", "UpdateFunctionConfiguration", "PUT", `/2015-03-31/functions/${encodeURIComponent(activeFnName)}/configuration`, {
                                  region: activeRegion,
                                  body: { VpcConfig: { SubnetIds: cfgSubs, SecurityGroupIds: cfgSgs } },
                                }),
                              )
                            }
                          >
                            Save VPC config
                          </Button>
                        </SpaceBetween>
                      ),
                    },
                  ]}
                />
              ),
            },
          ]}
        />

        <Modal
          visible={permOpen}
          onDismiss={() => setPermOpen(false)}
          header="Add resource-based permission"
          footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setPermOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Added permission", async () => { await awsRest("lambda", "AddPermission", "POST", `/2015-03-31/functions/${encodeURIComponent(activeFnName)}/policy`, { region: activeRegion, body: { StatementId: permSid, Action: "lambda:InvokeFunction", Principal: permPrincipal } }); setPermOpen(false); })}>Save</Button></SpaceBetween></Box>}
        >
          <SpaceBetween size="m">
            <FormField label="Statement ID"><Input value={permSid} onChange={({ detail }) => setPermSid(detail.value)} /></FormField>
            <FormField label="Principal"><Input value={permPrincipal} onChange={({ detail }) => setPermPrincipal(detail.value)} /></FormField>
          </SpaceBetween>
        </Modal>

        <Modal
          visible={esmOpen}
          onDismiss={() => setEsmOpen(false)}
          header="Create event source mapping"
          footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setEsmOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Created event source mapping", async () => { await awsRest("lambda", "CreateEventSourceMapping", "POST", "/2015-03-31/event-source-mappings", { region: activeRegion, body: { FunctionName: esmFn || activeFnName, EventSourceArn: esmArn.trim(), BatchSize: Number(esmBatch || 10) } }); setEsmOpen(false); })}>Create</Button></SpaceBetween></Box>}
        >
          <SpaceBetween size="m">
            <FormField label="Event source ARN (SQS / Kinesis)"><Input value={esmArn} onChange={({ detail }) => setEsmArn(detail.value)} placeholder="arn:aws:sqs:us-east-1:111111111111:my-queue" /></FormField>
            <FormField label="Batch size"><Input value={esmBatch} onChange={({ detail }) => setEsmBatch(detail.value)} /></FormField>
          </SpaceBetween>
        </Modal>
      </SpaceBetween>
    );
  }

  return (
    <SpaceBetween size="l">
      {view === "dashboard" && (
        <>
          <Header variant="h1" actions={<Button variant="primary" onClick={() => { setFnRole(roles[0]?.arn || ""); setCreateOpen(true); }}>Create function</Button>}>
            <span className="aws-page-title-wrap"><ServiceIcon id="lambda" size="md" /><span>Lambda Dashboard</span></span>
          </Header>
          <Container>
            <ColumnLayout columns={2} variant="text-grid">
              <div><Box variant="awsui-key-label">Functions</Box><Link fontSize="heading-xl" onFollow={() => navigate("lambda", "functions")}>{functions.length}</Link></div>
              <div><Box variant="awsui-key-label">Event source mappings</Box><Link fontSize="heading-xl" onFollow={() => navigate("lambda", "event-sources")}>{esms.length}</Link></div>
            </ColumnLayout>
          </Container>
        </>
      )}

      {view === "event-sources" ? (
        <Table
          loading={listQ.isLoading}
          header={<Header variant="h1" counter={`(${esmCol.filteredItems.length}/${esms.length})`}><span className="aws-page-title-wrap"><ServiceIcon id="lambda" size="md" /><span>Event source mappings</span></span></Header>}
          filter={esmCol.filterControl("Filter event source mappings")}
          pagination={esmCol.paginationControl()}
          preferences={esmCol.preferencesControl()}
          items={esmCol.pageItems}
          columnDefinitions={[
            { id: "fn", header: "Function", cell: (e) => <ResourceLabel type="event-source"><Link onFollow={() => navigate("lambda", "functions", e.FunctionName)}>{e.FunctionName}</Link></ResourceLabel> },
            { id: "src", header: "Event source ARN", cell: (e) => <span className="aws-mono">{e.EventSourceArn}</span> },
            { id: "batch", header: "Batch size", cell: (e) => e.BatchSize },
            { id: "st", header: "State", cell: (e) => <StatusIndicator type="success">{e.State}</StatusIndicator> },
          ]}
          empty={<Box textAlign="center">No event source mappings yet.</Box>}
        />
      ) : (
        <Table
          loading={listQ.isLoading}
          selectionType="single"
          selectedItems={functions.filter((f) => f.FunctionName === selectedName)}
          onSelectionChange={({ detail }) => setSelectedName(detail.selectedItems[0]?.FunctionName || null)}
          trackBy="FunctionName"
          filter={fnCol.filterControl("Find functions")}
          pagination={fnCol.paginationControl()}
          preferences={fnCol.preferencesControl()}
          header={
            <Header
              variant="h1"
              counter={`(${fnCol.filteredItems.length}/${functions.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => listQ.refetch()} />
                  <Button
                    disabled={!selectedName}
                    onClick={() => selectedName && run(`Deleted ${selectedName}`, () => deleteLambdaFunction(selectedName, activeRegion))}
                  >
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => { setFnRole(roles[0]?.arn || ""); setFnName(""); setFnCode(STARTER_PY); setCreateOpen(true); }}>
                    Create function
                  </Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="lambda" size="md" /><span>Functions</span></span>
            </Header>
          }
          items={fnCol.pageItems}
          columnDefinitions={[
            {
              id: "name",
              header: "Function name",
              cell: (f) => (
                <ResourceLabel type="function">
                  <Link
                    href={`#lambda/functions/${encodeURIComponent(f.FunctionName)}`}
                    onFollow={(e) => {
                      e.preventDefault();
                      navigate("lambda", "functions", f.FunctionName);
                    }}
                  >
                    {f.FunctionName}
                  </Link>
                </ResourceLabel>
              ),
            },
            { id: "rt", header: "Runtime", cell: (f) => f.Runtime },
            { id: "mem", header: "Memory (MB)", cell: (f) => f.MemorySize },
            { id: "to", header: "Timeout (s)", cell: (f) => f.Timeout },
            { id: "st", header: "State", cell: (f) => <StatusIndicator type="success">{f.State || "Active"}</StatusIndicator> },
          ]}
          empty={<Box textAlign="center">No Lambda functions yet.</Box>}
        />
      )}

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create function"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCreateOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  run(`Created Lambda ${fnName}`, async () => {
                    await createLambdaFunction(
                      {
                        function_name: fnName.trim(),
                        runtime: fnRuntime,
                        handler: fnHandler.trim(),
                        role: fnRole.trim(),
                        code_text: fnCode,
                      },
                      activeRegion,
                    );
                    setCreateOpen(false);
                    navigate("lambda", "functions", fnName.trim());
                  })
                }
              >
                Create function
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Function name"><Input value={fnName} onChange={({ detail }) => setFnName(detail.value)} placeholder="hello-fn" /></FormField>
          <ColumnLayout columns={2}>
            <FormField label="Runtime">
              <Select
                selectedOption={{ value: fnRuntime, label: fnRuntime }}
                onChange={({ detail }) => {
                  const rt = detail.selectedOption.value || "python3.12";
                  setFnRuntime(rt);
                  setFnCode(rt.startsWith("node") ? STARTER_JS : STARTER_PY);
                }}
                options={[
                  { value: "python3.12", label: "Python 3.12" },
                  { value: "nodejs20.x", label: "Node.js 20.x" },
                  { value: "provided.al2023", label: "Custom runtime (provided.al2023)" },
                ]}
              />
            </FormField>
            <FormField label="Handler"><Input value={fnHandler} onChange={({ detail }) => setFnHandler(detail.value)} /></FormField>
          </ColumnLayout>
          <FormField label="Execution role ARN">
            <Select
              selectedOption={fnRole ? { value: fnRole, label: fnRole } : null}
              onChange={({ detail }) => setFnRole(detail.selectedOption.value || "")}
              options={roles.map((r) => ({ value: r.arn, label: `${r.name} (${r.arn})` }))}
              placeholder="Select an IAM role"
            />
          </FormField>
          <FormField label="Initial code"><Textarea rows={8} className="aws-code-editor" value={fnCode} onChange={({ detail }) => setFnCode(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
