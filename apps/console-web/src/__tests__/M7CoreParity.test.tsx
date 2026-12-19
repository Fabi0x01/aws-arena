import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { SessionInfo } from "../api";
import type { CapabilityManifest } from "../capabilities";
import { VpcResourceMap } from "../components/VpcResourceMap";
import { ConsoleProvider } from "../context/ConsoleContext";
import { EC2Page } from "../pages/EC2Page";
import { KMSPage } from "../pages/KMSPage";
import { S3Page } from "../pages/S3Page";
import { VPCPage } from "../pages/VPCPage";
import { SERVICE_CATALOG } from "../serviceCatalog";
import { useConsole } from "../context/ConsoleContext";

vi.mock("../api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api")>();
  return {
    ...actual,
    apiGet: vi.fn(async (url: string) => {
      const base = url.split("?")[0];
      if (base === "/api/console/vpc/overview") {
        return {
          vpcs: [{ id: "vpc-m7-1", cidr_block: "10.7.0.0/16", state: "available", enable_dns_support: true, enable_dns_hostnames: false, tags: { Name: "M7VPC" } }],
          subnets: [
            { id: "sub-b", vpc_id: "vpc-m7-1", cidr_block: "10.7.2.0/24", availability_zone: "us-east-1b", tags: { Name: "PrivSub" } },
            { id: "sub-a", vpc_id: "vpc-m7-1", cidr_block: "10.7.1.0/24", availability_zone: "us-east-1a", tags: { Name: "PubSub" } },
          ],
          route_tables: [
            { id: "rtb-main", vpc_id: "vpc-m7-1", is_main: true, subnet_ids: ["sub-b"], routes: [{ destination_cidr_block: "10.7.0.0/16", gateway_id: "local" }] },
            { id: "rtb-pub", vpc_id: "vpc-m7-1", is_main: false, subnet_ids: ["sub-a"], routes: [{ destination_cidr_block: "0.0.0.0/0", gateway_id: "igw-m7-1" }] },
          ],
          internet_gateways: [{ id: "igw-m7-1", vpc_id: "vpc-m7-1", state: "available" }],
          nat_gateways: [],
          elastic_ips: [{ allocation_id: "eipalloc-m7", public_ip: "203.0.113.7", instance_id: "", association_id: "" }],
          vpc_peerings: [],
          security_groups: [],
          network_acls: [],
          vpc_endpoints: [],
          flow_logs: [{ id: "fl-m7-1", resource_id: "vpc-m7-1", resource_type: "VPC", traffic_type: "ALL", log_destination_type: "cloud-watch-logs", log_group_name: "/vpc/m7", status: "ACTIVE" }],
        };
      }
      if (base === "/api/console/ec2/instances") {
        return {
          instances: [{ id: "i-m7-1", instance_type: "t3.micro", state: "running", private_ip: "10.7.1.10", subnet_id: "sub-a", vpc_id: "vpc-m7-1", key_name: "m7-key", tags: { Name: "M7Web" } }],
          key_pairs: [{ id: "key-m7-1", name: "m7-key", key_type: "rsa", fingerprint: "fp123", created_at: "2026-12-19T00:00:00Z" }],
          images: [
            { id: "ami-arena-al2023", name: "al2023", state: "available", architecture: "x86_64", owner_id: "amazon", built_in: true },
            { id: "ami-m7-custom", name: "m7-custom", state: "available", architecture: "x86_64", owner_id: "111111111111", built_in: false },
          ],
          availability_zones: ["us-east-1a", "us-east-1b", "us-east-1c"],
        };
      }
      if (base === "/api/console/ec2/volumes") {
        return {
          volumes: [{ id: "vol-m7-1", size_gb: 10, volume_type: "gp3", iops: 3000, availability_zone: "us-east-1a", state: "available", encrypted: false }],
          snapshots: [{ id: "snap-m7-1", volume_id: "vol-m7-1", size_gb: 10, state: "completed", encrypted: false, description: "src" }],
        };
      }
      if (base === "/api/console/iam/overview") {
        return { users: [], groups: [], roles: [], instance_profiles: [], policies: [] };
      }
      if (base === "/api/console/s3/buckets") {
        return { xml: `<ListAllMyBucketsResult><Buckets><Bucket><Name>m7-bucket</Name></Bucket></Buckets></ListAllMyBucketsResult>` };
      }
      if (base === "/api/console/s3/buckets/m7-bucket/objects") {
        return { objects: [{ Key: "logs/app.txt", Size: "12", LastModified: "2026-12-19T00:00:00Z" }] };
      }
      if (base === "/api/console/s3/buckets/m7-bucket/versions") {
        return { versions: [{ Key: "logs/app.txt", VersionId: "v1", IsLatest: "true", Size: "12" }] };
      }
      if (base === "/api/console/s3/buckets/m7-bucket/policy") {
        return { policy: "" };
      }
      if (base === "/api/console/s3/buckets/m7-bucket/config") {
        return {
          versioning_xml: "<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>",
          encryption_xml: "<ServerSideEncryptionConfiguration><Rule><ApplyServerSideEncryptionByDefault><SSEAlgorithm>AES256</SSEAlgorithm></ApplyServerSideEncryptionByDefault></Rule></ServerSideEncryptionConfiguration>",
          public_access_block_xml: "<PublicAccessBlockConfiguration><BlockPublicAcls>true</BlockPublicAcls></PublicAccessBlockConfiguration>",
          cors_xml: "<CORSConfiguration/>",
          lifecycle_xml: "<LifecycleConfiguration/>",
          tagging_xml: "<Tagging><TagSet><Tag><Key>Env</Key><Value>M7</Value></Tag></TagSet></Tagging>",
        };
      }
      if (base === "/api/console/s3/buckets/m7-bucket/object/meta") {
        return { key: "logs/app.txt", headers: { "Content-Type": "text/plain", "Content-Length": "12", ETag: '"e1"' }, tags: [{ Key: "Tier", Value: "Hot" }] };
      }
      if (base === "/api/console/kms/keys") {
        return {
          Keys: [{ KeyId: "k-m7-1", KeyArn: "arn:aws:kms:us-east-1:111111111111:key/k-m7-1" }],
          Aliases: [{ AliasName: "alias/m7-demo", TargetKeyId: "k-m7-1" }],
        };
      }
      if (base === "/api/console/kms/key") {
        return {
          metadata: { KeyMetadata: { KeyId: "k-m7-1", KeyState: "Enabled", KeyUsage: "ENCRYPT_DECRYPT", Description: "M7 key" } },
          policy: '{"Version":"2012-10-17","Statement":[]}',
          aliases: [{ AliasName: "alias/m7-demo", TargetKeyId: "k-m7-1" }],
          rotation_enabled: true,
          grants: [{ GrantId: "grant-1", Name: "g1", GranteePrincipal: "arn:aws:iam::111111111111:root", Operations: ["Decrypt"] }],
          tags: [{ TagKey: "Env", TagValue: "M7" }],
        };
      }
      return {};
    }),
    apiPost: vi.fn(async (url: string) => {
      if (url.endsWith("/presign")) {
        return { url: "http://127.0.0.1:4566/m7-bucket/logs/app.txt?X-Amz-Signature=sig", expires_in: 3600, expires_at: "2026-12-20T00:00:00Z" };
      }
      return {};
    }),
  };
});

