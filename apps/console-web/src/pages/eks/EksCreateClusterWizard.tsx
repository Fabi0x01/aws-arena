import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import Badge from "@cloudscape-design/components/badge";
import Button from "@cloudscape-design/components/button";
import Checkbox from "@cloudscape-design/components/checkbox";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Multiselect from "@cloudscape-design/components/multiselect";
import RadioGroup from "@cloudscape-design/components/radio-group";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Tiles from "@cloudscape-design/components/tiles";
import Toggle from "@cloudscape-design/components/toggle";
import Wizard from "@cloudscape-design/components/wizard";
import { apiGet } from "../../api";
import { awsRest } from "../../awsClient";
import { AwsCopyableValue } from "../../components/aws";
import { useConsole, useLayoutContentType } from "../../context/ConsoleContext";
import { useVPCOverview } from "../VPCPage";

const K8S_VERSIONS = [
  { value: "1.32", label: "1.32 — Standard support" },
  { value: "1.31", label: "1.31 — Standard support" },
  { value: "1.30", label: "1.30 — Standard support" },
  { value: "1.29", label: "1.29 — Extended support" },
];

const EKS_ADDONS = [
  { id: "vpc-cni", name: "Amazon VPC CNI", desc: "Pod networking plugin for VPC IP assignment." },
  { id: "coredns", name: "CoreDNS", desc: "Cluster DNS resolution for Kubernetes services." },
  { id: "kube-proxy", name: "kube-proxy", desc: "Maintains network rules on each cluster node." },
  { id: "aws-ebs-csi-driver", name: "Amazon EBS CSI Driver", desc: "Manages Amazon EBS persistent volumes." },
];

export interface EksCreateClusterWizardProps {
  onCancel: () => void;
  onCreated: () => void | Promise<unknown>;
}

