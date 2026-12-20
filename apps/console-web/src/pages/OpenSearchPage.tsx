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
import { fetchOpenSearchOverview, type OpenSearchDomain } from "../api";
import { awsRest } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

const ENGINES = [
  { value: "OpenSearch_2.11", label: "OpenSearch 2.11" },
  { value: "OpenSearch_2.9", label: "OpenSearch 2.9" },
  { value: "OpenSearch_2.7", label: "OpenSearch 2.7" },
];

const INSTANCE_TYPES = [
  { value: "t3.small.search", label: "t3.small.search" },
  { value: "t3.medium.search", label: "t3.medium.search" },
  { value: "r6g.large.search", label: "r6g.large.search" },
];

export function OpenSearchPage() {
  const { activeRegion, setSplitPanel, clearSplitPanel, splitPanelOpen } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  const q = useQuery({
    queryKey: ["opensearch-overview", activeRegion],
    queryFn: () => fetchOpenSearchOverview(activeRegion),
  });
  const domains = q.data?.domains ?? [];

  const col = useResourceCollection({
    items: domains,
    filterText: (d) => `${d.DomainName} ${d.EngineVersion ?? ""} ${d.Endpoint ?? ""}`,
    resetKey: activeRegion,
  });

  const [selectedName, setSelectedName] = useState<string | null>(null);
  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;

  const [createOpen, setCreateOpen] = useState(false);
  const [domName, setDomName] = useState("");
  const [engine, setEngine] = useState("OpenSearch_2.11");
  const [instType, setInstType] = useState("t3.small.search");
  const [instCount, setInstCount] = useState("1");
  const [ebsSize, setEbsSize] = useState("10");

  const [editOpen, setEditOpen] = useState(false);
  const [editCount, setEditCount] = useState("1");
  const [busy, setBusy] = useState(false);

  const refresh = () => qc.invalidateQueries({ queryKey: ["opensearch-overview"] });
  const selectedDomain: OpenSearchDomain | undefined = selectedName
    ? domains.find((d) => d.DomainName === selectedName)
    : undefined;

  useEffect(() => {
    if (!selectedDomain) {
      clearSplitPanel();
      return;
    }
    setSplitPanel({
      header: selectedDomain.DomainName,
      open: splitOpenRef.current || panelOpenNonce > 0,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={2}
            items={[
              { label: "ARN", value: selectedDomain.ARN || "—" },
              { label: "Engine version", value: selectedDomain.EngineVersion || "—" },
              { label: "Endpoint", value: selectedDomain.Endpoint || selectedDomain.Endpoints?.vpc || "Pending" },
              {
                label: "Cluster config",
                value: `${selectedDomain.ClusterConfig?.InstanceType || "—"} × ${selectedDomain.ClusterConfig?.InstanceCount ?? 0}`,
              },
              {
                label: "EBS storage",
                value: selectedDomain.EBSOptions?.EBSEnabled
                  ? `${selectedDomain.EBSOptions.VolumeType || "gp3"} (${selectedDomain.EBSOptions.VolumeSize ?? 0} GiB)`
                  : "Disabled",
              },
              {
                label: "Status",
                value: selectedDomain.Deleted ? (
                  <StatusIndicator type="error">Deleted</StatusIndicator>
                ) : selectedDomain.Processing ? (
                  <StatusIndicator type="in-progress">Processing</StatusIndicator>
                ) : (
                  <StatusIndicator type="success">Active</StatusIndicator>
                ),
              },
            ]}
          />
          <SpaceBetween direction="horizontal" size="xs">
            <Button
              disabled={Boolean(selectedDomain.Deleted)}
              onClick={() => {
                setEditCount(String(selectedDomain.ClusterConfig?.InstanceCount ?? 1));
                setEditOpen(true);
              }}
            >
              Edit cluster config
            </Button>
            <Button disabled={busy || Boolean(selectedDomain.Deleted)} onClick={() => handleDelete(selectedDomain)}>
              Delete domain
            </Button>
          </SpaceBetween>
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedName, domains, panelOpenNonce, busy, activeRegion]);

  const handleCreate = async () => {
    setBusy(true);
    try {
      await awsRest("es", "CreateDomain", "POST", "/2021-01-01/opensearch/domain", {
        region: activeRegion,
        body: {
          DomainName: domName.trim(),
          EngineVersion: engine,
          ClusterConfig: {
            InstanceType: instType,
            InstanceCount: Math.max(1, Number.parseInt(instCount, 10) || 1),
          },
          EBSOptions: {
            EBSEnabled: true,
            VolumeType: "gp3",
            VolumeSize: Math.max(10, Number.parseInt(ebsSize, 10) || 10),
          },
        },
        parseJson: true,
      });
      notifySuccess(`Created OpenSearch domain ${domName.trim()}`);
      setCreateOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateDomain failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleUpdate = async () => {
    if (!selectedDomain) return;
    setBusy(true);
    try {
      await awsRest(
        "es",
        "UpdateDomainConfig",
        "POST",
        `/2021-01-01/opensearch/domain/${encodeURIComponent(selectedDomain.DomainName)}/config`,
        {
          region: activeRegion,
          body: {
            ClusterConfig: {
              InstanceCount: Math.max(1, Number.parseInt(editCount, 10) || 1),
            },
          },
          parseJson: true,
        },
      );
      notifySuccess(`Updated ${selectedDomain.DomainName}`);
      setEditOpen(false);
      await refresh();
    } catch (e) {
      notifyError("UpdateDomainConfig failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async (d: OpenSearchDomain) => {
    setBusy(true);
    try {
      await awsRest(
        "es",
        "DeleteDomain",
        "DELETE",
        `/2021-01-01/opensearch/domain/${encodeURIComponent(d.DomainName)}`,
        { region: activeRegion },
      );
      notifySuccess(`Deleted domain ${d.DomainName}`);
      if (selectedName === d.DomainName) setSelectedName(null);
      await refresh();
    } catch (e) {
      notifyError("DeleteDomain failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const errors = Object.entries(q.data?.errors ?? {});

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Managed OpenSearch clusters for search and log analytics"
        actions={<Button iconName="refresh" onClick={() => refresh()}>Refresh</Button>}
      >
        <span style={{ display: "inline-flex", alignItems: "center", gap: 10 }}>
          <ServiceIcon id="opensearch" size="md" />
          Amazon OpenSearch Service
        </span>
      </Header>

      {q.data?.truncated && <Alert type="warning">Results were truncated (max 25 domains).</Alert>}
      {errors.length > 0 && (
        <Alert type="warning" header="Some OpenSearch API calls returned errors">
          {errors.map(([k, v]) => (
            <div key={k}>
              <strong>{k}:</strong> {v}
            </div>
          ))}
        </Alert>
      )}

      <Table
        loading={q.isLoading}
        items={col.pageItems}
        filter={col.filterControl()} pagination={col.paginationControl()} preferences={col.preferencesControl()}
        selectionType="single"
        selectedItems={selectedDomain ? [selectedDomain] : []}
        onSelectionChange={({ detail }) => {
          const d = detail.selectedItems[0];
          setSelectedName(d?.DomainName ?? null);
          if (d) setPanelOpenNonce((n) => n + 1);
        }}
        header={
          <Header
            counter={`(${domains.length})`}
            actions={
              <Button
                variant="primary"
                onClick={() => {
                  setDomName("");
                  setEngine("OpenSearch_2.11");
                  setInstType("t3.small.search");
                  setInstCount("1");
                  setEbsSize("10");
                  setCreateOpen(true);
                }}
              >
                Create domain
              </Button>
            }
          >
            Domains
          </Header>
        }
        columnDefinitions={[
          {
            id: "name",
            header: "Domain name",
            cell: (d) => (
              <Link
                href={`#opensearch/domains/${encodeURIComponent(d.DomainName)}`}
                onFollow={(e) => {
                  e.preventDefault();
                  setSelectedName(d.DomainName);
                  setPanelOpenNonce((n) => n + 1);
                }}
              >
                <ResourceLabel type="opensearch-domain" name={d.DomainName} />
              </Link>
            ),
          },
          { id: "engine", header: "Engine", cell: (d) => d.EngineVersion || "—" },
          {
            id: "status",
            header: "Status",
            cell: (d) =>
              d.Deleted ? (
                <StatusIndicator type="error">Deleted</StatusIndicator>
              ) : d.Processing ? (
                <StatusIndicator type="in-progress">Processing</StatusIndicator>
              ) : (
                <StatusIndicator type="success">Active</StatusIndicator>
              ),
          },
          {
            id: "nodes",
            header: "Cluster",
            cell: (d) => `${d.ClusterConfig?.InstanceType || "—"} × ${d.ClusterConfig?.InstanceCount ?? 0}`,
          },
          {
            id: "ebs",
            header: "EBS",
            cell: (d) => (d.EBSOptions?.EBSEnabled ? `${d.EBSOptions.VolumeSize ?? 0} GiB` : "—"),
          },
          { id: "endpoint", header: "Endpoint", cell: (d) => d.Endpoint || "—" },
          {
            id: "actions",
            header: "Actions",
            cell: (d) => (
              <Button variant="inline-link" disabled={busy || Boolean(d.Deleted)} onClick={() => handleDelete(d)}>
                Delete
              </Button>
            ),
          },
        ]}
        empty={<Box color="text-body-secondary">No OpenSearch domains found.</Box>}
      />

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create OpenSearch domain"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setCreateOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} disabled={!domName.trim()} onClick={handleCreate}>
                Create domain
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Domain name">
            <Input value={domName} onChange={({ detail }) => setDomName(detail.value)} placeholder="logs-search" />
          </FormField>
          <FormField label="Engine version">
            <Select
              selectedOption={ENGINES.find((e) => e.value === engine) || ENGINES[0]}
              onChange={({ detail }) => setEngine(detail.selectedOption.value || "OpenSearch_2.11")}
              options={ENGINES}
            />
          </FormField>
          <FormField label="Instance type">
            <Select
              selectedOption={INSTANCE_TYPES.find((e) => e.value === instType) || INSTANCE_TYPES[0]}
              onChange={({ detail }) => setInstType(detail.selectedOption.value || "t3.small.search")}
              options={INSTANCE_TYPES}
            />
          </FormField>
          <FormField label="Instance count">
            <Input type="number" value={instCount} onChange={({ detail }) => setInstCount(detail.value)} />
          </FormField>
          <FormField label="EBS volume size (GiB)">
            <Input type="number" value={ebsSize} onChange={({ detail }) => setEbsSize(detail.value)} />
          </FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={editOpen}
        onDismiss={() => setEditOpen(false)}
        header={`Update ${selectedDomain?.DomainName ?? ""}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setEditOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} onClick={handleUpdate}>
                Save changes
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="Instance count">
          <Input type="number" value={editCount} onChange={({ detail }) => setEditCount(detail.value)} />
        </FormField>
      </Modal>
    </SpaceBetween>
  );
}
