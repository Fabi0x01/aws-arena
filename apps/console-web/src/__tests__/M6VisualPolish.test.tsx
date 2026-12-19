import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, renderHook, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { awsProxy, setDefaultAwsRegion } from "../awsClient";
import { AwsTopHeader } from "../components/AwsTopHeader";
import { useResourceCollection } from "../components/ResourceTable";
import { ConsoleProvider } from "../context/ConsoleContext";
import { ResourceIcon } from "../icons/ResourceIcons";
import { ServiceIcon } from "../icons/ServiceIcons";
import { ControlTowerPage } from "../pages/ControlTowerPage";
import { EC2Page } from "../pages/EC2Page";
import { IAMPage } from "../pages/IAMPage";
import { OrganizationsPage } from "../pages/OrganizationsPage";
import { S3Page } from "../pages/S3Page";
import { VPCPage } from "../pages/VPCPage";
import { SERVICE_CATALOG } from "../serviceCatalog";
import type { CapabilityManifest } from "../capabilities";
import type { SessionInfo } from "../api";

vi.mock("../api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api")>();
  return {
    ...actual,
    apiGet: vi.fn(async (url: string) => {
      const base = url.split("?")[0];
      if (base === "/api/console/vpc/overview") {
        return {
          vpcs: [{ id: "vpc-m6-1", cidr_block: "10.0.0.0/16", state: "available", tags: { Name: "M6VPC" } }],
          subnets: [],
          route_tables: [],
          internet_gateways: [],
          nat_gateways: [],
          elastic_ips: [],
          vpc_peerings: [],
          security_groups: [],
          network_acls: [],
          vpc_endpoints: [],
        };
      }
      if (base === "/api/console/ec2/instances") {
        return {
          instances: [{ id: "i-m6-1", instance_type: "t3.micro", state: "running", private_ip: "10.0.1.10", subnet_id: "subnet-1", tags: { Name: "M6Web" } }],
        };
      }
      if (base === "/api/console/ec2/volumes") {
        return { volumes: [], snapshots: [] };
      }
      if (base === "/api/console/iam/overview") {
        return {
          users: [],
          groups: [],
          roles: [{ arn: "arn:aws:iam::111111111111:role/M6Role", account_id: "111111111111", kind: "role", name: "M6Role" }],
          instance_profiles: [],
          policies: [],
        };
      }
      if (base === "/api/console/kms/keys") {
        return { Keys: [] };
      }
      if (base === "/api/console/s3/buckets") {
        const names = ["alpha-logs", "beta-data", "alpha-archive", ...Array.from({ length: 12 }, (_, i) => `z-bucket-${i}`)];
        const xml = `<ListAllMyBucketsResult><Buckets>${names.map((n) => `<Bucket><Name>${n}</Name></Bucket>`).join("")}</Buckets></ListAllMyBucketsResult>`;
        return { xml };
      }
      return {};
    }),
    searchResources: vi.fn(async (q: string) => ({
      region: "us-east-1",
      items: q.includes("vpc")
        ? [
            {
              id: "vpc-live-99",
              name: "ProdVPC",
              service: "vpc",
              view: "vpcs",
              resource_type: "vpc",
              region: "us-east-1",
              detail: "10.0.0.0/16",
            },
          ]
        : [],
    })),
    fetchOrgsOverview: vi.fn(async () => ({
      organization: {
        Id: "o-m6",
        Arn: "arn:aws:organizations::111111111111:organization/o-m6",
        MasterAccountId: "111111111111",
        MasterAccountEmail: "mgmt@arena.local",
      },
      roots: [{ Id: "r-m6", Arn: "arn:root", Name: "Root" }],
      ous: [{ id: "ou-m6", arn: "arn:ou", name: "Workloads", parent_id: "r-m6" }],
      accounts: [{ id: "222222222222", arn: "arn:acct", name: "AppProd", email: "a@arena.local", status: "ACTIVE", parent_id: "ou-m6" }],
      policies: [{ PolicySummary: { Id: "p-DenyDel", Arn: "arn:pol", Name: "DenyDeleteVPC", Type: "SERVICE_CONTROL_POLICY", AwsManaged: false }, Content: "{}" }],
      attachments: [{ policy_id: "p-DenyDel", target_id: "ou-m6" }],
    })),
    fetchCTOverview: vi.fn(async () => ({
      landing_zone: { arn: "arn:lz", version: "3.3", status: "ACTIVE", root_id: "r-m6", security_ou_id: "ou-sec", sandbox_ou_id: "ou-sbx", core_accounts: [], regions: ["us-east-1"] },
      catalog: [{ identifier: "ctrl-1", name: "Disallow Root Access", behavior: "PREVENTIVE", severity: "HIGH", description: "d" }],
      enabled_controls: [],
      findings: [{ control_identifier: "ctrl-1", control_name: "Detect SSH", target_ou_id: "ou-sbx", account_id: "222222222222", resource_id: "sg-open", status: "NON_COMPLIANT", message: "open" }],
      ous: [{ Id: "ou-sbx", Arn: "arn:ou", Name: "Sandbox" }],
    })),
  };
});

