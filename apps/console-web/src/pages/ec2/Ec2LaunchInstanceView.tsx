import { useState } from "react";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Checkbox from "@cloudscape-design/components/checkbox";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import ExpandableSection from "@cloudscape-design/components/expandable-section";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Multiselect from "@cloudscape-design/components/multiselect";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Textarea from "@cloudscape-design/components/textarea";
import Tiles from "@cloudscape-design/components/tiles";
import { AwsInfoLink, AwsTagsEditor, type AwsTagItem } from "../../components/aws";

export interface Ec2LaunchImageOption {
  id: string;
  name: string;
  architecture: string;
  owner_id: string;
}

export interface Ec2LaunchTemplateOption {
  id: string;
  name: string;
  latestVersion: string;
}

export interface Ec2LaunchInstanceViewProps {
  activeRegion: string;
  busy: boolean;
  iamError?: boolean;
  images: Ec2LaunchImageOption[];
  launchTemplates: Ec2LaunchTemplateOption[];
  keyPairs: Array<{ name: string; key_type: string }>;
  vpcs: Array<{ id: string; cidr_block: string }>;
  subnets: Array<{ id: string; vpc_id: string; cidr_block: string; availability_zone: string }>;
  securityGroups: Array<{ id: string; name: string; vpc_id: string }>;
  profiles: Array<{ arn: string; name: string }>;
  instanceTypes: Array<{ value: string; label: string }>;
  instName: string;
  setInstName: (v: string) => void;
  launchTemplateId: string;
  setLaunchTemplateId: (v: string) => void;
  ami: string;
  setAmi: (v: string) => void;
  instType: string;
  setInstType: (v: string) => void;
  launchCount: string;
  setLaunchCount: (v: string) => void;
  launchVpc: string;
  setLaunchVpc: (v: string) => void;
  launchSub: string;
  setLaunchSub: (v: string) => void;
  launchPubIp: boolean;
  setLaunchPubIp: (v: boolean) => void;
  launchSgs: string[];
  setLaunchSgs: (v: string[]) => void;
  rootVolSize: string;
  setRootVolSize: (v: string) => void;
  rootVolType: string;
  setRootVolType: (v: string) => void;
  rootVolEncrypted: boolean;
  setRootVolEncrypted: (v: boolean) => void;
  launchProfile: string;
  setLaunchProfile: (v: string) => void;
  launchKeyName: string;
  setLaunchKeyName: (v: string) => void;
  launchHttpTokens: string;
  setLaunchHttpTokens: (v: string) => void;
  launchUserData: string;
  setLaunchUserData: (v: string) => void;
  onCancel: () => void;
  onLaunch: (extraTags: AwsTagItem[]) => void;
}

