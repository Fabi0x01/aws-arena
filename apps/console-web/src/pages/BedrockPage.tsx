import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import Toggle from "@cloudscape-design/components/toggle";
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { CodeEditorPanel } from "../components/CodeEditorPanel";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";

interface FoundationModel {
  modelId?: string;
  modelArn?: string;
  modelName?: string;
  providerName?: string;
  inputModalities?: string[];
  outputModalities?: string[];
  responseStreamingSupported?: boolean;
  inferenceTypesSupported?: string[];
  modelLifecycle?: { status?: string };
}

interface Guardrail {
  id?: string;
  guardrailId?: string;
  arn?: string;
  guardrailArn?: string;
  name?: string;
  status?: string;
  version?: string;
  description?: string;
  blockedInputMessaging?: string;
  blockedOutputsMessaging?: string;
  wordPolicyConfig?: { wordsConfig?: Array<{ text: string }>; managedWordListsConfig?: Array<{ type: string }> };
  topicPolicyConfig?: { topicsConfig?: Array<{ name: string; definition?: string; examples?: string[]; type?: string }> };
  sensitiveInformationPolicyConfig?: { piiEntitiesConfig?: Array<{ type: string; action: string }> };
}

interface InferenceProfile {
  inferenceProfileId?: string;
  inferenceProfileName?: string;
  inferenceProfileArn?: string;
  description?: string;
  status?: string;
  type?: string;
}

interface LoggingConfig {
  cloudWatchConfig?: { logGroupName?: string; roleArn?: string };
  textDataDeliveryEnabled?: boolean;
}

interface ConverseResponse {
  output?: { message?: { role?: string; content?: Array<{ text?: string }> } };
  usage?: { inputTokens?: number; outputTokens?: number; totalTokens?: number };
  stopReason?: string;
  metrics?: { latencyMs?: number };
  _backend?: string;
}

interface ChatMessage {
  role: "user" | "assistant";
  text: string;
  meta?: string;
  intervened?: boolean;
}

const PII_TYPES = [
  { label: "Email addresses (EMAIL)", value: "EMAIL" },
  { label: "Phone numbers (PHONE)", value: "PHONE" },
  { label: "US Social Security Numbers (SSN)", value: "SSN" },
  { label: "Credit/Debit card numbers", value: "CREDIT_DEBIT_CARD_NUMBER" },
  { label: "AWS Access Keys (AKIA/ASIA)", value: "AWS_ACCESS_KEY" },
];

