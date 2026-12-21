import { useEffect, useMemo, useRef, useState } from "react";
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
import { apiGet } from "../api";
import { awsQuery, extractXmlFirst, utf8ToBase64 } from "../awsClient";
import type { CapabilityManifest } from "../capabilities";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsInfoLink,
  AwsTagsTable,
  useAwsCollection,
  type AwsColumnDef,
  type AwsPropertyFilterDef,
  type AwsTagItem,
} from "../components/aws";
import { ResourceLabel } from "../components/ResourceTable";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";
import { Ec2LaunchInstanceView } from "./ec2/Ec2LaunchInstanceView";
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

function Ec2ContentTypeMarker({ type }: { type: "default" | "table" | "form" }) {
  useLayoutContentType(type);
  return null;
}

const INSTANCE_FILTERS: AwsPropertyFilterDef<EC2Instance>[] = [
  { key: "id", propertyLabel: "Instance ID", getValue: (i) => i.id },
  { key: "name", propertyLabel: "Name", getValue: (i) => i.tags?.Name || "" },
  { key: "state", propertyLabel: "Instance state", operators: ["=", "!="], getValue: (i) => i.state },
  { key: "instance_type", propertyLabel: "Instance type", operators: ["=", "!=", ":", "!:"], getValue: (i) => i.instance_type },
  { key: "availability_zone", propertyLabel: "Availability Zone", operators: ["=", "!="], getValue: (i) => i.availability_zone },
  { key: "vpc_id", propertyLabel: "VPC ID", getValue: (i) => i.vpc_id },
  { key: "subnet_id", propertyLabel: "Subnet ID", getValue: (i) => i.subnet_id },
  { key: "private_ip", propertyLabel: "Private IPv4", getValue: (i) => i.private_ip },
  { key: "public_ip", propertyLabel: "Public IPv4", getValue: (i) => i.public_ip },
  { key: "key_name", propertyLabel: "Key name", getValue: (i) => i.key_name },
];

const VOLUME_FILTERS: AwsPropertyFilterDef<EBSVolume>[] = [
  { key: "id", propertyLabel: "Volume ID", getValue: (v) => v.id },
  { key: "state", propertyLabel: "Volume state", operators: ["=", "!="], getValue: (v) => v.state },
  { key: "volume_type", propertyLabel: "Volume type", operators: ["=", "!="], getValue: (v) => v.volume_type || "gp3" },
  { key: "size_gb", propertyLabel: "Size (GiB)", operators: ["=", "!=", ">", "<", ">=", "<="], getValue: (v) => v.size_gb },
  { key: "encrypted", propertyLabel: "Encrypted", operators: ["=", "!="], getValue: (v) => (v.encrypted ? "yes" : "no") },
  { key: "instance_id", propertyLabel: "Attached instance", getValue: (v) => v.instance_id },
];

const SNAPSHOT_FILTERS: AwsPropertyFilterDef<EBSSnapshot>[] = [
  { key: "id", propertyLabel: "Snapshot ID", getValue: (s) => s.id },
  { key: "volume_id", propertyLabel: "Volume ID", getValue: (s) => s.volume_id },
  { key: "state", propertyLabel: "Status", operators: ["=", "!="], getValue: (s) => s.state },
  { key: "size_gb", propertyLabel: "Size (GiB)", operators: ["=", "!=", ">", "<", ">=", "<="], getValue: (s) => s.size_gb },
  { key: "encrypted", propertyLabel: "Encrypted", operators: ["=", "!="], getValue: (s) => (s.encrypted ? "yes" : "no") },
];

const KEYPAIR_FILTERS: AwsPropertyFilterDef<EC2KeyPair>[] = [
  { key: "name", propertyLabel: "Name", getValue: (k) => k.name },
  { key: "id", propertyLabel: "Key pair ID", getValue: (k) => k.id },
  { key: "key_type", propertyLabel: "Type", operators: ["=", "!="], getValue: (k) => k.key_type },
];

