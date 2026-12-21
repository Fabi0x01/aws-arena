import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider, useConsole } from "../context/ConsoleContext";
import { S3Page } from "../pages/S3Page";
import { IAMPage } from "../pages/IAMPage";
import { IAMIdentityCenterPage } from "../pages/IAMIdentityCenterPage";
import { KMSPage } from "../pages/KMSPage";
import { SecretsManagerPage } from "../pages/SecretsManagerPage";

function SplitPanelHost() {
  const { splitPanel, splitPanelOpen } = useConsole();
  if (!splitPanel || !splitPanelOpen) return null;
  return (
    <section data-testid="split-panel-host">
      <h3>{splitPanel.header}</h3>
      {splitPanel.content}
    </section>
  );
}

function wrap(ui: React.ReactElement, hash: string) {
  window.location.hash = hash;
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConsoleProvider regions={["us-east-1", "eu-west-1"]}>
        {ui}
        <SplitPanelHost />
      </ConsoleProvider>
    </QueryClientProvider>,
  );
}

function jsonResp(data: unknown, status = 200) {
  return new Response(JSON.stringify(data), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

describe("M24 Storage & Identity/Security AWS Console Fidelity", () => {
  let proxyCalls: Array<{ service?: string; action?: string; method?: string; path?: string; body?: string }>;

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
        if (url.includes("/api/console/s3/buckets/demo-bucket/objects")) {
          return jsonResp({
            objects: [
              { Key: "a.txt", Size: "12", LastModified: "2026-01-01T00:00:00Z", ETag: '"e1"' },
              { Key: "b.json", Size: "48", LastModified: "2026-01-02T00:00:00Z", ETag: '"e2"' },
            ],
          });
        }
        if (url.includes("/api/console/s3/buckets/demo-bucket/policy")) return jsonResp({ policy: null });
        if (url.includes("/api/console/s3/buckets/demo-bucket/config")) return jsonResp({});
        if (url.includes("/api/console/s3/buckets/demo-bucket/object/meta")) {
          return jsonResp({ key: "a.txt", headers: { "Content-Type": "text/plain", "Content-Length": "12" }, tags: [] });
        }
        if (url.includes("/api/console/s3/buckets")) {
          return jsonResp({
            xml: `<ListAllMyBucketsResult><Buckets><Bucket><Name>demo-bucket</Name><CreationDate>2026-01-01T00:00:00Z</CreationDate></Bucket></Buckets></ListAllMyBucketsResult>`,
          });
        }
        if (url.includes("/api/console/iam/overview")) {
          return jsonResp({
            users: [{ arn: "arn:aws:iam::111111111111:user/alice", account_id: "111111111111", kind: "user", name: "alice" }],
            groups: [],
            roles: [],
            instance_profiles: [],
            policies: [
              { arn: "arn:aws:iam::aws:policy/ReadOnlyAccess", account_id: "aws", name: "ReadOnlyAccess", document: {} },
              { arn: "arn:aws:iam::111111111111:policy/CustomAppPolicy", account_id: "111111111111", kind: "policy", name: "CustomAppPolicy", document: {} },
            ],
          });
        }
        if (url.includes("/api/console/iam/policy/detail")) {
          return jsonResp({ versions: [], entities: { users: [], groups: [], roles: [] } });
        }
        if (url.includes("/api/console/kms/keys")) {
          return jsonResp({
            Keys: [
              { KeyId: "key-1", KeyArn: "arn:aws:kms:us-east-1:111111111111:key/key-1" },
            ],
            Aliases: [
              { AliasName: "alias/app-key", TargetKeyId: "key-1" },
            ],
          });
        }
        if (url.includes("/api/console/kms/key")) {
          return jsonResp({
            metadata: { KeyMetadata: { KeyId: "key-1", Arn: "arn:aws:kms:us-east-1:111111111111:key/key-1", KeyState: "Enabled", KeyUsage: "ENCRYPT_DECRYPT" } },
            policy: '{"Version":"2012-10-17","Statement":[]}',
            aliases: [{ AliasName: "alias/app-key", TargetKeyId: "key-1" }],
            rotation_enabled: true,
            grants: [],
            tags: [],
          });
        }
        if (url.includes("/api/console/ops/overview")) {
          return jsonResp({
            secrets: [
              { Name: "db/prod", ARN: "arn:aws:secretsmanager:us-east-1:111111111111:secret:db/prod", Description: "Prod DB" },
              { Name: "api/key", ARN: "arn:aws:secretsmanager:us-east-1:111111111111:secret:api/key", Description: "API Key" },
            ],
            parameters: [],
            instances: [],
          });
        }
        if (url.includes("/api/console/secrets/detail")) {
          return jsonResp({
            description: { ARN: "arn:aws:secretsmanager:us-east-1:111111111111:secret:db/prod", Name: "db/prod", Description: "Prod DB", Tags: [] },
            versions: [],
          });
        }
        if (url.includes("/api/console/access-portal")) {
          return jsonResp({ accounts: [] });
        }
        if (url.includes("/api/console/proxy")) {
          const req = JSON.parse(bodyText || "{}");
          proxyCalls.push(req);
          if (req.service === "sso" && req.action === "ListInstances") {
            return jsonResp({ Instances: [{ InstanceArn: "arn:aws:sso:::instance/ssoins-m24", IdentityStoreId: "d-m24", Status: "ACTIVE" }] });
          }
          if (req.service === "sso" && req.action === "ListAccountAssignments") {
            return jsonResp({
              AccountAssignments: [
                { AccountId: "111111111111", PermissionSetArn: "arn:aws:sso:::permissionSet/ssoins-m24/ps-admin", PrincipalType: "USER", PrincipalId: "u-1", RoleArn: "arn:aws:iam::111111111111:role/AWSReservedSSO_Admin" },
              ],
            });
          }
          if (req.service === "identitystore" && req.action === "ListUsers") {
            return jsonResp({ Users: [{ UserId: "u-1", UserName: "alice", DisplayName: "Alice" }] });
          }
          if (req.service === "sso" && req.action === "ListPermissionSets") {
            return jsonResp({ PermissionSets: ["arn:aws:sso:::permissionSet/ssoins-m24/ps-admin"] });
          }
          if (req.service === "sso" && req.action === "DescribePermissionSet") {
            return jsonResp({ PermissionSet: { PermissionSetArn: "arn:aws:sso:::permissionSet/ssoins-m24/ps-admin", Name: "AdminAccess", SessionDuration: "PT4H" } });
          }
          return jsonResp({});
        }
        return jsonResp({});
      }),
    );
  });

  it("S3Page renders dedicated Create bucket form and Empty/Delete confirmation modals", async () => {
    wrap(<S3Page />, "#s3/buckets");
    expect(await screen.findByText("demo-bucket")).toBeInTheDocument();

    // Select bucket radio and open Empty modal
    const radio = screen.getByRole("radio", { name: /Select demo-bucket/i });
    fireEvent.click(radio);
    fireEvent.click(screen.getAllByRole("button", { name: "Empty" })[0]);
    const emptyDialog = await screen.findByRole("dialog", { name: "Empty bucket" });
    expect(within(emptyDialog).getByPlaceholderText("permanently delete")).toBeInTheDocument();
    fireEvent.click(within(emptyDialog).getByRole("button", { name: "Cancel" }));

    // Open dedicated Create bucket form
    fireEvent.click(screen.getAllByRole("button", { name: "Create bucket" })[0]);
    expect(await screen.findByText("General configuration")).toBeInTheDocument();
    expect(screen.getByText("Block all public access")).toBeInTheDocument();
    expect(screen.getByText("Default encryption")).toBeInTheDocument();

    fireEvent.change(screen.getByPlaceholderText("my-arena-bucket"), { target: { value: "new-arena-bucket" } });
    const submitBtns = screen.getAllByRole("button", { name: "Create bucket" });
    fireEvent.click(submitBtns[submitBtns.length - 1]);

    await waitFor(() => {
      expect(proxyCalls.some((c) => c.service === "s3" && c.action === "CreateBucket" && c.path === "/new-arena-bucket")).toBe(true);
    });
  });

  it("S3Page objects table supports multi-select and bulk permanently delete confirmation", async () => {
    wrap(<S3Page />, "#s3/buckets/demo-bucket");
    expect(await screen.findByText("a.txt")).toBeInTheDocument();
    expect(screen.getByText("b.json")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("checkbox", { name: /Select a.txt/i }));
    fireEvent.click(screen.getByRole("checkbox", { name: /Select b.json/i }));
    fireEvent.click(screen.getByRole("button", { name: "Delete" }));

    expect((await screen.findAllByText("Delete objects")).length).toBeGreaterThanOrEqual(1);
    const confirmInput = screen.getByPlaceholderText("permanently delete");
    fireEvent.change(confirmInput, { target: { value: "permanently delete" } });
    fireEvent.click(screen.getByRole("button", { name: "Delete objects" }));

    await waitFor(() => {
      const dels = proxyCalls.filter((c) => c.service === "s3" && c.action === "DeleteObject");
      expect(dels.length).toBe(2);
    });
  });

  it("IAMPage shows policy Type column, PropertyFilter, and bulk delete confirmation", async () => {
    wrap(<IAMPage />, "#iam/policies");
    expect(await screen.findByText("ReadOnlyAccess")).toBeInTheDocument();
    expect(screen.getByText("CustomAppPolicy")).toBeInTheDocument();
    expect(screen.getByText("AWS managed")).toBeInTheDocument();
    expect(screen.getByText("Customer managed")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Find policies")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("checkbox", { name: /ReadOnlyAccess/i }));
    fireEvent.click(screen.getByRole("checkbox", { name: /CustomAppPolicy/i }));
    fireEvent.click(screen.getAllByRole("button", { name: "Delete" })[0]);

    expect(await screen.findByText("Delete policies")).toBeInTheDocument();
    const input = screen.getByPlaceholderText("delete");
    fireEvent.change(input, { target: { value: "delete" } });
    const dialog = screen.getByRole("dialog", { name: "Delete policies" });
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() => {
      expect(proxyCalls.filter((c) => c.service === "iam" && c.action === "DeletePolicy").length).toBe(2);
    });
  });

  it("IAMIdentityCenterPage supports PropertyFilter, SplitPanel detail, and permission-sets view", async () => {
    const r1 = wrap(<IAMIdentityCenterPage />, "#sso/accounts");
    expect(await screen.findByText("111111111111")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter assignments")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("checkbox", { name: /Select 111111111111/i }));
    await waitFor(() => {
      expect(screen.getByTestId("split-panel-host")).toBeInTheDocument();
    });
    expect(screen.getByText("Assignment: 111111111111")).toBeInTheDocument();
    r1.unmount();

    wrap(<IAMIdentityCenterPage />, "#sso/permission-sets");
    expect(await screen.findByText("AdminAccess")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter permission sets")).toBeInTheDocument();
  });

  it("KMSPage keeps radio selection and opens Schedule deletion confirmation from Key actions", async () => {
    wrap(<KMSPage />, "#kms/keys");
    expect(await screen.findByText("key-1")).toBeInTheDocument();
    expect(screen.getByText("alias/app-key")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("radio", { name: /Select key-1/i }));
    fireEvent.click(screen.getByRole("button", { name: /Key actions/i }));
    const schedItems = await screen.findAllByRole("menuitem", { name: "Schedule key deletion" });
    fireEvent.click(schedItems[0]);

    expect(await screen.findByPlaceholderText("confirm")).toBeInTheDocument();
    fireEvent.change(screen.getByPlaceholderText("confirm"), { target: { value: "confirm" } });
    fireEvent.click(screen.getByRole("button", { name: "Schedule deletion" }));

    await waitFor(() => {
      expect(proxyCalls.some((c) => c.service === "kms" && c.action === "ScheduleKeyDeletion")).toBe(true);
    });
  });

  it("SecretsManagerPage supports multi-select Actions delete modal and copyable ARN in SplitPanel", async () => {
    wrap(<SecretsManagerPage />, "#secretsmanager/secrets");
    expect(await screen.findByText("db/prod")).toBeInTheDocument();
    expect(screen.getByText("Prod DB")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("checkbox", { name: /Select db\/prod/i }));
    await waitFor(() => {
      expect(screen.getByTestId("split-panel-host")).toBeInTheDocument();
    });
    expect(screen.getByText("Secret: db/prod")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("checkbox", { name: /Select api\/key/i }));
    fireEvent.click(screen.getByRole("button", { name: "Actions" }));
    fireEvent.click(await screen.findByText(/Delete secrets \(2\)/i));

    expect(await screen.findByText("Delete secrets")).toBeInTheDocument();
    fireEvent.change(screen.getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(screen.getByRole("button", { name: "Delete" }));

    await waitFor(() => {
      expect(proxyCalls.filter((c) => c.service === "secretsmanager" && c.action === "DeleteSecret").length).toBe(2);
    });
  });
});
