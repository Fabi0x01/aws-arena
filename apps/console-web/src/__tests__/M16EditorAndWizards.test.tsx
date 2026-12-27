import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider } from "../context/ConsoleContext";
import { EC2Page } from "../pages/EC2Page";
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

describe("M16 Lambda multi-file editor, templates, and EC2 Launch Wizard parity", () => {
  const fetchCalls: Array<{ url: string; method: string; body: string }> = [];

  beforeEach(() => {
    window.localStorage.clear();
    fetchCalls.length = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        const method = (init?.method || "GET").toUpperCase();
        const body = typeof init?.body === "string" ? init.body : "";
        fetchCalls.push({ url, method, body });

        const json = (data: unknown, status = 200) => ({
          ok: status < 400,
          status,
          headers: new Headers({ "Content-Type": "application/json" }),
          json: async () => data,
          text: async () => JSON.stringify(data),
        });
        const xml = (data: string) => ({
          ok: true,
          status: 200,
          headers: new Headers({ "Content-Type": "application/xml" }),
          json: async () => ({}),
          text: async () => data,
        });

        if (url.includes("/api/console/lambda/functions/my-fn/detail")) {
          return json({
            detail: {
              Configuration: {
                FunctionName: "my-fn",
                FunctionArn: "arn:aws:lambda:us-east-1:111111111111:function:my-fn",
                Runtime: "python3.12",
                Handler: "handler.main",
                Role: "arn:aws:iam::111111111111:role/ExecRole",
                Timeout: 3,
                MemorySize: 128,
              },
            },
            code_files: {
              "handler.py": "def main(event, context):\n    return 'v1'\n",
              "utils.py": "def helper():\n    return 'keep-me'\n",
            },
            versions: [],
            aliases: [],
            tags: {},
          });
        }
        if (url.includes("/api/console/lambda/functions/my-fn/code") && method === "POST") {
          return json({ FunctionName: "my-fn", State: "Active" });
        }
        if (url.includes("/api/console/lambda/functions/my-fn/invoke") && method === "POST") {
          return json({
            status_code: 200,
            payload: '{"ok":true}',
            function_error: "",
            log_result: "START RequestId: abc-123\nEND RequestId: abc-123",
          });
        }
        if (url.includes("/api/console/lambda/layers")) return json({ layers: [] });
        if (url.includes("/api/console/lambda/functions")) {
          return json({
            functions: [
              {
                FunctionName: "my-fn",
                FunctionArn: "arn:aws:lambda:us-east-1:111111111111:function:my-fn",
                Runtime: "python3.12",
                Role: "arn:aws:iam::111111111111:role/ExecRole",
                Handler: "handler.main",
                Timeout: 3,
                MemorySize: 128,
                CodeSize: 200,
                LastModified: "2026-12-20",
                State: "Active",
              },
            ],
            event_sources: [],
          });
        }
        if (url.includes("/api/console/logs/streams")) return json({ logStreams: [] });
        if (url.includes("/api/console/cloudwatch/metric-stats")) return json({ datapoints: [] });
        if (url.includes("/api/console/iam/overview")) {
          return json({ roles: [], instance_profiles: [] });
        }
        if (url.includes("/api/console/vpc/overview")) {
          return json({
            vpcs: [{ id: "vpc-1", cidr_block: "10.0.0.0/16", state: "available" }],
            subnets: [{ id: "sub-1", vpc_id: "vpc-1", cidr_block: "10.0.1.0/24", availability_zone: "us-east-1a" }],
            security_groups: [{ id: "sg-1", vpc_id: "vpc-1", name: "default", description: "default", ingress: [], egress: [] }],
          });
        }
        if (url.includes("/api/console/ec2/instances")) {
          return json({
            instances: [
              { id: "i-run", instance_type: "t3.micro", state: "running", private_ip: "10.0.1.10", subnet_id: "sub-1" },
              { id: "i-pend", instance_type: "t3.micro", state: "pending", private_ip: "10.0.1.11", subnet_id: "sub-1" },
              { id: "i-stop-ing", instance_type: "t3.micro", state: "stopping", private_ip: "10.0.1.12", subnet_id: "sub-1" },
              { id: "i-shut", instance_type: "t3.micro", state: "shutting-down", private_ip: "10.0.1.13", subnet_id: "sub-1" },
              { id: "i-stopped", instance_type: "t3.micro", state: "stopped", private_ip: "10.0.1.14", subnet_id: "sub-1" },
            ],
            images: [
              { id: "ami-arena-al2023", name: "Amazon Linux 2023", state: "available", architecture: "x86_64", owner_id: "amazon", built_in: true },
              { id: "ami-arena-ubuntu2404", name: "Ubuntu 24.04 LTS", state: "available", architecture: "x86_64", owner_id: "amazon", built_in: true },
            ],
            key_pairs: [],
          });
        }
        if (url.includes("/api/console/ec2/volumes")) return json({ volumes: [], snapshots: [] });
        if (url.includes("/api/console/kms/keys")) return json({ Keys: [] });
        if (url.includes("/api/console/proxy")) {
          if (body.includes("DescribeLaunchTemplates")) {
            return xml(
              "<DescribeLaunchTemplatesResponse><launchTemplates><item><launchTemplateId>lt-001</launchTemplateId><launchTemplateName>web-lt</launchTemplateName><defaultVersionNumber>1</defaultVersionNumber><latestVersionNumber>1</latestVersionNumber></item></launchTemplates></DescribeLaunchTemplatesResponse>",
            );
          }
          if (body.includes("TerminateInstances")) {
            return xml("<TerminateInstancesResponse><instancesSet/></TerminateInstancesResponse>");
          }
          return xml("<Response/>");
        }
        return json({});
      }),
    );
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it("Lambda Code tab edits handler.py, preserves utils.py when switching files, supports Tab indent & CodeView preview, and deploys full files map", async () => {
    wrap(<LambdaPage />, "#lambda/functions/my-fn");

    expect(await screen.findByRole("button", { name: /^handler\.py/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^utils\.py/i })).toBeInTheDocument();

    const editor = screen.getByRole("textbox", { name: /code editor/i }) as HTMLTextAreaElement;
    expect(editor.value).toContain("return 'v1'");

    // Tab key inserts 4-space python indentation; Shift+Tab is not trapped
    editor.setSelectionRange(0, 0);
    const tabNotDefaultPrevented = fireEvent.keyDown(editor, { key: "Tab" });
    expect(tabNotDefaultPrevented).toBe(false);
    await waitFor(() => {
      expect((screen.getByRole("textbox", { name: /code editor/i }) as HTMLTextAreaElement).value.startsWith("    ")).toBe(true);
    });
    const shiftTabAllowed = fireEvent.keyDown(editor, { key: "Tab", shiftKey: true });
    expect(shiftTabAllowed).toBe(true);

    fireEvent.change(editor, { target: { value: "def main(event, context):\n    return 'v2'\n" } });

    // Switch to Preview (Cloudscape CodeView) and verify highlighted code view renders
    fireEvent.click(screen.getByRole("button", { name: /Preview highlighted code/i }));
    expect(await screen.findByText("'v2'")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: /code/i }) || document.querySelector("[class*='code-view']")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: /Edit code/i }));

    // Switch to sibling file
    fireEvent.click(screen.getByRole("button", { name: /^utils\.py/i }));
    expect((screen.getByRole("textbox", { name: /code editor/i }) as HTMLTextAreaElement).value).toContain("keep-me");

    // Deploy should send full files map with both edited handler.py and untouched utils.py
    fireEvent.click(screen.getByRole("button", { name: /^Deploy$/i }));

    await waitFor(() => {
      const deployCall = fetchCalls.find((c) => c.url.includes("/code") && c.method === "POST");
      expect(deployCall).toBeTruthy();
      const parsed = JSON.parse(deployCall!.body) as { files?: Record<string, string> };
      expect(parsed.files?.["handler.py"]).toContain("return 'v2'");
      expect(parsed.files?.["utils.py"]).toContain("keep-me");
    });
  });

  it("Lambda Test tab populates s3-put event template and renders decoded log_result, and Monitor tab renders LineChart", async () => {
    wrap(<LambdaPage />, "#lambda/functions/my-fn");
    await screen.findByRole("button", { name: /^handler\.py/i });

    fireEvent.click(screen.getByRole("tab", { name: /^Test$/i }));

    // Select template via Cloudscape Select button
    const templateTrigger = await screen.findByRole("button", { name: /event template/i });
    fireEvent.mouseDown(templateTrigger);
    fireEvent.mouseUp(templateTrigger);
    fireEvent.click(templateTrigger);
    const s3Opt = await screen.findByRole("option", { name: /s3-put/i });
    fireEvent.mouseUp(s3Opt);
    fireEvent.click(s3Opt);

    const payloadBox = screen.getByLabelText(/Event JSON/i) as HTMLTextAreaElement;
    expect(payloadBox.value).toContain("aws:s3");
    expect(payloadBox.value).toContain("ObjectCreated:Put");

    fireEvent.click(screen.getByRole("button", { name: /^Test$/i }));
    expect(await screen.findByText(/START RequestId: abc-123/i)).toBeInTheDocument();

    // Monitor tab renders CloudWatch Invocations LineChart with FunctionName dimension
    fireEvent.click(screen.getByRole("tab", { name: /^Monitor$/i }));
    expect(await screen.findByText(/Invocations \(CloudWatch\)/i)).toBeInTheDocument();
    await waitFor(() => {
      const statsCall = fetchCalls.find((c) => c.url.includes("/api/console/cloudwatch/metric-stats"));
      expect(statsCall).toBeTruthy();
      expect(statsCall!.url).toContain(
        `dimensions=${encodeURIComponent(JSON.stringify([{ Name: "FunctionName", Value: "my-fn" }]))}`,
      );
    });
  });

  it("EC2 Launch Instance single-page view renders AMI Tiles, expanded instance types, sticky Summary MinCount/MaxCount, and Storage fields", async () => {
    wrap(<EC2Page onConnect={() => {}} />, "#ec2/launch");

    // AMI Tiles render radio inputs for each AMI
    const alRadio = await screen.findByRole("radio", { name: /Amazon Linux 2023/i });
    expect(alRadio).toBeInTheDocument();
    expect(screen.getByRole("radio", { name: /Ubuntu 24\.04 LTS/i })).toBeInTheDocument();

    // Launch template selector loads from DescribeLaunchTemplates
    expect(await screen.findByRole("button", { name: /Launch template/i })).toBeInTheDocument();

    // MinCount / MaxCount fields in sticky Summary card
    expect(screen.getByLabelText(/Number of instances/i)).toBeInTheDocument();
    expect(screen.getByTestId("ec2-launch-summary")).toBeInTheDocument();

    // Expanded instance types (6+ incl. t3.nano - m6i.large and t4g.micro)
    const instTypeBtn = screen.getByRole("button", { name: /^Instance type/i });
    fireEvent.mouseDown(instTypeBtn);
    fireEvent.mouseUp(instTypeBtn);
    fireEvent.click(instTypeBtn);
    expect(await screen.findByRole("option", { name: /t3\.nano/i })).toBeInTheDocument();
    expect(screen.getByRole("option", { name: /t4g\.micro/i })).toBeInTheDocument();
    const m6Opt = screen.getByRole("option", { name: /m6i\.large/i });
    expect(m6Opt).toBeInTheDocument();
    fireEvent.mouseUp(m6Opt);
    fireEvent.click(m6Opt);

    // Storage fields are directly visible on the single-page Launch an instance view
    expect(screen.getByLabelText(/Root volume size/i)).toBeInTheDocument();
    expect(screen.getByLabelText(/Encrypt root volume/i)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^Volume type/i })).toBeInTheDocument();
  });

  it("EC2 Instances table shows accurate StatusIndicator types and confirms Terminate via Modal", async () => {
    wrap(<EC2Page onConnect={() => {}} />, "#ec2/instances");

    const pendingEl = await screen.findByText("pending");
    const pendingWrap = pendingEl.closest("[class*='status-']") || pendingEl.parentElement!;
    expect(pendingWrap.className).toMatch(/pending/i);
    expect(pendingWrap.className).not.toMatch(/stopped/i);

    const stoppingEl = screen.getByText("stopping");
    const stoppingWrap = stoppingEl.closest("[class*='status-']") || stoppingEl.parentElement!;
    expect(stoppingWrap.className).toMatch(/in-progress/i);

    const shuttingEl = screen.getByText("shutting-down");
    const shuttingWrap = shuttingEl.closest("[class*='status-']") || shuttingEl.parentElement!;
    expect(shuttingWrap.className).toMatch(/in-progress/i);

    // Select running instance and click Terminate -> Modal opens, TerminateInstances NOT called yet
    fireEvent.click(screen.getByText("i-run").closest("tr")!.querySelector("input[type='checkbox']")!);
    fireEvent.click(screen.getAllByRole("button", { name: /Instance state/i })[0]);
    fireEvent.click(await screen.findByRole("menuitem", { name: /Terminate instance/i }));

    const dialog = await screen.findByRole("dialog", { name: /Terminate instance\?/i });
    expect(within(dialog).getByText(/i-run/)).toBeInTheDocument();
    expect(fetchCalls.filter((c) => c.body.includes("TerminateInstances")).length).toBe(0);

    fireEvent.click(within(dialog).getByRole("button", { name: /^Terminate$/i }));
    await waitFor(() => {
      expect(fetchCalls.some((c) => c.body.includes("TerminateInstances"))).toBe(true);
    });
  });

  it("Lambda Code tab shows truncation alert, sends deleted_files, and preserves in-flight edits on Deploy", async () => {
    let resolveDeploy!: () => void;
    const baseFetch = globalThis.fetch as (input: RequestInfo | URL, init?: RequestInit) => Promise<Response>;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        const method = (init?.method || "GET").toUpperCase();
        const body = typeof init?.body === "string" ? init.body : "";
        if (url.includes("/api/console/lambda/functions/my-fn/detail")) {
          fetchCalls.push({ url, method, body });
          return {
            ok: true,
            status: 200,
            headers: new Headers({ "Content-Type": "application/json" }),
            json: async () => ({
              detail: { Configuration: { FunctionName: "my-fn", Runtime: "python3.12", Handler: "handler.main" } },
              code_files: {
                "handler.py": "v1",
                "old.py": "remove-me",
              },
              code_files_truncated: true,
              versions: [],
              aliases: [],
              tags: {},
            }),
            text: async (): Promise<string> => "",
          };
        }
        if (url.includes("/api/console/lambda/functions/my-fn/code") && method === "POST") {
          fetchCalls.push({ url, method, body });
          await new Promise<void>((res) => {
            resolveDeploy = res;
          });
          return {
            ok: true,
            status: 200,
            headers: new Headers({ "Content-Type": "application/json" }),
            json: async () => ({ FunctionName: "my-fn", State: "Active" }),
            text: async (): Promise<string> => "",
          };
        }
        return baseFetch(input, init);
      }),
    );

    wrap(<LambdaPage />, "#lambda/functions/my-fn");
    expect(await screen.findByText(/Some package files are hidden/i)).toBeInTheDocument();

    // Delete old.py and start Deploy
    fireEvent.click(screen.getByRole("button", { name: /Delete old\.py/i }));
    fireEvent.click(screen.getByRole("button", { name: /^Deploy$/i }));

    await waitFor(() => {
      const deployCall = fetchCalls.find((c) => c.url.includes("/code") && c.method === "POST");
      expect(deployCall).toBeTruthy();
      const parsed = JSON.parse(deployCall!.body) as { files?: Record<string, string>; deleted_files?: string[] };
      expect(parsed.files?.["handler.py"]).toBe("v1");
      expect(parsed.deleted_files).toEqual(["old.py"]);
    });

    // Type an in-flight edit while Deploy is still pending
    const editor = screen.getByRole("textbox", { name: /code editor/i }) as HTMLTextAreaElement;
    fireEvent.change(editor, { target: { value: "v2-in-flight" } });

    resolveDeploy();

    // After Deploy completes and detailQ refetches stale v1, in-flight edit must remain intact
    await waitFor(() => {
      expect(screen.getByText(/Unsaved changes/i)).toBeInTheDocument();
    });
    expect((screen.getByRole("textbox", { name: /code editor/i }) as HTMLTextAreaElement).value).toBe("v2-in-flight");
  });
});
