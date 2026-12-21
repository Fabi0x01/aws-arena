import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider } from "../context/ConsoleContext";
import { EKSPage } from "../pages/EKSPage";
import { LambdaPage } from "../pages/LambdaPage";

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
  return new Response(JSON.stringify(data), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

describe("M32 EKS 5-Step Wizard, Sidebar Views & Lambda Native IDE + Create Page", () => {
  let proxyCalls: Array<{ service?: string; action?: string; path?: string; method?: string; body?: string }>;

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
        if (url.includes("/api/console/iam/overview")) {
          return jsonResp({
            roles: [{ arn: "arn:aws:iam::111111111111:role/EksClusterRole", name: "EksClusterRole" }],
          });
        }
        if (url.includes("/api/console/vpc/overview")) {
          return jsonResp({
            vpcs: [{ id: "vpc-1", cidr_block: "10.0.0.0/16", state: "available" }],
            subnets: [{ id: "sub-1", vpc_id: "vpc-1", cidr_block: "10.0.1.0/24", availability_zone: "us-east-1a" }],
            security_groups: [{ id: "sg-1", vpc_id: "vpc-1", name: "default", description: "default" }],
          });
        }
        if (url.includes("/api/console/eks/overview")) {
          return jsonResp({
            clusters: [
              {
                name: "prod-eks",
                arn: "arn:aws:eks:us-east-1:111111111111:cluster/prod-eks",
                version: "1.32",
                endpoint: "https://eks.local:6443",
                roleArn: "arn:aws:iam::111111111111:role/EksClusterRole",
                status: "ACTIVE",
                resourcesVpcConfig: { endpointPublicAccess: true, endpointPrivateAccess: true, subnetIds: ["sub-1"] },
              },
            ],
            nodegroups: [{ nodegroupName: "ng-main", clusterName: "prod-eks", version: "1.32", status: "ACTIVE", scalingConfig: { minSize: 1, desiredSize: 2, maxSize: 4 } }],
            addons: [{ addonName: "coredns", clusterName: "prod-eks", addonVersion: "v1.11.3", status: "ACTIVE" }],
            access_entries: [{ clusterName: "prod-eks", principalArn: "arn:aws:iam::111111111111:role/Dev", username: "dev" }],
            policies: [],
          });
        }
        if (url.includes("/api/console/lambda/functions/hello-fn/detail")) {
          return jsonResp({
            detail: {
              Configuration: {
                FunctionName: "hello-fn",
                FunctionArn: "arn:aws:lambda:us-east-1:111111111111:function:hello-fn",
                Runtime: "python3.12",
                Handler: "index.handler",
                Role: "arn:aws:iam::111111111111:role/EksClusterRole",
                Timeout: 10,
                MemorySize: 256,
                Layers: [{ Arn: "arn:aws:lambda:us-east-1:111111111111:layer:utils:1", CodeSize: 512 }],
              },
            },
            code_files: {
              "index.py": "def handler(event, context):\n    return {'ok': True}\n",
              "helper.py": "def add(a, b):\n    return a + b\n",
            },
            versions: [],
            aliases: [],
            tags: { env: "dev" },
          });
        }
        if (url.includes("/api/console/lambda/functions/hello-fn/invoke")) {
          return jsonResp({
            status_code: 200,
            payload: '{"ok":true}',
            function_error: "",
            log_result: "START RequestId: ide-test-1\nEND RequestId: ide-test-1",
          });
        }
        if (url.includes("/api/console/lambda/functions") && init?.method === "POST") {
          return jsonResp({ FunctionName: "created-fn", State: "Active" });
        }
        if (url.includes("/api/console/lambda/functions")) {
          return jsonResp({
            functions: [
              {
                FunctionName: "hello-fn",
                FunctionArn: "arn:aws:lambda:us-east-1:111111111111:function:hello-fn",
                Runtime: "python3.12",
                Handler: "index.handler",
                Timeout: 10,
                MemorySize: 256,
                State: "Active",
              },
            ],
            event_sources: [],
          });
        }
        if (url.includes("/api/console/lambda/layers")) return jsonResp({ layers: [] });
        if (url.includes("/api/console/logs/streams")) return jsonResp({ logStreams: [] });
        if (url.includes("/api/console/cloudwatch/metric-stats")) return jsonResp({ datapoints: [] });
        if (url.includes("/api/console/proxy")) {
          const req = JSON.parse(bodyText || "{}");
          proxyCalls.push(req);
          return jsonResp({});
        }
        return jsonResp({});
      }),
    );
  });

  it("EKSPage opens full 5-step Create cluster Wizard and submits CreateCluster", async () => {
    wrap(<EKSPage />, "#eks/clusters");
    expect(await screen.findByText("prod-eks")).toBeInTheDocument();

    fireEvent.click(screen.getAllByRole("button", { name: "Create cluster" })[0]);
    // Step 1
    expect(await screen.findByText("Quick configuration (Recommended)")).toBeInTheDocument();
    expect(screen.getByText("Custom configuration")).toBeInTheDocument();
    fireEvent.change(screen.getByPlaceholderText("demo-eks"), { target: { value: "wizard-eks" } });
    fireEvent.click(screen.getByRole("button", { name: "Next" }));

    // Step 2: Networking
    expect(await screen.findByText("Cluster endpoint access")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Next" }));

    // Step 3: Observability
    expect(await screen.findByText("Control plane logging")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Next" }));

    // Step 4: Add-ons
    expect(await screen.findByText("Amazon EKS add-ons")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Next" }));

    // Step 5: Review and create
    expect(await screen.findByText("Step 1: Configure cluster")).toBeInTheDocument();
    expect(screen.getByText("wizard-eks")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Create" }));

    await waitFor(() =>
      expect(proxyCalls.some((c) => c.service === "eks" && c.action === "CreateCluster")).toBe(true),
    );
  });

  it("EKSPage renders Overview, Node groups, Add-ons, and Access entries sidebar views", async () => {
    const r1 = wrap(<EKSPage />, "#eks/overview");
    expect(await screen.findByText("Amazon EKS Overview")).toBeInTheDocument();
    expect(screen.getByText("Resource summary")).toBeInTheDocument();
    r1.unmount();

    const r2 = wrap(<EKSPage />, "#eks/nodegroups");
    expect(await screen.findByText("ng-main")).toBeInTheDocument();
    r2.unmount();

    const r3 = wrap(<EKSPage />, "#eks/addons");
    expect(await screen.findByText("coredns")).toBeInTheDocument();
    r3.unmount();

    wrap(<EKSPage />, "#eks/access");
    expect(await screen.findByText(/arn:aws:iam::111111111111:role\/Dev/)).toBeInTheDocument();
  });

  it("LambdaPage renders full-page Create function form with Author from scratch / Use a blueprint / Container image tiles", async () => {
    wrap(<LambdaPage />, "#lambda/functions");
    expect(await screen.findByText("hello-fn")).toBeInTheDocument();

    fireEvent.click(screen.getAllByRole("button", { name: "Create function" })[0]);
    expect(await screen.findByRole("radio", { name: /Author from scratch/i })).toBeInTheDocument();
    expect(screen.getByRole("radio", { name: /Use a blueprint/i })).toBeInTheDocument();
    expect(screen.getByRole("radio", { name: /Container image/i })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("radio", { name: /Use a blueprint/i }));
    expect(await screen.findByText("Blueprint information")).toBeInTheDocument();
    expect(screen.getByText("Summary")).toBeInTheDocument();
  });

  it("LambdaPage renders visual overview diagram, native VS Code-style IDE with Run test output, Runtime/Layers containers, and vertical Configuration nav", async () => {
    wrap(<LambdaPage />, "#lambda/functions/hello-fn");
    expect(await screen.findByLabelText("Function overview diagram")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add trigger" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add destination" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Layers (1)" })).toBeInTheDocument();

    // Native VS Code-style IDE
    const ide = screen.getByTestId("lambda-ide");
    expect(ide.className).toContain("theme-dark");
    fireEvent.click(within(ide).getByRole("button", { name: /Switch IDE to light theme/i }));
    expect(ide.className).toContain("theme-light");

    // Explorer file tab switching + Run test opens integrated Execution results panel
    fireEvent.click(within(ide).getByRole("button", { name: /^helper\.py/i }));
    expect(within(ide).getByRole("tab", { name: /helper\.py/i })).toBeInTheDocument();

    fireEvent.click(within(ide).getByRole("button", { name: "Run test" }));
    const outputPanel = await within(ide).findByTestId("lambda-ide-output");
    expect(await within(outputPanel).findByText(/ide-test-1/)).toBeInTheDocument();

    // Runtime settings & Layers containers below IDE
    expect(screen.getByText("Runtime settings")).toBeInTheDocument();
    expect(screen.getByText("arn:aws:lambda:us-east-1:111111111111:layer:utils:1")).toBeInTheDocument();

    // Vertical Configuration sub-navigation
    fireEvent.click(screen.getByRole("tab", { name: "Configuration" }));
    const cfgNav = await screen.findByRole("navigation", { name: "Configuration sections" });
    fireEvent.click(within(cfgNav).getByRole("button", { name: "Environment variables" }));
    expect(await screen.findByText("Variables (JSON map)")).toBeInTheDocument();
  });
});
