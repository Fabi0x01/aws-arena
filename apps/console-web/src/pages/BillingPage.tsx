import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Modal from "@cloudscape-design/components/modal";
import ProgressBar from "@cloudscape-design/components/progress-bar";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface CostGroup {
  Keys?: string[];
  Metrics?: Record<string, { Amount?: string; Unit?: string }>;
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
  const { route } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "budgets" ? "budgets" : route.view === "free-tier" ? "free-tier" : "cost-explorer";
  const [groupBy, setGroupBy] = useState("SERVICE");

  const ceQ = useQuery({
    queryKey: ["billing", "ce", groupBy],
    queryFn: () => {
      const gb = groupBy.startsWith("TAG:")
        ? [{ Type: "TAG", Key: groupBy.slice(4) }]
        : [{ Type: "DIMENSION", Key: groupBy }];
      return awsJson<{ ResultsByTime?: Array<{ Groups?: CostGroup[] }> }>(
        "ce", "AWSInsightsIndexService", "GetCostAndUsage",
        { Granularity: "MONTHLY", Metrics: ["UnblendedCost", "BlendedCost"], GroupBy: gb },
        "1.1", "us-east-1",
      );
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
  const budgetsCol = useResourceCollection({ items: budgetsQ.data?.Budgets ?? [], filterText: (b) => b.BudgetName || "", resetKey: view });

  const [createOpen, setCreateOpen] = useState(false);
  const [budgetName, setBudgetName] = useState("");
  const [limitAmt, setLimitAmt] = useState("100.00");
  const [busy, setBusy] = useState(false);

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

  const handleDeleteBudget = async (name: string) => {
    setBusy(true);
    try {
      await awsJson("budgets", "AWSBudgetServiceGateway", "DeleteBudget", { BudgetName: name }, "1.1", "us-east-1");
      notifySuccess(`Deleted budget ${name}`);
      qc.invalidateQueries({ queryKey: ["billing", "budgets"] });
    } catch (e) {
      notifyError("Delete budget failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const activeErr = view === "cost-explorer" ? ceQ.error : view === "budgets" ? budgetsQ.error : ftQ.error;

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Estimated cost analytics, budgets, and Free Tier usage (global — us-east-1)."
        actions={
          view === "budgets" ? (
            <Button variant="primary" onClick={() => setCreateOpen(true)}>Create budget</Button>
          ) : (
            <Button iconName="refresh" onClick={() => qc.invalidateQueries({ queryKey: ["billing"] })}>Refresh</Button>
          )
        }
      >
        <SpaceBetween direction="horizontal" size="xs">
          <ServiceIcon id="billing" size="sm" />
          <span>{view === "cost-explorer" ? "Cost Explorer" : view === "budgets" ? "AWS Budgets" : "Free Tier Usage"}</span>
        </SpaceBetween>
      </Header>

      {activeErr && <AccessDeniedAlert error={activeErr} />}

      {view === "cost-explorer" && (
        <SpaceBetween size="m">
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
          <Table
            loading={ceQ.isLoading}
            items={groups.map((g, i) => ({ id: (g.Keys ?? [String(i)]).join("/"), key: (g.Keys ?? []).join(" / "), amount: g.Metrics?.UnblendedCost?.Amount || "0.00" }))}
            trackBy="id"
            empty={<Box textAlign="center" color="text-body-secondary">No billable resources detected yet.</Box>}
            columnDefinitions={[
              { id: "key", header: "Dimension", cell: (r) => r.key },
              { id: "amt", header: "UnblendedCost (USD)", cell: (r) => `$${r.amount}` },
            ]}
          />
        </SpaceBetween>
      )}

      {view === "budgets" && (
        <Table
          loading={budgetsQ.isLoading}
          items={budgetsCol.pageItems}
          trackBy="BudgetName"
          filter={budgetsCol.filterControl("Filter budgets")}
          pagination={budgetsCol.paginationControl()}
          preferences={budgetsCol.preferencesControl()}
          empty={<Box textAlign="center" color="text-body-secondary">No budgets configured.</Box>}
          columnDefinitions={[
            { id: "name", header: "Budget name", cell: (b) => b.BudgetName || "—" },
            { id: "limit", header: "Limit", cell: (b) => `$${b.BudgetLimit?.Amount || "0.00"}` },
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
            { id: "actions", header: "Actions", cell: (b) => b.BudgetName ? <Button disabled={busy} onClick={() => void handleDeleteBudget(b.BudgetName!)}>Delete</Button> : null },
          ]}
        />
      )}

      {view === "free-tier" && (
        <Table
          loading={ftQ.isLoading}
          items={ftQ.data?.freeTierUsages ?? []}
          trackBy="usageType"
          empty={<Box textAlign="center" color="text-body-secondary">No Free Tier usage reported.</Box>}
          columnDefinitions={[
            { id: "service", header: "Service", cell: (u) => u.service || "—" },
            { id: "usage", header: "Usage type", cell: (u) => u.usageType || "—" },
            { id: "actual", header: "Actual", cell: (u) => `${u.actualUsageAmount ?? 0} ${u.unit || ""}` },
            { id: "limit", header: "Monthly limit", cell: (u) => `${u.limit ?? 0} ${u.unit || ""}` },
          ]}
        />
      )}

      {createOpen && (
        <Modal
          visible
          onDismiss={() => setCreateOpen(false)}
          header="Create cost budget"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" onClick={() => setCreateOpen(false)}>Cancel</Button>
                <Button variant="primary" loading={busy} disabled={!budgetName.trim()} onClick={() => void handleCreateBudget()}>Create budget</Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <FormField label="Budget name"><Input value={budgetName} onChange={({ detail }) => setBudgetName(detail.value)} placeholder="MonthlyCap" /></FormField>
            <FormField label="Monthly limit (USD)"><Input value={limitAmt} onChange={({ detail }) => setLimitAmt(detail.value)} placeholder="100.00" /></FormField>
          </SpaceBetween>
        </Modal>
      )}
    </SpaceBetween>
  );
}
