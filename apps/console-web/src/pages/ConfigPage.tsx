import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Checkbox from "@cloudscape-design/components/checkbox";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { fetchConfigOverview } from "../api";
import { awsJson } from "../awsClient";
import { ResourceLabel } from "../components/ResourceTable";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";

interface ConfigRuleRow {
  ConfigRuleName?: string;
  ConfigRuleState?: string;
  Source?: { Owner?: string; SourceIdentifier?: string };
}

interface RemediationConfigRow {
  ConfigRuleName?: string;
  TargetType?: string;
  TargetId?: string;
  Automatic?: boolean;
}

interface RemediationStatusRow {
  ConfigRuleName?: string;
  ResourceKey?: { resourceType?: string; resourceId?: string };
  State?: string;
  InvocationTime?: number;
}

interface HistoryItem {
  resourceType?: string;
  resourceId?: string;
  configurationItemCaptureTime?: number;
  configurationItemStatus?: string;
  complianceType?: string;
  annotation?: string;
}

const TARGET = "StarlingDoveService";
const MANAGED_RULES = [
  { label: "S3_BUCKET_PUBLIC_READ_PROHIBITED", value: "S3_BUCKET_PUBLIC_READ_PROHIBITED" },
  { label: "S3_BUCKET_SERVER_SIDE_ENCRYPTION_ENABLED", value: "S3_BUCKET_SERVER_SIDE_ENCRYPTION_ENABLED" },
  { label: "IAM_USER_MFA_ENABLED", value: "IAM_USER_MFA_ENABLED" },
  { label: "ENCRYPTED_VOLUMES", value: "ENCRYPTED_VOLUMES" },
  { label: "ROOT_ACCOUNT_MFA_ENABLED", value: "ROOT_ACCOUNT_MFA_ENABLED" },
  { label: "RESTRICTED_SSH", value: "RESTRICTED_SSH" },
  { label: "RDS_STORAGE_ENCRYPTED", value: "RDS_STORAGE_ENCRYPTED" },
];

const RESOURCE_TYPES = [
  { label: "All resource types", value: "" },
  { label: "AWS::EC2::Volume", value: "AWS::EC2::Volume" },
  { label: "AWS::EC2::SecurityGroup", value: "AWS::EC2::SecurityGroup" },
  { label: "AWS::S3::Bucket", value: "AWS::S3::Bucket" },
  { label: "AWS::IAM::User", value: "AWS::IAM::User" },
  { label: "AWS::RDS::DBInstance", value: "AWS::RDS::DBInstance" },
];

function complianceType(t?: string): "success" | "error" | "warning" | "info" {
  if (t === "COMPLIANT") return "success";
  if (t === "NON_COMPLIANT") return "error";
  if (t === "INSUFFICIENT_DATA") return "warning";
  return "info";
}

