import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import App from "../App";
import { ActiveSessionView } from "../components/ActiveSessionView";

function stubEventSource() {
  vi.stubGlobal("EventSource", class {
    addEventListener() {}
    close() {}
  });
}

describe("M20 Auto-Bootstrap AWS Organization & Access Portal", () => {
  it("defaults Initialize AWS Organization & Access Portal checkbox to checked and sends bootstrap_org", async () => {
    let startBody: Record<string, unknown> | null = null;
    vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
      if (url === "/api/arena/scenarios") return { ok: true, json: async () => ({ scenarios: [], solved_ids: [] }) };
      if (url === "/api/arena/sessions/current") return { ok: true, json: async () => ({ session: null }) };
      if (url === "/api/arena/sessions/persistent") return { ok: true, json: async () => ({ sessions: [] }) };
      if (url === "/api/arena/sessions" && init?.method === "POST") {
        startBody = JSON.parse(String(init.body));
        return {
          ok: true,
          json: async () => ({
            session: {
              id: "s-org-1",
              scenario_id: "",
              status: "ready",
              bootstrap_org: Boolean(startBody?.bootstrap_org),
              console_url: "http://s-org-1.console.localhost:8080",
              gateway_url: "http://127.0.0.1:4566",
              regions: ["us-east-1"],
            },
            cli_env: "export AWS_ENDPOINT_URL=http://127.0.0.1:4566",
          }),
        };
      }
      return { ok: true, json: async () => ({}) };
    }));
    stubEventSource();

    render(<App />);
    const checkbox = await screen.findByLabelText(/initialize aws organization & access portal/i);
    expect(checkbox).toBeChecked();

    fireEvent.click(screen.getByRole("button", { name: /launch free sandbox/i }));
    await waitFor(() => expect(startBody?.bootstrap_org).toBe(true));
    expect(await screen.findByText("AWS Access Portal")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /open aws access portal/i })).toBeInTheDocument();
  });

  it("allows disabling bootstrap_org before launching Free Sandbox", async () => {
    let startBody: Record<string, unknown> | null = null;
    vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
      if (url === "/api/arena/scenarios") return { ok: true, json: async () => ({ scenarios: [], solved_ids: [] }) };
      if (url === "/api/arena/sessions/current") return { ok: true, json: async () => ({ session: null }) };
      if (url === "/api/arena/sessions/persistent") return { ok: true, json: async () => ({ sessions: [] }) };
      if (url === "/api/arena/sessions" && init?.method === "POST") {
        startBody = JSON.parse(String(init.body));
        return {
          ok: true,
          json: async () => ({
            session: {
              id: "s-no-org",
              scenario_id: "",
              status: "ready",
              bootstrap_org: false,
              console_url: "http://s-no-org.console.localhost:8080",
              gateway_url: "http://127.0.0.1:4566",
              regions: ["us-east-1"],
            },
            cli_env: "export AWS_ENDPOINT_URL=http://127.0.0.1:4566",
          }),
        };
      }
      return { ok: true, json: async () => ({}) };
    }));
    stubEventSource();

    render(<App />);
    const checkbox = await screen.findByLabelText(/initialize aws organization & access portal/i);
    fireEvent.click(checkbox);
    expect(checkbox).not.toBeChecked();

    fireEvent.click(screen.getByRole("button", { name: /launch free sandbox/i }));
    await waitFor(() => expect(startBody?.bootstrap_org).toBe(false));
    expect(await screen.findByRole("link", { name: /open cloud console/i })).toBeInTheDocument();
  });

  it("does not show AWS Access Portal badge when bootstrap_org is false", () => {
    render(
      <ActiveSessionView
        session={{
          id: "s-plain",
          scenario_id: "lab-1",
          status: "ready",
          bootstrap_org: false,
          console_url: "http://s-plain.console.localhost:8080",
          gateway_url: "http://127.0.0.1:4566",
          regions: ["us-east-1"],
        }}
        cliEnv="export AWS_ENDPOINT_URL=http://127.0.0.1:4566"
        results={[]}
        allPassed={null}
        onCheck={() => {}}
        onStop={() => {}}
        onRevealHint={async () => ""}
      />,
    );
    expect(screen.queryByText("AWS Access Portal")).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: /open cloud console/i })).toBeInTheDocument();
  });
});
