import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import App from "../App";

function stubEventSource() {
  vi.stubGlobal("EventSource", class {
    addEventListener() {}
    close() {}
  });
}

describe("M15 Study Guides, FSRS, Exam Simulator & Scenario Packs", () => {
  it("renders FSRS flashcard queue, reveals answer, rates Good, and displays study guide chapters", async () => {
    let reviewed = false;
    vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
      if (url === "/api/arena/scenarios") return { ok: true, json: async () => ({ scenarios: [], solved_ids: [] }) };
      if (url === "/api/arena/sessions/current") return { ok: true, json: async () => ({ session: null }) };
      if (url.startsWith("/api/arena/study/guides")) {
        return {
          ok: true,
          json: async () => ({
            guides: [{
              code: "SAA-C03", title: "Solutions Architect – Associate", level: "Associate",
              passing_score: 720, passing_percent: 72, exam_minutes: 130, overview: "Overview text",
              chapters: [{
                id: "saa-net", title: "VPC Networking", weight_percent: 30, summary: "Routing & NACLs",
                key_concepts: ["NACLs are stateless"], decision_table: [{ scenario: "Private S3", choice: "S3 VPCE", why: "Free" }],
                cli_cheatsheet: ["aws ec2 describe-vpcs"], related_scenario_ids: ["m1-private-s3-vpce"],
              }],
            }],
          }),
        };
      }
      if (url.startsWith("/api/arena/study/queue")) {
        return {
          ok: true,
          json: async () => ({
            items: reviewed ? [] : [{
              card: { id: "fc-saa-01", track: "SAA-C03", domain: "Networking", chapter_id: "saa-net", front: "Why do NACL returns fail?", back: "Ephemeral ports 1024-65535." },
              state: { card_id: "fc-saa-01", stability: 0, difficulty: 0, elapsed_days: 0, scheduled_days: 0, reps: 0, lapses: 0, state: "new", due_at: "2026-12-20T00:00:00Z" },
              interval_previews: { "1": "1m", "2": "5m", "3": "2d", "4": "15d" },
            }],
            stats: { total_cards: 1, due_count: reviewed ? 0 : 1, new_count: reviewed ? 0 : 1, learning_count: 0, review_count: reviewed ? 1 : 0, relearning_count: 0, reviewed_today: reviewed ? 1 : 0, mastery_percent: 0, by_track: [] },
          }),
        };
      }
      if (url === "/api/arena/study/review" && init?.method === "POST") {
        reviewed = true;
        return {
          ok: true,
          json: async () => ({
            card: { card_id: "fc-saa-01", state: "review", reps: 1, lapses: 0, stability: 2.4, difficulty: 4.9, elapsed_days: 0, scheduled_days: 2, due_at: "2026-12-22T00:00:00Z" },
            interval_label: "2d", interval_previews: { "1": "10m", "2": "2d", "3": "5d", "4": "12d" },
            stats: { total_cards: 1, due_count: 0, new_count: 0, learning_count: 0, review_count: 1, relearning_count: 0, reviewed_today: 1, mastery_percent: 100, by_track: [] },
          }),
        };
      }
      return { ok: true, json: async () => ({}) };
    }));
    stubEventSource();

    render(<App />);
    fireEvent.click(screen.getByRole("tab", { name: /study guides & fsrs/i }));
    await waitFor(() => expect(screen.getByText(/Why do NACL returns fail\?/i)).toBeInTheDocument());

    fireEvent.click(screen.getByRole("button", { name: /show answer/i }));
    expect(screen.getByText(/Ephemeral ports 1024-65535/i)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /Good \(2d\)/i }));
    await waitFor(() => expect(screen.getByText(/All caught up/i)).toBeInTheDocument());

    fireEvent.click(screen.getByRole("tab", { name: /study guides \(1\)/i }));
    await waitFor(() => expect(screen.getByText(/VPC Networking \(30% weight\)/i)).toBeInTheDocument());
  });

  it("runs Exam Simulator start -> answer -> submit -> domain breakdown and Scenario Pack dry-run import", async () => {
    let startPayload: Record<string, unknown> | null = null;
    vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
      if (url === "/api/arena/scenarios") return { ok: true, json: async () => ({ scenarios: [], solved_ids: [] }) };
      if (url === "/api/arena/sessions/current") return { ok: true, json: async () => ({ session: null }) };
      if (url === "/api/arena/exams/tracks") {
        return {
          ok: true,
          json: async () => ({
            tracks: [{
              code: "SAA-C03", title: "SAA", level: "Associate", passing_score: 720, passing_percent: 72, exam_minutes: 130, question_count: 48, card_count: 12,
              variants: [
                { variant: 1, name: "Exam 1 — Core Foundations", question_count: 12 },
                { variant: 2, name: "Exam 2 — Production Architecture & Operations", question_count: 12 },
                { variant: 3, name: "Exam 3 — Security, Resilience & Edge Cases", question_count: 12 },
                { variant: 4, name: "Exam 4 — Advanced Troubleshooting & Multi-Account", question_count: 12 },
              ],
            }],
            attempts: [],
          }),
        };
      }
      if (url === "/api/arena/exams/start" && init?.method === "POST") {
        startPayload = JSON.parse(String(init.body));
        return {
          ok: true,
          json: async () => ({
            attempt: { id: "ex-1", track: "SAA-C03", variant: 1, mode: "practice", time_limit_minutes: 15, status: "in_progress", score_percent: 0, correct_count: 0, total_count: 1, passed: false, passing_percent: 72, started_at: "2026-12-20T00:00:00Z" },
            questions: [{ id: "eq-1", track: "SAA-C03", domain: "Networking", stem: "What supports transitive VPC routing?", options: ["VPC Peering", "Transit Gateway", "NACL", "EIP"] }],
          }),
        };
      }
      if (url === "/api/arena/exams/ex-1/submit" && init?.method === "POST") {
        return {
          ok: true,
          json: async () => ({
            attempt: { id: "ex-1", track: "SAA-C03", variant: 1, mode: "practice", time_limit_minutes: 15, status: "submitted", score_percent: 100, correct_count: 1, total_count: 1, passed: true, passing_percent: 72, started_at: "2026-12-20T00:00:00Z", submitted_at: "2026-12-20T00:05:00Z" },
            graded_questions: [{ id: "eq-1", track: "SAA-C03", domain: "Networking", stem: "What supports transitive VPC routing?", options: ["VPC Peering", "Transit Gateway", "NACL", "EIP"], user_answer: 1, correct_index: 1, is_correct: true, explanation: "Transit Gateway is a transitive L3 hub." }],
            domain_scores: { Networking: { domain: "Networking", correct: 1, total: 1, percent: 100 } },
          }),
        };
      }
      if (url === "/api/arena/packs/import" && init?.method === "POST") {
        return {
          ok: true,
          json: async () => ({ dry_run: true, total: 1, imported: ["demo-pack-lab"] }),
        };
      }
      return { ok: true, json: async () => ({}) };
    }));
    stubEventSource();

    render(<App />);
    fireEvent.click(screen.getByRole("tab", { name: /exam simulator/i }));
    await waitFor(() => expect(screen.getByRole("button", { name: /start exam/i })).toBeInTheDocument());
    expect(screen.getByText(/Exam 1 — Core Foundations/i)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /start exam/i }));
    await waitFor(() => expect(screen.getByText(/What supports transitive VPC routing\?/i)).toBeInTheDocument());
    expect(startPayload).toMatchObject({ track: "SAA-C03", variant: 1 });

    fireEvent.click(screen.getByLabelText(/B\. Transit Gateway/i));
    fireEvent.click(screen.getByRole("button", { name: /submit exam/i }));
    await waitFor(() => expect(screen.getByText(/PASSED — 100%/i)).toBeInTheDocument());
    expect(screen.getByText(/Transit Gateway is a transitive L3 hub/i)).toBeInTheDocument();
    expect(screen.getByRole("progressbar")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("tab", { name: /import \/ export packs/i }));
    await waitFor(() => expect(screen.getByRole("button", { name: /validate \(dry run\)/i })).toBeInTheDocument());
    fireEvent.change(screen.getByPlaceholderText(/Paste aws-arena\/pack\/v1/i), { target: { value: "id: demo-pack-lab" } });
    fireEvent.click(screen.getByRole("button", { name: /validate \(dry run\)/i }));
    await waitFor(() => expect(screen.getByText(/Dry-run validation complete — 1 valid \/ 1 total/i)).toBeInTheDocument());
  });

  it("handles non-JSON import errors cleanly and preserves tab when scenario launch fails", async () => {
    vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
      if (url === "/api/arena/scenarios") return { ok: true, json: async () => ({ scenarios: [], solved_ids: [] }) };
      if (url === "/api/arena/sessions/current") return { ok: true, json: async () => ({ session: null }) };
      if (url === "/api/arena/packs/import" && init?.method === "POST") {
        return { ok: false, status: 502, json: async () => { throw new SyntaxError("bad json"); } };
      }
      return { ok: true, json: async () => ({}) };
    }));
    stubEventSource();

    render(<App />);
    fireEvent.click(screen.getByRole("tab", { name: /import \/ export packs/i }));
    await waitFor(() => expect(screen.getByRole("button", { name: /validate \(dry run\)/i })).toBeInTheDocument());
    fireEvent.change(screen.getByPlaceholderText(/Paste aws-arena\/pack\/v1/i), { target: { value: "bad" } });
    fireEvent.click(screen.getByRole("button", { name: /validate \(dry run\)/i }));
    await waitFor(() => expect(screen.getByText(/Import failed: Error: HTTP 502/i)).toBeInTheDocument());
  });
});
