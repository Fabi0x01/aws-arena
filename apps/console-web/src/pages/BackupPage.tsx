import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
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
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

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

  const q = useQuery({
    queryKey: ["backup-overview", activeRegion],
    queryFn: () => fetchBackupOverview(activeRegion),
  });
  const iamQ = useQuery({
    queryKey: ["iam-roles"],
    queryFn: () => apiGet<{ roles?: Array<{ arn: string; name: string }> }>("/api/console/iam/overview"),
  });

  const vaults = q.data?.vaults ?? [];
  const plans = q.data?.plans ?? [];
  const jobs = q.data?.jobs ?? [];
  const recoveryPoints = q.data?.recovery_points ?? [];
  const roles = iamQ.data?.roles ?? [];

  const vCol = useResourceCollection({
    items: vaults,
    filterText: (v) => v.BackupVaultName,
    resetKey: `${activeRegion}-${view}`,
  });
  const pCol = useResourceCollection({
    items: plans,
    filterText: (p) => `${p.summary.BackupPlanName ?? ""} ${p.summary.BackupPlanId}`,
    resetKey: `${activeRegion}-${view}`,
  });
  const jCol = useResourceCollection({
    items: jobs,
    filterText: (j) => `${j.BackupJobId} ${j.BackupVaultName ?? ""} ${j.ResourceArn ?? ""}`,
    resetKey: `${activeRegion}-${view}`,
  });

  const [selectedVaultName, setSelectedVaultName] = useState<string | null>(null);
  const [selectedPlanId, setSelectedPlanId] = useState<string | null>(null);
  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;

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
  const [busy, setBusy] = useState(false);

  const refresh = () => qc.invalidateQueries({ queryKey: ["backup-overview"] });

  const selectedVault: BackupVault | undefined =
    view === "vaults" && selectedVaultName ? vaults.find((v) => v.BackupVaultName === selectedVaultName) : undefined;
  const selectedPlan: BackupPlanEntry | undefined =
    view === "plans" && selectedPlanId ? plans.find((p) => p.summary.BackupPlanId === selectedPlanId) : undefined;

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
                { label: "ARN", value: selectedVault.BackupVaultArn || "—" },
                { label: "Encryption key", value: selectedVault.EncryptionKeyArn || "Default" },
              ]}
            />
            <Table
              variant="embedded"
              header={<Header counter={`(${rps.length})`}>Recovery points</Header>}
              items={rps}
              columnDefinitions={[
                { id: "arn", header: "Recovery point ARN", cell: (r) => r.RecoveryPointArn },
                { id: "res", header: "Resource", cell: (r) => r.ResourceArn || "—" },
                { id: "status", header: "Status", cell: (r) => r.Status || "COMPLETED" },
                {
                  id: "actions",
                  header: "Actions",
                  cell: (r) => (
                    <Button
                      variant="inline-link"
                      disabled={busy}
                      onClick={() => handleDeleteRP(selectedVault.BackupVaultName, r.RecoveryPointArn)}
                    >
                      Delete
                    </Button>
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
  }, [selectedVaultName, selectedPlanId, vaults, plans, recoveryPoints, roles, panelOpenNonce, busy, activeRegion, view]);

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

  const handleDeleteVault = async (name: string) => {
    setBusy(true);
    try {
      await awsRest("backup", "DeleteBackupVault", "DELETE", `/backup-vaults/${encodeURIComponent(name)}`, {
        region: activeRegion,
      });
      notifySuccess(`Deleted vault ${name}`);
      if (selectedVaultName === name) setSelectedVaultName(null);
      await refresh();
    } catch (e) {
      notifyError("DeleteBackupVault failed", (e as Error).message);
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

  const handleDeletePlan = async (id: string) => {
    setBusy(true);
    try {
      await awsRest("backup", "DeleteBackupPlan", "DELETE", `/backup/plans/${encodeURIComponent(id)}`, {
        region: activeRegion,
      });
      notifySuccess("Deleted backup plan");
      if (selectedPlanId === id) setSelectedPlanId(null);
      await refresh();
    } catch (e) {
      notifyError("DeleteBackupPlan failed", (e as Error).message);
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
      notifySuccess(`Assigned resources to plan`);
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

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Centralized backup vaults, schedules, recovery points, and jobs"
        actions={<Button iconName="refresh" onClick={() => refresh()}>Refresh</Button>}
      >
        <span style={{ display: "inline-flex", alignItems: "center", gap: 10 }}>
          <ServiceIcon id="backup" size="md" />
          AWS Backup
        </span>
      </Header>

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
        <Table
          loading={q.isLoading}
          items={vCol.pageItems}
          filter={vCol.filterControl()} pagination={vCol.paginationControl()} preferences={vCol.preferencesControl()}
          selectionType="single"
          selectedItems={selectedVault ? [selectedVault] : []}
          onSelectionChange={({ detail }) => {
            const v = detail.selectedItems[0];
            setSelectedVaultName(v?.BackupVaultName ?? null);
            if (v) setPanelOpenNonce((n) => n + 1);
          }}
          header={
            <Header
              counter={`(${vaults.length})`}
              actions={
                <Button
                  variant="primary"
                  onClick={() => {
                    setVaultName("");
                    setVaultOpen(true);
                  }}
                >
                  Create backup vault
                </Button>
              }
            >
              Backup vaults
            </Header>
          }
          columnDefinitions={[
            {
              id: "name",
              header: "Name",
              cell: (v) => (
                <Link
                  href={`#backup/vaults/${encodeURIComponent(v.BackupVaultName)}`}
                  onFollow={(e) => {
                    e.preventDefault();
                    setSelectedVaultName(v.BackupVaultName);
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
              cell: (v) => recoveryPoints.filter((r) => r.BackupVaultName === v.BackupVaultName).length,
            },
            { id: "arn", header: "ARN", cell: (v) => v.BackupVaultArn || "—" },
            {
              id: "actions",
              header: "Actions",
              cell: (v) => (
                <Button variant="inline-link" disabled={busy} onClick={() => handleDeleteVault(v.BackupVaultName)}>
                  Delete
                </Button>
              ),
            },
          ]}
          empty={<Box color="text-body-secondary">No backup vaults found.</Box>}
        />
      )}

      {view === "plans" && (
        <Table
          loading={q.isLoading}
          items={pCol.pageItems}
          filter={pCol.filterControl()} pagination={pCol.paginationControl()} preferences={pCol.preferencesControl()}
          selectionType="single"
          selectedItems={selectedPlan ? [selectedPlan] : []}
          onSelectionChange={({ detail }) => {
            const p = detail.selectedItems[0];
            setSelectedPlanId(p?.summary.BackupPlanId ?? null);
            if (p) setPanelOpenNonce((n) => n + 1);
          }}
          header={
            <Header
              counter={`(${plans.length})`}
              actions={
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
              }
            >
              Backup plans
            </Header>
          }
          columnDefinitions={[
            {
              id: "name",
              header: "Plan name",
              cell: (p) => (
                <Link
                  href={`#backup/plans/${encodeURIComponent(p.summary.BackupPlanId)}`}
                  onFollow={(e) => {
                    e.preventDefault();
                    setSelectedPlanId(p.summary.BackupPlanId);
                    setPanelOpenNonce((n) => n + 1);
                  }}
                >
                  <ResourceLabel type="backup-plan" name={p.summary.BackupPlanName || p.summary.BackupPlanId} />
                </Link>
              ),
            },
            { id: "rules", header: "Rules", cell: (p) => p.detail?.BackupPlan?.Rules?.length ?? 0 },
            { id: "sels", header: "Assignments", cell: (p) => p.selections?.length ?? 0 },
            {
              id: "actions",
              header: "Actions",
              cell: (p) => (
                <Button variant="inline-link" disabled={busy} onClick={() => handleDeletePlan(p.summary.BackupPlanId)}>
                  Delete
                </Button>
              ),
            },
          ]}
          empty={<Box color="text-body-secondary">No backup plans found.</Box>}
        />
      )}

      {view === "jobs" && (
        <Table
          loading={q.isLoading}
          items={jCol.pageItems}
          filter={jCol.filterControl()} pagination={jCol.paginationControl()} preferences={jCol.preferencesControl()}
          header={
            <Header
              counter={`(${jobs.length})`}
              actions={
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
              }
            >
              Backup jobs
            </Header>
          }
          columnDefinitions={[
            { id: "id", header: "Job ID", cell: (j) => <ResourceLabel type="backup-job" name={j.BackupJobId} /> },
            { id: "vault", header: "Vault", cell: (j) => j.BackupVaultName || "—" },
            { id: "res", header: "Resource ARN", cell: (j) => j.ResourceArn || "—" },
            {
              id: "state",
              header: "Status",
              cell: (j) => (
                <StatusIndicator type={jobStatusType(j.State)}>{j.State || "CREATED"}</StatusIndicator>
              ),
            },
          ]}
          empty={<Box color="text-body-secondary">No backup jobs yet.</Box>}
        />
      )}

      <Modal
        visible={vaultOpen}
        onDismiss={() => setVaultOpen(false)}
        header="Create backup vault"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setVaultOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} disabled={!vaultName.trim()} onClick={handleCreateVault}>
                Create vault
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="Backup vault name">
          <Input value={vaultName} onChange={({ detail }) => setVaultName(detail.value)} placeholder="primary-vault" />
        </FormField>
      </Modal>

      <Modal
        visible={planOpen}
        onDismiss={() => setPlanOpen(false)}
        header="Create backup plan"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setPlanOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} disabled={!planName.trim() || !ruleVault} onClick={handleCreatePlan}>
                Create plan
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Backup plan name">
            <Input value={planName} onChange={({ detail }) => setPlanName(detail.value)} placeholder="daily-plan" />
          </FormField>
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
    </SpaceBetween>
  );
}
