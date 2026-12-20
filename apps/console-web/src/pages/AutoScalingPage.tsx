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
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";
import { useVPCOverview } from "./VPCPage";

const ADJUSTMENT_TYPES = [
  { value: "ChangeInCapacity", label: "Add/remove capacity units (ChangeInCapacity)" },
  { value: "ExactCapacity", label: "Set exact capacity (ExactCapacity)" },
  { value: "PercentChangeInCapacity", label: "Percent change (PercentChangeInCapacity)" },
];

export function AutoScalingPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel, splitPanelOpen } = useConsole();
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

  const grpCol = useResourceCollection({
    items: groups,
    filterText: (g) => `${g.name} ${g.launchTemplateName} ${g.subnets}`,
    resetKey: `${activeRegion}-${view}`,
  });
  const ltCol = useResourceCollection({
    items: launchTemplates,
    filterText: (l) => `${l.name} ${l.id}`,
    resetKey: `${activeRegion}-${view}`,
  });

  const [selectedGroupName, setSelectedGroupName] = useState<string | null>(null);
  const [selectedLTId, setSelectedLTId] = useState<string | null>(null);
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
  }, [view, selectedGroup, policies, activities, activeRegion, busy, panelOpenNonce]);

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
    return (
      <SpaceBetween size="l">
        {banners}
        <Table<LaunchTemplateSummary>
          loading={q.isLoading}
          selectionType="single"
          selectedItems={selectedLT ? launchTemplates.filter((l) => l.id === selectedLT.id) : []}
          onSelectionChange={({ detail }) => setSelectedLTId(detail.selectedItems[0]?.id || null)}
          trackBy="id"
          header={
            <Header
              variant="h1"
              counter={`(${ltCol.filteredItems.length}/${launchTemplates.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => q.refetch()} />
                  <Button
                    disabled={!selectedLT || busy}
                    onClick={() => {
                      if (!selectedLT) return;
                      setLtMode("version");
                      setLtName(selectedLT.name);
                      setLtImage("ami-arena-al2023");
                      setLtType("t3.micro");
                      setLtSgIds([]);
                      setLtUserData("");
                      setLtModalOpen(true);
                    }}
                  >
                    Create new version
                  </Button>
                  <Button
                    disabled={!selectedLT || busy}
                    onClick={() =>
                      selectedLT &&
                      run(`Deleted launch template ${selectedLT.name}`, async () => {
                        await awsQuery("ec2", "DeleteLaunchTemplate", { LaunchTemplateId: selectedLT.id }, activeRegion);
                        setSelectedLTId(null);
                      })
                    }
                  >
                    Delete
                  </Button>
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
              <span className="aws-page-title-wrap">
                <ServiceIcon id="autoscaling" size="md" />
                <span>Launch templates</span>
              </span>
            </Header>
          }
          filter={ltCol.filterControl("Find launch templates")}
          pagination={ltCol.paginationControl()}
          preferences={ltCol.preferencesControl()}
          items={ltCol.pageItems}
          columnDefinitions={[
            { id: "name", header: "Name", cell: (l) => <ResourceLabel type="launch-template" name={l.name} /> },
            { id: "id", header: "Launch template ID", cell: (l) => <span className="aws-mono">{l.id}</span> },
            { id: "def", header: "Default version", cell: (l) => String(l.defaultVersion) },
            { id: "last", header: "Latest version", cell: (l) => String(l.latestVersion) },
            { id: "created", header: "Date created", cell: (l) => l.createdAt || "—" },
          ]}
          empty={<Box textAlign="center">No launch templates in {activeRegion}.</Box>}
        />

        <Modal
          visible={ltModalOpen}
          onDismiss={() => setLtModalOpen(false)}
          header={ltMode === "version" ? `Create version for ${ltName}` : "Create launch template"}
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button onClick={() => setLtModalOpen(false)}>Cancel</Button>
                <Button
                  variant="primary"
                  loading={busy}
                  disabled={ltMode === "create" && !ltName.trim()}
                  onClick={() =>
                    run(ltMode === "version" ? `Created new version for ${ltName}` : `Created launch template ${ltName.trim()}`, async () => {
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
                >
                  Save
                </Button>
              </SpaceBetween>
            </Box>
          }
        >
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
                  { value: "ami-arena-ubuntu", label: "Ubuntu 24.04 (ami-arena-ubuntu)" },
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
              <Textarea rows={4} value={ltUserData} onChange={({ detail }) => setLtUserData(detail.value)} placeholder="#!/bin/bash" />
            </FormField>
          </SpaceBetween>
        </Modal>
      </SpaceBetween>
    );
  }

  return (
    <SpaceBetween size="l">
      {banners}
      <Table<ASGGroup>
        loading={q.isLoading}
        selectionType="single"
        selectedItems={selectedGroup ? groups.filter((g) => g.name === selectedGroup.name) : []}
        onSelectionChange={({ detail }) => {
          const next = detail.selectedItems[0]?.name || null;
          setSelectedGroupName(next);
          if (next) {
            lastGroupRef.current = null;
            setPanelOpenNonce((n) => n + 1);
          }
        }}
        trackBy="name"
        header={
          <Header
            variant="h1"
            counter={`(${grpCol.filteredItems.length}/${groups.length})`}
            description="Launches and terminates real Docker EC2 instances across VPC subnets."
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <Button
                  disabled={!selectedGroup || busy}
                  onClick={() => {
                    if (!selectedGroup) return;
                    setCapMin(String(selectedGroup.minSize));
                    setCapMax(String(selectedGroup.maxSize));
                    setCapDesired(String(selectedGroup.desiredCapacity));
                    setCapModalOpen(true);
                  }}
                >
                  Edit capacity
                </Button>
                <Button
                  disabled={!selectedGroup || busy}
                  onClick={() =>
                    selectedGroup &&
                    run(`Deleted Auto Scaling group ${selectedGroup.name}`, async () => {
                      await awsQuery(
                        "autoscaling",
                        "DeleteAutoScalingGroup",
                        { AutoScalingGroupName: selectedGroup.name, ForceDelete: "true" },
                        activeRegion,
                      );
                      setSelectedGroupName(null);
                    })
                  }
                >
                  Delete
                </Button>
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
            <span className="aws-page-title-wrap">
              <ServiceIcon id="autoscaling" size="md" />
              <span>Auto Scaling groups</span>
            </span>
          </Header>
        }
        filter={grpCol.filterControl("Find Auto Scaling groups")}
        pagination={grpCol.paginationControl()}
        preferences={grpCol.preferencesControl()}
        items={grpCol.pageItems}
        columnDefinitions={[
          {
            id: "name",
            header: "Name",
            cell: (g) => (
              <ResourceLabel type="asg">
                <Link
                  onFollow={(ev) => {
                    ev.preventDefault();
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
            cell: (g) => `${g.instances?.length ?? 0} / ${g.desiredCapacity}`,
          },
          { id: "minmax", header: "Min / Max", cell: (g) => `${g.minSize} / ${g.maxSize}` },
          { id: "lt", header: "Launch template", cell: (g) => g.launchTemplateName || g.launchTemplateId },
          { id: "subs", header: "Subnets", cell: (g) => <span className="aws-mono">{g.subnets || "—"}</span> },
          { id: "hc", header: "Health check", cell: (g) => g.healthCheckType || "EC2" },
        ]}
        empty={<Box textAlign="center">No Auto Scaling groups in {activeRegion}.</Box>}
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
            <Multiselect
              selectedOptions={asgSubIds.map((id) => ({ value: id, label: id }))}
              onChange={({ detail }) => setAsgSubIds(detail.selectedOptions.map((o) => o.value || ""))}
              options={subnets.map((s) => ({ value: s.id, label: `${s.id} (${s.cidr_block})` }))}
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
