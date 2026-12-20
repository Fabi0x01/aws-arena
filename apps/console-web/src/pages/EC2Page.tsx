import { useEffect, useRef, useState } from "react";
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
import Tiles from "@cloudscape-design/components/tiles";
import Wizard from "@cloudscape-design/components/wizard";
import { apiGet } from "../api";
import { awsQuery, extractXmlFirst, utf8ToBase64 } from "../awsClient";
import type { CapabilityManifest } from "../capabilities";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";
import { ElasticIPsPanel, SecurityGroupsPanel, useVPCOverview } from "./VPCPage";
import { LoadBalancersPage } from "./LoadBalancersPage";

interface EC2Instance {
  id: string;
  instance_type: string;
  key_name?: string;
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

interface EC2KeyPair {
  id: string;
  name: string;
  key_type: string;
  fingerprint: string;
  created_at?: string;
  tags?: Record<string, string>;
}

interface EC2Image {
  id: string;
  name: string;
  description?: string;
  state: string;
  architecture: string;
  owner_id: string;
  built_in?: boolean;
  created_at?: string;
}

interface EBSVolume {
  id: string;
  availability_zone?: string;
  size_gb: number;
  volume_type?: string;
  iops?: number;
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

interface EC2LaunchTemplateSummary {
  id: string;
  name: string;
  latestVersion: string;
}

const EC2_INSTANCE_TYPES = [
  { value: "t3.nano", label: "t3.nano (2 vCPU, 0.5 GiB)" },
  { value: "t3.micro", label: "t3.micro (2 vCPU, 1 GiB)" },
  { value: "t3.small", label: "t3.small (2 vCPU, 2 GiB)" },
  { value: "t3.medium", label: "t3.medium (2 vCPU, 4 GiB)" },
  { value: "t3.large", label: "t3.large (2 vCPU, 8 GiB)" },
  { value: "t4g.micro", label: "t4g.micro (2 vCPU ARM, 1 GiB)" },
  { value: "m6i.large", label: "m6i.large (2 vCPU, 8 GiB)" },
  { value: "c6i.large", label: "c6i.large (2 vCPU, 4 GiB)" },
];

export function ec2StateIndicatorType(state: string): "success" | "pending" | "in-progress" | "stopped" | "info" {
  switch ((state || "").toLowerCase()) {
    case "running":
      return "success";
    case "pending":
      return "pending";
    case "stopping":
    case "shutting-down":
      return "in-progress";
    case "stopped":
    case "terminated":
      return "stopped";
    default:
      return "info";
  }
}

function parseLaunchTemplatesXml(xml: string): EC2LaunchTemplateSummary[] {
  if (!xml) return [];
  try {
    const doc = new DOMParser().parseFromString(xml, "application/xml");
    const items = Array.from(doc.getElementsByTagName("item"));
    return items
      .map((el) => ({
        id: el.getElementsByTagName("launchTemplateId")[0]?.textContent?.trim() || "",
        name: el.getElementsByTagName("launchTemplateName")[0]?.textContent?.trim() || "",
        latestVersion: el.getElementsByTagName("latestVersionNumber")[0]?.textContent?.trim() || "1",
      }))
      .filter((t) => Boolean(t.id));
  } catch {
    return [];
  }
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
    queryFn: () =>
      apiGet<{
        instances: EC2Instance[] | null;
        key_pairs?: EC2KeyPair[];
        images?: EC2Image[];
        availability_zones?: string[];
        errors?: Record<string, string>;
      }>(`/api/console/ec2/instances?region=${encodeURIComponent(activeRegion)}`),
  });
  const volQ = useQuery({
    queryKey: ["ec2-volumes", activeRegion],
    queryFn: () => apiGet<{ volumes: EBSVolume[] | null; snapshots: EBSSnapshot[] | null; errors?: Record<string, string> }>(`/api/console/ec2/volumes?region=${encodeURIComponent(activeRegion)}`),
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
  const ltQ = useQuery({
    queryKey: ["ec2-launch-templates", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("ec2", "DescribeLaunchTemplates", {}, activeRegion);
      return parseLaunchTemplatesXml(xml);
    },
    enabled: view === "launch",
    retry: false,
  });

  const instances = instQ.data?.instances ?? [];
  const keyPairs = instQ.data?.key_pairs ?? [];
  const images = instQ.data?.images ?? [
    { id: "ami-arena-al2023", name: "Amazon Linux 2023", state: "available", architecture: "x86_64", owner_id: "amazon", built_in: true },
    { id: "ami-arena-ubuntu2404", name: "Ubuntu 24.04 LTS", state: "available", architecture: "x86_64", owner_id: "amazon", built_in: true },
  ];
  const volumes = volQ.data?.volumes ?? [];
  const snapshots = volQ.data?.snapshots ?? [];
  const vpcs = vpcQ.data?.vpcs ?? [];
  const subnets = vpcQ.data?.subnets ?? [];
  const sgs = vpcQ.data?.security_groups ?? [];
  const profiles = iamQ.data?.instance_profiles ?? [];
  const kmsKeys = kmsQ.data?.Keys ?? [];
  const launchTemplates = ltQ.data ?? [];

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
  const kpCol = useResourceCollection({
    items: keyPairs,
    filterText: (k) => `${k.id} ${k.name} ${k.key_type} ${k.fingerprint}`,
    resetKey: activeRegion,
  });
  const amiCol = useResourceCollection({
    items: images,
    filterText: (a) => `${a.id} ${a.name} ${a.owner_id} ${a.architecture}`,
    resetKey: activeRegion,
  });

  const [selectedId, setSelectedId] = useState<string | null>(null);
  const lastDeepLinkRef = useRef<string | null>(null);
  const [busy, setBusy] = useState(false);

  // Launch Wizard state
  const [wizStep, setWizStep] = useState(0);
  const [instName, setInstName] = useState("");
  const [launchTemplateId, setLaunchTemplateId] = useState("");
  const [ami, setAmi] = useState("ami-arena-al2023");
  const [instType, setInstType] = useState("t3.micro");
  const [launchCount, setLaunchCount] = useState("1");
  const [launchVpc, setLaunchVpc] = useState("");
  const [launchSub, setLaunchSub] = useState("");
  const [launchPubIp, setLaunchPubIp] = useState(false);
  const [launchSgs, setLaunchSgs] = useState<string[]>([]);
  const [rootVolSize, setRootVolSize] = useState("8");
  const [rootVolType, setRootVolType] = useState("gp3");
  const [rootVolEncrypted, setRootVolEncrypted] = useState(false);
  const [launchProfile, setLaunchProfile] = useState("");
  const [launchKeyName, setLaunchKeyName] = useState("");
  const [launchHttpTokens, setLaunchHttpTokens] = useState("required");
  const [launchUserData, setLaunchUserData] = useState("");
  const [terminateModalInst, setTerminateModalInst] = useState<EC2Instance | null>(null);

  // M7 Parity Modals: KeyPairs, AMI, ModifyInstance, ModifyVolume, CopySnapshot
  const [kpOpen, setKpOpen] = useState(false);
  const [kpName, setKpName] = useState("");
  const [kpType, setKpType] = useState("rsa");
  const [createdPem, setCreatedPem] = useState<{ name: string; material: string } | null>(null);
  const [modTypeModal, setModTypeModal] = useState<{ id: string; cur: string } | null>(null);
  const [modTypeVal, setModTypeVal] = useState("t3.small");
  const [modSgModal, setModSgModal] = useState<{ id: string; vpcId: string; sgs: string[] } | null>(null);
  const [modRoleModal, setModRoleModal] = useState<{ id: string; arn: string } | null>(null);
  const [createAmiModal, setCreateAmiModal] = useState<{ id: string } | null>(null);
  const [amiName, setAmiName] = useState("");
  const [modVolModal, setModVolModal] = useState<{ id: string; size: number; type: string; iops: number } | null>(null);
  const [copySnapModal, setCopySnapModal] = useState<{ id: string; desc: string } | null>(null);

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
    const rid = route.resourceId;
    if (!rid) {
      lastDeepLinkRef.current = null;
      return;
    }
    const key = `${activeRegion}:${view}:${rid}`;
    if (lastDeepLinkRef.current === key) return;
    let matchedId: string | undefined;
    if (view === "instances") {
      matchedId = instances.find((i) => i.id === rid || i.tags?.Name === rid)?.id;
    } else if (view === "volumes") {
      matchedId = volumes.find((v) => v.id === rid)?.id;
    } else if (view === "snapshots") {
      matchedId = snapshots.find((s) => s.id === rid)?.id;
    } else if (view === "key-pairs") {
      matchedId = keyPairs.find((k) => k.id === rid || k.name === rid)?.id;
    } else if (view === "amis") {
      matchedId = images.find((a) => a.id === rid || a.name === rid)?.id;
    }
    if (matchedId) {
      lastDeepLinkRef.current = key;
      setSelectedId(matchedId);
    }
  }, [route.resourceId, view, activeRegion, instances, volumes, snapshots, keyPairs, images]);

