import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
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
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import Multiselect from "@cloudscape-design/components/multiselect";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import Wizard from "@cloudscape-design/components/wizard";
import { apiGet } from "../api";
import { awsQuery, extractXmlFirst, utf8ToBase64 } from "../awsClient";
import type { CapabilityManifest } from "../capabilities";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";
import { ElasticIPsPanel, SecurityGroupsPanel, useVPCOverview } from "./VPCPage";
import { LoadBalancersPage } from "./LoadBalancersPage";

interface EC2Instance {
  id: string;
  instance_type: string;
  image_id?: string;
  state: string;
  private_ip: string;
  public_ip?: string;
  vpc_id?: string;
  subnet_id: string;
  availability_zone?: string;
  security_group_ids?: string[];
  iam_instance_profile_arn?: string;
  http_tokens?: string;
  tags?: Record<string, string>;
}

interface EBSVolume {
  id: string;
  availability_zone?: string;
  size_gb: number;
  state: string;
  encrypted: boolean;
  kms_key_id?: string;
  instance_id?: string;
  device?: string;
}

interface EBSSnapshot {
  id: string;
  volume_id: string;
  size_gb: number;
  encrypted: boolean;
  description?: string;
  state: string;
}

export function EC2Page({
  manifest,
  onConnect,
}: {
  manifest?: CapabilityManifest;
  onConnect: (instanceId: string) => void;
}) {
  const { route, navigate, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view || "instances";

  const instQ = useQuery({
    queryKey: ["ec2-instances", activeRegion],
    queryFn: () => apiGet<{ instances: EC2Instance[] | null }>(`/api/console/ec2/instances?region=${encodeURIComponent(activeRegion)}`),
  });
  const volQ = useQuery({
    queryKey: ["ec2-volumes", activeRegion],
    queryFn: () => apiGet<{ volumes: EBSVolume[] | null; snapshots: EBSSnapshot[] | null }>(`/api/console/ec2/volumes?region=${encodeURIComponent(activeRegion)}`),
  });
  const vpcQ = useVPCOverview();
  const iamQ = useQuery({
    queryKey: ["iam"],
    queryFn: () => apiGet<{ instance_profiles?: Array<{ arn: string; name: string }> }>("/api/console/iam/overview"),
  });
  const kmsQ = useQuery({
    queryKey: ["kms-keys", activeRegion],
    queryFn: () => apiGet<{ Keys?: Array<{ KeyId: string; KeyArn: string }> }>(`/api/console/kms/keys?region=${encodeURIComponent(activeRegion)}`),
  });

  const instances = instQ.data?.instances ?? [];
  const volumes = volQ.data?.volumes ?? [];
  const snapshots = volQ.data?.snapshots ?? [];
  const vpcs = vpcQ.data?.vpcs ?? [];
  const subnets = vpcQ.data?.subnets ?? [];
  const sgs = vpcQ.data?.security_groups ?? [];
  const profiles = iamQ.data?.instance_profiles ?? [];
  const kmsKeys = kmsQ.data?.Keys ?? [];

  const instCol = useResourceCollection({
    items: instances,
    filterText: (i) => `${i.id} ${i.tags?.Name || ""} ${i.instance_type} ${i.state} ${i.private_ip} ${i.public_ip || ""}`,
  });
  const volCol = useResourceCollection({
    items: volumes,
    filterText: (v) => `${v.id} ${v.state} ${v.instance_id || ""} ${v.device || ""} ${v.kms_key_id || ""}`,
  });
  const snapCol = useResourceCollection({
    items: snapshots,
    filterText: (s) => `${s.id} ${s.volume_id} ${s.description || ""} ${s.state}`,
  });

  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  // Launch Wizard state
  const [wizStep, setWizStep] = useState(0);
  const [instName, setInstName] = useState("");
  const [ami, setAmi] = useState("ami-arena-al2023");
  const [instType, setInstType] = useState("t3.micro");
  const [launchVpc, setLaunchVpc] = useState("");
  const [launchSub, setLaunchSub] = useState("");
  const [launchPubIp, setLaunchPubIp] = useState(false);
  const [launchSgs, setLaunchSgs] = useState<string[]>([]);
  const [launchProfile, setLaunchProfile] = useState("");
  const [launchHttpTokens, setLaunchHttpTokens] = useState("required");
  const [launchUserData, setLaunchUserData] = useState("");

  // Tag modal
  const [tagModal, setTagModal] = useState<{ id: string } | null>(null);
  const [tagKey, setTagKey] = useState("Name");
  const [tagVal, setTagVal] = useState("");

  // Volume modals
  const [volOpen, setVolOpen] = useState(false);
  const [volAz, setVolAz] = useState(`${activeRegion}a`);
  const [volSize, setVolSize] = useState("10");
  const [volEnc, setVolEnc] = useState(false);
  const [volKms, setVolKms] = useState("");
  const [attachModal, setAttachModal] = useState<{ volId: string } | null>(null);
  const [attachInst, setAttachInst] = useState("");
  const [attachDev, setAttachDev] = useState("/dev/xvdf");

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      qc.invalidateQueries({ queryKey: ["ec2-instances"] });
      qc.invalidateQueries({ queryKey: ["ec2-volumes"] });
      qc.invalidateQueries({ queryKey: ["home-counts"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    setSelectedId(null);
    clearSplitPanel();
  }, [view, activeRegion, clearSplitPanel]);

  useEffect(() => {
    setVolAz(`${activeRegion}a`);
  }, [activeRegion]);

  useEffect(() => {
    if (view === "launch" && !launchVpc && vpcs[0]) {
      setLaunchVpc(vpcs[0].id);
      const firstSub = subnets.find((s) => s.vpc_id === vpcs[0].id);
      if (firstSub) setLaunchSub(firstSub.id);
    }
  }, [view, launchVpc, vpcs, subnets]);

  useEffect(() => {
    if (!selectedId || view !== "instances") {
      if (view === "instances") clearSplitPanel();
      return;
    }
    const inst = instances.find((i) => i.id === selectedId);
    if (!inst) return;
    const attachedVols = volumes.filter((v) => v.instance_id === inst.id);
    setSplitPanel({
      header: `${inst.tags?.Name ? `${inst.tags.Name} — ` : ""}${inst.id}`,
      content: (
        <Tabs
          tabs={[
            {
              id: "details",
              label: "Details",
              content: (
                <KeyValuePairs
                  columns={3}
                  items={[
                    { label: "Instance ID", value: <span className="aws-mono">{inst.id}</span> },
                    { label: "State", value: <StatusIndicator type={inst.state === "running" ? "success" : "stopped"}>{inst.state}</StatusIndicator> },
                    { label: "Instance type", value: inst.instance_type },
                    {
                      label: "Public IP / Ingress URL",
                      value: inst.public_ip ? (
                        <a href={`http://${inst.public_ip.replaceAll(".", "-")}.ingress.localhost:8080`} target="_blank" rel="noreferrer">
                          {inst.public_ip}
                        </a>
                      ) : "—",
                    },
                    { label: "Private IP", value: <span className="aws-mono">{inst.private_ip}</span> },
                    { label: "AMI", value: <span className="aws-mono">{inst.image_id || "—"}</span> },
                    { label: "IMDSv2 (HttpTokens)", value: inst.http_tokens || "required" },
                    { label: "IAM Role / Profile", value: <span className="aws-mono">{inst.iam_instance_profile_arn || "—"}</span> },
                  ]}
                />
              ),
            },
            {
              id: "security",
              label: "Security",
              content: (
                <SpaceBetween size="s">
                  <Box>Security groups:</Box>
                  {(inst.security_group_ids || []).map((sgId) => (
                    <Link key={sgId} onFollow={() => navigate("ec2", "security-groups")}>{sgId}</Link>
                  ))}
                  <Box>IAM instance profile: <span className="aws-mono">{inst.iam_instance_profile_arn || "None"}</span></Box>
                </SpaceBetween>
              ),
            },
            {
              id: "networking",
              label: "Networking",
              content: (
                <KeyValuePairs
                  columns={3}
                  items={[
                    { label: "VPC ID", value: <span className="aws-mono">{inst.vpc_id || "—"}</span> },
                    { label: "Subnet ID", value: <span className="aws-mono">{inst.subnet_id}</span> },
                    { label: "Availability Zone", value: inst.availability_zone || "—" },
                  ]}
                />
              ),
            },
            {
              id: "storage",
              label: `Storage (${attachedVols.length})`,
              content: (
                <Table
                  variant="embedded"
                  items={attachedVols}
                  columnDefinitions={[
                    { id: "id", header: "Volume ID", cell: (v) => <span className="aws-mono">{v.id}</span> },
                    { id: "dev", header: "Device", cell: (v) => v.device || "—" },
                    { id: "sz", header: "Size", cell: (v) => `${v.size_gb} GiB` },
                    { id: "enc", header: "Encrypted", cell: (v) => v.encrypted ? "Yes" : "No" },
                  ]}
                  empty={<Box textAlign="center">No extra EBS volumes attached.</Box>}
                />
              ),
            },
            {
              id: "tags",
              label: `Tags (${Object.keys(inst.tags || {}).length})`,
              content: (
                <SpaceBetween size="s">
                  <Button onClick={() => { setTagKey("Name"); setTagVal(inst.tags?.Name || ""); setTagModal({ id: inst.id }); }}>
                    Manage / Add tag
                  </Button>
                  <Table
                    variant="embedded"
                    items={Object.entries(inst.tags || {}).map(([k, v]) => ({ k, v }))}
                    columnDefinitions={[
                      { id: "k", header: "Key", cell: (t) => t.k },
                      { id: "v", header: "Value", cell: (t) => t.v },
                    ]}
                    empty={<Box textAlign="center">No tags.</Box>}
                  />
                </SpaceBetween>
              ),
            },
          ]}
        />
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedId, view, instQ.data, volQ.data]);

  if (view === "security-groups") return <SecurityGroupsPanel />;
  if (view === "eips") return <ElasticIPsPanel />;
  if (view === "load-balancers" || view === "target-groups") {
    return <LoadBalancersPage manifest={manifest} embeddedView={view} />;
  }

  if (view === "launch") {
    const vpcSubnets = subnets.filter((s) => !launchVpc || s.vpc_id === launchVpc);
    const vpcSgs = sgs.filter((g) => !launchVpc || g.vpc_id === launchVpc);
    return (
      <Wizard
        i18nStrings={{
          stepNumberLabel: (n) => `Step ${n}`,
          collapsedStepsLabel: (n, t) => `Step ${n} of ${t}`,
          cancelButton: "Cancel",
          previousButton: "Previous",
          nextButton: "Next",
          submitButton: "Launch instance",
          optional: "optional",
        }}
        activeStepIndex={wizStep}
        onNavigate={({ detail }) => setWizStep(detail.requestedStepIndex)}
        onCancel={() => navigate("ec2", "instances")}
        isLoadingNextStep={busy}
        onSubmit={async () => {
          await run("Launched EC2 instance", async () => {
            const params: Record<string, string | boolean> = {
              ImageId: ami,
              InstanceType: instType,
              SubnetId: launchSub,
              AssociatePublicIpAddress: launchPubIp,
              "MetadataOptions.HttpTokens": launchHttpTokens,
            };
            launchSgs.forEach((id, idx) => { params[`SecurityGroupId.${idx + 1}`] = id; });
            if (launchProfile) params["IamInstanceProfile.Arn"] = launchProfile;
            if (launchUserData.trim()) params.UserData = utf8ToBase64(launchUserData);
            const xml = await awsQuery("ec2", "RunInstances", params, activeRegion);
            const newId = extractXmlFirst(xml, "instanceId");
            if (newId && instName.trim()) {
              await awsQuery("ec2", "CreateTags", { "ResourceId.1": newId, "Tag.1.Key": "Name", "Tag.1.Value": instName.trim() }, activeRegion);
            }
            navigate("ec2", "instances");
          });
        }}
        steps={[
          {
            title: "Name, AMI & instance type",
            content: (
              <Container>
                <SpaceBetween size="m">
                  <FormField label="Name tag (optional)">
                    <Input value={instName} onChange={({ detail }) => setInstName(detail.value)} placeholder="web-server-1" />
                  </FormField>
                  <FormField label="Application and OS Images (AMI)">
                    <Select
                      selectedOption={{ value: ami, label: ami === "ami-arena-al2023" ? "Amazon Linux 2023 (ami-arena-al2023)" : "Ubuntu 24.04 LTS (ami-arena-ubuntu)" }}
                      onChange={({ detail }) => setAmi(detail.selectedOption.value || "ami-arena-al2023")}
                      options={[
                        { value: "ami-arena-al2023", label: "Amazon Linux 2023 (ami-arena-al2023)" },
                        { value: "ami-arena-ubuntu", label: "Ubuntu 24.04 LTS (ami-arena-ubuntu)" },
                      ]}
                    />
                  </FormField>
                  <FormField label="Instance type">
                    <Select
                      selectedOption={{ value: instType, label: instType }}
                      onChange={({ detail }) => setInstType(detail.selectedOption.value || "t3.micro")}
                      options={[
                        { value: "t3.micro", label: "t3.micro (2 vCPU, 1 GiB)" },
                        { value: "t3.small", label: "t3.small (2 vCPU, 2 GiB)" },
                        { value: "t3.medium", label: "t3.medium (2 vCPU, 4 GiB)" },
                      ]}
                    />
                  </FormField>
                </SpaceBetween>
              </Container>
            ),
          },
          {
            title: "Network settings",
            content: (
              <Container>
                <SpaceBetween size="m">
                  <FormField label="VPC">
                    <Select
                      selectedOption={launchVpc ? { value: launchVpc, label: launchVpc } : null}
                      onChange={({ detail }) => {
                        const next = detail.selectedOption.value || "";
                        setLaunchVpc(next);
                        const firstSub = subnets.find((s) => s.vpc_id === next);
                        setLaunchSub(firstSub?.id || "");
                        setLaunchSgs([]);
                      }}
                      options={vpcs.map((v) => ({ value: v.id, label: `${v.id} (${v.cidr_block})` }))}
                    />
                  </FormField>
                  <FormField label="Subnet">
                    <Select
                      selectedOption={launchSub ? { value: launchSub, label: launchSub } : null}
                      onChange={({ detail }) => setLaunchSub(detail.selectedOption.value || "")}
                      options={vpcSubnets.map((s) => ({ value: s.id, label: `${s.id} (${s.cidr_block}, ${s.availability_zone})` }))}
                    />
                  </FormField>
                  <Checkbox checked={launchPubIp} onChange={({ detail }) => setLaunchPubIp(detail.checked)}>
                    Auto-assign public IP (exposes *.ingress.localhost:8080)
                  </Checkbox>
                  <FormField label="Security groups">
                    <Multiselect
                      selectedOptions={launchSgs.map((id) => ({ value: id, label: id }))}
                      onChange={({ detail }) => setLaunchSgs(detail.selectedOptions.map((o) => o.value || ""))}
                      options={vpcSgs.map((g) => ({ value: g.id, label: `${g.name} (${g.id})` }))}
                    />
                  </FormField>
                </SpaceBetween>
              </Container>
            ),
          },
          {
            title: "Advanced details & User data",
            isOptional: true,
            content: (
              <Container>
                <SpaceBetween size="m">
                  <FormField label="IAM instance profile">
                    <Select
                      selectedOption={launchProfile ? { value: launchProfile, label: launchProfile } : { value: "", label: "None" }}
                      onChange={({ detail }) => setLaunchProfile(detail.selectedOption.value || "")}
                      options={[{ value: "", label: "None" }, ...profiles.map((p) => ({ value: p.arn, label: `${p.name} (${p.arn})` }))]}
                    />
                  </FormField>
                  <FormField label="Metadata version (IMDSv2)">
                    <Select
                      selectedOption={{ value: launchHttpTokens, label: launchHttpTokens === "required" ? "V2 only (token required)" : "V1 and V2 (optional)" }}
                      onChange={({ detail }) => setLaunchHttpTokens(detail.selectedOption.value || "required")}
                      options={[
                        { value: "required", label: "V2 only (token required)" },
                        { value: "optional", label: "V1 and V2 (optional)" },
                      ]}
                    />
                  </FormField>
                  <FormField label="User data (shell script)">
                    <Textarea
                      rows={6}
                      className="aws-code-editor"
                      value={launchUserData}
                      onChange={({ detail }) => setLaunchUserData(detail.value)}
                      placeholder={"#!/bin/sh\necho hello > /tmp/boot.txt"}
                    />
                  </FormField>
                </SpaceBetween>
              </Container>
            ),
          },
          {
            title: "Review and launch",
            content: (
              <Container header={<Header variant="h2">Summary</Header>}>
                <KeyValuePairs
                  columns={2}
                  items={[
                    { label: "Name", value: instName || "—" },
                    { label: "AMI", value: ami },
                    { label: "Instance type", value: instType },
                    { label: "Subnet", value: launchSub || "—" },
                    { label: "Auto-assign public IP", value: String(launchPubIp) },
                    { label: "IMDSv2 HttpTokens", value: launchHttpTokens },
                  ]}
                />
              </Container>
            ),
          },
        ]}
      />
    );
  }

  const selectedInst = instances.find((i) => i.id === selectedId);

  return (
    <SpaceBetween size="l">
      {view === "dashboard" && (
        <>
          <Header variant="h1" actions={<Button variant="primary" onClick={() => navigate("ec2", "launch")}>Launch instance</Button>}>
            <span className="aws-page-title-wrap"><ServiceIcon id="ec2" size="md" /><span>EC2 Dashboard</span></span>
          </Header>
          <Container header={<Header variant="h2">Resources ({activeRegion})</Header>}>
            <ColumnLayout columns={4} variant="text-grid">
              <div><Box variant="awsui-key-label">Instances (running)</Box><Link fontSize="heading-xl" onFollow={() => navigate("ec2", "instances")}>{instances.filter((i) => i.state === "running").length}</Link></div>
              <div><Box variant="awsui-key-label">Volumes</Box><Link fontSize="heading-xl" onFollow={() => navigate("ec2", "volumes")}>{volumes.length}</Link></div>
              <div><Box variant="awsui-key-label">Snapshots</Box><Link fontSize="heading-xl" onFollow={() => navigate("ec2", "snapshots")}>{snapshots.length}</Link></div>
              <div><Box variant="awsui-key-label">Security groups</Box><Link fontSize="heading-xl" onFollow={() => navigate("ec2", "security-groups")}>{sgs.length}</Link></div>
            </ColumnLayout>
          </Container>
        </>
      )}

      {view === "instances" && (
        <Table
          loading={instQ.isLoading}
          selectionType="single"
          selectedItems={selectedInst ? [selectedInst] : []}
          onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.id || null)}
          trackBy="id"
          filter={instCol.filterControl("Find instances")}
          pagination={instCol.paginationControl()}
          preferences={instCol.preferencesControl()}
          header={
            <Header
              variant="h1"
              counter={`(${instances.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => instQ.refetch()} />
                  <Button disabled={!selectedInst || selectedInst.state !== "running"} onClick={() => selectedInst && onConnect(selectedInst.id)}>
                    Connect
                  </Button>
                  <ButtonDropdown
                    disabled={!selectedInst}
                    onItemClick={({ detail }) => {
                      if (!selectedInst) return;
                      if (detail.id === "start") run("Started instance", () => awsQuery("ec2", "StartInstances", { "InstanceId.1": selectedInst.id }));
                      if (detail.id === "stop") run("Stopped instance", () => awsQuery("ec2", "StopInstances", { "InstanceId.1": selectedInst.id }));
                      if (detail.id === "terminate") run("Terminated instance", () => awsQuery("ec2", "TerminateInstances", { "InstanceId.1": selectedInst.id }));
                    }}
                    items={[
                      { id: "start", text: "Start instance" },
                      { id: "stop", text: "Stop instance" },
                      { id: "terminate", text: "Terminate instance" },
                    ]}
                  >
                    Instance state
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => navigate("ec2", "launch")}>
                    Launch instances
                  </Button>
                </SpaceBetween>
              }
            >
              Instances
            </Header>
          }
          items={instCol.pageItems}
          columnDefinitions={[
            { id: "name", header: "Name", cell: (i) => i.tags?.Name || "—" },
            { id: "id", header: "Instance ID", cell: (i) => <Link onFollow={() => setSelectedId(i.id)}><ResourceLabel type="instance" name={<span className="aws-mono">{i.id}</span>} /></Link> },
            { id: "state", header: "Instance state", cell: (i) => <StatusIndicator type={i.state === "running" ? "success" : "stopped"}>{i.state}</StatusIndicator> },
            { id: "type", header: "Type", cell: (i) => i.instance_type },
            { id: "priv", header: "Private IPv4", cell: (i) => <span className="aws-mono">{i.private_ip}</span> },
            {
              id: "pub",
              header: "Public IPv4 / Ingress",
              cell: (i) =>
                i.public_ip ? (
                  <a href={`http://${i.public_ip.replaceAll(".", "-")}.ingress.localhost:8080`} target="_blank" rel="noreferrer">{i.public_ip}</a>
                ) : "—",
            },
          ]}
          empty={<Box textAlign="center">No EC2 instances yet.</Box>}
        />
      )}

      {view === "volumes" && (
        <Table
          loading={volQ.isLoading}
          selectionType="single"
          selectedItems={volumes.filter((v) => v.id === selectedId)}
          onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.id || null)}
          trackBy="id"
          filter={volCol.filterControl("Find volumes")}
          pagination={volCol.paginationControl()}
          preferences={volCol.preferencesControl()}
          header={
            <Header
              variant="h1"
              counter={`(${volumes.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button disabled={!selectedId} onClick={() => { setAttachInst(instances[0]?.id || ""); setAttachModal({ volId: selectedId! }); }}>Attach volume</Button>
                  <Button disabled={!selectedId} onClick={() => selectedId && run("Detached volume", () => awsQuery("ec2", "DetachVolume", { VolumeId: selectedId }))}>Detach</Button>
                  <Button disabled={!selectedId} onClick={() => selectedId && run("Created snapshot", () => awsQuery("ec2", "CreateSnapshot", { VolumeId: selectedId, Description: `Snapshot of ${selectedId}` }))}>Create snapshot</Button>
                  <Button disabled={!selectedId} onClick={() => selectedId && run("Deleted volume", () => awsQuery("ec2", "DeleteVolume", { VolumeId: selectedId }))}>Delete</Button>
                  <Button variant="primary" onClick={() => { setVolAz(`${activeRegion}a`); setVolOpen(true); }}>Create volume</Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="ebs" size="md" /><span>Volumes (EBS)</span></span>
            </Header>
          }
          items={volCol.pageItems}
          columnDefinitions={[
            { id: "id", header: "Volume ID", cell: (v) => <ResourceLabel type="volume" name={<span className="aws-mono">{v.id}</span>} /> },
            { id: "size", header: "Size (GiB)", cell: (v) => v.size_gb },
            { id: "state", header: "Volume state", cell: (v) => <StatusIndicator type={v.state === "in-use" ? "success" : "info"}>{v.state}</StatusIndicator> },
            { id: "enc", header: "Encryption", cell: (v) => v.encrypted ? `Encrypted (${v.kms_key_id || "default"})` : "Not encrypted" },
            { id: "inst", header: "Attached instance", cell: (v) => v.instance_id ? `${v.instance_id} (${v.device})` : "—" },
          ]}
          empty={<Box textAlign="center">No EBS volumes yet.</Box>}
        />
      )}

      {view === "snapshots" && (
        <Table
          loading={volQ.isLoading}
          selectionType="single"
          selectedItems={snapshots.filter((s) => s.id === selectedId)}
          onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.id || null)}
          trackBy="id"
          filter={snapCol.filterControl("Find snapshots")}
          pagination={snapCol.paginationControl()}
          preferences={snapCol.preferencesControl()}
          header={
            <Header
              variant="h1"
              counter={`(${snapshots.length})`}
              actions={
                <Button disabled={!selectedId} onClick={() => selectedId && run("Deleted snapshot", () => awsQuery("ec2", "DeleteSnapshot", { SnapshotId: selectedId }))}>
                  Delete
                </Button>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="ebs" size="md" /><span>Snapshots</span></span>
            </Header>
          }
          items={snapCol.pageItems}
          columnDefinitions={[
            { id: "id", header: "Snapshot ID", cell: (s) => <ResourceLabel type="snapshot" name={<span className="aws-mono">{s.id}</span>} /> },
            { id: "vol", header: "Volume ID", cell: (s) => s.volume_id },
            { id: "size", header: "Size (GiB)", cell: (s) => s.size_gb },
            { id: "enc", header: "Encrypted", cell: (s) => s.encrypted ? "Yes" : "No" },
            { id: "state", header: "Status", cell: (s) => <StatusIndicator type="success">{s.state}</StatusIndicator> },
          ]}
          empty={<Box textAlign="center">No snapshots yet.</Box>}
        />
      )}

      {/* Tag Modal */}
      <Modal
        visible={tagModal !== null}
        onDismiss={() => setTagModal(null)}
        header={`Tag ${tagModal?.id}`}
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setTagModal(null)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => tagModal && run("Saved tag", async () => { await awsQuery("ec2", "CreateTags", { "ResourceId.1": tagModal.id, "Tag.1.Key": tagKey.trim(), "Tag.1.Value": tagVal }); setTagModal(null); })}>Save tag</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="Key"><Input value={tagKey} onChange={({ detail }) => setTagKey(detail.value)} /></FormField>
          <FormField label="Value"><Input value={tagVal} onChange={({ detail }) => setTagVal(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>

      {/* Create Volume Modal */}
      <Modal
        visible={volOpen}
        onDismiss={() => setVolOpen(false)}
        header="Create volume"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setVolOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Created EBS volume", async () => { await awsQuery("ec2", "CreateVolume", { AvailabilityZone: volAz, Size: volSize, Encrypted: volEnc, KmsKeyId: volEnc ? volKms : undefined }); setVolOpen(false); })}>Create volume</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="Size (GiB)"><Input value={volSize} onChange={({ detail }) => setVolSize(detail.value)} /></FormField>
          <FormField label="Availability Zone"><Input value={volAz} onChange={({ detail }) => setVolAz(detail.value)} /></FormField>
          <Checkbox checked={volEnc} onChange={({ detail }) => setVolEnc(detail.checked)}>Encrypt this volume</Checkbox>
          {volEnc && (
            <FormField label="KMS Key">
              <Select selectedOption={volKms ? { value: volKms, label: volKms } : null} onChange={({ detail }) => setVolKms(detail.selectedOption.value || "")} options={kmsKeys.map((k) => ({ value: k.KeyArn, label: k.KeyId }))} />
            </FormField>
          )}
        </SpaceBetween>
      </Modal>

      {/* Attach Volume Modal */}
      <Modal
        visible={attachModal !== null}
        onDismiss={() => setAttachModal(null)}
        header={`Attach ${attachModal?.volId}`}
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setAttachModal(null)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => attachModal && run("Attached volume", async () => { await awsQuery("ec2", "AttachVolume", { VolumeId: attachModal.volId, InstanceId: attachInst, Device: attachDev }); setAttachModal(null); })}>Attach</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="Instance">
            <Select selectedOption={attachInst ? { value: attachInst, label: attachInst } : null} onChange={({ detail }) => setAttachInst(detail.selectedOption.value || "")} options={instances.map((i) => ({ value: i.id, label: `${i.id} (${i.state})` }))} />
          </FormField>
          <FormField label="Device name"><Input value={attachDev} onChange={({ detail }) => setAttachDev(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
