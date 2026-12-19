export interface ScenarioSummary {
  id: string;
  title: string;
  domain: string;
  difficulty: string;
  summary: string;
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

export async function listScenarios(): Promise<ScenarioSummary[]> {
  const res = await fetch("/api/arena/scenarios");
  const data = await res.json();
  return data.scenarios ?? [];
}

export async function getCurrentSession(): Promise<{ session: Session | null; scenario?: ScenarioSummary; cli_env?: string }> {
  const res = await fetch("/api/arena/sessions/current");
  return res.json();
}

export async function startSession(scenarioId: string, airGapped: boolean, replace = true) {
  const res = await fetch("/api/arena/sessions", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ scenario_id: scenarioId, air_gapped: airGapped, replace }),
  });
  return res.json();
}

export async function stopSession() {
  await fetch("/api/arena/sessions/current", { method: "DELETE" });
}

export async function runCheck(): Promise<{ results: CheckResult[]; all_passed: boolean }> {
  const res = await fetch("/api/arena/sessions/current/check", { method: "POST" });
  return res.json();
}

export async function fetchHint(index: number): Promise<{ hint: string; total: number }> {
  const res = await fetch(`/api/arena/sessions/current/hints/${index}`);
  return res.json();
}