  useEffect(() => {
    setVolAz(`${activeRegion}a`);
    setLaunchTemplateId("");
    setLaunchCount("1");
    setRootVolSize("8");
    setRootVolType("gp3");
    setRootVolEncrypted(false);
    setLaunchVpc("");
    setLaunchSub("");
    setLaunchSgs([]);
    setLaunchKeyName("");
    setInstName("");
    setLaunchUserData("");
    setTerminateModalInst(null);
    setWizStep(0);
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
    if (!inst) {
      clearSplitPanel();
      return;
    }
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
                    { label: "State", value: <StatusIndicator type={ec2StateIndicatorType(inst.state)}>{inst.state}</StatusIndicator> },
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
                    { label: "Key pair", value: <span className="aws-mono">{inst.key_name || "—"}</span> },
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
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button onClick={() => setModSgModal({ id: inst.id, vpcId: inst.vpc_id || "", sgs: [...(inst.security_group_ids || [])] })}>
                      Change security groups
                    </Button>
                    <Button onClick={() => setModRoleModal({ id: inst.id, arn: inst.iam_instance_profile_arn || "" })}>
                      Modify IAM role
                    </Button>
                    <Button onClick={() => { setModTypeVal(inst.instance_type); setModTypeModal({ id: inst.id, cur: inst.instance_type }); }}>
                      Change instance type
                    </Button>
                    <Button onClick={() => { setAmiName(`${inst.tags?.Name || inst.id}-ami`); setCreateAmiModal({ id: inst.id }); }}>
                      Create image (AMI)
                    </Button>
                  </SpaceBetween>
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
                      {
                        id: "d",
                        header: "Action",
                        cell: (t) => (
                          <Button variant="inline-link" onClick={() => run("Deleted tag", () => awsQuery("ec2", "DeleteTags", { "ResourceId.1": inst.id, "Tag.1.Key": t.k }, activeRegion))}>
                            Delete
                          </Button>
                        ),
                      },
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
            const countNum = Math.max(1, Number.parseInt(launchCount, 10) || 1);
            const sizeNum = Math.max(1, Number.parseInt(rootVolSize, 10) || 8);
            const params: Record<string, string | boolean> = {
              ImageId: ami,
              InstanceType: instType,
              MinCount: String(countNum),
              MaxCount: String(countNum),
              SubnetId: launchSub,
              AssociatePublicIpAddress: launchPubIp,
              "MetadataOptions.HttpTokens": launchHttpTokens,
              "BlockDeviceMapping.1.DeviceName": "/dev/xvda",
              "BlockDeviceMapping.1.Ebs.VolumeSize": String(sizeNum),
              "BlockDeviceMapping.1.Ebs.VolumeType": rootVolType,
              "BlockDeviceMapping.1.Ebs.Encrypted": rootVolEncrypted,
            };
            if (launchTemplateId) params["LaunchTemplate.LaunchTemplateId"] = launchTemplateId;
            launchSgs.forEach((id, idx) => { params[`SecurityGroupId.${idx + 1}`] = id; });
            if (launchProfile) params["IamInstanceProfile.Arn"] = launchProfile;
            if (launchKeyName) params.KeyName = launchKeyName;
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
                  <ColumnLayout columns={2}>
                    <FormField label="Name tag (optional)">
                      <Input value={instName} onChange={({ detail }) => setInstName(detail.value)} placeholder="web-server-1" />
                    </FormField>
                    <FormField label="Number of instances (MinCount / MaxCount)">
                      <Input
                        type="number"
                        value={launchCount}
                        onChange={({ detail }) => setLaunchCount(detail.value)}
                      />
                    </FormField>
                  </ColumnLayout>
                  {launchTemplates.length > 0 && (
                    <FormField label="Launch template (optional)">
                      <Select
                        selectedOption={
                          launchTemplateId
                            ? (() => {
                                const lt = launchTemplates.find((x) => x.id === launchTemplateId);
                                return lt ? { value: lt.id, label: `${lt.name} (${lt.id}, v${lt.latestVersion})` } : { value: launchTemplateId, label: launchTemplateId };
                              })()
                            : { value: "", label: "None — configure manually" }
                        }
                        onChange={({ detail }) => setLaunchTemplateId(detail.selectedOption.value || "")}
                        options={[
                          { value: "", label: "None — configure manually" },
                          ...launchTemplates.map((lt) => ({
                            value: lt.id,
                            label: `${lt.name} (${lt.id}, v${lt.latestVersion})`,
                          })),
                        ]}
                      />
                    </FormField>
                  )}
                  <FormField label="Application and OS Images (AMI)">
                    <Tiles
                      value={ami}
                      onChange={({ detail }) => setAmi(detail.value)}
                      columns={2}
                      items={images.map((im) => ({
                        value: im.id,
                        label: im.name,
                        description: `${im.id} · ${im.architecture} · ${im.owner_id}`,
                      }))}
                    />
                  </FormField>
                  <FormField label="Key pair (login)">
                    <Select
                      selectedOption={launchKeyName ? { value: launchKeyName, label: launchKeyName } : { value: "", label: "Proceed without a key pair" }}
                      onChange={({ detail }) => setLaunchKeyName(detail.selectedOption.value || "")}
                      options={[{ value: "", label: "Proceed without a key pair" }, ...keyPairs.map((k) => ({ value: k.name, label: `${k.name} (${k.key_type})` }))]}
                    />
                  </FormField>
                  <FormField label="Instance type">
                    <Select
                      selectedOption={EC2_INSTANCE_TYPES.find((o) => o.value === instType) || { value: instType, label: instType }}
                      onChange={({ detail }) => setInstType(detail.selectedOption.value || "t3.micro")}
                      options={EC2_INSTANCE_TYPES}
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
            title: "Configure storage",
            content: (
              <Container header={<Header variant="h2">Root volume (EBS)</Header>}>
                <SpaceBetween size="m">
                  <ColumnLayout columns={2}>
                    <FormField label="Root volume size (GiB)">
                      <Input
                        type="number"
                        value={rootVolSize}
                        onChange={({ detail }) => setRootVolSize(detail.value)}
                      />
                    </FormField>
                    <FormField label="Volume type">
                      {(() => {
                        const volOpts = [
                          { value: "gp3", label: "gp3 (General Purpose SSD)" },
                          { value: "gp2", label: "gp2 (General Purpose SSD)" },
                          { value: "io2", label: "io2 (Provisioned IOPS SSD)" },
                        ];
                        return (
                          <Select
                            selectedOption={
                              volOpts.find((o) => o.value === rootVolType) ?? { value: rootVolType, label: rootVolType }
                            }
                            onChange={({ detail }) => setRootVolType(detail.selectedOption.value || "gp3")}
                            options={volOpts}
                          />
                        );
                      })()}
                    </FormField>
                  </ColumnLayout>
                  <Checkbox checked={rootVolEncrypted} onChange={({ detail }) => setRootVolEncrypted(detail.checked)}>
                    Encrypt root volume
                  </Checkbox>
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
                  <FormField
                    label="IAM instance profile"
                    description={iamQ.isError ? "IAM instance profiles unavailable (access denied or error); continuing without selection." : undefined}
                  >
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
                    { label: "Launch template", value: launchTemplateId || "—" },
                    { label: "AMI", value: ami },
                    { label: "Instance type", value: instType },
                    { label: "Number of instances", value: String(Math.max(1, Number.parseInt(launchCount, 10) || 1)) },
                    { label: "Subnet", value: launchSub || "—" },
                    { label: "Auto-assign public IP", value: String(launchPubIp) },
                    { label: "Root storage", value: `${rootVolSize || "8"} GiB ${rootVolType}${rootVolEncrypted ? " (Encrypted)" : ""}` },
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
      <AccessDeniedAlert
        error={instQ.error || volQ.error}
        errors={{ ...(instQ.data?.errors ?? {}), ...(volQ.data?.errors ?? {}) }}
      />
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
                      if (detail.id === "reboot") run("Rebooted instance", () => awsQuery("ec2", "RebootInstances", { "InstanceId.1": selectedInst.id }, activeRegion));
                      if (detail.id === "terminate") setTerminateModalInst(selectedInst);
                    }}
                    items={[
                      { id: "start", text: "Start instance" },
                      { id: "stop", text: "Stop instance" },
                      { id: "reboot", text: "Reboot instance" },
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
            { id: "state", header: "Instance state", cell: (i) => <StatusIndicator type={ec2StateIndicatorType(i.state)}>{i.state}</StatusIndicator> },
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
                  <Button disabled={!selectedId} onClick={() => { const v = volumes.find((x) => x.id === selectedId); if (v) setModVolModal({ id: v.id, size: v.size_gb, type: v.volume_type || "gp3", iops: v.iops || 3000 }); }}>Modify volume</Button>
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
                <SpaceBetween direction="horizontal" size="xs">
                  <Button disabled={!selectedId} onClick={() => { const sn = snapshots.find((x) => x.id === selectedId); if (sn) setCopySnapModal({ id: sn.id, desc: `Copy of ${sn.id}` }); }}>
                    Copy snapshot
                  </Button>
                  <Button disabled={!selectedId} onClick={() => selectedId && run("Deleted snapshot", () => awsQuery("ec2", "DeleteSnapshot", { SnapshotId: selectedId }))}>
                    Delete
                  </Button>
                </SpaceBetween>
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

      {view === "key-pairs" && (
        <Table
          loading={instQ.isLoading}
          selectionType="single"
          selectedItems={keyPairs.filter((k) => k.id === selectedId)}
          onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.id || null)}
          trackBy="id"
          filter={kpCol.filterControl("Find key pairs")}
          pagination={kpCol.paginationControl()}
          preferences={kpCol.preferencesControl()}
          header={
            <Header
              variant="h1"
              counter={`(${keyPairs.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => instQ.refetch()} />
                  <Button disabled={!selectedId} onClick={() => selectedId && run("Deleted key pair", () => awsQuery("ec2", "DeleteKeyPair", { KeyPairId: selectedId }, activeRegion))}>
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => { setKpName(""); setKpType("rsa"); setKpOpen(true); }}>
                    Create key pair
                  </Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="ec2" size="md" /><span>Key pairs</span></span>
            </Header>
          }
          items={kpCol.pageItems}
          columnDefinitions={[
            { id: "name", header: "Name", cell: (k) => <ResourceLabel type="key" name={k.name} /> },
            { id: "id", header: "Key pair ID", cell: (k) => <span className="aws-mono">{k.id}</span> },
            { id: "type", header: "Type", cell: (k) => k.key_type.toUpperCase() },
            { id: "fp", header: "Fingerprint", cell: (k) => <span className="aws-mono">{k.fingerprint}</span> },
          ]}
          empty={<Box textAlign="center">No key pairs in {activeRegion}.</Box>}
        />
      )}

      {view === "amis" && (
        <Table
          loading={instQ.isLoading}
          selectionType="single"
          selectedItems={images.filter((a) => a.id === selectedId)}
          onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.id || null)}
          trackBy="id"
          filter={amiCol.filterControl("Find AMIs")}
          pagination={amiCol.paginationControl()}
          preferences={amiCol.preferencesControl()}
          header={
            <Header
              variant="h1"
              counter={`(${images.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => instQ.refetch()} />
                  <Button
                    disabled={!selectedId || Boolean(images.find((a) => a.id === selectedId)?.built_in)}
                    onClick={() => selectedId && run("Deregistered AMI", () => awsQuery("ec2", "DeregisterImage", { ImageId: selectedId }, activeRegion))}
                  >
                    Deregister AMI
                  </Button>
                  <Button
                    variant="primary"
                    disabled={!selectedId}
                    onClick={() => { if (selectedId) { setAmi(selectedId); navigate("ec2", "launch"); } }}
                  >
                    Launch instance from AMI
                  </Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="ec2" size="md" /><span>AMIs</span></span>
            </Header>
          }
          items={amiCol.pageItems}
          columnDefinitions={[
            { id: "id", header: "AMI ID", cell: (a) => <span className="aws-mono">{a.id}</span> },
            { id: "name", header: "AMI name", cell: (a) => a.name },
            { id: "owner", header: "Owner", cell: (a) => a.owner_id },
            { id: "arch", header: "Architecture", cell: (a) => a.architecture },
            { id: "state", header: "Status", cell: (a) => <StatusIndicator type="success">{a.state}</StatusIndicator> },
          ]}
          empty={<Box textAlign="center">No AMIs found.</Box>}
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

      {/* Key Pair Create & One-Time PEM Modal */}
      <Modal
        visible={kpOpen}
        onDismiss={() => setKpOpen(false)}
        header="Create key pair"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setKpOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} disabled={!kpName.trim()} onClick={() => run("Created key pair", async () => { const xml = await awsQuery("ec2", "CreateKeyPair", { KeyName: kpName.trim(), KeyType: kpType }, activeRegion); const mat = extractXmlFirst(xml, "keyMaterial"); if (mat) { setCreatedPem({ name: kpName.trim(), material: mat }); const blob = new Blob([mat], { type: "application/x-pem-file" }); const u = URL.createObjectURL(blob); const a = document.createElement("a"); a.href = u; a.download = `${kpName.trim()}.pem`; a.click(); setTimeout(() => URL.revokeObjectURL(u), 1000); } setKpOpen(false); })}>Create key pair</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="Name"><Input value={kpName} onChange={({ detail }) => setKpName(detail.value)} placeholder="my-ssh-key" /></FormField>
          <FormField label="Key pair type">
            <Select selectedOption={{ value: kpType, label: kpType.toUpperCase() }} onChange={({ detail }) => setKpType(detail.selectedOption.value || "rsa")} options={[{ value: "rsa", label: "RSA (2048-bit)" }, { value: "ed25519", label: "ED25519" }]} />
          </FormField>
        </SpaceBetween>
      </Modal>

      <Modal visible={createdPem !== null} onDismiss={() => setCreatedPem(null)} header={`Private key saved once: ${createdPem?.name}.pem`}>
        <SpaceBetween size="s">
          <Box color="text-status-warning">This private key is NOT stored by AWS Arena. Copy or save it now.</Box>
          <Textarea rows={10} readOnly className="aws-code-editor" value={createdPem?.material || ""} />
        </SpaceBetween>
      </Modal>

      {/* Modify Instance Type / SGs / IAM Role / Create AMI */}
      <Modal visible={modTypeModal !== null} onDismiss={() => setModTypeModal(null)} header={`Change instance type: ${modTypeModal?.id}`} footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setModTypeModal(null)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => modTypeModal && run("Changed instance type", async () => { await awsQuery("ec2", "ModifyInstanceAttribute", { InstanceId: modTypeModal.id, "InstanceType.Value": modTypeVal }, activeRegion); setModTypeModal(null); })}>Apply</Button></SpaceBetween></Box>}>
        <FormField label="New instance type (instance must be stopped)">
          <Select selectedOption={{ value: modTypeVal, label: modTypeVal }} onChange={({ detail }) => setModTypeVal(detail.selectedOption.value || "t3.small")} options={[{ value: "t3.nano", label: "t3.nano" }, { value: "t3.micro", label: "t3.micro" }, { value: "t3.small", label: "t3.small" }, { value: "t3.medium", label: "t3.medium" }]} />
        </FormField>
      </Modal>

      <Modal visible={modSgModal !== null} onDismiss={() => setModSgModal(null)} header={`Change security groups: ${modSgModal?.id}`} footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setModSgModal(null)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => modSgModal && run("Updated security groups", async () => { const params: Record<string, string> = { InstanceId: modSgModal.id }; modSgModal.sgs.forEach((id, i) => { params[`GroupId.${i + 1}`] = id; }); await awsQuery("ec2", "ModifyInstanceAttribute", params, activeRegion); setModSgModal(null); })}>Save</Button></SpaceBetween></Box>}>
        <Multiselect selectedOptions={(modSgModal?.sgs || []).map((id) => ({ value: id, label: id }))} onChange={({ detail }) => setModSgModal((m) => m ? { ...m, sgs: detail.selectedOptions.map((o) => o.value || "") } : null)} options={sgs.filter((g) => !modSgModal?.vpcId || g.vpc_id === modSgModal.vpcId).map((g) => ({ value: g.id, label: `${g.name} (${g.id})` }))} />
      </Modal>

