import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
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
  type EventSourceMapping,
  type LambdaFunction,
  type LambdaLayerSummary,
} from "../api";
import { awsRest, prettyJson } from "../awsClient";
import type { CapabilityManifest } from "../capabilities";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { LambdaCodeIde } from "../components/LambdaCodeIde";
import { ResourceLabel } from "../components/ResourceTable";
import { LambdaCreateFunctionView } from "./lambda/LambdaCreateFunctionView";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsInfoLink,
  AwsSecurityGroupMultiselect,
  AwsSubnetMultiselect,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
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
  const layers = layersQ.data?.layers ?? [];
  const roles = iamQ.data?.roles ?? [];
  const subnets = vpcQ.data?.subnets ?? [];
  const sgs = vpcQ.data?.security_groups ?? [];

  useLayoutContentType(activeFnName || view === "dashboard" ? "default" : "table");

  const [busy, setBusy] = useState(false);
  const [deleteFnsModal, setDeleteFnsModal] = useState<LambdaFunction[] | null>(null);
  const [deleteEsmsModal, setDeleteEsmsModal] = useState<EventSourceMapping[] | null>(null);

  const fnColumns = useMemo<AwsColumnDef<LambdaFunction>[]>(
    () => [
      {
        id: "name",
        header: "Function name",
        alwaysVisible: true,
        sortValue: (f) => f.FunctionName,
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
      { id: "rt", header: "Runtime", sortValue: (f) => f.Runtime || "", cell: (f) => f.Runtime },
      { id: "mem", header: "Memory (MB)", sortValue: (f) => f.MemorySize || 0, cell: (f) => f.MemorySize },
      { id: "to", header: "Timeout (s)", sortValue: (f) => f.Timeout || 0, cell: (f) => f.Timeout },
      { id: "st", header: "State", sortValue: (f) => f.State || "Active", cell: (f) => <StatusIndicator type="success">{f.State || "Active"}</StatusIndicator> },
      {
        id: "arn",
        header: "Function ARN",
        defaultVisible: false,
        sortValue: (f) => f.FunctionArn || "",
        cell: (f) => <AwsCopyableValue value={f.FunctionArn} copyLabel="Function ARN" />,
      },
    ],
    [navigate],
  );

  const fnCol = useAwsCollection<LambdaFunction>({
    items: functions,
    columnDefinitions: fnColumns,
    trackBy: (f) => f.FunctionName,
    storageKey: "lambda.functions",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Find functions",
    filteringProperties: [
      { key: "name", propertyLabel: "FunctionName", getValue: (f) => f.FunctionName },
      { key: "runtime", propertyLabel: "Runtime", getValue: (f) => f.Runtime },
      { key: "state", propertyLabel: "State", getValue: (f) => f.State || "Active" },
      { key: "memory", propertyLabel: "MemorySize", getValue: (f) => f.MemorySize },
      { key: "timeout", propertyLabel: "Timeout", getValue: (f) => f.Timeout },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: listQ.isLoading,
    emptyTitle: "No functions",
    emptySubtitle: "No Lambda functions yet.",
    emptyAction: (
      <Button variant="primary" onClick={() => setCreateOpen(true)}>
        Create function
      </Button>
    ),
    tableLabel: "Lambda functions",
  });

  const esmColumns = useMemo<AwsColumnDef<EventSourceMapping>[]>(
    () => [
      {
        id: "fn",
        header: "Function",
        alwaysVisible: true,
        sortValue: (e) => e.FunctionName || "",
        cell: (e) => (
          <ResourceLabel type="event-source">
            <Link onFollow={() => navigate("lambda", "functions", e.FunctionName)}>{e.FunctionName}</Link>
          </ResourceLabel>
        ),
      },
      {
        id: "src",
        header: "Event source ARN",
        sortValue: (e) => e.EventSourceArn || "",
        cell: (e) => <AwsCopyableValue value={e.EventSourceArn} copyLabel="Event source ARN" />,
      },
      { id: "batch", header: "Batch size", sortValue: (e) => e.BatchSize || 0, cell: (e) => e.BatchSize },
      { id: "st", header: "State", sortValue: (e) => e.State || "", cell: (e) => <StatusIndicator type="success">{e.State}</StatusIndicator> },
    ],
    [navigate],
  );

  const esmCol = useAwsCollection<EventSourceMapping>({
    items: esms,
    columnDefinitions: esmColumns,
    trackBy: (e) => e.UUID || `${e.FunctionName}:${e.EventSourceArn}`,
    storageKey: "lambda.esm",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter event source mappings",
    filteringProperties: [
      { key: "function", propertyLabel: "Function", getValue: (e) => e.FunctionName },
      { key: "source", propertyLabel: "Event source ARN", getValue: (e) => e.EventSourceArn },
      { key: "state", propertyLabel: "State", getValue: (e) => e.State },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: listQ.isLoading,
    emptyTitle: "No event source mappings",
    emptySubtitle: "No event source mappings yet.",
    tableLabel: "Event source mappings",
  });

  const layerColumns = useMemo<AwsColumnDef<LambdaLayerSummary>[]>(
    () => [
      {
        id: "name",
        header: "Layer name",
        alwaysVisible: true,
        sortValue: (l) => l.LayerName,
        cell: (l) => <Link onFollow={() => layerSelectRef.current?.([l])}>{l.LayerName}</Link>,
      },
      {
        id: "ver",
        header: "Latest version",
        sortValue: (l) => l.LatestMatchingVersion?.Version ?? 0,
        cell: (l) => l.LatestMatchingVersion?.Version ?? "—",
      },
      {
        id: "arn",
        header: "Version ARN",
        sortValue: (l) => l.LatestMatchingVersion?.LayerVersionArn || l.LayerArn,
        cell: (l) => <AwsCopyableValue value={l.LatestMatchingVersion?.LayerVersionArn || l.LayerArn} copyLabel="Layer ARN" />,
      },
      {
        id: "rt",
        header: "Runtimes",
        sortValue: (l) => (l.LatestMatchingVersion?.CompatibleRuntimes || []).join(", "),
        cell: (l) => (l.LatestMatchingVersion?.CompatibleRuntimes || []).join(", ") || "—",
      },
    ],
    [],
  );

  const layerSelectRef = useRef<((items: readonly LambdaLayerSummary[]) => void) | null>(null);
  const layersCol = useAwsCollection<LambdaLayerSummary>({
    items: layers,
    columnDefinitions: layerColumns,
    trackBy: (l) => l.LayerName,
    storageKey: "lambda.layers",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter layers",
    filteringProperties: [
      { key: "name", propertyLabel: "Layer name", getValue: (l) => l.LayerName },
      { key: "runtime", propertyLabel: "Runtime", getValue: (l) => l.LatestMatchingVersion?.CompatibleRuntimes ?? [] },
      { key: "arn", propertyLabel: "ARN", getValue: (l) => l.LatestMatchingVersion?.LayerVersionArn || l.LayerArn },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: layersQ.isLoading,
    emptyTitle: "No layers",
    emptySubtitle: "No Lambda layers yet.",
    emptyAction: <Button variant="primary" onClick={() => { setLayerName(""); setLayerDesc(""); setLayerOpen(true); }}>Create layer</Button>,
    tableLabel: "Lambda layers",
  });
  layerSelectRef.current = layersCol.setSelectedItems;
  const selectedLayer = layersCol.selectedItems[0]?.LayerName ?? null;

  // Create function full-page view
  const [createOpen, setCreateOpen] = useState(false);
  const [detailTabId, setDetailTabId] = useState("code");
  const [configSubTab, setConfigSubTab] = useState("general");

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
  const layerVersQ = useQuery({
    queryKey: ["lambda-layer-versions", activeRegion, selectedLayer],
    queryFn: () => awsRest<{ LayerVersions?: Array<{ Version: number; LayerVersionArn: string; Description?: string; CompatibleRuntimes?: string[] }> }>("lambda", "ListLayerVersions", "GET", `/2018-10-31/layers/${encodeURIComponent(selectedLayer!)}/versions`, { region: activeRegion, parseJson: true }),
    enabled: view === "layers" && Boolean(selectedLayer),
  });

  useEffect(() => {
    layersCol.setSelectedItems([]);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeRegion]);

  useEffect(() => {
    updateCodeFiles({});
    setServerCodeFiles({});
    setActiveFilename("");
    setNewFilename("");
    setNewFileError(null);
    codeDirtyRef.current = false;
    setDetailTabId("code");
    setConfigSubTab("general");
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

  if (createOpen || view === "create") {
    return (
      <LambdaCreateFunctionView
        roles={roles}
        iamError={iamQ.isError}
        defaultRoleArn={roles[0]?.arn || ""}
        busy={busy}
        onCancel={() => {
          setCreateOpen(false);
          if (view === "create") navigate("lambda", "functions");
        }}
        onSubmit={(payload) => {
          void run(`Created Lambda ${payload.function_name}`, async () => {
            await createLambdaFunction(payload, activeRegion);
            setCreateOpen(false);
            navigate("lambda", "functions", payload.function_name);
          });
        }}
      />
    );
  }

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
          info={<AwsInfoLink service="lambda" view="functions" />}
          actions={
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => navigate("lambda", "functions")}>Back to functions</Button>
              <Button iconName="refresh" ariaLabel="Refresh function" onClick={() => { detailQ.refetch(); logsQ.refetch(); }} />
            </SpaceBetween>
          }
        >
          <span className="aws-page-title-wrap"><ServiceIcon id="lambda" size="md" /><span>{activeFnName}</span></span>
        </Header>

        {/* AWS-style Function overview with visual architecture diagram */}
        <Container header={<Header variant="h2">Function overview</Header>}>
          <SpaceBetween size="l">
            <div className="aws-lambda-diagram" aria-label="Function overview diagram">
              <div className="aws-lambda-diagram-col">
                <Box variant="awsui-key-label">Triggers ({fnEsms.length})</Box>
                {fnEsms.slice(0, 3).map((esm) => (
                  <div key={esm.UUID || esm.EventSourceArn} className="aws-lambda-diagram-node">
                    <span className="aws-mono" style={{ overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>
                      {esm.EventSourceArn.split(":").pop() || esm.EventSourceArn}
                    </span>
                  </div>
                ))}
                <Button
                  iconName="add-plus"
                  onClick={() => {
                    setDetailTabId("config");
                    setConfigSubTab("triggers");
                  }}
                >
                  Add trigger
                </Button>
              </div>

              <div className="aws-lambda-diagram-arrow" aria-hidden="true" />

              <div className="aws-lambda-diagram-fn">
                <div className="aws-lambda-diagram-fn-head">
                  <ServiceIcon id="lambda" size="sm" />
                  <span>{activeFnName}</span>
                </div>
                <Box fontSize="body-s" color="text-body-secondary">
                  {cfg?.Runtime || fn?.Runtime || "python3.12"} · {cfg?.MemorySize ?? fn?.MemorySize ?? 128} MB
                </Box>
                <button
                  type="button"
                  className="aws-lambda-layers-pill"
                  onClick={() => {
                    setDetailTabId("config");
                    setConfigSubTab("layers");
                  }}
                >
                  Layers ({cfg?.Layers?.length ?? 0})
                </button>
              </div>

              <div className="aws-lambda-diagram-arrow" aria-hidden="true" />

              <div className="aws-lambda-diagram-col">
                <Box variant="awsui-key-label">Destinations</Box>
                {fnUrl?.FunctionUrl && (
                  <div className="aws-lambda-diagram-node">
                    <span style={{ overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>Function URL ({fnUrl.AuthType})</span>
                  </div>
                )}
                <Button
                  iconName="add-plus"
                  onClick={() => {
                    setDetailTabId("config");
                    setConfigSubTab("fn-url");
                  }}
                >
                  Add destination
                </Button>
              </div>
            </div>

            <KeyValuePairs
              columns={4}
              items={[
                { label: "Function ARN", value: <AwsCopyableValue value={cfg?.FunctionArn || fn?.FunctionArn} copyLabel="Function ARN" /> },
                { label: "Runtime", value: cfg?.Runtime || fn?.Runtime || "—" },
                { label: "Triggers (ESM)", value: fnEsms.length },
                { label: "State", value: <StatusIndicator type="success">{fn?.State || "Active"}</StatusIndicator> },
                ...(fnUrl?.FunctionUrl
                  ? [{ label: "Function URL", value: <AwsCopyableValue value={fnUrl.FunctionUrl} copyLabel="Function URL" /> }]
                  : []),
              ]}
            />
          </SpaceBetween>
        </Container>

        <Tabs
          activeTabId={detailTabId}
          onChange={({ detail }) => setDetailTabId(detail.activeTabId)}
          tabs={[
            {
              id: "code",
              label: "Code",
              content: (() => {
                const sortedFiles = Object.keys(codeFiles).sort();
                const currentFile = activeFilename && Object.prototype.hasOwnProperty.call(codeFiles, activeFilename)
                  ? activeFilename
                  : sortedFiles[0] || "";
                const handleAddFile = (raw: string): string | null => {
                  const err = validateNewLambdaPath(raw, codeFiles);
                  if (err) return err;
                  const trimmed = raw.trim();
                  codeDirtyRef.current = true;
                  updateCodeFiles((prev) => ({ ...prev, [trimmed]: "" }));
                  setActiveFilename(trimmed);
                  return null;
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
                const attachedLayers = cfg?.Layers ?? [];
                return (
                  <SpaceBetween size="l">
                    <LambdaCodeIde
                      functionName={activeFnName}
                      runtime={cfg?.Runtime || fn?.Runtime}
                      files={codeFiles}
                      serverFiles={serverCodeFiles}
                      activeFile={currentFile}
                      onSelectFile={setActiveFilename}
                      onChangeFile={(fname, nextVal) => {
                        codeDirtyRef.current = true;
                        updateCodeFiles((prev) => ({ ...prev, [fname]: nextVal }));
                      }}
                      onAddFile={handleAddFile}
                      onDeleteFile={handleDeleteFile}
                      deployBusy={busy}
                      testBusy={busy}
                      truncated={Boolean(detailQ.data?.code_files_truncated)}
                      testResult={testResult}
                      logEvents={logsQ.data?.events ?? []}
                      onDeploy={() =>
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
                      onQuickTest={() => {
                        void (async () => {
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
                        })();
                      }}
                    />

                    <Container
                      header={
                        <Header
                          variant="h2"
                          actions={
                            <Button
                              onClick={() => {
                                setDetailTabId("config");
                                setConfigSubTab("general");
                              }}
                            >
                              Edit
                            </Button>
                          }
                        >
                          Runtime settings
                        </Header>
                      }
                    >
                      <KeyValuePairs
                        columns={4}
                        items={[
                          { label: "Runtime", value: cfg?.Runtime || fn?.Runtime || "—" },
                          { label: "Handler", value: <span className="aws-mono">{cfg?.Handler || fn?.Handler || "index.handler"}</span> },
                          { label: "Memory", value: `${cfg?.MemorySize ?? fn?.MemorySize ?? 128} MB` },
                          { label: "Timeout", value: `${cfg?.Timeout ?? fn?.Timeout ?? 3} sec` },
                        ]}
                      />
                    </Container>

                    <Container
                      header={
                        <Header
                          variant="h2"
                          counter={`(${attachedLayers.length})`}
                          actions={
                            <Button
                              onClick={() => {
                                setDetailTabId("config");
                                setConfigSubTab("layers");
                              }}
                            >
                              Add a layer
                            </Button>
                          }
                        >
                          Layers
                        </Header>
                      }
                    >
                      {attachedLayers.length === 0 ? (
                        <Box color="text-body-secondary">No layers attached to this function.</Box>
                      ) : (
                        <Table
                          variant="embedded"
                          items={attachedLayers}
                          columnDefinitions={[
                            { id: "arn", header: "Layer version ARN", cell: (l) => <AwsCopyableValue value={l.Arn} copyLabel="Layer ARN" /> },
                            { id: "size", header: "Code size", cell: (l) => `${l.CodeSize ?? 0} B` },
                          ]}
                        />
                      )}
                    </Container>
                  </SpaceBetween>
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
              content: (() => {
                const configItems = [
                  { id: "general", label: "General configuration" },
                  { id: "triggers", label: `Triggers (${fnEsms.length})` },
                  { id: "perms", label: "Permissions" },
                  { id: "fn-url", label: "Function URL" },
                  { id: "env", label: "Environment variables" },
                  { id: "tags", label: `Tags (${Object.keys(fnTags).length})` },
                  { id: "vpc", label: "VPC" },
                  { id: "concurrency", label: "Concurrency" },
                  { id: "layers", label: "Layers" },
                ];
                return (
                  <div className="aws-vertical-config">
                    <nav className="aws-vertical-config-nav" aria-label="Configuration sections">
                      {configItems.map((it) => (
                        <button
                          key={it.id}
                          type="button"
                          className={`aws-vertical-config-btn ${configSubTab === it.id ? "active" : ""}`}
                          aria-current={configSubTab === it.id ? "true" : undefined}
                          onClick={() => setConfigSubTab(it.id)}
                        >
                          {it.label}
                        </button>
                      ))}
                    </nav>
                    <div className="aws-vertical-config-body">
                      {configSubTab === "general" && (
                        <Container header={<Header variant="h2">General configuration</Header>}>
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
                      )}
                      {configSubTab === "triggers" && (
                        <Container header={<Header variant="h2" actions={<Button onClick={() => { setEsmFn(activeFnName); setEsmOpen(true); }}>Add trigger</Button>}>Triggers</Header>}>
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
                        </Container>
                      )}
                      {configSubTab === "perms" && (
                        <Container header={<Header variant="h2" actions={<Button onClick={() => setPermOpen(true)}>Add permission</Button>}>Permissions</Header>}>
                          <SpaceBetween size="m">
                            <Box>Execution role: <AwsCopyableValue value={cfg?.Role || fn?.Role} copyLabel="Execution role ARN" /></Box>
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
                        </Container>
                      )}
                      {configSubTab === "fn-url" && (
                        <Container header={<Header variant="h2">Function URL</Header>}>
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
                      )}
                      {configSubTab === "concurrency" && (
                        <Container header={<Header variant="h2">Concurrency</Header>}>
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
                      )}
                      {configSubTab === "layers" && (
                        <Container header={<Header variant="h2">Layers</Header>}>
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
                      )}
                      {configSubTab === "tags" && (
                        <Container header={<Header variant="h2">Tags</Header>}>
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
                      )}
                      {configSubTab === "env" && (
                        <Container header={<Header variant="h2">Environment variables</Header>}>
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
                        </Container>
                      )}
                      {configSubTab === "vpc" && (
                        <Container header={<Header variant="h2">VPC</Header>}>
                          <SpaceBetween size="m">
                            <FormField label="Subnets">
                              <AwsSubnetMultiselect
                                subnets={subnets}
                                values={cfgSubs}
                                onChange={setCfgSubs}
                              />
                            </FormField>
                            <FormField label="Security groups">
                              <AwsSecurityGroupMultiselect
                                securityGroups={sgs}
                                values={cfgSgs}
                                onChange={setCfgSgs}
                              />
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
                        </Container>
                      )}
                    </div>
                  </div>
                );
              })(),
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
          <Header
            variant="h1"
            info={<AwsInfoLink service="lambda" view="dashboard" />}
            actions={<Button variant="primary" onClick={() => setCreateOpen(true)}>Create function</Button>}
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="lambda" size="md" /><span>Lambda Dashboard</span></span>
          </Header>
          <Container>
            <ColumnLayout columns={3} variant="text-grid">
              <div><Box variant="awsui-key-label">Functions</Box><Link fontSize="heading-xl" onFollow={() => navigate("lambda", "functions")}>{functions.length}</Link></div>
              <div><Box variant="awsui-key-label">Event source mappings</Box><Link fontSize="heading-xl" onFollow={() => navigate("lambda", "event-sources")}>{esms.length}</Link></div>
              <div><Box variant="awsui-key-label">Layers</Box><Link fontSize="heading-xl" onFollow={() => navigate("lambda", "layers")}>{layers.length}</Link></div>
            </ColumnLayout>
          </Container>
        </>
      )}

      {view === "layers" ? (
        <SpaceBetween size="l">
          <Table
            {...layersCol.tableProps}
            stickyHeader={false}
            header={
              <Header
                variant="h1"
                counter={layersCol.headerCounter}
                info={<AwsInfoLink service="lambda" view="layers" />}
                actions={
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button iconName="refresh" ariaLabel="Refresh layers" onClick={() => layersQ.refetch()} />
                    <Button variant="primary" onClick={() => { setLayerName(""); setLayerDesc(""); setLayerOpen(true); }}>Create layer</Button>
                  </SpaceBetween>
                }
              >
                <span className="aws-page-title-wrap"><ServiceIcon id="lambda" size="md" /><span>Layers</span></span>
              </Header>
            }
          />
          {selectedLayer && (
            <Container header={<Header variant="h2">Versions for {selectedLayer}</Header>}>
              <Table
                variant="embedded"
                items={layerVersQ.data?.LayerVersions ?? []}
                columnDefinitions={[
                  { id: "v", header: "Version", cell: (lv) => lv.Version },
                  { id: "arn", header: "ARN", cell: (lv) => <AwsCopyableValue value={lv.LayerVersionArn} copyLabel="Layer Version ARN" /> },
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
                <Select selectedOption={{ value: layerRuntime, label: layerRuntime }} onChange={({ detail }) => setLayerRuntime(detail.selectedOption.value || "python3.12")} options={[{ value: "python3.13", label: "python3.13" }, { value: "python3.12", label: "python3.12" }, { value: "nodejs22.x", label: "nodejs22.x" }, { value: "nodejs20.x", label: "nodejs20.x" }]} />
              </FormField>
              <FormField label="Layer code"><Textarea rows={6} className="aws-code-editor" value={layerContent} onChange={({ detail }) => setLayerContent(detail.value)} /></FormField>
            </SpaceBetween>
          </Modal>
        </SpaceBetween>
      ) : view === "event-sources" ? (
        <Table
          {...esmCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={esmCol.headerCounter}
              info={<AwsInfoLink service="lambda" view="event-sources" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh event sources" onClick={() => listQ.refetch()} />
                  <ButtonDropdown
                    disabled={esmCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") {
                        setDeleteEsmsModal([...esmCol.selectedItems]);
                      }
                    }}
                    items={[{ id: "delete", text: esmCol.selectedItems.length > 1 ? `Delete (${esmCol.selectedItems.length})` : "Delete" }]}
                  >
                    Actions
                  </ButtonDropdown>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="lambda" size="md" /><span>Event source mappings</span></span>
            </Header>
          }
        />
      ) : (
        <Table
          {...fnCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={fnCol.headerCounter}
              info={<AwsInfoLink service="lambda" view="functions" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh functions" onClick={() => listQ.refetch()} />
                  <ButtonDropdown
                    disabled={fnCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") {
                        setDeleteFnsModal([...fnCol.selectedItems]);
                      }
                    }}
                    items={[
                      { id: "delete", text: fnCol.selectedItems.length > 1 ? `Delete functions (${fnCol.selectedItems.length})` : "Delete" },
                    ]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>
                    Create function
                  </Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="lambda" size="md" /><span>Functions</span></span>
            </Header>
          }
        />
      )}

      <AwsConfirmDeleteModal
        visible={deleteFnsModal !== null}
        title={`Delete function${(deleteFnsModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="function"
        resourceNames={(deleteFnsModal ?? []).map((f) => f.FunctionName)}
        confirmWord={(deleteFnsModal?.length ?? 0) === 1 ? deleteFnsModal![0].FunctionName : "delete"}
        loading={busy}
        onDismiss={() => setDeleteFnsModal(null)}
        onConfirm={() => {
          const items = deleteFnsModal ?? [];
          if (items.length === 0) return;
          void run(`Deleted ${items.length} function(s)`, async () => {
            for (const f of items) {
              await deleteLambdaFunction(f.FunctionName, activeRegion);
            }
            fnCol.setSelectedItems([]);
            setDeleteFnsModal(null);
          });
        }}
      />

      <AwsConfirmDeleteModal
        visible={deleteEsmsModal !== null}
        title={`Delete event source mapping${(deleteEsmsModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="event source mapping"
        resourceNames={(deleteEsmsModal ?? []).map((e) => e.UUID || e.FunctionName)}
        confirmWord="delete"
        loading={busy}
        onDismiss={() => setDeleteEsmsModal(null)}
        onConfirm={() => {
          const items = deleteEsmsModal ?? [];
          if (items.length === 0) return;
          void run(`Deleted ${items.length} event source mapping(s)`, async () => {
            for (const e of items) {
              if (!e.UUID) continue;
              await awsRest("lambda", "DeleteEventSourceMapping", "DELETE", `/2015-03-31/event-source-mappings/${encodeURIComponent(e.UUID)}`, { region: activeRegion });
            }
            esmCol.setSelectedItems([]);
            setDeleteEsmsModal(null);
          });
        }}
      />
    </SpaceBetween>
  );
}
