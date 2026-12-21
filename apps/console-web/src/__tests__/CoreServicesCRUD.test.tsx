import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider } from "../context/ConsoleContext";
import { IAMPage } from "../pages/IAMPage";
import { VPCPage } from "../pages/VPCPage";
import { EC2Page } from "../pages/EC2Page";
import { S3Page } from "../pages/S3Page";
import { KMSPage } from "../pages/KMSPage";

vi.mock("../api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api")>();
  return {
    ...actual,
    apiGet: vi.fn(async (url: string) => {
      const path = url.split("?")[0];
      if (path === "/api/console/iam/overview") {
        return {
          users: [{ arn: "arn:aws:iam::111111111111:user/alice", account_id: "111111111111", kind: "user", name: "alice" }],
          groups: [],
          roles: [{ arn: "arn:aws:iam::111111111111:role/AppRole", account_id: "111111111111", kind: "role", name: "AppRole" }],
          instance_profiles: [],
          policies: [],
        };
      }
      if (path === "/api/console/vpc/overview") {
        return {
          vpcs: [{ id: "vpc-123", cidr_block: "10.0.0.0/16", state: "available" }],
          subnets: [{ id: "subnet-123", vpc_id: "vpc-123", cidr_block: "10.0.1.0/24", availability_zone: "us-east-1a" }],
          route_tables: [],
          internet_gateways: [],
          nat_gateways: [],
          elastic_ips: [],
          vpc_peerings: [],
          security_groups: [{ id: "sg-123", vpc_id: "vpc-123", name: "web-sg", description: "web", ingress: [], egress: [] }],
          network_acls: [],
          vpc_endpoints: [{ id: "vpce-123", vpc_id: "vpc-123", service_name: "com.amazonaws.us-east-1.s3", type: "Gateway", state: "available" }],
        };
      }
      if (path === "/api/console/ec2/instances") {
        return { instances: [{ id: "i-abc", instance_type: "t3.micro", state: "running", private_ip: "10.0.1.10", subnet_id: "subnet-123" }] };
      }
      if (path === "/api/console/ec2/volumes") return { volumes: [], snapshots: [] };
      if (path === "/api/console/s3/buckets") return { xml: "<ListAllMyBucketsResult><Buckets><Bucket><Name>arena-data</Name></Bucket></Buckets></ListAllMyBucketsResult>" };
      if (url.includes("/objects")) return { objects: [{ Key: "hello.txt", Size: "5", LastModified: "2026-12-19" }] };
      if (url.includes("/policy")) return { policy: null };
      if (path === "/api/console/kms/keys") return { Keys: [{ KeyId: "key-1", KeyArn: "arn:aws:kms:us-east-1:111111111111:key/key-1" }] };
      return {};
    }),
  };
});

function wrap(ui: React.ReactElement, hash: string) {
  window.location.hash = hash;
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConsoleProvider regions={["us-east-1"]}>{ui}</ConsoleProvider>
    </QueryClientProvider>,
  );
}

describe("Core M1/M2 Service Consoles", () => {
  beforeEach(() => {
    window.localStorage.clear();
  });

  it("renders IAM Policy Simulator view", async () => {
    wrap(<IAMPage />, "#iam/simulator");
    expect(await screen.findByRole("heading", { name: /IAM Policy Simulator/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Run Simulation/i })).toBeInTheDocument();
  });

  it("renders VPC Endpoints list and Security Groups panel", async () => {
    wrap(<VPCPage />, "#vpc/endpoints");
    expect(await screen.findByText("vpce-123")).toBeInTheDocument();
    expect(screen.getByText("com.amazonaws.us-east-1.s3")).toBeInTheDocument();
  });

  it("does not crash when selecting a Security Group with null ingress/egress arrays", async () => {
    const api = await import("../api");
    vi.mocked(api.apiGet).mockResolvedValueOnce({
      vpcs: [{ id: "vpc-null", cidr_block: "10.0.0.0/16", state: "available" }],
      subnets: [],
      route_tables: [],
      internet_gateways: [],
      nat_gateways: [],
      elastic_ips: [],
      vpc_peerings: [],
      security_groups: [{ id: "sg-null", vpc_id: "vpc-null", name: "default", description: "default", ingress: null, egress: null }],
      network_acls: [],
      vpc_endpoints: [],
    });
    wrap(<VPCPage />, "#vpc/security-groups");
    fireEvent.click(await screen.findByText("sg-null"));
    expect((await screen.findAllByText("default")).length).toBeGreaterThan(0);
  });

  it("renders EC2 Launch Instance single-page view", async () => {
    wrap(<EC2Page onConnect={() => {}} />, "#ec2/launch");
    expect(await screen.findByRole("heading", { name: /Launch an instance/i })).toBeInTheDocument();
    expect(screen.getByTestId("ec2-launch-summary")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Launch instance/i })).toBeInTheDocument();
  });

  it("renders S3 Buckets and opens Bucket Detail Objects/Permissions tabs", async () => {
    wrap(<S3Page />, "#s3/buckets");
    expect(await screen.findByText("arena-data")).toBeInTheDocument();
    fireEvent.click(screen.getByText("arena-data"));
    expect(await screen.findByText("hello.txt")).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /Permissions/i })).toBeInTheDocument();
  });

  it("renders KMS Customer managed keys", async () => {
    wrap(<KMSPage />, "#kms/keys");
    expect(await screen.findByText("key-1")).toBeInTheDocument();
  });
});