export function Ec2LaunchInstanceView({
  activeRegion,
  busy,
  iamError,
  images,
  launchTemplates,
  keyPairs,
  vpcs,
  subnets,
  securityGroups,
  profiles,
  instanceTypes,
  instName,
  setInstName,
  launchTemplateId,
  setLaunchTemplateId,
  ami,
  setAmi,
  instType,
  setInstType,
  launchCount,
  setLaunchCount,
  launchVpc,
  setLaunchVpc,
  launchSub,
  setLaunchSub,
  launchPubIp,
  setLaunchPubIp,
  launchSgs,
  setLaunchSgs,
  rootVolSize,
  setRootVolSize,
  rootVolType,
  setRootVolType,
  rootVolEncrypted,
  setRootVolEncrypted,
  launchProfile,
  setLaunchProfile,
  launchKeyName,
  setLaunchKeyName,
  launchHttpTokens,
  setLaunchHttpTokens,
  launchUserData,
  setLaunchUserData,
  onCancel,
  onLaunch,
}: Ec2LaunchInstanceViewProps) {
  const [extraTags, setExtraTags] = useState<AwsTagItem[]>([]);

  const vpcSubnets = subnets.filter((s) => !launchVpc || s.vpc_id === launchVpc);
  const vpcSgs = securityGroups.filter((g) => !launchVpc || g.vpc_id === launchVpc);
  const selectedImage = images.find((i) => i.id === ami);
  const parsedCount = Math.max(1, Number.parseInt(launchCount, 10) || 1);
  const parsedSize = Math.max(1, Number.parseInt(rootVolSize, 10) || 8);

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        info={<AwsInfoLink service="ec2" view="launch" />}
        description={`Amazon EC2 allows you to create virtual machines, or instances, that run on the AWS Cloud (${activeRegion}).`}
      >
        Launch an instance
      </Header>

      <div
        style={{
          display: "grid",
          gridTemplateColumns: "minmax(0, 1fr) 320px",
          gap: 20,
          alignItems: "start",
        }}
        className="aws-ec2-launch-grid"
      >
        <SpaceBetween size="l">
          {/* 1. Name and tags */}
          <Container header={<Header variant="h2">Name and tags</Header>}>
            <SpaceBetween size="m">
              <FormField label="Name" description="Assigns a Name tag to the launched instance(s).">
                <Input
                  value={instName}
                  onChange={({ detail }) => setInstName(detail.value)}
                  placeholder="My Web Server"
                />
              </FormField>
              <ExpandableSection headerText={`Additional tags (${extraTags.length})`}>
                <AwsTagsEditor items={extraTags} onChange={setExtraTags} />
              </ExpandableSection>
            </SpaceBetween>
          </Container>

          {/* 2. AMI & Launch Template */}
          <Container
            header={
              <Header
                variant="h2"
                description="An AMI contains the software configuration (operating system, application server, and applications) required to launch your instance."
              >
                Application and OS Images (Amazon Machine Image)
              </Header>
            }
          >
            <SpaceBetween size="m">
              {launchTemplates.length > 0 && (
                <FormField label="Launch template (optional)">
                  <Select
                    selectedOption={
                      launchTemplateId
                        ? (() => {
                            const lt = launchTemplates.find((x) => x.id === launchTemplateId);
                            return lt
                              ? { value: lt.id, label: `${lt.name} (${lt.id}, v${lt.latestVersion})` }
                              : { value: launchTemplateId, label: launchTemplateId };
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
              <FormField label="Quick Start AMI">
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
            </SpaceBetween>
          </Container>

          {/* 3. Instance type */}
          <Container header={<Header variant="h2">Instance type</Header>}>
            <FormField label="Instance type">
              <Select
                selectedOption={
                  instanceTypes.find((o) => o.value === instType) || { value: instType, label: instType }
                }
                onChange={({ detail }) => setInstType(detail.selectedOption.value || "t3.micro")}
                options={instanceTypes}
              />
            </FormField>
          </Container>

          {/* 4. Key pair */}
          <Container
            header={
              <Header
                variant="h2"
                description="You can use a key pair to securely connect to your instance."
              >
                Key pair (login)
              </Header>
            }
          >
            <FormField label="Key pair name">
              <Select
                selectedOption={
                  launchKeyName
                    ? { value: launchKeyName, label: launchKeyName }
                    : { value: "", label: "Proceed without a key pair" }
                }
                onChange={({ detail }) => setLaunchKeyName(detail.selectedOption.value || "")}
                options={[
                  { value: "", label: "Proceed without a key pair" },
                  ...keyPairs.map((k) => ({ value: k.name, label: `${k.name} (${k.key_type})` })),
                ]}
              />
            </FormField>
          </Container>

          {/* 5. Network settings */}
          <Container header={<Header variant="h2">Network settings</Header>}>
            <SpaceBetween size="m">
              <ColumnLayout columns={2}>
                <FormField label="VPC">
                  <Select
                    selectedOption={launchVpc ? { value: launchVpc, label: launchVpc } : null}
                    onChange={({ detail }) => {
                      const nextVpc = detail.selectedOption.value || "";
                      setLaunchVpc(nextVpc);
                      const firstSub = subnets.find((s) => s.vpc_id === nextVpc);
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
                    options={vpcSubnets.map((s) => ({
                      value: s.id,
                      label: `${s.id} (${s.cidr_block}, ${s.availability_zone})`,
                    }))}
                  />
                </FormField>
              </ColumnLayout>
              <Checkbox
                checked={launchPubIp}
                onChange={({ detail }) => setLaunchPubIp(detail.checked)}
              >
                Auto-assign public IP
              </Checkbox>
              <FormField label="Firewall (security groups)">
                <Multiselect
                  selectedOptions={launchSgs.map((id) => ({ value: id, label: id }))}
                  onChange={({ detail }) =>
                    setLaunchSgs(detail.selectedOptions.map((o) => o.value || ""))
                  }
                  options={vpcSgs.map((g) => ({ value: g.id, label: `${g.name} (${g.id})` }))}
                  placeholder="Select security groups"
                />
              </FormField>
            </SpaceBetween>
          </Container>

          {/* 6. Configure storage */}
          <Container header={<Header variant="h2">Configure storage</Header>}>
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
                  <Select
                    selectedOption={{ value: rootVolType, label: rootVolType }}
                    onChange={({ detail }) => setRootVolType(detail.selectedOption.value || "gp3")}
                    options={[
                      { value: "gp3", label: "gp3 (General Purpose SSD)" },
                      { value: "gp2", label: "gp2 (General Purpose SSD)" },
                      { value: "io2", label: "io2 (Provisioned IOPS SSD)" },
                    ]}
                  />
                </FormField>
              </ColumnLayout>
              <Checkbox
                checked={rootVolEncrypted}
                onChange={({ detail }) => setRootVolEncrypted(detail.checked)}
              >
                Encrypt root volume
              </Checkbox>
            </SpaceBetween>
          </Container>

          {/* 7. Advanced details */}
          <ExpandableSection variant="container" headerText="Advanced details">
            <SpaceBetween size="m">
              <FormField
                label="IAM instance profile"
                description={
                  iamError
                    ? "IAM instance profiles unavailable (access denied or error); continuing without selection."
                    : undefined
                }
              >
                <Select
                  selectedOption={
                    launchProfile
                      ? { value: launchProfile, label: launchProfile }
                      : { value: "", label: "None" }
                  }
                  onChange={({ detail }) => setLaunchProfile(detail.selectedOption.value || "")}
                  options={[
                    { value: "", label: "None" },
                    ...profiles.map((p) => ({ value: p.arn, label: `${p.name} (${p.arn})` })),
                  ]}
                />
              </FormField>
              <FormField label="Metadata version (IMDSv2)">
                <Select
                  selectedOption={{
                    value: launchHttpTokens,
                    label:
                      launchHttpTokens === "required"
                        ? "V2 only (token required)"
                        : "V1 and V2 (optional)",
                  }}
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
          </ExpandableSection>
        </SpaceBetween>

        {/* Right sticky Summary Panel */}
        <div style={{ position: "sticky", top: 96 }} data-testid="ec2-launch-summary">
          <Container
            header={<Header variant="h2">Summary</Header>}
            footer={
              <Box float="right">
                <SpaceBetween direction="horizontal" size="xs">
                  <Button variant="link" onClick={onCancel} disabled={busy}>
                    Cancel
                  </Button>
                  <Button
                    variant="primary"
                    loading={busy}
                    onClick={() => onLaunch(extraTags)}
                  >
                    Launch instance
                  </Button>
                </SpaceBetween>
              </Box>
            }
          >
            <SpaceBetween size="m">
              <FormField label="Number of instances (MinCount / MaxCount)">
                <Input
                  type="number"
                  value={launchCount}
                  onChange={({ detail }) => setLaunchCount(detail.value)}
                />
              </FormField>
              <KeyValuePairs
                columns={1}
                items={[
                  {
                    label: "Software Image (AMI)",
                    value: selectedImage ? `${selectedImage.name} (${selectedImage.id})` : ami,
                  },
                  {
                    label: "Virtual server type",
                    value: instType,
                  },
                  {
                    label: "Firewall (security group)",
                    value: launchSgs.length > 0 ? launchSgs.join(", ") : "Default",
                  },
                  {
                    label: "Storage (volumes)",
                    value: `${parsedCount}x ${parsedSize} GiB ${rootVolType}${rootVolEncrypted ? " (Encrypted)" : ""}`,
                  },
                  {
                    label: "VPC / Subnet",
                    value: `${launchVpc || "—"} / ${launchSub || "—"}`,
                  },
                  {
                    label: "Key pair",
                    value: launchKeyName || "None",
                  },
                  {
                    label: "IMDSv2",
                    value: launchHttpTokens === "required" ? "V2 only" : "V1 and V2",
                  },
                ]}
              />
            </SpaceBetween>
          </Container>
        </div>
      </div>
    </SpaceBetween>
  );
}
