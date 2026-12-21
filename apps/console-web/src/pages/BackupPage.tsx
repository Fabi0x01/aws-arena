import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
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
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import {
  apiGet,
  fetchBackupOverview,
  type BackupPlanEntry,
  type BackupVault,
} from "../api";
import { awsRest } from "../awsClient";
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
import { ServiceIcon } from "../icons/ServiceIcons";

interface BackupJobRow {
  BackupJobId: string;
  BackupVaultName?: string;
  ResourceArn?: string;
  ResourceType?: string;
  BackupSizeInBytes?: number;
  State?: string;
}

interface RestoreJobRow {
  RestoreJobId: string;
  RecoveryPointArn?: string;
  ResourceType?: string;
  CreatedResourceArn?: string;
  Status?: string;
  StatusMessage?: string;
  BackupSizeInBytes?: number;
}

function jobStatusType(s?: string): "success" | "error" | "in-progress" | "pending" {
  if (s === "COMPLETED") return "success";
  if (s === "FAILED" || s === "ABORTED" || s === "EXPIRED") return "error";
  if (s === "RUNNING") return "in-progress";
  return "pending";
}

export function BackupPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel, splitPanelOpen } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "plans" || route.view === "jobs" ? route.view : "vaults";
  useLayoutContentType("table");

  const q = useQuery({
    queryKey: ["backup-overview", activeRegion],
    queryFn: () => fetchBackupOverview(activeRegion),
  });
  const restoreQ = useQuery({
    queryKey: ["backup-restore-jobs", activeRegion],
    queryFn: () => awsRest<{ RestoreJobs?: RestoreJobRow[] }>("backup", "ListRestoreJobs", "GET", "/restore-jobs", { region: activeRegion, parseJson: true }),
    enabled: view === "jobs",
  });
  const iamQ = useQuery({
    queryKey: ["iam-roles"],
    queryFn: () => apiGet<{ roles?: Array<{ arn: string; name: string }> }>("/api/console/iam/overview"),
  });

  const vaults = q.data?.vaults ?? [];
  const plans = q.data?.plans ?? [];
  const jobs = (q.data?.jobs ?? []) as BackupJobRow[];
  const recoveryPoints = q.data?.recovery_points ?? [];
  const roles = iamQ.data?.roles ?? [];

  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;
  const selectRef = useRef<{
    vault?: (items: readonly BackupVault[]) => void;
    plan?: (items: readonly BackupPlanEntry[]) => void;
  }>({});

  const [deleteVaultsModal, setDeleteVaultsModal] = useState<BackupVault[] | null>(null);
  const [deletePlansModal, setDeletePlansModal] = useState<BackupPlanEntry[] | null>(null);

  const vaultColumns = useMemo<AwsColumnDef<BackupVault>[]>(
    () => [
      {
        id: "name",
        header: "Name",
        alwaysVisible: true,
        sortValue: (v) => v.BackupVaultName,
        cell: (v) => (
          <Link
            href={`#backup/vaults/${encodeURIComponent(v.BackupVaultName)}`}
            onFollow={(e) => {
              e.preventDefault();
              selectRef.current.vault?.([v]);
              setPanelOpenNonce((n) => n + 1);
            }}
          >
            <ResourceLabel type="backup-vault" name={v.BackupVaultName} />
          </Link>
        ),
      },
      {
        id: "rps",
        header: "Recovery points",
        sortValue: (v) => recoveryPoints.filter((r) => r.BackupVaultName === v.BackupVaultName).length,
        cell: (v) => recoveryPoints.filter((r) => r.BackupVaultName === v.BackupVaultName).length,
      },
      { id: "arn", header: "ARN", sortValue: (v) => v.BackupVaultArn || "", cell: (v) => <AwsCopyableValue value={v.BackupVaultArn} copyLabel="Vault ARN" /> },
    ],
    [recoveryPoints],
  );

  const planColumns = useMemo<AwsColumnDef<BackupPlanEntry>[]>(
    () => [
      {
        id: "name",
        header: "Plan name",
        alwaysVisible: true,
        sortValue: (p) => p.summary.BackupPlanName || p.summary.BackupPlanId,
        cell: (p) => (
          <Link
            href={`#backup/plans/${encodeURIComponent(p.summary.BackupPlanId)}`}
            onFollow={(e) => {
              e.preventDefault();
              selectRef.current.plan?.([p]);
              setPanelOpenNonce((n) => n + 1);
            }}
          >
            <ResourceLabel type="backup-plan" name={p.summary.BackupPlanName || p.summary.BackupPlanId} />
          </Link>
        ),
      },
      { id: "rules", header: "Rules", sortValue: (p) => p.detail?.BackupPlan?.Rules?.length ?? 0, cell: (p) => p.detail?.BackupPlan?.Rules?.length ?? 0 },
      { id: "sels", header: "Assignments", sortValue: (p) => p.selections?.length ?? 0, cell: (p) => p.selections?.length ?? 0 },
    ],
    [],
  );

  const jobColumns = useMemo<AwsColumnDef<BackupJobRow>[]>(
    () => [
      { id: "id", header: "Job ID", alwaysVisible: true, sortValue: (j) => j.BackupJobId, cell: (j) => <ResourceLabel type="backup-job"><AwsCopyableValue value={j.BackupJobId} copyLabel="Job ID" /></ResourceLabel> },
      { id: "vault", header: "Vault", sortValue: (j) => j.BackupVaultName || "", cell: (j) => j.BackupVaultName || "—" },
      { id: "res", header: "Resource ARN", sortValue: (j) => j.ResourceArn || "", cell: (j) => <AwsCopyableValue value={j.ResourceArn} copyLabel="Resource ARN" /> },
      {
        id: "state",
        header: "Status",
        sortValue: (j) => j.State || "CREATED",
        cell: (j) => <StatusIndicator type={jobStatusType(j.State)}>{j.State || "CREATED"}</StatusIndicator>,
      },
    ],
    [],
  );

  const vCol = useAwsCollection<BackupVault>({
    items: vaults,
    columnDefinitions: vaultColumns,
    trackBy: (v) => v.BackupVaultName,
    storageKey: "backup.vaults",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter backup vaults",
    filteringProperties: [
      { key: "name", propertyLabel: "Vault name", getValue: (v) => v.BackupVaultName },
    ],
    resetKey: `${activeRegion}-${view}`,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No backup vaults",
    emptySubtitle: "No backup vaults found.",
    emptyAction: <Button variant="primary" onClick={() => { setVaultName(""); setVaultOpen(true); }}>Create backup vault</Button>,
    tableLabel: "Backup vaults",
  });

  const pCol = useAwsCollection<BackupPlanEntry>({
    items: plans,
    columnDefinitions: planColumns,
    trackBy: (p) => p.summary.BackupPlanId,
    storageKey: "backup.plans",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter backup plans",
    filteringProperties: [
      { key: "name", propertyLabel: "Plan name", getValue: (p) => p.summary.BackupPlanName },
      { key: "id", propertyLabel: "Plan ID", getValue: (p) => p.summary.BackupPlanId },
    ],
    resetKey: `${activeRegion}-${view}`,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No backup plans",
    emptySubtitle: "No backup plans found.",
    emptyAction: <Button variant="primary" onClick={() => { setPlanName(""); setRuleName("daily-rule"); setRuleVault(vaults[0]?.BackupVaultName ?? ""); setRuleCron("cron(0 5 ? * * *)"); setPlanOpen(true); }}>Create backup plan</Button>,
    tableLabel: "Backup plans",
  });

  const jCol = useAwsCollection<BackupJobRow>({
    items: jobs,
    columnDefinitions: jobColumns,
    trackBy: (j) => j.BackupJobId,
    storageKey: "backup.jobs",
    filterMode: "property",
    filteringPlaceholder: "Filter backup jobs",
    filteringProperties: [
      { key: "id", propertyLabel: "Job ID", getValue: (j) => j.BackupJobId },
      { key: "vault", propertyLabel: "Vault", getValue: (j) => j.BackupVaultName },
      { key: "status", propertyLabel: "Status", getValue: (j) => j.State || "CREATED" },
    ],
    resetKey: `${activeRegion}-${view}`,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No backup jobs",
    emptySubtitle: "No backup jobs yet.",
    emptyAction: <Button variant="primary" onClick={() => { setJobVault(vaults[0]?.BackupVaultName ?? ""); setJobRes(""); setJobRole(roles[0]?.arn ?? ""); setJobOpen(true); }}>Create on-demand backup</Button>,
    tableLabel: "Backup jobs",
  });

  selectRef.current = { vault: vCol.setSelectedItems, plan: pCol.setSelectedItems };

  // Modals
  const [vaultOpen, setVaultOpen] = useState(false);
  const [vaultName, setVaultName] = useState("");

  const [planOpen, setPlanOpen] = useState(false);
  const [planName, setPlanName] = useState("");
  const [ruleName, setRuleName] = useState("daily-rule");
  const [ruleVault, setRuleVault] = useState("");
  const [ruleCron, setRuleCron] = useState("cron(0 5 ? * * *)");

  const [selOpen, setSelOpen] = useState(false);
  const [selName, setSelName] = useState("");
  const [selRole, setSelRole] = useState("");
  const [selRes, setSelRes] = useState("");

  const [jobOpen, setJobOpen] = useState(false);
  const [jobVault, setJobVault] = useState("");
  const [jobRes, setJobRes] = useState("");
  const [jobRole, setJobRole] = useState("");
  const [restoreTarget, setRestoreTarget] = useState<{ rpArn: string; resourceType?: string } | null>(null);
  const [restoreDest, setRestoreDest] = useState("");
  const [restoreRole, setRestoreRole] = useState("");
  const [busy, setBusy] = useState(false);

  const refresh = () => qc.invalidateQueries({ queryKey: ["backup-overview"] });

  const selectedVault: BackupVault | undefined = view === "vaults" && vCol.selectedItems.length === 1 ? vCol.selectedItems[0] : undefined;
  const selectedPlan: BackupPlanEntry | undefined = view === "plans" && pCol.selectedItems.length === 1 ? pCol.selectedItems[0] : undefined;
  const selectedPlanId = selectedPlan?.summary.BackupPlanId ?? null;

  useEffect(() => {
    if (selectedVault) {
      const rps = recoveryPoints.filter((r) => r.BackupVaultName === selectedVault.BackupVaultName);
      setSplitPanel({
        header: selectedVault.BackupVaultName,
        open: splitOpenRef.current || panelOpenNonce > 0,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs
              columns={2}
              items={[
                { label: "ARN", value: <AwsCopyableValue value={selectedVault.BackupVaultArn} copyLabel="Vault ARN" /> },
                { label: "Encryption key", value: selectedVault.EncryptionKeyArn || "Default" },
              ]}
            />
            <Table
              variant="embedded"
              header={<Header counter={`(${rps.length})`}>Recovery points</Header>}
              items={rps}
              columnDefinitions={[
                { id: "arn", header: "Recovery point ARN", cell: (r) => <AwsCopyableValue value={r.RecoveryPointArn} copyLabel="Recovery point ARN" /> },
                { id: "res", header: "Resource", cell: (r) => r.ResourceArn || "—" },
                { id: "status", header: "Status", cell: (r) => r.Status || "COMPLETED" },
                {
                  id: "actions",
                  header: "Actions",
                  cell: (r) => (
                    <SpaceBetween direction="horizontal" size="xs">
                      <Button
                        variant="inline-link"
                        disabled={busy}
                        onClick={() => {
                          setRestoreTarget({ rpArn: r.RecoveryPointArn, resourceType: (r as { ResourceType?: string }).ResourceType });
                          setRestoreDest("");
                          setRestoreRole(roles[0]?.arn ?? "");
                        }}
                      >
                        Restore
                      </Button>
                      <Button
                        variant="inline-link"
                        disabled={busy}
                        onClick={() => handleDeleteRP(selectedVault.BackupVaultName, r.RecoveryPointArn)}
                      >
                        Delete
                      </Button>
                    </SpaceBetween>
                  ),
                },
              ]}
              empty={<Box color="text-body-secondary">No recovery points in this vault.</Box>}
            />
          </SpaceBetween>
        ),
      });
    } else if (selectedPlan) {
      const rules = selectedPlan.detail?.BackupPlan?.Rules ?? [];
      const sels = selectedPlan.selections ?? [];
      setSplitPanel({
        header: selectedPlan.summary.BackupPlanName || selectedPlan.summary.BackupPlanId,
        open: splitOpenRef.current || panelOpenNonce > 0,
        content: (
          <SpaceBetween size="m">
            <Table
              variant="embedded"
              header={<Header counter={`(${rules.length})`}>Backup rules</Header>}
              items={rules}
              columnDefinitions={[
                { id: "name", header: "Rule name", cell: (r) => r.RuleName },
                { id: "vault", header: "Target vault", cell: (r) => r.TargetBackupVaultName },
                { id: "sched", header: "Schedule", cell: (r) => r.ScheduleExpression || "—" },
              ]}
              empty={<Box color="text-body-secondary">No rules configured.</Box>}
            />
            <Table
              variant="embedded"
              header={
                <Header
                  counter={`(${sels.length})`}
                  actions={
                    <Button
                      onClick={() => {
                        setSelName("");
                        setSelRole(roles[0]?.arn ?? "");
                        setSelRes("");
                        setSelOpen(true);
                      }}
                    >
                      Assign resources
                    </Button>
                  }
                >
                  Resource assignments
                </Header>
              }
              items={sels}
              columnDefinitions={[
                { id: "name", header: "Selection name", cell: (s) => s.SelectionName },
                { id: "role", header: "IAM role", cell: (s) => s.IamRoleArn || "—" },
                {
                  id: "actions",
                  header: "Actions",
                  cell: (s) => (
                    <Button
                      variant="inline-link"
                      disabled={busy}
                      onClick={() => handleDeleteSelection(selectedPlan.summary.BackupPlanId, s.SelectionId)}
                    >
                      Delete
                    </Button>
                  ),
                },
              ]}
              empty={<Box color="text-body-secondary">No resource assignments yet.</Box>}
            />
          </SpaceBetween>
        ),
      });
    } else {
      clearSplitPanel();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedVault?.BackupVaultName, selectedPlanId, vaults, plans, recoveryPoints, roles, panelOpenNonce, busy, activeRegion, view]);

  const handleCreateVault = async () => {
    setBusy(true);
    try {
      await awsRest("backup", "CreateBackupVault", "PUT", `/backup-vaults/${encodeURIComponent(vaultName.trim())}`, {
        region: activeRegion,
        body: {},
        parseJson: true,
      });
      notifySuccess(`Created backup vault ${vaultName.trim()}`);
      setVaultOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateBackupVault failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteRP = async (vName: string, rpArn: string) => {
    setBusy(true);
    try {
      await awsRest(
        "backup",
        "DeleteRecoveryPoint",
        "DELETE",
        `/backup-vaults/${encodeURIComponent(vName)}/recovery-points/${encodeURIComponent(rpArn)}`,
        { region: activeRegion },
      );
      notifySuccess("Deleted recovery point");
      await refresh();
    } catch (e) {
      notifyError("DeleteRecoveryPoint failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleCreatePlan = async () => {
    setBusy(true);
    try {
      await awsRest("backup", "CreateBackupPlan", "PUT", "/backup/plans/", {
        region: activeRegion,
        body: {
          BackupPlan: {
            BackupPlanName: planName.trim(),
            Rules: [
              {
                RuleName: ruleName.trim() || "daily-rule",
                TargetBackupVaultName: ruleVault,
                ScheduleExpression: ruleCron.trim() || undefined,
              },
            ],
          },
        },
        parseJson: true,
      });
      notifySuccess(`Created backup plan ${planName.trim()}`);
      setPlanOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateBackupPlan failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleCreateSelection = async () => {
    if (!selectedPlanId) return;
    setBusy(true);
    try {
      await awsRest("backup", "CreateBackupSelection", "PUT", `/backup/plans/${encodeURIComponent(selectedPlanId)}/selections/`, {
        region: activeRegion,
        body: {
          BackupSelection: {
            SelectionName: selName.trim(),
            IamRoleArn: selRole,
            Resources: [selRes.trim()],
          },
        },
        parseJson: true,
      });
      notifySuccess("Assigned resources to plan");
      setSelOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateBackupSelection failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteSelection = async (planId: string, selId: string) => {
    setBusy(true);
    try {
      await awsRest(
        "backup",
        "DeleteBackupSelection",
        "DELETE",
        `/backup/plans/${encodeURIComponent(planId)}/selections/${encodeURIComponent(selId)}`,
        { region: activeRegion },
      );
      notifySuccess("Deleted selection");
      await refresh();
    } catch (e) {
      notifyError("DeleteBackupSelection failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleStartJob = async () => {
    setBusy(true);
    try {
      await awsRest("backup", "StartBackupJob", "PUT", "/backup-jobs", {
        region: activeRegion,
        body: {
          BackupVaultName: jobVault,
          ResourceArn: jobRes.trim(),
          IamRoleArn: jobRole,
        },
        parseJson: true,
      });
      notifySuccess("Started on-demand backup job");
      setJobOpen(false);
      await refresh();
    } catch (e) {
      notifyError("StartBackupJob failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const errors = Object.entries(q.data?.errors ?? {});

  if (vaultOpen) {
    return (
      <AwsCreatePage
        title="Create backup vault"
        description="A backup vault stores and organizes your recovery points."
        service="backup"
        view="vaults"
        iconId="backup"
        submitLabel="Create vault"
        loading={busy}
        submitDisabled={!vaultName.trim()}
        onCancel={() => setVaultOpen(false)}
        onSubmit={() => void handleCreateVault()}
      >
        <Container header={<Header variant="h2">Backup vault details</Header>}>
          <FormField label="Backup vault name" description="Must contain 2 to 50 alphanumeric characters, hyphens, or underscores.">
            <Input value={vaultName} onChange={({ detail }) => setVaultName(detail.value)} placeholder="primary-vault" />
          </FormField>
        </Container>
      </AwsCreatePage>
    );
  }

  if (planOpen) {
    return (
      <AwsCreatePage
        title="Create backup plan"
        description="Define when and how AWS Backup backs up your AWS resources."
        service="backup"
        view="plans"
        iconId="backup"
        submitLabel="Create plan"
        loading={busy}
        submitDisabled={!planName.trim() || !ruleVault}
        onCancel={() => setPlanOpen(false)}
        onSubmit={() => void handleCreatePlan()}
        summary={
          <Container header={<Header variant="h2">Plan summary</Header>}>
            <KeyValuePairs
              items={[
                { label: "Plan name", value: planName.trim() || "—" },
                { label: "Rule name", value: ruleName || "—" },
                { label: "Target vault", value: ruleVault || "—" },
                { label: "Schedule", value: ruleCron || "—" },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Backup plan name</Header>}>
          <FormField label="Backup plan name">
            <Input value={planName} onChange={({ detail }) => setPlanName(detail.value)} placeholder="daily-plan" />
          </FormField>
        </Container>
        <Container header={<Header variant="h2">Backup rule configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Rule name">
              <Input value={ruleName} onChange={({ detail }) => setRuleName(detail.value)} />
            </FormField>
            <FormField label="Target backup vault">
              <Select
                selectedOption={ruleVault ? { value: ruleVault, label: ruleVault } : null}
                onChange={({ detail }) => setRuleVault(detail.selectedOption.value || "")}
                options={vaults.map((v) => ({ value: v.BackupVaultName, label: v.BackupVaultName }))}
                placeholder="Select vault"
              />
            </FormField>
            <FormField label="Schedule expression">
              <Input value={ruleCron} onChange={({ detail }) => setRuleCron(detail.value)} />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {q.data?.truncated && <Alert type="warning">Results were truncated.</Alert>}
      {errors.length > 0 && (
        <Alert type="warning" header="Some Backup API calls returned errors">
          {errors.map(([k, v]) => (
            <div key={k}>
              <strong>{k}:</strong> {v}
            </div>
          ))}
        </Alert>
      )}

      {view === "vaults" && (
        <Table<BackupVault>
          {...vCol.tableProps}
          stickyHeader={false}
          onSelectionChange={({ detail }) => {
            vCol.setSelectedItems(detail.selectedItems);
            if (detail.selectedItems.length === 1) setPanelOpenNonce((n) => n + 1);
          }}
          header={
            <Header
              variant="h1"
              counter={vCol.headerCounter}
              info={<AwsInfoLink service="backup" view="vaults" />}
              description="Centralized backup vaults, schedules, recovery points, and jobs"
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => refresh()} />
                  <ButtonDropdown
                    disabled={vCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") setDeleteVaultsModal([...vCol.selectedItems]);
                    }}
                    items={[{ id: "delete", text: vCol.selectedItems.length > 1 ? `Delete (${vCol.selectedItems.length})` : "Delete" }]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button
                    variant="primary"
                    onClick={() => {
                      setVaultName("");
                      setVaultOpen(true);
                    }}
                  >
                    Create backup vault
                  </Button>
                </SpaceBetween>
              }
            >
              <span style={{ display: "inline-flex", alignItems: "center", gap: 10 }}>
                <ServiceIcon id="backup" size="md" />
                Backup vaults
              </span>
            </Header>
          }
        />
      )}

      {view === "plans" && (
        <Table<BackupPlanEntry>
          {...pCol.tableProps}
          stickyHeader={false}
          onSelectionChange={({ detail }) => {
            pCol.setSelectedItems(detail.selectedItems);
            if (detail.selectedItems.length === 1) setPanelOpenNonce((n) => n + 1);
          }}
          header={
            <Header
              variant="h1"
              counter={pCol.headerCounter}
              info={<AwsInfoLink service="backup" view="plans" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => refresh()} />
                  <ButtonDropdown
                    disabled={pCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") setDeletePlansModal([...pCol.selectedItems]);
                    }}
                    items={[{ id: "delete", text: pCol.selectedItems.length > 1 ? `Delete (${pCol.selectedItems.length})` : "Delete" }]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button
                    variant="primary"
                    onClick={() => {
                      setPlanName("");
                      setRuleName("daily-rule");
                      setRuleVault(vaults[0]?.BackupVaultName ?? "");
                      setRuleCron("cron(0 5 ? * * *)");
                      setPlanOpen(true);
                    }}
                  >
                    Create backup plan
                  </Button>
                </SpaceBetween>
              }
            >
              <span style={{ display: "inline-flex", alignItems: "center", gap: 10 }}>
                <ServiceIcon id="backup" size="md" />
                Backup plans
              </span>
            </Header>
          }
        />
      )}

      {view === "jobs" && (
        <SpaceBetween size="l">
          <Table<BackupJobRow>
            {...jCol.tableProps}
            stickyHeader={false}
            header={
              <Header
                variant="h1"
                counter={jCol.headerCounter}
                info={<AwsInfoLink service="backup" view="jobs" />}
                actions={
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button iconName="refresh" onClick={() => { void refresh(); void restoreQ.refetch(); }} />
                    <Button
                      variant="primary"
                      onClick={() => {
                        setJobVault(vaults[0]?.BackupVaultName ?? "");
                        setJobRes("");
                        setJobRole(roles[0]?.arn ?? "");
                        setJobOpen(true);
                      }}
                    >
                      Create on-demand backup
                    </Button>
                  </SpaceBetween>
                }
              >
                <span style={{ display: "inline-flex", alignItems: "center", gap: 10 }}>
                  <ServiceIcon id="backup" size="md" />
                  Backup jobs
                </span>
              </Header>
            }
          />
          <Table<RestoreJobRow>
            items={restoreQ.data?.RestoreJobs ?? []}
            loading={restoreQ.isLoading}
            header={<Header variant="h2" counter={`(${restoreQ.data?.RestoreJobs?.length ?? 0})`}>Restore jobs</Header>}
            columnDefinitions={[
              { id: "id", header: "Restore job ID", cell: (r) => <AwsCopyableValue value={r.RestoreJobId} copyLabel="Restore job ID" /> },
              { id: "type", header: "Resource type", cell: (r) => r.ResourceType || "—" },
              { id: "status", header: "Status", cell: (r) => <StatusIndicator type={r.Status === "COMPLETED" ? "success" : r.Status === "FAILED" ? "error" : "in-progress"}>{r.Status || "COMPLETED"}</StatusIndicator> },
              { id: "created", header: "Created resource", cell: (r) => <AwsCopyableValue value={r.CreatedResourceArn} copyLabel="ARN" /> },
              { id: "size", header: "Size (bytes)", cell: (r) => r.BackupSizeInBytes ?? "—" },
            ]}
            empty={<Box color="text-body-secondary">No restore jobs yet. Restore any recovery point from a backup vault.</Box>}
          />
        </SpaceBetween>
      )}

      <Modal
        visible={restoreTarget !== null}
        onDismiss={() => setRestoreTarget(null)}
        header="Restore recovery point"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setRestoreTarget(null)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={async () => {
                  if (!restoreTarget) return;
                  setBusy(true);
                  try {
                    const meta: Record<string, string> = {};
                    if (restoreDest.trim()) {
                      if (restoreTarget.resourceType === "S3") meta.DestinationBucketName = restoreDest.trim();
                      else if (restoreTarget.resourceType === "DynamoDB") meta.TargetTableName = restoreDest.trim();
                      else if (restoreTarget.resourceType === "RDS") meta.DBInstanceIdentifier = restoreDest.trim();
                    }
                    await awsRest("backup", "StartRestoreJob", "PUT", "/restore-jobs", {
                      region: activeRegion,
                      body: { RecoveryPointArn: restoreTarget.rpArn, Metadata: meta, IamRoleArn: restoreRole || undefined, ResourceType: restoreTarget.resourceType },
                      parseJson: true,
                    });
                    notifySuccess("Started restore job");
                    setRestoreTarget(null);
                    await qc.invalidateQueries({ queryKey: ["backup-restore-jobs"] });
                  } catch (e) {
                    notifyError("StartRestoreJob failed", (e as Error).message);
                  } finally {
                    setBusy(false);
                  }
                }}
              >
                Restore backup
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Recovery point ARN">
            <AwsCopyableValue value={restoreTarget?.rpArn} copyLabel="ARN" />
          </FormField>
          <FormField label={restoreTarget?.resourceType === "S3" ? "Target bucket name (optional)" : restoreTarget?.resourceType === "DynamoDB" ? "Target table name (optional)" : "Target DB identifier (optional)"}>
            <Input value={restoreDest} onChange={({ detail }) => setRestoreDest(detail.value)} placeholder="Leave blank to restore in-place / default name" />
          </FormField>
          <FormField label="IAM role">
            <Select
              selectedOption={restoreRole ? { value: restoreRole, label: restoreRole } : null}
              onChange={({ detail }) => setRestoreRole(detail.selectedOption.value || "")}
              options={roles.map((r) => ({ value: r.arn, label: `${r.name} (${r.arn})` }))}
            />
          </FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={selOpen}
        onDismiss={() => setSelOpen(false)}
        header="Assign resources"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setSelOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} disabled={!selName.trim() || !selRole || !selRes.trim()} onClick={handleCreateSelection}>
                Assign
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Selection name">
            <Input value={selName} onChange={({ detail }) => setSelName(detail.value)} placeholder="s3-selection" />
          </FormField>
          <FormField label="IAM role">
            <Select
              selectedOption={selRole ? { value: selRole, label: selRole } : null}
              onChange={({ detail }) => setSelRole(detail.selectedOption.value || "")}
              options={roles.map((r) => ({ value: r.arn, label: `${r.name} (${r.arn})` }))}
            />
          </FormField>
          <FormField label="Resource ARN">
            <Input value={selRes} onChange={({ detail }) => setSelRes(detail.value)} placeholder="arn:aws:s3:::my-bucket" />
          </FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={jobOpen}
        onDismiss={() => setJobOpen(false)}
        header="Create on-demand backup"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setJobOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} disabled={!jobVault || !jobRes.trim() || !jobRole} onClick={handleStartJob}>
                Start backup job
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Backup vault">
            <Select
              selectedOption={jobVault ? { value: jobVault, label: jobVault } : null}
              onChange={({ detail }) => setJobVault(detail.selectedOption.value || "")}
              options={vaults.map((v) => ({ value: v.BackupVaultName, label: v.BackupVaultName }))}
            />
          </FormField>
          <FormField label="Resource ARN">
            <Input value={jobRes} onChange={({ detail }) => setJobRes(detail.value)} placeholder="arn:aws:s3:::my-bucket" />
          </FormField>
          <FormField label="IAM role">
            <Select
              selectedOption={jobRole ? { value: jobRole, label: jobRole } : null}
              onChange={({ detail }) => setJobRole(detail.selectedOption.value || "")}
              options={roles.map((r) => ({ value: r.arn, label: `${r.name} (${r.arn})` }))}
            />
          </FormField>
        </SpaceBetween>
      </Modal>

      <AwsConfirmDeleteModal
        visible={deleteVaultsModal !== null}
        title={`Delete backup vault${(deleteVaultsModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="backup vault"
        resourceNames={(deleteVaultsModal ?? []).map((v) => v.BackupVaultName)}
        confirmWord={(deleteVaultsModal?.length ?? 0) === 1 ? deleteVaultsModal![0].BackupVaultName : "delete"}
        loading={busy}
        onDismiss={() => setDeleteVaultsModal(null)}
        onConfirm={async () => {
          const items = deleteVaultsModal ?? [];
          if (items.length === 0) return;
          setBusy(true);
          try {
            for (const v of items) {
              await awsRest("backup", "DeleteBackupVault", "DELETE", `/backup-vaults/${encodeURIComponent(v.BackupVaultName)}`, { region: activeRegion });
            }
            notifySuccess(`Deleted ${items.length} backup vault(s)`);
            vCol.setSelectedItems([]);
            setDeleteVaultsModal(null);
            await refresh();
          } catch (e) {
            notifyError("DeleteBackupVault failed", (e as Error).message);
          } finally {
            setBusy(false);
          }
        }}
      />

      <AwsConfirmDeleteModal
        visible={deletePlansModal !== null}
        title={`Delete backup plan${(deletePlansModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="backup plan"
        resourceNames={(deletePlansModal ?? []).map((p) => p.summary.BackupPlanName || p.summary.BackupPlanId)}
        confirmWord={(deletePlansModal?.length ?? 0) === 1 ? deletePlansModal![0].summary.BackupPlanName || deletePlansModal![0].summary.BackupPlanId : "delete"}
        loading={busy}
        onDismiss={() => setDeletePlansModal(null)}
        onConfirm={async () => {
          const items = deletePlansModal ?? [];
          if (items.length === 0) return;
          setBusy(true);
          try {
            for (const p of items) {
              await awsRest("backup", "DeleteBackupPlan", "DELETE", `/backup/plans/${encodeURIComponent(p.summary.BackupPlanId)}`, { region: activeRegion });
            }
            notifySuccess(`Deleted ${items.length} backup plan(s)`);
            pCol.setSelectedItems([]);
            setDeletePlansModal(null);
            await refresh();
          } catch (e) {
            notifyError("DeleteBackupPlan failed", (e as Error).message);
          } finally {
            setBusy(false);
          }
        }}
      />
    </SpaceBetween>
  );
}
