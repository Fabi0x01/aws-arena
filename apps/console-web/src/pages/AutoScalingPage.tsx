import { useEffect, useRef, useState } from "react";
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
import Multiselect from "@cloudscape-design/components/multiselect";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import {
  fetchAutoScalingOverview,
  fetchELBv2Overview,
  type ASGGroup,
  type ASGInstance,
  type ASGScalingActivity,
  type ASGScalingPolicy,
  type LaunchTemplateSummary,
} from "../api";
import { awsQuery, utf8ToBase64 } from "../awsClient";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  AwsSubnetMultiselect,
  useAwsCollection,
  type AwsColumnDef,
  type AwsPropertyFilterDef,
} from "../components/aws";
import { ResourceLabel } from "../components/ResourceTable";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { useVPCOverview } from "./VPCPage";

const ASG_FILTERS: AwsPropertyFilterDef<ASGGroup>[] = [
  { key: "name", propertyLabel: "Name", getValue: (g) => g.name },
  { key: "launch_template", propertyLabel: "Launch template", getValue: (g) => g.launchTemplateName || g.launchTemplateId },
  { key: "health_check", propertyLabel: "Health check", operators: ["=", "!="], getValue: (g) => g.healthCheckType || "EC2" },
  { key: "desired", propertyLabel: "Desired capacity", operators: ["=", "!=", ">", "<"], getValue: (g) => g.desiredCapacity },
];

const LT_FILTERS: AwsPropertyFilterDef<LaunchTemplateSummary>[] = [
  { key: "name", propertyLabel: "Name", getValue: (l) => l.name },
  { key: "id", propertyLabel: "Launch template ID", getValue: (l) => l.id },
  { key: "latest_version", propertyLabel: "Latest version", operators: ["=", "!=", ">", "<"], getValue: (l) => l.latestVersion },
];

const ADJUSTMENT_TYPES = [
  { value: "ChangeInCapacity", label: "Add/remove capacity units (ChangeInCapacity)" },
  { value: "ExactCapacity", label: "Set exact capacity (ExactCapacity)" },
  { value: "PercentChangeInCapacity", label: "Percent change (PercentChangeInCapacity)" },
];

const ASG_PROCESSES = ["Launch", "Terminate", "HealthCheck", "ReplaceUnhealthy", "ScheduledActions"];

interface ScheduledActionRow {
  name: string;
  recurrence: string;
  startTime: string;
  minSize: number;
  maxSize: number;
  desiredCapacity: number;
}

function parseScheduledActionsXML(xml: string): ScheduledActionRow[] {
  const members = xml.match(/<member>[\s\S]*?<\/member>/g) ?? [];
  const tag = (m: string, name: string) => {
    const r = m.match(new RegExp(`<${name}>([\\s\\S]*?)</${name}>`));
    return r?.[1] ? r[1].trim() : "";
  };
  return members
    .map((m) => ({
      name: tag(m, "ScheduledActionName"),
      recurrence: tag(m, "Recurrence"),
      startTime: tag(m, "StartTime"),
      minSize: Number(tag(m, "MinSize") || 0),
      maxSize: Number(tag(m, "MaxSize") || 0),
      desiredCapacity: Number(tag(m, "DesiredCapacity") || 0),
    }))
    .filter((a) => a.name);
}

