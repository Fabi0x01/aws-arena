import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import LineChart from "@cloudscape-design/components/line-chart";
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
  colorBackgroundContainerContent,
  colorBackgroundContainerHeader,
  colorBackgroundItemSelected,
  colorBorderDividerDefault,
  colorTextAccent,
  colorTextBodyDefault,
  colorTextBodySecondary,
} from "@cloudscape-design/design-tokens";
import {
  apiGet,
  apiPost,
  createLambdaFunction,
  deleteLambdaFunction,
  fetchCWMetricStats,
  fetchLambdaFunctions,
  fetchLambdaLayers,
  invokeLambdaFunction,
} from "../api";
import { awsRest, prettyJson } from "../awsClient";
import type { CapabilityManifest } from "../capabilities";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { CodeEditorPanel, inferCodeLanguage } from "../components/CodeEditorPanel";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";
import { buildSingleFileZipBase64 } from "../zipUtil";
import { useVPCOverview } from "./VPCPage";

const STARTER_PY = `def handler(event, context):\n    return {"statusCode": 200, "body": f"Hello {event.get('name', 'AWS Arena')}!"}\n`;
const STARTER_JS = `export const handler = async (event) => {\n  return { statusCode: 200, body: "Hello from Node.js!" };\n};\n`;

export interface LambdaEventTemplate {
  id: string;
  label: string;
  description: string;
  payload: Record<string, unknown>;
}

export const LAMBDA_EVENT_TEMPLATES: LambdaEventTemplate[] = [
  {
    id: "apigw-proxy",
    label: "apigw-proxy — API Gateway Proxy",
    description: "HTTP REST/v2 proxy integration request event",
    payload: {
      resource: "/items",
      path: "/items",
      httpMethod: "GET",
      headers: { "Content-Type": "application/json" },
      queryStringParameters: { limit: "10" },
      requestContext: { accountId: "111111111111", stage: "prod", httpMethod: "GET" },
      body: null,
      isBase64Encoded: false,
    },
  },
  {
    id: "s3-put",
    label: "s3-put — S3 Put",
    description: "Amazon S3 ObjectCreated:Put event notification",
    payload: {
      Records: [
        {
          eventVersion: "2.1",
          eventSource: "aws:s3",
          awsRegion: "us-east-1",
          eventName: "ObjectCreated:Put",
          s3: {
            bucket: { name: "example-bucket" },
            object: { key: "uploads/sample.json", size: 1024 },
          },
        },
      ],
    },
  },
  {
    id: "sqs-batch",
    label: "sqs-batch — SQS Batch",
    description: "Amazon SQS queue batch message delivery",
    payload: {
      Records: [
        {
          messageId: "msg-0001",
          receiptHandle: "handle-0001",
          body: JSON.stringify({ orderId: "ord-123", status: "PENDING" }),
          eventSource: "aws:sqs",
          eventSourceARN: "arn:aws:sqs:us-east-1:111111111111:orders-queue",
          awsRegion: "us-east-1",
        },
      ],
    },
  },
  {
    id: "sns-notification",
    label: "sns-notification — SNS Notification",
    description: "Amazon SNS topic publish notification",
    payload: {
      Records: [
        {
          EventSource: "aws:sns",
          EventVersion: "1.0",
          Sns: {
            TopicArn: "arn:aws:sns:us-east-1:111111111111:alerts-topic",
            Subject: "Deployment complete",
            Message: JSON.stringify({ service: "api", version: "1.4.2" }),
            Timestamp: "2026-12-20T09:00:00.000Z",
          },
        },
      ],
    },
  },
  {
    id: "eventbridge-scheduled",
    label: "eventbridge-scheduled — EventBridge Scheduled",
    description: "Scheduled EventBridge rule trigger event",
    payload: {
      version: "0",
      id: "evt-scheduled-001",
      "detail-type": "Scheduled Event",
      source: "aws.events",
      account: "111111111111",
      time: "2026-12-20T09:00:00Z",
      region: "us-east-1",
      resources: ["arn:aws:events:us-east-1:111111111111:rule/nightly-job"],
      detail: {},
    },
  },
  {
    id: "dynamodb-stream",
    label: "dynamodb-stream — DynamoDB Stream",
    description: "Amazon DynamoDB Streams INSERT record event",
    payload: {
      Records: [
        {
          eventID: "ddb-0001",
          eventName: "INSERT",
          eventSource: "aws:dynamodb",
          awsRegion: "us-east-1",
          dynamodb: {
            Keys: { pk: { S: "USER#123" } },
            NewImage: { pk: { S: "USER#123" }, email: { S: "alice@example.com" } },
            SequenceNumber: "100",
            StreamViewType: "NEW_AND_OLD_IMAGES",
          },
        },
      ],
    },
  },
];

function recordsEqual(a: Record<string, string>, b: Record<string, string>): boolean {
  const keysA = Object.keys(a);
  const keysB = Object.keys(b);
  if (keysA.length !== keysB.length) return false;
  for (const k of keysA) {
    if (!Object.prototype.hasOwnProperty.call(b, k) || a[k] !== b[k]) return false;
  }
  return true;
}

