import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";

const TARGET = "AnyScaleFrontendService";
const NAMESPACES = ["ecs", "dynamodb", "rds", "lambda", "elasticache", "custom-resource"].map((v) => ({ label: v, value: v }));
const DIMENSIONS = [
  "ecs:service:DesiredCount",
  "dynamodb:table:ReadCapacityUnits",
  "dynamodb:table:WriteCapacityUnits",
  "rds:cluster:ReadReplicaCount",
  "lambda:function:ProvisionedConcurrency",
].map((v) => ({ label: v, value: v }));

interface ScalableTargetRow {
  ServiceNamespace: string;
  ResourceId: string;
  ScalableDimension: string;
  MinCapacity?: number;
  MaxCapacity?: number;
  ScalableTargetARN?: string;
  RoleARN?: string;
}

interface ScalingPolicyRow {
  PolicyARN?: string;
  PolicyName: string;
  ServiceNamespace: string;
  ResourceId: string;
  ScalableDimension: string;
  PolicyType?: string;
}

interface ScheduledActionRow {
  ScheduledActionName: string;
  ScheduledActionARN?: string;
  ServiceNamespace: string;
  ResourceId: string;
  ScalableDimension: string;
  Schedule?: string;
  Timezone?: string;
}

interface ScalingActivityRow {
  ActivityId: string;
  ServiceNamespace: string;
  ResourceId: string;
  ScalableDimension: string;
  Description?: string;
  Cause?: string;
  StatusCode?: string;
  StartTime?: number;
}

