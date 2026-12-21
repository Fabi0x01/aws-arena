import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface FoundationModel {
  modelId?: string;
  modelName?: string;
  providerName?: string;
  inputModalities?: string[];
  outputModalities?: string[];
}

interface Guardrail {
  id?: string;
  arn?: string;
  name?: string;
  status?: string;
  version?: string;
  description?: string;
}

interface InferenceProfile {
  inferenceProfileId?: string;
  inferenceProfileName?: string;
  inferenceProfileArn?: string;
  status?: string;
  type?: string;
}

interface ConverseResponse {
  output?: { message?: { role?: string; content?: Array<{ text?: string }> } };
  usage?: { inputTokens?: number; outputTokens?: number; totalTokens?: number };
  stopReason?: string;
}

export function BedrockPage() {
  const { route, activeRegion } = useConsole();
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
    enabled: view === "guardrails",
  });
  const profilesQ = useQuery({
    queryKey: ["bedrock", "profiles", activeRegion],
    queryFn: () =>
      awsRest<{ inferenceProfileSummaries?: InferenceProfile[] }>(
        "bedrock", "ListInferenceProfiles", "GET", "/inference-profiles", { parseJson: true, region: activeRegion },
      ),
    enabled: view === "inference-profiles",
  });

  const models = useMemo(() => modelsQ.data?.modelSummaries ?? [], [modelsQ.data?.modelSummaries]);
  const guardrails = useMemo(() => guardrailsQ.data?.guardrails ?? [], [guardrailsQ.data?.guardrails]);
  const profiles = useMemo(() => profilesQ.data?.inferenceProfileSummaries ?? [], [profilesQ.data?.inferenceProfileSummaries]);

  const modelCols = useMemo<AwsColumnDef<FoundationModel>[]>(
    () => [
      { id: "id", header: "Model ID", alwaysVisible: true, sortValue: (r) => r.modelId || "", cell: (r) => <AwsCopyableValue value={r.modelId} copyLabel="model ID" /> },
      { id: "name", header: "Name", sortValue: (r) => r.modelName || "", cell: (r) => r.modelName || "—" },
      { id: "provider", header: "Provider", sortValue: (r) => r.providerName || "", cell: (r) => r.providerName || "—" },
      { id: "in", header: "Input", cell: (r) => (r.inputModalities ?? []).join(", ") || "—" },
      { id: "out", header: "Output", cell: (r) => (r.outputModalities ?? []).join(", ") || "—" },
    ],
    [],
  );
  const grCols = useMemo<AwsColumnDef<Guardrail>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (r) => r.name || "", cell: (r) => r.name || "—" },
      { id: "id", header: "ID", cell: (r) => <AwsCopyableValue value={r.id} copyLabel="guardrail ID" /> },
      { id: "status", header: "Status", cell: (r) => <StatusIndicator type="success">{r.status || "READY"}</StatusIndicator> },
      { id: "ver", header: "Version", cell: (r) => r.version || "DRAFT" },
      { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.arn} copyLabel="ARN" /> },
    ],
    [],
  );
  const ipCols = useMemo<AwsColumnDef<InferenceProfile>[]>(
    () => [
      { id: "id", header: "Profile ID", alwaysVisible: true, sortValue: (r) => r.inferenceProfileId || "", cell: (r) => r.inferenceProfileId || "—" },
      { id: "name", header: "Name", cell: (r) => r.inferenceProfileName || "—" },
      { id: "type", header: "Type", cell: (r) => r.type || "—" },
      { id: "status", header: "Status", cell: (r) => <StatusIndicator type="success">{r.status || "ACTIVE"}</StatusIndicator> },
      { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.inferenceProfileArn} copyLabel="ARN" /> },
    ],
    [],
  );

  const modelCol = useAwsCollection({ items: models, columnDefinitions: modelCols, trackBy: (r) => r.modelId || "", storageKey: "bedrock.models", emptyTitle: "No foundation models" });
  const grCol = useAwsCollection({ items: guardrails, columnDefinitions: grCols, trackBy: (r) => r.id || r.arn || "", storageKey: "bedrock.guardrails", selectionType: "single", emptyTitle: "No guardrails" });
  const ipCol = useAwsCollection({ items: profiles, columnDefinitions: ipCols, trackBy: (r) => r.inferenceProfileId || "", storageKey: "bedrock.profiles", emptyTitle: "No inference profiles" });

  const [createOpen, setCreateOpen] = useState(false);
  const [grName, setGrName] = useState("");
  const [grDesc, setGrDesc] = useState("");
  const [busy, setBusy] = useState(false);

  // Playground state
  const [selectedModel, setSelectedModel] = useState("anthropic.claude-3-5-sonnet-20241022-v2:0");
  const [systemPrompt, setSystemPrompt] = useState("You are a helpful AWS cloud architect.");
  const [userPrompt, setUserPrompt] = useState("Summarize S3 Tables vs S3 Vectors in 2 sentences.");
  const [replyText, setReplyText] = useState("");
  const [usageText, setUsageText] = useState("");
  const [playErr, setPlayErr] = useState<string | null>(null);

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const createGuardrail = async () => {
    if (!grName.trim()) return;
    setBusy(true);
    try {
      await awsRest("bedrock", "CreateGuardrail", "POST", "/guardrails", {
        region: activeRegion,
        body: {
          name: grName.trim(),
          description: grDesc.trim() || "Guardrail created in AWS Arena",
          blockedInputMessaging: "Blocked by guardrail.",
          blockedOutputsMessaging: "Blocked by guardrail.",
        },
        parseJson: true,
      });
      notifySuccess(`Guardrail ${grName.trim()} created`);
      setCreateOpen(false);
      setGrName("");
      setGrDesc("");
      await qc.invalidateQueries({ queryKey: ["bedrock", "guardrails"] });
    } catch (e) {
      notifyError("CreateGuardrail failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const deleteGuardrail = async () => {
    const sel = grCol.selectedItems[0];
    if (!sel?.id) return;
    try {
      await awsRest("bedrock", "DeleteGuardrail", "DELETE", `/guardrails/${encodeURIComponent(sel.id)}`, { region: activeRegion });
      notifySuccess(`Guardrail ${sel.name || sel.id} deleted`);
      await qc.invalidateQueries({ queryKey: ["bedrock", "guardrails"] });
    } catch (e) {
      notifyError("DeleteGuardrail failed", errMsg(e));
    }
  };

  const runConverse = async () => {
    if (!selectedModel.trim() || !userPrompt.trim()) return;
    setBusy(true);
    setPlayErr(null);
    try {
      const payload: Record<string, unknown> = {
        messages: [{ role: "user", content: [{ text: userPrompt }] }],
      };
      if (systemPrompt.trim()) {
        payload.system = [{ text: systemPrompt.trim() }];
      }
      const res = await awsRest<ConverseResponse>(
        "bedrock", "Converse", "POST", `/model/${encodeURIComponent(selectedModel.trim())}/converse`,
        { region: activeRegion, body: payload, parseJson: true },
      );
      const text = (res.output?.message?.content ?? []).map((c) => c.text || "").join("\n");
      setReplyText(text || JSON.stringify(res, null, 2));
      if (res.usage) {
        setUsageText(`Input: ${res.usage.inputTokens ?? 0} tokens · Output: ${res.usage.outputTokens ?? 0} tokens · Total: ${res.usage.totalTokens ?? 0} tokens · Stop: ${res.stopReason ?? "end_turn"}`);
      } else {
        setUsageText(`Stop reason: ${res.stopReason ?? "end_turn"}`);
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
        description="Define content filtering and messaging guardrails for Amazon Bedrock."
        breadcrumbs={[
          { text: "Amazon Bedrock", href: "#bedrock/models" },
          { text: "Guardrails", href: "#bedrock/guardrails" },
          { text: "Create guardrail", href: "#bedrock/guardrails" },
        ]}
        submitText="Create guardrail"
        submitting={busy}
        disableSubmit={!grName.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={createGuardrail}
      >
        <Container header={<Header variant="h2">Guardrail details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Name">
              <Input value={grName} onChange={({ detail }) => setGrName(detail.value)} placeholder="prod-pii-guardrail" />
            </FormField>
            <FormField label="Description">
              <Input value={grDesc} onChange={({ detail }) => setGrDesc(detail.value)} placeholder="Blocks sensitive content" />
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
    return (
      <SpaceBetween size="l">
        <Header
          variant="h1"
          info={<AwsInfoLink service="bedrock" view={view} />}
          description="Send prompts to Bedrock Runtime using the Converse API (supports Floci stub or Ollama/OpenAI proxy via ARENA_BEDROCK_BACKEND=proxy)."
        >
          <SpaceBetween direction="horizontal" size="xs" alignItems="center">
            <ServiceIcon id="bedrock" size="md" />
            <span>Bedrock Model playground</span>
          </SpaceBetween>
        </Header>
        {playErr && <AccessDeniedAlert error={new Error(playErr)} title="Converse invocation failed" />}
        <Container header={<Header variant="h2">Converse request</Header>}>
          <SpaceBetween size="m">
            <FormField label="Model ID">
              <Select
                selectedOption={modelOptions.find((o) => o.value === selectedModel) ?? { label: selectedModel, value: selectedModel }}
                onChange={({ detail }) => setSelectedModel(detail.selectedOption.value || selectedModel)}
                options={modelOptions}
                filteringType="auto"
              />
            </FormField>
            <FormField label="System prompt">
              <Input value={systemPrompt} onChange={({ detail }) => setSystemPrompt(detail.value)} />
            </FormField>
            <FormField label="User message">
              <Textarea rows={4} value={userPrompt} onChange={({ detail }) => setUserPrompt(detail.value)} />
            </FormField>
            <Button variant="primary" loading={busy} onClick={runConverse}>Run Converse</Button>
          </SpaceBetween>
        </Container>
        {replyText && (
          <Container header={<Header variant="h2" description={usageText}>Response</Header>}>
            <Box variant="p">{replyText}</Box>
          </Container>
        )}
      </SpaceBetween>
    );
  }

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        info={<AwsInfoLink service="bedrock" view={view} />}
        actions={
          view === "guardrails" ? (
            <SpaceBetween direction="horizontal" size="xs">
              <Button disabled={grCol.selectedItems.length === 0} onClick={deleteGuardrail}>Delete</Button>
              <Button variant="primary" onClick={() => setCreateOpen(true)}>Create guardrail</Button>
            </SpaceBetween>
          ) : undefined
        }
      >
        <SpaceBetween direction="horizontal" size="xs" alignItems="center">
          <ServiceIcon id="bedrock" size="md" />
          <span>Amazon Bedrock</span>
        </SpaceBetween>
      </Header>
      {modelsQ.error && view === "models" && <AccessDeniedAlert error={modelsQ.error} />}
      {guardrailsQ.error && view === "guardrails" && <AccessDeniedAlert error={guardrailsQ.error} />}
      {profilesQ.error && view === "inference-profiles" && <AccessDeniedAlert error={profilesQ.error} />}
      {view === "models" && (
        <Table {...modelCol.tableProps} header={<Header variant="h2" counter={`(${models.length})`}>Foundation models</Header>} loading={modelsQ.isLoading} />
      )}
      {view === "guardrails" && (
        <Table {...grCol.tableProps} header={<Header variant="h2" counter={`(${guardrails.length})`}>Guardrails</Header>} loading={guardrailsQ.isLoading} />
      )}
      {view === "inference-profiles" && (
        <Table {...ipCol.tableProps} header={<Header variant="h2" counter={`(${profiles.length})`}>Inference profiles</Header>} loading={profilesQ.isLoading} />
      )}
    </SpaceBetween>
  );
}
