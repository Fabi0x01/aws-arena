import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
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
}

interface PolicyFinding {
  findingType?: string;
  issueCode?: string;
  findingDetails?: string;
}

export function AccessAnalyzerPage() {
  useLayoutContentType("table");
  const { route, activeRegion } = useConsole();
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
      { id: "type", header: "Type", sortValue: (a) => a.type || "", cell: (a) => a.type || "ACCOUNT" },
      { id: "status", header: "Status", sortValue: (a) => a.status || "", cell: (a) => <StatusIndicator type="success">{a.status || "ACTIVE"}</StatusIndicator> },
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

  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("");
  const [policyDoc, setPolicyDoc] = useState(`{\n  "Version": "2012-10-17",\n  "Statement": [{ "Effect": "Allow", "Action": "*", "Resource": "*" }]\n}`);
  const [findings, setFindings] = useState<PolicyFinding[] | null>(null);
  const [busy, setBusy] = useState(false);

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleCreate = async () => {
    if (!name.trim()) return;
    setBusy(true);
    try {
      await awsRest("accessanalyzer", "CreateAnalyzer", "PUT", "/analyzer", {
        region: activeRegion,
        body: { analyzerName: name.trim(), type: "ACCOUNT" },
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
        description="Analyze resource-based policies to identify unintended external access."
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
          <FormField label="Name"><Input value={name} onChange={(e) => setName(e.detail.value)} placeholder="account-analyzer" /></FormField>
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
                    <Alert key={i} type="warning" header={`${f.findingType || "WARNING"}: ${f.issueCode || ""}`}>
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
