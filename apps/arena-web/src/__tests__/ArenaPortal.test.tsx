import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import App from "../App";

describe("ArenaPortal", () => {
  it("lists scenarios, launches a session, reveals hints, and renders Check verdicts", async () => {
    const fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
      if (url === "/api/arena/scenarios") {
        return {
          ok: true,
          json: async () => ({
            scenarios: [
              { id: "m1-broken-nacl-sg-web", title: "Broken Public Web Server", domain: "Networking", difficulty: "easy", summary: "Fix NACL and SG", hints: ["Check ephemeral ports 1024-65535"] },
              { id: "m1-private-s3-vpce", title: "Isolated Private Subnet S3", domain: "Networking", difficulty: "medium", summary: "Add S3 VPCE", hints: [] },
              { id: "m1-iam-explicit-deny", title: "IAM Explicit Deny", domain: "Security", difficulty: "medium", summary: "Fix deny", hints: [] },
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
    vi.stubGlobal("EventSource", class {
      addEventListener() {}
      close() {}
    });

    render(<App />);
    await waitFor(() => {
      expect(screen.getByText(/Broken Public Web Server/i)).toBeInTheDocument();
    });
    expect(screen.getByText(/Isolated Private Subnet S3/i)).toBeInTheDocument();
    expect(screen.getByText(/IAM Explicit Deny/i)).toBeInTheDocument();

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
});
