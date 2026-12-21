import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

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

export function AccessAnalyzerPage() {
  useLayoutContentType("table");
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "validator" ? "validator" : "analyzers";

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
    ],
    emptyTitle: "No IAM Access Analyzers",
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
  const [name, setName] = useState("");
  const [zoneType, setZoneType] = useState("ACCOUNT");
  const [policyDoc, setPolicyDoc] = useState(`{\n  "Version": "2012-10-17",\n  "Statement": [{ "Effect": "Allow", "Action": "*", "Resource": "*" }]\n}`);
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
    const list = findingsQ.data?.findings ?? [];
    setSplitPanel(
      `Findings: ${selectedAnalyzer.name} (${list.length})`,
      list.length === 0 ? (
        <Box color="text-body-secondary">No external or public access findings detected.</Box>
      ) : (
        <SpaceBetween size="s">
          {list.map((f) => (
            <Container key={f.id}>
              <SpaceBetween size="xs">
                <SpaceBetween direction="horizontal" size="xs" alignItems="center">
                  <StatusIndicator type={f.status === "ACTIVE" ? "warning" : f.status === "RESOLVED" ? "success" : "stopped"}>
                    {f.status || "ACTIVE"}
                  </StatusIndicator>
                  {f.isPublic && <Badge color="red">PUBLIC</Badge>}
                  <strong>{f.resourceType}</strong>
                </SpaceBetween>
                <Box fontSize="body-s"><span className="aws-mono">{f.resource}</span></Box>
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
      ),
    );
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedAnalyzer, findingsQ.data, setSplitPanel, clearSplitPanel]);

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
    try {
      await awsRest("accessanalyzer", "DeleteAnalyzer", "DELETE", `/analyzer/${encodeURIComponent(selectedAnalyzer.name)}`, {
        region: activeRegion,
      });
      notifySuccess(`Deleted analyzer ${selectedAnalyzer.name}`);
      clearSplitPanel();
      await qc.invalidateQueries({ queryKey: ["accessanalyzer"] });
    } catch (e) {
      notifyError("Delete analyzer failed", errMsg(e));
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
            <FormField label="Name"><Input value={name} onChange={(e) => setName(e.detail.value)} placeholder="account-analyzer" /></FormField>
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

  return (
    <SpaceBetween size="l">
      {q.isError && <AccessDeniedAlert error={q.error} />}
      {view === "validator" ? (
        <Container
          header={
            <Header
              info={<AwsInfoLink service="accessanalyzer" view="validator" ariaLabel="Policy validator info" />}
              actions={<Button variant="primary" loading={busy} onClick={() => void handleValidate()}>Validate policy</Button>}
            >
              <SpaceBetween direction="horizontal" size="xs" alignItems="center">
                <ServiceIcon id="accessanalyzer" size="sm" />
                <span>IAM Policy validator</span>
              </SpaceBetween>
            </Header>
          }
        >
          <SpaceBetween size="m">
            <FormField label="Policy JSON document">
              <Textarea rows={8} value={policyDoc} onChange={(e) => setPolicyDoc(e.detail.value)} />
            </FormField>
            {findings !== null && (
              findings.length === 0 ? (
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
              )
            )}
          </SpaceBetween>
        </Container>
      ) : (
        <Table
          {...col.tableProps}
          header={
            <Header
              counter={`(${analyzers.length})`}
              info={<AwsInfoLink service="accessanalyzer" view="analyzers" ariaLabel="Access analyzers info" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button onClick={() => void q.refetch()} iconName="refresh" ariaLabel="Refresh" />
                  <Button disabled={!selectedAnalyzer || busy} onClick={() => void handleScan()}>Scan resources</Button>
                  <Button disabled={!selectedAnalyzer} onClick={() => void handleDelete()}>Delete</Button>
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>Create analyzer</Button>
                </SpaceBetween>
              }
            >
              <SpaceBetween direction="horizontal" size="xs" alignItems="center">
                <ServiceIcon id="accessanalyzer" size="sm" />
                <span>IAM Access Analyzers</span>
              </SpaceBetween>
            </Header>
          }
        />
      )}
    </SpaceBetween>
  );
}
