import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { ConsoleProvider } from "../context/ConsoleContext";
import { ControlTowerPage } from "../pages/ControlTowerPage";
import { IAMPage } from "../pages/IAMPage";
import { OrganizationsPage } from "../pages/OrganizationsPage";
import { SecretsManagerPage } from "../pages/SecretsManagerPage";
import { SSMPage } from "../pages/SSMPage";

vi.mock("../api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api")>();
  return {
    ...actual,
    apiGet: vi.fn(async (url: string) => {
      const base = url.split("?")[0];
      if (base === "/api/console/iam/overview") {
        return {
          users: [{ arn: "arn:aws:iam::111111111111:user/alice", account_id: "111111111111", kind: "user", name: "alice" }],
          groups: [],
          roles: [],
          instance_profiles: [],
          oidc_providers: [{ arn: "arn:aws:iam::111111111111:oidc-provider/token.actions.githubusercontent.com", name: "token.actions.githubusercontent.com", oidc: { url: "https://token.actions.githubusercontent.com", client_id_list: ["sts.amazonaws.com"] } }],
          policies: [],
          account_summary: { AccountAccessKeysPresent: 2, Providers: 1, AttachedPoliciesPerUser: 3 },
        };
      }
      if (base === "/api/console/secrets/detail") {
        return {
          description: { ARN: "arn:aws:secretsmanager:us-east-1:111111111111:secret:db", Name: "db", Description: "DB creds", Tags: [{ Key: "Env", Value: "M8" }] },
          versions: [{ VersionId: "ver-1", VersionStages: ["AWSCURRENT"] }],
          resource_policy: '{"Version":"2012-10-17","Statement":[]}',
        };
      }
      if (base === "/api/console/ssm/commands") {
        return {
          commands: [{ CommandId: "cmd-m8-1", DocumentName: "AWS-RunShellScript", Status: "Success", InstanceIds: ["i-1"], Commands: ["uptime"], CommandInvocations: [{ InstanceId: "i-1", Status: "Success", ResponseCode: 0, StandardOutputContent: "up 10 min\n", StandardErrorContent: "", ExecutionElapsedTime: "12ms" }] }],
        };
      }
      if (base === "/api/console/ssm/parameter/history") {
        return { parameters: [{ Name: "/app/db", Type: "String", Value: "v1", Version: 1 }], tags: [{ Key: "Env", Value: "M8" }] };
      }
      return {};
    }),
    fetchOrgsOverview: vi.fn(async () => ({
      organization: { Id: "o-m8", Arn: "arn:org", MasterAccountId: "111111111111", MasterAccountEmail: "m@arena.local" },
      roots: [{ Id: "r-m8", Arn: "arn:root", Name: "Root" }],
      ous: [
        { id: "ou-m8", arn: "arn:ou", name: "Security", parent_id: "r-m8" },
        { id: "ou-nested", arn: "arn:ou2", name: "Forensics", parent_id: "ou-m8" },
      ],
      accounts: [{ id: "222222222222", arn: "arn:acct", name: "Audit", email: "a@arena.local", status: "ACTIVE", parent_id: "ou-nested" }],
      policies: [],
      attachments: [{ policy_id: "p-FullAWSAccess", target_id: "r-m8" }],
      delegated_admins: [{ Id: "222222222222", Name: "Audit", ServicePrincipal: "guardduty.amazonaws.com" }],
      tags: { "222222222222": [{ Key: "Env", Value: "Sec" }] },
    })),
    fetchCTOverview: vi.fn(async () => ({
      landing_zone: { arn: "arn:lz", version: "3.3", status: "ACTIVE", root_id: "r-m8", security_ou_id: "ou-sec", sandbox_ou_id: "ou-sbx", core_accounts: [], regions: ["us-east-1"] },
      catalog: [
        { identifier: "c-prev", name: "Disallow IAM User Creation", behavior: "PREVENTIVE", severity: "HIGH", description: "d" },
        { identifier: "c-det", name: "Detect Public RDP", behavior: "DETECTIVE", severity: "HIGH", description: "d" },
      ],
      enabled_controls: [],
      findings: [],
      ous: [{ Id: "ou-sbx", Arn: "arn:ou", Name: "Sandbox" }],
    })),
    fetchOpsOverview: vi.fn(async () => ({
      secrets: [{ Name: "db", ARN: "arn:aws:secretsmanager:us-east-1:111111111111:secret:db" }],
      parameters: [{ Name: "/app/db", Type: "String" }],
      instances: [{ id: "i-1", state: "running", private_ip: "10.0.1.5", ssm_ready: true, ssm_reason: "" }],
    })),
  };
});

function wrap(ui: React.ReactNode, hash: string) {
  window.location.hash = hash;
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <ConsoleProvider regions={["us-east-1"]}>
      <QueryClientProvider client={qc}>{ui}</QueryClientProvider>
    </ConsoleProvider>,
  );
}

describe("Milestone 8 Identity, Security & Governance UI", () => {
  it("renders IAM OIDC providers and STS Decoder views", async () => {
    const { unmount } = wrap(<IAMPage />, "#iam/oidc");
    expect(await screen.findByText("https://token.actions.githubusercontent.com")).toBeTruthy();
    unmount();

    wrap(<IAMPage />, "#iam/sts");
    expect(await screen.findByText("DecodeAuthorizationMessage")).toBeTruthy();
    expect(screen.getByText("AssumeRoleWithWebIdentity tester")).toBeTruthy();
  });

  it("renders Organizations OU Tree recursively and Delegated Administrators views", async () => {
    wrap(<OrganizationsPage />, "#organizations/hierarchy");
    expect(await screen.findByText("Organization Hierarchy")).toBeTruthy();
    expect(screen.getByText(/Security \(ou-m8\)/)).toBeTruthy();
    expect(screen.getByText(/Forensics \(ou-nested\)/)).toBeTruthy();
    expect(screen.getByText(/Audit \(222222222222\)/)).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Delegated Admins" }));
    expect(await screen.findByText("guardduty.amazonaws.com")).toBeTruthy();
  });

  it("renders Control Tower Update/Reset/Delete LZ buttons using REST paths and guardrail catalog", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue({
      status: 200,
      headers: new Headers(),
      text: async () => '{"operationIdentifier":"op-1"}',
    } as Response);
    try {
      wrap(<ControlTowerPage />, "#controltower/controls");
      expect(await screen.findByText("Update LZ")).toBeTruthy();
      expect(screen.getByText("Reset LZ")).toBeTruthy();
      expect(screen.getByText("Disallow IAM User Creation")).toBeTruthy();
      expect(screen.getByText("Detect Public RDP")).toBeTruthy();

      fireEvent.click(screen.getByRole("button", { name: "Update LZ" }));
      const proxyCall = fetchMock.mock.calls.find(([url]) => url === "/api/console/proxy");
      expect(proxyCall).toBeTruthy();
      const body = JSON.parse(String(proxyCall?.[1]?.body || "{}"));
      expect(body.path).toBe("/update-landing-zone");
      expect(body.action).toBe("UpdateLandingZone");
    } finally {
      fetchMock.mockRestore();
    }
  });

  it("renders Secrets Manager table and SSM Run Command history", async () => {
    const { unmount } = wrap(<SecretsManagerPage />, "#secretsmanager/secrets");
    expect(await screen.findByText("db")).toBeTruthy();
    unmount();

    wrap(<SSMPage onOpenShell={() => {}} />, "#ssm/run-command");
    expect(await screen.findByText("cmd-m8-1")).toBeTruthy();
    expect(screen.getByText(/up 10 min/)).toBeTruthy();
  });
});
