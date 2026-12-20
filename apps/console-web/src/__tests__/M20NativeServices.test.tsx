import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider } from "../context/ConsoleContext";
import { ReachabilityAnalyzerPanel } from "../components/ReachabilityAnalyzerPanel";
import { IAMIdentityCenterPage } from "../pages/IAMIdentityCenterPage";
import { BillingPage } from "../pages/BillingPage";
import { ResourceGroupsPage } from "../pages/ResourceGroupsPage";
import { RAMPage } from "../pages/RAMPage";
import { SecurityHubPage } from "../pages/SecurityHubPage";

function wrap(ui: React.ReactNode, hash = "") {
  window.location.hash = hash;
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConsoleProvider regions={["us-east-1"]}>{ui}</ConsoleProvider>
    </QueryClientProvider>,
  );
}

function jsonResp(data: unknown, status = 200) {
  return new Response(JSON.stringify(data), { status, headers: { "Content-Type": "application/json" } });
}

describe("M20 Task 11: 6 Go-Native AWS Service UIs", () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    window.localStorage.clear();
    window.location.hash = "";
  });

  it("renders ReachabilityAnalyzerPanel with path diagnostics", async () => {
    vi.stubGlobal("fetch", vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
      const req = JSON.parse(String(init?.body || "{}"));
      if (req.action === "DescribeNetworkInsightsPaths") {
        return new Response("<DescribeNetworkInsightsPathsResponse><networkInsightsPathSet><item><networkInsightsPathId>nip-1</networkInsightsPathId><source>i-src</source><destination>i-dst</destination><protocol>tcp</protocol><destinationPort>443</destinationPort></item></networkInsightsPathSet></DescribeNetworkInsightsPathsResponse>");
      }
      if (req.action === "DescribeNetworkInsightsAnalyses") {
        return new Response(
          "<DescribeNetworkInsightsAnalysesResponse><networkInsightsAnalysisSet><item>" +
          "<networkInsightsAnalysisId>nia-1</networkInsightsAnalysisId>" +
          "<networkInsightsPathId>nip-1</networkInsightsPathId>" +
          "<status>succeeded</status><networkPathFound>false</networkPathFound>" +
          "<forwardPathComponentSet><item><sequenceNumber>1</sequenceNumber><component><id>i-src</id></component></item></forwardPathComponentSet>" +
          "<explanationSet><item><direction>ingress</direction><explanationCode>ACL_RULE_DENIES</explanationCode><component><id>acl-1</id></component></item></explanationSet>" +
          "</item></networkInsightsAnalysisSet></DescribeNetworkInsightsAnalysesResponse>",
        );
      }
      return new Response("<ok/>");
    }));

    wrap(<ReachabilityAnalyzerPanel />, "#vpc/reachability-analyzer");
    expect((await screen.findAllByText("nip-1")).length).toBeGreaterThanOrEqual(2);
    expect(await screen.findByText("ACL_RULE_DENIES")).toBeInTheDocument();
  });

  it("renders IAMIdentityCenterPage and performs one-click Sign in via SSO Role", async () => {
    let switchedTo = "";
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.includes("/api/console/switch-role")) {
        switchedTo = JSON.parse(String(init?.body || "{}")).role_arn;
        return jsonResp({ principal_arn: switchedTo, account_id: "111111111111" });
      }
      if (!url.includes("/api/console/proxy")) return jsonResp({});
      const req = JSON.parse(String(init?.body || "{}"));
      if (req.action === "ListInstances") return jsonResp({ Instances: [{ InstanceArn: "arn:aws:sso:::instance/ssoins-1", IdentityStoreId: "d-1", Status: "ACTIVE" }] });
      if (req.action === "ListAccountAssignments") return jsonResp({ AccountAssignments: [{ AccountId: "111111111111", PermissionSetArn: "arn:aws:sso:::permissionSet/ssoins-1/ps-1", RoleArn: "arn:aws:iam::111111111111:role/aws-reserved/sso.amazonaws.com/AWSReservedSSO_Admin_1234" }] });
      return jsonResp({});
    }));

    wrap(<IAMIdentityCenterPage />, "#sso/accounts");
    const btn = await screen.findByRole("button", { name: /sign in via sso role/i });
    fireEvent.click(btn);
    await waitFor(() => expect(switchedTo).toContain("AWSReservedSSO_Admin_1234"));
    expect(window.location.hash).toBe("#home");
  });

  it("renders BillingPage Cost Explorer & Budgets", async () => {
    vi.stubGlobal("fetch", vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
      const req = JSON.parse(String(init?.body || "{}"));
      if (req.action === "GetCostAndUsage") {
        return jsonResp({ ResultsByTime: [{ Groups: [{ Keys: ["Amazon EC2"], Metrics: { UnblendedCost: { Amount: "42.50", Unit: "USD" } } }] }] });
      }
      if (req.action === "GetCostForecast") return jsonResp({ Total: { Amount: "99.00", Unit: "USD" } });
      if (req.action === "DescribeBudgets") {
        return jsonResp({ Budgets: [{ BudgetName: "LabCap", BudgetLimit: { Amount: "50.00", Unit: "USD" }, CalculatedSpend: { ActualSpend: { Amount: "42.50" } } }] });
      }
      return jsonResp({});
    }));

    const { unmount } = wrap(<BillingPage />, "#billing/cost-explorer");
    expect(await screen.findByText("Amazon EC2")).toBeInTheDocument();
    expect(screen.getAllByText("$42.50").length).toBeGreaterThanOrEqual(2);
    unmount();

    wrap(<BillingPage />, "#billing/budgets");
    expect(await screen.findByText("LabCap")).toBeInTheDocument();
  });

  it("renders ResourceGroupsPage Tag Editor, RAMPage shares, and SecurityHubPage suppress action", async () => {
    let suppressed = false;
    vi.stubGlobal("fetch", vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
      const req = JSON.parse(String(init?.body || "{}"));
      if (req.service === "tagging") return jsonResp({ ResourceTagMappingList: [{ ResourceARN: "arn:aws:ec2:us-east-1:111111111111:vpc/vpc-1", Tags: [{ Key: "env", Value: "prod" }] }] });
      if (req.service === "ram") return jsonResp({ resourceShares: [{ resourceShareArn: "arn:aws:ram:share/1", name: "shared-tgw", owningAccountId: "111111111111", status: "ACTIVE" }] });
      if (req.service === "securityhub") {
        if (req.action === "DescribeHub") return jsonResp({ HubArn: "arn:aws:securityhub:hub/default" });
        if (req.action === "GetFindings") {
          return jsonResp({
            Findings: [{
              Id: "f-1",
              ProductArn: "arn:prod",
              GeneratorId: "EC2.19",
              Title: "Open SSH",
              Severity: { Label: "HIGH" },
              Compliance: { Status: "FAILED" },
              Workflow: { Status: suppressed ? "SUPPRESSED" : "NEW" },
            }],
          });
        }
        if (req.action === "BatchUpdateFindings") {
          suppressed = true;
          return jsonResp({ ProcessedFindings: [{ Id: "f-1", ProductArn: "arn:prod" }] });
        }
      }
      return jsonResp({});
    }));

    const r1 = wrap(<ResourceGroupsPage />, "#resource-groups/tag-editor");
    expect(await screen.findByText("env=prod")).toBeInTheDocument();
    r1.unmount();

    const r2 = wrap(<RAMPage />, "#ram/shared-by-me");
    expect(await screen.findByText("shared-tgw")).toBeInTheDocument();
    r2.unmount();

    wrap(<SecurityHubPage />, "#securityhub/findings");
    expect(await screen.findByText("EC2.19")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Suppress" }));
    await waitFor(() => expect(suppressed).toBe(true));
  });

  it("resolves SSO RoleArn from Access Portal when ListAccountAssignments omits RoleArn", async () => {
    let switchedTo = "";
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.includes("/api/console/access-portal")) {
        return jsonResp({
          organization: { id: "o-1", arn: "arn:aws:organizations::111111111111:organization/o-1", master_account_id: "111111111111", feature_set: "ALL" },
          identity_store_id: "d-1",
          portal_user: "arena-admin",
          landing_zone: null,
          accounts: [{
            id: "222222222222", name: "Audit", email: "audit@arena.local", status: "ACTIVE",
            ou_path: "Root / Security", control_tower_governed: true, enabled_controls_count: 0, scps: [],
            profiles: [{
              role_name: "AWSReservedSSO_ReadOnly_abcd",
              display_name: "ReadOnly",
              role_arn: "arn:aws:iam::222222222222:role/aws-reserved/sso.amazonaws.com/AWSReservedSSO_ReadOnly_abcd",
              source: "sso",
              permission_set_arn: "arn:aws:sso:::permissionSet/ssoins-1/ps-ro",
            }],
          }],
        });
      }
      if (url.includes("/api/console/switch-role")) {
        switchedTo = JSON.parse(String(init?.body || "{}")).role_arn;
        return jsonResp({ principal_arn: switchedTo, account_id: "222222222222" });
      }
      if (!url.includes("/api/console/proxy")) return jsonResp({});
      const req = JSON.parse(String(init?.body || "{}"));
      if (req.action === "ListInstances") return jsonResp({ Instances: [{ InstanceArn: "arn:aws:sso:::instance/ssoins-1", IdentityStoreId: "d-1", Status: "ACTIVE" }] });
      if (req.action === "ListAccountAssignments") {
        return jsonResp({
          AccountAssignments: [{
            AccountId: "222222222222",
            PermissionSetArn: "arn:aws:sso:::permissionSet/ssoins-1/ps-ro",
            PrincipalType: "USER",
            PrincipalId: "u-1",
          }],
        });
      }
      return jsonResp({});
    }));

    wrap(<IAMIdentityCenterPage />, "#sso/accounts");
    const btn = await screen.findByRole("button", { name: /sign in via sso role/i });
    fireEvent.click(btn);
    await waitFor(() => expect(switchedTo).toContain("AWSReservedSSO_ReadOnly_abcd"));
  });

  it("queries SecurityHub standards controls via POST /standards/controls/<arn>", async () => {
    let controlsReq: { method?: string; path?: string } | null = null;
    vi.stubGlobal("fetch", vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
      const req = JSON.parse(String(init?.body || "{}"));
      if (req.service === "securityhub" && req.action === "DescribeHub") return jsonResp({ HubArn: "arn:hub" });
      if (req.service === "securityhub" && req.action === "DescribeStandardsControls") {
        controlsReq = { method: req.method, path: req.path };
        return jsonResp({ Controls: [{ StandardsControlArn: "arn:ctrl/EC2.19", ControlId: "EC2.19", Title: "SSH", ControlStatus: "ENABLED", SeverityRating: "HIGH" }] });
      }
      return jsonResp({});
    }));

    wrap(<SecurityHubPage />, "#securityhub/standards");
    expect(await screen.findByText("EC2.19")).toBeInTheDocument();
    expect(controlsReq).toEqual({
      method: "POST",
      path: expect.stringMatching(/^\/standards\/controls\/arn%3Aaws%3Asecurityhub/),
    });
  });
});