function validateNewLambdaPath(raw: string, existing: Record<string, string>): string | null {
  const path = raw.trim();
  if (!path) return "File path is required.";
  if (path.startsWith("/")) return "File path must not start with '/'.";
  if (path.includes("\\")) return "File path must not contain '\\'.";
  if (path.split("/").some((seg) => !seg || seg === "." || seg === "..")) {
    return "File path contains an invalid segment.";
  }
  if (Object.prototype.hasOwnProperty.call(existing, path)) {
    return "A file with this path already exists.";
  }
  return null;
}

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
      ReservedConcurrentExecutions?: number;
      Layers?: Array<{ Arn: string; CodeSize?: number }>;
    };
  };
  policy?: string;
  code_files?: Record<string, string>;
  code_files_truncated?: boolean;
  versions?: Array<{ Version: string; Description?: string; LastModified?: string; CodeSize?: number }>;
  aliases?: Array<{ AliasArn?: string; Name: string; FunctionVersion: string; Description?: string }>;
  function_url?: { FunctionUrl: string; AuthType: string; UrlId?: string; Cors?: { AllowOrigins?: string[]; AllowMethods?: string[] } } | null;
  concurrency?: { ReservedConcurrentExecutions?: number } | null;
  tags?: Record<string, string>;
}

export function LambdaPage({ manifest: _manifest }: { manifest?: CapabilityManifest }) {
  const { route, navigate, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view || "functions";
  const activeFnName = route.resourceId;

  const listQ = useQuery({ queryKey: ["lambda", activeRegion], queryFn: () => fetchLambdaFunctions(activeRegion) });
  const layersQ = useQuery({ queryKey: ["lambda-layers", activeRegion], queryFn: () => fetchLambdaLayers(activeRegion) });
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

  const [codeFiles, setCodeFiles] = useState<Record<string, string>>({});
  const codeFilesRef = useRef<Record<string, string>>({});
  const [serverCodeFiles, setServerCodeFiles] = useState<Record<string, string>>({});
  const [activeFilename, setActiveFilename] = useState("");
  const [newFilename, setNewFilename] = useState("");
  const [newFileError, setNewFileError] = useState<string | null>(null);
  const codeDirtyRef = useRef(false);
  const updateCodeFiles = (updater: Record<string, string> | ((prev: Record<string, string>) => Record<string, string>)) => {
    const next = typeof updater === "function" ? updater(codeFilesRef.current) : updater;
    codeFilesRef.current = next;
    setCodeFiles(next);
  };
  const [selectedTemplateId, setSelectedTemplateId] = useState<string>("");
  const [testPayload, setTestPayload] = useState('{"name":"Fabio"}');
  const [testResult, setTestResult] = useState<{ status: number; body: string; functionError?: string; logResult?: string } | null>(null);
  const metricsQ = useQuery({
    queryKey: ["lambda-metrics", activeRegion, activeFnName],
    queryFn: () =>
      fetchCWMetricStats("AWS/Lambda", "Invocations", "Sum", 60, 60, activeRegion, [
        { Name: "FunctionName", Value: activeFnName! },
      ]),
    enabled: Boolean(activeFnName),
    retry: false,
  });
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

  // M9 state: Versions, Aliases, URL, Concurrency, Layers, Tags, Qualifier
  const [testQualifier, setTestQualifier] = useState("$LATEST");
  const [verDesc, setVerDesc] = useState("");
  const [aliasName, setAliasName] = useState("");
  const [aliasVer, setAliasVer] = useState("1");
  const [aliasDesc, setAliasDesc] = useState("");
  const [urlAuth, setUrlAuth] = useState("NONE");
  const [urlOrigins, setUrlOrigins] = useState("*");
  const [urlMethods, setUrlMethods] = useState("GET,POST");
  const [concVal, setConcVal] = useState("");
  const [cfgLayersText, setCfgLayersText] = useState("");
  const [tagKey, setTagKey] = useState("");
  const [tagVal, setTagVal] = useState("");

  // Layers view modal state
  const [layerOpen, setLayerOpen] = useState(false);
  const [layerName, setLayerName] = useState("");
  const [layerDesc, setLayerDesc] = useState("");
  const [layerRuntime, setLayerRuntime] = useState("python3.12");
  const [layerContent, setLayerContent] = useState("# helper module\ndef greet():\n    return 'hello'\n");
  const [selectedLayer, setSelectedLayer] = useState<string | null>(null);
  const layerVersQ = useQuery({
    queryKey: ["lambda-layer-versions", activeRegion, selectedLayer],
    queryFn: () => awsRest<{ LayerVersions?: Array<{ Version: number; LayerVersionArn: string; Description?: string; CompatibleRuntimes?: string[] }> }>("lambda", "ListLayerVersions", "GET", `/2018-10-31/layers/${encodeURIComponent(selectedLayer!)}/versions`, { region: activeRegion, parseJson: true }),
    enabled: view === "layers" && Boolean(selectedLayer),
  });

  useEffect(() => {
    setSelectedLayer(null);
  }, [activeRegion]);

  useEffect(() => {
    updateCodeFiles({});
    setServerCodeFiles({});
    setActiveFilename("");
    setNewFilename("");
    setNewFileError(null);
    codeDirtyRef.current = false;
    setSelectedTemplateId("");
    setTestResult(null);
    setTestQualifier("$LATEST");
    setCfgHandler("index.handler");
    setCfgTimeout("3");
    setCfgMem("128");
    setCfgEnvJson("{}");
    setCfgSubs([]);
    setCfgSgs([]);
    setCfgLayersText("");
    setConcVal("");
    setUrlAuth("NONE");
    setUrlOrigins("*");
    setUrlMethods("GET,POST");
    setVerDesc("");
    setAliasName("");
    setAliasVer("1");
    setAliasDesc("");
    setTagKey("");
    setTagVal("");
  }, [activeFnName, activeRegion]);

  useEffect(() => {
    const cfg = detailQ.data?.detail?.Configuration;
    if (!cfg) return;
    setCfgHandler(cfg.Handler || "index.handler");
    setCfgTimeout(String(cfg.Timeout || 3));
    setCfgMem(String(cfg.MemorySize || 128));
    setCfgEnvJson(prettyJson(cfg.Environment?.Variables || {}));
    setCfgSubs(cfg.VpcConfig?.SubnetIds || []);
    setCfgSgs(cfg.VpcConfig?.SecurityGroupIds || []);
    setCfgLayersText((cfg.Layers || []).map((l) => l.Arn).join("\n"));
    setConcVal(detailQ.data?.concurrency?.ReservedConcurrentExecutions !== undefined ? String(detailQ.data.concurrency.ReservedConcurrentExecutions) : "");
    if (detailQ.data?.function_url) {
      setUrlAuth(detailQ.data.function_url.AuthType || "NONE");
      setUrlOrigins((detailQ.data.function_url.Cors?.AllowOrigins || ["*"]).join(","));
      setUrlMethods((detailQ.data.function_url.Cors?.AllowMethods || ["GET", "POST"]).join(","));
    }
    const files = detailQ.data?.code_files || {};
    const keys = Object.keys(files).sort();
    setServerCodeFiles(files);
    if (!codeDirtyRef.current) {
      updateCodeFiles({ ...files });
      setActiveFilename((prev) => (prev && Object.prototype.hasOwnProperty.call(files, prev) ? prev : keys[0] || ""));
    }
  }, [detailQ.data]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      qc.invalidateQueries({ queryKey: ["lambda"] });
      qc.invalidateQueries({ queryKey: ["lambda-layers"] });
      qc.invalidateQueries({ queryKey: ["lambda-layer-versions"] });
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
    const versions = detailQ.data?.versions ?? [];
    const aliases = detailQ.data?.aliases ?? [];
    const fnUrl = detailQ.data?.function_url ?? null;
    const fnTags = detailQ.data?.tags ?? {};
    const policyStatements: Array<{ Sid?: string; Principal?: unknown; Action?: unknown }> = (() => {
      try {
        const parsed = detailQ.data?.policy ? JSON.parse(detailQ.data.policy) : null;
        return Array.isArray(parsed?.Statement) ? parsed.Statement : [];
      } catch {
        return [];
      }
    })();
    const qualifierOptions = [
      { value: "$LATEST", label: "$LATEST" },
      ...versions.filter((v) => v.Version !== "$LATEST").map((v) => ({ value: v.Version, label: `v${v.Version}` })),
      ...aliases.map((a) => ({ value: a.Name, label: `alias:${a.Name} (-> ${a.FunctionVersion})` })),
    ];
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
              content: (() => {
                const sortedFiles = Object.keys(codeFiles).sort();
                const currentFile = activeFilename && Object.prototype.hasOwnProperty.call(codeFiles, activeFilename)
                  ? activeFilename
                  : sortedFiles[0] || "";
                const currentContent = currentFile ? (codeFiles[currentFile] ?? "") : "";
                const currentLang = inferCodeLanguage(currentFile, cfg?.Runtime || fn?.Runtime);
                const handleAddFile = () => {
                  const err = validateNewLambdaPath(newFilename, codeFiles);
                  if (err) {
                    setNewFileError(err);
                    return;
                  }
                  const trimmed = newFilename.trim();
                  setNewFileError(null);
                  setNewFilename("");
                  codeDirtyRef.current = true;
                  updateCodeFiles((prev) => ({ ...prev, [trimmed]: "" }));
                  setActiveFilename(trimmed);
                };
                const handleDeleteFile = (fname: string) => {
                  if (sortedFiles.length <= 1) return;
                  codeDirtyRef.current = true;
                  updateCodeFiles((prev) => {
                    const next = { ...prev };
                    delete next[fname];
                    return next;
                  });
                  if (currentFile === fname) {
                    const remaining = sortedFiles.filter((f) => f !== fname);
                    setActiveFilename(remaining[0] || "");
                  }
                };
                const hasAnyChanges = sortedFiles.some((f) => codeFiles[f] !== serverCodeFiles[f])
                  || Object.keys(serverCodeFiles).some((f) => !Object.prototype.hasOwnProperty.call(codeFiles, f));
                return (
                  <Container
                    header={
                      <Header
                        variant="h2"
                        description={hasAnyChanges ? "Unsaved changes — deploy to update function package." : "All files match the last deployed package."}
                        actions={
                          <Button
                            variant="primary"
                            loading={busy}
                            disabled={sortedFiles.length === 0}
                            onClick={() =>
                              run("Deployed updated code", async () => {
                                const deployedFiles = { ...codeFilesRef.current };
                                const deletedFiles = Object.keys(serverCodeFiles).filter(
                                  (f) => !Object.prototype.hasOwnProperty.call(deployedFiles, f),
                                );
                                await apiPost(`/api/console/lambda/functions/${encodeURIComponent(activeFnName)}/code?region=${encodeURIComponent(activeRegion)}`, {
                                  files: deployedFiles,
                                  ...(deletedFiles.length > 0 ? { deleted_files: deletedFiles } : {}),
                                  runtime: cfg?.Runtime || fn?.Runtime || "python3.12",
                                });
                                setServerCodeFiles(deployedFiles);
                                codeDirtyRef.current = !recordsEqual(codeFilesRef.current, deployedFiles);
                              })
                            }
                          >
                            Deploy
                          </Button>
                        }
                      >
                        Code source ({sortedFiles.length} {sortedFiles.length === 1 ? "file" : "files"})
                      </Header>
                    }
                  >
                    <SpaceBetween size="m">
                      {detailQ.data?.code_files_truncated && (
                        <Alert type="warning" header="Some package files are hidden">
                          This function contains binary, oversized, or additional files beyond the browser editor limit. Untouched hidden files are preserved on deploy unless explicitly deleted.
                        </Alert>
                      )}
                    <div style={{ display: "grid", gridTemplateColumns: "240px 1fr", gap: 16, alignItems: "start" }}>
                      <div
                        style={{
                          border: `1px solid ${colorBorderDividerDefault}`,
                          borderRadius: 8,
                          background: colorBackgroundContainerContent,
                          overflow: "hidden",
                        }}
                      >
                        <div
                          style={{
                            padding: "8px 10px",
                            background: colorBackgroundContainerHeader,
                            borderBottom: `1px solid ${colorBorderDividerDefault}`,
                            fontSize: 12,
                            fontWeight: 700,
                            color: colorTextBodySecondary,
                          }}
                        >
                          Package files
                        </div>
                        <div style={{ padding: 6, display: "flex", flexDirection: "column", gap: 4 }}>
                          {sortedFiles.length === 0 ? (
                            <Box color="text-body-secondary" fontSize="body-s" padding="xs">No files yet. Add one below.</Box>
                          ) : (
                            sortedFiles.map((fname) => {
                              const isActive = fname === currentFile;
                              const isDirty = codeFiles[fname] !== serverCodeFiles[fname];
                              return (
                                <div key={fname} style={{ display: "flex", alignItems: "center", gap: 4 }}>
                                  <button
                                    type="button"
                                    onClick={() => setActiveFilename(fname)}
                                    className="aws-mono"
                                    style={{
                                      flex: 1,
                                      textAlign: "left",
                                      padding: "6px 8px",
                                      borderRadius: 4,
                                      border: "none",
                                      cursor: "pointer",
                                      fontSize: 12,
                                      wordBreak: "break-all",
                                      background: isActive ? colorBackgroundItemSelected : "transparent",
                                      color: isActive ? colorTextAccent : colorTextBodyDefault,
                                      fontWeight: isActive ? 700 : 400,
                                    }}
                                  >
                                    {fname}{isDirty ? " •" : ""}
                                  </button>
                                  {sortedFiles.length > 1 && (
                                    <Button
                                      iconName="close"
                                      variant="icon"
                                      ariaLabel={`Delete ${fname}`}
                                      onClick={() => handleDeleteFile(fname)}
                                    />
                                  )}
                                </div>
                              );
                            })
                          )}
                        </div>
                        <div style={{ padding: 8, borderTop: `1px solid ${colorBorderDividerDefault}` }}>
                          <SpaceBetween size="xs">
                            <FormField errorText={newFileError || undefined}>
                              <Input
                                value={newFilename}
                                placeholder="utils.py"
                                ariaLabel="New file path"
                                onChange={({ detail }) => {
                                  setNewFilename(detail.value);
                                  if (newFileError) setNewFileError(null);
                                }}
                              />
                            </FormField>
                            <Button fullWidth onClick={handleAddFile}>Add file</Button>
                          </SpaceBetween>
                        </div>
                      </div>
                      <CodeEditorPanel
                        filename={currentFile || undefined}
                        language={currentLang}
                        value={currentContent}
                        ariaLabel="Code editor"
                        onChange={(nextVal) => {
                          if (!currentFile) return;
                          codeDirtyRef.current = true;
                          updateCodeFiles((prev) => ({ ...prev, [currentFile]: nextVal }));
                        }}
                      />
                    </div>
                    </SpaceBetween>
                  </Container>
                );
              })(),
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
                              const res = await invokeLambdaFunction(activeFnName, testPayload, activeRegion, testQualifier === "$LATEST" ? undefined : testQualifier);
                              setTestResult({
                                status: res.status_code,
                                body: res.payload,
                                functionError: res.function_error || undefined,
                                logResult: res.log_result || undefined,
                              });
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
                    <ColumnLayout columns={2}>
                      <FormField label="Test event template">
                        <Select
                          placeholder="Choose a template"
                          selectedOption={
                            selectedTemplateId
                              ? (() => {
                                  const t = LAMBDA_EVENT_TEMPLATES.find((x) => x.id === selectedTemplateId);
                                  return t ? { value: t.id, label: t.label } : null;
                                })()
                              : null
                          }
                          onChange={({ detail }) => {
                            const id = detail.selectedOption.value || "";
                            setSelectedTemplateId(id);
                            const tpl = LAMBDA_EVENT_TEMPLATES.find((x) => x.id === id);
                            if (tpl) setTestPayload(JSON.stringify(tpl.payload, null, 2));
                          }}
                          options={LAMBDA_EVENT_TEMPLATES.map((t) => ({
                            value: t.id,
                            label: t.label,
                            description: t.description,
                          }))}
                        />
                      </FormField>
                      <FormField label="Qualifier (version or alias)">
                        <Select selectedOption={{ value: testQualifier, label: testQualifier }} onChange={({ detail }) => setTestQualifier(detail.selectedOption.value || "$LATEST")} options={qualifierOptions} />
                      </FormField>
                    </ColumnLayout>
                    <FormField label="Event JSON">
                      <Textarea rows={8} className="aws-code-editor" value={testPayload} onChange={({ detail }) => setTestPayload(detail.value)} />
                    </FormField>
                    {testResult && (
                      <Container
                        header={
                          <Header
                            variant="h3"
                            actions={
                              testResult.functionError ? (
                                <StatusIndicator type="error">{testResult.functionError}</StatusIndicator>
                              ) : (
                                <StatusIndicator type="success">Succeeded</StatusIndicator>
                              )
                            }
                          >
                            Execution result (HTTP {testResult.status})
                          </Header>
                        }
                      >
                        <SpaceBetween size="m">
                          <div>
                            <Box variant="awsui-key-label" margin={{ bottom: "xxs" }}>Response payload</Box>
                            <pre className="aws-mono" style={{ margin: 0, fontSize: 12, whiteSpace: "pre-wrap" }}>{prettyJson(testResult.body)}</pre>
                          </div>
                          {testResult.logResult && (
                            <div>
                              <Box variant="awsui-key-label" margin={{ bottom: "xxs" }}>Log output</Box>
                              <pre
                                className="aws-mono"
                                style={{
                                  margin: 0,
                                  padding: 10,
                                  fontSize: 12,
                                  whiteSpace: "pre-wrap",
                                  background: colorBackgroundContainerHeader,
                                  border: `1px solid ${colorBorderDividerDefault}`,
                                  borderRadius: 6,
                                }}
                              >
                                {testResult.logResult}
                              </pre>
                            </div>
                          )}
                        </SpaceBetween>
                      </Container>
                    )}
                  </SpaceBetween>
                </Container>
              ),
            },
            {
              id: "monitor",
              label: "Monitor",
              content: (() => {
                const metricSeriesData = (metricsQ.data?.datapoints ?? [])
                  .map((dp) => {
                    const x = dp.Timestamp ? new Date(dp.Timestamp) : null;
                    const y = typeof dp.Sum === "number" ? dp.Sum : (typeof dp.Average === "number" ? dp.Average : dp.SampleCount);
                    if (!x || Number.isNaN(x.getTime()) || typeof y !== "number" || !Number.isFinite(y)) return null;
                    return { x, y };
                  })
                  .filter((p): p is { x: Date; y: number } => p !== null)
                  .sort((a, b) => a.x.getTime() - b.x.getTime());
                return (
                  <SpaceBetween size="l">
                    <Container header={<Header variant="h2">Invocations (CloudWatch)</Header>}>
                      <LineChart
                        series={
                          metricSeriesData.length > 0
                            ? [{ title: "Invocations", type: "line", data: metricSeriesData }]
                            : []
                        }
                        xScaleType="time"
                        xTitle="Time (UTC)"
                        yTitle="Count"
                        height={220}
                        hideFilter
                        statusType={metricsQ.isLoading ? "loading" : metricsQ.isError ? "error" : "finished"}
                        loadingText="Loading invocations…"
                        errorText="Unable to load CloudWatch metrics."
                        empty={<Box textAlign="center" color="text-body-secondary">No invocation metrics recorded in the last hour.</Box>}
                        noMatch={<Box textAlign="center" color="text-body-secondary">No matching series.</Box>}
                        i18nStrings={{
                          filterLabel: "Filter displayed data",
                          filterPlaceholder: "Filter data",
                          filterSelectedAriaLabel: "selected",
                          legendAriaLabel: "Legend",
                          chartAriaRoleDescription: "line chart",
                          xTickFormatter: (d) =>
                            d instanceof Date
                              ? `${String(d.getUTCHours()).padStart(2, "0")}:${String(d.getUTCMinutes()).padStart(2, "0")}`
                              : String(d),
                          yTickFormatter: (n) => (Number.isFinite(n) ? n.toFixed(0) : ""),
                        }}
                      />
                    </Container>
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
                  </SpaceBetween>
                );
              })(),
            },
            {
              id: "versions",
              label: `Versions (${versions.length})`,
              content: (
                <Container header={<Header variant="h2">Published versions</Header>}>
                  <SpaceBetween size="m">
                    <SpaceBetween direction="horizontal" size="xs">
                      <Input value={verDesc} onChange={({ detail }) => setVerDesc(detail.value)} placeholder="Version description" />
                      <Button variant="primary" loading={busy} onClick={() => run("Published new version", async () => { await awsRest("lambda", "PublishVersion", "POST", `/2015-03-31/functions/${encodeURIComponent(activeFnName)}/versions`, { region: activeRegion, body: { Description: verDesc } }); setVerDesc(""); })}>
                        Publish new version
                      </Button>
                    </SpaceBetween>
                    <Table
                      variant="embedded"
                      items={versions}
                      columnDefinitions={[
                        { id: "v", header: "Version", cell: (v) => <span className="aws-mono">{v.Version}</span> },
                        { id: "desc", header: "Description", cell: (v) => v.Description || "—" },
                        { id: "sz", header: "Code size", cell: (v) => `${v.CodeSize ?? 0} B` },
                        { id: "lm", header: "Last modified", cell: (v) => v.LastModified || "—" },
                      ]}
                      empty={<Box textAlign="center">No versions published.</Box>}
                    />
                  </SpaceBetween>
                </Container>
              ),
            },
            {
              id: "aliases",
              label: `Aliases (${aliases.length})`,
              content: (
                <Container header={<Header variant="h2">Aliases</Header>}>
                  <SpaceBetween size="m">
                    <ColumnLayout columns={4}>
                      <FormField label="Name"><Input value={aliasName} onChange={({ detail }) => setAliasName(detail.value)} placeholder="prod" /></FormField>
                      <FormField label="Version"><Input value={aliasVer} onChange={({ detail }) => setAliasVer(detail.value)} placeholder="1" /></FormField>
                      <FormField label="Description"><Input value={aliasDesc} onChange={({ detail }) => setAliasDesc(detail.value)} /></FormField>
                      <FormField label="Action">
                        <Button variant="primary" disabled={!aliasName.trim()} onClick={() => run("Created alias", async () => { await awsRest("lambda", "CreateAlias", "POST", `/2015-03-31/functions/${encodeURIComponent(activeFnName)}/aliases`, { region: activeRegion, body: { Name: aliasName.trim(), FunctionVersion: aliasVer.trim() || "$LATEST", Description: aliasDesc } }); setAliasName(""); setAliasDesc(""); })}>
                          Create alias
                        </Button>
                      </FormField>
                    </ColumnLayout>
                    <Table
                      variant="embedded"
                      items={aliases}
                      columnDefinitions={[
                        { id: "name", header: "Name", cell: (a) => <span className="aws-mono">{a.Name}</span> },
                        { id: "ver", header: "Target version", cell: (a) => a.FunctionVersion },
                        { id: "desc", header: "Description", cell: (a) => a.Description || "—" },
                        {
                          id: "act",
                          header: "Actions",
                          cell: (a) => (
                            <SpaceBetween direction="horizontal" size="xs">
                              <Button variant="inline-link" onClick={() => run(`Updated alias ${a.Name}`, () => awsRest("lambda", "UpdateAlias", "PUT", `/2015-03-31/functions/${encodeURIComponent(activeFnName)}/aliases/${encodeURIComponent(a.Name)}`, { region: activeRegion, body: { FunctionVersion: aliasVer.trim() || "$LATEST" } }))}>
                                Point to v{aliasVer || "$LATEST"}
                              </Button>
                              <Button variant="inline-link" onClick={() => run(`Deleted alias ${a.Name}`, () => awsRest("lambda", "DeleteAlias", "DELETE", `/2015-03-31/functions/${encodeURIComponent(activeFnName)}/aliases/${encodeURIComponent(a.Name)}`, { region: activeRegion }))}>
                                Delete
                              </Button>
                            </SpaceBetween>
                          ),
                        },
                      ]}
                      empty={<Box textAlign="center">No aliases configured.</Box>}
                    />
                  </SpaceBetween>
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
                          {policyStatements.length > 0 && (
                            <Table
                              variant="embedded"
                              items={policyStatements}
                              columnDefinitions={[
                                { id: "sid", header: "Statement ID", cell: (s) => <span className="aws-mono">{s.Sid || "—"}</span> },
                                { id: "prin", header: "Principal", cell: (s) => <span className="aws-mono">{typeof s.Principal === "string" ? s.Principal : JSON.stringify(s.Principal)}</span> },
                                { id: "act", header: "Action", cell: (s) => <span className="aws-mono">{String(s.Action || "")}</span> },
                                {
                                  id: "del",
                                  header: "Remove",
                                  cell: (s) => s.Sid && (
                                    <Button variant="inline-link" onClick={() => run(`Removed permission ${s.Sid}`, () => awsRest("lambda", "RemovePermission", "DELETE", `/2015-03-31/functions/${encodeURIComponent(activeFnName)}/policy/${encodeURIComponent(s.Sid!)}`, { region: activeRegion }))}>
                                      Remove
                                    </Button>
                                  ),
                                },
                              ]}
                            />
                          )}
                          <pre className="aws-mono" style={{ margin: 0, fontSize: 12, overflowX: "auto" }}>
                            {detailQ.data?.policy ? prettyJson(detailQ.data.policy) : "No resource-based policy statements."}
                          </pre>
                        </SpaceBetween>
                      ),
                    },
                    {
                      id: "fn-url",
                      label: "Function URL",
                      content: (
                        <Container>
                          <SpaceBetween size="m">
                            {fnUrl && (
                              <KeyValuePairs columns={2} items={[
                                { label: "Function URL", value: <a href={fnUrl.FunctionUrl} target="_blank" rel="noreferrer">{fnUrl.FunctionUrl}</a> },
                                { label: "Auth type", value: fnUrl.AuthType },
                              ]} />
                            )}
                            <ColumnLayout columns={3}>
                              <FormField label="Auth type">
                                <Select selectedOption={{ value: urlAuth, label: urlAuth }} onChange={({ detail }) => setUrlAuth(detail.selectedOption.value || "NONE")} options={[{ value: "NONE", label: "NONE" }, { value: "AWS_IAM", label: "AWS_IAM" }]} />
                              </FormField>
                              <FormField label="CORS AllowOrigins"><Input value={urlOrigins} onChange={({ detail }) => setUrlOrigins(detail.value)} /></FormField>
                              <FormField label="CORS AllowMethods"><Input value={urlMethods} onChange={({ detail }) => setUrlMethods(detail.value)} /></FormField>
                            </ColumnLayout>
                            <SpaceBetween direction="horizontal" size="xs">
                              <Button
                                variant="primary"
                                loading={busy}
                                onClick={() =>
                                  run(fnUrl ? "Updated function URL" : "Created function URL", () =>
                                    awsRest("lambda", fnUrl ? "UpdateFunctionUrlConfig" : "CreateFunctionUrlConfig", fnUrl ? "PUT" : "POST", `/2021-10-31/functions/${encodeURIComponent(activeFnName)}/url`, {
                                      region: activeRegion,
                                      body: {
                                        AuthType: urlAuth,
                                        Cors: {
                                          AllowOrigins: urlOrigins.split(",").map((s) => s.trim()).filter(Boolean),
                                          AllowMethods: urlMethods.split(",").map((s) => s.trim()).filter(Boolean),
                                        },
                                      },
                                    }),
                                  )
                                }
                              >
                                {fnUrl ? "Update function URL" : "Create function URL"}
                              </Button>
                              {fnUrl && (
                                <Button onClick={() => run("Deleted function URL", () => awsRest("lambda", "DeleteFunctionUrlConfig", "DELETE", `/2021-10-31/functions/${encodeURIComponent(activeFnName)}/url`, { region: activeRegion }))}>
                                  Delete function URL
                                </Button>
                              )}
                            </SpaceBetween>
                          </SpaceBetween>
                        </Container>
                      ),
                    },
                    {
                      id: "concurrency",
                      label: "Concurrency",
                      content: (
                        <Container>
                          <SpaceBetween size="m">
                            <FormField label="Reserved concurrent executions" description="Set 0 to throttle invocations (returns HTTP 429).">
                              <Input value={concVal} onChange={({ detail }) => setConcVal(detail.value)} placeholder="Unreserved" />
                            </FormField>
                            <SpaceBetween direction="horizontal" size="xs">
                              <Button variant="primary" loading={busy} onClick={() => run("Saved concurrency", () => awsRest("lambda", "PutFunctionConcurrency", "PUT", `/2017-10-31/functions/${encodeURIComponent(activeFnName)}/concurrency`, { region: activeRegion, body: { ReservedConcurrentExecutions: Number(concVal || 0) } }))}>
                                Save concurrency
                              </Button>
                              <Button onClick={() => run("Removed concurrency limit", () => awsRest("lambda", "DeleteFunctionConcurrency", "DELETE", `/2017-10-31/functions/${encodeURIComponent(activeFnName)}/concurrency`, { region: activeRegion }))}>
                                Use unreserved
                              </Button>
                            </SpaceBetween>
                          </SpaceBetween>
                        </Container>
                      ),
                    },
                    {
                      id: "layers",
                      label: "Layers",
                      content: (
                        <Container>
                          <SpaceBetween size="m">
                            <FormField label="Layer version ARNs (one per line)">
                              <Textarea rows={4} className="aws-code-editor" value={cfgLayersText} onChange={({ detail }) => setCfgLayersText(detail.value)} />
                            </FormField>
                            <Button
                              variant="primary"
                              loading={busy}
                              onClick={() =>
                                run("Updated function layers", () =>
                                  awsRest("lambda", "UpdateFunctionConfiguration", "PUT", `/2015-03-31/functions/${encodeURIComponent(activeFnName)}/configuration`, {
                                    region: activeRegion,
                                    body: { Layers: cfgLayersText.split("\n").map((s) => s.trim()).filter(Boolean) },
                                  }),
                                )
                              }
                            >
                              Save layers
                            </Button>
                          </SpaceBetween>
                        </Container>
                      ),
                    },
                    {
                      id: "tags",
                      label: `Tags (${Object.keys(fnTags).length})`,
                      content: (
                        <Container>
                          <SpaceBetween size="m">
                            <ColumnLayout columns={3}>
                              <FormField label="Key"><Input value={tagKey} onChange={({ detail }) => setTagKey(detail.value)} placeholder="env" /></FormField>
                              <FormField label="Value"><Input value={tagVal} onChange={({ detail }) => setTagVal(detail.value)} placeholder="prod" /></FormField>
                              <FormField label="Action">
                                <Button
                                  disabled={!tagKey.trim() || !(cfg?.FunctionArn || fn?.FunctionArn)}
                                  onClick={() =>
                                    run("Tagged function", async () => {
                                      const arn = cfg?.FunctionArn || fn?.FunctionArn || "";
                                      await awsRest("lambda", "TagResource", "POST", `/2017-03-31/tags/${encodeURIComponent(arn)}`, { region: activeRegion, body: { Tags: { [tagKey.trim()]: tagVal } } });
                                      setTagKey("");
                                      setTagVal("");
                                    })
                                  }
                                >
                                  Add tag
                                </Button>
                              </FormField>
                            </ColumnLayout>
                            <Table
                              variant="embedded"
                              items={Object.entries(fnTags).map(([k, v]) => ({ key: k, value: v }))}
                              columnDefinitions={[
                                { id: "k", header: "Key", cell: (t) => <span className="aws-mono">{t.key}</span> },
                                { id: "v", header: "Value", cell: (t) => t.value },
                                {
                                  id: "rm",
                                  header: "Action",
                                  cell: (t) => (
                                    <Button variant="inline-link" onClick={() => { const arn = cfg?.FunctionArn || fn?.FunctionArn || ""; run("Removed tag", () => awsRest("lambda", "UntagResource", "DELETE", `/2017-03-31/tags/${encodeURIComponent(arn)}?tagKeys=${encodeURIComponent(t.key)}`, { region: activeRegion })); }}>
                                      Remove
                                    </Button>
                                  ),
                                },
                              ]}
                              empty={<Box textAlign="center">No tags.</Box>}
                            />
                          </SpaceBetween>
                        </Container>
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
            <FormField label="Event source ARN (SQS / Kinesis / DynamoDB Streams)"><Input value={esmArn} onChange={({ detail }) => setEsmArn(detail.value)} placeholder="arn:aws:sqs:us-east-1:111111111111:my-queue" /></FormField>
            <FormField label="Batch size"><Input value={esmBatch} onChange={({ detail }) => setEsmBatch(detail.value)} /></FormField>
          </SpaceBetween>
        </Modal>
      </SpaceBetween>
    );
  }

  return (
    <SpaceBetween size="l">
      <AccessDeniedAlert error={listQ.error} errors={listQ.data?.errors} />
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

      {view === "layers" ? (
        <SpaceBetween size="l">
          <Table
            loading={layersQ.isLoading}
            items={layersQ.data?.layers ?? []}
            selectionType="single"
            selectedItems={(layersQ.data?.layers ?? []).filter((l) => l.LayerName === selectedLayer)}
            onSelectionChange={({ detail }) => setSelectedLayer(detail.selectedItems[0]?.LayerName || null)}
            trackBy="LayerName"
            header={
              <Header
                variant="h1"
                counter={`(${(layersQ.data?.layers ?? []).length})`}
                actions={
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button iconName="refresh" onClick={() => layersQ.refetch()} />
                    <Button variant="primary" onClick={() => { setLayerName(""); setLayerDesc(""); setLayerOpen(true); }}>Create layer</Button>
                  </SpaceBetween>
                }
              >
                <span className="aws-page-title-wrap"><ServiceIcon id="lambda" size="md" /><span>Layers</span></span>
              </Header>
            }
            columnDefinitions={[
              { id: "name", header: "Layer name", cell: (l) => <Link onFollow={() => setSelectedLayer(l.LayerName)}>{l.LayerName}</Link> },
              { id: "ver", header: "Latest version", cell: (l) => l.LatestMatchingVersion?.Version ?? "—" },
              { id: "arn", header: "Version ARN", cell: (l) => <span className="aws-mono" style={{ wordBreak: "break-all" }}>{l.LatestMatchingVersion?.LayerVersionArn || l.LayerArn}</span> },
              { id: "rt", header: "Runtimes", cell: (l) => (l.LatestMatchingVersion?.CompatibleRuntimes || []).join(", ") || "—" },
            ]}
            empty={<Box textAlign="center">No Lambda layers yet.</Box>}
          />
          {selectedLayer && (
            <Container header={<Header variant="h2">Versions for {selectedLayer}</Header>}>
              <Table
                variant="embedded"
                items={layerVersQ.data?.LayerVersions ?? []}
                columnDefinitions={[
                  { id: "v", header: "Version", cell: (lv) => lv.Version },
                  { id: "arn", header: "ARN", cell: (lv) => <span className="aws-mono">{lv.LayerVersionArn}</span> },
                  { id: "desc", header: "Description", cell: (lv) => lv.Description || "—" },
                  {
                    id: "act",
                    header: "Action",
                    cell: (lv) => (
                      <Button variant="inline-link" onClick={() => run(`Deleted ${selectedLayer}:${lv.Version}`, () => awsRest("lambda", "DeleteLayerVersion", "DELETE", `/2018-10-31/layers/${encodeURIComponent(selectedLayer)}/versions/${lv.Version}`, { region: activeRegion }))}>
                        Delete
                      </Button>
                    ),
                  },
                ]}
                empty={<Box textAlign="center">No versions.</Box>}
              />
            </Container>
          )}
          <Modal
            visible={layerOpen}
            onDismiss={() => setLayerOpen(false)}
            header="Create layer version"
            footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setLayerOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} disabled={!layerName.trim()} onClick={() => run(`Published layer ${layerName}`, async () => { const z = buildSingleFileZipBase64(layerRuntime.startsWith("node") ? "nodejs/helper.js" : "python/helper.py", layerContent); await awsRest("lambda", "PublishLayerVersion", "POST", `/2018-10-31/layers/${encodeURIComponent(layerName.trim())}/versions`, { region: activeRegion, body: { Description: layerDesc, CompatibleRuntimes: [layerRuntime], Content: { ZipFile: z } } }); setLayerOpen(false); })}>Publish</Button></SpaceBetween></Box>}
          >
            <SpaceBetween size="m">
              <FormField label="Layer name"><Input value={layerName} onChange={({ detail }) => setLayerName(detail.value)} placeholder="shared-utils" /></FormField>
              <FormField label="Description"><Input value={layerDesc} onChange={({ detail }) => setLayerDesc(detail.value)} /></FormField>
              <FormField label="Compatible runtime">
                <Select selectedOption={{ value: layerRuntime, label: layerRuntime }} onChange={({ detail }) => setLayerRuntime(detail.selectedOption.value || "python3.12")} options={[{ value: "python3.12", label: "python3.12" }, { value: "nodejs20.x", label: "nodejs20.x" }]} />
              </FormField>
              <FormField label="Layer code"><Textarea rows={6} className="aws-code-editor" value={layerContent} onChange={({ detail }) => setLayerContent(detail.value)} /></FormField>
            </SpaceBetween>
          </Modal>
        </SpaceBetween>
      ) : view === "event-sources" ? (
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
          <FormField
            label="Execution role ARN"
            description={iamQ.isError ? "IAM roles unavailable (access denied or error); you can enter a role ARN once access is granted." : undefined}
          >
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