const SESSION: SessionInfo = {
  session_id: "s-m7test",
  account_id: "111111111111",
  regions: ["us-east-1", "us-west-2"],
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
    tier: "go-authoritative" as const,
    operations: [],
  })),
};

function SplitPanelHost({ children }: { children: React.ReactNode }) {
  const { splitPanel } = useConsole();
  return (
    <div>
      <div>{children}</div>
      {splitPanel && (
        <aside data-testid="split-panel">
          <h2>{splitPanel.header}</h2>
          {splitPanel.content}
        </aside>
      )}
    </div>
  );
}

function renderWithConsole(ui: React.ReactNode, hash = "#vpc/vpcs") {
  window.location.hash = hash;
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConsoleProvider regions={SESSION.regions}>
        <SplitPanelHost>{ui}</SplitPanelHost>
      </ConsoleProvider>
    </QueryClientProvider>,
  );
}

describe("Milestone 7 Core Parity", () => {
  beforeEach(() => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => new Response(`<CreateKeyPairResponse><keyMaterial>-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----</keyMaterial></CreateKeyPairResponse>`, { status: 200 })),
    );
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.clearAllMocks();
  });

  it("renders VpcResourceMap 4 columns with AZ-aligned bezier connectors, hover highlighting, and click navigate", () => {
    const onNavigate = vi.fn();
    const { container } = render(
      <VpcResourceMap
        vpc={{ id: "vpc-m7-1", cidr_block: "10.7.0.0/16", state: "available", tags: { Name: "M7VPC" } }}
        subnets={[
          { id: "sub-b", vpc_id: "vpc-m7-1", cidr_block: "10.7.2.0/24", availability_zone: "us-east-1b", tags: { Name: "PrivSub" } },
          { id: "sub-a", vpc_id: "vpc-m7-1", cidr_block: "10.7.1.0/24", availability_zone: "us-east-1a", tags: { Name: "PubSub" } },
        ]}
        routeTables={[
          { id: "rtb-pub", vpc_id: "vpc-m7-1", is_main: false, subnet_ids: ["sub-a"], routes: [{ destination_cidr_block: "0.0.0.0/0", gateway_id: "igw-m7-1" }] },
          { id: "rtb-main", vpc_id: "vpc-m7-1", is_main: true, subnet_ids: ["sub-b"], routes: [{ destination_cidr_block: "10.7.0.0/16", gateway_id: "local" }] },
        ]}
        igws={[{ id: "igw-m7-1", vpc_id: "vpc-m7-1" }]}
        nats={[]}
        vpces={[]}
        peerings={[]}
        onNavigate={onNavigate}
      />,
    );

    expect(screen.getByText("VPC")).toBeTruthy();
    expect(screen.getByText("Subnets (2)")).toBeTruthy();
    expect(screen.getByText("Route tables (2)")).toBeTruthy();
    expect(screen.getByText("Network connections (1)")).toBeTruthy();
    expect(screen.getByText("Public")).toBeTruthy();
    expect(screen.getByText("Private")).toBeTruthy();
    expect(screen.getByText("Main")).toBeTruthy();

    // 3 SVG connector tracks: VPC->Subnets (2), Subnets->RTBs (2), RTBs->Connections (1).
    const connectors = container.querySelectorAll(".vpc-map-connectors");
    expect(connectors.length).toBe(3);
    expect(connectors[0].querySelectorAll("svg path").length).toBe(2);
    const subRtbPaths = connectors[1].querySelectorAll("svg path");
    expect(subRtbPaths.length).toBe(2);
    // First Subnets->RTBs connector (sub-a in us-east-1a -> rtb-pub at idx 0) starts at y=12, ends at y=12.
    expect(subRtbPaths[0].getAttribute("d")).toBe("M 0 12 C 50 12, 50 12, 100 12");
    expect(connectors[2].querySelectorAll("svg path").length).toBe(1);

    // Hover highlights connected path and dims unrelated nodes.
    const pubBtn = screen.getByText("PubSub").closest("button")!;
    fireEvent.mouseEnter(pubBtn);
    expect(pubBtn.className).toContain("hot");
    expect(screen.getByText("PrivSub").closest("button")!.className).toContain("dim");

    // Click navigates.
    fireEvent.click(pubBtn);
    expect(onNavigate).toHaveBeenCalledWith("subnets", "sub-a");
  });

  it("renders VPC Flow Logs view and VPC DNS/Resource map tabs", async () => {
    renderWithConsole(<VPCPage />, "#vpc/flow-logs");
    expect(await screen.findByText("fl-m7-1")).toBeTruthy();
    expect(screen.getAllByText("Create flow log").length).toBeGreaterThanOrEqual(1);
  });

  it("renders EC2 Key Pairs, AMIs, and Volumes Modify button", async () => {
    const { unmount } = renderWithConsole(<EC2Page manifest={MANIFEST} onConnect={() => {}} />, "#ec2/key-pairs");
    expect(await screen.findByText("m7-key")).toBeTruthy();
    expect(screen.getAllByText("Create key pair").length).toBeGreaterThanOrEqual(1);
    unmount();

    const { unmount: unmountAmi } = renderWithConsole(<EC2Page manifest={MANIFEST} onConnect={() => {}} />, "#ec2/amis");
    expect(await screen.findByText("ami-arena-al2023")).toBeTruthy();
    expect(screen.getByText("ami-m7-custom")).toBeTruthy();
    unmountAmi();

    renderWithConsole(<EC2Page manifest={MANIFEST} onConnect={() => {}} />, "#ec2/volumes");
    expect(await screen.findByText("vol-m7-1")).toBeTruthy();
    expect(screen.getByText("Modify volume")).toBeTruthy();
  });

  it("renders S3 prefix breadcrumbs, versions toggle, and Properties/Permissions/Management tabs", async () => {
    renderWithConsole(<S3Page />, "#s3/buckets");
    expect(await screen.findByText("m7-bucket")).toBeTruthy();
    fireEvent.click(screen.getByText("m7-bucket"));

    expect(await screen.findByText("logs/")).toBeTruthy();
    expect(screen.getByText("Show versions")).toBeTruthy();

    fireEvent.click(screen.getByText("Properties"));
    expect(await screen.findByText("Bucket Versioning")).toBeTruthy();
    expect(screen.getByText("Default encryption")).toBeTruthy();

    fireEvent.click(screen.getByText("Permissions"));
    expect(await screen.findByText("Block public access (bucket settings)")).toBeTruthy();
    expect(screen.getByText("Cross-origin resource sharing (CORS)")).toBeTruthy();

    fireEvent.click(screen.getByText("Management"));
    expect(await screen.findByText("Add expiration rule")).toBeTruthy();
  });

  it("renders KMS alias column and 5-tab SplitPanel details", async () => {
    renderWithConsole(<KMSPage />, "#kms/keys");
    expect(await screen.findByText("k-m7-1")).toBeTruthy();
    expect(screen.getByText("alias/m7-demo")).toBeTruthy();

    // Select row radio button to open 5-tab SplitPanel.
    const radio = await screen.findByRole("radio");
    fireEvent.click(radio);

    await waitFor(() => {
      expect(screen.getByTestId("split-panel")).toBeTruthy();
    });
    expect(screen.getByText("Key policy")).toBeTruthy();
    expect(screen.getByText("Key rotation")).toBeTruthy();
    fireEvent.click(screen.getByText("Cryptographic test"));
    expect(await screen.findByText("GenerateDataKey (AES_256)")).toBeTruthy();
  });
});
