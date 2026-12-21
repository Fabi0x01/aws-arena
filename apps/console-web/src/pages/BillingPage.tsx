import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import ProgressBar from "@cloudscape-design/components/progress-bar";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsConfirmDeleteModal,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";
import { BillingCurView, BillingPricingView } from "./billing/BillingCurPricingViews";

interface CostGroup {
  Keys?: string[];
  Metrics?: Record<string, { Amount?: string; Unit?: string }>;
}

interface CostRow {
  id: string;
  key: string;
  amount: string;
}

interface BudgetRow {
  BudgetName?: string;
  BudgetLimit?: { Amount?: string; Unit?: string };
  CalculatedSpend?: { ActualSpend?: { Amount?: string }; ForecastedSpend?: { Amount?: string } };
}

interface FreeTierRow {
  service?: string;
  usageType?: string;
  actualUsageAmount?: number;
  limit?: number;
  unit?: string;
}

const GROUP_OPTS = [
  { label: "Service", value: "SERVICE" },
  { label: "Region", value: "REGION" },
  { label: "Linked account", value: "LINKED_ACCOUNT" },
  { label: "Tag: env", value: "TAG:env" },
];

export function BillingPage() {
  const { route, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view =
    route.view === "budgets"
      ? "budgets"
      : route.view === "free-tier"
        ? "free-tier"
        : route.view === "cur"
          ? "cur"
          : route.view === "pricing"
            ? "pricing"
            : "cost-explorer";
  useLayoutContentType(view === "budgets" ? "table" : "default");
  const [groupBy, setGroupBy] = useState("SERVICE");
  const [svcFilter, setSvcFilter] = useState("");
  const [regFilter, setRegFilter] = useState("");
  const [monName, setMonName] = useState("");
  const [notifThreshold, setNotifThreshold] = useState("80");
  const [notifEmail, setNotifEmail] = useState("ops@arena.local");
  const [editLimitVal, setEditLimitVal] = useState("");
  const [budgetNotifs, setBudgetNotifs] = useState<Array<{ NotificationType: string; ComparisonOperator: string; Threshold: number }>>([]);

  const ceQ = useQuery({
    queryKey: ["billing", "ce", groupBy, svcFilter, regFilter],
    queryFn: () => {
      const gb = groupBy.startsWith("TAG:")
        ? [{ Type: "TAG", Key: groupBy.slice(4) }]
        : [{ Type: "DIMENSION", Key: groupBy }];
      const clauses: Array<Record<string, unknown>> = [];
      if (svcFilter.trim()) clauses.push({ Dimensions: { Key: "SERVICE", Values: [svcFilter.trim()] } });
      if (regFilter.trim()) clauses.push({ Dimensions: { Key: "REGION", Values: [regFilter.trim()] } });
      const Filter = clauses.length === 1 ? clauses[0] : clauses.length > 1 ? { And: clauses } : undefined;
      return awsJson<{ ResultsByTime?: Array<{ Groups?: CostGroup[] }> }>(
        "ce", "AWSInsightsIndexService", "GetCostAndUsage",
        { Granularity: "MONTHLY", Metrics: ["UnblendedCost", "BlendedCost"], GroupBy: gb, ...(Filter ? { Filter } : {}) },
        "1.1", "us-east-1",
      );
    },
    enabled: view === "cost-explorer",
  });
  const anomalyQ = useQuery({
    queryKey: ["billing", "anomalies"],
    queryFn: async () => {
      const mons = await awsJson<{ AnomalyMonitors?: Array<{ MonitorArn: string; MonitorName: string; MonitorDimension?: string }> }>(
        "ce", "AWSInsightsIndexService", "GetAnomalyMonitors", {}, "1.1", "us-east-1",
      );
      const anoms = await awsJson<{ Anomalies?: Array<{ AnomalyId: string; Impact?: { TotalImpact?: number; TotalActualSpend?: number }; RootCauses?: Array<{ Service?: string }> }> }>(
        "ce", "AWSInsightsIndexService", "GetAnomalies", {}, "1.1", "us-east-1",
      );
      return { monitors: mons.AnomalyMonitors ?? [], anomalies: anoms.Anomalies ?? [] };
    },
    enabled: view === "cost-explorer",
  });
  const forecastQ = useQuery({
    queryKey: ["billing", "forecast"],
    queryFn: () => awsJson<{ Total?: { Amount?: string; Unit?: string } }>(
      "ce", "AWSInsightsIndexService", "GetCostForecast",
      { Metric: "UNBLENDED_COST", Granularity: "MONTHLY" },
      "1.1", "us-east-1",
    ),
    enabled: view === "cost-explorer",
  });
  const budgetsQ = useQuery({
    queryKey: ["billing", "budgets"],
    queryFn: () => awsJson<{ Budgets?: BudgetRow[] }>(
      "budgets", "AWSBudgetServiceGateway", "DescribeBudgets", {}, "1.1", "us-east-1",
    ),
    enabled: view === "budgets",
  });
  const ftQ = useQuery({
    queryKey: ["billing", "free-tier"],
    queryFn: () => awsJson<{ freeTierUsages?: FreeTierRow[] }>(
      "freetier", "AWSFreeTierService", "GetFreeTierUsage", {}, "1.1", "us-east-1",
    ),
    enabled: view === "free-tier",
  });

  const groups = ceQ.data?.ResultsByTime?.[0]?.Groups ?? [];
  const totalUSD = groups.reduce((acc, g) => acc + parseFloat(g.Metrics?.UnblendedCost?.Amount || "0"), 0);
  const costRows: CostRow[] = useMemo(
    () => groups.map((g, i) => ({ id: (g.Keys ?? [String(i)]).join("/"), key: (g.Keys ?? []).join(" / "), amount: g.Metrics?.UnblendedCost?.Amount || "0.00" })),
    [groups],
  );

  const selectBudgetRef = useRef<((items: readonly BudgetRow[]) => void) | null>(null);
  const costColumns = useMemo<AwsColumnDef<CostRow>[]>(
    () => [
      { id: "key", header: "Dimension", alwaysVisible: true, sortValue: (r) => r.key, cell: (r) => r.key },
      { id: "amt", header: "UnblendedCost (USD)", sortValue: (r) => Number(r.amount) || 0, cell: (r) => `$${r.amount}` },
    ],
    [],
  );
  const budgetColumns = useMemo<AwsColumnDef<BudgetRow>[]>(
    () => [
      { id: "name", header: "Budget name", alwaysVisible: true, sortValue: (b) => b.BudgetName || "", cell: (b) => <Link onFollow={() => selectBudgetRef.current?.([b])}>{b.BudgetName || "—"}</Link> },
      { id: "limit", header: "Limit", sortValue: (b) => Number(b.BudgetLimit?.Amount || 0), cell: (b) => `$${b.BudgetLimit?.Amount || "0.00"}` },
      {
        id: "progress",
        header: "Actual vs Limit",
        cell: (b) => {
          const actual = parseFloat(b.CalculatedSpend?.ActualSpend?.Amount || "0");
          const lim = Math.max(0.01, parseFloat(b.BudgetLimit?.Amount || "1"));
          const pct = Math.min(100, Math.round((actual / lim) * 100));
          return <ProgressBar value={pct} description={`$${actual.toFixed(2)} / $${lim.toFixed(2)}`} status={actual > lim ? "error" : "in-progress"} />;
        },
      },
    ],
    [],
  );
  const ftColumns = useMemo<AwsColumnDef<FreeTierRow>[]>(
    () => [
      { id: "service", header: "Service", alwaysVisible: true, sortValue: (u) => u.service || "", cell: (u) => u.service || "—" },
      { id: "usage", header: "Usage type", sortValue: (u) => u.usageType || "", cell: (u) => u.usageType || "—" },
      { id: "actual", header: "Actual", sortValue: (u) => u.actualUsageAmount ?? 0, cell: (u) => `${u.actualUsageAmount ?? 0} ${u.unit || ""}` },
      { id: "limit", header: "Monthly limit", sortValue: (u) => u.limit ?? 0, cell: (u) => `${u.limit ?? 0} ${u.unit || ""}` },
    ],
    [],
  );

  const costCol = useAwsCollection<CostRow>({
    items: costRows,
    columnDefinitions: costColumns,
    trackBy: (r) => r.id,
    storageKey: "billing.cost",
    filterMode: "property",
    filteringPlaceholder: "Filter cost dimensions",
    filteringProperties: [{ key: "dimension", propertyLabel: "Dimension", getValue: (r) => r.key }],
    resetKey: `${view}:${groupBy}`,
    stickyHeader: false,
    loading: ceQ.isLoading,
    emptyTitle: "No billable resources",
    emptySubtitle: "No billable resources detected yet.",
    tableLabel: "Cost breakdown",
  });

  const budgetsCol = useAwsCollection<BudgetRow>({
    items: budgetsQ.data?.Budgets ?? [],
    columnDefinitions: budgetColumns,
    trackBy: (b) => b.BudgetName || "",
    storageKey: "billing.budgets",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter budgets",
    filteringProperties: [{ key: "name", propertyLabel: "Budget name", getValue: (b) => b.BudgetName }],
    resetKey: view,
    stickyHeader: false,
    loading: budgetsQ.isLoading,
    emptyTitle: "No budgets",
    emptySubtitle: "No budgets configured.",
    tableLabel: "AWS Budgets",
  });
  selectBudgetRef.current = budgetsCol.setSelectedItems;

  const ftCol = useAwsCollection<FreeTierRow>({
    items: ftQ.data?.freeTierUsages ?? [],
    columnDefinitions: ftColumns,
    trackBy: (u) => u.usageType || u.service || "",
    storageKey: "billing.free-tier",
    filterMode: "property",
    filteringPlaceholder: "Filter Free Tier usage",
    filteringProperties: [
      { key: "service", propertyLabel: "Service", getValue: (u) => u.service },
      { key: "usageType", propertyLabel: "Usage type", getValue: (u) => u.usageType },
    ],
    resetKey: view,
    stickyHeader: false,
    loading: ftQ.isLoading,
    emptyTitle: "No Free Tier usage",
    emptySubtitle: "No Free Tier usage reported.",
    tableLabel: "Free Tier usage",
  });

  const [createOpen, setCreateOpen] = useState(false);
  const [deleteBudgetsModal, setDeleteBudgetsModal] = useState<BudgetRow[] | null>(null);
  const [budgetName, setBudgetName] = useState("");
  const [limitAmt, setLimitAmt] = useState("100.00");
  const [busy, setBusy] = useState(false);

  const loadBudgetNotifs = async (bName: string) => {
    try {
      const res = await awsJson<{ Notifications?: Array<{ NotificationType: string; ComparisonOperator: string; Threshold: number }> }>(
        "budgets", "AWSBudgetServiceGateway", "DescribeNotificationsForBudget", { BudgetName: bName }, "1.1", "us-east-1",
      );
      setBudgetNotifs(res.Notifications ?? []);
    } catch {
      setBudgetNotifs([]);
    }
  };

  useEffect(() => {
    if (view !== "budgets" || budgetsCol.selectedItems.length !== 1) {
      clearSplitPanel();
      return;
    }
    const b = budgetsCol.selectedItems[0];
    if (b.BudgetName) void loadBudgetNotifs(b.BudgetName);
    setSplitPanel({
      header: `Budget: ${b.BudgetName || ""}`,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={3}
            items={[
              { label: "Budget name", value: b.BudgetName || "—" },
              { label: "Monthly limit", value: `$${b.BudgetLimit?.Amount || "0.00"}` },
              { label: "Actual spend", value: `$${b.CalculatedSpend?.ActualSpend?.Amount || "0.00"}` },
            ]}
          />
          <SpaceBetween direction="horizontal" size="xs">
            <Input ariaLabel="New monthly limit" value={editLimitVal} onChange={({ detail }) => setEditLimitVal(detail.value)} placeholder={b.BudgetLimit?.Amount || "200.00"} />
            <Button
              disabled={busy || !b.BudgetName || !editLimitVal.trim()}
              onClick={async () => {
                setBusy(true);
                try {
                  await awsJson("budgets", "AWSBudgetServiceGateway", "UpdateBudget", {
                    NewBudget: {
                      BudgetName: b.BudgetName,
                      BudgetType: "COST",
                      TimeUnit: "MONTHLY",
                      BudgetLimit: { Amount: editLimitVal.trim(), Unit: "USD" },
                    },
                  }, "1.1", "us-east-1");
                  setEditLimitVal("");
                  notifySuccess("Updated budget limit");
                  await qc.invalidateQueries({ queryKey: ["billing", "budgets"] });
                } catch (e) {
                  notifyError("Update budget failed", String(e));
                } finally {
                  setBusy(false);
                }
              }}
            >
              Update limit
            </Button>
          </SpaceBetween>
          <SpaceBetween direction="horizontal" size="xs">
            <Input ariaLabel="Alert threshold percent" value={notifThreshold} onChange={({ detail }) => setNotifThreshold(detail.value)} placeholder="80" />
            <Input ariaLabel="Alert email" value={notifEmail} onChange={({ detail }) => setNotifEmail(detail.value)} placeholder="ops@arena.local" />
            <Button
              disabled={busy || !b.BudgetName}
              onClick={async () => {
                setBusy(true);
                try {
                  await awsJson("budgets", "AWSBudgetServiceGateway", "CreateNotification", {
                    BudgetName: b.BudgetName,
                    Notification: {
                      NotificationType: "ACTUAL",
                      ComparisonOperator: "GREATER_THAN",
                      Threshold: Number(notifThreshold || 80),
                      ThresholdType: "PERCENTAGE",
                    },
                    Subscribers: [{ SubscriptionType: "EMAIL", Address: notifEmail.trim() }],
                  }, "1.1", "us-east-1");
                  notifySuccess("Added budget notification");
                  if (b.BudgetName) await loadBudgetNotifs(b.BudgetName);
                } catch (e) {
                  notifyError("Add notification failed", String(e));
                } finally {
                  setBusy(false);
                }
              }}
            >
              Add alert
            </Button>
          </SpaceBetween>
          {budgetNotifs.length > 0 && (
            <Table
              variant="embedded"
              items={budgetNotifs}
              columnDefinitions={[
                { id: "type", header: "Type", cell: (n) => n.NotificationType },
                { id: "cond", header: "Threshold", cell: (n) => `${n.ComparisonOperator} ${n.Threshold}%` },
                {
                  id: "rm",
                  header: "Action",
                  cell: (n) => (
                    <Button
                      variant="inline-link"
                      onClick={async () => {
                        if (!b.BudgetName) return;
                        await awsJson("budgets", "AWSBudgetServiceGateway", "DeleteNotification", {
                          BudgetName: b.BudgetName,
                          Notification: n,
                        }, "1.1", "us-east-1");
                        await loadBudgetNotifs(b.BudgetName);
                      }}
                    >
                      Remove
                    </Button>
                  ),
                },
              ]}
            />
          )}
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, budgetsCol.selectedItems, budgetNotifs, editLimitVal, notifThreshold, notifEmail, busy, setSplitPanel, clearSplitPanel]);

  const handleCreateBudget = async () => {
    setBusy(true);
    try {
      await awsJson("budgets", "AWSBudgetServiceGateway", "CreateBudget", {
        Budget: {
          BudgetName: budgetName.trim(),
          BudgetType: "COST",
          TimeUnit: "MONTHLY",
          BudgetLimit: { Amount: limitAmt.trim(), Unit: "USD" },
        },
      }, "1.1", "us-east-1");
      notifySuccess(`Created budget ${budgetName.trim()}`);
      setCreateOpen(false);
      setBudgetName("");
      qc.invalidateQueries({ queryKey: ["billing", "budgets"] });
    } catch (e) {
      notifyError("Create budget failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const activeErr = view === "cost-explorer" ? ceQ.error : view === "budgets" ? budgetsQ.error : ftQ.error;

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create cost budget"
        description="Track your monthly AWS Arena spend against a defined budget threshold."
        service="billing"
        view="budgets"
        iconId="billing"
        submitLabel="Create budget"
        loading={busy}
        submitDisabled={!budgetName.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreateBudget()}
      >
        <Container header={<Header variant="h2">Budget details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Budget name">
              <Input value={budgetName} onChange={({ detail }) => setBudgetName(detail.value)} placeholder="MonthlyCap" />
            </FormField>
            <FormField label="Monthly limit (USD)">
              <Input value={limitAmt} onChange={({ detail }) => setLimitAmt(detail.value)} placeholder="100.00" />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {activeErr && <AccessDeniedAlert error={activeErr} />}

      {view === "cost-explorer" && (
        <>
          <Header
            variant="h1"
            info={<AwsInfoLink service="billing" view="cost-explorer" />}
            description="Estimated cost analytics, budgets, and Free Tier usage (global — us-east-1)."
            actions={<Button iconName="refresh" onClick={() => qc.invalidateQueries({ queryKey: ["billing"] })}>Refresh</Button>}
          >
            <SpaceBetween direction="horizontal" size="xs">
              <ServiceIcon id="billing" size="sm" />
              <span>Cost Explorer</span>
            </SpaceBetween>
          </Header>
          <Container>
            <KeyValuePairs
              columns={3}
              items={[
                { label: "Current month (est.)", value: <Box variant="awsui-value-large">${totalUSD.toFixed(2)}</Box> },
                { label: "Forecasted month-end", value: <Box variant="awsui-value-large">${parseFloat(forecastQ.data?.Total?.Amount || "0").toFixed(2)}</Box> },
                {
                  label: "Group by",
                  value: (
                    <Select
                      selectedOption={GROUP_OPTS.find((o) => o.value === groupBy) ?? GROUP_OPTS[0]}
                      onChange={({ detail }) => setGroupBy(detail.selectedOption.value || "SERVICE")}
                      options={GROUP_OPTS}
                    />
                  ),
                },
              ]}
            />
          </Container>
          <Table<CostRow>
            {...costCol.tableProps}
            stickyHeader={false}
            header={
              <Header
                variant="h2"
                counter={costCol.headerCounter}
                actions={
                  <SpaceBetween direction="horizontal" size="xs">
                    <Input ariaLabel="Filter by service" value={svcFilter} onChange={({ detail }) => setSvcFilter(detail.value)} placeholder="Service (e.g. EC2)" />
                    <Input ariaLabel="Filter by region" value={regFilter} onChange={({ detail }) => setRegFilter(detail.value)} placeholder="Region (e.g. us-east-1)" />
                  </SpaceBetween>
                }
              >
                Cost breakdown
              </Header>
            }
          />
          <Container
            header={
              <Header
                variant="h2"
                counter={`(${anomalyQ.data?.anomalies.length ?? 0})`}
                actions={
                  <SpaceBetween direction="horizontal" size="xs">
                    <Input ariaLabel="Anomaly monitor name" value={monName} onChange={({ detail }) => setMonName(detail.value)} placeholder="svc-monitor" />
                    <Button
                      disabled={busy || !monName.trim()}
                      onClick={async () => {
                        setBusy(true);
                        try {
                          await awsJson("ce", "AWSInsightsIndexService", "CreateAnomalyMonitor", {
                            AnomalyMonitor: { MonitorName: monName.trim(), MonitorType: "DIMENSIONAL", MonitorDimension: "SERVICE" },
                          }, "1.1", "us-east-1");
                          setMonName("");
                          notifySuccess("Created anomaly monitor");
                          await anomalyQ.refetch();
                        } catch (e) {
                          notifyError("Create monitor failed", String(e));
                        } finally {
                          setBusy(false);
                        }
                      }}
                    >
                      Create monitor
                    </Button>
                  </SpaceBetween>
                }
              >
                Cost Anomaly Detection
              </Header>
            }
          >
            <Table
              variant="embedded"
              items={anomalyQ.data?.anomalies ?? []}
              trackBy="AnomalyId"
              columnDefinitions={[
                { id: "id", header: "Anomaly ID", cell: (a) => a.AnomalyId },
                { id: "svc", header: "Service", cell: (a) => a.RootCauses?.[0]?.Service || "—" },
                { id: "spend", header: "Actual spend", cell: (a) => `$${(a.Impact?.TotalActualSpend ?? 0).toFixed(2)}` },
                { id: "impact", header: "Impact", cell: (a) => `$${(a.Impact?.TotalImpact ?? 0).toFixed(2)}` },
              ]}
              empty={<Box color="text-body-secondary">No cost anomalies detected ({anomalyQ.data?.monitors.length ?? 0} monitor(s) active).</Box>}
            />
          </Container>
        </>
      )}

      {view === "budgets" && (
        <Table<BudgetRow>
          {...budgetsCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={budgetsCol.headerCounter}
              info={<AwsInfoLink service="billing" view="budgets" />}
              description="Estimated cost analytics, budgets, and Free Tier usage (global — us-east-1)."
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => qc.invalidateQueries({ queryKey: ["billing"] })} />
                  <ButtonDropdown
                    disabled={budgetsCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") setDeleteBudgetsModal([...budgetsCol.selectedItems]);
                    }}
                    items={[{ id: "delete", text: budgetsCol.selectedItems.length > 1 ? `Delete (${budgetsCol.selectedItems.length})` : "Delete" }]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>Create budget</Button>
                </SpaceBetween>
              }
            >
              <SpaceBetween direction="horizontal" size="xs">
                <ServiceIcon id="billing" size="sm" />
                <span>AWS Budgets</span>
              </SpaceBetween>
            </Header>
          }
        />
      )}

      {view === "free-tier" && (
        <Table<FreeTierRow>
          {...ftCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={ftCol.headerCounter}
              info={<AwsInfoLink service="billing" view="free-tier" />}
              description="Estimated cost analytics, budgets, and Free Tier usage (global — us-east-1)."
              actions={<Button iconName="refresh" onClick={() => qc.invalidateQueries({ queryKey: ["billing"] })}>Refresh</Button>}
            >
              <SpaceBetween direction="horizontal" size="xs">
                <ServiceIcon id="billing" size="sm" />
                <span>Free Tier Usage</span>
              </SpaceBetween>
            </Header>
          }
        />
      )}

      {view === "cur" && <BillingCurView />}
      {view === "pricing" && <BillingPricingView />}

      <AwsConfirmDeleteModal
        visible={deleteBudgetsModal !== null}
        title={`Delete budget${(deleteBudgetsModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="budget"
        resourceNames={(deleteBudgetsModal ?? []).map((b) => b.BudgetName || "")}
        confirmWord={(deleteBudgetsModal?.length ?? 0) === 1 ? deleteBudgetsModal![0].BudgetName || "delete" : "delete"}
        loading={busy}
        onDismiss={() => setDeleteBudgetsModal(null)}
        onConfirm={async () => {
          const items = deleteBudgetsModal ?? [];
          if (items.length === 0) return;
          setBusy(true);
          try {
            for (const b of items) {
              if (b.BudgetName) await awsJson("budgets", "AWSBudgetServiceGateway", "DeleteBudget", { BudgetName: b.BudgetName }, "1.1", "us-east-1");
            }
            notifySuccess(`Deleted ${items.length} budget(s)`);
            budgetsCol.setSelectedItems([]);
            setDeleteBudgetsModal(null);
            qc.invalidateQueries({ queryKey: ["billing", "budgets"] });
          } catch (e) {
            notifyError("Delete budget failed", e instanceof Error ? e.message : String(e));
          } finally {
            setBusy(false);
          }
        }}
      />
    </SpaceBetween>
  );
}