export function ConfigPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view =
    route.view === "rules" || route.view === "settings" || route.view === "timeline"
      ? route.view
      : "dashboard";
  useLayoutContentType(view === "rules" || view === "timeline" ? "table" : "default");

  const q = useQuery({
    queryKey: ["config-overview", activeRegion],
    queryFn: () => fetchConfigOverview(activeRegion),
  });

  const [histType, setHistType] = useState("");
  const [histResId, setHistResId] = useState("");
  const historyQ = useQuery({
    queryKey: ["config-history", activeRegion, histType, histResId],
    queryFn: () =>
      awsJson<{ configurationItems?: HistoryItem[] }>(
        "config",
        TARGET,
        "GetResourceConfigHistory",
        {
          ...(histType ? { resourceType: histType } : {}),
          ...(histResId.trim() ? { resourceId: histResId.trim() } : {}),
        },
        "1.1",
        activeRegion,
      ),
    enabled: view === "timeline",
  });

  const compMap = useMemo(() => {
    const m = new Map<string, string>();
    for (const rc of q.data?.rule_compliance ?? []) {
      if (rc.ConfigRuleName && rc.Compliance?.ComplianceType) {
        m.set(rc.ConfigRuleName, rc.Compliance.ComplianceType);
      }
    }
    return m;
  }, [q.data?.rule_compliance]);

  const ruleColumns = useMemo<AwsColumnDef<ConfigRuleRow>[]>(
    () => [
      { id: "name", header: "Rule name", alwaysVisible: true, sortValue: (r) => r.ConfigRuleName || "", cell: (r) => <ResourceLabel type="config-rule" name={r.ConfigRuleName || "—"} /> },
      { id: "src", header: "Managed identifier", sortValue: (r) => r.Source?.SourceIdentifier || "", cell: (r) => <span className="aws-mono">{r.Source?.SourceIdentifier || "—"}</span> },
      { id: "state", header: "State", sortValue: (r) => r.ConfigRuleState || "ACTIVE", cell: (r) => r.ConfigRuleState || "ACTIVE" },
      {
        id: "comp",
        header: "Compliance",
        sortValue: (r) => (r.ConfigRuleName && compMap.get(r.ConfigRuleName)) || "INSUFFICIENT_DATA",
        cell: (r) => {
          const c = (r.ConfigRuleName && compMap.get(r.ConfigRuleName)) || "INSUFFICIENT_DATA";
          return <StatusIndicator type={complianceType(c)}>{c}</StatusIndicator>;
        },
      },
    ],
    [compMap],
  );

  const histColumns = useMemo<AwsColumnDef<HistoryItem>[]>(
    () => [
      { id: "type", header: "Resource type", alwaysVisible: true, sortValue: (h) => h.resourceType || "", cell: (h) => h.resourceType || "—" },
      { id: "id", header: "Resource ID", sortValue: (h) => h.resourceId || "", cell: (h) => <span className="aws-mono">{h.resourceId || "—"}</span> },
      { id: "status", header: "Status", cell: (h) => h.configurationItemStatus || "OK" },
      {
        id: "time",
        header: "Captured at",
        sortValue: (h) => h.configurationItemCaptureTime || 0,
        cell: (h) => (h.configurationItemCaptureTime ? new Date(h.configurationItemCaptureTime * 1000).toISOString() : "—"),
      },
      { id: "note", header: "Annotation", cell: (h) => h.annotation || "—" },
    ],
    [],
  );

  const rulesCol = useAwsCollection<ConfigRuleRow>({
    items: (q.data?.rules ?? []) as ConfigRuleRow[],
    columnDefinitions: ruleColumns,
    trackBy: (r) => r.ConfigRuleName || "",
    storageKey: "config.rules",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter rules",
    filteringProperties: [
      { key: "name", propertyLabel: "Rule name", getValue: (r) => r.ConfigRuleName },
      { key: "identifier", propertyLabel: "Managed identifier", getValue: (r) => r.Source?.SourceIdentifier },
      { key: "state", propertyLabel: "State", getValue: (r) => r.ConfigRuleState || "ACTIVE" },
      { key: "compliance", propertyLabel: "Compliance", getValue: (r) => (r.ConfigRuleName && compMap.get(r.ConfigRuleName)) || "INSUFFICIENT_DATA" },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No Config rules",
    emptySubtitle: "No AWS Config rules configured yet.",
    emptyAction: <Button variant="primary" onClick={() => setRuleOpen(true)}>Add rule</Button>,
    tableLabel: "AWS Config rules",
  });

  const histCol = useAwsCollection<HistoryItem>({
    items: historyQ.data?.configurationItems ?? [],
    columnDefinitions: histColumns,
    trackBy: (h) => `${h.resourceType}|${h.resourceId}|${h.configurationItemCaptureTime}`,
    storageKey: "config.timeline",
    filterMode: "property",
    filteringPlaceholder: "Filter timeline events",
    filteringProperties: [
      { key: "type", propertyLabel: "Resource type", getValue: (h) => h.resourceType },
      { key: "id", propertyLabel: "Resource ID", getValue: (h) => h.resourceId },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: historyQ.isLoading,
    emptyTitle: "No configuration history",
    emptySubtitle: "Evaluate rules to capture resource configuration timeline snapshots.",
    tableLabel: "Resource configuration timeline",
  });

  const [deleteRulesModal, setDeleteRulesModal] = useState<ConfigRuleRow[] | null>(null);
  const [ruleOpen, setRuleOpen] = useState(false);
  const [ruleName, setRuleName] = useState("s3-public-read-prohibited");
  const [ruleIdent, setRuleIdent] = useState(MANAGED_RULES[0].value);
  const [remTargetId, setRemTargetId] = useState("AWS-DisablePublicAccessForSecurityGroup");

  const [recName, setRecName] = useState("default");
  const [recRole, setRecRole] = useState("");
  const [allSupported, setAllSupported] = useState(true);
  const [chanName, setChanName] = useState("default");
  const [chanBucket, setChanBucket] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    rulesCol.setSelectedItems([]);
    setRuleOpen(false);
    clearSplitPanel();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeRegion, view, clearSplitPanel]);

  const selectedRule = view === "rules" && rulesCol.selectedItems.length === 1 ? rulesCol.selectedItems[0] : undefined;
  const detailsQ = useQuery({
    queryKey: ["config-rule-details", activeRegion, selectedRule?.ConfigRuleName],
    queryFn: () =>
      awsJson<{ EvaluationResults?: Array<{ EvaluationResultIdentifier?: { EvaluationResultQualifier?: { ResourceType?: string; ResourceId?: string } }; ComplianceType?: string; Annotation?: string }> }>(
        "config",
        TARGET,
        "GetComplianceDetailsByConfigRule",
        { ConfigRuleName: selectedRule!.ConfigRuleName },
        "1.1",
        activeRegion,
      ),
    enabled: Boolean(selectedRule?.ConfigRuleName),
  });

  const remQ = useQuery({
    queryKey: ["config-remediation", activeRegion, selectedRule?.ConfigRuleName],
    queryFn: () =>
      awsJson<{ RemediationConfigurations?: RemediationConfigRow[] }>(
        "config",
        TARGET,
        "DescribeRemediationConfigurations",
        { ConfigRuleNames: [selectedRule!.ConfigRuleName] },
        "1.1",
        activeRegion,
      ),
    enabled: Boolean(selectedRule?.ConfigRuleName),
  });

  const remStatusQ = useQuery({
    queryKey: ["config-remediation-status", activeRegion, selectedRule?.ConfigRuleName],
    queryFn: () =>
      awsJson<{ RemediationExecutionStatuses?: RemediationStatusRow[] }>(
        "config",
        TARGET,
        "DescribeRemediationExecutionStatus",
        { ConfigRuleName: selectedRule!.ConfigRuleName },
        "1.1",
        activeRegion,
      ),
    enabled: Boolean(selectedRule?.ConfigRuleName),
  });

  useEffect(() => {
    if (!selectedRule?.ConfigRuleName) {
      clearSplitPanel();
      return;
    }
    const rName = selectedRule.ConfigRuleName;
    const items = detailsQ.data?.EvaluationResults ?? [];
    const remCfg = remQ.data?.RemediationConfigurations?.[0];
    const remStatuses = remStatusQ.data?.RemediationExecutionStatuses ?? [];
    setSplitPanel({
      header: `Rule evaluation: ${rName}`,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={3}
            items={[
              { label: "Managed identifier", value: <span className="aws-mono">{selectedRule.Source?.SourceIdentifier || "—"}</span> },
              { label: "State", value: selectedRule.ConfigRuleState || "ACTIVE" },
              {
                label: "Overall compliance",
                value: <StatusIndicator type={complianceType(compMap.get(rName))}>{compMap.get(rName) || "INSUFFICIENT_DATA"}</StatusIndicator>,
              },
            ]}
          />
          <Box variant="h3">Resource evaluations ({items.length})</Box>
          {items.length === 0 ? (
            <Box color="text-body-secondary">No evaluated resources in this region yet.</Box>
          ) : (
            <SpaceBetween size="xs">
              {items.map((it, idx) => {
                const qf = it.EvaluationResultIdentifier?.EvaluationResultQualifier;
                return (
                  <Box key={idx}>
                    <StatusIndicator type={complianceType(it.ComplianceType)}>{it.ComplianceType || "—"}</StatusIndicator>{" "}
                    <strong>{qf?.ResourceType}</strong> / <span className="aws-mono">{qf?.ResourceId}</span>
                    {it.Annotation ? <Box variant="small" color="text-body-secondary">{it.Annotation}</Box> : null}
                  </Box>
                );
              })}
            </SpaceBetween>
          )}
          <Box variant="h3">Remediation action</Box>
          {remCfg ? (
            <SpaceBetween size="xs">
              <KeyValuePairs
                columns={2}
                items={[
                  { label: "Target type", value: remCfg.TargetType || "SSM_DOCUMENT" },
                  { label: "Target ID", value: <span className="aws-mono">{remCfg.TargetId || "—"}</span> },
                ]}
              />
              <SpaceBetween direction="horizontal" size="xs">
                <Button
                  disabled={busy || items.length === 0}
                  onClick={() =>
                    void run(`Started remediation for ${rName}`, async () => {
                      const keys = items
                        .map((it) => it.EvaluationResultIdentifier?.EvaluationResultQualifier)
                        .filter((qf): qf is { ResourceType: string; ResourceId: string } => Boolean(qf?.ResourceType && qf?.ResourceId))
                        .map((qf) => ({ resourceType: qf.ResourceType, resourceId: qf.ResourceId }));
                      await awsJson("config", TARGET, "StartRemediationExecution", { ConfigRuleName: rName, ResourceKeys: keys }, "1.1", activeRegion);
                      await qc.invalidateQueries({ queryKey: ["config-remediation-status"] });
                    })
                  }
                >
                  Execute remediation
                </Button>
                <Button
                  disabled={busy}
                  onClick={() =>
                    void run(`Removed remediation for ${rName}`, async () => {
                      await awsJson("config", TARGET, "DeleteRemediationConfiguration", { ConfigRuleName: rName }, "1.1", activeRegion);
                      await qc.invalidateQueries({ queryKey: ["config-remediation"] });
                    })
                  }
                >
                  Remove remediation
                </Button>
              </SpaceBetween>
              {remStatuses.length > 0 && (
                <SpaceBetween size="xs">
                  {remStatuses.map((st, idx) => (
                    <Box key={idx}>
                      <StatusIndicator type={st.State === "SUCCEEDED" ? "success" : "info"}>{st.State || "—"}</StatusIndicator>{" "}
                      {st.ResourceKey?.resourceType} / <span className="aws-mono">{st.ResourceKey?.resourceId}</span>
                    </Box>
                  ))}
                </SpaceBetween>
              )}
            </SpaceBetween>
          ) : (
            <SpaceBetween direction="horizontal" size="xs">
              <Input
                value={remTargetId}
                onChange={({ detail }) => setRemTargetId(detail.value)}
                placeholder="SSM document name"
              />
              <Button
                disabled={busy || !remTargetId.trim()}
                onClick={() =>
                  void run(`Configured remediation for ${rName}`, async () => {
                    await awsJson(
                      "config",
                      TARGET,
                      "PutRemediationConfigurations",
                      {
                        RemediationConfigurations: [
                          {
                            ConfigRuleName: rName,
                            TargetType: "SSM_DOCUMENT",
                            TargetId: remTargetId.trim(),
                            Automatic: false,
                          },
                        ],
                      },
                      "1.1",
                      activeRegion,
                    );
                    await qc.invalidateQueries({ queryKey: ["config-remediation"] });
                  })
                }
              >
                Attach remediation
              </Button>
            </SpaceBetween>
          )}
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedRule, detailsQ.data, remQ.data, remStatusQ.data, remTargetId, busy, compMap, setSplitPanel, clearSplitPanel]);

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
  const activeRec = recorders[0];
  const activeStatus = statuses.find((s) => s.name === activeRec?.name) ?? statuses[0];
  const summary = q.data?.compliance_summary;

  if (view === "timeline") {
    return (
      <SpaceBetween size="l">
        <Header
          variant="h1"
          info={<AwsInfoLink service="config" view="timeline" />}
          description="Inspect configuration item capture history recorded across evaluations."
          actions={<Button iconName="refresh" onClick={() => void historyQ.refetch()} />}
        >
          Resource timeline
        </Header>
        <Container>
          <ColumnLayout columns={2}>
            <FormField label="Resource type">
              <Select
                selectedOption={RESOURCE_TYPES.find((o) => o.value === histType) ?? RESOURCE_TYPES[0]}
                onChange={({ detail }) => setHistType(detail.selectedOption.value || "")}
                options={RESOURCE_TYPES}
              />
            </FormField>
            <FormField label="Resource ID">
              <Input value={histResId} onChange={({ detail }) => setHistResId(detail.value)} placeholder="sg-0123456789" />
            </FormField>
          </ColumnLayout>
        </Container>
        <Table<HistoryItem>
          {...histCol.tableProps}
          stickyHeader={false}
          header={<Header variant="h2" counter={histCol.headerCounter}>Configuration history</Header>}
        />
      </SpaceBetween>
    );
  }

  if (view === "settings") {
    return (
      <SpaceBetween size="l">
        <Header variant="h1" info={<AwsInfoLink service="config" view="settings" />} actions={<Button iconName="refresh" onClick={() => q.refetch()} />}>
          Settings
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
                  { label: "Role ARN", value: <AwsCopyableValue value={activeRec.roleARN} copyLabel="Role ARN" /> },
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
            <SpaceBetween direction="horizontal" size="xs">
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
              {channels.length > 0 && (
                <Button
                  disabled={busy}
                  onClick={() =>
                    run("Delivered configuration snapshot to S3", () =>
                      awsJson("config", TARGET, "DeliverConfigSnapshot", { deliveryChannelName: channels[0].name || "default" }, "1.1", activeRegion),
                    )
                  }
                >
                  Deliver snapshot
                </Button>
              )}
            </SpaceBetween>
          </SpaceBetween>
        </Container>
      </SpaceBetween>
    );
  }

  if (view === "rules") {
    if (ruleOpen) {
      return (
        <AwsCreatePage
          title="Add AWS managed rule"
          description="Evaluate your AWS resources against an AWS Config managed compliance rule."
          service="config"
          view="rules"
          iconId="config"
          submitLabel="Add rule"
          loading={busy}
          submitDisabled={!ruleName.trim()}
          onCancel={() => setRuleOpen(false)}
          onSubmit={() =>
            void run(`Added rule ${ruleName.trim()}`, async () => {
              await awsJson("config", TARGET, "PutConfigRule", { ConfigRule: { ConfigRuleName: ruleName.trim(), Source: { Owner: "AWS", SourceIdentifier: ruleIdent } } }, "1.1", activeRegion);
              setRuleOpen(false);
            })
          }
        >
          <Container header={<Header variant="h2">Rule details</Header>}>
            <SpaceBetween size="m">
              <FormField label="Rule name">
                <Input value={ruleName} onChange={({ detail }) => setRuleName(detail.value)} />
              </FormField>
              <FormField label="Managed rule identifier">
                <Select
                  selectedOption={MANAGED_RULES.find((m) => m.value === ruleIdent) ?? MANAGED_RULES[0]}
                  onChange={({ detail }) => setRuleIdent(detail.selectedOption.value || MANAGED_RULES[0].value)}
                  options={MANAGED_RULES}
                />
              </FormField>
            </SpaceBetween>
          </Container>
        </AwsCreatePage>
      );
    }
    return (
      <SpaceBetween size="l">
        {errorBanner}
        <Table<ConfigRuleRow>
          {...rulesCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={rulesCol.headerCounter}
              info={<AwsInfoLink service="config" view="rules" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => q.refetch()} />
                  <ButtonDropdown
                    disabled={rulesCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") setDeleteRulesModal([...rulesCol.selectedItems]);
                    }}
                    items={[{ id: "delete", text: rulesCol.selectedItems.length > 1 ? `Delete (${rulesCol.selectedItems.length})` : "Delete" }]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button
                    disabled={busy || rules.length === 0}
                    onClick={() =>
                      run("Re-evaluated Config rules", async () => {
                        await awsJson("config", TARGET, "StartConfigRulesEvaluation", { ConfigRuleNames: rulesCol.selectedItems.map((r) => r.ConfigRuleName).filter(Boolean) }, "1.1", activeRegion);
                        await qc.invalidateQueries({ queryKey: ["config-rule-details"] });
                      })
                    }
                  >
                    Re-evaluate
                  </Button>
                  <Button variant="primary" onClick={() => setRuleOpen(true)}>Add rule</Button>
                </SpaceBetween>
              }
            >
              Config Rules
            </Header>
          }
        />
        <AwsConfirmDeleteModal
          visible={deleteRulesModal !== null}
          title={`Delete rule${(deleteRulesModal?.length ?? 0) === 1 ? "" : "s"}`}
          resourceType="Config rule"
          resourceNames={(deleteRulesModal ?? []).map((r) => r.ConfigRuleName || "")}
          confirmWord={(deleteRulesModal?.length ?? 0) === 1 ? deleteRulesModal![0].ConfigRuleName || "delete" : "delete"}
          loading={busy}
          onDismiss={() => setDeleteRulesModal(null)}
          onConfirm={async () => {
            const items = deleteRulesModal ?? [];
            if (items.length === 0) return;
            await run(`Deleted ${items.length} rule(s)`, async () => {
              for (const r of items) {
                if (r.ConfigRuleName) await awsJson("config", TARGET, "DeleteConfigRule", { ConfigRuleName: r.ConfigRuleName }, "1.1", activeRegion);
              }
              rulesCol.setSelectedItems([]);
              setDeleteRulesModal(null);
            });
          }}
        />
      </SpaceBetween>
    );
  }

  return (
    <SpaceBetween size="l">
      <Header variant="h1" info={<AwsInfoLink service="config" view="dashboard" />} actions={<Button iconName="refresh" onClick={() => q.refetch()} />}>
        Config Dashboard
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
