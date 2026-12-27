import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import App from "../App";

function stubEventSource() {
  vi.stubGlobal("EventSource", class {
    addEventListener() {}
    close() {}
  });
}

describe("ArenaPortal", () => {
  it("lists scenarios, filters by cert track and search, launches a session, reveals hints, and renders Check verdicts", async () => {
    const fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
      if (url === "/api/arena/scenarios") {
        return {
          ok: true,
          json: async () => ({
            solved_ids: ["m1-iam-explicit-deny"],
            scenarios: [
              { id: "m1-broken-nacl-sg-web", title: "Broken Public Web Server", domain: "Networking", difficulty: "easy", cert_tracks: ["SAA-C03", "ANS-C01"], estimated_minutes: 15, summary: "Fix NACL and SG", hints: ["Check ephemeral ports 1024-65535"] },
              { id: "m1-private-s3-vpce", title: "Isolated Private Subnet S3", domain: "Networking", difficulty: "medium", cert_tracks: ["SAA-C03"], estimated_minutes: 15, summary: "Add S3 VPCE", hints: [] },
              { id: "m1-iam-explicit-deny", title: "IAM Explicit Deny", domain: "Security", difficulty: "medium", cert_tracks: ["SCS-C03"], estimated_minutes: 10, summary: "Fix deny", hints: [] },
            ],
          }),
        };
      }
      if (url === "/api/arena/sessions/current") {
        return { ok: true, json: async () => ({ session: null }) };
      }
      if (url === "/api/arena/sessions" && init?.method === "POST") {
        return {
          ok: true,
          json: async () => ({
            session: {
              id: "s-abc123",
              scenario_id: "m1-broken-nacl-sg-web",
              status: "ready",
              console_url: "http://s-abc123.console.localhost:8080",
              gateway_url: "http://127.0.0.1:4566",
              regions: ["us-east-1"],
            },
            cli_env: "export AWS_ENDPOINT_URL=http://127.0.0.1:4566 AWS_DEFAULT_REGION=us-east-1",
          }),
        };
      }
      if (url === "/api/arena/sessions/current/hints/0") {
        return { ok: true, json: async () => ({ index: 0, hint: "Check ephemeral ports 1024-65535", total: 1 }) };
      }
      if (url === "/api/arena/sessions/current/check") {
        return {
          ok: true,
          json: async () => ({
            all_passed: false,
            results: [{ id: "sg_port_80", label: "SG allows TCP/80", status: "FAIL", evidence: "no SG allows inbound TCP/80" }],
          }),
        };
      }
      return { ok: true, json: async () => ({}) };
    });
    vi.stubGlobal("fetch", fetchMock);
    stubEventSource();

    render(<App />);
    // Certification-first landing: picker is shown, scenarios are NOT dumped until user picks a track.
    await waitFor(() => {
      expect(screen.getByText(/Select a Certification Track/i)).toBeInTheDocument();
    });
    expect(screen.queryByText(/Broken Public Web Server/i)).not.toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: /ai scenario studio/i })).not.toBeInTheDocument();

    // Select ANS-C01 cert track -> only Broken Public Web Server appears.
    fireEvent.click(screen.getByRole("button", { name: "Select ANS-C01" }));
    await waitFor(() => {
      expect(screen.getByText(/Broken Public Web Server/i)).toBeInTheDocument();
    });
    expect(screen.queryByText(/IAM Explicit Deny/i)).not.toBeInTheDocument();
    expect(screen.getByText(/Progress: 1 solved/i)).toBeInTheDocument();

    // Return to cert picker, then Browse All Labs.
    fireEvent.click(screen.getByRole("button", { name: /all certifications/i }));
    await waitFor(() => {
      expect(screen.getByText(/Select a Certification Track/i)).toBeInTheDocument();
    });
    fireEvent.click(screen.getByRole("button", { name: /browse all labs/i }));
    await waitFor(() => {
      expect(screen.getByText(/Isolated Private Subnet S3/i)).toBeInTheDocument();
      expect(screen.getByText(/IAM Explicit Deny/i)).toBeInTheDocument();
    });

    // Launch -> hint -> check flow.
    fireEvent.click(screen.getAllByRole("button", { name: /start scenario/i })[0]);
    await waitFor(() => {
      expect(screen.getByRole("link", { name: /open cloud console/i })).toHaveAttribute(
        "href",
        "http://s-abc123.console.localhost:8080",
      );
    });
    expect(screen.getByText(/AWS_ENDPOINT_URL=http:\/\/127\.0\.0\.1:4566/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /reveal hint/i }));
    await waitFor(() => {
      expect(screen.getByText(/Check ephemeral ports 1024-65535/i)).toBeInTheDocument();
    });

    fireEvent.click(screen.getByRole("button", { name: /^check$/i }));
    await waitFor(() => {
      expect(screen.getByText(/no SG allows inbound TCP\/80/i)).toBeInTheDocument();
    });
  });

  it("hides the AI Scenario Studio tab from the portal navigation", async () => {
    vi.stubGlobal("fetch", vi.fn(async (url: string) => {
      if (url === "/api/arena/scenarios") {
        return { ok: true, json: async () => ({ scenarios: [], solved_ids: [] }) };
      }
      if (url === "/api/arena/sessions/current") {
        return { ok: true, json: async () => ({ session: null }) };
      }
      return { ok: true, json: async () => ({}) };
    }));
    stubEventSource();

    render(<App />);
    await waitFor(() => {
      expect(screen.getByRole("tab", { name: /scenario bank/i })).toBeInTheDocument();
    });
    expect(screen.queryByRole("tab", { name: /ai scenario studio/i })).not.toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /exam simulator/i })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /study guides & fsrs/i })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /import \/ export packs/i })).toBeInTheDocument();
  });
});
