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
  name?: string;
  scenario_id: string;
  account_id?: string;
  status: string;
  console_url: string;
  gateway_url: string;
  regions: string[];
  air_gapped?: boolean;
  persistent?: boolean;
  bootstrap_org?: boolean;
  paused_at?: string;
  started_at?: string;
}

export interface PersistentSessionSummary extends Session {
  snapshot_count: number;
}

export interface ResumeSessionResponse {
  session: Session;
  cli_env: string;
  warnings?: string[];
}

export interface SnapshotMeta {
  id: string;
  session_id: string;
  name: string;
  description?: string;
  created_at: string;
  schema_version: number;
  scope: string;
  excluded: string[];
  resource_counts: Record<string, number>;
  size_bytes: number;
}

export interface RestoreResult {
  snapshot: SnapshotMeta;
  session_id: string;
  restored_tables: number;
  restored_rows: number;
  warnings?: string[];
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

export async function startSession(
  scenarioId: string,
  airGapped: boolean,
  replace = true,
  options?: { persistent?: boolean; name?: string; bootstrap_org?: boolean },
) {
  const body: Record<string, unknown> = {
    scenario_id: scenarioId,
    air_gapped: airGapped,
    replace,
  };
  if (options?.persistent) {
    body.persistent = true;
    const trimmedName = options.name?.trim();
    if (trimmedName) {
      body.name = trimmedName;
    }
  }
  if (options?.bootstrap_org !== undefined) {
    body.bootstrap_org = options.bootstrap_org;
  }
  const res = await checkOK(await fetch("/api/arena/sessions", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  }));
  return res.json();
}

export async function stopSession() {
  await checkOK(await fetch("/api/arena/sessions/current", { method: "DELETE" }));
}

export async function listPersistentSessions(): Promise<PersistentSessionSummary[]> {
  const res = await checkOK(await fetch("/api/arena/sessions/persistent"));
  const data = await res.json();
  return data.sessions ?? [];
}

export async function pauseCurrentSession(): Promise<{ session: Session }> {
  const res = await checkOK(await fetch("/api/arena/sessions/current/pause", { method: "POST" }));
  return res.json();
}

export async function resumeSession(id: string, replace = true): Promise<ResumeSessionResponse> {
  const res = await checkOK(await fetch(`/api/arena/sessions/${encodeURIComponent(id)}/resume`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ replace }),
  }));
  return res.json();
}

export async function destroySession(id: string): Promise<{ status: string }> {
  const res = await checkOK(await fetch(`/api/arena/sessions/${encodeURIComponent(id)}`, { method: "DELETE" }));
  return res.json();
}

export async function listSnapshots(sessionId: string): Promise<SnapshotMeta[]> {
  const res = await checkOK(await fetch(`/api/arena/sessions/${encodeURIComponent(sessionId)}/snapshots`));
  const data = await res.json();
  return data.snapshots ?? [];
}

export async function createSnapshot(sessionId: string, name: string, description?: string): Promise<SnapshotMeta> {
  const trimmedDesc = description?.trim();
  const payload: Record<string, string> = { name: name.trim() };
  if (trimmedDesc) {
    payload.description = trimmedDesc;
  }
  const res = await checkOK(await fetch(`/api/arena/sessions/${encodeURIComponent(sessionId)}/snapshots`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  }));
  const data = await res.json();
  return data.snapshot as SnapshotMeta;
}

export async function restoreSnapshot(sessionId: string, snapId: string): Promise<RestoreResult> {
  const res = await checkOK(await fetch(
    `/api/arena/sessions/${encodeURIComponent(sessionId)}/snapshots/${encodeURIComponent(snapId)}/restore`,
    { method: "POST" },
  ));
  return res.json();
}

export async function deleteSnapshot(sessionId: string, snapId: string): Promise<void> {
  await checkOK(await fetch(
    `/api/arena/sessions/${encodeURIComponent(sessionId)}/snapshots/${encodeURIComponent(snapId)}`,
    { method: "DELETE" },
  ));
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

// --- M15: Study Guides & FSRS Spaced Repetition ---

export interface DecisionRow {
  scenario: string;
  choice: string;
  why: string;
}

export interface GuideChapter {
  id: string;
  title: string;
  weight_percent: number;
  summary: string;
  key_concepts: string[];
  decision_table: DecisionRow[];
  cli_cheatsheet: string[];
  related_scenario_ids: string[];
}

export interface TrackGuide {
  code: string;
  title: string;
  level: string;
  passing_score: number;
  passing_percent: number;
  exam_minutes: number;
  overview: string;
  chapters: GuideChapter[];
}

export interface Flashcard {
  id: string;
  track: string;
  domain: string;
  chapter_id: string;
  front: string;
  back: string;
  tags?: string[];
  related_scenario_id?: string;
}

export interface CardState {
  card_id: string;
  stability: number;
  difficulty: number;
  elapsed_days: number;
  scheduled_days: number;
  reps: number;
  lapses: number;
  state: string;
  due_at: string;
  last_review_at?: string;
}

export interface QueueItem {
  card: Flashcard;
  state: CardState;
  interval_previews: Record<string, string>;
}

export interface TrackStudyStats {
  track: string;
  total: number;
  due: number;
  mastered: number;
  mastery_percent: number;
}

export interface StudyStats {
  total_cards: number;
  due_count: number;
  new_count: number;
  learning_count: number;
  review_count: number;
  relearning_count: number;
  reviewed_today: number;
  mastery_percent: number;
  by_track: TrackStudyStats[];
}

export interface QueueResponse {
  items: QueueItem[];
  stats: StudyStats;
}

export interface ReviewResponse {
  card: CardState;
  interval_label: string;
  interval_previews: Record<string, string>;
  stats: StudyStats;
}

export async function fetchStudyGuides(track = ""): Promise<TrackGuide[]> {
  const qs = track && track !== "All" ? `?track=${encodeURIComponent(track)}` : "";
  const res = await checkOK(await fetch(`/api/arena/study/guides${qs}`));
  const data = await res.json();
  return data.guides ?? [];
}

export async function fetchStudyQueue(track = "All", limit = 50): Promise<QueueResponse> {
  const qs = new URLSearchParams({ track, limit: String(limit) }).toString();
  const res = await checkOK(await fetch(`/api/arena/study/queue?${qs}`));
  return res.json();
}

export async function submitFSRSReview(cardId: string, rating: 1 | 2 | 3 | 4): Promise<ReviewResponse> {
  const res = await checkOK(await fetch("/api/arena/study/review", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ card_id: cardId, rating }),
  }));
  return res.json();
}