export function AutoScalingPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel, splitPanelOpen } = useConsole();
  useLayoutContentType("table");
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "launch-templates" ? "launch-templates" : "groups";

  const q = useQuery({
    queryKey: ["autoscaling-overview", activeRegion],
    queryFn: () => fetchAutoScalingOverview(activeRegion),
  });
  const vpcQ = useVPCOverview();
  const elbQ = useQuery({
    queryKey: ["elbv2-overview", activeRegion],
    queryFn: () => fetchELBv2Overview(activeRegion),
  });

  const groups = q.data?.groups ?? [];
  const launchTemplates = q.data?.launch_templates ?? [];
  const policies = q.data?.policies ?? [];
  const activities = q.data?.activities ?? [];
  const subnets = vpcQ.data?.subnets ?? [];
  const sgs = vpcQ.data?.security_groups ?? [];
  const targetGroups = elbQ.data?.target_groups ?? [];

  const grpCols: AwsColumnDef<ASGGroup>[] = [
    {
      id: "name",
      header: "Name",
      alwaysVisible: true,
      sortValue: (g) => g.name,
      cell: (g) => (
        <ResourceLabel type="asg">
          <Link
            onFollow={(ev) => {
              ev.preventDefault();
              grpCol.setSelectedItems([g]);
              setSelectedGroupName(g.name);
              lastGroupRef.current = null;
              setPanelOpenNonce((n) => n + 1);
            }}
          >
            {g.name}
          </Link>
        </ResourceLabel>
      ),
    },
    {
      id: "inst",
      header: "Instances / Desired",
      sortValue: (g) => g.desiredCapacity,
      cell: (g) => `${g.instances?.length ?? 0} / ${g.desiredCapacity}`,
    },
    { id: "minmax", header: "Min / Max", sortValue: (g) => g.maxSize, cell: (g) => `${g.minSize} / ${g.maxSize}` },
    { id: "lt", header: "Launch template", sortValue: (g) => g.launchTemplateName || g.launchTemplateId, cell: (g) => g.launchTemplateName || g.launchTemplateId },
    { id: "subs", header: "Subnets", sortValue: (g) => g.subnets || "", cell: (g) => <span className="aws-mono">{g.subnets || "—"}</span> },
    { id: "hc", header: "Health check", sortValue: (g) => g.healthCheckType || "EC2", cell: (g) => g.healthCheckType || "EC2" },
  ];

  const ltCols: AwsColumnDef<LaunchTemplateSummary>[] = [
    { id: "name", header: "Name", alwaysVisible: true, sortValue: (l) => l.name, cell: (l) => <ResourceLabel type="launch-template" name={l.name} /> },
    { id: "id", header: "Launch template ID", sortValue: (l) => l.id, cell: (l) => <AwsCopyableValue value={l.id} copyLabel={`Launch template ID ${l.id}`} /> },
    { id: "def", header: "Default version", sortValue: (l) => l.defaultVersion, cell: (l) => String(l.defaultVersion) },
    { id: "last", header: "Latest version", sortValue: (l) => l.latestVersion, cell: (l) => String(l.latestVersion) },
    { id: "created", header: "Date created", sortValue: (l) => l.createdAt || "", cell: (l) => l.createdAt || "—" },
  ];

  const grpCol = useAwsCollection<ASGGroup>({
    items: groups,
    columnDefinitions: grpCols,
    trackBy: "name",
    storageKey: "autoscaling.groups",
    selectionType: "multi",
    filteringProperties: ASG_FILTERS,
    freeTextFilter: (g) => `${g.name} ${g.launchTemplateName} ${g.subnets}`,
    filteringPlaceholder: "Find Auto Scaling groups",
    resetKey: `${activeRegion}-${view}`,
    loading: q.isLoading,
    emptyTitle: "No Auto Scaling groups",
    emptySubtitle: `No Auto Scaling groups in ${activeRegion}.`,
    tableLabel: "Auto Scaling groups",
  });
  const ltCol = useAwsCollection<LaunchTemplateSummary>({
    items: launchTemplates,
    columnDefinitions: ltCols,
    trackBy: "id",
    storageKey: "autoscaling.launch-templates",
    selectionType: "multi",
    filteringProperties: LT_FILTERS,
    freeTextFilter: (l) => `${l.name} ${l.id}`,
    filteringPlaceholder: "Find launch templates",
    resetKey: `${activeRegion}-${view}`,
    loading: q.isLoading,
    emptyTitle: "No launch templates",
    emptySubtitle: `No launch templates in ${activeRegion}.`,
    tableLabel: "Launch templates",
  });

  const [selectedGroupName, setSelectedGroupName] = useState<string | null>(null);
  const [selectedLTId, setSelectedLTId] = useState<string | null>(null);
  const [deleteAsgsModal, setDeleteAsgsModal] = useState<ASGGroup[] | null>(null);
  const [deleteLtsModal, setDeleteLtsModal] = useState<LaunchTemplateSummary[] | null>(null);
  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;
  const lastGroupRef = useRef<string | null>(null);

  // Create ASG modal
  const [createAsgOpen, setCreateAsgOpen] = useState(false);
  const [asgName, setAsgName] = useState("");
  const [asgLtId, setAsgLtId] = useState("");
  const [asgSubIds, setAsgSubIds] = useState<string[]>([]);
  const [asgMin, setAsgMin] = useState("1");
  const [asgMax, setAsgMax] = useState("3");
  const [asgDesired, setAsgDesired] = useState("1");
  const [asgHCType, setAsgHCType] = useState("EC2");
  const [asgTgArn, setAsgTgArn] = useState("");

  // Update capacity modal
  const [capModalOpen, setCapModalOpen] = useState(false);
  const [capMin, setCapMin] = useState("1");
  const [capMax, setCapMax] = useState("3");
  const [capDesired, setCapDesired] = useState("1");

  // Create policy modal
  const [polModalOpen, setPolModalOpen] = useState(false);
  const [polName, setPolName] = useState("");
  const [polAdjType, setPolAdjType] = useState("ChangeInCapacity");
  const [polAdjVal, setPolAdjVal] = useState("1");

  // Scheduled actions state
  const [schedActions, setSchedActions] = useState<ScheduledActionRow[]>([]);
  const [schedName, setSchedName] = useState("");
  const [schedRecurrence, setSchedRecurrence] = useState("0 8 * * 1-5");
  const [schedMin, setSchedMin] = useState("1");
  const [schedMax, setSchedMax] = useState("3");
  const [schedDesired, setSchedDesired] = useState("2");
  const [procToSuspend, setProcToSuspend] = useState("Launch");

  // Create / New version Launch Template modal
  const [ltModalOpen, setLtModalOpen] = useState(false);
  const [ltMode, setLtMode] = useState<"create" | "version">("create");
  const [ltName, setLtName] = useState("");
  const [ltImage, setLtImage] = useState("ami-arena-al2023");
  const [ltType, setLtType] = useState("t3.micro");
  const [ltSgIds, setLtSgIds] = useState<string[]>([]);
  const [ltUserData, setLtUserData] = useState("");

  const [busy, setBusy] = useState(false);

  const selectedGroup = selectedGroupName ? groups.find((g) => g.name === selectedGroupName) ?? null : null;
  const selectedLT = selectedLTId ? launchTemplates.find((l) => l.id === selectedLTId) ?? null : null;

  const loadScheduledActions = async (groupName: string) => {
    try {
      const xml = await awsQuery("autoscaling", "DescribeScheduledActions", { AutoScalingGroupName: groupName }, activeRegion);
      setSchedActions(parseScheduledActionsXML(xml));
    } catch {
      setSchedActions([]);
    }
  };

  useEffect(() => {
    if (view === "groups" && selectedGroupName) {
      void loadScheduledActions(selectedGroupName);
    } else {
      setSchedActions([]);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, selectedGroupName, activeRegion]);

  useEffect(() => {
    setSelectedGroupName(null);
    setSelectedLTId(null);
    setCreateAsgOpen(false);
    setCapModalOpen(false);
    setPolModalOpen(false);
    setLtModalOpen(false);
    lastGroupRef.current = null;
    clearSplitPanel();
  }, [view, activeRegion, clearSplitPanel]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      await qc.invalidateQueries({ queryKey: ["autoscaling-overview"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (view !== "groups" || !selectedGroup) {
      if (view === "groups") {
        lastGroupRef.current = null;
        clearSplitPanel();
      }
      return;
    }
    const isNew = lastGroupRef.current !== selectedGroup.name;
    lastGroupRef.current = selectedGroup.name;
    const gPols = policies.filter((p) => p.groupName === selectedGroup.name);
    const gActs = activities.filter((a) => a.groupName === selectedGroup.name);

    setSplitPanel({
      open: isNew ? true : splitOpenRef.current,
      header: `Auto Scaling group: ${selectedGroup.name}`,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={3}
            items={[
              {
                label: "Capacity (Min / Desired / Max)",
                value: `${selectedGroup.minSize} / ${selectedGroup.desiredCapacity} / ${selectedGroup.maxSize}`,
              },
              {
                label: "Launch template",
                value: `${selectedGroup.launchTemplateName} (${selectedGroup.launchTemplateVersion || "$Latest"})`,
              },
              { label: "Health check", value: selectedGroup.healthCheckType || "EC2" },
            ]}
          />
          <Tabs
            tabs={[
              {
                id: "instances",
                label: `Instances (${selectedGroup.instances?.length ?? 0})`,
                content: (
                  <Table<ASGInstance>
                    variant="embedded"
                    items={selectedGroup.instances ?? []}
                    trackBy="instanceId"
                    columnDefinitions={[
                      { id: "id", header: "Instance ID", cell: (i) => <ResourceLabel type="instance" name={i.instanceId} /> },
                      { id: "type", header: "Type", cell: (i) => i.instanceType || "t3.micro" },
                      {
                        id: "state",
                        header: "Lifecycle",
                        cell: (i) => <StatusIndicator type="success">{i.lifecycleState || "InService"}</StatusIndicator>,
                      },
                      {
                        id: "health",
                        header: "Health",
                        cell: (i) => <StatusIndicator type="success">{i.healthStatus || "Healthy"}</StatusIndicator>,
                      },
                      {
                        id: "prot",
                        header: "Scale-in protection",
                        cell: (i) => (
                          <SpaceBetween direction="horizontal" size="xs">
                            <span>{i.protectedFromScaleIn ? "Protected" : "Off"}</span>
                            <Button
                              variant="inline-link"
                              disabled={busy}
                              onClick={() =>
                                run(
                                  `${i.protectedFromScaleIn ? "Removed" : "Enabled"} scale-in protection for ${i.instanceId}`,
                                  () =>
                                    awsQuery(
                                      "autoscaling",
                                      "SetInstanceProtection",
                                      {
                                        AutoScalingGroupName: selectedGroup.name,
                                        "InstanceIds.member.1": i.instanceId,
                                        ProtectedFromScaleIn: i.protectedFromScaleIn ? "false" : "true",
                                      },
                                      activeRegion,
                                    ),
                                )
                              }
                            >
                              {i.protectedFromScaleIn ? "Unprotect" : "Protect"}
                            </Button>
                          </SpaceBetween>
                        ),
                      },
                    ]}
                    empty={<Box textAlign="center">No running instances.</Box>}
                  />
                ),
              },
              {
                id: "policies",
                label: `Scaling policies (${gPols.length})`,
                content: (
                  <SpaceBetween size="s">
                    <Box>
                      <Button
                        variant="primary"
                        onClick={() => {
                          setPolName("");
                          setPolAdjType("ChangeInCapacity");
                          setPolAdjVal("1");
                          setPolModalOpen(true);
                        }}
                      >
                        Create scaling policy
                      </Button>
                    </Box>
                    <Table<ASGScalingPolicy>
                      variant="embedded"
                      items={gPols}
                      trackBy="policyName"
                      columnDefinitions={[
                        { id: "name", header: "Policy name", cell: (p) => p.policyName },
                        { id: "type", header: "Type", cell: (p) => p.policyType },
                        {
                          id: "adj",
                          header: "Adjustment",
                          cell: (p) => `${p.adjustmentType} (${p.scalingAdjustment >= 0 ? "+" : ""}${p.scalingAdjustment})`,
                        },
                        {
                          id: "act",
                          header: "Actions",
                          cell: (p) => (
                            <SpaceBetween direction="horizontal" size="xs">
                              <Button
                                variant="inline-link"
                                disabled={busy}
                                onClick={() =>
                                  run(`Executed policy ${p.policyName}`, () =>
                                    awsQuery(
                                      "autoscaling",
                                      "ExecutePolicy",
                                      { AutoScalingGroupName: selectedGroup.name, PolicyName: p.policyName },
                                      activeRegion,
                                    ),
                                  )
                                }
                              >
                                Execute policy
                              </Button>
                              <Button
                                variant="inline-link"
                                disabled={busy}
                                onClick={() =>
                                  run(`Deleted policy ${p.policyName}`, () =>
                                    awsQuery(
                                      "autoscaling",
                                      "DeletePolicy",
                                      { AutoScalingGroupName: selectedGroup.name, PolicyName: p.policyName },
                                      activeRegion,
                                    ),
                                  )
                                }
                              >
                                Delete
                              </Button>
                            </SpaceBetween>
                          ),
                        },
                      ]}
                      empty={<Box textAlign="center">No scaling policies defined.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
              {
                id: "scheduled",
                label: `Scheduled actions (${schedActions.length})`,
                content: (
                  <SpaceBetween size="s">
                    <SpaceBetween direction="horizontal" size="xs">
                      <FormField label="Action name">
                        <Input value={schedName} onChange={({ detail }) => setSchedName(detail.value)} placeholder="scale-morning" />
                      </FormField>
                      <FormField label="Recurrence (cron)">
                        <Input value={schedRecurrence} onChange={({ detail }) => setSchedRecurrence(detail.value)} placeholder="0 8 * * 1-5" />
                      </FormField>
                      <FormField label="Min">
                        <Input type="number" value={schedMin} onChange={({ detail }) => setSchedMin(detail.value)} />
                      </FormField>
                      <FormField label="Desired">
                        <Input type="number" value={schedDesired} onChange={({ detail }) => setSchedDesired(detail.value)} />
                      </FormField>
                      <FormField label="Max">
                        <Input type="number" value={schedMax} onChange={({ detail }) => setSchedMax(detail.value)} />
                      </FormField>
                      <Box padding={{ top: "l" }}>
                        <Button
                          variant="primary"
                          disabled={busy || !schedName.trim()}
                          onClick={() =>
                            run(`Saved scheduled action ${schedName.trim()}`, async () => {
                              await awsQuery(
                                "autoscaling",
                                "PutScheduledUpdateGroupAction",
                                {
                                  AutoScalingGroupName: selectedGroup.name,
                                  ScheduledActionName: schedName.trim(),
                                  Recurrence: schedRecurrence.trim(),
                                  MinSize: Number(schedMin || 0),
                                  MaxSize: Number(schedMax || 0),
                                  DesiredCapacity: Number(schedDesired || 0),
                                },
                                activeRegion,
                              );
                              setSchedName("");
                              await loadScheduledActions(selectedGroup.name);
                            })
                          }
                        >
                          Add action
                        </Button>
                      </Box>
                    </SpaceBetween>
                    <Table<ScheduledActionRow>
                      variant="embedded"
                      items={schedActions}
                      trackBy="name"
                      columnDefinitions={[
                        { id: "name", header: "Name", cell: (a) => a.name },
                        { id: "rec", header: "Recurrence", cell: (a) => <span className="aws-mono">{a.recurrence || a.startTime || "—"}</span> },
                        { id: "cap", header: "Min / Desired / Max", cell: (a) => `${a.minSize} / ${a.desiredCapacity} / ${a.maxSize}` },
                        {
                          id: "rm",
                          header: "Action",
                          cell: (a) => (
                            <Button
                              variant="inline-link"
                              disabled={busy}
                              onClick={() =>
                                run(`Deleted scheduled action ${a.name}`, async () => {
                                  await awsQuery(
                                    "autoscaling",
                                    "DeleteScheduledAction",
                                    { AutoScalingGroupName: selectedGroup.name, ScheduledActionName: a.name },
                                    activeRegion,
                                  );
                                  await loadScheduledActions(selectedGroup.name);
                                })
                              }
                            >
                              Delete
                            </Button>
                          ),
                        },
                      ]}
                      empty={<Box textAlign="center">No scheduled actions configured.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
              {
                id: "processes",
                label: `Suspended processes (${selectedGroup.suspendedProcesses?.length ?? 0})`,
                content: (
                  <SpaceBetween size="s">
                    <SpaceBetween direction="horizontal" size="xs">
                      <Select
                        selectedOption={{ value: procToSuspend, label: procToSuspend }}
                        onChange={({ detail }) => setProcToSuspend(detail.selectedOption.value || "Launch")}
                        options={ASG_PROCESSES.map((pr) => ({ value: pr, label: pr }))}
                      />
                      <Button
                        disabled={busy}
                        onClick={() =>
                          run(`Suspended ${procToSuspend} on ${selectedGroup.name}`, () =>
                            awsQuery(
                              "autoscaling",
                              "SuspendProcesses",
                              { AutoScalingGroupName: selectedGroup.name, "ScalingProcesses.member.1": procToSuspend },
                              activeRegion,
                            ),
                          )
                        }
                      >
                        Suspend process
                      </Button>
                    </SpaceBetween>
                    <Table<{ name: string }>
                      variant="embedded"
                      items={(selectedGroup.suspendedProcesses ?? []).map((name) => ({ name }))}
                      trackBy="name"
                      columnDefinitions={[
                        { id: "name", header: "Process", cell: (pr) => <StatusIndicator type="warning">{pr.name}</StatusIndicator> },
                        {
                          id: "act",
                          header: "Action",
                          cell: (pr) => (
                            <Button
                              variant="inline-link"
                              disabled={busy}
                              onClick={() =>
                                run(`Resumed ${pr.name} on ${selectedGroup.name}`, () =>
                                  awsQuery(
                                    "autoscaling",
                                    "ResumeProcesses",
                                    { AutoScalingGroupName: selectedGroup.name, "ScalingProcesses.member.1": pr.name },
                                    activeRegion,
                                  ),
                                )
                              }
                            >
                              Resume
                            </Button>
                          ),
                        },
                      ]}
                      empty={<Box textAlign="center">No suspended processes.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
              {
                id: "activity",
                label: `Activity (${gActs.length})`,
                content: (
                  <Table<ASGScalingActivity>
                    variant="embedded"
                    items={gActs}
                    trackBy="activityId"
                    columnDefinitions={[
                      {
                        id: "st",
                        header: "Status",
                        cell: (a) => <StatusIndicator type="success">{a.statusCode}</StatusIndicator>,
                      },
                      { id: "desc", header: "Description", cell: (a) => a.description },
                      { id: "time", header: "Start time", cell: (a) => a.startTime },
                    ]}
                    empty={<Box textAlign="center">No scaling activities yet.</Box>}
                  />
                ),
              },
            ]}
          />
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, selectedGroup, policies, activities, schedActions, schedName, schedRecurrence, schedMin, schedDesired, schedMax, procToSuspend, activeRegion, busy, panelOpenNonce]);

  const errEntries = Object.entries(q.data?.errors ?? {});
  const banners = (
    <>
      {q.isError && <Alert type="error">{String(q.error)}</Alert>}
      {errEntries.length > 0 && (
        <Alert type="warning" header="Auto Scaling reported errors">
          {errEntries.map(([k, v]) => (
            <div key={k}>
              <strong>{k}:</strong> {v}
            </div>
          ))}
        </Alert>
      )}
    </>
  );

  if (view === "launch-templates") {
    if (ltModalOpen) {
      return (
        <AwsCreatePage
          title={ltMode === "version" ? `Create version for ${ltName}` : "Create launch template"}
          iconId="ec2"
          service="autoscaling"
          view="launch-templates"
          description="Define reusable EC2 launch configuration for Auto Scaling groups."
          submitLabel="Save"
          loading={busy}
          submitDisabled={ltMode === "create" && !ltName.trim()}
          onCancel={() => setLtModalOpen(false)}
          onSubmit={() =>
            void run(ltMode === "version" ? `Created new version for ${ltName}` : `Created launch template ${ltName.trim()}`, async () => {
              const params: Record<string, string> = {
                "LaunchTemplateData.ImageId": ltImage.trim(),
                "LaunchTemplateData.InstanceType": ltType,
              };
              if (ltMode === "version" && selectedLT) {
                params.LaunchTemplateId = selectedLT.id;
              } else {
                params.LaunchTemplateName = ltName.trim();
              }
              ltSgIds.forEach((sgId, idx) => {
                params[`LaunchTemplateData.SecurityGroupId.${idx + 1}`] = sgId;
              });
              if (ltUserData.trim()) {
                params["LaunchTemplateData.UserData"] = utf8ToBase64(ltUserData);
              }
              await awsQuery(
                "ec2",
                ltMode === "version" ? "CreateLaunchTemplateVersion" : "CreateLaunchTemplate",
                params,
                activeRegion,
              );
              setLtModalOpen(false);
            })
          }
          summary={
            <Container header={<Header variant="h2">Summary</Header>}>
              <KeyValuePairs
                columns={1}
                items={[
                  { label: "Name", value: ltName || "—" },
                  { label: "AMI", value: ltImage },
                  { label: "Instance type", value: ltType },
                  { label: "Security groups", value: `${ltSgIds.length} selected` },
                ]}
              />
            </Container>
          }
        >
          <Container header={<Header variant="h2">Launch template contents</Header>}>
            <SpaceBetween size="m">
              {ltMode === "create" && (
                <FormField label="Launch template name">
                  <Input value={ltName} onChange={({ detail }) => setLtName(detail.value)} placeholder="web-lt" />
                </FormField>
              )}
              <FormField label="AMI ID">
                <Select
                  selectedOption={{ value: ltImage, label: ltImage }}
                  onChange={({ detail }) => setLtImage(detail.selectedOption.value || "ami-arena-al2023")}
                  options={[
                    { value: "ami-arena-al2023", label: "Amazon Linux 2023 (ami-arena-al2023)" },
                    { value: "ami-arena-ubuntu2404", label: "Ubuntu 24.04 (ami-arena-ubuntu2404)" },
                  ]}
                />
              </FormField>
              <FormField label="Instance type">
                <Select
                  selectedOption={{ value: ltType, label: ltType }}
                  onChange={({ detail }) => setLtType(detail.selectedOption.value || "t3.micro")}
                  options={["t3.nano", "t3.micro", "t3.small"].map((t) => ({ value: t, label: t }))}
                />
              </FormField>
              <FormField label="Security groups">
                <Multiselect
                  selectedOptions={ltSgIds.map((id) => ({ value: id, label: id }))}
                  onChange={({ detail }) => setLtSgIds(detail.selectedOptions.map((o) => o.value || ""))}
                  options={sgs.map((g) => ({ value: g.id, label: `${g.name} (${g.id})` }))}
                />
              </FormField>
              <FormField label="User data (optional)">
                <Textarea rows={6} value={ltUserData} onChange={({ detail }) => setLtUserData(detail.value)} placeholder="#!/bin/bash" />
              </FormField>
            </SpaceBetween>
          </Container>
        </AwsCreatePage>
      );
    }
    return (
      <SpaceBetween size="l">
        {banners}
        <Table<LaunchTemplateSummary>
          {...ltCol.tableProps}
          onSelectionChange={({ detail }) => {
            ltCol.setSelectedItems(detail.selectedItems);
            setSelectedLTId(detail.selectedItems.length === 1 ? detail.selectedItems[0].id : null);
          }}
          header={
            <Header
              variant="awsui-h1-sticky"
              counter={ltCol.headerCounter}
              info={<AwsInfoLink service="autoscaling" view="launch-templates" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh launch templates" onClick={() => q.refetch()} />
                  <ButtonDropdown
                    disabled={ltCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "new-version" && selectedLT) {
                        setLtMode("version");
                        setLtName(selectedLT.name);
                        setLtImage("ami-arena-al2023");
                        setLtType("t3.micro");
                        setLtSgIds([]);
                        setLtUserData("");
                        setLtModalOpen(true);
                      }
                      if (detail.id === "delete") {
                        setDeleteLtsModal([...ltCol.selectedItems]);
                      }
                    }}
                    items={[
                      { id: "new-version", text: "Create new version", disabled: !selectedLT },
                      { id: "delete", text: "Delete template" },
                    ]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button
                    variant="primary"
                    onClick={() => {
                      setLtMode("create");
                      setLtName("");
                      setLtImage("ami-arena-al2023");
                      setLtType("t3.micro");
                      setLtSgIds([]);
                      setLtUserData("");
                      setLtModalOpen(true);
                    }}
                  >
                    Create launch template
                  </Button>
                </SpaceBetween>
              }
            >
              Launch templates
            </Header>
          }
        />

        <AwsConfirmDeleteModal
          visible={deleteLtsModal !== null}
          title="Delete launch templates"
          resourceType="launch template"
          resourceNames={(deleteLtsModal ?? []).map((l) => `${l.name} (${l.id})`)}
          loading={busy}
          onDismiss={() => setDeleteLtsModal(null)}
          onConfirm={() => {
            const list = deleteLtsModal ?? [];
            void run("Deleted launch template(s)", async () => {
              for (const l of list) {
                await awsQuery("ec2", "DeleteLaunchTemplate", { LaunchTemplateId: l.id }, activeRegion);
              }
              setDeleteLtsModal(null);
              setSelectedLTId(null);
            });
          }}
        />

      </SpaceBetween>
    );
  }

  if (createAsgOpen) {
    return (
      <AwsCreatePage
        title="Create Auto Scaling group"
        iconId="autoscaling"
        service="autoscaling"
        view="groups"
        description="Automatically adjust compute capacity to maintain steady, predictable performance."
        submitLabel="Create"
        loading={busy}
        submitDisabled={!asgName.trim() || !asgLtId || asgSubIds.length === 0}
        onCancel={() => setCreateAsgOpen(false)}
        onSubmit={() =>
          void run(`Created Auto Scaling group ${asgName.trim()}`, async () => {
            const params: Record<string, string | number> = {
              AutoScalingGroupName: asgName.trim(),
              "LaunchTemplate.LaunchTemplateId": asgLtId,
              "LaunchTemplate.Version": "$Latest",
              VPCZoneIdentifier: asgSubIds.join(","),
              MinSize: Number(asgMin),
              MaxSize: Number(asgMax),
              DesiredCapacity: Number(asgDesired),
              HealthCheckType: asgHCType,
            };
            if (asgTgArn) {
              params["TargetGroupARNs.member.1"] = asgTgArn;
            }
            await awsQuery("autoscaling", "CreateAutoScalingGroup", params, activeRegion);
            setCreateAsgOpen(false);
          })
        }
        summary={
          <Container header={<Header variant="h2">Summary</Header>}>
            <KeyValuePairs
              columns={1}
              items={[
                { label: "Name", value: asgName.trim() || "—" },
                { label: "Launch template", value: launchTemplates.find((l) => l.id === asgLtId)?.name || asgLtId || "—" },
                { label: "Capacity (Min / Desired / Max)", value: `${asgMin} / ${asgDesired} / ${asgMax}` },
                { label: "Subnets", value: `${asgSubIds.length} selected` },
                { label: "Health check", value: asgHCType },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Choose launch template</Header>}>
          <SpaceBetween size="m">
            <FormField label="Auto Scaling group name">
              <Input value={asgName} onChange={({ detail }) => setAsgName(detail.value)} placeholder="web-asg" />
            </FormField>
            <FormField label="Launch template">
              <Select
                selectedOption={
                  asgLtId
                    ? { value: asgLtId, label: launchTemplates.find((l) => l.id === asgLtId)?.name || asgLtId }
                    : null
                }
                onChange={({ detail }) => setAsgLtId(detail.selectedOption.value || "")}
                options={launchTemplates.map((l) => ({ value: l.id, label: `${l.name} (${l.id})` }))}
                placeholder="Select a launch template"
              />
            </FormField>
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2">Network & load balancing</Header>}>
          <SpaceBetween size="m">
            <FormField label="Subnets">
              <AwsSubnetMultiselect
                subnets={subnets}
                values={asgSubIds}
                onChange={setAsgSubIds}
              />
            </FormField>
            {targetGroups.length > 0 && (
              <FormField label="Target group (optional)">
                <Select
                  selectedOption={
                    asgTgArn
                      ? { value: asgTgArn, label: targetGroups.find((t) => t.arn === asgTgArn)?.name || asgTgArn }
                      : null
                  }
                  onChange={({ detail }) => setAsgTgArn(detail.selectedOption.value || "")}
                  options={[
                    { value: "", label: "(none)" },
                    ...targetGroups.map((t) => ({ value: t.arn, label: `${t.name} (${t.protocol}:${t.port})` })),
                  ]}
                />
              </FormField>
            )}
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2">Group size & health checks</Header>}>
          <SpaceBetween size="m">
            <SpaceBetween direction="horizontal" size="m">
              <FormField label="Min"><Input type="number" value={asgMin} onChange={({ detail }) => setAsgMin(detail.value)} /></FormField>
              <FormField label="Desired"><Input type="number" value={asgDesired} onChange={({ detail }) => setAsgDesired(detail.value)} /></FormField>
              <FormField label="Max (<= 20)"><Input type="number" value={asgMax} onChange={({ detail }) => setAsgMax(detail.value)} /></FormField>
            </SpaceBetween>
            <FormField label="Health check type">
              <Select
                selectedOption={{ value: asgHCType, label: asgHCType }}
                onChange={({ detail }) => setAsgHCType(detail.selectedOption.value || "EC2")}
                options={[
                  { value: "EC2", label: "EC2" },
                  { value: "ELB", label: "ELB" },
                ]}
              />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {banners}
      <Table<ASGGroup>
        {...grpCol.tableProps}
        onSelectionChange={({ detail }) => {
          grpCol.setSelectedItems(detail.selectedItems);
          const next = detail.selectedItems.length === 1 ? detail.selectedItems[0].name : null;
          setSelectedGroupName(next);
          if (next) {
            lastGroupRef.current = null;
            setPanelOpenNonce((n) => n + 1);
          }
        }}
        header={
          <Header
            variant="awsui-h1-sticky"
            counter={grpCol.headerCounter}
            info={<AwsInfoLink service="autoscaling" view="groups" />}
            description="Launches and terminates real Docker EC2 instances across VPC subnets."
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh Auto Scaling groups" onClick={() => q.refetch()} />
                <ButtonDropdown
                  disabled={grpCol.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "capacity" && selectedGroup) {
                      setCapMin(String(selectedGroup.minSize));
                      setCapMax(String(selectedGroup.maxSize));
                      setCapDesired(String(selectedGroup.desiredCapacity));
                      setCapModalOpen(true);
                    }
                    if (detail.id === "delete") {
                      setDeleteAsgsModal([...grpCol.selectedItems]);
                    }
                  }}
                  items={[
                    { id: "capacity", text: "Edit capacity", disabled: !selectedGroup },
                    { id: "delete", text: "Delete" },
                  ]}
                >
                  Actions
                </ButtonDropdown>
                <Button
                  variant="primary"
                  onClick={() => {
                    setAsgName("");
                    setAsgLtId(launchTemplates[0]?.id || "");
                    setAsgSubIds(subnets[0] ? [subnets[0].id] : []);
                    setAsgMin("1");
                    setAsgMax("3");
                    setAsgDesired("1");
                    setAsgHCType("EC2");
                    setAsgTgArn("");
                    setCreateAsgOpen(true);
                  }}
                >
                  Create Auto Scaling group
                </Button>
              </SpaceBetween>
            }
          >
            Auto Scaling groups
          </Header>
        }
      />

      <AwsConfirmDeleteModal
        visible={deleteAsgsModal !== null}
        title="Delete Auto Scaling groups"
        resourceType="Auto Scaling group"
        resourceNames={(deleteAsgsModal ?? []).map((g) => g.name)}
        loading={busy}
        onDismiss={() => setDeleteAsgsModal(null)}
        onConfirm={() => {
          const list = deleteAsgsModal ?? [];
          void run("Deleted Auto Scaling group(s)", async () => {
            for (const g of list) {
              await awsQuery(
                "autoscaling",
                "DeleteAutoScalingGroup",
                { AutoScalingGroupName: g.name, ForceDelete: "true" },
                activeRegion,
              );
            }
            setDeleteAsgsModal(null);
            setSelectedGroupName(null);
          });
        }}
      />

      <Modal
        visible={createAsgOpen}
        onDismiss={() => setCreateAsgOpen(false)}
        header="Create Auto Scaling group"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCreateAsgOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!asgName.trim() || !asgLtId || asgSubIds.length === 0}
                onClick={() =>
                  run(`Created Auto Scaling group ${asgName.trim()}`, async () => {
                    const params: Record<string, string | number> = {
                      AutoScalingGroupName: asgName.trim(),
                      "LaunchTemplate.LaunchTemplateId": asgLtId,
                      "LaunchTemplate.Version": "$Latest",
                      VPCZoneIdentifier: asgSubIds.join(","),
                      MinSize: Number(asgMin),
                      MaxSize: Number(asgMax),
                      DesiredCapacity: Number(asgDesired),
                      HealthCheckType: asgHCType,
                    };
                    if (asgTgArn) {
                      params["TargetGroupARNs.member.1"] = asgTgArn;
                    }
                    await awsQuery("autoscaling", "CreateAutoScalingGroup", params, activeRegion);
                    setCreateAsgOpen(false);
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
          <FormField label="Auto Scaling group name">
            <Input value={asgName} onChange={({ detail }) => setAsgName(detail.value)} placeholder="web-asg" />
          </FormField>
          <FormField label="Launch template">
            <Select
              selectedOption={
                asgLtId
                  ? { value: asgLtId, label: launchTemplates.find((l) => l.id === asgLtId)?.name || asgLtId }
                  : null
              }
              onChange={({ detail }) => setAsgLtId(detail.selectedOption.value || "")}
              options={launchTemplates.map((l) => ({ value: l.id, label: `${l.name} (${l.id})` }))}
              placeholder="Select a launch template"
            />
          </FormField>
          <FormField label="Subnets">
            <AwsSubnetMultiselect
              subnets={subnets}
              values={asgSubIds}
              onChange={setAsgSubIds}
            />
          </FormField>
          <SpaceBetween direction="horizontal" size="m">
            <FormField label="Min"><Input type="number" value={asgMin} onChange={({ detail }) => setAsgMin(detail.value)} /></FormField>
            <FormField label="Desired"><Input type="number" value={asgDesired} onChange={({ detail }) => setAsgDesired(detail.value)} /></FormField>
            <FormField label="Max (<= 20)"><Input type="number" value={asgMax} onChange={({ detail }) => setAsgMax(detail.value)} /></FormField>
          </SpaceBetween>
          <FormField label="Health check type">
            <Select
              selectedOption={{ value: asgHCType, label: asgHCType }}
              onChange={({ detail }) => setAsgHCType(detail.selectedOption.value || "EC2")}
              options={[
                { value: "EC2", label: "EC2" },
                { value: "ELB", label: "ELB" },
              ]}
            />
          </FormField>
          {targetGroups.length > 0 && (
            <FormField label="Target group (optional)">
              <Select
                selectedOption={
                  asgTgArn
                    ? { value: asgTgArn, label: targetGroups.find((t) => t.arn === asgTgArn)?.name || asgTgArn }
                    : null
                }
                onChange={({ detail }) => setAsgTgArn(detail.selectedOption.value || "")}
                options={targetGroups.map((t) => ({
                  value: t.arn,
                  label: t.name || t.arn,
                }))}
                placeholder="None"
              />
            </FormField>
          )}
        </SpaceBetween>
      </Modal>

      <Modal
        visible={capModalOpen}
        onDismiss={() => setCapModalOpen(false)}
        header={`Update capacity: ${selectedGroup?.name || ""}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCapModalOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  selectedGroup &&
                  run(`Updated capacity for ${selectedGroup.name}`, async () => {
                    await awsQuery(
                      "autoscaling",
                      "UpdateAutoScalingGroup",
                      {
                        AutoScalingGroupName: selectedGroup.name,
                        MinSize: Number(capMin),
                        MaxSize: Number(capMax),
                        DesiredCapacity: Number(capDesired),
                      },
                      activeRegion,
                    );
                    setCapModalOpen(false);
                  })
                }
              >
                Save
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween direction="horizontal" size="m">
          <FormField label="Min"><Input type="number" value={capMin} onChange={({ detail }) => setCapMin(detail.value)} /></FormField>
          <FormField label="Desired"><Input type="number" value={capDesired} onChange={({ detail }) => setCapDesired(detail.value)} /></FormField>
          <FormField label="Max"><Input type="number" value={capMax} onChange={({ detail }) => setCapMax(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={polModalOpen}
        onDismiss={() => setPolModalOpen(false)}
        header={`Create scaling policy for ${selectedGroup?.name || ""}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setPolModalOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!selectedGroup || !polName.trim()}
                onClick={() =>
                  selectedGroup &&
                  run(`Created scaling policy ${polName.trim()}`, async () => {
                    await awsQuery(
                      "autoscaling",
                      "PutScalingPolicy",
                      {
                        AutoScalingGroupName: selectedGroup.name,
                        PolicyName: polName.trim(),
                        PolicyType: "SimpleScaling",
                        AdjustmentType: polAdjType,
                        ScalingAdjustment: Number(polAdjVal),
                      },
                      activeRegion,
                    );
                    setPolModalOpen(false);
                  })
                }
              >
                Create policy
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Policy name">
            <Input value={polName} onChange={({ detail }) => setPolName(detail.value)} placeholder="scale-out-1" />
          </FormField>
          <FormField label="Adjustment type">
            <Select
              selectedOption={ADJUSTMENT_TYPES.find((a) => a.value === polAdjType) ?? ADJUSTMENT_TYPES[0]}
              onChange={({ detail }) => setPolAdjType(detail.selectedOption.value || "ChangeInCapacity")}
              options={ADJUSTMENT_TYPES}
            />
          </FormField>
          <FormField label="Scaling adjustment">
            <Input type="number" value={polAdjVal} onChange={({ detail }) => setPolAdjVal(detail.value)} />
          </FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
