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
              { id: "m1-iam-explicit-deny", title: "IAM Explicit Deny", domain: "Security", difficulty: "medium", cert_tracks: ["SCS-C02"], estimated_minutes: 10, summary: "Fix deny", hints: [] },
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
    await waitFor(() => {
      expect(screen.getByText(/Broken Public Web Server/i)).toBeInTheDocument();
    });
    expect(screen.getByText(/Isolated Private Subnet S3/i)).toBeInTheDocument();
    expect(screen.getByText(/IAM Explicit Deny/i)).toBeInTheDocument();
    expect(screen.getByText(/Progress: 1 solved/i)).toBeInTheDocument();

    // Filter by ANS-C01 cert track -> only Broken Public Web Server remains.
    fireEvent.click(screen.getByRole("button", { name: "ANS-C01" }));
    expect(screen.getByText(/Broken Public Web Server/i)).toBeInTheDocument();
    expect(screen.queryByText(/IAM Explicit Deny/i)).not.toBeInTheDocument();

    // Reset filter and test launch -> hint -> check flow.
    fireEvent.click(screen.getByRole("button", { name: "All" }));
    fireEvent.click(screen.getAllByRole("button", { name: /start scenario/i })[0]);
    await waitFor(() => {
      expect(screen.getByRole("link", { name: /open cloud console/i })).toHaveAttribute(
        "href",
        "http://s-abc123.console.localhost:8080",
      );
    });
    expect(screen.getAllByText(/AWS_ENDPOINT_URL=http:\/\/127\.0\.0\.1:4566/).length).toBeGreaterThanOrEqual(1);

    fireEvent.click(screen.getByRole("button", { name: /reveal hint/i }));
    await waitFor(() => {
      expect(screen.getByText(/Check ephemeral ports 1024-65535/i)).toBeInTheDocument();
    });

    fireEvent.click(screen.getByRole("button", { name: /^check$/i }));
    await waitFor(() => {
      expect(screen.getByText(/no SG allows inbound TCP\/80/i)).toBeInTheDocument();
    });
  });

  it("supports AI Scenario Studio generate, Live Prove-Out, and Save to Bank", async () => {
    const fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
      if (url === "/api/arena/scenarios") {
        return { ok: true, json: async () => ({ scenarios: [], solved_ids: [] }) };
      }
      if (url === "/api/arena/sessions/current") {
        return { ok: true, json: async () => ({ session: null }) };
      }
      if (url === "/api/arena/studio/generate" && init?.method === "POST") {
        return {
          ok: true,
          json: async () => ({
            attempts: 1,
            yaml_text: "id: ai-vpc-demo\ntitle: AI VPC Lab\n",
            envelope: { id: "ai-vpc-demo", title: "AI VPC Lab", domain: "Networking", difficulty: "medium", summary: "s", hints: [] },
          }),
        };
      }
      if (url === "/api/arena/studio/proveout" && init?.method === "POST") {
        return {
          ok: true,
          json: async () => ({
            scenario_id: "ai-vpc-demo",
            valid_static: true,
            setup_ok: true,
            broken_verified: true,
            solution_ok: true,
            fixed_verified: true,
            passed: true,
            duration_ms: 412,
          }),
        };
      }
      if (url === "/api/arena/studio/scenarios" && init?.method === "POST") {
        return {
          ok: true,
          json: async () => ({
            scenario: { id: "ai-vpc-demo", title: "AI VPC Lab", domain: "Networking", difficulty: "medium", summary: "s", hints: [] },
          }),
        };
      }
      return { ok: true, json: async () => ({}) };
    });
    vi.stubGlobal("fetch", fetchMock);
    stubEventSource();

    render(<App />);
    fireEvent.click(screen.getByRole("tab", { name: /ai scenario studio/i }));
    await waitFor(() => {
      expect(screen.getByRole("button", { name: /generate scenario/i })).toBeInTheDocument();
    });

    fireEvent.click(screen.getByRole("button", { name: /generate scenario/i }));
    await waitFor(() => {
      expect(screen.getByText(/Generated ai-vpc-demo in 1 attempt/i)).toBeInTheDocument();
    });

    fireEvent.click(screen.getByRole("button", { name: /run live prove-out/i }));
    await waitFor(() => {
      expect(screen.getByText(/Live Prove-Out PASSED in 412 ms/i)).toBeInTheDocument();
    });

    fireEvent.click(screen.getByRole("button", { name: /save to bank/i }));
    await waitFor(() => {
      expect(screen.getByText(/Saved scenario "ai-vpc-demo" to the Scenario Bank/i)).toBeInTheDocument();
    });
  });
});
