import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import Header from "@cloudscape-design/components/header";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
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
  const { route, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "standards" ? "standards" : route.view === "insights" ? "insights" : "findings";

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

  const findingsCol = useResourceCollection({
    items: findingsQ.data?.Findings ?? [],
    filterText: (f) => `${f.GeneratorId} ${f.Title} ${f.Severity?.Label || ""} ${f.Compliance?.Status || ""}`,
    resetKey: activeRegion,
  });
  const controlsCol = useResourceCollection({
    items: controlsQ.data?.Controls ?? [],
    filterText: (c) => `${c.ControlId} ${c.Title} ${c.ControlStatus}`,
    resetKey: activeRegion,
  });

  const [busy, setBusy] = useState(false);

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

  const handleUpdateWorkflow = async (f: FindingRow, status: "SUPPRESSED" | "RESOLVED") => {
    setBusy(true);
    try {
      await awsRest("securityhub", "BatchUpdateFindings", "PATCH", "/findings/batchupdate", {
        body: {
          FindingIdentifiers: [{ Id: f.Id, ProductArn: f.ProductArn }],
          Workflow: { Status: status },
        },
        region: activeRegion,
        parseJson: true,
      });
      notifySuccess(`Updated ${f.GeneratorId} to ${status}`);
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

  const bySev: Record<string, number> = {};
  for (const f of findingsQ.data?.Findings ?? []) {
    if (f.Compliance?.Status === "FAILED") {
      const s = f.Severity?.Label || "MEDIUM";
      bySev[s] = (bySev[s] || 0) + 1;
    }
  }

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Automated FSBP v1.0.0 and CIS v1.4.0 security posture checks."
        actions={
          enabled ? (
            <Button iconName="refresh" onClick={() => qc.invalidateQueries({ queryKey: ["securityhub"] })}>Refresh</Button>
          ) : (
            <Button variant="primary" loading={busy} onClick={() => void handleEnable()}>Enable Security Hub</Button>
          )
        }
      >
        <SpaceBetween direction="horizontal" size="xs">
          <ServiceIcon id="securityhub" size="sm" />
          <span>AWS Security Hub</span>
        </SpaceBetween>
      </Header>

      {!hubQ.isLoading && !enabled && (
        <Container>
          <SpaceBetween size="m">
            <Box variant="p">Security Hub is not enabled in {activeRegion}. Enable it to evaluate live FSBP and CIS controls.</Box>
            <Button variant="primary" loading={busy} onClick={() => void handleEnable()}>Enable Security Hub</Button>
          </SpaceBetween>
        </Container>
      )}

      {(findingsQ.error || controlsQ.error) && <AccessDeniedAlert error={findingsQ.error || controlsQ.error} />}

      {enabled && view === "findings" && (
        <Table
          loading={findingsQ.isLoading}
          items={findingsCol.pageItems}
          trackBy="Id"
          filter={findingsCol.filterControl("Filter findings")}
          pagination={findingsCol.paginationControl()}
          preferences={findingsCol.preferencesControl()}
          empty={<Box textAlign="center" color="text-body-secondary">No findings reported.</Box>}
          columnDefinitions={[
            { id: "ctrl", header: "Control", cell: (f) => f.GeneratorId },
            { id: "title", header: "Title", cell: (f) => f.Title },
            {
              id: "sev",
              header: "Severity",
              cell: (f) => <Badge color={f.Severity?.Label === "CRITICAL" || f.Severity?.Label === "HIGH" ? "red" : "blue"}>{f.Severity?.Label || "MEDIUM"}</Badge>,
            },
            {
              id: "compliance",
              header: "Compliance",
              cell: (f) => f.Compliance?.Status === "FAILED"
                ? <StatusIndicator type="error">FAILED</StatusIndicator>
                : <StatusIndicator type="success">{f.Compliance?.Status || "PASSED"}</StatusIndicator>,
            },
            { id: "wf", header: "Workflow", cell: (f) => f.Workflow?.Status || "NEW" },
            {
              id: "actions",
              header: "Actions",
              cell: (f) => (
                <SpaceBetween direction="horizontal" size="xs">
                  <Button disabled={busy} onClick={() => void handleUpdateWorkflow(f, "SUPPRESSED")}>Suppress</Button>
                  <Button disabled={busy} onClick={() => void handleUpdateWorkflow(f, "RESOLVED")}>Resolve</Button>
                </SpaceBetween>
              ),
            },
          ]}
        />
      )}

      {enabled && view === "standards" && (
        <Table
          loading={controlsQ.isLoading}
          items={controlsCol.pageItems}
          trackBy="ControlId"
          filter={controlsCol.filterControl("Filter controls")}
          pagination={controlsCol.paginationControl()}
          preferences={controlsCol.preferencesControl()}
          columnDefinitions={[
            { id: "id", header: "Control ID", cell: (c) => c.ControlId },
            { id: "title", header: "Title", cell: (c) => c.Title },
            { id: "sev", header: "Severity", cell: (c) => c.SeverityRating },
            { id: "status", header: "Status", cell: (c) => <StatusIndicator type={c.ControlStatus === "ENABLED" ? "success" : "stopped"}>{c.ControlStatus}</StatusIndicator> },
            {
              id: "actions",
              header: "Actions",
              cell: (c) => (
                <Button disabled={busy} onClick={() => void handleToggleControl(c)}>
                  {c.ControlStatus === "ENABLED" ? "Disable" : "Enable"}
                </Button>
              ),
            },
          ]}
        />
      )}

      {enabled && view === "insights" && (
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
      )}
    </SpaceBetween>
  );
}