export function ApplicationAutoScalingPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view =
    route.view === "policies" || route.view === "schedules" || route.view === "activities"
      ? route.view
      : "targets";
  useLayoutContentType("table");

  const [nsFilter, setNsFilter] = useState("ecs");
  const [busy, setBusy] = useState(false);

  const [targetOpen, setTargetOpen] = useState(false);
  const [tResId, setTResId] = useState("service/default/web");
  const [tDim, setTDim] = useState("ecs:service:DesiredCount");
  const [tMin, setTMin] = useState("1");
  const [tMax, setTMax] = useState("5");
  const [deleteTarget, setDeleteTarget] = useState<ScalableTargetRow | null>(null);

  const [policyOpen, setPolicyOpen] = useState(false);
  const [pName, setPName] = useState("cpu-target-tracking");
  const [pTargetVal, setPTargetVal] = useState("70");
  const [deletePolicy, setDeletePolicy] = useState<ScalingPolicyRow | null>(null);

  const [schedOpen, setSchedOpen] = useState(false);
  const [sName, setSName] = useState("scale-up-morning");
  const [sExpr, setSExpr] = useState("cron(0 8 * * ? *)");
  const [deleteSched, setDeleteSched] = useState<ScheduledActionRow | null>(null);

  const targetsQ = useQuery({
    queryKey: ["aas", "targets", activeRegion, nsFilter],
    queryFn: () =>
      awsJson<{ ScalableTargets?: ScalableTargetRow[] }>(
        "application-autoscaling",
        TARGET,
        "DescribeScalableTargets",
        { ServiceNamespace: nsFilter },
        "1.1",
        activeRegion,
      ),
  });

  const policiesQ = useQuery({
    queryKey: ["aas", "policies", activeRegion, nsFilter],
    queryFn: () =>
      awsJson<{ ScalingPolicies?: ScalingPolicyRow[] }>(
        "application-autoscaling",
        TARGET,
        "DescribeScalingPolicies",
        { ServiceNamespace: nsFilter },
        "1.1",
        activeRegion,
      ),
    enabled: view === "policies",
  });

  const schedulesQ = useQuery({
    queryKey: ["aas", "schedules", activeRegion, nsFilter],
    queryFn: () =>
      awsJson<{ ScheduledActions?: ScheduledActionRow[] }>(
        "application-autoscaling",
        TARGET,
        "DescribeScheduledActions",
        { ServiceNamespace: nsFilter },
        "1.1",
        activeRegion,
      ),
    enabled: view === "schedules",
  });

  const activitiesQ = useQuery({
    queryKey: ["aas", "activities", activeRegion, nsFilter],
    queryFn: () =>
      awsJson<{ ScalingActivities?: ScalingActivityRow[] }>(
        "application-autoscaling",
        TARGET,
        "DescribeScalingActivities",
        { ServiceNamespace: nsFilter },
        "1.1",
        activeRegion,
      ),
    enabled: view === "activities",
  });

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      await qc.invalidateQueries({ queryKey: ["aas"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const targetCols = useMemo<AwsColumnDef<ScalableTargetRow>[]>(
    () => [
      { id: "res", header: "Resource ID", alwaysVisible: true, sortValue: (r) => r.ResourceId, cell: (r) => <span className="aws-mono">{r.ResourceId}</span> },
      { id: "ns", header: "Namespace", sortValue: (r) => r.ServiceNamespace, cell: (r) => r.ServiceNamespace },
      { id: "dim", header: "Scalable dimension", sortValue: (r) => r.ScalableDimension, cell: (r) => r.ScalableDimension },
      { id: "min", header: "Min capacity", cell: (r) => String(r.MinCapacity ?? 0) },
      { id: "max", header: "Max capacity", cell: (r) => String(r.MaxCapacity ?? 0) },
    ],
    [],
  );

  const policyCols = useMemo<AwsColumnDef<ScalingPolicyRow>[]>(
    () => [
      { id: "name", header: "Policy name", alwaysVisible: true, sortValue: (r) => r.PolicyName, cell: (r) => r.PolicyName },
      { id: "type", header: "Policy type", cell: (r) => r.PolicyType || "TargetTrackingScaling" },
      { id: "res", header: "Resource ID", cell: (r) => <span className="aws-mono">{r.ResourceId}</span> },
      { id: "dim", header: "Dimension", cell: (r) => r.ScalableDimension },
      { id: "actions", header: "Actions", cell: (r) => <Button disabled={busy} onClick={() => setDeletePolicy(r)}>Delete</Button> },
    ],
    [busy],
  );

  const schedCols = useMemo<AwsColumnDef<ScheduledActionRow>[]>(
    () => [
      { id: "name", header: "Action name", alwaysVisible: true, sortValue: (r) => r.ScheduledActionName, cell: (r) => r.ScheduledActionName },
      { id: "sched", header: "Schedule", cell: (r) => <span className="aws-mono">{r.Schedule || "—"}</span> },
      { id: "res", header: "Resource ID", cell: (r) => <span className="aws-mono">{r.ResourceId}</span> },
      { id: "actions", header: "Actions", cell: (r) => <Button disabled={busy} onClick={() => setDeleteSched(r)}>Delete</Button> },
    ],
    [busy],
  );

  const actCols = useMemo<AwsColumnDef<ScalingActivityRow>[]>(
    () => [
      { id: "id", header: "Activity ID", alwaysVisible: true, cell: (r) => <AwsCopyableValue value={r.ActivityId} copyLabel="Activity ID" /> },
      { id: "res", header: "Resource ID", cell: (r) => <span className="aws-mono">{r.ResourceId}</span> },
      { id: "desc", header: "Description", cell: (r) => r.Description || "—" },
      { id: "status", header: "Status", cell: (r) => <StatusIndicator type={r.StatusCode === "Successful" ? "success" : "info"}>{r.StatusCode || "Successful"}</StatusIndicator> },
    ],
    [],
  );

  const targetsCol = useAwsCollection<ScalableTargetRow>({
    items: targetsQ.data?.ScalableTargets ?? [],
    columnDefinitions: targetCols,
    trackBy: (r) => `${r.ServiceNamespace}|${r.ResourceId}|${r.ScalableDimension}`,
    storageKey: "aas.targets",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter scalable targets",
    filteringProperties: [
      { key: "res", propertyLabel: "Resource ID", getValue: (r) => r.ResourceId },
      { key: "dim", propertyLabel: "Dimension", getValue: (r) => r.ScalableDimension },
    ],
    resetKey: `${activeRegion}-${nsFilter}`,
    stickyHeader: false,
    loading: targetsQ.isLoading,
    emptyTitle: "No scalable targets",
    emptySubtitle: `Register a scalable target under the ${nsFilter} namespace.`,
    tableLabel: "Scalable targets",
  });

  const policiesCol = useAwsCollection<ScalingPolicyRow>({
    items: policiesQ.data?.ScalingPolicies ?? [],
    columnDefinitions: policyCols,
    trackBy: (r) => `${r.ServiceNamespace}|${r.ResourceId}|${r.PolicyName}`,
    storageKey: "aas.policies",
    filterMode: "property",
    filteringPlaceholder: "Filter scaling policies",
    filteringProperties: [{ key: "name", propertyLabel: "Policy name", getValue: (r) => r.PolicyName }],
    resetKey: `${activeRegion}-${nsFilter}`,
    stickyHeader: false,
    loading: policiesQ.isLoading,
    emptyTitle: "No scaling policies",
    emptySubtitle: "Create a target tracking or step scaling policy for a registered target.",
    tableLabel: "Scaling policies",
  });

  const schedsCol = useAwsCollection<ScheduledActionRow>({
    items: schedulesQ.data?.ScheduledActions ?? [],
    columnDefinitions: schedCols,
    trackBy: (r) => `${r.ServiceNamespace}|${r.ResourceId}|${r.ScheduledActionName}`,
    storageKey: "aas.schedules",
    filterMode: "property",
    filteringPlaceholder: "Filter scheduled actions",
    filteringProperties: [{ key: "name", propertyLabel: "Action name", getValue: (r) => r.ScheduledActionName }],
    resetKey: `${activeRegion}-${nsFilter}`,
    stickyHeader: false,
    loading: schedulesQ.isLoading,
    emptyTitle: "No scheduled actions",
    emptySubtitle: "Schedule recurring capacity adjustments with cron or rate expressions.",
    tableLabel: "Scheduled actions",
  });

  const actsCol = useAwsCollection<ScalingActivityRow>({
    items: activitiesQ.data?.ScalingActivities ?? [],
    columnDefinitions: actCols,
    trackBy: (r) => r.ActivityId,
    storageKey: "aas.activities",
    filterMode: "property",
    filteringPlaceholder: "Filter scaling activities",
    filteringProperties: [{ key: "res", propertyLabel: "Resource ID", getValue: (r) => r.ResourceId }],
    resetKey: `${activeRegion}-${nsFilter}`,
    stickyHeader: false,
    loading: activitiesQ.isLoading,
    emptyTitle: "No scaling activities",
    emptySubtitle: "Target and policy updates will record scaling activity history here.",
    tableLabel: "Scaling activities",
  });

  const selTarget = targetsCol.selectedItems[0];

  useEffect(() => {
    if (view !== "targets" || !selTarget) {
      clearSplitPanel();
      return;
    }
    setSplitPanel({
      header: `Target: ${selTarget.ResourceId}`,
      open: true,
      content: (
        <KeyValuePairs
          columns={2}
          items={[
            { label: "Namespace", value: selTarget.ServiceNamespace },
            { label: "Dimension", value: selTarget.ScalableDimension },
            { label: "Min / Max capacity", value: `${selTarget.MinCapacity ?? 0} – ${selTarget.MaxCapacity ?? 0}` },
            { label: "ARN", value: <AwsCopyableValue value={selTarget.ScalableTargetARN || ""} copyLabel="Target ARN" /> },
          ]}
        />
      ),
    });
  }, [view, selTarget, setSplitPanel, clearSplitPanel]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  const nsSelector = (
    <Select
      selectedOption={NAMESPACES.find((o) => o.value === nsFilter) ?? NAMESPACES[0]}
      onChange={({ detail }) => setNsFilter(detail.selectedOption.value || "ecs")}
      options={NAMESPACES}
    />
  );

  return (
    <SpaceBetween size="l">
      {(targetsQ.error || policiesQ.error || schedulesQ.error || activitiesQ.error) && (
        <AccessDeniedAlert error={targetsQ.error || policiesQ.error || schedulesQ.error || activitiesQ.error} />
      )}

      {view === "targets" && (
        <Table<ScalableTargetRow>
          {...targetsCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={targetsCol.headerCounter}
              info={<AwsInfoLink service="application-autoscaling" view="targets" />}
              description="Automatically scale AWS resources across ECS, DynamoDB, RDS, Lambda, and custom services."
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  {nsSelector}
                  <Button iconName="refresh" onClick={() => void targetsQ.refetch()} />
                  <ButtonDropdown
                    disabled={!selTarget}
                    items={[{ id: "delete", text: "Deregister" }]}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete" && selTarget) setDeleteTarget(selTarget);
                    }}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => setTargetOpen(true)}>Register target</Button>
                </SpaceBetween>
              }
            >
              Scalable targets
            </Header>
          }
        />
      )}

      {view === "policies" && (
        <Table<ScalingPolicyRow>
          {...policiesCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={policiesCol.headerCounter}
              info={<AwsInfoLink service="application-autoscaling" view="policies" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  {nsSelector}
                  <Button iconName="refresh" onClick={() => void policiesQ.refetch()} />
                  <Button variant="primary" onClick={() => setPolicyOpen(true)}>Create policy</Button>
                </SpaceBetween>
              }
            >
              Scaling policies
            </Header>
          }
        />
      )}

      {view === "schedules" && (
        <Table<ScheduledActionRow>
          {...schedsCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={schedsCol.headerCounter}
              info={<AwsInfoLink service="application-autoscaling" view="schedules" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  {nsSelector}
                  <Button iconName="refresh" onClick={() => void schedulesQ.refetch()} />
                  <Button variant="primary" onClick={() => setSchedOpen(true)}>Create scheduled action</Button>
                </SpaceBetween>
              }
            >
              Scheduled actions
            </Header>
          }
        />
      )}

      {view === "activities" && (
        <Table<ScalingActivityRow>
          {...actsCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={actsCol.headerCounter}
              info={<AwsInfoLink service="application-autoscaling" view="activities" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  {nsSelector}
                  <Button iconName="refresh" onClick={() => void activitiesQ.refetch()} />
                </SpaceBetween>
              }
            >
              Scaling activities
            </Header>
          }
        />
      )}

      <Modal
        visible={targetOpen}
        onDismiss={() => setTargetOpen(false)}
        header="Register scalable target"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setTargetOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!tResId.trim()}
                onClick={() =>
                  void run(`Registered target ${tResId.trim()}`, async () => {
                    await awsJson(
                      "application-autoscaling",
                      TARGET,
                      "RegisterScalableTarget",
                      {
                        ServiceNamespace: nsFilter,
                        ResourceId: tResId.trim(),
                        ScalableDimension: tDim,
                        MinCapacity: Number(tMin) || 0,
                        MaxCapacity: Number(tMax) || 1,
                      },
                      "1.1",
                      activeRegion,
                    );
                    setTargetOpen(false);
                  })
                }
              >
                Register
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Resource ID">
            <Input value={tResId} onChange={({ detail }) => setTResId(detail.value)} />
          </FormField>
          <FormField label="Scalable dimension">
            <Select
              selectedOption={DIMENSIONS.find((d) => d.value === tDim) ?? DIMENSIONS[0]}
              onChange={({ detail }) => setTDim(detail.selectedOption.value || DIMENSIONS[0].value)}
              options={DIMENSIONS}
            />
          </FormField>
          <ColumnLayout columns={2}>
            <FormField label="Min capacity"><Input type="number" value={tMin} onChange={({ detail }) => setTMin(detail.value)} /></FormField>
            <FormField label="Max capacity"><Input type="number" value={tMax} onChange={({ detail }) => setTMax(detail.value)} /></FormField>
          </ColumnLayout>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={policyOpen}
        onDismiss={() => setPolicyOpen(false)}
        header="Create scaling policy"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setPolicyOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!pName.trim() || !tResId.trim()}
                onClick={() =>
                  void run(`Created policy ${pName.trim()}`, async () => {
                    await awsJson(
                      "application-autoscaling",
                      TARGET,
                      "PutScalingPolicy",
                      {
                        PolicyName: pName.trim(),
                        ServiceNamespace: nsFilter,
                        ResourceId: tResId.trim(),
                        ScalableDimension: tDim,
                        PolicyType: "TargetTrackingScaling",
                        TargetTrackingScalingPolicyConfiguration: {
                          TargetValue: Number(pTargetVal) || 70,
                        },
                      },
                      "1.1",
                      activeRegion,
                    );
                    setPolicyOpen(false);
                  })
                }
              >
                Create
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Policy name"><Input value={pName} onChange={({ detail }) => setPName(detail.value)} /></FormField>
          <FormField label="Resource ID"><Input value={tResId} onChange={({ detail }) => setTResId(detail.value)} /></FormField>
          <FormField label="Target value (%)"><Input type="number" value={pTargetVal} onChange={({ detail }) => setPTargetVal(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={schedOpen}
        onDismiss={() => setSchedOpen(false)}
        header="Create scheduled action"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setSchedOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!sName.trim() || !tResId.trim()}
                onClick={() =>
                  void run(`Created scheduled action ${sName.trim()}`, async () => {
                    await awsJson(
                      "application-autoscaling",
                      TARGET,
                      "PutScheduledAction",
                      {
                        ScheduledActionName: sName.trim(),
                        ServiceNamespace: nsFilter,
                        ResourceId: tResId.trim(),
                        ScalableDimension: tDim,
                        Schedule: sExpr.trim(),
                        ScalableTargetAction: { MinCapacity: Number(tMin) || 1, MaxCapacity: Number(tMax) || 5 },
                      },
                      "1.1",
                      activeRegion,
                    );
                    setSchedOpen(false);
                  })
                }
              >
                Create
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Action name"><Input value={sName} onChange={({ detail }) => setSName(detail.value)} /></FormField>
          <FormField label="Resource ID"><Input value={tResId} onChange={({ detail }) => setTResId(detail.value)} /></FormField>
          <FormField label="Schedule expression"><Input value={sExpr} onChange={({ detail }) => setSExpr(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>

      <AwsConfirmDeleteModal
        visible={deleteTarget !== null}
        title="Deregister scalable target"
        resourceType="scalable target"
        resourceNames={deleteTarget ? [deleteTarget.ResourceId] : []}
        loading={busy}
        onDismiss={() => setDeleteTarget(null)}
        onConfirm={() =>
          deleteTarget &&
          void run(`Deregistered ${deleteTarget.ResourceId}`, async () => {
            await awsJson(
              "application-autoscaling",
              TARGET,
              "DeregisterScalableTarget",
              {
                ServiceNamespace: deleteTarget.ServiceNamespace,
                ResourceId: deleteTarget.ResourceId,
                ScalableDimension: deleteTarget.ScalableDimension,
              },
              "1.1",
              activeRegion,
            );
            setDeleteTarget(null);
            clearSplitPanel();
          })
        }
      />

      <AwsConfirmDeleteModal
        visible={deletePolicy !== null}
        title="Delete scaling policy"
        resourceType="scaling policy"
        resourceNames={deletePolicy ? [deletePolicy.PolicyName] : []}
        loading={busy}
        onDismiss={() => setDeletePolicy(null)}
        onConfirm={() =>
          deletePolicy &&
          void run(`Deleted policy ${deletePolicy.PolicyName}`, async () => {
            await awsJson(
              "application-autoscaling",
              TARGET,
              "DeleteScalingPolicy",
              {
                PolicyName: deletePolicy.PolicyName,
                ServiceNamespace: deletePolicy.ServiceNamespace,
                ResourceId: deletePolicy.ResourceId,
                ScalableDimension: deletePolicy.ScalableDimension,
              },
              "1.1",
              activeRegion,
            );
            setDeletePolicy(null);
          })
        }
      />

      <AwsConfirmDeleteModal
        visible={deleteSched !== null}
        title="Delete scheduled action"
        resourceType="scheduled action"
        resourceNames={deleteSched ? [deleteSched.ScheduledActionName] : []}
        loading={busy}
        onDismiss={() => setDeleteSched(null)}
        onConfirm={() =>
          deleteSched &&
          void run(`Deleted action ${deleteSched.ScheduledActionName}`, async () => {
            await awsJson(
              "application-autoscaling",
              TARGET,
              "DeleteScheduledAction",
              {
                ScheduledActionName: deleteSched.ScheduledActionName,
                ServiceNamespace: deleteSched.ServiceNamespace,
                ResourceId: deleteSched.ResourceId,
                ScalableDimension: deleteSched.ScalableDimension,
              },
              "1.1",
              activeRegion,
            );
            setDeleteSched(null);
          })
        }
      />
    </SpaceBetween>
  );
}
