export interface ScenarioSummary {
  id: string;
  title: string;
  domain: string;
  difficulty: string;
  summary: string;
  cert_tracks?: string[];
  services?: string[];
  estimated_minutes?: number;
  source?: string;
  proveout_status?: string;
  briefing?: string;
  hints: string[];
}

export interface Session {
  id: string;
  scenario_id: string;
  status: string;
  console_url: string;
  gateway_url: string;
  regions: string[];
  air_gapped?: boolean;
}

export interface CheckResult {
  id: string;
  label: string;
  status: "PASS" | "FAIL" | "ERROR";
  evidence: string;
}

export interface ProveOutReport {
  scenario_id: string;
  valid_static: boolean;
  validation_errors?: string[];
  setup_ok: boolean;
  broken_verified: boolean;
  solution_ok: boolean;
  fixed_verified: boolean;
  passed: boolean;
  initial_checks?: CheckResult[];
  final_checks?: CheckResult[];
  error?: string;
  duration_ms: number;
}

export interface StudioGenerateRequest {
  provider: string;
  api_key?: string;
  model?: string;
  base_url?: string;
  prompt: string;
  domain?: string;
  difficulty?: string;
  cert_tracks?: string[];
  auto_prove_out?: boolean;
}

export interface StudioGenerateResponse {
  yaml_text: string;
  envelope: ScenarioSummary;
  attempts: number;
  validation_errors?: string[];
  proveout_report?: ProveOutReport;
}

async function checkOK(res: Response): Promise<Response> {
  if (!res.ok) {
    let msg = `HTTP ${res.status}`;
    try {
      const data = await res.json();
      if (data && typeof data.error === "string") msg = data.error;
    } catch {
      // ignore non-JSON error bodies
    }
    throw new Error(msg);
  }
  return res;
}

export async function listScenariosWithProgress(): Promise<{ scenarios: ScenarioSummary[]; solved_ids: string[] }> {
  const res = await checkOK(await fetch("/api/arena/scenarios"));
  const data = await res.json();
  return {
    scenarios: data.scenarios ?? [],
    solved_ids: data.solved_ids ?? [],
  };
}

export async function listScenarios(): Promise<ScenarioSummary[]> {
  const { scenarios } = await listScenariosWithProgress();
  return scenarios;
}

export async function fetchRegistry(): Promise<{ services: { id: string; display_name: string; tier: string; operations: string[] }[]; terraform_binary: string }> {
  const res = await checkOK(await fetch("/api/arena/registry"));
  return res.json();
}

export async function getCurrentSession(): Promise<{ session: Session | null; scenario?: ScenarioSummary; cli_env?: string }> {
  const res = await checkOK(await fetch("/api/arena/sessions/current"));
  return res.json();
}

export async function startSession(scenarioId: string, airGapped: boolean, replace = true) {
  const res = await checkOK(await fetch("/api/arena/sessions", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ scenario_id: scenarioId, air_gapped: airGapped, replace }),
  }));
  return res.json();
}

export async function stopSession() {
  await checkOK(await fetch("/api/arena/sessions/current", { method: "DELETE" }));
}

export async function runCheck(): Promise<{ results: CheckResult[]; all_passed: boolean }> {
  const res = await checkOK(await fetch("/api/arena/sessions/current/check", { method: "POST" }));
  return res.json();
}

export async function fetchHint(index: number): Promise<{ hint: string; total: number }> {
  const res = await checkOK(await fetch(`/api/arena/sessions/current/hints/${index}`));
  return res.json();
}

export async function generateStudioScenario(req: StudioGenerateRequest): Promise<StudioGenerateResponse> {
  const res = await checkOK(await fetch("/api/arena/studio/generate", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(req),
  }));
  return res.json();
}

export async function proveOutScenario(yamlText: string): Promise<ProveOutReport> {
  const res = await fetch("/api/arena/studio/proveout", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ yaml_text: yamlText }),
  });
  const data = await res.json();
  if (!res.ok && !("valid_static" in data)) {
    throw new Error(data.error || `HTTP ${res.status}`);
  }
  return data as ProveOutReport;
}

export async function saveCustomScenario(yamlText: string, source: "ai-studio" | "custom", proveOut?: ProveOutReport): Promise<ScenarioSummary> {
  const res = await checkOK(await fetch("/api/arena/studio/scenarios", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ yaml_text: yamlText, source, proveout_report: proveOut }),
  }));
  const data = await res.json();
  return data.scenario;
}

export async function deleteCustomScenario(id: string): Promise<void> {
  await checkOK(await fetch(`/api/arena/studio/scenarios/${encodeURIComponent(id)}`, { method: "DELETE" }));
}
