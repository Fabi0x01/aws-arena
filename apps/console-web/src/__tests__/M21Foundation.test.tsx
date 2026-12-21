import { useState } from "react";
import { act, fireEvent, render, renderHook, screen, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import Header from "@cloudscape-design/components/header";
import Table from "@cloudscape-design/components/table";
import type { CapabilityManifest } from "../capabilities";
import type { SessionInfo } from "../api";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsEmptyState,
  AwsInfoLink,
  AwsTagsEditor,
  AwsTagsTable,
  evalActionRule,
  useAwsCollection,
  type AwsColumnDef,
  type AwsPropertyFilterDef,
  type AwsTagItem,
} from "../components/aws";
import { ConsoleShell } from "../components/ConsoleShell";
import {
  ConsoleProvider,
  useConsole,
  useLayoutContentType,
} from "../context/ConsoleContext";
import { ConsoleEventsProvider } from "../hooks/useConsoleEvents";

interface MockInstance {
  id: string;
  name: string;
  state: "running" | "stopped" | "pending";
  vcpu: number;
  az: string;
  sgs: string[];
  tags?: Record<string, string>;
}

const SAMPLE_INSTANCES: MockInstance[] = [
  {
    id: "i-001",
    name: "web-alpha",
    state: "running",
    vcpu: 4,
    az: "us-east-1a",
    sgs: ["sg-web", "sg-ssh"],
    tags: { env: "prod", team: "platform" },
  },
  {
    id: "i-002",
    name: "api-beta",
    state: "stopped",
    vcpu: 2,
    az: "us-east-1b",
    sgs: ["sg-api"],
    tags: { env: "staging" },
  },
  {
    id: "i-003",
    name: "worker-gamma",
    state: "running",
    vcpu: 8,
    az: "us-east-1a",
    sgs: ["sg-worker"],
    tags: { env: "prod", team: "data" },
  },
];

const INSTANCE_COLS: AwsColumnDef<MockInstance>[] = [
  { id: "name", header: "Name", cell: (it) => it.name, sortValue: (it) => it.name, alwaysVisible: true },
  { id: "id", header: "Instance ID", cell: (it) => it.id, sortValue: (it) => it.id },
  { id: "state", header: "State", cell: (it) => it.state, sortValue: (it) => it.state },
  { id: "vcpu", header: "vCPUs", cell: (it) => String(it.vcpu), sortValue: (it) => it.vcpu },
  { id: "az", header: "AZ", cell: (it) => it.az, defaultVisible: false },
];

const INSTANCE_FILTERS: AwsPropertyFilterDef<MockInstance>[] = [
  { key: "state", propertyLabel: "Instance state", operators: ["=", "!="], getValue: (it) => it.state },
  { key: "name", propertyLabel: "Name", operators: ["=", "!:", ":", "!="], getValue: (it) => it.name },
  { key: "vcpu", propertyLabel: "vCPUs", operators: ["=", "!=", ">", "<", ">=", "<="], getValue: (it) => it.vcpu },
  { key: "sgs", propertyLabel: "Security group", operators: ["=", "!=", ":"], getValue: (it) => it.sgs },
];

const TEST_SESSION: SessionInfo = {
  session_id: "sess-m21",
  air_gapped: false,
  account_id: "111111111111",
  management_account_id: "111111111111",
  principal_arn: "arn:aws:iam::111111111111:user/console-user",
  regions: ["us-east-1", "eu-west-1"],
  expires_at: new Date(Date.now() + 60 * 60 * 1000).toISOString(),
  cli_env: "export AWS_DEFAULT_REGION=us-east-1",
  accounts: [],
};

const TEST_MANIFEST: CapabilityManifest = {
  version: 1,
  services: [
    {
      id: "ec2",
      display_name: "EC2",
      tier: "core",
      operations: [{ name: "DescribeInstances", tier: "core", verified: true, check_types: [] }],
    },
  ],
};

