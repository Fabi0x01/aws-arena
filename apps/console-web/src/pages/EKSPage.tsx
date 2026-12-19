import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Checkbox from "@cloudscape-design/components/checkbox";
import Container from "@cloudscape-design/components/container";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import {
  fetchEKSKubeconfig,
  fetchEKSOverview,
  fetchEKSWorkloads,
  type EKSAccessEntry,
  type EKSCluster,
  type EKSNodegroup,
} from "../api";
import { awsRest } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

const EKS_POLICIES = [
  { label: "AmazonEKSClusterAdminPolicy", value: "arn:aws:eks::aws:cluster-access-policy/AmazonEKSClusterAdminPolicy" },
  { label: "AmazonEKSAdminPolicy", value: "arn:aws:eks::aws:cluster-access-policy/AmazonEKSAdminPolicy" },
  { label: "AmazonEKSEditPolicy", value: "arn:aws:eks::aws:cluster-access-policy/AmazonEKSEditPolicy" },
  { label: "AmazonEKSViewPolicy", value: "arn:aws:eks::aws:cluster-access-policy/AmazonEKSViewPolicy" },
];

export function EKSPage() {
  const qc = useQueryClient();
  const { activeRegion, notifySuccess, notifyError } = useConsole();
  const { data, isLoading, refetch } = useQuery({
    queryKey: ["eks-overview", activeRegion],
    queryFn: () => fetchEKSOverview(activeRegion),
  });
  const clusterCol = useResourceCollection({
    items: data?.clusters ?? [],
    filterText: (c) => `${c.name} ${c.version} ${c.status}`,
  });

  const [selected, setSelected] = useState<EKSCluster[]>([]);
  useEffect(() => {
    setSelected([]);
  }, [activeRegion]);
  const activeCluster = selected[0] ?? null;

  const workloadsQ = useQuery({
    queryKey: ["eks-workloads", activeRegion, activeCluster?.name],
    queryFn: () => fetchEKSWorkloads(activeCluster!.name, activeRegion),
    enabled: Boolean(activeCluster),
  });

  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("");
  const [version, setVersion] = useState("1.32");
  const [roleArn, setRoleArn] = useState("");
  const [subnets, setSubnets] = useState("");
  const [sgs, setSGs] = useState("");
  const [bootstrapAdmin, setBootstrapAdmin] = useState(true);

  const [ngOpen, setNgOpen] = useState(false);
  const [ngName, setNgName] = useState("ng-1");
  const [ngRole, setNgRole] = useState("");

  const [aeOpen, setAeOpen] = useState(false);
  const [aePrincipal, setAePrincipal] = useState("");
  const [aeGroups, setAeGroups] = useState("");

  const [polOpen, setPolOpen] = useState(false);
  const [polPrincipal, setPolPrincipal] = useState("");
  const [polArn, setPolArn] = useState(EKS_POLICIES[0].value);
  const [busy, setBusy] = useState(false);

  const clusters = data?.clusters ?? [];
  const nodegroups = (data?.nodegroups ?? []).filter((n) => !activeCluster || n.clusterName === activeCluster.name);
  const entries = (data?.access_entries ?? []).filter((e) => !activeCluster || e.clusterName === activeCluster.name);
  const policies = (data?.policies ?? []).filter((p) => !activeCluster || p.clusterName === activeCluster.name);

  const refresh = () => qc.invalidateQueries({ queryKey: ["eks-overview"] });

  const handleCreateCluster = async () => {
    setBusy(true);
    try {
      await awsRest("eks", "CreateCluster", "POST", "/clusters", {
        body: {
          name: name.trim(),
          version: version.trim() || "1.32",
          roleArn: roleArn.trim(),
          resourcesVpcConfig: {
            subnetIds: subnets.split(",").map((s) => s.trim()).filter(Boolean),
            securityGroupIds: sgs.split(",").map((s) => s.trim()).filter(Boolean),
          },
          accessConfig: { bootstrapClusterCreatorAdminPermissions: bootstrapAdmin },
        },
        region: activeRegion,
      });
      notifySuccess(`Created EKS cluster ${name.trim()}`);
      setName("");
      setCreateOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateCluster failed", String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteCluster = async () => {
    if (!activeCluster) return;
    setBusy(true);
    try {
      await awsRest("eks", "DeleteCluster", "DELETE", `/clusters/${encodeURIComponent(activeCluster.name)}`, { region: activeRegion });
      notifySuccess(`Deleted EKS cluster ${activeCluster.name}`);
      setSelected([]);
      await refresh();
    } catch (e) {
      notifyError("DeleteCluster failed", String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleAddNodegroup = async () => {
    if (!activeCluster) return;
    setBusy(true);
    try {
      await awsRest("eks", "CreateNodegroup", "POST", `/clusters/${encodeURIComponent(activeCluster.name)}/node-groups`, {
        body: {
          nodegroupName: ngName.trim(),
          nodeRole: ngRole.trim() || activeCluster.roleArn,
          subnets: activeCluster.resourcesVpcConfig?.subnetIds ?? [],
          scalingConfig: { minSize: 1, maxSize: 2, desiredSize: 1 },
        },
        region: activeRegion,
      });
      notifySuccess(`Added node group ${ngName.trim()}`);
      setNgOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateNodegroup failed", String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleCreateAccessEntry = async () => {
    if (!activeCluster) return;
    setBusy(true);
    try {
      await awsRest("eks", "CreateAccessEntry", "POST", `/clusters/${encodeURIComponent(activeCluster.name)}/access-entries`, {
        body: {
          principalArn: aePrincipal.trim(),
          kubernetesGroups: aeGroups.split(",").map((s) => s.trim()).filter(Boolean),
        },
        region: activeRegion,
      });
      notifySuccess("Created access entry");
      setAePrincipal("");
      setAeOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateAccessEntry failed", String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleAssociatePolicy = async () => {
    if (!activeCluster) return;
    setBusy(true);
    try {
      await awsRest(
        "eks",
        "AssociateAccessPolicy",
        "POST",
        `/clusters/${encodeURIComponent(activeCluster.name)}/access-entries/${encodeURIComponent(polPrincipal)}/access-policies`,
        { body: { policyArn: polArn, accessScope: { type: "cluster" } }, region: activeRegion },
      );
      notifySuccess("Associated access policy");
      setPolOpen(false);
      await refresh();
    } catch (e) {
      notifyError("AssociateAccessPolicy failed", String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDownloadKubeconfig = async () => {
    if (!activeCluster) return;
    try {
      const res = await fetchEKSKubeconfig(activeCluster.name, activeRegion);
      const blob = new Blob([res.kubeconfig_yaml], { type: "text/yaml" });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = `${activeCluster.name}-kubeconfig.yaml`;
      a.click();
      URL.revokeObjectURL(url);
    } catch (e) {
      notifyError("Download kubeconfig failed", String(e));
    }
  };

  const updateCmd = activeCluster
    ? `aws --endpoint-url http://127.0.0.1:4566 eks update-kubeconfig --name ${activeCluster.name} --region ${activeRegion}`
    : "";

  return (
    <SpaceBetween size="l">
      <Table<EKSCluster>
        header={
          <Header
            variant="h1"
            counter={`(${clusterCol.filteredItems.length}/${clusters.length})`}
            description="Kubernetes clusters powered by real kind nodes with IAM TokenReview authentication"
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => refetch()} />
                <Button disabled={!activeCluster} loading={busy} onClick={handleDeleteCluster}>
                  Delete
                </Button>
                <Button variant="primary" onClick={() => setCreateOpen(true)}>
                  Create cluster
                </Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="eks" size="md" /><span>Clusters</span></span>
          </Header>
        }
        loading={isLoading}
        filter={clusterCol.filterControl("Filter clusters")}
        pagination={clusterCol.paginationControl()}
        preferences={clusterCol.preferencesControl()}
        items={clusterCol.pageItems}
        selectionType="single"
        selectedItems={selected}
        onSelectionChange={({ detail }) => setSelected(detail.selectedItems)}
        columnDefinitions={[
          { id: "name", header: "Cluster name", cell: (c) => <ResourceLabel type="nodegroup" name={c.name} /> },
          { id: "ver", header: "Kubernetes version", cell: (c) => c.version },
          {
            id: "status",
            header: "Status",
            cell: (c) => <StatusIndicator type={c.status === "ACTIVE" ? "success" : "pending"}>{c.status}</StatusIndicator>,
          },
          { id: "ep", header: "API server endpoint", cell: (c) => <span className="aws-mono">{c.endpoint}</span> },
          { id: "mode", header: "Auth mode", cell: (c) => c.accessConfig?.authenticationMode || "API_AND_CONFIG_MAP" },
        ]}
        empty={<Box color="text-body-secondary">No EKS clusters created yet.</Box>}
      />

      {activeCluster && (
        <Container header={<Header variant="h2">{activeCluster.name}</Header>}>
          <Tabs
            tabs={[
              {
                id: "overview",
                label: "Overview",
                content: (
                  <SpaceBetween size="m">
                    <KeyValuePairs
                      columns={2}
                      items={[
                        { label: "ARN", value: <span className="aws-mono">{activeCluster.arn}</span> },
                        { label: "Endpoint", value: <span className="aws-mono">{activeCluster.endpoint}</span> },
                        { label: "IAM Role", value: <span className="aws-mono">{activeCluster.roleArn}</span> },
                        { label: "Subnets", value: activeCluster.resourcesVpcConfig?.subnetIds?.join(", ") || "-" },
                      ]}
                    />
                    <SpaceBetween direction="horizontal" size="xs">
                      <CopyToClipboard textToCopy={updateCmd} copyButtonText="Copy update-kubeconfig" copySuccessText="Copied" copyErrorText="Failed" />
                      <Button onClick={handleDownloadKubeconfig}>Download kubeconfig</Button>
                    </SpaceBetween>
                  </SpaceBetween>
                ),
              },
              {
                id: "compute",
                label: `Compute (${nodegroups.length})`,
                content: (
                  <Table<EKSNodegroup>
                    header={<Header actions={<Button onClick={() => setNgOpen(true)}>Add node group</Button>}>Node groups</Header>}
                    items={nodegroups}
                    columnDefinitions={[
                      { id: "name", header: "Name", cell: (n) => n.nodegroupName },
                      { id: "status", header: "Status", cell: (n) => <StatusIndicator type="success">{n.status}</StatusIndicator> },
                      { id: "scale", header: "Desired / Min / Max", cell: (n) => `${n.scalingConfig?.desiredSize ?? 1} / ${n.scalingConfig?.minSize ?? 1} / ${n.scalingConfig?.maxSize ?? 2}` },
                      {
                        id: "act",
                        header: "Action",
                        cell: (n) => (
                          <Button
                            onClick={async () => {
                              try {
                                await awsRest("eks", "DeleteNodegroup", "DELETE", `/clusters/${encodeURIComponent(activeCluster.name)}/node-groups/${encodeURIComponent(n.nodegroupName)}`, { region: activeRegion });
                                notifySuccess(`Deleted node group ${n.nodegroupName}`);
                                await refresh();
                              } catch (err) {
                                notifyError("DeleteNodegroup failed", String(err));
                              }
                            }}
                          >
                            Delete
                          </Button>
                        ),
                      },
                    ]}
                    empty={<Box color="text-body-secondary">No node groups attached.</Box>}
                  />
                ),
              },
              {
                id: "access",
                label: `Access (${entries.length})`,
                content: (
                  <Table<EKSAccessEntry>
                    header={<Header actions={<Button onClick={() => setAeOpen(true)}>Create access entry</Button>}>IAM Access Entries</Header>}
                    items={entries}
                    columnDefinitions={[
                      { id: "prin", header: "Principal ARN", cell: (e) => <span className="aws-mono">{e.principalArn}</span> },
                      {
                        id: "pols",
                        header: "Policies",
                        cell: (e) =>
                          policies
                            .filter((p) => p.principalArn === e.principalArn)
                            .map((p) => p.policyArn.split("/").pop())
                            .join(", ") || "-",
                      },
                      {
                        id: "act",
                        header: "Actions",
                        cell: (e) => (
                          <SpaceBetween direction="horizontal" size="xs">
                            <Button
                              onClick={() => {
                                setPolPrincipal(e.principalArn);
                                setPolOpen(true);
                              }}
                            >
                              Associate policy
                            </Button>
                            <Button
                              onClick={async () => {
                                try {
                                  await awsRest("eks", "DeleteAccessEntry", "DELETE", `/clusters/${encodeURIComponent(activeCluster.name)}/access-entries/${encodeURIComponent(e.principalArn)}`, { region: activeRegion });
                                  notifySuccess(`Deleted access entry ${e.principalArn.split("/").pop() || e.principalArn}`);
                                  await refresh();
                                } catch (err) {
                                  notifyError("DeleteAccessEntry failed", String(err));
                                }
                              }}
                            >
                              Delete
                            </Button>
                          </SpaceBetween>
                        ),
                      },
                    ]}
                    empty={<Box color="text-body-secondary">No access entries configured.</Box>}
                  />
                ),
              },
              {
                id: "resources",
                label: "Resources",
                content: (
                  <SpaceBetween size="m">
                    <Button iconName="refresh" loading={workloadsQ.isFetching} onClick={() => workloadsQ.refetch()}>
                      Refresh workloads
                    </Button>
                    <Table
                      header={<Header variant="h3">Nodes</Header>}
                      items={workloadsQ.data?.nodes ?? []}
                      columnDefinitions={[
                        { id: "n", header: "Name", cell: (x) => x.name },
                        { id: "s", header: "Status", cell: (x) => <StatusIndicator type={x.status === "Ready" ? "success" : "warning"}>{x.status}</StatusIndicator> },
                        { id: "r", header: "Roles", cell: (x) => x.roles },
                        { id: "v", header: "Version", cell: (x) => x.version },
                      ]}
                      empty={<Box color="text-body-secondary">No nodes reported.</Box>}
                    />
                    <Table
                      header={<Header variant="h3">Pods</Header>}
                      items={workloadsQ.data?.pods ?? []}
                      columnDefinitions={[
                        { id: "ns", header: "Namespace", cell: (x) => x.namespace },
                        { id: "n", header: "Name", cell: (x) => x.name },
                        { id: "s", header: "Status", cell: (x) => x.status },
                        { id: "r", header: "Ready", cell: (x) => x.ready },
                      ]}
                      empty={<Box color="text-body-secondary">No pods reported.</Box>}
                    />
                    <Table
                      header={<Header variant="h3">Services</Header>}
                      items={workloadsQ.data?.services ?? []}
                      columnDefinitions={[
                        { id: "ns", header: "Namespace", cell: (x) => x.namespace },
                        { id: "n", header: "Name", cell: (x) => x.name },
                        { id: "t", header: "Type", cell: (x) => x.type },
                        { id: "ip", header: "Cluster IP", cell: (x) => x.cluster_ip },
                        { id: "p", header: "Ports", cell: (x) => x.ports },
                      ]}
                      empty={<Box color="text-body-secondary">No services reported.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
            ]}
          />
        </Container>
      )}

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create EKS cluster"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCreateOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} disabled={!name.trim() || !roleArn.trim()} onClick={handleCreateCluster}>
                Create cluster
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Cluster name">
            <Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="demo-eks" />
          </FormField>
          <FormField label="Kubernetes version">
            <Input value={version} onChange={({ detail }) => setVersion(detail.value)} />
          </FormField>
          <FormField label="Cluster IAM Role ARN">
            <Input value={roleArn} onChange={({ detail }) => setRoleArn(detail.value)} placeholder="arn:aws:iam::111111111111:role/ArenaAdmin" />
          </FormField>
          <FormField label="Subnet IDs (comma-separated, optional)">
            <Input value={subnets} onChange={({ detail }) => setSubnets(detail.value)} />
          </FormField>
          <FormField label="Security Group IDs (comma-separated, optional)">
            <Input value={sgs} onChange={({ detail }) => setSGs(detail.value)} />
          </FormField>
          <Checkbox checked={bootstrapAdmin} onChange={({ detail }) => setBootstrapAdmin(detail.checked)}>
            Bootstrap cluster creator with AmazonEKSClusterAdminPolicy
          </Checkbox>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={ngOpen}
        onDismiss={() => setNgOpen(false)}
        header="Add node group"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setNgOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} onClick={handleAddNodegroup}>
                Add
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Node group name">
            <Input value={ngName} onChange={({ detail }) => setNgName(detail.value)} />
          </FormField>
          <FormField label="Node IAM Role ARN (defaults to cluster role)">
            <Input value={ngRole} onChange={({ detail }) => setNgRole(detail.value)} />
          </FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={aeOpen}
        onDismiss={() => setAeOpen(false)}
        header="Create IAM access entry"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setAeOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} disabled={!aePrincipal.trim()} onClick={handleCreateAccessEntry}>
                Create
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Principal ARN">
            <Input value={aePrincipal} onChange={({ detail }) => setAePrincipal(detail.value)} placeholder="arn:aws:iam::111111111111:role/EksOperator" />
          </FormField>
          <FormField label="Kubernetes groups (comma-separated, optional)">
            <Input value={aeGroups} onChange={({ detail }) => setAeGroups(detail.value)} />
          </FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={polOpen}
        onDismiss={() => setPolOpen(false)}
        header={`Associate access policy (${polPrincipal.split("/").pop()})`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setPolOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} onClick={handleAssociatePolicy}>
                Associate
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="Access policy">
          <Select
            selectedOption={EKS_POLICIES.find((p) => p.value === polArn) ?? EKS_POLICIES[0]}
            onChange={({ detail }) => setPolArn(detail.selectedOption.value || EKS_POLICIES[0].value)}
            options={EKS_POLICIES}
          />
        </FormField>
      </Modal>
    </SpaceBetween>
  );
}