      <Modal visible={modRoleModal !== null} onDismiss={() => setModRoleModal(null)} header={`Modify IAM role: ${modRoleModal?.id}`} footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setModRoleModal(null)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => modRoleModal && run("Updated IAM role", async () => { if (modRoleModal.arn) { await awsQuery("ec2", "AssociateIamInstanceProfile", { InstanceId: modRoleModal.id, "IamInstanceProfile.Arn": modRoleModal.arn }, activeRegion); } else { await awsQuery("ec2", "DisassociateIamInstanceProfile", { InstanceId: modRoleModal.id }, activeRegion); } setModRoleModal(null); })}>Update IAM role</Button></SpaceBetween></Box>}>
        <Select selectedOption={modRoleModal?.arn ? { value: modRoleModal.arn, label: modRoleModal.arn } : { value: "", label: "No IAM role" }} onChange={({ detail }) => setModRoleModal((m) => m ? { ...m, arn: detail.selectedOption.value || "" } : null)} options={[{ value: "", label: "No IAM role" }, ...profiles.map((p) => ({ value: p.arn, label: `${p.name} (${p.arn})` }))]} />
      </Modal>

      <Modal visible={createAmiModal !== null} onDismiss={() => setCreateAmiModal(null)} header={`Create image (AMI) from ${createAmiModal?.id}`} footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setCreateAmiModal(null)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => createAmiModal && run("Created AMI", async () => { await awsQuery("ec2", "CreateImage", { InstanceId: createAmiModal.id, Name: amiName.trim() }, activeRegion); setCreateAmiModal(null); })}>Create image</Button></SpaceBetween></Box>}>
        <FormField label="Image name"><Input value={amiName} onChange={({ detail }) => setAmiName(detail.value)} /></FormField>
      </Modal>

      {/* Modify Volume & Copy Snapshot */}
      <Modal visible={modVolModal !== null} onDismiss={() => setModVolModal(null)} header={`Modify volume: ${modVolModal?.id}`} footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setModVolModal(null)}>Cancel</Button><Button variant="primary" loading={busy} disabled={!modVolModal || !Number.isFinite(modVolModal.size) || modVolModal.size <= 0} onClick={() => modVolModal && run("Modified volume", async () => { const params: Record<string, string> = { VolumeId: modVolModal.id, Size: String(modVolModal.size), VolumeType: modVolModal.type }; if (modVolModal.type !== "gp2" && Number.isFinite(modVolModal.iops) && modVolModal.iops > 0) params.Iops = String(modVolModal.iops); await awsQuery("ec2", "ModifyVolume", params, activeRegion); setModVolModal(null); })}>Modify</Button></SpaceBetween></Box>}>
        {modVolModal && (
          <SpaceBetween size="m">
            <FormField label="Size (GiB — cannot shrink)"><Input type="number" value={String(modVolModal.size)} onChange={({ detail }) => setModVolModal((v) => v ? { ...v, size: Number(detail.value) } : null)} /></FormField>
            <FormField label="Volume type"><Select selectedOption={{ value: modVolModal.type, label: modVolModal.type }} onChange={({ detail }) => setModVolModal((v) => v ? { ...v, type: detail.selectedOption.value || "gp3" } : null)} options={[{ value: "gp3", label: "gp3" }, { value: "gp2", label: "gp2" }, { value: "io2", label: "io2" }]} /></FormField>
            <FormField label="IOPS"><Input type="number" value={String(modVolModal.iops)} onChange={({ detail }) => setModVolModal((v) => v ? { ...v, iops: Number(detail.value) } : null)} /></FormField>
          </SpaceBetween>
        )}
      </Modal>

      <Modal visible={copySnapModal !== null} onDismiss={() => setCopySnapModal(null)} header={`Copy snapshot: ${copySnapModal?.id}`} footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setCopySnapModal(null)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => copySnapModal && run("Copied snapshot", async () => { await awsQuery("ec2", "CopySnapshot", { SourceSnapshotId: copySnapModal.id, Description: copySnapModal.desc }, activeRegion); setCopySnapModal(null); })}>Copy</Button></SpaceBetween></Box>}>
        <FormField label="Description"><Input value={copySnapModal?.desc || ""} onChange={({ detail }) => setCopySnapModal((c) => c ? { ...c, desc: detail.value } : null)} /></FormField>
      </Modal>

      <Modal
        visible={terminateModalInst !== null}
        onDismiss={() => setTerminateModalInst(null)}
        header="Terminate instance?"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setTerminateModalInst(null)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  terminateModalInst &&
                  run("Terminated instance", async () => {
                    await awsQuery("ec2", "TerminateInstances", { "InstanceId.1": terminateModalInst.id }, activeRegion);
                    setTerminateModalInst(null);
                  })
                }
              >
                Terminate
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="s">
          <Box>
            Are you sure you want to terminate instance <span className="aws-mono">{terminateModalInst?.id}</span>
            {terminateModalInst?.tags?.Name ? ` (${terminateModalInst.tags.Name})` : ""}?
          </Box>
          <Box color="text-status-warning">
            Terminating an instance is irreversible. Any attached EBS volumes configured with delete on termination will also be removed.
          </Box>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
