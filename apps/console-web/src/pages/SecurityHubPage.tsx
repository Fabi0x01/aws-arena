import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Badge from "@cloudscape-design/components/badge";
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
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { awsRest, prettyJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";

interface FindingRow {
  Id: string;
  ProductArn: string;
  GeneratorId: string;
  Title: string;
  Severity?: { Label?: string };
  Compliance?: { Status?: string };
  Workflow?: { Status?: string };
}

interface ControlRow {
  StandardsControlArn: string;
  ControlId: string;
  Title: string;
  ControlStatus: string;
  SeverityRating: string;
}

interface StandardDef {
  StandardsArn: string;
  Name: string;
}

interface StandardSub {
  StandardsSubscriptionArn: string;
  StandardsArn: string;
  StandardsStatus: string;
}

interface InsightRow {
  InsightArn: string;
  Name: string;
  GroupByAttribute: string;
  ResultValuesCount?: Record<string, number>;
}

interface InsightResultVal {
  GroupByAttributeValue: string;
  Count: number;
}

const GROUP_BY_OPTIONS = [
  { label: "SeverityLabel", value: "SeverityLabel" },
  { label: "ComplianceStatus", value: "ComplianceStatus" },
  { label: "WorkflowStatus", value: "WorkflowStatus" },
  { label: "GeneratorId", value: "GeneratorId" },
  { label: "ResourceType", value: "ResourceType" },
];

export function SecurityHubPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "standards" ? "standards" : route.view === "insights" ? "insights" : "findings";
  useLayoutContentType(view === "insights" ? "default" : "table");

  const hubQ = useQuery({
    queryKey: ["securityhub", "hub", activeRegion],
    queryFn: () => awsRest<{ HubArn?: string }>("securityhub", "DescribeHub", "GET", "/accounts", { region: activeRegion, parseJson: true }),
    retry: false,
  });
  const enabled = hubQ.isSuccess;

  const findingsQ = useQuery({
    queryKey: ["securityhub", "findings", activeRegion],
    queryFn: () => awsRest<{ Findings?: FindingRow[] }>("securityhub", "GetFindings", "POST", "/findings", { body: {}, region: activeRegion, parseJson: true }),
    enabled,
  });
  const standardsQ = useQuery({
    queryKey: ["securityhub", "standards-catalog", activeRegion],
    queryFn: () => awsRest<{ Standards?: StandardDef[] }>("securityhub", "DescribeStandards", "GET", "/standards", { region: activeRegion, parseJson: true }),
    enabled: enabled && view === "standards",
  });
  const subsQ = useQuery({
    queryKey: ["securityhub", "standards-subs", activeRegion],
    queryFn: () => awsRest<{ StandardsSubscriptions?: StandardSub[] }>("securityhub", "GetEnabledStandards", "GET", "/standards/subscriptions", { region: activeRegion, parseJson: true }),
    enabled: enabled && view === "standards",
  });
  const controlsQ = useQuery({
    queryKey: ["securityhub", "controls", activeRegion],
    queryFn: () => {
      const fsbpArn = `arn:aws:securityhub:${activeRegion}::standards/aws-foundational-security-best-practices/v/1.0.0`;
      return awsRest<{ Controls?: ControlRow[] }>(
        "securityhub",
        "DescribeStandardsControls",
        "POST",
        `/standards/controls/${encodeURIComponent(fsbpArn)}`,
        { body: {}, region: activeRegion, parseJson: true },
      );
    },
    enabled: enabled && view === "standards",
  });
  const insightsQ = useQuery({
    queryKey: ["securityhub", "insights", activeRegion],
    queryFn: () => awsRest<{ Insights?: InsightRow[] }>("securityhub", "GetInsights", "POST", "/insights/get", { body: {}, region: activeRegion, parseJson: true }),
    enabled: enabled && view === "insights",
  });

  const [busy, setBusy] = useState(false);
  const [createInsightOpen, setCreateInsightOpen] = useState(false);
  const [insightName, setInsightName] = useState("");
  const [insightGroupBy, setInsightGroupBy] = useState("SeverityLabel");
  const [deleteInsight, setDeleteInsight] = useState<InsightRow | null>(null);
  const [activeInsightArn, setActiveInsightArn] = useState<string>("");
  const [insightResults, setInsightResults] = useState<InsightResultVal[] | null>(null);
  const selectFindingRef = useRef<((items: readonly FindingRow[]) => void) | null>(null);

  const handleUpdateWorkflowMany = async (rows: FindingRow[], status: "SUPPRESSED" | "RESOLVED" | "NEW" | "NOTIFIED") => {
    if (rows.length === 0) return;
    setBusy(true);
    try {
      await awsRest("securityhub", "BatchUpdateFindings", "PATCH", "/findings/batchupdate", {
        body: {
          FindingIdentifiers: rows.map((f) => ({ Id: f.Id, ProductArn: f.ProductArn })),
          Workflow: { Status: status },
        },
        region: activeRegion,
        parseJson: true,
      });
      notifySuccess(`Updated ${rows.length} finding(s) to ${status}`);
      qc.invalidateQueries({ queryKey: ["securityhub", "findings"] });
    } catch (e) {
      notifyError("Update finding failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleToggleControl = async (c: ControlRow) => {
    setBusy(true);
    const next = c.ControlStatus === "ENABLED" ? "DISABLED" : "ENABLED";
    try {
      await awsRest("securityhub", "UpdateStandardsControl", "PATCH", `/standards/control/${encodeURIComponent(c.StandardsControlArn)}`, {
        body: { ControlStatus: next, DisabledReason: next === "DISABLED" ? "Disabled in console" : "" },
        region: activeRegion,
        parseJson: true,
      });
      notifySuccess(`${c.ControlId} set to ${next}`);
      qc.invalidateQueries({ queryKey: ["securityhub"] });
    } catch (e) {
      notifyError("Update control failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleToggleStandard = async (std: StandardDef, sub?: StandardSub) => {
    setBusy(true);
    try {
      if (sub) {
        await awsRest("securityhub", "BatchDisableStandards", "POST", "/standards/deregister", {
          body: { StandardsSubscriptionArns: [sub.StandardsSubscriptionArn] },
          region: activeRegion,
          parseJson: true,
        });
        notifySuccess(`Disabled ${std.Name}`);
      } else {
        await awsRest("securityhub", "BatchEnableStandards", "POST", "/standards/register", {
          body: { StandardsSubscriptionRequests: [{ StandardsArn: std.StandardsArn }] },
          region: activeRegion,
          parseJson: true,
        });
        notifySuccess(`Enabled ${std.Name}`);
      }
      await qc.invalidateQueries({ queryKey: ["securityhub"] });
    } catch (e) {
      notifyError("Update standard failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleCreateInsight = async () => {
    if (!insightName.trim()) return;
    setBusy(true);
    try {
      await awsRest("securityhub", "CreateInsight", "POST", "/insights", {
        body: { Name: insightName.trim(), GroupByAttribute: insightGroupBy, Filters: {} },
        region: activeRegion,
        parseJson: true,
      });
      notifySuccess(`Created insight ${insightName.trim()}`);
      setCreateInsightOpen(false);
      setInsightName("");
      await qc.invalidateQueries({ queryKey: ["securityhub", "insights"] });
    } catch (e) {
      notifyError("CreateInsight failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleLoadInsightResults = async (ins: InsightRow) => {
    setActiveInsightArn(ins.InsightArn);
    if (ins.ResultValuesCount) {
      setInsightResults(Object.entries(ins.ResultValuesCount).map(([k, v]) => ({ GroupByAttributeValue: k, Count: v })));
      return;
    }
    setBusy(true);
    try {
      const res = await awsRest<{ InsightResults?: { ResultValues?: InsightResultVal[] } }>(
        "securityhub",
        "GetInsightResults",
        "GET",
        `/insights/results/${ins.InsightArn}`,
        { region: activeRegion, parseJson: true },
      );
      setInsightResults(res.InsightResults?.ResultValues ?? []);
    } catch (e) {
      notifyError("GetInsightResults failed", e instanceof Error ? e.message : String(e));
      setInsightResults([]);
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteInsight = async () => {
    if (!deleteInsight) return;
    setBusy(true);
    try {
      await awsRest("securityhub", "DeleteInsight", "DELETE", `/insights/${deleteInsight.InsightArn}`, {
        region: activeRegion,
        parseJson: true,
      });
      notifySuccess(`Deleted insight ${deleteInsight.Name}`);
      if (activeInsightArn === deleteInsight.InsightArn) {
        setActiveInsightArn("");
        setInsightResults(null);
      }
      setDeleteInsight(null);
      await qc.invalidateQueries({ queryKey: ["securityhub", "insights"] });
    } catch (e) {
      notifyError("DeleteInsight failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const findingColumns = useMemo<AwsColumnDef<FindingRow>[]>(
    () => [
      {
        id: "ctrl",
        header: "Control",
        alwaysVisible: true,
        sortValue: (f) => f.GeneratorId,
        cell: (f) => <Link onFollow={() => selectFindingRef.current?.([f])}>{f.GeneratorId}</Link>,
      },
      { id: "title", header: "Title", sortValue: (f) => f.Title, cell: (f) => f.Title },
      {
        id: "sev",
        header: "Severity",
        sortValue: (f) => f.Severity?.Label || "MEDIUM",
        cell: (f) => <Badge color={f.Severity?.Label === "CRITICAL" || f.Severity?.Label === "HIGH" ? "red" : "blue"}>{f.Severity?.Label || "MEDIUM"}</Badge>,
      },
      {
        id: "compliance",
        header: "Compliance",
        sortValue: (f) => f.Compliance?.Status || "PASSED",
        cell: (f) =>
          f.Compliance?.Status === "FAILED"
            ? <StatusIndicator type="error">FAILED</StatusIndicator>
            : <StatusIndicator type="success">{f.Compliance?.Status || "PASSED"}</StatusIndicator>,
      },
      { id: "wf", header: "Workflow", sortValue: (f) => f.Workflow?.Status || "NEW", cell: (f) => f.Workflow?.Status || "NEW" },
      {
        id: "actions",
        header: "Actions",
        cell: (f) => (
          <SpaceBetween direction="horizontal" size="xs">
            <Button disabled={busy} onClick={() => void handleUpdateWorkflowMany([f], "SUPPRESSED")}>Suppress</Button>
            <Button disabled={busy} onClick={() => void handleUpdateWorkflowMany([f], "RESOLVED")}>Resolve</Button>
          </SpaceBetween>
        ),
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [busy, activeRegion],
  );

  const controlColumns = useMemo<AwsColumnDef<ControlRow>[]>(
    () => [
      { id: "id", header: "Control ID", alwaysVisible: true, sortValue: (c) => c.ControlId, cell: (c) => c.ControlId },
      { id: "title", header: "Title", sortValue: (c) => c.Title, cell: (c) => c.Title },
      { id: "sev", header: "Severity", sortValue: (c) => c.SeverityRating, cell: (c) => c.SeverityRating },
      { id: "status", header: "Status", sortValue: (c) => c.ControlStatus, cell: (c) => <StatusIndicator type={c.ControlStatus === "ENABLED" ? "success" : "stopped"}>{c.ControlStatus}</StatusIndicator> },
      {
        id: "actions",
        header: "Actions",
        cell: (c) => (
          <Button disabled={busy} onClick={() => void handleToggleControl(c)}>
            {c.ControlStatus === "ENABLED" ? "Disable" : "Enable"}
          </Button>
        ),
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [busy, activeRegion],
  );

  const insightColumns = useMemo<AwsColumnDef<InsightRow>[]>(
    () => [
      {
        id: "name",
        header: "Insight name",
        alwaysVisible: true,
        sortValue: (i) => i.Name,
        cell: (i) => <Link onFollow={() => void handleLoadInsightResults(i)}>{i.Name}</Link>,
      },
      { id: "group", header: "Group by", sortValue: (i) => i.GroupByAttribute, cell: (i) => i.GroupByAttribute },
      {
        id: "arn",
        header: "ARN",
        cell: (i) => <AwsCopyableValue value={i.InsightArn} copyLabel="Insight ARN" />,
      },
      {
        id: "actions",
        header: "Actions",
        cell: (i) => (
          <SpaceBetween direction="horizontal" size="xs">
            <Button disabled={busy} onClick={() => void handleLoadInsightResults(i)}>View results</Button>
            {!i.InsightArn.includes("/default/") && (
              <Button disabled={busy} onClick={() => setDeleteInsight(i)}>Delete</Button>
            )}
          </SpaceBetween>
        ),
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [busy, activeRegion],
  );

  const findingsCol = useAwsCollection<FindingRow>({
    items: findingsQ.data?.Findings ?? [],
    columnDefinitions: findingColumns,
    trackBy: (f) => f.Id,
    storageKey: "securityhub.findings",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter findings",
    filteringProperties: [
      { key: "control", propertyLabel: "Control", getValue: (f) => f.GeneratorId },
      { key: "title", propertyLabel: "Title", getValue: (f) => f.Title },
      { key: "severity", propertyLabel: "Severity", getValue: (f) => f.Severity?.Label || "MEDIUM" },
      { key: "compliance", propertyLabel: "Compliance", getValue: (f) => f.Compliance?.Status || "PASSED" },
      { key: "workflow", propertyLabel: "Workflow", getValue: (f) => f.Workflow?.Status || "NEW" },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: findingsQ.isLoading,
    emptyTitle: "No findings",
    emptySubtitle: "No findings reported.",
    tableLabel: "Security Hub findings",
  });
  selectFindingRef.current = findingsCol.setSelectedItems;

  const controlsCol = useAwsCollection<ControlRow>({
    items: controlsQ.data?.Controls ?? [],
    columnDefinitions: controlColumns,
    trackBy: (c) => c.ControlId,
    storageKey: "securityhub.controls",
    filterMode: "property",
    filteringPlaceholder: "Filter controls",
    filteringProperties: [
      { key: "id", propertyLabel: "Control ID", getValue: (c) => c.ControlId },
      { key: "title", propertyLabel: "Title", getValue: (c) => c.Title },
      { key: "severity", propertyLabel: "Severity", getValue: (c) => c.SeverityRating },
      { key: "status", propertyLabel: "Status", getValue: (c) => c.ControlStatus },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: controlsQ.isLoading,
    emptyTitle: "No controls",
    emptySubtitle: "No standards controls found.",
    tableLabel: "Security Hub controls",
  });

  const insightsCol = useAwsCollection<InsightRow>({
    items: insightsQ.data?.Insights ?? [],
    columnDefinitions: insightColumns,
    trackBy: (i) => i.InsightArn,
    storageKey: "securityhub.insights",
    filterMode: "property",
    filteringPlaceholder: "Filter insights",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (i) => i.Name },
      { key: "groupBy", propertyLabel: "Group by", getValue: (i) => i.GroupByAttribute },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: insightsQ.isLoading,
    emptyTitle: "No insights",
    emptySubtitle: "Create a custom insight to group security findings.",
    tableLabel: "Security Hub insights",
  });

  useEffect(() => {
    if (view !== "findings" || findingsCol.selectedItems.length !== 1) {
      clearSplitPanel();
      return;
    }
    const f = findingsCol.selectedItems[0];
    setSplitPanel({
      header: `Finding: ${f.GeneratorId}`,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Finding ID", value: <AwsCopyableValue value={f.Id} copyLabel="Finding ID" /> },
              { label: "Control", value: f.GeneratorId },
              { label: "Severity", value: f.Severity?.Label || "MEDIUM" },
              { label: "Compliance", value: f.Compliance?.Status || "PASSED" },
              { label: "Workflow", value: f.Workflow?.Status || "NEW" },
              { label: "Product ARN", value: <AwsCopyableValue value={f.ProductArn} copyLabel="Product ARN" /> },
            ]}
          />
          <pre className="aws-mono" style={{ margin: 0, fontSize: 12, overflowX: "auto", maxHeight: 280 }}>
            {prettyJson(f)}
          </pre>
        </SpaceBetween>
      ),
    });
  }, [view, findingsCol.selectedItems, setSplitPanel, clearSplitPanel]);

  const handleEnable = async () => {
    setBusy(true);
    try {
      await awsRest("securityhub", "EnableSecurityHub", "POST", "/accounts", { body: { EnableDefaultStandards: true }, region: activeRegion, parseJson: true });
      notifySuccess("Enabled AWS Security Hub");
      qc.invalidateQueries({ queryKey: ["securityhub"] });
    } catch (e) {
      notifyError("Enable Security Hub failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const allFindings = findingsQ.data?.Findings ?? [];
  const activeFindings = allFindings.filter((f) => f.Workflow?.Status !== "SUPPRESSED" && f.Workflow?.Status !== "RESOLVED");
  const passedCount = activeFindings.filter((f) => f.Compliance?.Status !== "FAILED").length;
  const securityScore = activeFindings.length > 0 ? Math.round((passedCount * 100) / activeFindings.length) : 100;

  const bySev: Record<string, number> = {};
  for (const f of allFindings) {
    if (f.Compliance?.Status === "FAILED") {
      const s = f.Severity?.Label || "MEDIUM";
      bySev[s] = (bySev[s] || 0) + 1;
    }
  }

  const subByStd = new Map<string, StandardSub>();
  for (const sub of subsQ.data?.StandardsSubscriptions ?? []) {
    subByStd.set(sub.StandardsArn, sub);
  }

  return (
    <SpaceBetween size="l">
      {!hubQ.isLoading && !enabled && (
        <>
          <Header
            variant="h1"
            info={<AwsInfoLink service="securityhub" view={view} />}
            description="Automated FSBP v1.0.0 and CIS v1.4.0 security posture checks."
            actions={<Button variant="primary" loading={busy} onClick={() => void handleEnable()}>Enable Security Hub</Button>}
          >
            AWS Security Hub
          </Header>
          <Container>
            <SpaceBetween size="m">
              <Box variant="p">Security Hub is not enabled in {activeRegion}. Enable it to evaluate live FSBP and CIS controls.</Box>
              <Button variant="primary" loading={busy} onClick={() => void handleEnable()}>Enable Security Hub</Button>
            </SpaceBetween>
          </Container>
        </>
      )}

      {(findingsQ.error || controlsQ.error || standardsQ.error || insightsQ.error) && (
        <AccessDeniedAlert error={findingsQ.error || controlsQ.error || standardsQ.error || insightsQ.error} />
      )}

      {enabled && view === "findings" && (
        <Table<FindingRow>
          {...findingsCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={findingsCol.headerCounter}
              info={<AwsInfoLink service="securityhub" view="findings" />}
              description="Automated FSBP v1.0.0 and CIS v1.4.0 security posture checks."
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => qc.invalidateQueries({ queryKey: ["securityhub"] })} />
                  <ButtonDropdown
                    disabled={findingsCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "SUPPRESSED" || detail.id === "RESOLVED" || detail.id === "NEW" || detail.id === "NOTIFIED") {
                        void handleUpdateWorkflowMany(findingsCol.selectedItems, detail.id);
                      }
                    }}
                    items={[
                      { id: "NOTIFIED", text: "Mark as notified" },
                      { id: "SUPPRESSED", text: "Mark as suppressed" },
                      { id: "RESOLVED", text: "Mark as resolved" },
                      { id: "NEW", text: "Reset to new" },
                    ]}
                  >
                    Workflow status
                  </ButtonDropdown>
                </SpaceBetween>
              }
            >
              AWS Security Hub
            </Header>
          }
        />
      )}

      {enabled && view === "standards" && (
        <SpaceBetween size="l">
          <Header
            variant="h1"
            info={<AwsInfoLink service="securityhub" view="standards" />}
            description="Security standards subscriptions and control posture score."
            actions={<Button iconName="refresh" onClick={() => qc.invalidateQueries({ queryKey: ["securityhub"] })}>Refresh</Button>}
          >
            Security standards
          </Header>
          <Container header={<Header variant="h2">Security score</Header>}>
            <ProgressBar
              value={securityScore}
              label="Overall compliance score"
              additionalInfo={`${passedCount} of ${activeFindings.length} active checks passed`}
              description="Calculated from enabled standards and active findings."
            />
          </Container>
          <Container header={<Header variant="h2">Standards subscriptions</Header>}>
            <SpaceBetween size="s">
              {(standardsQ.data?.Standards ?? []).map((std) => {
                const sub = subByStd.get(std.StandardsArn);
                return (
                  <Box key={std.StandardsArn}>
                    <SpaceBetween direction="horizontal" size="m">
                      <Box fontWeight="bold">{std.Name}</Box>
                      <StatusIndicator type={sub ? "success" : "stopped"}>
                        {sub ? sub.StandardsStatus : "DISABLED"}
                      </StatusIndicator>
                      <Button disabled={busy} onClick={() => void handleToggleStandard(std, sub)}>
                        {sub ? "Disable standard" : "Enable standard"}
                      </Button>
                    </SpaceBetween>
                  </Box>
                );
              })}
            </SpaceBetween>
          </Container>
          <Table<ControlRow>
            {...controlsCol.tableProps}
            stickyHeader={false}
            header={<Header variant="h2" counter={controlsCol.headerCounter}>Standards controls</Header>}
          />
        </SpaceBetween>
      )}

      {enabled && view === "insights" && (
        <SpaceBetween size="l">
          <Header
            variant="h1"
            info={<AwsInfoLink service="securityhub" view="insights" />}
            description="Group and analyze findings using built-in and custom insights."
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => qc.invalidateQueries({ queryKey: ["securityhub"] })}>Refresh</Button>
                <Button variant="primary" onClick={() => setCreateInsightOpen(true)}>Create insight</Button>
              </SpaceBetween>
            }
          >
            Security Hub insights
          </Header>
          <Container header={<Header variant="h2">Failed findings by severity</Header>}>
            <SpaceBetween direction="horizontal" size="l">
              {["CRITICAL", "HIGH", "MEDIUM", "LOW"].map((sev) => (
                <Box key={sev}>
                  <Box variant="awsui-key-label">{sev}</Box>
                  <Box variant="awsui-value-large">{bySev[sev] || 0}</Box>
                </Box>
              ))}
            </SpaceBetween>
          </Container>
          <Table<InsightRow>
            {...insightsCol.tableProps}
            stickyHeader={false}
            header={<Header variant="h2" counter={insightsCol.headerCounter}>Saved insights</Header>}
          />
          {insightResults && (
            <Container header={<Header variant="h2">Insight results</Header>}>
              {insightResults.length === 0 ? (
                <Box color="text-body-secondary">No matching findings for this insight.</Box>
              ) : (
                <KeyValuePairs
                  columns={3}
                  items={insightResults.map((rv) => ({ label: rv.GroupByAttributeValue, value: String(rv.Count) }))}
                />
              )}
            </Container>
          )}
          <Modal
            visible={createInsightOpen}
            onDismiss={() => setCreateInsightOpen(false)}
            header="Create custom insight"
            footer={
              <Box float="right">
                <SpaceBetween direction="horizontal" size="xs">
                  <Button variant="link" onClick={() => setCreateInsightOpen(false)}>Cancel</Button>
                  <Button variant="primary" loading={busy} disabled={!insightName.trim()} onClick={() => void handleCreateInsight()}>
                    Create insight
                  </Button>
                </SpaceBetween>
              </Box>
            }
          >
            <SpaceBetween size="m">
              <FormField label="Insight name">
                <Input value={insightName} onChange={({ detail }) => setInsightName(detail.value)} placeholder="Findings by compliance status" />
              </FormField>
              <FormField label="Group by attribute">
                <Select
                  selectedOption={GROUP_BY_OPTIONS.find((o) => o.value === insightGroupBy) ?? GROUP_BY_OPTIONS[0]}
                  onChange={({ detail }) => setInsightGroupBy(detail.selectedOption.value || "SeverityLabel")}
                  options={GROUP_BY_OPTIONS}
                />
              </FormField>
            </SpaceBetween>
          </Modal>
          <AwsConfirmDeleteModal
            visible={deleteInsight !== null}
            title="Delete insight"
            resourceType="insight"
            resourceNames={deleteInsight ? [deleteInsight.Name] : []}
            loading={busy}
            onDismiss={() => setDeleteInsight(null)}
            onConfirm={() => void handleDeleteInsight()}
          />
        </SpaceBetween>
      )}
    </SpaceBetween>
  );
}
