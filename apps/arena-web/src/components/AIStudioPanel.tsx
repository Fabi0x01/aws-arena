import { useState } from "react";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Multiselect from "@cloudscape-design/components/multiselect";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Textarea from "@cloudscape-design/components/textarea";
import {
  generateStudioScenario,
  proveOutScenario,
  saveCustomScenario,
  type ProveOutReport,
} from "../api";

interface AIStudioPanelProps {
  onSaved: () => Promise<void>;
  onLaunch: (scenarioId: string) => Promise<void>;
}

const PROVIDERS = [
  { label: "Offline Template (No Key)", value: "offline-template" },
  { label: "Google Gemini (BYOK)", value: "gemini" },
  { label: "OpenAI (BYOK)", value: "openai" },
  { label: "Anthropic (BYOK)", value: "anthropic" },
  { label: "OpenAI-Compatible (Custom URL)", value: "openai-compatible" },
];

const DOMAINS = [
  { label: "Networking", value: "Networking" },
  { label: "Security", value: "Security" },
  { label: "Serverless", value: "Serverless" },
  { label: "Governance", value: "Governance" },
  { label: "Containers", value: "Containers" },
  { label: "Compute", value: "Compute" },
  { label: "Operations", value: "Operations" },
];

const DIFFICULTIES = [
  { label: "easy", value: "easy" },
  { label: "medium", value: "medium" },
  { label: "hard", value: "hard" },
];

const TRACK_OPTIONS = ["SAA-C03", "SOA-C02", "DVA-C02", "SAP-C02", "SCS-C02", "ANS-C01"].map((t) => ({
  label: t,
  value: t,
}));