const AMI_FILTERS: AwsPropertyFilterDef<EC2Image>[] = [
  { key: "id", propertyLabel: "AMI ID", getValue: (a) => a.id },
  { key: "name", propertyLabel: "AMI name", getValue: (a) => a.name },
  { key: "owner_id", propertyLabel: "Owner", getValue: (a) => a.owner_id },
  { key: "architecture", propertyLabel: "Architecture", operators: ["=", "!="], getValue: (a) => a.architecture },
  { key: "state", propertyLabel: "Status", operators: ["=", "!="], getValue: (a) => a.state },
];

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
    queryFn: () =>
      apiGet<{ volumes: EBSVolume[] | null; snapshots: EBSSnapshot[] | null; errors?: Record<string, string> }>(
        `/api/console/ec2/volumes?region=${encodeURIComponent(activeRegion)}`,
      ),
  });
  const vpcQ = useVPCOverview();
  const iamQ = useQuery({
    queryKey: ["iam"],
    queryFn: () => apiGet<{ instance_profiles?: Array<{ arn: string; name: string }> }>("/api/console/iam/overview"),
  });
  const kmsQ = useQuery({
    queryKey: ["kms-keys", activeRegion],
    queryFn: () =>
      apiGet<{ Keys?: Array<{ KeyId: string; KeyArn: string }> }>(
        `/api/console/kms/keys?region=${encodeURIComponent(activeRegion)}`,
      ),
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
  const eips = vpcQ.data?.elastic_ips ?? [];
  const profiles = iamQ.data?.instance_profiles ?? [];
  const kmsKeys = kmsQ.data?.Keys ?? [];
  const launchTemplates = ltQ.data ?? [];

  const lastDeepLinkRef = useRef<string | null>(null);
  const [busy, setBusy] = useState(false);

  // Launch Instance state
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

  // Confirm delete/terminate modals
  const [terminateModalInsts, setTerminateModalInsts] = useState<EC2Instance[] | null>(null);
  const [deleteVolsModal, setDeleteVolsModal] = useState<EBSVolume[] | null>(null);
  const [deleteSnapsModal, setDeleteSnapsModal] = useState<EBSSnapshot[] | null>(null);
  const [deleteKpsModal, setDeleteKpsModal] = useState<EC2KeyPair[] | null>(null);
  const [deregisterAmisModal, setDeregisterAmisModal] = useState<EC2Image[] | null>(null);

  // Modals: KeyPairs, AMI, ModifyInstance, ModifyVolume, CopySnapshot
  const [kpOpen, setKpOpen] = useState(false);
  const [kpName, setKpName] = useState("");
  const [kpType, setKpType] = useState("rsa");
  const [createdPem, setCreatedPem] = useState<{ name: string; material: string } | null>(null);
  const [modTypeModal, setModTypeModal] = useState<{ id: string; cur: string } | null>(null);
  const [modTypeVal, setModTypeVal] = useState("t3.small");
  const [modSgModal, setModSgModal] = useState<{ id: string; vpcId: string; sgs: string[] } | null>(null);
  const [modRoleModal, setModRoleModal] = useState<{ id: string; arn: string } | null>(null);
  const [consoleLogModal, setConsoleLogModal] = useState<{ id: string; output: string; timestamp: string; loading: boolean } | null>(null);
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

  // Column definitions
  const instanceCols = useMemo<AwsColumnDef<EC2Instance>[]>(
    () => [
      {
        id: "name",
        header: "Name",
        alwaysVisible: true,
        sortValue: (i) => i.tags?.Name || "",
        cell: (i) => i.tags?.Name || "—",
      },
      {
        id: "id",
        header: "Instance ID",
        sortValue: (i) => i.id,
        cell: (i) => (
          <AwsCopyableValue value={i.id} copyLabel={`instance ID ${i.id}`} onFollow={() => instCol.setSelectedItems([i])}>
            <ResourceLabel type="instance" name={<span className="aws-mono">{i.id}</span>} />
          </AwsCopyableValue>
        ),
      },
      {
        id: "state",
        header: "Instance state",
        sortValue: (i) => i.state,
        cell: (i) => <StatusIndicator type={ec2StateIndicatorType(i.state)}>{i.state}</StatusIndicator>,
      },
      {
        id: "type",
        header: "Instance type",
        sortValue: (i) => i.instance_type,
        cell: (i) => i.instance_type,
      },
      {
        id: "status_check",
        header: "Status check",
        sortValue: (i) => (i.state === "running" ? 2 : 0),
        cell: (i) =>
          i.state === "running" ? <StatusIndicator type="success">2/2 checks passed</StatusIndicator> : "—",
      },
      {
        id: "az",
        header: "Availability Zone",
        sortValue: (i) => i.availability_zone || "",
        cell: (i) => i.availability_zone || "—",
      },
      {
        id: "pub",
        header: "Public IPv4 / Ingress",
        sortValue: (i) => i.public_ip || "",
        cell: (i) =>
          i.public_ip ? (
            <AwsCopyableValue value={i.public_ip} copyLabel={`public IP ${i.public_ip}`}>
              <a
                href={`http://${i.public_ip.replaceAll(".", "-")}.ingress.localhost:8080`}
                target="_blank"
                rel="noreferrer"
                title={`Host ingress: http://${i.public_ip.replaceAll(".", "-")}.ingress.localhost:8080 (custom port: -p<PORT>.ingress.localhost:8080)`}
              >
                {i.public_ip}
              </a>
            </AwsCopyableValue>
          ) : (
            "—"
          ),
      },
      {
        id: "priv",
        header: "Private IPv4",
        sortValue: (i) => i.private_ip,
        cell: (i) => <AwsCopyableValue value={i.private_ip} copyLabel={`private IP ${i.private_ip}`} />,
      },
      {
        id: "vpc",
        header: "VPC ID",
        defaultVisible: false,
        sortValue: (i) => i.vpc_id || "",
        cell: (i) => <AwsCopyableValue value={i.vpc_id} copyLabel={`VPC ID ${i.vpc_id}`} />,
      },
      {
        id: "subnet",
        header: "Subnet ID",
        defaultVisible: false,
        sortValue: (i) => i.subnet_id,
        cell: (i) => <AwsCopyableValue value={i.subnet_id} copyLabel={`subnet ID ${i.subnet_id}`} />,
      },
      {
        id: "key",
        header: "Key name",
        defaultVisible: false,
        sortValue: (i) => i.key_name || "",
        cell: (i) => i.key_name || "—",
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [],
  );

  const volumeCols = useMemo<AwsColumnDef<EBSVolume>[]>(
    () => [
      {
        id: "id",
        header: "Volume ID",
        alwaysVisible: true,
        sortValue: (v) => v.id,
        cell: (v) => (
          <AwsCopyableValue value={v.id} copyLabel={`volume ID ${v.id}`}>
            <ResourceLabel type="volume" name={<span className="aws-mono">{v.id}</span>} />
          </AwsCopyableValue>
        ),
      },
      { id: "size", header: "Size (GiB)", sortValue: (v) => v.size_gb, cell: (v) => v.size_gb },
      { id: "type", header: "Type", sortValue: (v) => v.volume_type || "gp3", cell: (v) => v.volume_type || "gp3" },
      {
        id: "state",
        header: "Volume state",
        sortValue: (v) => v.state,
        cell: (v) => <StatusIndicator type={v.state === "in-use" ? "success" : "info"}>{v.state}</StatusIndicator>,
      },
      { id: "az", header: "Availability Zone", defaultVisible: false, sortValue: (v) => v.availability_zone || "", cell: (v) => v.availability_zone || "—" },
      {
        id: "enc",
        header: "Encryption",
        sortValue: (v) => (v.encrypted ? 1 : 0),
        cell: (v) => (v.encrypted ? `Encrypted (${v.kms_key_id || "default"})` : "Not encrypted"),
      },
      {
        id: "inst",
        header: "Attached instance",
        sortValue: (v) => v.instance_id || "",
        cell: (v) => (v.instance_id ? `${v.instance_id} (${v.device})` : "—"),
      },
    ],
    [],
  );

  const snapshotCols = useMemo<AwsColumnDef<EBSSnapshot>[]>(
    () => [
      {
        id: "id",
        header: "Snapshot ID",
        alwaysVisible: true,
        sortValue: (s) => s.id,
        cell: (s) => (
          <AwsCopyableValue value={s.id} copyLabel={`snapshot ID ${s.id}`}>
            <ResourceLabel type="snapshot" name={<span className="aws-mono">{s.id}</span>} />
          </AwsCopyableValue>
        ),
      },
      { id: "vol", header: "Volume ID", sortValue: (s) => s.volume_id, cell: (s) => <AwsCopyableValue value={s.volume_id} copyLabel={`volume ID ${s.volume_id}`} /> },
      { id: "size", header: "Size (GiB)", sortValue: (s) => s.size_gb, cell: (s) => s.size_gb },
      { id: "desc", header: "Description", defaultVisible: false, sortValue: (s) => s.description || "", cell: (s) => s.description || "—" },
      { id: "enc", header: "Encrypted", sortValue: (s) => (s.encrypted ? 1 : 0), cell: (s) => (s.encrypted ? "Yes" : "No") },
      { id: "state", header: "Status", sortValue: (s) => s.state, cell: (s) => <StatusIndicator type="success">{s.state}</StatusIndicator> },
    ],
    [],
  );

  const keyPairCols = useMemo<AwsColumnDef<EC2KeyPair>[]>(
    () => [
      {
        id: "name",
        header: "Name",
        alwaysVisible: true,
        sortValue: (k) => k.name,
        cell: (k) => <ResourceLabel type="key" name={k.name} />,
      },
      {
        id: "id",
        header: "Key pair ID",
        sortValue: (k) => k.id,
        cell: (k) => <AwsCopyableValue value={k.id} copyLabel={`key pair ID ${k.id}`} />,
      },
      { id: "type", header: "Type", sortValue: (k) => k.key_type, cell: (k) => k.key_type.toUpperCase() },
      { id: "fp", header: "Fingerprint", sortValue: (k) => k.fingerprint, cell: (k) => <AwsCopyableValue value={k.fingerprint} copyLabel="fingerprint" /> },
    ],
    [],
  );

  const amiCols = useMemo<AwsColumnDef<EC2Image>[]>(
    () => [
      {
        id: "id",
        header: "AMI ID",
        alwaysVisible: true,
        sortValue: (a) => a.id,
        cell: (a) => <AwsCopyableValue value={a.id} copyLabel={`AMI ID ${a.id}`} />,
      },
      { id: "name", header: "AMI name", sortValue: (a) => a.name, cell: (a) => a.name },
      { id: "owner", header: "Owner", sortValue: (a) => a.owner_id, cell: (a) => a.owner_id },
      { id: "arch", header: "Architecture", sortValue: (a) => a.architecture, cell: (a) => a.architecture },
      { id: "state", header: "Status", sortValue: (a) => a.state, cell: (a) => <StatusIndicator type="success">{a.state}</StatusIndicator> },
    ],
    [],
  );

  const instCol = useAwsCollection<EC2Instance>({
    items: instances,
    columnDefinitions: instanceCols,
    trackBy: "id",
    storageKey: "ec2.instances",
    selectionType: "multi",
    filteringProperties: INSTANCE_FILTERS,
    extractTags: (i) => i.tags,
    freeTextFilter: (i) =>
      `${i.id} ${i.tags?.Name || ""} ${i.instance_type} ${i.state} ${i.private_ip} ${i.public_ip || ""} ${i.vpc_id || ""} ${i.subnet_id}`,
    filteringPlaceholder: "Find instances",
    resetKey: `${activeRegion}-${view}`,
    loading: instQ.isLoading,
    emptyTitle: "No instances",
    emptySubtitle: `No EC2 instances in ${activeRegion}.`,
    emptyAction: (
      <Button variant="primary" onClick={() => navigate("ec2", "launch")}>
        Launch instances
      </Button>
    ),
    tableLabel: "Instances",
  });

  const volCol = useAwsCollection<EBSVolume>({
    items: volumes,
    columnDefinitions: volumeCols,
    trackBy: "id",
    storageKey: "ec2.volumes",
    selectionType: "multi",
    filteringProperties: VOLUME_FILTERS,
    freeTextFilter: (v) => `${v.id} ${v.state} ${v.instance_id || ""} ${v.device || ""} ${v.kms_key_id || ""}`,
    filteringPlaceholder: "Find volumes",
    resetKey: `${activeRegion}-${view}`,
    loading: volQ.isLoading,
    emptyTitle: "No volumes",
    emptySubtitle: "No EBS volumes yet.",
    emptyAction: (
      <Button variant="primary" onClick={() => { setVolAz(`${activeRegion}a`); setVolOpen(true); }}>
        Create volume
      </Button>
    ),
    tableLabel: "Volumes",
  });

  const snapCol = useAwsCollection<EBSSnapshot>({
    items: snapshots,
    columnDefinitions: snapshotCols,
    trackBy: "id",
    storageKey: "ec2.snapshots",
    selectionType: "multi",
    filteringProperties: SNAPSHOT_FILTERS,
    freeTextFilter: (s) => `${s.id} ${s.volume_id} ${s.description || ""} ${s.state}`,
    filteringPlaceholder: "Find snapshots",
    resetKey: `${activeRegion}-${view}`,
    loading: volQ.isLoading,
    emptyTitle: "No snapshots",
    emptySubtitle: "No EBS snapshots yet.",
    tableLabel: "Snapshots",
  });

  const kpCol = useAwsCollection<EC2KeyPair>({
    items: keyPairs,
    columnDefinitions: keyPairCols,
    trackBy: "id",
    storageKey: "ec2.key-pairs",
    selectionType: "multi",
    filteringProperties: KEYPAIR_FILTERS,
    extractTags: (k) => k.tags,
    freeTextFilter: (k) => `${k.id} ${k.name} ${k.key_type} ${k.fingerprint}`,
    filteringPlaceholder: "Find key pairs",
    resetKey: `${activeRegion}-${view}`,
    loading: instQ.isLoading,
    emptyTitle: "No key pairs",
    emptySubtitle: `No key pairs in ${activeRegion}.`,
    emptyAction: (
      <Button variant="primary" onClick={() => { setKpName(""); setKpType("rsa"); setKpOpen(true); }}>
        Create key pair
      </Button>
    ),
    tableLabel: "Key pairs",
  });

  const amiCol = useAwsCollection<EC2Image>({
    items: images,
    columnDefinitions: amiCols,
    trackBy: "id",
    storageKey: "ec2.amis",
    selectionType: "multi",
    filteringProperties: AMI_FILTERS,
    freeTextFilter: (a) => `${a.id} ${a.name} ${a.owner_id} ${a.architecture}`,
    filteringPlaceholder: "Find AMIs",
    resetKey: `${activeRegion}-${view}`,
    loading: instQ.isLoading,
    emptyTitle: "No AMIs",
    emptySubtitle: "No AMIs found.",
    tableLabel: "AMIs",
  });

  const selectedInstances = instCol.selectedItems;
  const selectedInst = selectedInstances.length === 1 ? selectedInstances[0] : undefined;
  const selectedVols = volCol.selectedItems;
  const selectedVol = selectedVols.length === 1 ? selectedVols[0] : undefined;
  const selectedSnaps = snapCol.selectedItems;
  const selectedSnap = selectedSnaps.length === 1 ? selectedSnaps[0] : undefined;
  const selectedKps = kpCol.selectedItems;
  const selectedAmis = amiCol.selectedItems;
  const selectedAmi = selectedAmis.length === 1 ? selectedAmis[0] : undefined;

  // Deep link handling
  useEffect(() => {
    const rid = route.resourceId;
    if (!rid) {
      lastDeepLinkRef.current = null;
      return;
    }
    const key = `${activeRegion}:${view}:${rid}`;
    if (lastDeepLinkRef.current === key) return;
    if (view === "instances") {
      const m = instances.find((i) => i.id === rid || i.tags?.Name === rid);
      if (m) { lastDeepLinkRef.current = key; instCol.setSelectedItems([m]); }
    } else if (view === "volumes") {
      const m = volumes.find((v) => v.id === rid);
      if (m) { lastDeepLinkRef.current = key; volCol.setSelectedItems([m]); }
    } else if (view === "snapshots") {
      const m = snapshots.find((s) => s.id === rid);
      if (m) { lastDeepLinkRef.current = key; snapCol.setSelectedItems([m]); }
    } else if (view === "key-pairs") {
      const m = keyPairs.find((k) => k.id === rid || k.name === rid);
      if (m) { lastDeepLinkRef.current = key; kpCol.setSelectedItems([m]); }
    } else if (view === "amis") {
      const m = images.find((a) => a.id === rid || a.name === rid);
      if (m) { lastDeepLinkRef.current = key; amiCol.setSelectedItems([m]); }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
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
    setTerminateModalInsts(null);
  }, [activeRegion]);

  useEffect(() => {
    if (view === "launch" && !launchVpc && vpcs[0]) {
      setLaunchVpc(vpcs[0].id);
      const firstSub = subnets.find((s) => s.vpc_id === vpcs[0].id);
      if (firstSub) setLaunchSub(firstSub.id);
    }
  }, [view, launchVpc, vpcs, subnets]);

  // SplitPanel for single selected instance (AWS 7-tab layout)
  useEffect(() => {
    if (view !== "instances") return;
    if (!selectedInst) {
      clearSplitPanel();
      return;
    }
    const inst = selectedInst;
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
                    { label: "Instance ID", value: <AwsCopyableValue value={inst.id} copyLabel="Instance ID" /> },
                    { label: "State", value: <StatusIndicator type={ec2StateIndicatorType(inst.state)}>{inst.state}</StatusIndicator> },
                    { label: "Instance type", value: inst.instance_type },
                    {
                      label: "Public IPv4 (simulated RFC 5737)",
                      value: inst.public_ip ? <AwsCopyableValue value={inst.public_ip} copyLabel="Public IP" /> : "—",
                    },
                    {
                      label: "Host Ingress URL",
                      value: inst.public_ip ? (
                        <AwsCopyableValue
                          value={`http://${inst.public_ip.replaceAll(".", "-")}.ingress.localhost:8080`}
                          copyLabel="Host Ingress URL"
                        >
                          <a href={`http://${inst.public_ip.replaceAll(".", "-")}.ingress.localhost:8080`} target="_blank" rel="noreferrer">
                            {`http://${inst.public_ip.replaceAll(".", "-")}.ingress.localhost:8080`}
                          </a>
                        </AwsCopyableValue>
                      ) : "—",
                    },
                    { label: "Private IP", value: <AwsCopyableValue value={inst.private_ip} copyLabel="Private IP" /> },
                    { label: "AMI", value: <AwsCopyableValue value={inst.image_id} copyLabel="AMI ID" /> },
                    { label: "Key pair", value: <span className="aws-mono">{inst.key_name || "—"}</span> },
                    { label: "IMDSv2 (HttpTokens)", value: inst.http_tokens || "required" },
                    { label: "IAM Role / Profile", value: <AwsCopyableValue value={inst.iam_instance_profile_arn} copyLabel="IAM profile ARN" /> },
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
                  <SpaceBetween direction="horizontal" size="xs">
                    {(inst.security_group_ids || []).length === 0 ? (
                      <Box color="text-body-secondary">None</Box>
                    ) : (
                      (inst.security_group_ids || []).map((sgId) => (
                        <Link key={sgId} onFollow={() => navigate("ec2", "security-groups", sgId)}>
                          {sgId}
                        </Link>
                      ))
                    )}
                  </SpaceBetween>
                  <Box>
                    IAM instance profile: <AwsCopyableValue value={inst.iam_instance_profile_arn} copyLabel="IAM profile ARN" />
                  </Box>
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
                    { label: "VPC ID", value: <AwsCopyableValue value={inst.vpc_id} copyLabel="VPC ID" /> },
                    { label: "Subnet ID", value: <AwsCopyableValue value={inst.subnet_id} copyLabel="Subnet ID" /> },
                    { label: "Availability Zone", value: inst.availability_zone || "—" },
                    { label: "Private IPv4 address", value: <AwsCopyableValue value={inst.private_ip} copyLabel="Private IP" /> },
                    { label: "Public IPv4 address", value: <AwsCopyableValue value={inst.public_ip} copyLabel="Private/Public IP" /> },
                    {
                      label: "Local ingress (use -p<PORT> for custom ports)",
                      value: inst.public_ip ? (
                        <AwsCopyableValue value={`http://${inst.public_ip.replaceAll(".", "-")}.ingress.localhost:8080`} copyLabel="Local ingress URL" />
                      ) : "—",
                    },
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
                    { id: "id", header: "Volume ID", cell: (v) => <AwsCopyableValue value={v.id} copyLabel="Volume ID" /> },
                    { id: "dev", header: "Device", cell: (v) => v.device || "—" },
                    { id: "sz", header: "Size", cell: (v) => `${v.size_gb} GiB` },
                    { id: "type", header: "Type", cell: (v) => v.volume_type || "gp3" },
                    { id: "enc", header: "Encrypted", cell: (v) => (v.encrypted ? "Yes" : "No") },
                  ]}
                  empty={<Box textAlign="center">No extra EBS volumes attached.</Box>}
                />
              ),
            },
            {
              id: "status-checks",
              label: "Status checks",
              content: (
                <KeyValuePairs
                  columns={2}
                  items={[
                    {
                      label: "System status checks",
                      value:
                        inst.state === "running" ? (
                          <StatusIndicator type="success">2/2 checks passed</StatusIndicator>
                        ) : (
                          <StatusIndicator type="stopped">Instance not running</StatusIndicator>
                        ),
                    },
                    {
                      label: "Instance status checks",
                      value:
                        inst.state === "running" ? (
                          <StatusIndicator type="success">Passed</StatusIndicator>
                        ) : (
                          <StatusIndicator type="stopped">Not applicable</StatusIndicator>
                        ),
                    },
                  ]}
                />
              ),
            },
            {
              id: "monitoring",
              label: "Monitoring",
              content: (
                <SpaceBetween size="s">
                  <Box color="text-body-secondary">
                    CPU, network, and disk telemetry are streamed in CloudWatch Metrics for namespace{" "}
                    <span className="aws-mono">AWS/EC2</span>.
                  </Box>
                  <Button onClick={() => navigate("cloudwatch", "metrics")}>
                    Open CloudWatch metrics
                  </Button>
                </SpaceBetween>
              ),
            },
            {
              id: "tags",
              label: `Tags (${Object.keys(inst.tags || {}).length})`,
              content: (
                <AwsTagsTable
                  tags={inst.tags}
                  actions={
                    <Button
                      onClick={() => {
                        setTagKey("Name");
                        setTagVal(inst.tags?.Name || "");
                        setTagModal({ id: inst.id });
                      }}
                    >
                      Manage / Add tag
                    </Button>
                  }
                />
              ),
            },
          ]}
        />
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedInst, view, volQ.data]);

  if (view === "security-groups") return <SecurityGroupsPanel />;
  if (view === "eips") return <ElasticIPsPanel />;
  if (view === "load-balancers" || view === "target-groups") {
    return <LoadBalancersPage manifest={manifest} embeddedView={view} />;
  }

  if (view === "launch") {
    return (
      <>
        <Ec2ContentTypeMarker type="form" />
        <Ec2LaunchInstanceView
          activeRegion={activeRegion}
          busy={busy}
          iamError={iamQ.isError}
          images={images}
          launchTemplates={launchTemplates}
          keyPairs={keyPairs}
          vpcs={vpcs}
          subnets={subnets}
          securityGroups={sgs}
          profiles={profiles}
          instanceTypes={EC2_INSTANCE_TYPES}
          instName={instName}
          setInstName={setInstName}
          launchTemplateId={launchTemplateId}
          setLaunchTemplateId={setLaunchTemplateId}
          ami={ami}
          setAmi={setAmi}
          instType={instType}
          setInstType={setInstType}
          launchCount={launchCount}
          setLaunchCount={setLaunchCount}
          launchVpc={launchVpc}
          setLaunchVpc={setLaunchVpc}
          launchSub={launchSub}
          setLaunchSub={setLaunchSub}
          launchPubIp={launchPubIp}
          setLaunchPubIp={setLaunchPubIp}
          launchSgs={launchSgs}
          setLaunchSgs={setLaunchSgs}
          rootVolSize={rootVolSize}
          setRootVolSize={setRootVolSize}
          rootVolType={rootVolType}
          setRootVolType={setRootVolType}
          rootVolEncrypted={rootVolEncrypted}
          setRootVolEncrypted={setRootVolEncrypted}
          launchProfile={launchProfile}
          setLaunchProfile={setLaunchProfile}
          launchKeyName={launchKeyName}
          setLaunchKeyName={setLaunchKeyName}
          launchHttpTokens={launchHttpTokens}
          setLaunchHttpTokens={setLaunchHttpTokens}
          launchUserData={launchUserData}
          setLaunchUserData={setLaunchUserData}
          onCancel={() => navigate("ec2", "instances")}
          onLaunch={(extraTags: AwsTagItem[]) => {
            void run("Launched EC2 instance", async () => {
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
              launchSgs.forEach((id, idx) => {
                params[`SecurityGroupId.${idx + 1}`] = id;
              });
              if (launchProfile) params["IamInstanceProfile.Arn"] = launchProfile;
              if (launchKeyName) params.KeyName = launchKeyName;
              if (launchUserData.trim()) params.UserData = utf8ToBase64(launchUserData);
              const xml = await awsQuery("ec2", "RunInstances", params, activeRegion);
              const newId = extractXmlFirst(xml, "instanceId");
              const tagParams: Record<string, string> = {};
              let tagIdx = 1;
              if (instName.trim()) {
                tagParams["ResourceId.1"] = newId;
                tagParams[`Tag.${tagIdx}.Key`] = "Name";
                tagParams[`Tag.${tagIdx}.Value`] = instName.trim();
                tagIdx += 1;
              }
              for (const t of extraTags) {
                const k = t.key.trim();
                if (!k) continue;
                tagParams["ResourceId.1"] = newId;
                tagParams[`Tag.${tagIdx}.Key`] = k;
                tagParams[`Tag.${tagIdx}.Value`] = t.value;
                tagIdx += 1;
              }
              if (newId && tagIdx > 1) {
                await awsQuery("ec2", "CreateTags", tagParams, activeRegion);
              }
              navigate("ec2", "instances");
            });
          }}
        />
      </>
    );
  }

  const bulkInstanceParams = (list: EC2Instance[]): Record<string, string> => {
    const out: Record<string, string> = {};
    list.forEach((inst, idx) => {
      out[`InstanceId.${idx + 1}`] = inst.id;
    });
    return out;
  };

  return (
    <SpaceBetween size="l">
      <Ec2ContentTypeMarker type={view === "dashboard" ? "default" : "table"} />
      <AccessDeniedAlert error={instQ.error} errors={instQ.data?.errors} />
      <AccessDeniedAlert error={volQ.error} errors={volQ.data?.errors} />

      {view === "dashboard" && (
        <>
          <Header
            variant="h1"
            info={<AwsInfoLink service="ec2" view="dashboard" />}
            actions={
              <Button variant="primary" onClick={() => navigate("ec2", "launch")}>
                Launch instance
              </Button>
            }
          >
            <span className="aws-page-title-wrap">
              <ServiceIcon id="ec2" size="md" />
              <span>EC2 Dashboard</span>
            </span>
          </Header>
          <Container header={<Header variant="h2">Resources ({activeRegion})</Header>}>
            <ColumnLayout columns={4} variant="text-grid">
              <div>
                <Box variant="awsui-key-label">Instances (running)</Box>
                <Link fontSize="heading-xl" onFollow={() => navigate("ec2", "instances")}>
                  {instances.filter((i) => i.state === "running").length}
                </Link>
              </div>
              <div>
                <Box variant="awsui-key-label">Instances (total)</Box>
                <Link fontSize="heading-xl" onFollow={() => navigate("ec2", "instances")}>
                  {instances.length}
                </Link>
              </div>
              <div>
                <Box variant="awsui-key-label">Volumes</Box>
                <Link fontSize="heading-xl" onFollow={() => navigate("ec2", "volumes")}>
                  {volumes.length}
                </Link>
              </div>
              <div>
                <Box variant="awsui-key-label">Snapshots</Box>
                <Link fontSize="heading-xl" onFollow={() => navigate("ec2", "snapshots")}>
                  {snapshots.length}
                </Link>
              </div>
              <div>
                <Box variant="awsui-key-label">Security groups</Box>
                <Link fontSize="heading-xl" onFollow={() => navigate("ec2", "security-groups")}>
                  {sgs.length}
                </Link>
              </div>
              <div>
                <Box variant="awsui-key-label">Key pairs</Box>
                <Link fontSize="heading-xl" onFollow={() => navigate("ec2", "key-pairs")}>
                  {keyPairs.length}
                </Link>
              </div>
              <div>
                <Box variant="awsui-key-label">AMIs</Box>
                <Link fontSize="heading-xl" onFollow={() => navigate("ec2", "amis")}>
                  {images.length}
                </Link>
              </div>
              <div>
                <Box variant="awsui-key-label">Elastic IPs</Box>
                <Link fontSize="heading-xl" onFollow={() => navigate("ec2", "eips")}>
                  {eips.length}
                </Link>
              </div>
            </ColumnLayout>
          </Container>
        </>
      )}

      {view === "instances" && (
        <Table
          {...instCol.tableProps}
          header={
            <Header
              variant="awsui-h1-sticky"
              counter={instCol.headerCounter}
              info={<AwsInfoLink service="ec2" view="instances" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh instances" onClick={() => instQ.refetch()} />
                  <Button
                    disabled={!selectedInst || selectedInst.state !== "running"}
                    onClick={() => selectedInst && onConnect(selectedInst.id)}
                  >
                    Connect
                  </Button>
                  <ButtonDropdown
                    disabled={selectedInstances.length === 0}
                    onItemClick={({ detail }) => {
                      if (selectedInstances.length === 0) return;
                      const params = bulkInstanceParams(selectedInstances);
                      if (detail.id === "start") {
                        void run("Started instance(s)", () => awsQuery("ec2", "StartInstances", params, activeRegion));
                      }
                      if (detail.id === "stop") {
                        void run("Stopped instance(s)", () => awsQuery("ec2", "StopInstances", params, activeRegion));
                      }
                      if (detail.id === "reboot") {
                        void run("Rebooted instance(s)", () => awsQuery("ec2", "RebootInstances", params, activeRegion));
                      }
                      if (detail.id === "terminate") {
                        setTerminateModalInsts([...selectedInstances]);
                      }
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
                  <ButtonDropdown
                    disabled={!selectedInst}
                    onItemClick={({ detail }) => {
                      if (!selectedInst) return;
                      if (detail.id === "sg") {
                        setModSgModal({
                          id: selectedInst.id,
                          vpcId: selectedInst.vpc_id || "",
                          sgs: [...(selectedInst.security_group_ids || [])],
                        });
                      }
                      if (detail.id === "iam") {
                        setModRoleModal({
                          id: selectedInst.id,
                          arn: selectedInst.iam_instance_profile_arn || "",
                        });
                      }
                      if (detail.id === "type") {
                        setModTypeVal(selectedInst.instance_type);
                        setModTypeModal({ id: selectedInst.id, cur: selectedInst.instance_type });
                      }
                      if (detail.id === "tags") {
                        setTagKey("Name");
                        setTagVal(selectedInst.tags?.Name || "");
                        setTagModal({ id: selectedInst.id });
                      }
                      if (detail.id === "ami") {
                        setAmiName(`${selectedInst.tags?.Name || selectedInst.id}-ami`);
                        setCreateAmiModal({ id: selectedInst.id });
                      }
                      if (detail.id === "console-log") {
                        const targetId = selectedInst.id;
                        setConsoleLogModal({ id: targetId, output: "", timestamp: "", loading: true });
                        void awsQuery("ec2", "GetConsoleOutput", { InstanceId: targetId }, activeRegion)
                          .then((xml) => {
                            const b64 = extractXmlFirst(xml, "output") || "";
                            const ts = extractXmlFirst(xml, "timestamp") || "";
                            let decoded = "";
                            try {
                              decoded = b64 ? atob(b64) : "(no output)";
                            } catch {
                              decoded = b64;
                            }
                            setConsoleLogModal({ id: targetId, output: decoded, timestamp: ts, loading: false });
                          })
                          .catch((e) => {
                            setConsoleLogModal({ id: targetId, output: String(e), timestamp: "", loading: false });
                          });
                      }
                      if (detail.id === "toggle-term-prot") {
                        const targetId = selectedInst.id;
                        void run("Updated termination protection", async () => {
                          const attrXml = await awsQuery("ec2", "DescribeInstanceAttribute", { InstanceId: targetId, Attribute: "disableApiTermination" }, activeRegion);
                          const isProtected = (extractXmlFirst(attrXml, "value") || "").toLowerCase() === "true";
                          await awsQuery("ec2", "ModifyInstanceAttribute", { InstanceId: targetId, "DisableApiTermination.Value": String(!isProtected) }, activeRegion);
                        });
                      }
                    }}
                    items={[
                      {
                        text: "Security",
                        items: [
                          { id: "sg", text: "Change security groups" },
                          { id: "iam", text: "Modify IAM role" },
                        ],
                      },
                      {
                        text: "Instance settings",
                        items: [
                          { id: "type", text: "Change instance type" },
                          { id: "toggle-term-prot", text: "Toggle termination protection" },
                          { id: "tags", text: "Manage tags" },
                        ],
                      },
                      {
                        text: "Monitor and troubleshoot",
                        items: [{ id: "console-log", text: "Get system log" }],
                      },
                      {
                        text: "Image and templates",
                        items: [{ id: "ami", text: "Create image" }],
                      },
                    ]}
                  >
                    Actions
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
        />
      )}

      {view === "volumes" && (
        <Table
          {...volCol.tableProps}
          header={
            <Header
              variant="awsui-h1-sticky"
              counter={volCol.headerCounter}
              info={<AwsInfoLink service="ec2" view="volumes" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh volumes" onClick={() => volQ.refetch()} />
                  <Button
                    disabled={!selectedVol}
                    onClick={() => {
                      if (!selectedVol) return;
                      setModVolModal({
                        id: selectedVol.id,
                        size: selectedVol.size_gb,
                        type: selectedVol.volume_type || "gp3",
                        iops: selectedVol.iops || 3000,
                      });
                    }}
                  >
                    Modify volume
                  </Button>
                  <ButtonDropdown
                    disabled={selectedVols.length === 0}
                    onItemClick={({ detail }) => {
                      if (detail.id === "attach" && selectedVol) {
                        setAttachInst(instances[0]?.id || "");
                        setAttachModal({ volId: selectedVol.id });
                      }
                      if (detail.id === "detach" && selectedVol) {
                        void run("Detached volume", () => awsQuery("ec2", "DetachVolume", { VolumeId: selectedVol.id }));
                      }
                      if (detail.id === "snapshot" && selectedVol) {
                        void run("Created snapshot", () =>
                          awsQuery("ec2", "CreateSnapshot", {
                            VolumeId: selectedVol.id,
                            Description: `Snapshot of ${selectedVol.id}`,
                          }),
                        );
                      }
                      if (detail.id === "delete") {
                        setDeleteVolsModal([...selectedVols]);
                      }
                    }}
                    items={[
                      { id: "attach", text: "Attach volume", disabled: !selectedVol },
                      { id: "detach", text: "Detach volume", disabled: !selectedVol },
                      { id: "snapshot", text: "Create snapshot", disabled: !selectedVol },
                      { id: "delete", text: "Delete volume" },
                    ]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => { setVolAz(`${activeRegion}a`); setVolOpen(true); }}>
                    Create volume
                  </Button>
                </SpaceBetween>
              }
            >
              Volumes
            </Header>
          }
        />
      )}

      {view === "snapshots" && (
        <Table
          {...snapCol.tableProps}
          header={
            <Header
              variant="awsui-h1-sticky"
              counter={snapCol.headerCounter}
              info={<AwsInfoLink service="ec2" view="snapshots" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh snapshots" onClick={() => volQ.refetch()} />
                  <ButtonDropdown
                    disabled={selectedSnaps.length === 0}
                    onItemClick={({ detail }) => {
                      if (detail.id === "copy" && selectedSnap) {
                        setCopySnapModal({ id: selectedSnap.id, desc: `Copy of ${selectedSnap.id}` });
                      }
                      if (detail.id === "delete") {
                        setDeleteSnapsModal([...selectedSnaps]);
                      }
                    }}
                    items={[
                      { id: "copy", text: "Copy snapshot", disabled: !selectedSnap },
                      { id: "delete", text: "Delete snapshot" },
                    ]}
                  >
                    Actions
                  </ButtonDropdown>
                </SpaceBetween>
              }
            >
              Snapshots
            </Header>
          }
        />
      )}

      {view === "key-pairs" && (
        <Table
          {...kpCol.tableProps}
          header={
            <Header
              variant="awsui-h1-sticky"
              counter={kpCol.headerCounter}
              info={<AwsInfoLink service="ec2" view="key-pairs" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh key pairs" onClick={() => instQ.refetch()} />
                  <Button
                    disabled={selectedKps.length === 0}
                    onClick={() => setDeleteKpsModal([...selectedKps])}
                  >
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => { setKpName(""); setKpType("rsa"); setKpOpen(true); }}>
                    Create key pair
                  </Button>
                </SpaceBetween>
              }
            >
              Key pairs
            </Header>
          }
        />
      )}

      {view === "amis" && (
        <Table
          {...amiCol.tableProps}
          header={
            <Header
              variant="awsui-h1-sticky"
              counter={amiCol.headerCounter}
              info={<AwsInfoLink service="ec2" view="amis" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh AMIs" onClick={() => instQ.refetch()} />
                  <Button
                    disabled={selectedAmis.length === 0 || selectedAmis.some((a) => a.built_in)}
                    onClick={() => setDeregisterAmisModal([...selectedAmis])}
                  >
                    Deregister AMI
                  </Button>
                  <Button
                    variant="primary"
                    disabled={!selectedAmi}
                    onClick={() => {
                      if (selectedAmi) {
                        setAmi(selectedAmi.id);
                        navigate("ec2", "launch");
                      }
                    }}
                  >
                    Launch instance from AMI
                  </Button>
                </SpaceBetween>
              }
            >
              AMIs
            </Header>
          }
        />
      )}

      {/* Confirm Delete Modals */}
      <AwsConfirmDeleteModal
        visible={deleteVolsModal !== null}
        title="Delete volumes"
        resourceType="volume"
        resourceNames={(deleteVolsModal ?? []).map((v) => v.id)}
        loading={busy}
        onDismiss={() => setDeleteVolsModal(null)}
        onConfirm={() => {
          const list = deleteVolsModal ?? [];
          void run("Deleted volume(s)", async () => {
            for (const v of list) {
              await awsQuery("ec2", "DeleteVolume", { VolumeId: v.id }, activeRegion);
            }
            setDeleteVolsModal(null);
          });
        }}
      />
      <AwsConfirmDeleteModal
        visible={deleteSnapsModal !== null}
        title="Delete snapshots"
        resourceType="snapshot"
        resourceNames={(deleteSnapsModal ?? []).map((s) => s.id)}
        loading={busy}
        onDismiss={() => setDeleteSnapsModal(null)}
        onConfirm={() => {
          const list = deleteSnapsModal ?? [];
          void run("Deleted snapshot(s)", async () => {
            for (const s of list) {
              await awsQuery("ec2", "DeleteSnapshot", { SnapshotId: s.id }, activeRegion);
            }
            setDeleteSnapsModal(null);
          });
        }}
      />
      <AwsConfirmDeleteModal
        visible={deleteKpsModal !== null}
        title="Delete key pairs"
        resourceType="key pair"
        resourceNames={(deleteKpsModal ?? []).map((k) => `${k.name} (${k.id})`)}
        loading={busy}
        onDismiss={() => setDeleteKpsModal(null)}
        onConfirm={() => {
          const list = deleteKpsModal ?? [];
          void run("Deleted key pair(s)", async () => {
            for (const k of list) {
              await awsQuery("ec2", "DeleteKeyPair", { KeyPairId: k.id }, activeRegion);
            }
            setDeleteKpsModal(null);
          });
        }}
      />
      <AwsConfirmDeleteModal
        visible={deregisterAmisModal !== null}
        title="Deregister AMIs"
        resourceType="AMI"
        resourceNames={(deregisterAmisModal ?? []).map((a) => `${a.name} (${a.id})`)}
        confirmLabel="Deregister"
        loading={busy}
        onDismiss={() => setDeregisterAmisModal(null)}
        onConfirm={() => {
          const list = deregisterAmisModal ?? [];
          void run("Deregistered AMI(s)", async () => {
            for (const a of list) {
              await awsQuery("ec2", "DeregisterImage", { ImageId: a.id }, activeRegion);
            }
            setDeregisterAmisModal(null);
          });
        }}
      />

      {/* Tag Modal */}
      <Modal
        visible={tagModal !== null}
        onDismiss={() => setTagModal(null)}
        header={`Tag ${tagModal?.id}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setTagModal(null)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  tagModal &&
                  run("Saved tag", async () => {
                    await awsQuery("ec2", "CreateTags", {
                      "ResourceId.1": tagModal.id,
                      "Tag.1.Key": tagKey.trim(),
                      "Tag.1.Value": tagVal,
                    });
                    setTagModal(null);
                  })
                }
              >
                Save tag
              </Button>
            </SpaceBetween>
          </Box>
        }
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
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setVolOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  run("Created EBS volume", async () => {
                    await awsQuery("ec2", "CreateVolume", {
                      AvailabilityZone: volAz,
                      Size: volSize,
                      Encrypted: volEnc,
                      KmsKeyId: volEnc ? volKms : undefined,
                    });
                    setVolOpen(false);
                  })
                }
              >
                Create volume
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Size (GiB)"><Input value={volSize} onChange={({ detail }) => setVolSize(detail.value)} /></FormField>
          <FormField label="Availability Zone"><Input value={volAz} onChange={({ detail }) => setVolAz(detail.value)} /></FormField>
          <Checkbox checked={volEnc} onChange={({ detail }) => setVolEnc(detail.checked)}>Encrypt this volume</Checkbox>
          {volEnc && (
            <FormField label="KMS Key">
              <Select
                selectedOption={volKms ? { value: volKms, label: volKms } : null}
                onChange={({ detail }) => setVolKms(detail.selectedOption.value || "")}
                options={kmsKeys.map((k) => ({ value: k.KeyArn, label: k.KeyId }))}
              />
            </FormField>
          )}
        </SpaceBetween>
      </Modal>

      {/* Attach Volume Modal */}
      <Modal
        visible={attachModal !== null}
        onDismiss={() => setAttachModal(null)}
        header={`Attach ${attachModal?.volId}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setAttachModal(null)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  attachModal &&
                  run("Attached volume", async () => {
                    await awsQuery("ec2", "AttachVolume", {
                      VolumeId: attachModal.volId,
                      InstanceId: attachInst,
                      Device: attachDev,
                    });
                    setAttachModal(null);
                  })
                }
              >
                Attach
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Instance">
            <Select
              selectedOption={attachInst ? { value: attachInst, label: attachInst } : null}
              onChange={({ detail }) => setAttachInst(detail.selectedOption.value || "")}
              options={instances.map((i) => ({ value: i.id, label: `${i.id} (${i.state})` }))}
            />
          </FormField>
          <FormField label="Device name"><Input value={attachDev} onChange={({ detail }) => setAttachDev(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>

      {/* Key Pair Create & One-Time PEM Modal */}
      <Modal
        visible={kpOpen}
        onDismiss={() => setKpOpen(false)}
        header="Create key pair"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setKpOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!kpName.trim()}
                onClick={() =>
                  run("Created key pair", async () => {
                    const xml = await awsQuery("ec2", "CreateKeyPair", { KeyName: kpName.trim(), KeyType: kpType }, activeRegion);
                    const mat = extractXmlFirst(xml, "keyMaterial");
                    if (mat) {
                      setCreatedPem({ name: kpName.trim(), material: mat });
                      const blob = new Blob([mat], { type: "application/x-pem-file" });
                      const u = URL.createObjectURL(blob);
                      const a = document.createElement("a");
                      a.href = u;
                      a.download = `${kpName.trim()}.pem`;
                      a.click();
                      setTimeout(() => URL.revokeObjectURL(u), 1000);
                    }
                    setKpOpen(false);
                  })
                }
              >
                Create key pair
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Name"><Input value={kpName} onChange={({ detail }) => setKpName(detail.value)} placeholder="my-ssh-key" /></FormField>
          <FormField label="Key pair type">
            <Select
              selectedOption={{ value: kpType, label: kpType.toUpperCase() }}
              onChange={({ detail }) => setKpType(detail.selectedOption.value || "rsa")}
              options={[{ value: "rsa", label: "RSA (2048-bit)" }, { value: "ed25519", label: "ED25519" }]}
            />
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
      <Modal
        visible={modTypeModal !== null}
        onDismiss={() => setModTypeModal(null)}
        header={`Change instance type: ${modTypeModal?.id}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setModTypeModal(null)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  modTypeModal &&
                  run("Changed instance type", async () => {
                    await awsQuery("ec2", "ModifyInstanceAttribute", {
                      InstanceId: modTypeModal.id,
                      "InstanceType.Value": modTypeVal,
                    }, activeRegion);
                    setModTypeModal(null);
                  })
                }
              >
                Apply
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="New instance type (instance must be stopped)">
          <Select
            selectedOption={{ value: modTypeVal, label: modTypeVal }}
            onChange={({ detail }) => setModTypeVal(detail.selectedOption.value || "t3.small")}
            options={EC2_INSTANCE_TYPES}
          />
        </FormField>
      </Modal>

      <Modal
        visible={modSgModal !== null}
        onDismiss={() => setModSgModal(null)}
        header={`Change security groups: ${modSgModal?.id}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setModSgModal(null)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  modSgModal &&
                  run("Updated security groups", async () => {
                    const params: Record<string, string> = { InstanceId: modSgModal.id };
                    modSgModal.sgs.forEach((id, i) => {
                      params[`GroupId.${i + 1}`] = id;
                    });
                    await awsQuery("ec2", "ModifyInstanceAttribute", params, activeRegion);
                    setModSgModal(null);
                  })
                }
              >
                Save
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <Multiselect
          selectedOptions={(modSgModal?.sgs || []).map((id) => ({ value: id, label: id }))}
          onChange={({ detail }) =>
            setModSgModal((m) => (m ? { ...m, sgs: detail.selectedOptions.map((o) => o.value || "") } : null))
          }
          options={sgs
            .filter((g) => !modSgModal?.vpcId || g.vpc_id === modSgModal.vpcId)
            .map((g) => ({ value: g.id, label: `${g.name} (${g.id})` }))}
        />
      </Modal>

      <Modal
        visible={modRoleModal !== null}
        onDismiss={() => setModRoleModal(null)}
        header={`Modify IAM role: ${modRoleModal?.id}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setModRoleModal(null)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  modRoleModal &&
                  run("Updated IAM role", async () => {
                    if (modRoleModal.arn) {
                      await awsQuery("ec2", "AssociateIamInstanceProfile", {
                        InstanceId: modRoleModal.id,
                        "IamInstanceProfile.Arn": modRoleModal.arn,
                      }, activeRegion);
                    } else {
                      await awsQuery("ec2", "DisassociateIamInstanceProfile", {
                        InstanceId: modRoleModal.id,
                      }, activeRegion);
                    }
                    setModRoleModal(null);
                  })
                }
              >
                Update IAM role
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <Select
          selectedOption={modRoleModal?.arn ? { value: modRoleModal.arn, label: modRoleModal.arn } : { value: "", label: "No IAM role" }}
          onChange={({ detail }) => setModRoleModal((m) => (m ? { ...m, arn: detail.selectedOption.value || "" } : null))}
          options={[{ value: "", label: "No IAM role" }, ...profiles.map((p) => ({ value: p.arn, label: `${p.name} (${p.arn})` }))]}
        />
      </Modal>

      <Modal
        visible={createAmiModal !== null}
        onDismiss={() => setCreateAmiModal(null)}
        header={`Create image (AMI) from ${createAmiModal?.id}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCreateAmiModal(null)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  createAmiModal &&
                  run("Created AMI", async () => {
                    await awsQuery("ec2", "CreateImage", { InstanceId: createAmiModal.id, Name: amiName.trim() }, activeRegion);
                    setCreateAmiModal(null);
                  })
                }
              >
                Create image
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="Image name"><Input value={amiName} onChange={({ detail }) => setAmiName(detail.value)} /></FormField>
      </Modal>

      <Modal
        visible={modVolModal !== null}
        onDismiss={() => setModVolModal(null)}
        header={`Modify volume: ${modVolModal?.id}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setModVolModal(null)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!modVolModal || !Number.isFinite(modVolModal.size) || modVolModal.size <= 0}
                onClick={() =>
                  modVolModal &&
                  run("Modified volume", async () => {
                    const params: Record<string, string> = {
                      VolumeId: modVolModal.id,
                      Size: String(modVolModal.size),
                      VolumeType: modVolModal.type,
                    };
                    if (modVolModal.type !== "gp2" && Number.isFinite(modVolModal.iops) && modVolModal.iops > 0) {
                      params.Iops = String(modVolModal.iops);
                    }
                    await awsQuery("ec2", "ModifyVolume", params, activeRegion);
                    setModVolModal(null);
                  })
                }
              >
                Modify
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        {modVolModal && (
          <SpaceBetween size="m">
            <FormField label="Size (GiB — cannot shrink)">
              <Input type="number" value={String(modVolModal.size)} onChange={({ detail }) => setModVolModal((v) => (v ? { ...v, size: Number(detail.value) } : null))} />
            </FormField>
            <FormField label="Volume type">
              <Select
                selectedOption={{ value: modVolModal.type, label: modVolModal.type }}
                onChange={({ detail }) => setModVolModal((v) => (v ? { ...v, type: detail.selectedOption.value || "gp3" } : null))}
                options={[{ value: "gp3", label: "gp3" }, { value: "gp2", label: "gp2" }, { value: "io2", label: "io2" }]}
              />
            </FormField>
            <FormField label="IOPS">
              <Input type="number" value={String(modVolModal.iops)} onChange={({ detail }) => setModVolModal((v) => (v ? { ...v, iops: Number(detail.value) } : null))} />
            </FormField>
          </SpaceBetween>
        )}
      </Modal>

      <Modal
        visible={copySnapModal !== null}
        onDismiss={() => setCopySnapModal(null)}
        header={`Copy snapshot: ${copySnapModal?.id}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCopySnapModal(null)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  copySnapModal &&
                  run("Copied snapshot", async () => {
                    await awsQuery("ec2", "CopySnapshot", {
                      SourceSnapshotId: copySnapModal.id,
                      Description: copySnapModal.desc,
                    }, activeRegion);
                    setCopySnapModal(null);
                  })
                }
              >
                Copy
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="Description">
          <Input value={copySnapModal?.desc || ""} onChange={({ detail }) => setCopySnapModal((c) => (c ? { ...c, desc: detail.value } : null))} />
        </FormField>
      </Modal>

      <Modal
        visible={terminateModalInsts !== null}
        onDismiss={() => setTerminateModalInsts(null)}
        header={terminateModalInsts && terminateModalInsts.length > 1 ? "Terminate instances?" : "Terminate instance?"}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setTerminateModalInsts(null)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() => {
                  const list = terminateModalInsts ?? [];
                  if (list.length === 0) return;
                  void run("Terminated instance(s)", async () => {
                    await awsQuery("ec2", "TerminateInstances", bulkInstanceParams(list), activeRegion);
                    setTerminateModalInsts(null);
                  });
                }}
              >
                Terminate
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="s">
          <Box>
            Are you sure you want to terminate{" "}
            {terminateModalInsts && terminateModalInsts.length === 1 ? "instance" : `${terminateModalInsts?.length ?? 0} instances`}{" "}
            <span className="aws-mono">{(terminateModalInsts ?? []).map((i) => i.id).join(", ")}</span>?
          </Box>
          <Box color="text-status-warning">
            Terminating an instance is irreversible. Any attached EBS volumes configured with delete on termination will also be removed.
          </Box>
        </SpaceBetween>
      </Modal>
      <Modal
        visible={consoleLogModal !== null}
        onDismiss={() => setConsoleLogModal(null)}
        header={`System log — ${consoleLogModal?.id ?? ""}`}
        size="large"
        footer={
          <Box float="right">
            <Button onClick={() => setConsoleLogModal(null)}>Close</Button>
          </Box>
        }
      >
        <SpaceBetween size="s">
          {consoleLogModal?.timestamp && (
            <Box variant="small" color="text-body-secondary">Captured at {consoleLogModal.timestamp}</Box>
          )}
          <pre
            className="aws-mono"
            style={{
              maxHeight: 420,
              overflow: "auto",
              background: "#0f1b2a",
              color: "#e9ebed",
              padding: 12,
              borderRadius: 6,
              whiteSpace: "pre-wrap",
              margin: 0,
            }}
          >
            {consoleLogModal?.loading ? "Loading console output…" : consoleLogModal?.output || "(empty)"}
          </pre>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
