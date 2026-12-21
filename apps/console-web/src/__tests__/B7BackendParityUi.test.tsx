import { describe, it, expect, beforeEach, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { ConsoleProvider } from "../context/ConsoleContext";
import { CloudMapPage } from "../pages/CloudMapPage";
import { AccessAnalyzerPage } from "../pages/AccessAnalyzerPage";
import { NetworkFirewallPage } from "../pages/NetworkFirewallPage";
import { ACMPCAPage } from "../pages/ACMPCAPage";
import { DMSPage } from "../pages/DMSPage";
import { SESPage } from "../pages/SESPage";

function wrap(ui: ReactNode, hash = "#home") {
  window.location.hash = hash;
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConsoleProvider regions={["us-east-1"]}>{ui}</ConsoleProvider>
    </QueryClientProvider>,
  );
}

describe("B7 backend parity UI convergence", () => {
  beforeEach(() => {
    window.localStorage.clear();
    vi.restoreAllMocks();
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        if (url.includes("/api/console/ses/inbox")) {
          return new Response(
            JSON.stringify({
              messages: [
                {
                  id: "ses-1",
                  from: "ops@example.com",
                  to: ["dev@example.com"],
                  subject: "Arena Welcome",
                  bodyText: "Captured by B5/B6 mock inbox",
                  sentAt: "2026-12-21T11:00:00Z",
                },
              ],
            }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        const bodyText = init?.body ? String(init.body) : "{}";
        if (bodyText.includes("ListNamespaces")) {
          return new Response(JSON.stringify({ Namespaces: [{ Id: "ns-1", Name: "local.internal", Type: "DNS_PRIVATE", Vpc: "vpc-1", ServiceCount: 1 }] }), { status: 200 });
        }
        if (bodyText.includes("ListAnalyzers")) {
          return new Response(JSON.stringify({ analyzers: [{ name: "acct-analyzer", type: "ACCOUNT", status: "ACTIVE", arn: "arn:aws:access-analyzer:us-east-1:123456789012:analyzer/acct-analyzer" }] }), { status: 200 });
        }
        if (bodyText.includes("ListFirewalls")) {
          return new Response(JSON.stringify({ Firewalls: [{ FirewallName: "egress-fw", VpcId: "vpc-1", FirewallArn: "arn:aws:network-firewall:us-east-1:123456789012:firewall/egress-fw" }] }), { status: 200 });
        }
        if (bodyText.includes("ListCertificateAuthorities")) {
          return new Response(JSON.stringify({ CertificateAuthorities: [{ Arn: "arn:aws:acm-pca:us-east-1:123456789012:certificate-authority/ca1", Type: "ROOT", Status: "ACTIVE" }] }), { status: 200 });
        }
        if (bodyText.includes("DescribeReplicationInstances")) {
          return new Response(JSON.stringify({ ReplicationInstances: [{ ReplicationInstanceIdentifier: "dms-ri-1", ReplicationInstanceStatus: "available", ReplicationInstanceArn: "arn:aws:dms:us-east-1:123456789012:rep:dms-ri-1" }] }), { status: 200 });
        }
        return new Response("{}", { status: 200 });
      }),
    );
  });

  it("renders CloudMapPage namespaces", async () => {
    wrap(<CloudMapPage />, "#cloudmap/namespaces");
    await waitFor(() => expect(screen.getByText("local.internal")).toBeInTheDocument());
  });

  it("renders AccessAnalyzerPage analyzers", async () => {
    wrap(<AccessAnalyzerPage />, "#accessanalyzer/analyzers");
    await waitFor(() => expect(screen.getByText("acct-analyzer")).toBeInTheDocument());
  });

  it("renders NetworkFirewallPage firewalls", async () => {
    wrap(<NetworkFirewallPage />, "#networkfirewall/firewalls");
    await waitFor(() => expect(screen.getByText("egress-fw")).toBeInTheDocument());
  });

  it("renders ACMPCAPage private CAs", async () => {
    wrap(<ACMPCAPage />, "#acmpca/cas");
    await waitFor(() => expect(screen.getByText("ROOT")).toBeInTheDocument());
  });

  it("renders DMSPage replication instances", async () => {
    wrap(<DMSPage />, "#dms/replication-instances");
    await waitFor(() => expect(screen.getByText("dms-ri-1")).toBeInTheDocument());
  });

  it("renders SESPage mock inbox view", async () => {
    wrap(<SESPage />, "#ses/inbox");
    await waitFor(() => expect(screen.getByText("Arena Welcome")).toBeInTheDocument());
  });
});
