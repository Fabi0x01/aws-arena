import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Checkbox from "@cloudscape-design/components/checkbox";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { fetchConfigOverview } from "../api";
import { awsJson } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

const TARGET = "StarlingDoveService";
const MANAGED_RULES = [
  { label: "S3_BUCKET_PUBLIC_READ_PROHIBITED", value: "S3_BUCKET_PUBLIC_READ_PROHIBITED" },
  { label: "S3_BUCKET_SERVER_SIDE_ENCRYPTION_ENABLED", value: "S3_BUCKET_SERVER_SIDE_ENCRYPTION_ENABLED" },
  { label: "IAM_USER_MFA_ENABLED", value: "IAM_USER_MFA_ENABLED" },
  { label: "ENCRYPTED_VOLUMES", value: "ENCRYPTED_VOLUMES" },
  { label: "ROOT_ACCOUNT_MFA_ENABLED", value: "ROOT_ACCOUNT_MFA_ENABLED" },
];

function complianceType(t?: string): "success" | "error" | "warning" | "info" {
  if (t === "COMPLIANT") return "success";
  if (t === "NON_COMPLIANT") return "error";
  if (t === "INSUFFICIENT_DATA") return "warning";
  return "info";
}

export function ConfigPage() {
  const { route, activeRegion, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "rules" || route.view === "settings" ? route.view : "dashboard";

  const q = useQuery({
    queryKey: ["config-overview", activeRegion],
    queryFn: () => fetchConfigOverview(activeRegion),
  });
  const rulesCol = useResourceCollection({
    items: q.data?.rules ?? [],
    filterText: (r) => `${r.ConfigRuleName || ""} ${r.Source?.SourceIdentifier || ""}`,
    resetKey: activeRegion,
  });

  const [selectedRule, setSelectedRule] = useState<string | null>(null);
  const [ruleOpen, setRuleOpen] = useState(false);
  const [ruleName, setRuleName] = useState("s3-public-read-prohibited");
  const [ruleIdent, setRuleIdent] = useState(MANAGED_RULES[0].value);

  const [recName, setRecName] = useState("default");
  const [recRole, setRecRole] = useState("");
  const [allSupported, setAllSupported] = useState(true);
  const [chanName, setChanName] = useState("default");
  const [chanBucket, setChanBucket] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    setSelectedRule(null);
    setRuleOpen(false);
    clearSplitPanel();
  }, [activeRegion, view, clearSplitPanel]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      await qc.invalidateQueries({ queryKey: ["config-overview"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const errEntries = Object.entries(q.data?.errors ?? {});
  const errorBanner = (
    <>
      {q.isError && <Alert type="error">{String(q.error)}</Alert>}
      {errEntries.length > 0 && (
        <Alert type="warning" header="Some AWS Config endpoints reported errors">
          {errEntries.map(([k, v]) => (
            <div key={k}><strong>{k}:</strong> {v}</div>
          ))}
        </Alert>
      )}
    </>
  );

  const recorders = q.data?.recorders ?? [];
  const statuses = q.data?.recorder_statuses ?? [];
  const channels = q.data?.delivery_channels ?? [];
  const rules = q.data?.rules ?? [];
  const compMap = new Map<string, string>();
  for (const rc of q.data?.rule_compliance ?? []) {
    if (rc.ConfigRuleName && rc.Compliance?.ComplianceType) {
      compMap.set(rc.ConfigRuleName, rc.Compliance.ComplianceType);
    }
  }
  const activeRec = recorders[0];
  const activeStatus = statuses.find((s) => s.name === activeRec?.name) ?? statuses[0];
  const summary = q.data?.compliance_summary;

  if (view === "settings") {
    return (
      <SpaceBetween size="l">
        <Header variant="h1" actions={<Button iconName="refresh" onClick={() => q.refetch()} />}>
          <span className="aws-page-title-wrap"><ServiceIcon id="config" size="md" /><span>Settings</span></span>
        </Header>
        {errorBanner}
        <Container
          header={
            <Header
              variant="h2"
              actions={
                activeRec?.name ? (
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button
                      disabled={busy || Boolean(activeStatus?.recording)}
                      onClick={() => run("Started configuration recorder", () => awsJson("config", TARGET, "StartConfigurationRecorder", { ConfigurationRecorderName: activeRec.name }, "1.1", activeRegion))}
                    >
                      Start recording
                    </Button>
                    <Button
                      disabled={busy || !activeStatus?.recording}
                      onClick={() => run("Stopped configuration recorder", () => awsJson("config", TARGET, "StopConfigurationRecorder", { ConfigurationRecorderName: activeRec.name }, "1.1", activeRegion))}
                    >
                      Stop recording
                    </Button>
                  </SpaceBetween>
                ) : undefined
              }
            >
              Configuration recorder
            </Header>
          }
        >
          <SpaceBetween size="m">
            {activeRec && (
              <KeyValuePairs
                columns={3}
                items={[
                  { label: "Name", value: activeRec.name || "—" },
                  { label: "Status", value: <StatusIndicator type={activeStatus?.recording ? "success" : "stopped"}>{activeStatus?.recording ? "Recording" : "Stopped"}</StatusIndicator> },
                  { label: "Role ARN", value: <span className="aws-mono">{activeRec.roleARN || "—"}</span> },
                ]}
              />
            )}
            <ColumnLayout columns={2}>
              <FormField label="Recorder name"><Input value={recName} onChange={({ detail }) => setRecName(detail.value)} /></FormField>
              <FormField label="IAM Role ARN (trust config.amazonaws.com)"><Input value={recRole} onChange={({ detail }) => setRecRole(detail.value)} placeholder="arn:aws:iam::111111111111:role/ConfigRole" /></FormField>
            </ColumnLayout>
            <Checkbox checked={allSupported} onChange={({ detail }) => setAllSupported(detail.checked)}>Record all supported resource types</Checkbox>
            <Button
              variant="primary"
              loading={busy}
              disabled={!recName.trim() || !recRole.trim()}
              onClick={() =>
                run("Saved configuration recorder", () =>
                  awsJson(
                    "config",
                    TARGET,
                    "PutConfigurationRecorder",
                    {
                      ConfigurationRecorder: {
                        name: recName.trim(),
                        roleARN: recRole.trim(),
                        recordingGroup: { allSupported, includeGlobalResourceTypes: allSupported },
                      },
                    },
                    "1.1",
                    activeRegion,
                  ),
                )
              }
            >
              Save recorder
            </Button>
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2">Delivery channel</Header>}>
          <SpaceBetween size="m">
            {channels.length > 0 && (
              <KeyValuePairs
                columns={2}
                items={[
                  { label: "Channel name", value: channels[0].name || "—" },
                  { label: "S3 bucket", value: channels[0].s3BucketName || "—" },
                ]}
              />
            )}
            <Alert type="info">The S3 bucket policy must grant <code>config.amazonaws.com</code> <code>s3:GetBucketAcl</code> and <code>s3:PutObject</code>.</Alert>
            <ColumnLayout columns={2}>
              <FormField label="Channel name"><Input value={chanName} onChange={({ detail }) => setChanName(detail.value)} /></FormField>
              <FormField label="S3 bucket name"><Input value={chanBucket} onChange={({ detail }) => setChanBucket(detail.value)} placeholder="config-audit-bucket" /></FormField>
            </ColumnLayout>
            <Button
              variant="primary"
              loading={busy}
              disabled={!chanName.trim() || !chanBucket.trim()}
              onClick={() =>
                run("Saved delivery channel", () =>
                  awsJson("config", TARGET, "PutDeliveryChannel", { DeliveryChannel: { name: chanName.trim(), s3BucketName: chanBucket.trim() } }, "1.1", activeRegion),
                )
              }
            >
              Save delivery channel
            </Button>
          </SpaceBetween>
        </Container>
      </SpaceBetween>
    );
  }

  if (view === "rules") {
    return (
      <SpaceBetween size="l">
        {errorBanner}
        <Table
          loading={q.isLoading}
          selectionType="single"
          selectedItems={rules.filter((r) => r.ConfigRuleName === selectedRule)}
          onSelectionChange={({ detail }) => setSelectedRule(detail.selectedItems[0]?.ConfigRuleName || null)}
          trackBy="ConfigRuleName"
          header={
            <Header
              variant="h1"
              counter={`(${rulesCol.filteredItems.length}/${rules.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => q.refetch()} />
                  <Button
                    disabled={!selectedRule || busy}
                    onClick={() =>
                      selectedRule &&
                      run(`Deleted rule ${selectedRule}`, async () => {
                        await awsJson("config", TARGET, "DeleteConfigRule", { ConfigRuleName: selectedRule }, "1.1", activeRegion);
                        setSelectedRule(null);
                      })
                    }
                  >
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => setRuleOpen(true)}>Add rule</Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="config" size="md" /><span>Config Rules</span></span>
            </Header>
          }
          filter={rulesCol.filterControl("Filter rules")}
          pagination={rulesCol.paginationControl()}
          preferences={rulesCol.preferencesControl()}
          items={rulesCol.pageItems}
          columnDefinitions={[
            { id: "name", header: "Rule name", cell: (r) => <ResourceLabel type="config-rule" name={r.ConfigRuleName || "—"} /> },
            { id: "src", header: "Managed identifier", cell: (r) => <span className="aws-mono">{r.Source?.SourceIdentifier || "—"}</span> },
            { id: "state", header: "State", cell: (r) => r.ConfigRuleState || "ACTIVE" },
            {
              id: "comp",
              header: "Compliance",
              cell: (r) => {
                const c = (r.ConfigRuleName && compMap.get(r.ConfigRuleName)) || "INSUFFICIENT_DATA";
                return <StatusIndicator type={complianceType(c)}>{c}</StatusIndicator>;
              },
            },
          ]}
          empty={<Box textAlign="center">No AWS Config rules configured yet.</Box>}
        />
        <Modal
          visible={ruleOpen}
          onDismiss={() => setRuleOpen(false)}
          header="Add AWS managed rule"
          footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setRuleOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} disabled={!ruleName.trim()} onClick={() => run(`Added rule ${ruleName.trim()}`, async () => { await awsJson("config", TARGET, "PutConfigRule", { ConfigRule: { ConfigRuleName: ruleName.trim(), Source: { Owner: "AWS", SourceIdentifier: ruleIdent } } }, "1.1", activeRegion); setRuleOpen(false); })}>Add rule</Button></SpaceBetween></Box>}
        >
          <SpaceBetween size="m">
            <FormField label="Rule name"><Input value={ruleName} onChange={({ detail }) => setRuleName(detail.value)} /></FormField>
            <FormField label="Managed rule identifier">
              <Select
                selectedOption={MANAGED_RULES.find((m) => m.value === ruleIdent) ?? MANAGED_RULES[0]}
                onChange={({ detail }) => setRuleIdent(detail.selectedOption.value || MANAGED_RULES[0].value)}
                options={MANAGED_RULES}
              />
            </FormField>
          </SpaceBetween>
        </Modal>
      </SpaceBetween>
    );
  }

  return (
    <SpaceBetween size="l">
      <Header variant="h1" actions={<Button iconName="refresh" onClick={() => q.refetch()} />}>
        <span className="aws-page-title-wrap"><ServiceIcon id="config" size="md" /><span>Config Dashboard</span></span>
      </Header>
      {errorBanner}
      <Container header={<Header variant="h2">Compliance summary</Header>}>
        <ColumnLayout columns={4} variant="text-grid">
          <div>
            <Box variant="awsui-key-label">Recorder status</Box>
            <StatusIndicator type={activeStatus?.recording ? "success" : "stopped"}>
              {activeStatus?.recording ? "Recording" : "Stopped"}
            </StatusIndicator>
            {activeRec?.name && (
              <Box variant="small" color="text-body-secondary">Recorder: {activeRec.name}</Box>
            )}
          </div>
          <div>
            <Box variant="awsui-key-label">Active rules</Box>
            <Box fontSize="display-l" fontWeight="bold">{rules.length}</Box>
          </div>
          <div>
            <Box variant="awsui-key-label">Compliant rules</Box>
            <Box fontSize="display-l" fontWeight="bold">{summary?.CompliantResourceCount?.CappedCount ?? 0}</Box>
          </div>
          <div>
            <Box variant="awsui-key-label">Non-compliant rules</Box>
            <Box fontSize="display-l" fontWeight="bold">{summary?.NonCompliantResourceCount?.CappedCount ?? 0}</Box>
          </div>
        </ColumnLayout>
      </Container>
      <Container header={<Header variant="h2">Delivery channels</Header>}>
        {channels.length > 0 ? (
          <KeyValuePairs
            columns={2}
            items={channels.map((ch) => ({ label: ch.name || "default", value: `S3 bucket: ${ch.s3BucketName || "—"}` }))}
          />
        ) : (
          <Box color="text-body-secondary">No delivery channel configured. Go to Settings to set up recording.</Box>
        )}
      </Container>
    </SpaceBetween>
  );
}
