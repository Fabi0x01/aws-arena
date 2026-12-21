import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Container from "@cloudscape-design/components/container";
import Header from "@cloudscape-design/components/header";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { awsRest, prettyJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsCopyableValue,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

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
    enabled: enabled && (view === "findings" || view === "insights"),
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

  const [busy, setBusy] = useState(false);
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

  const bySev: Record<string, number> = {};
  for (const f of findingsQ.data?.Findings ?? []) {
    if (f.Compliance?.Status === "FAILED") {
      const s = f.Severity?.Label || "MEDIUM";
      bySev[s] = (bySev[s] || 0) + 1;
    }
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
            <SpaceBetween direction="horizontal" size="xs">
              <ServiceIcon id="securityhub" size="sm" />
              <span>AWS Security Hub</span>
            </SpaceBetween>
          </Header>
          <Container>
            <SpaceBetween size="m">
              <Box variant="p">Security Hub is not enabled in {activeRegion}. Enable it to evaluate live FSBP and CIS controls.</Box>
              <Button variant="primary" loading={busy} onClick={() => void handleEnable()}>Enable Security Hub</Button>
            </SpaceBetween>
          </Container>
        </>
      )}

      {(findingsQ.error || controlsQ.error) && <AccessDeniedAlert error={findingsQ.error || controlsQ.error} />}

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
              <SpaceBetween direction="horizontal" size="xs">
                <ServiceIcon id="securityhub" size="sm" />
                <span>AWS Security Hub</span>
              </SpaceBetween>
            </Header>
          }
        />
      )}

      {enabled && view === "standards" && (
        <Table<ControlRow>
          {...controlsCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={controlsCol.headerCounter}
              info={<AwsInfoLink service="securityhub" view="standards" />}
              description="Automated FSBP v1.0.0 and CIS v1.4.0 security posture checks."
              actions={<Button iconName="refresh" onClick={() => qc.invalidateQueries({ queryKey: ["securityhub"] })}>Refresh</Button>}
            >
              <SpaceBetween direction="horizontal" size="xs">
                <ServiceIcon id="securityhub" size="sm" />
                <span>AWS Security Hub</span>
              </SpaceBetween>
            </Header>
          }
        />
      )}

      {enabled && view === "insights" && (
        <>
          <Header
            variant="h1"
            info={<AwsInfoLink service="securityhub" view="insights" />}
            description="Automated FSBP v1.0.0 and CIS v1.4.0 security posture checks."
            actions={<Button iconName="refresh" onClick={() => qc.invalidateQueries({ queryKey: ["securityhub"] })}>Refresh</Button>}
          >
            <SpaceBetween direction="horizontal" size="xs">
              <ServiceIcon id="securityhub" size="sm" />
              <span>AWS Security Hub</span>
            </SpaceBetween>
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
        </>
      )}
    </SpaceBetween>
  );
}
