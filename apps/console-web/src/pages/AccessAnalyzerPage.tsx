import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { CodeEditorPanel } from "../components/CodeEditorPanel";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";

interface Analyzer {
  arn?: string;
  name?: string;
  type?: string;
  status?: string;
  lastResourceAnalyzedAt?: string;
}

interface ExternalFinding {
  id?: string;
  resource?: string;
  resourceType?: string;
  principal?: Record<string, string>;
  action?: string[];
  isPublic?: boolean;
  status?: string;
}

interface PolicyFinding {
  findingType?: string;
  issueCode?: string;
  findingDetails?: string;
}

const ZONE_OPTIONS = [
  { label: "Current account (ACCOUNT)", value: "ACCOUNT" },
  { label: "AWS Organization (ORGANIZATION)", value: "ORGANIZATION" },
];

const FINDING_STATUS_OPTIONS = [
  { label: "All statuses", value: "ALL" },
  { label: "Active", value: "ACTIVE" },
  { label: "Archived", value: "ARCHIVED" },
  { label: "Resolved", value: "RESOLVED" },
];

export function AccessAnalyzerPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "validator" ? "validator" : "analyzers";
  useLayoutContentType(view === "validator" ? "default" : "table");

  const q = useQuery({
    queryKey: ["accessanalyzer", activeRegion],
    queryFn: () =>
      awsRest<{ analyzers?: Analyzer[] }>("accessanalyzer", "ListAnalyzers", "GET", "/analyzer", {
        region: activeRegion,
        parseJson: true,
      }),
  });
  const analyzers = useMemo(() => q.data?.analyzers ?? [], [q.data?.analyzers]);

  const columns = useMemo<AwsColumnDef<Analyzer>[]>(
    () => [
      { id: "name", header: "Analyzer name", alwaysVisible: true, sortValue: (a) => a.name || "", cell: (a) => a.name || "—" },
      { id: "type", header: "Zone of trust", sortValue: (a) => a.type || "", cell: (a) => a.type || "ACCOUNT" },
      { id: "status", header: "Status", sortValue: (a) => a.status || "", cell: (a) => <StatusIndicator type="success">{a.status || "ACTIVE"}</StatusIndicator> },
      { id: "last", header: "Last scan", cell: (a) => a.lastResourceAnalyzedAt || "—" },
      { id: "arn", header: "ARN", sortValue: (a) => a.arn || "", cell: (a) => <AwsCopyableValue value={a.arn} copyLabel="ARN" /> },
    ],
    [],
  );

  const col = useAwsCollection<Analyzer>({
    items: analyzers,
    columnDefinitions: columns,
    trackBy: (a) => a.arn || a.name || "",
    storageKey: "accessanalyzer.analyzers",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter analyzers",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (a) => a.name },
      { key: "type", propertyLabel: "Type", getValue: (a) => a.type },
      { key: "status", propertyLabel: "Status", getValue: (a) => a.status },
    ],
    emptyTitle: "No IAM Access Analyzers",
    emptySubtitle: "Create an analyzer to identify unintended external and public access to resources.",
  });

  const selectedAnalyzer = view === "analyzers" ? col.selectedItems[0] : undefined;
  const findingsQ = useQuery({
    queryKey: ["accessanalyzer", "findings", activeRegion, selectedAnalyzer?.arn],
    queryFn: () =>
      awsRest<{ findings?: ExternalFinding[] }>("accessanalyzer", "ListFindings", "POST", "/finding", {
        region: activeRegion,
        body: { analyzerArn: selectedAnalyzer!.arn },
        parseJson: true,
      }),
    enabled: Boolean(selectedAnalyzer?.arn),
  });

  const [createOpen, setCreateOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [name, setName] = useState("");
  const [zoneType, setZoneType] = useState("ACCOUNT");
  const [findingStatusFilter, setFindingStatusFilter] = useState("ALL");
  const [policyDoc, setPolicyDoc] = useState(
    JSON.stringify(
      {
        Version: "2012-10-17",
        Statement: [{ Effect: "Allow", Action: "*", Resource: "*" }],
      },
      null,
      2,
    ),
  );
  const [findings, setFindings] = useState<PolicyFinding[] | null>(null);
  const [busy, setBusy] = useState(false);
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const updateFindingStatus = async (id: string, status: "ACTIVE" | "ARCHIVED") => {
    if (!selectedAnalyzer?.arn) return;
    try {
      await awsRest("accessanalyzer", "UpdateFindings", "PUT", "/finding", {
        region: activeRegion,
        body: { analyzerArn: selectedAnalyzer.arn, ids: [id], status },
      });
      notifySuccess(`Finding marked ${status}`);
      await qc.invalidateQueries({ queryKey: ["accessanalyzer", "findings"] });
    } catch (e) {
      notifyError("Update finding failed", errMsg(e));
    }
  };

  useEffect(() => {
    if (!selectedAnalyzer) {
      clearSplitPanel();
      return;
    }
    const allFindings = findingsQ.data?.findings ?? [];
    const filtered =
      findingStatusFilter === "ALL"
        ? allFindings
        : allFindings.filter((f) => (f.status || "ACTIVE") === findingStatusFilter);
    setSplitPanel({
      header: selectedAnalyzer.name || "Access Analyzer",
      content: (
        <Tabs
          tabs={[
            {
              id: "findings",
              label: `Findings (${allFindings.length})`,
              content: (
                <SpaceBetween size="m">
                  <FormField label="Filter by status">
                    <Select
                      selectedOption={
                        FINDING_STATUS_OPTIONS.find((o) => o.value === findingStatusFilter) ?? FINDING_STATUS_OPTIONS[0]
                      }
                      onChange={({ detail }) => setFindingStatusFilter(detail.selectedOption.value || "ALL")}
                      options={FINDING_STATUS_OPTIONS}
                    />
                  </FormField>
                  {filtered.length === 0 ? (
                    <Box color="text-body-secondary">No matching external or public access findings.</Box>
                  ) : (
                    <SpaceBetween size="s">
                      {filtered.map((f) => (
                        <Container key={f.id}>
                          <SpaceBetween size="xs">
                            <SpaceBetween direction="horizontal" size="xs" alignItems="center">
                              <StatusIndicator
                                type={f.status === "ACTIVE" ? "warning" : f.status === "RESOLVED" ? "success" : "stopped"}
                              >
                                {f.status || "ACTIVE"}
                              </StatusIndicator>
                              {f.isPublic && <Badge color="red">PUBLIC</Badge>}
                              <strong>{f.resourceType}</strong>
                            </SpaceBetween>
                            <Box fontSize="body-s">
                              <span className="aws-mono">{f.resource}</span>
                            </Box>
                            <Box fontSize="body-s" color="text-body-secondary">
                              Principal: {JSON.stringify(f.principal)} · Actions: {(f.action ?? []).join(", ")}
                            </Box>
                            <SpaceBetween direction="horizontal" size="xs">
                              {f.id && f.status !== "ARCHIVED" && (
                                <Button onClick={() => void updateFindingStatus(f.id!, "ARCHIVED")}>Archive</Button>
                              )}
                              {f.id && f.status === "ARCHIVED" && (
                                <Button onClick={() => void updateFindingStatus(f.id!, "ACTIVE")}>Reactivate</Button>
                              )}
                            </SpaceBetween>
                          </SpaceBetween>
                        </Container>
                      ))}
                    </SpaceBetween>
                  )}
                </SpaceBetween>
              ),
            },
            {
              id: "details",
              label: "Details",
              content: (
                <KeyValuePairs
                  columns={2}
                  items={[
                    { label: "Analyzer name", value: selectedAnalyzer.name || "—" },
                    { label: "Zone of trust", value: selectedAnalyzer.type || "ACCOUNT" },
                    { label: "Status", value: selectedAnalyzer.status || "ACTIVE" },
                    { label: "Last scan", value: selectedAnalyzer.lastResourceAnalyzedAt || "—" },
                    { label: "ARN", value: <AwsCopyableValue value={selectedAnalyzer.arn} copyLabel="ARN" /> },
                  ]}
                />
              ),
            },
            {
              id: "json",
              label: "Findings JSON",
              content: (
                <CodeEditorPanel
                  readOnly
                  language="json"
                  value={JSON.stringify(filtered, null, 2)}
                  rows={10}
                />
              ),
            },
          ]}
        />
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedAnalyzer, findingsQ.data, findingStatusFilter, setSplitPanel, clearSplitPanel]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  const handleCreate = async () => {
    if (!name.trim()) return;
    setBusy(true);
    try {
      await awsRest("accessanalyzer", "CreateAnalyzer", "PUT", "/analyzer", {
        region: activeRegion,
        body: { analyzerName: name.trim(), type: zoneType },
      });
      notifySuccess(`Created analyzer ${name.trim()}`);
      setCreateOpen(false);
      setName("");
      await qc.invalidateQueries({ queryKey: ["accessanalyzer"] });
    } catch (e) {
      notifyError("Create analyzer failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleScan = async () => {
    if (!selectedAnalyzer?.arn) return;
    setBusy(true);
    try {
      await awsRest("accessanalyzer", "StartResourceScan", "POST", "/resource/scan", {
        region: activeRegion,
        body: { analyzerArn: selectedAnalyzer.arn },
      });
      notifySuccess(`Scanned resources for ${selectedAnalyzer.name}`);
      await qc.invalidateQueries({ queryKey: ["accessanalyzer"] });
    } catch (e) {
      notifyError("Resource scan failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    if (!selectedAnalyzer?.name) return;
    setBusy(true);
    try {
      await awsRest("accessanalyzer", "DeleteAnalyzer", "DELETE", `/analyzer/${encodeURIComponent(selectedAnalyzer.name)}`, {
        region: activeRegion,
      });
      notifySuccess(`Deleted analyzer ${selectedAnalyzer.name}`);
      setDeleteOpen(false);
      clearSplitPanel();
      await qc.invalidateQueries({ queryKey: ["accessanalyzer"] });
    } catch (e) {
      notifyError("Delete analyzer failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleValidate = async () => {
    setBusy(true);
    try {
      const res = await awsRest<{ findings?: PolicyFinding[] }>("accessanalyzer", "ValidatePolicy", "POST", "/policy/validation", {
        region: activeRegion,
        body: { policyDocument: policyDoc },
        parseJson: true,
      });
      setFindings(res.findings ?? []);
      notifySuccess(`Validated policy (${(res.findings ?? []).length} findings)`);
    } catch (e) {
      notifyError("Validate policy failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create analyzer"
        description="Analyze IAM role trust and resource-based policies to identify unintended external access."
        service="accessanalyzer"
        view="analyzers"
        iconId="accessanalyzer"
        submitLabel="Create analyzer"
        loading={busy}
        submitDisabled={!name.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
      >
        <Container header={<Header variant="h2">Analyzer details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Name">
              <Input value={name} onChange={(e) => setName(e.detail.value)} placeholder="account-analyzer" />
            </FormField>
            <FormField label="Zone of trust">
              <Select
                selectedOption={ZONE_OPTIONS.find((z) => z.value === zoneType) ?? ZONE_OPTIONS[0]}
                onChange={({ detail }) => setZoneType(detail.selectedOption.value || "ACCOUNT")}
                options={ZONE_OPTIONS}
              />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  if (view === "validator") {
    return (
      <SpaceBetween size="l">
        <Header
          variant="h1"
          info={<AwsInfoLink service="accessanalyzer" view="validator" ariaLabel="Policy validator info" />}
          description="Check IAM identity and resource policies against AWS best practices and security checks."
          actions={
            <Button variant="primary" loading={busy} onClick={() => void handleValidate()}>
              Validate policy
            </Button>
          }
        >
          IAM Policy validator
        </Header>
        {q.isError && <AccessDeniedAlert error={q.error} />}
        <Container header={<Header variant="h2">Policy document (JSON)</Header>}>
          <SpaceBetween size="m">
            <CodeEditorPanel
              value={policyDoc}
              language="json"
              onChange={setPolicyDoc}
              rows={12}
              ariaLabel="Policy JSON document"
            />
            {findings !== null &&
              (findings.length === 0 ? (
                <Alert type="success">No security warnings or errors found.</Alert>
              ) : (
                <SpaceBetween size="xs">
                  {findings.map((f, i) => (
                    <Alert
                      key={i}
                      type={f.findingType === "ERROR" ? "error" : f.findingType === "SUGGESTION" ? "info" : "warning"}
                      header={`${f.findingType || "WARNING"}: ${f.issueCode || ""}`}
                    >
                      {f.findingDetails || "Review policy statement."}
                    </Alert>
                  ))}
                </SpaceBetween>
              ))}
          </SpaceBetween>
        </Container>
      </SpaceBetween>
    );
  }

  return (
    <>
      {q.isError && (
        <Box padding={{ bottom: "s" }}>
          <AccessDeniedAlert error={q.error} />
        </Box>
      )}
      <Table
        {...col.tableProps}
        variant="full-page"
        stickyHeader
        loading={q.isLoading}
        header={
          <Header
            variant="awsui-h1-sticky"
            counter={`(${analyzers.length})`}
            info={<AwsInfoLink service="accessanalyzer" view="analyzers" ariaLabel="Access analyzers info" />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button onClick={() => void q.refetch()} iconName="refresh" ariaLabel="Refresh" />
                <ButtonDropdown
                  disabled={!selectedAnalyzer}
                  items={[
                    { id: "scan", text: "Scan resources", disabled: busy },
                    { id: "delete", text: "Delete" },
                  ]}
                  onItemClick={({ detail }) => {
                    if (detail.id === "scan") void handleScan();
                    if (detail.id === "delete") setDeleteOpen(true);
                  }}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => setCreateOpen(true)}>
                  Create analyzer
                </Button>
              </SpaceBetween>
            }
          >
            IAM Access Analyzers
          </Header>
        }
      />
      <AwsConfirmDeleteModal
        visible={deleteOpen}
        title="Delete analyzer"
        resourceType="analyzer"
        resourceNames={selectedAnalyzer?.name ? [selectedAnalyzer.name] : []}
        loading={busy}
        onDismiss={() => setDeleteOpen(false)}
        onConfirm={() => void handleDelete()}
      />
    </>
  );
}
