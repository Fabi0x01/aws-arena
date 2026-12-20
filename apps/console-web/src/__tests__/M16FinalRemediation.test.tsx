import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { formatAuditAction, type ConsolePreferences, type SessionInfo } from "../api";
import type { CapabilityManifest } from "../capabilities";
import { AwsTopHeader } from "../components/AwsTopHeader";
import { CloudWatchDashboardCanvas } from "../components/CloudWatchDashboardCanvas";
import { CodeEditorPanel } from "../components/CodeEditorPanel";
import { SwitchRoleModal } from "../components/SwitchRoleModal";
import { ConsoleProvider, useConsole } from "../context/ConsoleContext";
import { getHelpContent } from "../helpContent";
import { formatDashboardTimestamp } from "../pages/CloudWatchPage";

const TEST_SESSION: SessionInfo = {
  session_id: "sess-1",
  account_id: "111111111111",
  management_account_id: "111111111111",
  principal_arn: "arn:aws:iam::111111111111:role/ArenaAdmin",
  regions: ["us-east-1", "us-west-2"],
  air_gapped: false,
  expires_at: "2027-01-01T00:00:00Z",
  cli_env: "export AWS_ENDPOINT_URL=http://localhost:8080",
};

const TEST_MANIFEST: CapabilityManifest = {
  version: 1,
  services: [
    { id: "ec2", display_name: "EC2", tier: "A", operations: [{ name: "DescribeInstances", tier: "A", verified: true, check_types: [] }] },
    { id: "s3", display_name: "S3", tier: "A", operations: [{ name: "ListBuckets", tier: "A", verified: true, check_types: [] }] },
    { id: "lambda", display_name: "Lambda", tier: "A", operations: [{ name: "ListFunctions", tier: "A", verified: true, check_types: [] }] },
    { id: "cloudwatch", display_name: "CloudWatch", tier: "A", operations: [{ name: "DescribeAlarms", tier: "A", verified: true, check_types: [] }] },
  ],
};

function RoleHistoryInspector() {
  const { preferences, toggleThemeMode } = useConsole();
  return (
    <div>
      <span data-testid="role-history-count">{preferences.role_history.length}</span>
      <span data-testid="role-history-arns">
        {preferences.role_history.map((r) => r.role_arn).join(",")}
      </span>
      <button type="button" onClick={() => toggleThemeMode("dark")}>
        Set dark
      </button>
    </div>
  );
}