export async function resetStudyProgress(track?: string, cardId?: string): Promise<void> {
  await checkOK(await fetch("/api/arena/study/reset", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ track: track && track !== "All" ? track : undefined, card_id: cardId }),
  }));
}

// --- M15: Timed Exam Simulator ---

export interface ExamVariantInfo {
  variant: number;
  name: string;
  question_count: number;
}

export interface TrackExamInfo {
  code: string;
  title: string;
  level: string;
  passing_score: number;
  passing_percent: number;
  exam_minutes: number;
  question_count: number;
  card_count: number;
  variants?: ExamVariantInfo[];
}

export interface PublicQuestion {
  id: string;
  track: string;
  domain: string;
  stem: string;
  options: string[];
  related_scenario_id?: string;
}

export interface GradedQuestion extends PublicQuestion {
  user_answer: number | null;
  correct_index: number;
  is_correct: boolean;
  explanation: string;
}

export interface DomainScore {
  domain: string;
  correct: number;
  total: number;
  percent: number;
}

export interface ExamAttemptSummary {
  id: string;
  track: string;
  variant?: number;
  mode: "timed" | "practice";
  time_limit_minutes: number;
  status: "in_progress" | "submitted";
  score_percent: number;
  correct_count: number;
  total_count: number;
  passed: boolean;
  passing_percent: number;
  started_at: string;
  submitted_at?: string;
}

export interface ExamDetailResponse {
  attempt: ExamAttemptSummary;
  questions?: PublicQuestion[];
  graded_questions?: GradedQuestion[];
  domain_scores?: Record<string, DomainScore>;
}

export async function fetchExamTracks(): Promise<{ tracks: TrackExamInfo[]; attempts: ExamAttemptSummary[] }> {
  const res = await checkOK(await fetch("/api/arena/exams/tracks"));
  const data = await res.json();
  return { tracks: data.tracks ?? [], attempts: data.attempts ?? [] };
}

export async function startExam(req: {
  track: string;
  variant?: number;
  mode: "timed" | "practice";
  question_count: number;
  time_limit_minutes: number;
}): Promise<ExamDetailResponse> {
  const res = await checkOK(await fetch("/api/arena/exams/start", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(req),
  }));
  return res.json();
}

export async function getExam(id: string): Promise<ExamDetailResponse> {
  const res = await checkOK(await fetch(`/api/arena/exams/${encodeURIComponent(id)}`));
  return res.json();
}

export async function submitExam(id: string, answers: Record<string, number>): Promise<ExamDetailResponse> {
  const res = await checkOK(await fetch(`/api/arena/exams/${encodeURIComponent(id)}/submit`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ answers }),
  }));
  return res.json();
}

// --- M15: Scenario Pack Import / Export ---

export interface PackItemIssue {
  id: string;
  reason: string;
}

export interface PackImportResult {
  dry_run: boolean;
  total: number;
  imported: string[];
  skipped?: PackItemIssue[];
  errors?: PackItemIssue[];
}

export async function exportScenarioPack(params: {
  scope: "custom" | "curated" | "all";
  format: "json" | "yaml";
  track?: string;
}): Promise<{ text: string; filename: string; contentType: string }> {
  const qs = new URLSearchParams({ scope: params.scope, format: params.format });
  if (params.track && params.track !== "All") qs.set("track", params.track);
  const res = await checkOK(await fetch(`/api/arena/packs/export?${qs.toString()}`));
  const text = await res.text();
  const ext = params.format === "yaml" ? "yaml" : "json";
  return {
    text,
    filename: `aws-arena-${params.scope}${params.track && params.track !== "All" ? "-" + params.track.toLowerCase() : ""}.${ext}`,
    contentType: res.headers.get("Content-Type") ?? "text/plain",
  };
}

export async function importScenarioPack(req: {
  format: "json" | "yaml" | "";
  content: string;
  overwrite: boolean;
  dry_run: boolean;
}): Promise<PackImportResult> {
  const res = await fetch("/api/arena/packs/import", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(req),
  });
  let data: unknown = null;
  try {
    data = await res.json();
  } catch {
    throw new Error(`HTTP ${res.status}`);
  }
  if (!data || typeof data !== "object") {
    throw new Error(`HTTP ${res.status}`);
  }
  const obj = data as Record<string, unknown>;
  if (!res.ok && !("total" in obj)) {
    throw new Error(typeof obj.error === "string" ? obj.error : `HTTP ${res.status}`);
  }
  return obj as unknown as PackImportResult;
}
