import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { ConsoleProvider } from "../context/ConsoleContext";
import { OrganizationsPage } from "../pages/OrganizationsPage";
import { ControlTowerPage } from "../pages/ControlTowerPage";
import * as api from "../api";

vi.mock("../api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api")>();
  return {
    ...actual,
    fetchOrgsOverview: vi.fn(async () => ({
      organization: { Id: "o-abc123", Arn: "arn:aws:organizations::111111111111:organization/o-abc123", MasterAccountId: "111111111111", MasterAccountEmail: "mgmt@arena.local" },
      roots: [{ Id: "r-1111", Arn: "arn:root", Name: "Root" }],
      ous: [{ id: "ou-1111-prod", arn: "arn:ou", name: "Production", parent_id: "r-1111" }],
      accounts: [{ id: "222222222222", arn: "arn:acct", name: "Workload", email: "w@arena.local", status: "ACTIVE", parent_id: "ou-1111-prod" }],
      policies: [{ PolicySummary: { Id: "p-FullAWSAccess", Arn: "arn:pol", Name: "FullAWSAccess", Type: "SERVICE_CONTROL_POLICY", AwsManaged: true }, Content: "{}" }],
      attachments: [{ policy_id: "p-FullAWSAccess", target_id: "r-1111" }],
    })),
    createOU: vi.fn(async () => {
      throw new Error("AccessDeniedException: mgmt only");
    }),
    fetchCTOverview: vi.fn(async () => ({
      landing_zone: { arn: "arn:lz", version: "3.3", status: "ACTIVE", root_id: "r-1111", security_ou_id: "ou-sec", sandbox_ou_id: "ou-sbx", core_accounts: ["333333333333"], regions: ["us-east-1"] },
      catalog: [{ identifier: "arn:aws:controltower:us-east-1::control/AWS-GR_DETECT_PUBLIC_SG_SSH", name: "Detect Unrestricted SSH (TCP/22)", behavior: "DETECTIVE", severity: "HIGH", description: "desc" }],
      enabled_controls: [{ arn: "arn:ec", controlIdentifier: "arn:aws:controltower:us-east-1::control/AWS-GR_DETECT_PUBLIC_SG_SSH", targetIdentifier: "ou-sbx", target_ou_id: "ou-sbx", behavior: "DETECTIVE", status: "SUCCEEDED" }],
      findings: [{ control_identifier: "arn:aws:controltower:us-east-1::control/AWS-GR_DETECT_PUBLIC_SG_SSH", control_name: "Detect Unrestricted SSH (TCP/22)", target_ou_id: "ou-sbx", account_id: "222222222222", resource_id: "sg-ssh", status: "NON_COMPLIANT", message: "open 22" }],
      ous: [{ Id: "ou-sbx", Arn: "arn:ou", Name: "Sandbox" }],
    })),
  };
});

describe("Multi-account governance pages", () => {
  it("renders Organizations OUs, member accounts, and SCPs", async () => {
    window.location.hash = "#organizations/accounts";
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <ConsoleProvider regions={["us-east-1"]}>
        <QueryClientProvider client={qc}>
          <OrganizationsPage />
        </QueryClientProvider>
      </ConsoleProvider>
    );
    expect(await screen.findByText("o-abc123")).toBeInTheDocument();
    expect(screen.getByText("Production")).toBeInTheDocument();
    expect(screen.getByText("Workload")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Policies (SCPs)" }));
    expect(await screen.findByText("FullAWSAccess")).toBeInTheDocument();
  });

  it("keeps Organizations modal open and shows error when createOU fails", async () => {
    window.location.hash = "#organizations/accounts";
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <ConsoleProvider regions={["us-east-1"]}>
        <QueryClientProvider client={qc}>
          <OrganizationsPage />
        </QueryClientProvider>
      </ConsoleProvider>
    );
    expect(await screen.findByText("o-abc123")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Create OU" }));
    const dialog = await screen.findByRole("dialog", { name: "Create Organizational Unit" });
    const input = within(dialog).getByPlaceholderText("Production");
    fireEvent.change(input, { target: { value: "Staging" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
    expect(await screen.findByText("AccessDeniedException: mgmt only")).toBeInTheDocument();
    expect(within(dialog).getByPlaceholderText("Production")).toHaveValue("Staging");
  });

  it("shows error state with Retry instead of setup CTA when query fails", async () => {
    window.location.hash = "#organizations/accounts";
    vi.mocked(api.fetchOrgsOverview).mockRejectedValueOnce(new Error("boom-orgs"));
    vi.mocked(api.fetchCTOverview).mockRejectedValueOnce(new Error("boom-ct"));
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <ConsoleProvider regions={["us-east-1"]}>
        <QueryClientProvider client={qc}>
          <OrganizationsPage />
          <ControlTowerPage />
        </QueryClientProvider>
      </ConsoleProvider>
    );
    expect(await screen.findByText("boom-orgs")).toBeInTheDocument();
    expect(await screen.findByText("boom-ct")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Create Organization" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Set up Landing Zone" })).not.toBeInTheDocument();
  });

  it("renders Control Tower guardrails and compliance findings", async () => {
    window.location.hash = "#controltower/dashboard";
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <ConsoleProvider regions={["us-east-1"]}>
        <QueryClientProvider client={qc}>
          <ControlTowerPage />
        </QueryClientProvider>
      </ConsoleProvider>
    );
    expect(await screen.findByText("Control Tower Landing Zone")).toBeInTheDocument();
    expect(screen.getByText("NON_COMPLIANT")).toBeInTheDocument();
    expect(screen.getByText("sg-ssh")).toBeInTheDocument();
  });
});