describe("M16 Final Remediation Wave", () => {
  beforeEach(() => {
    window.localStorage.clear();
    window.location.hash = "#home";
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it("formatAuditAction avoids double service prefix", () => {
    expect(formatAuditAction({ service: "lambda", action: "lambda:GetFunctionUrlConfig" })).toBe(
      "lambda:GetFunctionUrlConfig",
    );
    expect(formatAuditAction({ service: "s3", action: "DeleteBucket" })).toBe("s3:DeleteBucket");
    expect(formatAuditAction({ action: "ListBuckets" })).toBe("ListBuckets");
    expect(formatAuditAction({ service: "ec2", action: "" })).toBe("ec2:");
  });

  it("formatDashboardTimestamp formats epoch seconds, ms, ISO strings, and handles empty/invalid", () => {
    const secTs = 1766221200.5;
    expect(formatDashboardTimestamp(secTs)).toBe(new Date(secTs * 1000).toLocaleString());
    const msTs = 1766221200000;
    expect(formatDashboardTimestamp(msTs)).toBe(new Date(msTs).toLocaleString());
    const iso = "2026-12-20T09:00:00Z";
    expect(formatDashboardTimestamp(iso)).toBe(new Date(iso).toLocaleString());
    expect(formatDashboardTimestamp("")).toBe("—");
    expect(formatDashboardTimestamp(null)).toBe("—");
    expect(formatDashboardTimestamp(undefined)).toBe("—");
    expect(formatDashboardTimestamp("not-a-date")).toBe("—");
  });

  it("AwsTopHeader closes Services mega-menu, search dropdown, and popovers on hashchange", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.includes("/api/console/preferences")) {
          return new Response(
            JSON.stringify({
              theme_mode: "light",
              density_mode: "comfortable",
              favorites: ["ec2"],
              favorites_display: "icon-and-text",
              favorites_size: "small",
              recently_visited: ["ec2"],
              account_colors: {},
              home_layout: [],
              hidden_regions: [],
              default_region: "us-east-1",
              role_history: [],
            } satisfies ConsolePreferences),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        return new Response(JSON.stringify({}), { status: 200, headers: { "Content-Type": "application/json" } });
      }),
    );

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <ConsoleProvider regions={["us-east-1", "us-west-2"]}>
          <AwsTopHeader
            session={TEST_SESSION}
            manifest={TEST_MANIFEST}
            onRoleChanged={() => {}}
            onOpenSwitchRole={() => {}}
            onOpenCloudShell={() => {}}
          />
        </ConsoleProvider>
      </QueryClientProvider>,
    );

    // Open Services mega-menu
    fireEvent.click(screen.getByRole("button", { name: /^Services$/i }));
    expect(await screen.findByRole("dialog", { name: /All services/i })).toBeInTheDocument();

    // Simulate external hashchange
    act(() => {
      window.location.hash = "#ec2/instances";
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    });

    await waitFor(() => {
      expect(screen.queryByRole("dialog", { name: /All services/i })).not.toBeInTheDocument();
    });

    // Open search dropdown and confirm hashchange closes it too
    const searchInput = screen.getByRole("textbox", { name: /Search for services/i });
    fireEvent.focus(searchInput);
    fireEvent.change(searchInput, { target: { value: "ec2" } });
    act(() => {
      window.location.hash = "#s3/buckets";
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    });
    await waitFor(() => {
      expect(screen.queryByRole("listbox")).not.toBeInTheDocument();
    });
  });

  it("ConsoleContext filters invalid role_history entries and flushes pending save on unmount", async () => {
    const putBodies: Array<Record<string, unknown>> = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
        if (init?.method === "PUT") {
          putBodies.push(JSON.parse(String(init.body)));
          return new Response(JSON.stringify({}), { status: 200, headers: { "Content-Type": "application/json" } });
        }
        return new Response(
          JSON.stringify({
            theme_mode: "light",
            density_mode: "comfortable",
            favorites: [],
            favorites_display: "icon-and-text",
            favorites_size: "small",
            recently_visited: [],
            account_colors: {},
            home_layout: [],
            hidden_regions: [],
            default_region: "us-east-1",
            role_history: [
              { role_arn: "arn:aws:iam::111111111111:role/ValidRole", color: "teal" },
              null,
              "not-an-object",
              { role_arn: "   " },
              { display_name: "MissingArn" },
            ],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }),
    );

    const { unmount } = render(
      <ConsoleProvider regions={["us-east-1"]}>
        <RoleHistoryInspector />
      </ConsoleProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("role-history-count").textContent).toBe("1");
    });
    expect(screen.getByTestId("role-history-arns").textContent).toBe("arn:aws:iam::111111111111:role/ValidRole");

    // Trigger debounced preference update and immediately unmount before timer fires.
    fireEvent.click(screen.getByRole("button", { name: /Set dark/i }));
    unmount();

    await waitFor(() => {
      expect(putBodies.some((b) => b.theme_mode === "dark")).toBe(true);
    });
  });

  it("SwitchRoleModal rejects non-12-digit account ID and non-object session policy JSON", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({}), { status: 200 })));
    render(
      <ConsoleProvider regions={["us-east-1"]}>
        <SwitchRoleModal visible onDismiss={() => {}} onSwitched={() => {}} />
      </ConsoleProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: /Account ID \+ Role Name/i }));
    fireEvent.change(screen.getByLabelText(/Account ID/i), { target: { value: "12345" } });
    fireEvent.change(screen.getByLabelText(/Role Name/i), { target: { value: "Admin" } });
    fireEvent.click(screen.getByRole("button", { name: /^Switch role$/i }));

    expect(await screen.findByText(/Account ID must be a 12-digit number/i)).toBeInTheDocument();

    // Fix account ID, pass JSON array as session policy
    fireEvent.change(screen.getByLabelText(/Account ID/i), { target: { value: "222222222222" } });
    fireEvent.change(screen.getByLabelText(/Session Policy/i), { target: { value: "[]" } });
    fireEvent.click(screen.getByRole("button", { name: /^Switch role$/i }));

    expect(await screen.findByText(/Session Policy must be a valid JSON object/i)).toBeInTheDocument();
  });

  it("getHelpContent ignores inherited Object.prototype keys", () => {
    const res = getHelpContent("constructor", "toString");
    expect(res.summary).toContain("Contextual documentation");
    expect(res.title).toContain("Constructor");
  });

  it("CloudWatchDashboardCanvas omits target=_blank on #anchor links but keeps it on external links", () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const body = JSON.stringify({
      widgets: [
        {
          type: "text",
          x: 0,
          y: 0,
          width: 24,
          height: 3,
          properties: {
            markdown: "Jump [Section](#overview) or [Docs](https://example.com)",
          },
        },
      ],
    });
    render(
      <QueryClientProvider client={qc}>
        <CloudWatchDashboardCanvas dashboardName="d1" bodyJson={body} region="us-east-1" />
      </QueryClientProvider>,
    );

    const anchorLink = screen.getByRole("link", { name: "Section" });
    expect(anchorLink.getAttribute("href")).toBe("#overview");
    expect(anchorLink.getAttribute("target")).toBeNull();

    const extLink = screen.getByRole("link", { name: "Docs" });
    expect(extLink.getAttribute("target")).toBe("_blank");
  });

  it("CodeEditorPanel uses case-insensitive Python 4-space indentation", () => {
    const onChange = vi.fn();
    render(<CodeEditorPanel value="x=1" language="Python" onChange={onChange} />);
    const editor = screen.getByRole("textbox", { name: /code editor/i }) as HTMLTextAreaElement;
    expect(editor.style.tabSize).toBe("4");
    editor.setSelectionRange(0, 0);
    fireEvent.keyDown(editor, { key: "Tab" });
    expect(onChange).toHaveBeenCalledWith("    x=1");
  });
});
