import { fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider } from "../context/ConsoleContext";
import { RDSPage } from "../pages/RDSPage";
import { DynamoDBPage } from "../pages/DynamoDBPage";
import { KMSPage } from "../pages/KMSPage";
import { SecretsManagerPage } from "../pages/SecretsManagerPage";
import { WAFv2Page } from "../pages/WAFv2Page";
import { ACMPage } from "../pages/ACMPage";
import { OrganizationsPage } from "../pages/OrganizationsPage";

function wrap(ui: React.ReactElement, hash: string) {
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

describe("M34 Databases, Storage, and Security full-page create flows", () => {
  beforeEach(() => {
    window.localStorage.clear();
    vi.restoreAllMocks();
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.includes("/api/console/preferences")) return jsonResp({});
        if (url.includes("/api/console/data/overview")) {
          return jsonResp({
            tables: ["orders"],
            db_instances: [{ DBInstanceIdentifier: "pg-1", Engine: "postgres", DBInstanceStatus: "available" }],
            cache_clusters: [],
            tcp_proxies: [],
          });
        }
        if (url.includes("/api/console/kms/keys")) return jsonResp({ Keys: [], Aliases: [] });
        if (url.includes("/api/console/ops/overview")) return jsonResp({ secrets: [], parameters: [], instances: [] });
        if (url.includes("/api/console/wafv2/overview")) return jsonResp({ web_acls: [], ip_sets: [], errors: {} });
        if (url.includes("/api/console/elbv2/overview")) return jsonResp({ load_balancers: [], target_groups: [], listeners: [], errors: {} });
        if (url.includes("/api/console/acm/overview")) return jsonResp({ certificates: [], errors: {} });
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
        return jsonResp({});
      }),
    );
  });

  it("RDSPage shows Dashboard view and full-page Create database form", async () => {
    const r = wrap(<RDSPage />, "#rds/dashboard");
    expect(await screen.findByText("RDS Dashboard")).toBeInTheDocument();
    expect(screen.getByText("DB instances")).toBeInTheDocument();
    r.unmount();

    wrap(<RDSPage />, "#rds/databases");
    expect(await screen.findByText("pg-1")).toBeInTheDocument();
    fireEvent.click(screen.getAllByRole("button", { name: "Create database" })[0]);
    expect(await screen.findByText("Engine options")).toBeInTheDocument();
    expect(screen.getByRole("radio", { name: /PostgreSQL/i })).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("DynamoDBPage opens full-page Create table form", async () => {
    wrap(<DynamoDBPage />, "#dynamodb/tables");
    expect(await screen.findByText("orders")).toBeInTheDocument();
    fireEvent.click(screen.getAllByRole("button", { name: "Create table" })[0]);
    expect(await screen.findByText("Table details")).toBeInTheDocument();
    expect(screen.getByText("Table settings")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("KMSPage opens 4-step Create key Wizard", async () => {
    wrap(<KMSPage />, "#kms/keys");
    fireEvent.click((await screen.findAllByRole("button", { name: "Create key" }))[0]);
    expect((await screen.findAllByText("Configure key")).length).toBeGreaterThanOrEqual(1);
    expect(screen.getAllByText("Add labels").length).toBeGreaterThanOrEqual(1);
    expect(screen.getAllByText("Define key administrative permissions").length).toBeGreaterThanOrEqual(1);
    expect(screen.getAllByText("Review and create").length).toBeGreaterThanOrEqual(1);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("SecretsManagerPage opens 3-step Store a new secret Wizard", async () => {
    wrap(<SecretsManagerPage />, "#secretsmanager/secrets");
    fireEvent.click((await screen.findAllByRole("button", { name: "Store a new secret" }))[0]);
    expect((await screen.findAllByText("Choose secret type")).length).toBeGreaterThanOrEqual(1);
    expect(screen.getAllByText("Configure secret").length).toBeGreaterThanOrEqual(1);
    expect(screen.getAllByText("Review and store").length).toBeGreaterThanOrEqual(1);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("WAFv2Page, ACMPage, and OrganizationsPage open full-page create forms (while keeping Create OU modal)", async () => {
    const r1 = wrap(<WAFv2Page />, "#wafv2/web-acls");
    fireEvent.click((await screen.findAllByRole("button", { name: "Create web ACL" }))[0]);
    expect(await screen.findByText("Default web ACL action")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    r1.unmount();

    const r2 = wrap(<ACMPage />, "#acm/certificates");
    fireEvent.click((await screen.findAllByRole("button", { name: "Request certificate" }))[0]);
    expect(await screen.findByText("Request a public certificate")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    r2.unmount();

    wrap(<OrganizationsPage />, "#organizations/accounts");
    expect(await screen.findByText("o-1")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Create Account" }));
    expect(await screen.findByText("Add an AWS account")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });
});