export function EksCreateClusterWizard({ onCancel, onCreated }: EksCreateClusterWizardProps) {
  useLayoutContentType("wizard");
  const { activeRegion, notifySuccess, notifyError } = useConsole();

  const iamQ = useQuery({
    queryKey: ["iam"],
    queryFn: () => apiGet<{ roles?: Array<{ arn: string; name: string }> }>("/api/console/iam/overview"),
  });
  const vpcQ = useVPCOverview();

  const roles = iamQ.data?.roles ?? [];
  const vpcs = vpcQ.data?.vpcs ?? [];
  const allSubnets = vpcQ.data?.subnets ?? [];
  const allSgs = vpcQ.data?.security_groups ?? [];

  const [stepIndex, setStepIndex] = useState(0);
  const [busy, setBusy] = useState(false);

  // Step 1
  const [configMode, setConfigMode] = useState("quick");
  const [clusterName, setClusterName] = useState("");
  const [version, setVersion] = useState("1.32");
  const [roleArn, setRoleArn] = useState("");
  const [authMode, setAuthMode] = useState("API_AND_CONFIG_MAP");
  const [bootstrapAdmin, setBootstrapAdmin] = useState(true);

  // Step 2
  const [selectedVpcId, setSelectedVpcId] = useState("");
  const [selectedSubnets, setSelectedSubnets] = useState<string[]>([]);
  const [manualSubnets, setManualSubnets] = useState("");
  const [selectedSgs, setSelectedSgs] = useState<string[]>([]);
  const [ipFamily, setIpFamily] = useState("ipv4");
  const [endpointMode, setEndpointMode] = useState("public");

  // Step 3
  const [logApi, setLogApi] = useState(true);
  const [logAudit, setLogAudit] = useState(false);
  const [logAuth, setLogAuth] = useState(true);
  const [logCtrl, setLogCtrl] = useState(false);
  const [logSched, setLogSched] = useState(false);

  // Step 4
  const [enabledAddons, setEnabledAddons] = useState<string[]>(["vpc-cni", "coredns", "kube-proxy"]);

  const effectiveRoleArn = roleArn.trim() || roles[0]?.arn || "";
  const filteredSubnets = useMemo(
    () => (selectedVpcId ? allSubnets.filter((s) => s.vpc_id === selectedVpcId) : allSubnets),
    [allSubnets, selectedVpcId],
  );
  const filteredSgs = useMemo(
    () => (selectedVpcId ? allSgs.filter((g) => g.vpc_id === selectedVpcId) : allSgs),
    [allSgs, selectedVpcId],
  );

  const resolvedSubnetIds = useMemo(() => {
    if (selectedSubnets.length > 0) return selectedSubnets;
    return manualSubnets.split(",").map((s) => s.trim()).filter(Boolean);
  }, [selectedSubnets, manualSubnets]);

  const toggleAddon = (id: string, checked: boolean) => {
    setEnabledAddons((prev) => (checked ? Array.from(new Set([...prev, id])) : prev.filter((x) => x !== id)));
  };

  const handleSubmit = async () => {
    if (!clusterName.trim() || !effectiveRoleArn) {
      setStepIndex(0);
      notifyError("Missing required fields", "Provide a cluster name and IAM role ARN.");
      return;
    }
    setBusy(true);
    try {
      const endpointPublicAccess = endpointMode === "public" || endpointMode === "public_private";
      const endpointPrivateAccess = endpointMode === "private" || endpointMode === "public_private";
      await awsRest("eks", "CreateCluster", "POST", "/clusters", {
        body: {
          name: clusterName.trim(),
          version: version || "1.32",
          roleArn: effectiveRoleArn,
          resourcesVpcConfig: {
            subnetIds: resolvedSubnetIds,
            securityGroupIds: selectedSgs,
            endpointPublicAccess,
            endpointPrivateAccess,
          },
          accessConfig: {
            authenticationMode: authMode,
            bootstrapClusterCreatorAdminPermissions: bootstrapAdmin,
          },
        },
        region: activeRegion,
      });

      for (const addonName of enabledAddons) {
        try {
          await awsRest(
            "eks",
            "CreateAddon",
            "POST",
            `/clusters/${encodeURIComponent(clusterName.trim())}/addons`,
            { body: { addonName }, region: activeRegion },
          );
        } catch {
          // Best-effort: backend may auto-install default add-ons
        }
      }

      notifySuccess(`Created EKS cluster ${clusterName.trim()}`);
      await onCreated();
    } catch (e) {
      notifyError("CreateCluster failed", String(e));
    } finally {
      setBusy(false);
    }
  };

  const enabledLogTypes = [
    logApi && "API server",
    logAudit && "Audit",
    logAuth && "Authenticator",
    logCtrl && "Controller manager",
    logSched && "Scheduler",
  ].filter(Boolean) as string[];

  return (
    <Wizard
      i18nStrings={{
        stepNumberLabel: (n) => `Step ${n}`,
        collapsedStepsLabel: (n, total) => `Step ${n} of ${total}`,
        navigationAriaLabel: "Create cluster steps",
        cancelButton: "Cancel",
        previousButton: "Previous",
        nextButton: "Next",
        submitButton: "Create",
        optional: "optional",
      }}
      activeStepIndex={stepIndex}
      onNavigate={({ detail }) => setStepIndex(detail.requestedStepIndex)}
      onCancel={onCancel}
      onSubmit={() => void handleSubmit()}
      isLoadingNextStep={busy}
      steps={[
        {
          title: "Configure cluster",
          description: "Choose quick or custom setup, Kubernetes version, cluster IAM role, and access mode.",
          content: (
            <SpaceBetween size="l">
              <Container header={<Header variant="h2">Configuration mode</Header>}>
                <Tiles
                  value={configMode}
                  onChange={({ detail }) => setConfigMode(detail.value)}
                  columns={2}
                  items={[
                    {
                      value: "quick",
                      label: "Quick configuration (Recommended)",
                      description: "Preconfigured defaults for rapid cluster creation in AWS Arena.",
                    },
                    {
                      value: "custom",
                      label: "Custom configuration",
                      description: "Full control over VPC networking, endpoint access, logging, and add-ons.",
                    },
                  ]}
                />
              </Container>

              <Container header={<Header variant="h2">Cluster configuration</Header>}>
                <SpaceBetween size="m">
                  <FormField label="Name" description="Unique name for your EKS cluster in this region.">
                    <Input
                      value={clusterName}
                      onChange={({ detail }) => setClusterName(detail.value)}
                      placeholder="demo-eks"
                    />
                  </FormField>
                  <FormField label="Kubernetes version">
                    <Select
                      selectedOption={K8S_VERSIONS.find((v) => v.value === version) ?? K8S_VERSIONS[0]}
                      onChange={({ detail }) => setVersion(detail.selectedOption.value || "1.32")}
                      options={K8S_VERSIONS}
                    />
                  </FormField>
                  {roles.length > 0 && (
                    <FormField label="Cluster IAM role" description="Select an existing IAM role for the EKS control plane.">
                      <Select
                        selectedOption={roleArn ? { value: roleArn, label: roles.find((r) => r.arn === roleArn)?.name || roleArn } : null}
                        onChange={({ detail }) => setRoleArn(detail.selectedOption.value || "")}
                        options={roles.map((r) => ({ value: r.arn, label: `${r.name} (${r.arn})` }))}
                        placeholder="Select an IAM role"
                      />
                    </FormField>
                  )}
                  <FormField label="Cluster IAM Role ARN" description="Provide a custom role ARN if not selected above.">
                    <Input
                      value={roleArn}
                      onChange={({ detail }) => setRoleArn(detail.value)}
                      placeholder={roles[0]?.arn || "arn:aws:iam::111111111111:role/ArenaAdmin"}
                    />
                  </FormField>
                </SpaceBetween>
              </Container>

              <Container header={<Header variant="h2">Cluster access</Header>}>
                <SpaceBetween size="m">
                  <FormField label="Cluster authentication mode">
                    <Tiles
                      value={authMode}
                      onChange={({ detail }) => setAuthMode(detail.value)}
                      columns={3}
                      items={[
                        { value: "API_AND_CONFIG_MAP", label: "EKS API and ConfigMap", description: "Recommended hybrid mode." },
                        { value: "API", label: "EKS API", description: "Manage access exclusively via IAM access entries." },
                        { value: "CONFIG_MAP", label: "ConfigMap", description: "Legacy aws-auth ConfigMap." },
                      ]}
                    />
                  </FormField>
                  <Checkbox checked={bootstrapAdmin} onChange={({ detail }) => setBootstrapAdmin(detail.checked)}>
                    Bootstrap cluster creator with AmazonEKSClusterAdminPolicy
                  </Checkbox>
                </SpaceBetween>
              </Container>
            </SpaceBetween>
          ),
        },
        {
          title: "Specify networking",
          description: "Choose VPC, subnets, security groups, IP family, and endpoint access.",
          isOptional: true,
          content: (
            <SpaceBetween size="l">
              <Container header={<Header variant="h2">Networking</Header>}>
                <SpaceBetween size="m">
                  {vpcs.length > 0 && (
                    <FormField label="VPC">
                      <Select
                        selectedOption={selectedVpcId ? { value: selectedVpcId, label: selectedVpcId } : { value: "", label: "All VPCs" }}
                        onChange={({ detail }) => {
                          setSelectedVpcId(detail.selectedOption.value || "");
                          setSelectedSubnets([]);
                        }}
                        options={[
                          { value: "", label: "All VPCs" },
                          ...vpcs.map((v) => ({ value: v.id, label: `${v.id} (${v.cidr_block})` })),
                        ]}
                      />
                    </FormField>
                  )}
                  {filteredSubnets.length > 0 ? (
                    <FormField label="Subnets">
                      <Multiselect
                        selectedOptions={selectedSubnets.map((id) => ({ value: id, label: id }))}
                        onChange={({ detail }) => setSelectedSubnets(detail.selectedOptions.map((o) => o.value || ""))}
                        options={filteredSubnets.map((s) => ({
                          value: s.id,
                          label: `${s.id} (${s.cidr_block} · ${s.availability_zone})`,
                        }))}
                        placeholder="Select subnets"
                      />
                    </FormField>
                  ) : (
                    <FormField label="Subnet IDs (comma-separated, optional)">
                      <Input value={manualSubnets} onChange={({ detail }) => setManualSubnets(detail.value)} placeholder="subnet-abc, subnet-def" />
                    </FormField>
                  )}
                  {filteredSgs.length > 0 && (
                    <FormField label="Security groups">
                      <Multiselect
                        selectedOptions={selectedSgs.map((id) => ({ value: id, label: id }))}
                        onChange={({ detail }) => setSelectedSgs(detail.selectedOptions.map((o) => o.value || ""))}
                        options={filteredSgs.map((g) => ({ value: g.id, label: `${g.name} (${g.id})` }))}
                        placeholder="Select security groups"
                      />
                    </FormField>
                  )}
                  <FormField label="Cluster IP address family">
                    <RadioGroup
                      value={ipFamily}
                      onChange={({ detail }) => setIpFamily(detail.value)}
                      items={[
                        { value: "ipv4", label: "IPv4" },
                        { value: "ipv6", label: "IPv6" },
                      ]}
                    />
                  </FormField>
                </SpaceBetween>
              </Container>

              <Container header={<Header variant="h2">Cluster endpoint access</Header>}>
                <Tiles
                  value={endpointMode}
                  onChange={({ detail }) => setEndpointMode(detail.value)}
                  columns={3}
                  items={[
                    { value: "public", label: "Public", description: "Accessible from outside the VPC." },
                    { value: "public_private", label: "Public and private", description: "Accessible from both public and VPC traffic." },
                    { value: "private", label: "Private", description: "Accessible strictly from within the VPC." },
                  ]}
                />
              </Container>
            </SpaceBetween>
          ),
        },
        {
          title: "Configure observability",
          description: "Enable control plane logs streamed to Amazon CloudWatch Logs.",
          isOptional: true,
          content: (
            <Container header={<Header variant="h2">Control plane logging</Header>}>
              <SpaceBetween size="m">
                <Toggle checked={logApi} onChange={({ detail }) => setLogApi(detail.checked)}>API server</Toggle>
                <Toggle checked={logAudit} onChange={({ detail }) => setLogAudit(detail.checked)}>Audit</Toggle>
                <Toggle checked={logAuth} onChange={({ detail }) => setLogAuth(detail.checked)}>Authenticator</Toggle>
                <Toggle checked={logCtrl} onChange={({ detail }) => setLogCtrl(detail.checked)}>Controller manager</Toggle>
                <Toggle checked={logSched} onChange={({ detail }) => setLogSched(detail.checked)}>Scheduler</Toggle>
              </SpaceBetween>
            </Container>
          ),
        },
        {
          title: "Select add-ons",
          description: "Choose Amazon EKS managed add-ons to install after cluster creation.",
          isOptional: true,
          content: (
            <Container header={<Header variant="h2">Amazon EKS add-ons</Header>}>
              <SpaceBetween size="m">
                {EKS_ADDONS.map((addon) => (
                  <Checkbox
                    key={addon.id}
                    checked={enabledAddons.includes(addon.id)}
                    onChange={({ detail }) => toggleAddon(addon.id, detail.checked)}
                    description={addon.desc}
                  >
                    <strong>{addon.name}</strong> <Badge color="grey">{addon.id}</Badge>
                  </Checkbox>
                ))}
              </SpaceBetween>
            </Container>
          ),
        },
        {
          title: "Review and create",
          description: "Verify your cluster settings before launching.",
          content: (
            <SpaceBetween size="l">
              <Container header={<Header variant="h2" actions={<Button onClick={() => setStepIndex(0)}>Edit</Button>}>Step 1: Configure cluster</Header>}>
                <KeyValuePairs
                  columns={2}
                  items={[
                    { label: "Configuration mode", value: configMode === "quick" ? "Quick configuration" : "Custom configuration" },
                    { label: "Cluster name", value: clusterName || "—" },
                    { label: "Kubernetes version", value: version },
                    { label: "Authentication mode", value: authMode },
                    { label: "Cluster IAM role", value: effectiveRoleArn ? <AwsCopyableValue value={effectiveRoleArn} copyLabel="IAM Role ARN" /> : "—" },
                    { label: "Bootstrap creator admin", value: bootstrapAdmin ? "Enabled" : "Disabled" },
                  ]}
                />
              </Container>

              <Container header={<Header variant="h2" actions={<Button onClick={() => setStepIndex(1)}>Edit</Button>}>Step 2: Specify networking</Header>}>
                <KeyValuePairs
                  columns={2}
                  items={[
                    { label: "Subnets", value: resolvedSubnetIds.join(", ") || "Default" },
                    { label: "Security groups", value: selectedSgs.join(", ") || "Default" },
                    { label: "IP address family", value: ipFamily.toUpperCase() },
                    { label: "Endpoint access", value: endpointMode === "public" ? "Public" : endpointMode === "private" ? "Private" : "Public and private" },
                  ]}
                />
              </Container>

              <Container header={<Header variant="h2" actions={<Button onClick={() => setStepIndex(2)}>Edit</Button>}>Step 3: Configure observability</Header>}>
                <KeyValuePairs
                  columns={1}
                  items={[{ label: "Enabled control plane logs", value: enabledLogTypes.length > 0 ? enabledLogTypes.join(", ") : "None" }]}
                />
              </Container>

              <Container header={<Header variant="h2" actions={<Button onClick={() => setStepIndex(3)}>Edit</Button>}>Step 4: Select add-ons</Header>}>
                <KeyValuePairs
                  columns={1}
                  items={[{ label: "Selected add-ons", value: enabledAddons.length > 0 ? enabledAddons.join(", ") : "None" }]}
                />
              </Container>
            </SpaceBetween>
          ),
        },
      ]}
    />
  );
}