export function AIStudioPanel({ onSaved, onLaunch }: AIStudioPanelProps) {
  const [provider, setProvider] = useState(PROVIDERS[0]);
  const [apiKey, setApiKey] = useState("");
  const [model, setModel] = useState("");
  const [baseURL, setBaseURL] = useState("");
  const [domain, setDomain] = useState(DOMAINS[0]);
  const [difficulty, setDifficulty] = useState(DIFFICULTIES[1]);
  const [tracks, setTracks] = useState([{ label: "SAA-C03", value: "SAA-C03" }]);
  const [prompt, setPrompt] = useState("");
  const [yamlText, setYamlText] = useState("");
  const [proveOut, setProveOut] = useState<ProveOutReport | null>(null);
  const [savedId, setSavedId] = useState<string | null>(null);
  const [statusMsg, setStatusMsg] = useState<{ type: "success" | "error" | "info"; text: string } | null>(null);
  const [busyAction, setBusyAction] = useState<"generate" | "proveout" | "save" | null>(null);
  const busy = busyAction !== null;

  const handleGenerate = async () => {
    setBusyAction("generate");
    setStatusMsg(null);
    setProveOut(null);
    setSavedId(null);
    try {
      const res = await generateStudioScenario({
        provider: provider.value,
        api_key: apiKey.trim() || undefined,
        model: model.trim() || undefined,
        base_url: baseURL.trim() || undefined,
        prompt: prompt.trim() || "Fix broken VPC Security Group ingress",
        domain: domain.value,
        difficulty: difficulty.value,
        cert_tracks: tracks.map((t) => t.value),
        auto_prove_out: false,
      });
      setYamlText(res.yaml_text);
      if (res.validation_errors?.length) {
        setStatusMsg({ type: "error", text: `Validation errors after ${res.attempts} attempt(s): ${res.validation_errors.join("; ")}` });
      } else {
        setStatusMsg({ type: "success", text: `Generated ${res.envelope.id} in ${res.attempts} attempt(s). Run Live Prove-Out to verify.` });
      }
    } catch (e) {
      setStatusMsg({ type: "error", text: String(e) });
    } finally {
      setBusyAction(null);
    }
  };

  const handleProveOut = async () => {
    setBusyAction("proveout");
    setStatusMsg(null);
    try {
      const rep = await proveOutScenario(yamlText);
      setProveOut(rep);
      if (rep.passed) {
        setStatusMsg({ type: "success", text: `Live Prove-Out PASSED in ${rep.duration_ms} ms (broken FAIL -> solution -> fixed PASS).` });
      } else {
        setStatusMsg({ type: "error", text: rep.error || "Live Prove-Out did not pass all stages." });
      }
    } catch (e) {
      setStatusMsg({ type: "error", text: String(e) });
    } finally {
      setBusyAction(null);
    }
  };

  const handleSave = async () => {
    setBusyAction("save");
    setStatusMsg(null);
    try {
      const saved = await saveCustomScenario(yamlText, "ai-studio", proveOut ?? undefined);
      setSavedId(saved.id);
      await onSaved();
      setStatusMsg({ type: "success", text: `Saved scenario "${saved.id}" to the Scenario Bank.` });
    } catch (e) {
      setStatusMsg({ type: "error", text: String(e) });
    } finally {
      setBusyAction(null);
    }
  };

  const needsKey = provider.value !== "offline-template" && provider.value !== "openai-compatible";

  const stageStatus = (ok: boolean, active: boolean): "success" | "error" | "stopped" => {
    if (ok) return "success";
    if (active) return "error";
    return "stopped";
  };

  return (
    <SpaceBetween size="l">
      <Container
        header={
          <Header
            variant="h2"
            description="Generate typed troubleshooting labs with your own LLM key (or offline blueprints) and verify them with Live Prove-Out."
          >
            AI Scenario Studio
          </Header>
        }
      >
        <SpaceBetween size="m">
          <Alert type="info" header="BYOK Privacy">
            API keys are sent only in the active request and are never logged or saved to SQLite or disk.
          </Alert>
          <FormField label="Provider">
            <Select
              selectedOption={provider}
              onChange={({ detail }) => {
                setProvider({ label: detail.selectedOption.label ?? "", value: detail.selectedOption.value ?? "offline-template" });
                setApiKey("");
              }}
              options={PROVIDERS}
            />
          </FormField>
          {provider.value !== "offline-template" && (
            <SpaceBetween size="s">
              <FormField label={needsKey ? "API Key" : "API Key (optional)"}>
                <Input type="password" autoComplete="off" value={apiKey} onChange={({ detail }) => setApiKey(detail.value)} placeholder="sk-..." />
              </FormField>
              <FormField label="Model (optional)">
                <Input value={model} onChange={({ detail }) => setModel(detail.value)} placeholder="gemini-2.5-flash / gpt-4o-mini" />
              </FormField>
              {provider.value === "openai-compatible" && (
                <FormField label="Base URL">
                  <Input value={baseURL} onChange={({ detail }) => setBaseURL(detail.value)} placeholder="https://api.example.com/v1" />
                </FormField>
              )}
            </SpaceBetween>
          )}
          <SpaceBetween direction="horizontal" size="m">
            <FormField label="Domain">
              <Select
                selectedOption={domain}
                onChange={({ detail }) => setDomain({ label: detail.selectedOption.label ?? "", value: detail.selectedOption.value ?? "Networking" })}
                options={DOMAINS}
              />
            </FormField>
            <FormField label="Difficulty">
              <Select
                selectedOption={difficulty}
                onChange={({ detail }) => setDifficulty({ label: detail.selectedOption.label ?? "", value: detail.selectedOption.value ?? "medium" })}
                options={DIFFICULTIES}
              />
            </FormField>
            <FormField label="Certification tracks">
              <Multiselect
                selectedOptions={tracks}
                onChange={({ detail }) => setTracks(detail.selectedOptions.map((o) => ({ label: o.label ?? "", value: o.value ?? "" })))}
                options={TRACK_OPTIONS}
                placeholder="Select tracks"
              />
            </FormField>
          </SpaceBetween>
          <FormField label="Scenario goal / prompt">
            <Textarea
              rows={3}
              value={prompt}
              onChange={({ detail }) => setPrompt(detail.value)}
              placeholder="Example: Private subnet needs DynamoDB Gateway VPCE attached to its route table"
            />
          </FormField>
          <Button variant="primary" loading={busyAction === "generate"} disabled={busy && busyAction !== "generate"} onClick={handleGenerate}>
            Generate Scenario
          </Button>
        </SpaceBetween>
      </Container>

      {statusMsg && <Alert type={statusMsg.type}>{statusMsg.text}</Alert>}

      <Container
        header={
          <Header
            variant="h2"
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button disabled={!yamlText.trim() || (busy && busyAction !== "proveout")} loading={busyAction === "proveout"} onClick={handleProveOut}>
                  Run Live Prove-Out
                </Button>
                <Button disabled={!yamlText.trim() || (busy && busyAction !== "save")} loading={busyAction === "save"} onClick={handleSave}>
                  Save to Bank
                </Button>
                {savedId && (
                  <Button variant="primary" onClick={() => onLaunch(savedId)}>
                    Launch Scenario
                  </Button>
                )}
              </SpaceBetween>
            }
          >
            Scenario YAML Preview
          </Header>
        }
      >
        <Textarea
          rows={14}
          value={yamlText}
          onChange={({ detail }) => {
            setYamlText(detail.value);
            setProveOut(null);
            setSavedId(null);
          }}
          placeholder="Generated ScenarioEnvelope YAML will appear here, or paste your own YAML..."
        />
      </Container>

      {proveOut && (
        <Container header={<Header variant="h2">Live Prove-Out Verdict ({proveOut.duration_ms} ms)</Header>}>
          <SpaceBetween size="xs">
            <StatusIndicator type={stageStatus(proveOut.valid_static, true)}>
              1. Static Validation (Capability Registry & HCL Safety)
            </StatusIndicator>
            <StatusIndicator type={stageStatus(proveOut.setup_ok, proveOut.valid_static)}>
              2. Setup Execution
            </StatusIndicator>
            <StatusIndicator type={stageStatus(proveOut.broken_verified, proveOut.setup_ok)}>
              3. Broken Starting State Verified (FAIL)
            </StatusIndicator>
            <StatusIndicator type={stageStatus(proveOut.solution_ok, proveOut.broken_verified)}>
              4. Solution Steps Execution
            </StatusIndicator>
            <StatusIndicator type={stageStatus(proveOut.fixed_verified, proveOut.solution_ok)}>
              5. Fixed State Verified (PASS)
            </StatusIndicator>
            {proveOut.error && (
              <Box color="text-status-error">{proveOut.error}</Box>
            )}
          </SpaceBetween>
        </Container>
      )}
    </SpaceBetween>
  );
}