function stubFetch() {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/api/console/preferences")) {
        return new Response(
          JSON.stringify({
            theme_mode: "light",
            density_mode: "comfortable",
            favorites: ["ec2"],
            favorites_display: "icon-and-text",
            favorites_size: "small",
            recently_visited: ["ec2"],
            account_colors: { "111111111111": "teal" },
            home_layout: [],
            hidden_regions: [],
            default_region: "us-east-1",
            role_history: [],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.includes("/api/console/home-widgets")) {
        return new Response(
          JSON.stringify({
            health: { open_issues: 0, items: [] },
            security: { failed_controls: 0 },
            alarms: { alarm: 0 },
            denied_events: [],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response(JSON.stringify({}), { status: 200, headers: { "Content-Type": "application/json" } });
    }),
  );
}

describe("M21 AwsCollection engine", () => {
  beforeEach(() => {
    window.localStorage.clear();
    vi.restoreAllMocks();
  });

  it("supports PropertyFilter operators (=, !=, :, >, AND/OR), token groups, free-text, and auto-extracted tags", () => {
    const { result } = renderHook(() =>
      useAwsCollection({
        items: SAMPLE_INSTANCES,
        columnDefinitions: INSTANCE_COLS,
        trackBy: "id",
        filteringProperties: INSTANCE_FILTERS,
        extractTags: (it) => it.tags,
        freeTextFilter: (it) => `${it.id} ${it.name} ${it.az}`,
      }),
    );

    expect(result.current.items).toHaveLength(3);
    expect(result.current.headerCounter).toBe("(3)");

    // Exact match (=)
    act(() =>
      result.current.setPropertyFilterQuery({
        operation: "and",
        tokens: [{ propertyKey: "state", operator: "=", value: "running" }],
      }),
    );
    expect(result.current.items.map((x) => x.id)).toEqual(["i-001", "i-003"]);
    expect(result.current.headerCounter).toBe("(2/3)");

    // Negation (!=)
    act(() =>
      result.current.setPropertyFilterQuery({
        operation: "and",
        tokens: [{ propertyKey: "state", operator: "!=", value: "running" }],
      }),
    );
    expect(result.current.items.map((x) => x.id)).toEqual(["i-002"]);

    // Contains (:)
    act(() =>
      result.current.setPropertyFilterQuery({
        operation: "and",
        tokens: [{ propertyKey: "name", operator: ":", value: "alpha" }],
      }),
    );
    expect(result.current.items.map((x) => x.id)).toEqual(["i-001"]);

    // Numeric comparison (>)
    act(() =>
      result.current.setPropertyFilterQuery({
        operation: "and",
        tokens: [{ propertyKey: "vcpu", operator: ">", value: "3" }],
      }),
    );
    expect(result.current.items.map((x) => x.id)).toEqual(["i-001", "i-003"]);

    // Array value match
    act(() =>
      result.current.setPropertyFilterQuery({
        operation: "and",
        tokens: [{ propertyKey: "sgs", operator: "=", value: "sg-ssh" }],
      }),
    );
    expect(result.current.items.map((x) => x.id)).toEqual(["i-001"]);

    // Auto-extracted tag property
    act(() =>
      result.current.setPropertyFilterQuery({
        operation: "and",
        tokens: [{ propertyKey: "tag:env", operator: "=", value: "prod" }],
      }),
    );
    expect(result.current.items.map((x) => x.id)).toEqual(["i-001", "i-003"]);

    // Token group (AND + nested OR)
    act(() =>
      result.current.setPropertyFilterQuery({
        operation: "and",
        tokens: [],
        tokenGroups: [
          { propertyKey: "tag:env", operator: "=", value: "prod" },
          {
            operation: "or",
            tokens: [
              { propertyKey: "tag:team", operator: "=", value: "data" },
              { propertyKey: "name", operator: "=", value: "api-beta" },
            ],
          },
        ],
      }),
    );
    expect(result.current.items.map((x) => x.id)).toEqual(["i-003"]);

    // Free-text token (no propertyKey)
    act(() =>
      result.current.setPropertyFilterQuery({
        operation: "and",
        tokens: [{ operator: ":", value: "1b" }],
      }),
    );
    expect(result.current.items.map((x) => x.id)).toEqual(["i-002"]);

    // Clear filters
    act(() => result.current.clearFilters());
    expect(result.current.items).toHaveLength(3);
    expect(result.current.isFiltered).toBe(false);
  });

  it("sorts columns ascending and descending using sortValue including numeric fields", () => {
    const { result } = renderHook(() =>
      useAwsCollection({
        items: SAMPLE_INSTANCES,
        columnDefinitions: INSTANCE_COLS,
        trackBy: "id",
        defaultSortingColumnId: "vcpu",
        defaultSortingDescending: false,
      }),
    );

    expect(result.current.items.map((x) => x.vcpu)).toEqual([2, 4, 8]);

    const vcpuCol = result.current.tableProps.columnDefinitions.find((c) => c.id === "vcpu")!;
    act(() => result.current.actions.setSorting({ sortingColumn: vcpuCol, isDescending: true }));
    expect(result.current.items.map((x) => x.vcpu)).toEqual([8, 4, 2]);

    const nameCol = result.current.tableProps.columnDefinitions.find((c) => c.id === "name")!;
    act(() => result.current.actions.setSorting({ sortingColumn: nameCol, isDescending: false }));
    expect(result.current.items.map((x) => x.name)).toEqual(["api-beta", "web-alpha", "worker-gamma"]);
  });

  it("supports multi-selection, headerCounter, stale selection pruning, single mode, and evalActionRule", () => {
    const { result, rerender } = renderHook(
      ({ items }) =>
        useAwsCollection({
          items,
          columnDefinitions: INSTANCE_COLS,
          trackBy: "id",
          selectionType: "multi",
        }),
      { initialProps: { items: SAMPLE_INSTANCES } },
    );

    expect(evalActionRule([], "always")).toBe(true);
    expect(evalActionRule([], "single")).toBe(false);
    expect(evalActionRule([], "multi")).toBe(false);

    act(() => result.current.setSelectedItems([SAMPLE_INSTANCES[0], SAMPLE_INSTANCES[1]]));
    expect(result.current.selectedItems.map((x) => x.id)).toEqual(["i-001", "i-002"]);
    expect(result.current.headerCounter).toBe("(2/3)");
    expect(evalActionRule(result.current.selectedItems, "single")).toBe(false);
    expect(evalActionRule(result.current.selectedItems, "multi")).toBe(true);
    expect(evalActionRule([SAMPLE_INSTANCES[0]], "single")).toBe(true);
    expect(evalActionRule(result.current.selectedItems, (sel) => sel.every((i) => i.vcpu >= 2))).toBe(true);

    // Delete i-002 from items -> stale selection pruned automatically
    rerender({ items: [SAMPLE_INSTANCES[0], SAMPLE_INSTANCES[2]] });
    expect(result.current.selectedItems.map((x) => x.id)).toEqual(["i-001"]);
    expect(result.current.headerCounter).toBe("(1/2)");

    // Single selection mode passes selectionType="single"
    const single = renderHook(() =>
      useAwsCollection({
        items: SAMPLE_INSTANCES,
        columnDefinitions: INSTANCE_COLS,
        trackBy: "id",
        selectionType: "single",
      }),
    );
    expect(single.result.current.tableProps.selectionType).toBe("single");
  });

  it("persists preferences to localStorage via storageKey and supports text filterMode with Clear filter", () => {
    window.localStorage.setItem(
      "arena.console.table.ec2.instances",
      JSON.stringify({
        pageSize: 50,
        wrapLines: true,
        stripedRows: true,
        contentDisplay: [
          { id: "name", visible: true },
          { id: "id", visible: true },
          { id: "az", visible: true },
        ],
      }),
    );

    function Harness() {
      const col = useAwsCollection({
        items: SAMPLE_INSTANCES,
        columnDefinitions: INSTANCE_COLS,
        trackBy: "id",
        storageKey: "ec2.instances",
        filterMode: "text",
        freeTextFilter: (it) => `${it.id} ${it.name}`,
        filteringPlaceholder: "Find instances",
      });
      return (
        <Table
          {...col.tableProps}
          header={<Header counter={col.headerCounter}>Instances</Header>}
        />
      );
    }

    render(<Harness />);
    expect(screen.getByPlaceholderText("Find instances")).toBeInTheDocument();

    // Filter to zero matches -> AwsEmptyState shows Clear filter button
    const input = screen.getByPlaceholderText("Find instances");
    fireEvent.change(input, { target: { value: "does-not-exist" } });
    expect(screen.getByText("No matches")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Clear filter" }));
    expect(screen.getByText("web-alpha")).toBeInTheDocument();

    // Verify columnDisplay hydrated from storageKey (including AZ which defaults to hidden)
    expect(screen.getByText("us-east-1b")).toBeInTheDocument();
  });
});

describe("M21 ConsoleContext & ConsoleShell layout upgrades", () => {
  beforeEach(() => {
    window.localStorage.clear();
    window.location.hash = "#ec2/instances";
    vi.restoreAllMocks();
    stubFetch();
  });

  it("updates contentType via useLayoutContentType and persists splitPanelPosition", () => {
    function InnerPage({ mountTable }: { mountTable: boolean }) {
      const { contentType, splitPanelPosition, setSplitPanelPosition } = useConsole();
      return (
        <div>
          {mountTable ? <TableMarker /> : null}
          <div data-testid="content-type">{contentType}</div>
          <div data-testid="split-pos">{splitPanelPosition}</div>
          <button type="button" onClick={() => setSplitPanelPosition("side")}>
            Switch to side
          </button>
          <AwsInfoLink service="ec2" view="instances" ariaLabel="EC2 info" />
        </div>
      );
    }
    function TableMarker() {
      useLayoutContentType("table");
      return null;
    }

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { rerender } = render(
      <QueryClientProvider client={qc}>
        <ConsoleProvider regions={["us-east-1", "eu-west-1"]}>
          <ConsoleEventsProvider session={TEST_SESSION}>
            <ConsoleShell
              session={TEST_SESSION}
              manifest={TEST_MANIFEST}
              onRoleChanged={() => {}}
              shellTarget={null}
              onOpenShell={() => {}}
            >
              <InnerPage mountTable />
            </ConsoleShell>
          </ConsoleEventsProvider>
        </ConsoleProvider>
      </QueryClientProvider>,
    );

    expect(screen.getByTestId("content-type")).toHaveTextContent("table");
    expect(screen.getByTestId("split-pos")).toHaveTextContent("bottom");

    fireEvent.click(screen.getByRole("button", { name: "Switch to side" }));
    expect(screen.getByTestId("split-pos")).toHaveTextContent("side");
    expect(window.localStorage.getItem("arena.console.splitPanelPosition")).toBe("side");

    // Clicking AwsInfoLink opens the contextual HelpPanel drawer
    fireEvent.click(screen.getByRole("button", { name: "EC2 info" }));
    expect(screen.getByText("EC2 Instances")).toBeInTheDocument();

    // Unmounting TableMarker resets contentType back to "default"
    rerender(
      <QueryClientProvider client={qc}>
        <ConsoleProvider regions={["us-east-1", "eu-west-1"]}>
          <ConsoleEventsProvider session={TEST_SESSION}>
            <ConsoleShell
              session={TEST_SESSION}
              manifest={TEST_MANIFEST}
              onRoleChanged={() => {}}
              shellTarget={null}
              onOpenShell={() => {}}
            >
              <InnerPage mountTable={false} />
            </ConsoleShell>
          </ConsoleEventsProvider>
        </ConsoleProvider>
      </QueryClientProvider>,
    );
    expect(screen.getByTestId("content-type")).toHaveTextContent("default");
  });
});

describe("M21 Reusable AWS Primitives", () => {
  it("AwsConfirmDeleteModal requires exact confirmWord before enabling confirmation", () => {
    const onConfirm = vi.fn();
    const onDismiss = vi.fn();
    render(
      <AwsConfirmDeleteModal
        visible
        title="Delete buckets"
        resourceType="bucket"
        resourceNames={["alpha-bucket", "beta-bucket"]}
        confirmWord="permanently delete"
        onDismiss={onDismiss}
        onConfirm={onConfirm}
      />,
    );

    expect(screen.getByText("alpha-bucket")).toBeInTheDocument();
    expect(screen.getByText("beta-bucket")).toBeInTheDocument();

    const deleteBtn = screen.getByRole("button", { name: "Delete" });
    expect(deleteBtn).toBeDisabled();

    const input = screen.getByPlaceholderText("permanently delete");
    fireEvent.change(input, { target: { value: "delete" } });
    expect(deleteBtn).toBeDisabled();

    fireEvent.change(input, { target: { value: "permanently delete" } });
    expect(deleteBtn).toBeEnabled();

    fireEvent.click(deleteBtn);
    expect(onConfirm).toHaveBeenCalledTimes(1);
  });

  it("AwsCopyableValue renders copy icon for values and em-dash for empty", () => {
    const { container } = render(
      <div>
        <div data-testid="filled">
          <AwsCopyableValue value="arn:aws:s3:::demo-bucket" copyLabel="bucket ARN" />
        </div>
        <div data-testid="empty">
          <AwsCopyableValue value="" />
        </div>
      </div>,
    );

    expect(within(screen.getByTestId("filled")).getByText("arn:aws:s3:::demo-bucket")).toBeInTheDocument();
    expect(container.querySelector('[aria-label="Copy bucket ARN"]')).toBeInTheDocument();
    expect(screen.getByTestId("empty")).toHaveTextContent("—");
  });

  it("AwsTagsEditor adds/removes tags and flags duplicate keys; AwsTagsTable filters tags", () => {
    function TagsHarness() {
      const [items, setItems] = useState<AwsTagItem[]>([
        { key: "env", value: "prod" },
        { key: "owner", value: "alice" },
      ]);
      return (
        <div>
          <AwsTagsEditor items={items} onChange={setItems} maxTags={5} />
          <AwsTagsTable tags={items} />
        </div>
      );
    }

    render(<TagsHarness />);
    expect(screen.getByText("You can add up to 3 more tags.")).toBeInTheDocument();

    // Add duplicate key
    fireEvent.click(screen.getByRole("button", { name: "Add new tag" }));
    const keyInput3 = screen.getByLabelText("Tag key 3");
    fireEvent.change(keyInput3, { target: { value: "env" } });
    expect(screen.getAllByText("Duplicate tag key.").length).toBeGreaterThanOrEqual(1);

    // Filter tags table
    const filterInput = screen.getByPlaceholderText("Find tags");
    fireEvent.change(filterInput, { target: { value: "owner" } });
    expect(screen.getByText("alice")).toBeInTheDocument();
  });

  it("AwsEmptyState renders custom empty state and filtered Clear filter button", () => {
    const onClear = vi.fn();
    const { rerender } = render(
      <AwsEmptyState title="No buckets" subtitle="Create your first bucket." />,
    );
    expect(screen.getByText("No buckets")).toBeInTheDocument();

    rerender(
      <AwsEmptyState title="No buckets" isFiltered onClearFilter={onClear} />,
    );
    fireEvent.click(screen.getByRole("button", { name: "Clear filter" }));
    expect(onClear).toHaveBeenCalledTimes(1);
  });
});