export function BedrockPage() {
  const { route, navigate, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view =
    route.view === "guardrails"
      ? "guardrails"
      : route.view === "inference-profiles"
        ? "inference-profiles"
        : route.view === "playground"
          ? "playground"
          : "models";
  useLayoutContentType(view === "playground" ? "default" : "table");

  const modelsQ = useQuery({
    queryKey: ["bedrock", "models", activeRegion],
    queryFn: () =>
      awsRest<{ modelSummaries?: FoundationModel[] }>(
        "bedrock", "ListFoundationModels", "GET", "/foundation-models", { parseJson: true, region: activeRegion },
      ),
  });
  const guardrailsQ = useQuery({
    queryKey: ["bedrock", "guardrails", activeRegion],
    queryFn: () =>
      awsRest<{ guardrails?: Guardrail[] }>(
        "bedrock", "ListGuardrails", "GET", "/guardrails", { parseJson: true, region: activeRegion },
      ),
    enabled: view === "guardrails" || view === "playground",
  });
  const profilesQ = useQuery({
    queryKey: ["bedrock", "profiles", activeRegion],
    queryFn: () =>
      awsRest<{ inferenceProfileSummaries?: InferenceProfile[] }>(
        "bedrock", "ListInferenceProfiles", "GET", "/inference-profiles", { parseJson: true, region: activeRegion },
      ),
    enabled: view === "inference-profiles",
  });
  const loggingQ = useQuery({
    queryKey: ["bedrock", "logging", activeRegion],
    queryFn: () =>
      awsRest<{ loggingConfig?: LoggingConfig }>(
        "bedrock", "GetModelInvocationLoggingConfiguration", "GET", "/logging/modelinvocations", { parseJson: true, region: activeRegion },
      ),
    enabled: view === "playground",
  });

  const models = useMemo(() => modelsQ.data?.modelSummaries ?? [], [modelsQ.data?.modelSummaries]);
  const guardrails = useMemo(() => guardrailsQ.data?.guardrails ?? [], [guardrailsQ.data?.guardrails]);
  const profiles = useMemo(() => profilesQ.data?.inferenceProfileSummaries ?? [], [profilesQ.data?.inferenceProfileSummaries]);

  const [selectedModel, setSelectedModel] = useState("anthropic.claude-3-5-sonnet-20241022-v2:0");
  const [selectedGuardrail, setSelectedGuardrail] = useState<string>("");
  const [temperature, setTemperature] = useState("0.7");
  const [maxTokens, setMaxTokens] = useState("512");
  const [topP, setTopP] = useState("0.9");
  const [systemPrompt, setSystemPrompt] = useState("You are a helpful AWS cloud architect.");
  const [userPrompt, setUserPrompt] = useState("");
  const [chatHistory, setChatHistory] = useState<ChatMessage[]>([]);
  const [playErr, setPlayErr] = useState<string | null>(null);
  const [logGroupInput, setLogGroupInput] = useState("/aws/bedrock/invocations");
  const [streamMode, setStreamMode] = useState(false);
  const [embedInput, setEmbedInput] = useState("");
  const [embedResult, setEmbedResult] = useState("");

  const [createOpen, setCreateOpen] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<Guardrail | null>(null);
  const [grName, setGrName] = useState("");
  const [grDesc, setGrDesc] = useState("");
  const [grBlockedWords, setGrBlockedWords] = useState("");
  const [grProfanity, setGrProfanity] = useState(true);
  const [grDeniedTopic, setGrDeniedTopic] = useState("");
  const [grPiiType, setGrPiiType] = useState("EMAIL");
  const [grPiiAction, setGrPiiAction] = useState<"ANONYMIZE" | "BLOCK">("ANONYMIZE");
  const [grBlockedInMsg, setGrBlockedInMsg] = useState("Sorry, this request was blocked by a Bedrock guardrail.");
  const [grBlockedOutMsg, setGrBlockedOutMsg] = useState("Sorry, this response was blocked by a Bedrock guardrail.");
  const [busy, setBusy] = useState(false);

  // Guardrail live test state inside SplitPanel
  const [testInput, setTestInput] = useState("");
  const [testOutput, setTestOutput] = useState<string | null>(null);

  const openInPlayground = (modelId: string) => {
    setSelectedModel(modelId);
    navigate("bedrock", "playground");
  };

  const modelCols = useMemo<AwsColumnDef<FoundationModel>[]>(
    () => [
      {
        id: "name",
        header: "Model name",
        alwaysVisible: true,
        sortValue: (r) => r.modelName || r.modelId || "",
        cell: (r) => (
          <Link onFollow={() => r.modelId && openInPlayground(r.modelId)}>
            {r.modelName || r.modelId || "—"}
          </Link>
        ),
      },
      { id: "id", header: "Model ID", sortValue: (r) => r.modelId || "", cell: (r) => <AwsCopyableValue value={r.modelId} copyLabel="model ID" /> },
      { id: "provider", header: "Provider", sortValue: (r) => r.providerName || "", cell: (r) => r.providerName || "—" },
      { id: "in", header: "Input modalities", cell: (r) => (r.inputModalities ?? []).join(", ") || "—" },
      { id: "out", header: "Output modalities", cell: (r) => (r.outputModalities ?? []).join(", ") || "—" },
      {
        id: "streaming",
        header: "Streaming",
        cell: (r) => (
          <Badge color={r.responseStreamingSupported ? "green" : "grey"}>
            {r.responseStreamingSupported ? "Supported" : "No"}
          </Badge>
        ),
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [],
  );

  const grCols = useMemo<AwsColumnDef<Guardrail>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (r) => r.name || "", cell: (r) => r.name || "—" },
      { id: "id", header: "ID", cell: (r) => <AwsCopyableValue value={r.id || r.guardrailId} copyLabel="guardrail ID" /> },
      { id: "status", header: "Status", cell: (r) => <StatusIndicator type="success">{r.status || "READY"}</StatusIndicator> },
      { id: "ver", header: "Version", cell: (r) => r.version || "DRAFT" },
      { id: "desc", header: "Description", cell: (r) => r.description || "—" },
      { id: "arn", header: "ARN", defaultVisible: false, cell: (r) => <AwsCopyableValue value={r.arn || r.guardrailArn} copyLabel="ARN" /> },
    ],
    [],
  );

  const ipCols = useMemo<AwsColumnDef<InferenceProfile>[]>(
    () => [
      { id: "id", header: "Profile ID", alwaysVisible: true, sortValue: (r) => r.inferenceProfileId || "", cell: (r) => <AwsCopyableValue value={r.inferenceProfileId} copyLabel="profile ID" /> },
      { id: "name", header: "Name", cell: (r) => r.inferenceProfileName || "—" },
      { id: "type", header: "Type", cell: (r) => r.type || "SYSTEM_DEFINED" },
      { id: "status", header: "Status", cell: (r) => <StatusIndicator type="success">{r.status || "ACTIVE"}</StatusIndicator> },
      { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.inferenceProfileArn} copyLabel="ARN" /> },
    ],
    [],
  );

  const modelCol = useAwsCollection({
    items: models,
    columnDefinitions: modelCols,
    trackBy: (r) => r.modelId || "",
    storageKey: "bedrock.models",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter foundation models",
    filteringProperties: [
      { key: "provider", propertyLabel: "Provider", getValue: (r) => r.providerName },
      { key: "name", propertyLabel: "Model name", getValue: (r) => r.modelName },
      { key: "id", propertyLabel: "Model ID", getValue: (r) => r.modelId },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: modelsQ.isLoading,
    emptyTitle: "No foundation models",
    emptySubtitle: "No foundation models returned for this region.",
  });
  const grCol = useAwsCollection({
    items: guardrails,
    columnDefinitions: grCols,
    trackBy: (r) => `${r.id || r.guardrailId}@${r.version || "DRAFT"}`,
    storageKey: "bedrock.guardrails",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter guardrails",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (r) => r.name },
      { key: "status", propertyLabel: "Status", getValue: (r) => r.status },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: guardrailsQ.isLoading,
    emptyTitle: "No guardrails",
    emptySubtitle: "Create a guardrail to filter harmful content, denied topics, and PII.",
    emptyAction: <Button variant="primary" onClick={() => setCreateOpen(true)}>Create guardrail</Button>,
  });
  const ipCol = useAwsCollection({
    items: profiles,
    columnDefinitions: ipCols,
    trackBy: (r) => r.inferenceProfileId || "",
    storageKey: "bedrock.profiles",
    emptyTitle: "No inference profiles",
  });

  const selectedGrDetailQ = useQuery({
    queryKey: ["bedrock", "guardrail-detail", activeRegion, grCol.selectedItems[0]?.id, grCol.selectedItems[0]?.version],
    queryFn: () => {
      const sel = grCol.selectedItems[0]!;
      const gid = sel.id || sel.guardrailId || "";
      const ver = sel.version || "DRAFT";
      return awsRest<Guardrail>(
        "bedrock", "GetGuardrail", "GET", `/guardrails/${encodeURIComponent(gid)}?guardrailVersion=${encodeURIComponent(ver)}`,
        { region: activeRegion, parseJson: true },
      );
    },
    enabled: view === "guardrails" && grCol.selectedItems.length === 1,
  });

  const runTestGuardrail = async (grId: string, ver: string) => {
    if (!testInput.trim()) return;
    setBusy(true);
    try {
      const res = await awsRest<{ action?: string; outputs?: Array<{ text?: string }>; assessments?: unknown[] }>(
        "bedrock-runtime", "ApplyGuardrail", "POST",
        `/guardrail/${encodeURIComponent(grId)}/version/${encodeURIComponent(ver)}/apply`,
        {
          region: activeRegion,
          body: { source: "INPUT", content: [{ text: { text: testInput } }] },
          parseJson: true,
        },
      );
      setTestOutput(`Action: ${res.action}\nOutput: ${res.outputs?.[0]?.text ?? ""}\nAssessments: ${JSON.stringify(res.assessments ?? [], null, 2)}`);
    } catch (e) {
      notifyError("ApplyGuardrail failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (view === "models" && modelCol.selectedItems.length === 1) {
      const m = modelCol.selectedItems[0];
      setSplitPanel({
        header: m.modelName || m.modelId || "Model details",
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs
              columns={2}
              items={[
                { label: "Model ID", value: <AwsCopyableValue value={m.modelId} copyLabel="model ID" /> },
                { label: "Model ARN", value: <AwsCopyableValue value={m.modelArn} copyLabel="model ARN" /> },
                { label: "Provider", value: m.providerName || "—" },
                { label: "Status", value: <StatusIndicator type="success">{m.modelLifecycle?.status || "ACTIVE"}</StatusIndicator> },
                { label: "Input modalities", value: (m.inputModalities ?? []).join(", ") || "—" },
                { label: "Output modalities", value: (m.outputModalities ?? []).join(", ") || "—" },
                { label: "Response streaming", value: m.responseStreamingSupported ? "Supported" : "Not supported" },
                { label: "Inference types", value: (m.inferenceTypesSupported ?? ["ON_DEMAND"]).join(", ") },
              ]}
            />
            {m.modelId && (
              <Button variant="primary" onClick={() => openInPlayground(m.modelId!)}>
                Open in playground
              </Button>
            )}
          </SpaceBetween>
        ),
      });
      return;
    }
    if (view === "guardrails" && grCol.selectedItems.length === 1) {
      const sel = selectedGrDetailQ.data ?? grCol.selectedItems[0];
      const gid = sel.id || sel.guardrailId || "";
      const ver = sel.version || "DRAFT";
      setSplitPanel({
        header: `Guardrail: ${sel.name || gid}`,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs
              columns={2}
              items={[
                { label: "Guardrail ID", value: <AwsCopyableValue value={gid} copyLabel="guardrail ID" /> },
                { label: "Version", value: ver },
                { label: "Status", value: <StatusIndicator type="success">{sel.status || "READY"}</StatusIndicator> },
                { label: "ARN", value: <AwsCopyableValue value={sel.arn || sel.guardrailArn} copyLabel="ARN" /> },
                { label: "Blocked words", value: (sel.wordPolicyConfig?.wordsConfig ?? []).map((w) => w.text).join(", ") || "None" },
                { label: "PII policies", value: (sel.sensitiveInformationPolicyConfig?.piiEntitiesConfig ?? []).map((p) => `${p.type}:${p.action}`).join(", ") || "None" },
              ]}
            />
            <Container header={<Header variant="h3">Test guardrail (ApplyGuardrail)</Header>}>
              <SpaceBetween size="s">
                <FormField label="Sample input text">
                  <Textarea rows={2} value={testInput} onChange={({ detail }) => setTestInput(detail.value)} placeholder="Try an email like alice@example.com or a blocked word..." />
                </FormField>
                <SpaceBetween direction="horizontal" size="xs">
                  <Button loading={busy} onClick={() => void runTestGuardrail(gid, ver)}>Test guardrail</Button>
                  <Button onClick={async () => {
                    try {
                      const v = await awsRest<{ version?: string }>("bedrock", "CreateGuardrailVersion", "POST", `/guardrails/${encodeURIComponent(gid)}`, { region: activeRegion, body: {}, parseJson: true });
                      notifySuccess(`Published version ${v.version}`);
                      await qc.invalidateQueries({ queryKey: ["bedrock", "guardrails"] });
                    } catch (e) {
                      notifyError("Publish version failed", errMsg(e));
                    }
                  }}>Create version</Button>
                </SpaceBetween>
                {testOutput && (
                  <Box variant="code" color="text-body-secondary">
                    <pre style={{ margin: 0, whiteSpace: "pre-wrap" }}>{testOutput}</pre>
                  </Box>
                )}
              </SpaceBetween>
            </Container>
          </SpaceBetween>
        ),
      });
      return;
    }
    clearSplitPanel();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, modelCol.selectedItems, grCol.selectedItems, selectedGrDetailQ.data, testInput, testOutput, busy]);

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const createGuardrail = async () => {
    if (!grName.trim()) return;
    setBusy(true);
    try {
      const words = grBlockedWords.split(",").map((w) => w.trim()).filter(Boolean).map((text) => ({ text }));
      const body: Record<string, unknown> = {
        name: grName.trim(),
        description: grDesc.trim() || "Guardrail created in AWS Arena",
        blockedInputMessaging: grBlockedInMsg.trim() || "Blocked by guardrail.",
        blockedOutputsMessaging: grBlockedOutMsg.trim() || "Blocked by guardrail.",
        wordPolicyConfig: {
          wordsConfig: words,
          managedWordListsConfig: grProfanity ? [{ type: "PROFANITY" }] : [],
        },
        sensitiveInformationPolicyConfig: {
          piiEntitiesConfig: grPiiType ? [{ type: grPiiType, action: grPiiAction }] : [],
        },
      };
      if (grDeniedTopic.trim()) {
        body.topicPolicyConfig = {
          topicsConfig: [{ name: grDeniedTopic.trim(), definition: `Block discussions about ${grDeniedTopic.trim()}`, type: "DENY" }],
        };
      }
      await awsRest("bedrock", "CreateGuardrail", "POST", "/guardrails", {
        region: activeRegion,
        body,
        parseJson: true,
      });
      notifySuccess(`Guardrail ${grName.trim()} created`);
      setCreateOpen(false);
      setGrName("");
      setGrDesc("");
      setGrBlockedWords("");
      setGrDeniedTopic("");
      await qc.invalidateQueries({ queryKey: ["bedrock", "guardrails"] });
    } catch (e) {
      notifyError("CreateGuardrail failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const confirmDeleteGuardrail = async () => {
    const gid = deleteTarget?.id || deleteTarget?.guardrailId;
    if (!gid) return;
    setBusy(true);
    try {
      await awsRest("bedrock", "DeleteGuardrail", "DELETE", `/guardrails/${encodeURIComponent(gid)}`, { region: activeRegion });
      notifySuccess(`Guardrail ${deleteTarget?.name || gid} deleted`);
      setDeleteTarget(null);
      grCol.setSelectedItems([]);
      await qc.invalidateQueries({ queryKey: ["bedrock", "guardrails"] });
    } catch (e) {
      notifyError("DeleteGuardrail failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const enableLogging = async () => {
    setBusy(true);
    try {
      await awsRest("bedrock", "PutModelInvocationLoggingConfiguration", "PUT", "/logging/modelinvocations", {
        region: activeRegion,
        body: {
          loggingConfig: {
            cloudWatchConfig: { logGroupName: logGroupInput.trim() || "/aws/bedrock/invocations" },
            textDataDeliveryEnabled: true,
          },
        },
        parseJson: true,
      });
      notifySuccess("Model invocation logging enabled");
      await qc.invalidateQueries({ queryKey: ["bedrock", "logging"] });
    } catch (e) {
      notifyError("Enable logging failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const runConverse = async () => {
    if (!selectedModel.trim() || !userPrompt.trim()) return;
    const prompt = userPrompt.trim();
    const nextHistory: ChatMessage[] = [...chatHistory, { role: "user", text: prompt }];
    setChatHistory(nextHistory);
    setUserPrompt("");
    setBusy(true);
    setPlayErr(null);
    try {
      const payload: Record<string, unknown> = {
        messages: nextHistory.map((m) => ({ role: m.role, content: [{ text: m.text }] })),
        inferenceConfig: {
          maxTokens: Math.max(16, Number(maxTokens) || 512),
          temperature: Math.min(1, Math.max(0, Number(temperature) || 0.7)),
          topP: Math.min(1, Math.max(0.01, Number(topP) || 0.9)),
        },
      };
      if (systemPrompt.trim()) {
        payload.system = [{ text: systemPrompt.trim() }];
      }
      if (selectedGuardrail) {
        const [id, ver] = selectedGuardrail.split("@");
        payload.guardrailConfig = { guardrailIdentifier: id, guardrailVersion: ver || "DRAFT" };
      }
      if (streamMode) {
        const sRes = await awsRest<{ stream?: Array<{ contentBlockDelta?: { delta?: { text?: string } }; messageStop?: { stopReason?: string }; metadata?: { usage?: { inputTokens?: number; outputTokens?: number; totalTokens?: number }; metrics?: { latencyMs?: number } } }> }>(
          "bedrock-runtime", "ConverseStream", "POST", `/model/${encodeURIComponent(selectedModel.trim())}/converse-stream`,
          { region: activeRegion, body: payload, parseJson: true },
        );
        const chunks = (sRes.stream ?? []).map((ev) => ev.contentBlockDelta?.delta?.text || "").join("");
        const stop = (sRes.stream ?? []).find((ev) => ev.messageStop)?.messageStop?.stopReason ?? "end_turn";
        const metaEv = (sRes.stream ?? []).find((ev) => ev.metadata)?.metadata;
        const meta = `stream · in: ${metaEv?.usage?.inputTokens ?? 0} · out: ${metaEv?.usage?.outputTokens ?? 0} · total: ${metaEv?.usage?.totalTokens ?? 0} tokens · ${metaEv?.metrics?.latencyMs ?? 0} ms · stop: ${stop}`;
        setChatHistory([...nextHistory, { role: "assistant", text: chunks || JSON.stringify(sRes, null, 2), meta, intervened: stop === "guardrail_intervened" }]);
      } else {
        const res = await awsRest<ConverseResponse>(
          "bedrock-runtime", "Converse", "POST", `/model/${encodeURIComponent(selectedModel.trim())}/converse`,
          { region: activeRegion, body: payload, parseJson: true },
        );
        const text = (res.output?.message?.content ?? []).map((c) => c.text || "").join("\n") || JSON.stringify(res, null, 2);
        const intervened = res.stopReason === "guardrail_intervened";
        const meta = `in: ${res.usage?.inputTokens ?? 0} · out: ${res.usage?.outputTokens ?? 0} · total: ${res.usage?.totalTokens ?? 0} tokens · ${res.metrics?.latencyMs ?? 0} ms · stop: ${res.stopReason ?? "end_turn"}${res._backend ? ` · ${res._backend}` : ""}`;
        setChatHistory([...nextHistory, { role: "assistant", text, meta, intervened }]);
      }
    } catch (e) {
      setPlayErr(errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create guardrail"
        description="Define content filtering, denied topics, word filters, and PII protection for Amazon Bedrock."
        service="bedrock"
        view="guardrails"
        iconId="bedrock"
        submitLabel="Create guardrail"
        loading={busy}
        submitDisabled={!grName.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void createGuardrail()}
        summary={
          <Container header={<Header variant="h2">Summary</Header>}>
            <KeyValuePairs
              columns={1}
              items={[
                { label: "Name", value: grName.trim() || "—" },
                { label: "Profanity filter", value: grProfanity ? "Enabled" : "Disabled" },
                { label: "Blocked words", value: grBlockedWords.trim() || "None" },
                { label: "Denied topic", value: grDeniedTopic.trim() || "None" },
                { label: "PII rule", value: grPiiType ? `${grPiiType} (${grPiiAction})` : "None" },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Guardrail details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Name">
              <Input value={grName} onChange={({ detail }) => setGrName(detail.value)} placeholder="prod-pii-guardrail" />
            </FormField>
            <FormField label="Description">
              <Input value={grDesc} onChange={({ detail }) => setGrDesc(detail.value)} placeholder="Blocks sensitive content and PII" />
            </FormField>
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2">Word &amp; topic filters</Header>}>
          <SpaceBetween size="m">
            <FormField label="Custom blocked words (comma-separated)">
              <Input value={grBlockedWords} onChange={({ detail }) => setGrBlockedWords(detail.value)} placeholder="secret-project, internal-codename" />
            </FormField>
            <Toggle checked={grProfanity} onChange={({ detail }) => setGrProfanity(detail.checked)}>
              Enable managed profanity word list
            </Toggle>
            <FormField label="Denied topic (optional)">
              <Input value={grDeniedTopic} onChange={({ detail }) => setGrDeniedTopic(detail.value)} placeholder="cryptocurrency investment advice" />
            </FormField>
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2">Sensitive information (PII)</Header>}>
          <ColumnLayout columns={2}>
            <FormField label="PII entity type">
              <Select
                selectedOption={PII_TYPES.find((p) => p.value === grPiiType) ?? null}
                onChange={({ detail }) => setGrPiiType(detail.selectedOption.value || "")}
                options={[{ label: "None", value: "" }, ...PII_TYPES]}
              />
            </FormField>
            <FormField label="Guardrail action">
              <Select
                selectedOption={{ label: grPiiAction, value: grPiiAction }}
                onChange={({ detail }) => setGrPiiAction((detail.selectedOption.value as "ANONYMIZE" | "BLOCK") || "ANONYMIZE")}
                options={[
                  { label: "ANONYMIZE (mask PII)", value: "ANONYMIZE" },
                  { label: "BLOCK (reject message)", value: "BLOCK" },
                ]}
              />
            </FormField>
          </ColumnLayout>
        </Container>
        <Container header={<Header variant="h2">Blocked messaging</Header>}>
          <SpaceBetween size="m">
            <FormField label="Blocked input message">
              <Input value={grBlockedInMsg} onChange={({ detail }) => setGrBlockedInMsg(detail.value)} />
            </FormField>
            <FormField label="Blocked output message">
              <Input value={grBlockedOutMsg} onChange={({ detail }) => setGrBlockedOutMsg(detail.value)} />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  if (view === "playground") {
    const modelOptions = models.length > 0
      ? models.filter((m) => m.modelId).map((m) => ({ label: `${m.modelName || m.modelId} (${m.providerName || "AWS"})`, value: m.modelId! }))
      : [{ label: selectedModel, value: selectedModel }];
    const grOptions = [
      { label: "None", value: "" },
      ...guardrails.map((g) => ({
        label: `${g.name || g.id} (${g.version || "DRAFT"})`,
        value: `${g.id || g.guardrailId}@${g.version || "DRAFT"}`,
      })),
    ];
    const logEnabled = !!loggingQ.data?.loggingConfig?.cloudWatchConfig?.logGroupName;

    return (
      <SpaceBetween size="l">
        <Header
          variant="h1"
          info={<AwsInfoLink service="bedrock" view={view} />}
          description="Interactive Amazon Bedrock Runtime Converse playground with Guardrails, inference parameters, and CloudWatch invocation logging."
          actions={
            <Button disabled={chatHistory.length === 0} onClick={() => setChatHistory([])}>Clear chat</Button>
          }
        >
          Bedrock Chat Playground
        </Header>

        {playErr && <AccessDeniedAlert error={new Error(playErr)} header="Converse invocation failed" />}

        <Alert
          type={logEnabled ? "success" : "info"}
          action={
            !logEnabled ? (
              <Button loading={busy} onClick={() => void enableLogging()}>Enable logging</Button>
            ) : undefined
          }
        >
          {logEnabled
            ? `Model invocation logging active → CloudWatch Logs group ${loggingQ.data?.loggingConfig?.cloudWatchConfig?.logGroupName}`
            : (
              <SpaceBetween direction="horizontal" size="s" alignItems="center">
                <span>Model invocation logging is disabled. Log group:</span>
                <Input value={logGroupInput} onChange={({ detail }) => setLogGroupInput(detail.value)} />
              </SpaceBetween>
            )}
        </Alert>

        <ColumnLayout columns={2} variant="text-grid">
          <Container header={<Header variant="h2">Configurations</Header>}>
            <SpaceBetween size="m">
              <FormField label="Model">
                <Select
                  selectedOption={modelOptions.find((o) => o.value === selectedModel) ?? { label: selectedModel, value: selectedModel }}
                  onChange={({ detail }) => setSelectedModel(detail.selectedOption.value || selectedModel)}
                  options={modelOptions}
                  filteringType="auto"
                />
              </FormField>
              <FormField label="Guardrail (optional)" description="Enforces blocked words, denied topics, and PII policies.">
                <Select
                  selectedOption={grOptions.find((o) => o.value === selectedGuardrail) ?? grOptions[0]}
                  onChange={({ detail }) => setSelectedGuardrail(detail.selectedOption.value || "")}
                  options={grOptions}
                />
              </FormField>
              <ColumnLayout columns={3}>
                <FormField label="Temperature">
                  <Input type="number" value={temperature} onChange={({ detail }) => setTemperature(detail.value)} />
                </FormField>
                <FormField label="Max tokens">
                  <Input type="number" value={maxTokens} onChange={({ detail }) => setMaxTokens(detail.value)} />
                </FormField>
                <FormField label="Top P">
                  <Input type="number" value={topP} onChange={({ detail }) => setTopP(detail.value)} />
                </FormField>
              </ColumnLayout>
              <FormField label="System prompt">
                <Textarea rows={2} value={systemPrompt} onChange={({ detail }) => setSystemPrompt(detail.value)} />
              </FormField>
              <Toggle checked={streamMode} onChange={({ detail }) => setStreamMode(detail.checked)}>
                Stream response (ConverseStream)
              </Toggle>
            </SpaceBetween>
          </Container>

          <Container header={<Header variant="h2" counter={`(${chatHistory.length})`}>Conversation</Header>}>
            <SpaceBetween size="m">
              {chatHistory.length === 0 ? (
                <Box color="text-body-secondary">Send a message to start a multi-turn Converse session.</Box>
              ) : (
                <SpaceBetween size="s">
                  {chatHistory.map((m, i) => (
                    <Container
                      key={i}
                      header={
                        <SpaceBetween direction="horizontal" size="xs" alignItems="center">
                          <Badge color={m.role === "user" ? "blue" : m.intervened ? "red" : "green"}>
                            {m.role === "user" ? "User" : m.intervened ? "Guardrail intervened" : "Assistant"}
                          </Badge>
                          {m.meta && <Box variant="small" color="text-body-secondary">{m.meta}</Box>}
                        </SpaceBetween>
                      }
                    >
                      <Box variant="p">{m.text}</Box>
                    </Container>
                  ))}
                </SpaceBetween>
              )}
              <FormField label="Message">
                <Textarea
                  rows={3}
                  value={userPrompt}
                  onChange={({ detail }) => setUserPrompt(detail.value)}
                  placeholder="Ask anything or test a guardrail rule (e.g. email or blocked word)..."
                />
              </FormField>
              <Button variant="primary" loading={busy} disabled={!userPrompt.trim()} onClick={() => void runConverse()}>
                Run
              </Button>
            </SpaceBetween>
          </Container>
        </ColumnLayout>
        <Container header={<Header variant="h2">Embeddings (InvokeModel)</Header>}>
          <SpaceBetween size="m">
            <FormField label="Input text" description="Generates embeddings using amazon.titan-embed-text-v2:0">
              <Input value={embedInput} onChange={({ detail }) => setEmbedInput(detail.value)} placeholder="Enter text to embed..." />
            </FormField>
            <Button
              loading={busy}
              disabled={!embedInput.trim()}
              onClick={async () => {
                setBusy(true);
                try {
                  const res = await awsRest<{ embedding?: number[]; inputTextTokenCount?: number }>(
                    "bedrock-runtime", "InvokeModel", "POST", "/model/amazon.titan-embed-text-v2%3A0/invoke",
                    { region: activeRegion, body: { inputText: embedInput.trim() }, parseJson: true },
                  );
                  setEmbedResult(JSON.stringify(res, null, 2));
                  notifySuccess(`Generated ${res.embedding?.length ?? 0}-dim embedding`);
                } catch (e) {
                  notifyError("Embedding failed", errMsg(e));
                } finally {
                  setBusy(false);
                }
              }}
            >
              Generate embedding
            </Button>
            {embedResult && <CodeEditorPanel readOnly language="json" value={embedResult} rows={8} ariaLabel="Embedding output JSON" />}
          </SpaceBetween>
        </Container>
      </SpaceBetween>
    );
  }

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        info={<AwsInfoLink service="bedrock" view={view} />}
        description="Foundation models, cross-region inference profiles, content guardrails, and runtime playground."
        actions={
          view === "guardrails" ? (
            <SpaceBetween direction="horizontal" size="xs">
              <Button iconName="refresh" onClick={() => void guardrailsQ.refetch()} />
              <Button disabled={grCol.selectedItems.length === 0} onClick={() => setDeleteTarget(grCol.selectedItems[0])}>Delete</Button>
              <Button variant="primary" onClick={() => setCreateOpen(true)}>Create guardrail</Button>
            </SpaceBetween>
          ) : view === "models" ? (
            <Button variant="primary" onClick={() => navigate("bedrock", "playground")}>Open playground</Button>
          ) : undefined
        }
      >
        Amazon Bedrock
      </Header>
      {modelsQ.error && view === "models" && <AccessDeniedAlert error={modelsQ.error} />}
      {guardrailsQ.error && view === "guardrails" && <AccessDeniedAlert error={guardrailsQ.error} />}
      {profilesQ.error && view === "inference-profiles" && <AccessDeniedAlert error={profilesQ.error} />}
      {view === "models" && (
        <Table {...modelCol.tableProps} stickyHeader={false} header={<Header variant="h2" counter={modelCol.headerCounter}>Foundation models</Header>} loading={modelsQ.isLoading} />
      )}
      {view === "guardrails" && (
        <Table {...grCol.tableProps} stickyHeader={false} header={<Header variant="h2" counter={grCol.headerCounter}>Guardrails</Header>} loading={guardrailsQ.isLoading} />
      )}
      {view === "inference-profiles" && (
        <Table {...ipCol.tableProps} stickyHeader={false} header={<Header variant="h2" counter={ipCol.headerCounter}>Inference profiles</Header>} loading={profilesQ.isLoading} />
      )}
      <AwsConfirmDeleteModal
        visible={deleteTarget !== null}
        title="Delete guardrail"
        resourceType="guardrail"
        resourceNames={deleteTarget ? [deleteTarget.name || deleteTarget.id || ""] : []}
        loading={busy}
        onDismiss={() => setDeleteTarget(null)}
        onConfirm={() => void confirmDeleteGuardrail()}
      />
    </SpaceBetween>
  );
}