const SESSION: SessionInfo = {
  session_id: "s-m6test",
  account_id: "111111111111",
  regions: ["us-east-1"],
  air_gapped: false,
  principal_arn: "arn:aws:iam::111111111111:role/ArenaAdmin",
  expires_at: "2026-12-20T00:00:00Z",
  cli_env: "",
};

const MANIFEST: CapabilityManifest = {
  version: 1,
  services: SERVICE_CATALOG.map((s) => ({
    id: s.id,
    display_name: s.name,
    protocol: "query",
    tier: "go-authoritative",
    operations: [],
  })),
};

describe("Milestone 6 Visual Polish, Icons, Live Search & View Routing", () => {
  afterEach(() => {
    setDefaultAwsRegion(undefined);
    vi.restoreAllMocks();
  });

  it("renders a real SVG ServiceIcon for every service in SERVICE_CATALOG", () => {
    const { container } = render(
      <div>
        {SERVICE_CATALOG.map((s) => (
          <ServiceIcon key={s.id} id={s.id} size="md" />
        ))}
      </div>,
    );
    expect(container.querySelectorAll("svg.aws-svc-icon").length).toBe(SERVICE_CATALOG.length);
  });

  it("renders real SVG ResourceIcons across core resource types", () => {
    const types = ["vpc", "subnet", "sg", "instance", "volume", "bucket", "key", "user", "role", "function", "alb", "table", "queue", "repository", "cluster", "account", "guardrail", "trail"];
    const { container } = render(
      <div>
        {types.map((t) => (
          <ResourceIcon key={t} type={t} />
        ))}
      </div>,
    );
    expect(container.querySelectorAll("svg.aws-res-icon").length).toBe(types.length);
  });

  it("uses SVG controls (no raw emoji) in AwsTopHeader and shows live search results", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { container } = render(
      <ConsoleProvider regions={["us-east-1"]}>
        <QueryClientProvider client={qc}>
          <AwsTopHeader
            session={SESSION}
            manifest={MANIFEST}
            onRoleChanged={() => {}}
            onOpenSwitchRole={() => {}}
            onOpenCloudShell={() => {}}
          />
        </QueryClientProvider>
      </ConsoleProvider>,
    );
    expect(container.textContent).not.toContain("🔔");
    expect(container.textContent).not.toContain("⚙");
    expect(container.textContent).not.toContain("⌕");

    const input = screen.getByLabelText("Search for services, features, and resources");
    fireEvent.focus(input);
    fireEvent.change(input, { target: { value: "vpc" } });
    await waitFor(() => {
      expect(screen.getByText("ProdVPC")).toBeInTheDocument();
      expect(screen.getByText(/vpc-live-99/)).toBeInTheDocument();
    });

    // Non-session regions must be rendered as disabled
    fireEvent.click(screen.getByLabelText("Region selector"));
    const oregonBtn = screen.getByText(/us-west-2/).closest("button");
    expect(oregonBtn).toBeDisabled();
    expect(oregonBtn).toHaveAttribute("aria-disabled", "true");
  });

  it("injects defaultAwsRegion into awsProxy payloads when req.region is omitted", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch").mockImplementation(async () => new Response("ok", { status: 200 }));
    setDefaultAwsRegion("us-west-2");
    await awsProxy({ service: "ec2", action: "DescribeVpcs", method: "POST", path: "/" });
    expect(fetchSpy).toHaveBeenCalledTimes(1);
    const body = JSON.parse(String(fetchSpy.mock.calls[0][1]?.body));
    expect(body.region).toBe("us-west-2");

    await awsProxy({ service: "ec2", action: "DescribeVpcs", region: "eu-west-1", method: "POST", path: "/" });
    const body2 = JSON.parse(String(fetchSpy.mock.calls[1][1]?.body));
    expect(body2.region).toBe("eu-west-1");

    // Global services must NOT receive defaultAwsRegion injection
    for (const svc of ["s3", "cloudfront", "iam"]) {
      await awsProxy({ service: svc, action: "List", method: "GET", path: "/" });
    }
    for (const idx of [2, 3, 4]) {
      const b = JSON.parse(String(fetchSpy.mock.calls[idx][1]?.body));
      expect(b.region).toBeUndefined();
    }
  });

  it("filters and paginates S3Page buckets consistently even from page 2", async () => {
    window.location.hash = "#s3/buckets";
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { container } = render(
      <ConsoleProvider regions={["us-east-1", "us-west-2"]}>
        <QueryClientProvider client={qc}>
          <S3Page />
        </QueryClientProvider>
      </ConsoleProvider>,
    );
    expect(await screen.findByText("alpha-logs")).toBeInTheDocument();
    // Move to page 2
    fireEvent.click(container.querySelector("button[aria-label='Next page']")!);
    await waitFor(() => expect(screen.queryByText("alpha-logs")).not.toBeInTheDocument());
    // Filtering from page 2 must reset to page 1 and display matching buckets
    const filterInput = screen.getByPlaceholderText("Find buckets by name");
    fireEvent.change(filterInput, { target: { value: "alpha" } });
    expect(await screen.findByText("alpha-logs")).toBeInTheDocument();
    expect(screen.getByText("alpha-archive")).toBeInTheDocument();
    expect(screen.getByText("(2/15)")).toBeInTheDocument();
  });

  it("renders ResourceLabel SVGs, TextFilter, and Pagination on VPCPage, EC2Page, and IAMPage", async () => {
    window.location.hash = "#vpc/vpcs";
    const qc1 = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const vpcRes = render(
      <ConsoleProvider regions={["us-east-1"]}>
        <QueryClientProvider client={qc1}>
          <VPCPage />
        </QueryClientProvider>
      </ConsoleProvider>,
    );
    expect(await screen.findByText("vpc-m6-1")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Find VPCs")).toBeInTheDocument();
    expect(vpcRes.container.querySelectorAll("svg.aws-res-icon").length).toBeGreaterThanOrEqual(1);
    expect(vpcRes.container.querySelector("button[aria-label='Next page']")).toBeInTheDocument();
    vpcRes.unmount();

    window.location.hash = "#ec2/instances";
    const qc2 = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const ec2Res = render(
      <ConsoleProvider regions={["us-east-1"]}>
        <QueryClientProvider client={qc2}>
          <EC2Page onConnect={() => {}} />
        </QueryClientProvider>
      </ConsoleProvider>,
    );
    expect(await screen.findByText("i-m6-1")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Find instances")).toBeInTheDocument();
    expect(ec2Res.container.querySelectorAll("svg.aws-res-icon").length).toBeGreaterThanOrEqual(1);
    expect(ec2Res.container.querySelector("button[aria-label='Next page']")).toBeInTheDocument();
    ec2Res.unmount();

    window.location.hash = "#iam/roles";
    const qc3 = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const iamRes = render(
      <ConsoleProvider regions={["us-east-1"]}>
        <QueryClientProvider client={qc3}>
          <IAMPage />
        </QueryClientProvider>
      </ConsoleProvider>,
    );
    expect(await screen.findByText("M6Role")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Find roles")).toBeInTheDocument();
    expect(iamRes.container.querySelectorAll("svg.aws-res-icon").length).toBeGreaterThanOrEqual(1);
    expect(iamRes.container.querySelector("button[aria-label='Next page']")).toBeInTheDocument();
    iamRes.unmount();
  });

  it("routes OrganizationsPage between accounts and policies views", async () => {
    window.location.hash = "#organizations/policies";
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <ConsoleProvider regions={["us-east-1"]}>
        <QueryClientProvider client={qc}>
          <OrganizationsPage />
        </QueryClientProvider>
      </ConsoleProvider>,
    );
    expect(await screen.findByText("DenyDeleteVPC")).toBeInTheDocument();
    expect(screen.queryByText("AppProd")).not.toBeInTheDocument();
  });

  it("routes ControlTowerPage between controls and findings views", async () => {
    window.location.hash = "#controltower/findings";
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <ConsoleProvider regions={["us-east-1"]}>
        <QueryClientProvider client={qc}>
          <ControlTowerPage />
        </QueryClientProvider>
      </ConsoleProvider>,
    );
    expect(await screen.findByText("sg-open")).toBeInTheDocument();
    expect(screen.queryByText("Disallow Root Access")).not.toBeInTheDocument();
  });

  it("filters and paginates collections cleanly via useResourceCollection", () => {
    const items = Array.from({ length: 25 }, (_, i) => ({ name: `res-${i + 1}` }));
    const { result } = renderHook(() =>
      useResourceCollection({ items, filterText: (x) => x.name, initialPageSize: 10 }),
    );
    expect(result.current.pageItems.length).toBe(10);
    expect(result.current.pagesCount).toBe(3);

    act(() => result.current.setCurrentPageIndex(3));
    expect(result.current.pageItems.length).toBe(5);

    act(() => result.current.setFilteringText("res-2"));
    expect(result.current.currentPageIndex).toBe(1);
    expect(result.current.filteredItems.length).toBe(7); // res-2, res-20..25
  });
});
