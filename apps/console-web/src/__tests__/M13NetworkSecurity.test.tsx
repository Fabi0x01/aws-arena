import { describe, expect, it, vi, beforeEach, afterEach } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ConsoleProvider, useConsole } from "../context/ConsoleContext";
import { Route53Page } from "../pages/Route53Page";
import { ACMPage } from "../pages/ACMPage";
import { WAFv2Page } from "../pages/WAFv2Page";
import { AutoScalingPage } from "../pages/AutoScalingPage";
import { TransitGatewayPage } from "../pages/TransitGatewayPage";

function SplitPanelHost() {
  const { splitPanel } = useConsole();
  return <div data-testid="split-panel">{splitPanel?.content}</div>;
}

function wrap(ui: React.ReactElement, hash: string) {
  window.location.hash = hash;
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConsoleProvider regions={["us-east-1", "us-west-2"]}>
        {ui}
        <SplitPanelHost />
      </ConsoleProvider>
    </QueryClientProvider>,
  );
}

describe("M13 DNS, Certificates, WAF, Auto Scaling & Transit Gateway", () => {
  let fetchMock: ReturnType<typeof vi.fn>;

  afterEach(() => cleanup());
  beforeEach(() => {
    vi.restoreAllMocks();
    fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
      const json = (data: unknown) => ({
        ok: true,
        status: 200,
        headers: new Headers({ "Content-Type": "application/json" }),
        json: async () => data,
        text: async () => JSON.stringify(data),
      });
      if (url.includes("/api/console/vpc/overview")) {
        return json({
          vpcs: [{ id: "vpc-1", cidr_block: "10.70.0.0/16", state: "available" }],
          subnets: [{ id: "subnet-1", vpc_id: "vpc-1", cidr_block: "10.70.1.0/24", availability_zone: "us-east-1a" }],
          route_tables: [],
          internet_gateways: [],
          nat_gateways: [],
          elastic_ips: [],
          vpc_peerings: [],
          security_groups: [{ id: "sg-1", vpc_id: "vpc-1", name: "default", description: "default" }],
          network_acls: [],
          vpc_endpoints: [],
        });
      }
      if (url.includes("/api/console/route53/overview")) {
        return json({
          hosted_zones: [
            { id: "ZPRIV1", name: "arena.internal.", privateZone: true, recordCount: 3, comment: "private" },
            { id: "ZPUB1", name: "arena.example.com.", privateZone: false, recordCount: 2, comment: "public" },
          ],
          health_checks: [
            { id: "hc-1", type: "HTTP", fqdn: "api.arena.example.com", port: 80, resourcePath: "/health", requestInterval: 30, failureThreshold: 3 },
          ],
          errors: {},
        });
      }
      if (url.includes("/api/console/route53/records")) {
        return json({
          zone: { id: "ZPRIV1", name: "arena.internal.", privateZone: true, recordCount: 3 },
          vpcs: [{ vpcId: "vpc-1", vpcRegion: "us-east-1" }],
          name_servers: [],
          records: [
            { name: "arena.internal.", type: "NS", ttl: 172800, values: ["ns-101.awsdns-12.com."] },
            { name: "api.arena.internal.", type: "A", ttl: 300, values: ["10.70.1.55"] },
          ],
          errors: {},
        });
      }
      if (url.includes("/api/console/acm/overview")) {
        return json({
          certificates: [
            {
              CertificateArn: "arn:aws:acm:us-east-1:111111111111:certificate/cert-1",
              DomainName: "app.arena.example.com",
              Status: "PENDING_VALIDATION",
              Type: "AMAZON_ISSUED",
              DomainValidationOptions: [
                {
                  DomainName: "app.arena.example.com",
                  ValidationStatus: "PENDING_VALIDATION",
                  ValidationMethod: "DNS",
                  ResourceRecord: { Name: "_abc.app.arena.example.com.", Type: "CNAME", Value: "_xyz.acm-validations.aws." },
                },
              ],
            },
          ],
          errors: {},
        });
      }
      if (url.includes("/api/console/acm/validate-route53")) {
        return json({
          Certificate: {
            CertificateArn: "arn:aws:acm:us-east-1:111111111111:certificate/cert-1",
            DomainName: "app.arena.example.com",
            Status: "ISSUED",
          },
        });
      }
      if (url.includes("/api/console/elbv2/overview")) {
        return json({
          load_balancers: [
            { arn: "arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/app/web/1", name: "web", type: "application", scheme: "internet-facing", vpc_id: "vpc-1", state: "active", dns_name: "web.elb.local" },
          ],
          target_groups: [
            { arn: "arn:aws:elasticloadbalancing:us-east-1:111111111111:targetgroup/tg1/1", name: "tg1", protocol: "HTTP", port: 80, vpc_id: "vpc-1" },
          ],
          listeners: [],
          rules: [],
        });
      }
      if (url.includes("/api/console/wafv2/overview")) {
        return json({
          web_acls: [
            {
              summary: { Name: "edge-acl", Id: "acl-1", ARN: "arn:aws:wafv2:us-east-1:111111111111:regional/webacl/edge-acl/acl-1", LockToken: "tok-1" },
              resourceArns: ["arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/app/web/1"],
            },
          ],
          ip_sets: [
            { Name: "blocked-ips", Id: "ip-1", ARN: "arn:aws:wafv2:us-east-1:111111111111:regional/ipset/blocked-ips/ip-1", IPAddressVersion: "IPV4", Addresses: ["203.0.113.0/24"], LockToken: "tok-2" },
          ],
          errors: {},
        });
      }
      if (url.includes("/api/console/autoscaling/overview")) {
        return json({
          launch_templates: [{ id: "lt-1", name: "web-lt", defaultVersion: 1, latestVersion: 2, createdAt: "2026-12-19T23:00:00Z" }],
          groups: [
            {
              name: "web-asg",
              arn: "arn:aws:autoscaling:us-east-1:111111111111:autoScalingGroup:asg-1:autoScalingGroupName/web-asg",
              minSize: 1,
              maxSize: 3,
              desiredCapacity: 1,
              subnets: "subnet-1",
              healthCheckType: "EC2",
              launchTemplateId: "lt-1",
              launchTemplateName: "web-lt",
              launchTemplateVersion: "$Latest",
              targetGroupArns: [],
              instances: [{ instanceId: "i-abcd1234", instanceType: "t3.micro", lifecycleState: "InService", healthStatus: "Healthy" }],
            },
          ],
          policies: [{ groupName: "web-asg", policyName: "scale-out-1", policyType: "SimpleScaling", adjustmentType: "ChangeInCapacity", scalingAdjustment: 1 }],
          activities: [{ activityId: "act-1", groupName: "web-asg", description: "Launching a new EC2 instance: i-abcd1234", statusCode: "Successful", startTime: "2026-12-19T23:01:00Z" }],
          errors: {},
        });
      }
      if (url.includes("/api/console/tgw/overview")) {
        return json({
          transit_gateways: [{ id: "tgw-1", state: "available", amazonSideAsn: 64512, defaultRouteTableId: "tgw-rtb-1", description: "core-hub" }],
          attachments: [{ id: "tgw-attach-1", transitGatewayId: "tgw-1", vpcId: "vpc-1", state: "available", subnetIds: ["subnet-1"] }],
          route_tables: [
            {
              id: "tgw-rtb-1",
              transitGatewayId: "tgw-1",
              state: "available",
              defaultAssociation: true,
              defaultPropagation: true,
              routes: [
                { cidr: "10.71.0.0/16", type: "propagated", state: "active", attachmentId: "tgw-attach-1", vpcId: "vpc-1" },
                { cidr: "10.72.0.0/16", type: "static", state: "blackhole" },
              ],
            },
          ],
          errors: {},
        });
      }
      if (url.includes("/api/console/proxy")) {
        const body = init?.body ? JSON.parse(String(init.body)) : {};
        if (body.action === "ExecutePolicy") {
          return {
            ok: true,
            status: 200,
            headers: new Headers({ "Content-Type": "text/xml" }),
            json: async () => ({}),
            text: async () => "<ExecutePolicyResponse/>",
          };
        }
        return json({});
      }
      return json({});
    });
    vi.stubGlobal("fetch", fetchMock);
  });

  it("renders Route 53 private hosted zone SplitPanel with records and VPCs, plus health checks", async () => {
    const r1 = wrap(<Route53Page />, "#route53/hosted-zones");
    await waitFor(() => expect(screen.getByText("arena.internal.")).toBeTruthy());
    expect(screen.getByText("Private")).toBeTruthy();
    fireEvent.click(screen.getByText("arena.internal."));
    await waitFor(() => expect(screen.getByText("api.arena.internal.")).toBeTruthy());
    expect(screen.getByText("10.70.1.55")).toBeTruthy();
    fireEvent.click(screen.getByText("Associated VPCs (1)"));
    await waitFor(() => expect(screen.getByText("vpc-1")).toBeTruthy());
    expect(window.location.hash).toBe("#route53/hosted-zones");
    r1.unmount();

    wrap(<Route53Page />, "#route53/health-checks");
    await waitFor(() => expect(screen.getByText("hc-1")).toBeTruthy());
    expect(screen.getByText("api.arena.example.com:80/health")).toBeTruthy();
  });

  it("renders ACM certificates and executes 1-click Route 53 validation", async () => {
    wrap(<ACMPage />, "#acm/certificates");
    await waitFor(() => expect(screen.getAllByText("app.arena.example.com").length).toBeGreaterThan(0));
    fireEvent.click(screen.getAllByText("app.arena.example.com")[0]);
    await waitFor(() => expect(screen.getByText("_abc.app.arena.example.com.")).toBeTruthy());
    fireEvent.click(screen.getByText("Create records in Route 53"));
    await waitFor(() => {
      const call = fetchMock.mock.calls.find(([u]) => String(u).includes("/api/console/acm/validate-route53"));
      expect(call).toBeTruthy();
      expect(String(call?.[1]?.body)).toContain("cert-1");
    });
  });

  it("renders WAFv2 Web ACL associated ALB and IP sets", async () => {
    const r1 = wrap(<WAFv2Page />, "#wafv2/web-acls");
    await waitFor(() => expect(screen.getByText("edge-acl")).toBeTruthy());
    fireEvent.click(screen.getByText("edge-acl"));
    await waitFor(() => expect(screen.getByText(/loadbalancer\/app\/web\/1/)).toBeTruthy());
    r1.unmount();

    wrap(<WAFv2Page />, "#wafv2/ip-sets");
    await waitFor(() => expect(screen.getByText("blocked-ips")).toBeTruthy());
    expect(screen.getByText("203.0.113.0/24")).toBeTruthy();
  });

  it("renders Auto Scaling groups, executes scaling policy, and lists launch templates", async () => {
    const r1 = wrap(<AutoScalingPage />, "#autoscaling/groups");
    await waitFor(() => expect(screen.getByText("web-asg")).toBeTruthy());
    fireEvent.click(screen.getByText("web-asg"));
    await waitFor(() => expect(screen.getByText("i-abcd1234")).toBeTruthy());
    fireEvent.click(screen.getByText("Scaling policies (1)"));
    await waitFor(() => expect(screen.getByText("scale-out-1")).toBeTruthy());
    fireEvent.click(screen.getByText("Execute policy"));
    await waitFor(() => {
      const call = fetchMock.mock.calls.find(([u, init]) =>
        String(u).includes("/api/console/proxy") && String(init?.body || "").includes("ExecutePolicy"),
      );
      expect(call).toBeTruthy();
    });
    r1.unmount();

    wrap(<AutoScalingPage />, "#autoscaling/launch-templates");
    await waitFor(() => expect(screen.getByText("web-lt")).toBeTruthy());
    expect(screen.getByText("lt-1")).toBeTruthy();
  });

  it("renders Transit Gateway gateways, attachments, and route table with blackhole badge", async () => {
    const r1 = wrap(<TransitGatewayPage />, "#transitgateway/gateways");
    await waitFor(() => expect(screen.getByText("tgw-1")).toBeTruthy());
    expect(screen.getByText("core-hub")).toBeTruthy();
    r1.unmount();

    const r2 = wrap(<TransitGatewayPage />, "#transitgateway/attachments");
    await waitFor(() => expect(screen.getByText("tgw-attach-1")).toBeTruthy());
    r2.unmount();

    wrap(<TransitGatewayPage />, "#transitgateway/route-tables");
    await waitFor(() => expect(screen.getByText("tgw-rtb-1")).toBeTruthy());
    fireEvent.click(screen.getByText("tgw-rtb-1"));
    await waitFor(() => expect(screen.getByText("10.72.0.0/16")).toBeTruthy());
    expect(screen.getByText("blackhole")).toBeTruthy();
    expect(screen.getByText("10.71.0.0/16")).toBeTruthy();
  });
});
