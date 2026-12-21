import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider, useConsole } from "../context/ConsoleContext";
import { SecurityHubPage } from "../pages/SecurityHubPage";
import { GuardDutyPage } from "../pages/GuardDutyPage";
import { WAFv2Page } from "../pages/WAFv2Page";
import { ACMPage } from "../pages/ACMPage";
import { OrganizationsPage } from "../pages/OrganizationsPage";
import { ControlTowerPage } from "../pages/ControlTowerPage";
import { RAMPage } from "../pages/RAMPage";
import { BillingPage } from "../pages/BillingPage";

function SplitPanelHost() {
  const { splitPanel, splitPanelOpen } = useConsole();
  if (!splitPanel || !splitPanelOpen) return null;
  return (
    <section data-testid="split-panel-host">
      <h3>{splitPanel.header}</h3>
      {splitPanel.content}
    </section>
  );
}

function wrap(ui: React.ReactElement, hash: string) {
  window.location.hash = hash;
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConsoleProvider regions={["us-east-1"]}>
        {ui}
        <SplitPanelHost />
      </ConsoleProvider>
    </QueryClientProvider>,
  );
}

function jsonResp(data: unknown, status = 200) {
  return new Response(JSON.stringify(data), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

describe("M29 Security, Governance, Multi-Account & Billing AWS Console Fidelity", () => {
  let proxyCalls: Array<{ service?: string; action?: string; path?: string; method?: string }>;

  beforeEach(() => {
    window.localStorage.clear();
    proxyCalls = [];
    vi.restoreAllMocks();
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        const bodyText = typeof init?.body === "string" ? init.body : "";
        if (url.includes("/api/console/preferences")) return jsonResp({});
        if (url.includes("/api/console/guardduty/overview")) {
          return jsonResp({
            detectors: [{ detectorId: "det-1", status: "ENABLED", findingPublishingFrequency: "FIFTEEN_MINUTES" }],
            findings: [
              { id: "gd-1", detectorId: "det-1", type: "Recon:EC2/PortProbe", title: "Port probe", severity: 8, service: { archived: false } },
              { id: "gd-2", detectorId: "det-1", type: "Impact:S3/Delete", title: "S3 delete", severity: 5, service: { archived: false } },
            ],
            errors: {},
          });
        }
        if (url.includes("/api/console/wafv2/overview")) {
          return jsonResp({
            web_acls: [{ summary: { Name: "edge-acl", Id: "acl-1", ARN: "arn:aws:wafv2:us-east-1:111111111111:regional/webacl/edge-acl/acl-1" }, resourceArns: [] }],
            ip_sets: [],
            errors: {},
          });
        }
        if (url.includes("/api/console/elbv2/overview")) return jsonResp({ load_balancers: [], target_groups: [], listeners: [], errors: {} });
        if (url.includes("/api/console/acm/overview")) {
          return jsonResp({
            certificates: [
              {
                CertificateArn: "arn:aws:acm:us-east-1:111111111111:certificate/cert-1",
                DomainName: "app.arena.local",
                Status: "PENDING_VALIDATION",
                Type: "AMAZON_ISSUED",
                DomainValidationOptions: [{ DomainName: "app.arena.local", ValidationMethod: "DNS", ValidationStatus: "PENDING_VALIDATION", ResourceRecord: { Name: "_check.app.arena.local", Value: "_val.acm-validations.aws" } }],
              },
            ],
            errors: {},
          });
        }
        if (url.includes("/api/console/route53/overview")) return jsonResp({ hosted_zones: [], errors: {} });
        if (url.includes("/api/console/organizations/overview")) {
          return jsonResp({
            organization: { Id: "o-1", MasterAccountId: "111111111111" },
            roots: [{ Id: "r-1" }],
            ous: [{ id: "ou-1", name: "Sandbox", parent_id: "r-1" }],
            accounts: [{ id: "111111111111", name: "Root", email: "root@arena.local", parent_id: "r-1", status: "ACTIVE" }],
            policies: [],
            attachments: [],
          });
        }
        if (url.includes("/api/console/controltower/overview")) {
          return jsonResp({
            landing_zone: { arn: "arn:aws:controltower:lz", status: "ACTIVE", version: "3.3", security_ou_id: "ou-sec", sandbox_ou_id: "ou-sbx" },
            ous: [{ Id: "ou-sbx", Name: "Sandbox" }],
            catalog: [{ identifier: "CT.S3.PR.1", name: "Disallow public S3", behavior: "PREVENTIVE", severity: "HIGH" }],
            enabled_controls: [],
            findings: [],
          });
        }
        if (url.includes("/api/console/proxy")) {
          const req = JSON.parse(bodyText || "{}");
          proxyCalls.push(req);
          if (req.service === "securityhub" && req.action === "DescribeHub") return jsonResp({ HubArn: "arn:hub" });
          if (req.service === "securityhub" && req.action === "GetFindings") {
            return jsonResp({
              Findings: [
                { Id: "sh-1", ProductArn: "arn:prod", GeneratorId: "EC2.19", Title: "Open SSH", Severity: { Label: "HIGH" }, Compliance: { Status: "FAILED" }, Workflow: { Status: "NEW" } },
                { Id: "sh-2", ProductArn: "arn:prod", GeneratorId: "S3.8", Title: "Public S3", Severity: { Label: "CRITICAL" }, Compliance: { Status: "FAILED" }, Workflow: { Status: "NEW" } },
              ],
            });
          }
          if (req.service === "ram") {
            return jsonResp({
              resourceShares: [
                { resourceShareArn: "arn:aws:ram:us-east-1:111111111111:resource-share/s1", name: "shared-tgw", owningAccountId: "111111111111", status: "ACTIVE" },
                { resourceShareArn: "arn:aws:ram:us-east-1:111111111111:resource-share/s2", name: "shared-subnet", owningAccountId: "111111111111", status: "ACTIVE" },
              ],
            });
          }
          if (req.service === "budgets" && req.action === "DescribeBudgets") {
            return jsonResp({
              Budgets: [
                { BudgetName: "LabCap", BudgetLimit: { Amount: "50.00", Unit: "USD" }, CalculatedSpend: { ActualSpend: { Amount: "12.00" } } },
              ],
            });
          }
          return jsonResp({});
        }
        return jsonResp({});
      }),
    );
  });

  it("SecurityHubPage supports PropertyFilter, SplitPanel ASFF detail, and bulk workflow dropdown", async () => {
    wrap(<SecurityHubPage />, "#securityhub/findings");
    expect(await screen.findByText("EC2.19")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter findings")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /sh-1/i }));
    await waitFor(() => expect(screen.getByTestId("split-panel-host")).toBeInTheDocument());
    expect(screen.getByText("Finding: EC2.19")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("checkbox", { name: /sh-2/i }));
    fireEvent.click(screen.getByRole("button", { name: "Workflow status" }));
    fireEvent.click((await screen.findAllByRole("menuitem", { name: "Mark as resolved" }))[0]);
    await waitFor(() => expect(proxyCalls.some((c) => c.service === "securityhub" && c.action === "BatchUpdateFindings")).toBe(true));
  });

  it("GuardDutyPage supports PropertyFilter and bulk Archive", async () => {
    wrap(<GuardDutyPage />, "#guardduty/findings");
    expect(await screen.findByText("Recon:EC2/PortProbe")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter findings")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /gd-1/i }));
    fireEvent.click(screen.getByRole("checkbox", { name: /gd-2/i }));
    fireEvent.click(screen.getByRole("button", { name: "Archive" }));
    await waitFor(() => expect(proxyCalls.some((c) => c.service === "guardduty" && c.action === "ArchiveFindings")).toBe(true));
  });

  it("WAFv2Page, ACMPage, OrganizationsPage, and ControlTowerPage use PropertyFilter", async () => {
    const r1 = wrap(<WAFv2Page />, "#wafv2/web-acls");
    expect(await screen.findByText("edge-acl")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter web ACLs")).toBeInTheDocument();
    r1.unmount();

    const r2 = wrap(<ACMPage />, "#acm/certificates");
    expect(await screen.findByText("app.arena.local")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter certificates")).toBeInTheDocument();
    r2.unmount();

    const r3 = wrap(<OrganizationsPage />, "#organizations/accounts");
    expect((await screen.findAllByText("111111111111")).length).toBeGreaterThanOrEqual(1);
    expect(screen.getByPlaceholderText("Filter accounts")).toBeInTheDocument();
    r3.unmount();

    wrap(<ControlTowerPage />, "#controltower/controls");
    expect(await screen.findByText("Disallow public S3")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter controls")).toBeInTheDocument();
  });

  it("RAMPage and BillingPage are elevated with PropertyFilter, SplitPanel, and bulk delete modal", async () => {
    const r1 = wrap(<RAMPage />, "#ram/shared-by-me");
    expect(await screen.findByText("shared-tgw")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter resource shares")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /share\/s1/i }));
    await waitFor(() => expect(screen.getByTestId("split-panel-host")).toBeInTheDocument());
    expect(screen.getByText("Resource share: shared-tgw")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /share\/s2/i }));
    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Delete \(2\)/i }))[0]);
    const dlg = await screen.findByRole("dialog", { name: "Delete resource shares" });
    fireEvent.change(within(dlg).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(dlg).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(proxyCalls.filter((c) => c.service === "ram" && c.action === "DeleteResourceShare").length).toBe(2));
    r1.unmount();

    wrap(<BillingPage />, "#billing/budgets");
    expect(await screen.findByText("LabCap")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter budgets")).toBeInTheDocument();
  });
});
