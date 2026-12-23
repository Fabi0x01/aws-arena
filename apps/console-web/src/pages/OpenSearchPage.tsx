import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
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
import Tabs from "@cloudscape-design/components/tabs";
import { fetchOpenSearchOverview, type OpenSearchDomain } from "../api";
import { awsRest } from "../awsClient";
import { CodeEditorPanel } from "../components/CodeEditorPanel";
import { ResourceLabel } from "../components/ResourceTable";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";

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
  useLayoutContentType("table");

  const q = useQuery({
    queryKey: ["opensearch-overview", activeRegion],
    queryFn: () => fetchOpenSearchOverview(activeRegion),
  });
  const domains = q.data?.domains ?? [];

  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;
  const selectDomainRef = useRef<((items: readonly OpenSearchDomain[]) => void) | null>(null);
  const [deleteDomainsModal, setDeleteDomainsModal] = useState<OpenSearchDomain[] | null>(null);

  const domColumns = useMemo<AwsColumnDef<OpenSearchDomain>[]>(
    () => [
      {
        id: "name",
        header: "Domain name",
        alwaysVisible: true,
        sortValue: (d) => d.DomainName,
        cell: (d) => (
          <Link href={`#opensearch/domains/${encodeURIComponent(d.DomainName)}`} onFollow={(e) => { e.preventDefault(); selectDomainRef.current?.([d]); setPanelOpenNonce((n) => n + 1); }}>
            <ResourceLabel type="opensearch-domain" name={d.DomainName} />
          </Link>
        ),
      },
      { id: "engine", header: "Engine", sortValue: (d) => d.EngineVersion || "", cell: (d) => d.EngineVersion || "—" },
      {
        id: "status",
        header: "Status",
        sortValue: (d) => (d.Deleted ? "Deleted" : d.Processing ? "Processing" : "Active"),
        cell: (d) => d.Deleted ? <StatusIndicator type="error">Deleted</StatusIndicator> : d.Processing ? <StatusIndicator type="in-progress">Processing</StatusIndicator> : <StatusIndicator type="success">Active</StatusIndicator>,
      },
      { id: "nodes", header: "Cluster", cell: (d) => `${d.ClusterConfig?.InstanceType || "—"} × ${d.ClusterConfig?.InstanceCount ?? 0}` },
      { id: "ebs", header: "EBS", sortValue: (d) => d.EBSOptions?.VolumeSize ?? 0, cell: (d) => (d.EBSOptions?.EBSEnabled ? `${d.EBSOptions.VolumeSize ?? 0} GiB` : "—") },
      { id: "endpoint", header: "Endpoint", sortValue: (d) => d.Endpoint || "", cell: (d) => <AwsCopyableValue value={d.Endpoint} copyLabel="Endpoint" /> },
    ],
    [],
  );

  const col = useAwsCollection<OpenSearchDomain>({
    items: domains,
    columnDefinitions: domColumns,
    trackBy: (d) => d.DomainName,
    storageKey: "opensearch.domains",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter domains",
    filteringProperties: [
      { key: "name", propertyLabel: "Domain name", getValue: (d) => d.DomainName },
      { key: "engine", propertyLabel: "Engine", getValue: (d) => d.EngineVersion },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No domains",
    emptySubtitle: "No OpenSearch domains found.",
    tableLabel: "OpenSearch domains",
  });
  selectDomainRef.current = col.setSelectedItems;

  const selectedDomain: OpenSearchDomain | undefined = col.selectedItems.length === 1 ? col.selectedItems[0] : undefined;
  const selectedName = selectedDomain?.DomainName ?? null;
  const setSelectedName = (n: string | null) => {
    if (!n) { col.setSelectedItems([]); return; }
    const found = domains.find((d) => d.DomainName === n);
    col.setSelectedItems(found ? [found] : []);
  };

  const [createOpen, setCreateOpen] = useState(false);
  const [domName, setDomName] = useState("");
  const [engine, setEngine] = useState("OpenSearch_2.11");
  const [instType, setInstType] = useState("t3.small.search");
  const [instCount, setInstCount] = useState("1");
  const [ebsSize, setEbsSize] = useState("10");

  const [editOpen, setEditOpen] = useState(false);
  const [editCount, setEditCount] = useState("1");
  const [devMethod, setDevMethod] = useState("GET");
  const [devPath, setDevPath] = useState("/logs/_search?q=arena");
  const [devBody, setDevBody] = useState('{\n  "query": { "match_all": {} }\n}');
  const [explorerOut, setExplorerOut] = useState("");
  const [indicesRows, setIndicesRows] = useState<Array<{ index?: string; health?: string; status?: string; "docs.count"?: string; "store.size"?: string }>>([]);
  const [indicesErr, setIndicesErr] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const refresh = () => qc.invalidateQueries({ queryKey: ["opensearch-overview"] });

  const loadIndices = async (dom: OpenSearchDomain) => {
    const host = dom.Endpoint || `${dom.DomainName.toLowerCase()}.opensearch.ingress.localhost`;
    setIndicesErr(null);
    try {
      const r = await fetch(`http://${host}:8080/_cat/indices?format=json`);
      const text = await r.text();
      if (!r.ok) {
        setIndicesErr(`HTTP ${r.status}: ${text}`);
        setIndicesRows([]);
        return;
      }
      const parsed = JSON.parse(text);
      setIndicesRows(Array.isArray(parsed) ? parsed : []);
    } catch (e) {
      setIndicesErr(String(e));
      setIndicesRows([]);
    }
  };

  useEffect(() => {
    if (!selectedDomain) {
      clearSplitPanel();
      return;
    }
    const host = selectedDomain.Endpoint || `${selectedDomain.DomainName.toLowerCase()}.opensearch.ingress.localhost`;
    setSplitPanel({
      header: selectedDomain.DomainName,
      open: splitOpenRef.current || panelOpenNonce > 0,
      content: (
        <Tabs
          tabs={[
            {
              id: "details",
              label: "Details",
              content: (
                <SpaceBetween size="m">
                  <KeyValuePairs
                    columns={2}
                    items={[
                      { label: "ARN", value: selectedDomain.ARN || "—" },
                      { label: "Engine version", value: selectedDomain.EngineVersion || "—" },
                      { label: "Endpoint", value: <AwsCopyableValue value={selectedDomain.Endpoint || selectedDomain.Endpoints?.vpc || "Pending"} copyLabel="Endpoint" /> },
                      { label: "Search example", value: <AwsCopyableValue value={`curl http://${host}/_search`} copyLabel="OpenSearch curl" /> },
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
                    <Button disabled={busy || Boolean(selectedDomain.Deleted)} onClick={() => setDeleteDomainsModal([selectedDomain])}>
                      Delete domain
                    </Button>
                  </SpaceBetween>
                </SpaceBetween>
              ),
            },
            {
              id: "indices",
              label: `Indices (${indicesRows.length})`,
              content: (
                <SpaceBetween size="s">
                  <Box float="right">
                    <Button iconName="refresh" onClick={() => void loadIndices(selectedDomain)}>Refresh indices</Button>
                  </Box>
                  {indicesErr && <Alert type="warning">{indicesErr}</Alert>}
                  <Table
                    variant="embedded"
                    items={indicesRows}
                    columnDefinitions={[
                      { id: "index", header: "Index", cell: (r) => r.index || "—" },
                      { id: "health", header: "Health", cell: (r) => <StatusIndicator type={r.health === "green" ? "success" : r.health === "red" ? "error" : "warning"}>{r.health || "unknown"}</StatusIndicator> },
                      { id: "status", header: "Status", cell: (r) => r.status || "open" },
                      { id: "docs", header: "Docs count", cell: (r) => r["docs.count"] ?? "0" },
                      { id: "size", header: "Store size", cell: (r) => r["store.size"] ?? "—" },
                    ]}
                    empty={<Box color="text-body-secondary">Click &quot;Refresh indices&quot; to inspect domain indices.</Box>}
                  />
                </SpaceBetween>
              ),
            },
            {
              id: "devtools",
              label: "Dev Tools",
              content: (
                <SpaceBetween size="s">
                  <ColumnLayout columns={2}>
                    <FormField label="HTTP method">
                      <Select
                        selectedOption={{ value: devMethod, label: devMethod }}
                        onChange={({ detail }) => setDevMethod(detail.selectedOption.value || "GET")}
                        options={[
                          { value: "GET", label: "GET" },
                          { value: "POST", label: "POST" },
                          { value: "PUT", label: "PUT" },
                          { value: "DELETE", label: "DELETE" },
                        ]}
                      />
                    </FormField>
                    <FormField label="Request path">
                      <Input value={devPath} onChange={({ detail }) => setDevPath(detail.value)} placeholder="/logs/_search" />
                    </FormField>
                  </ColumnLayout>
                  {(devMethod === "POST" || devMethod === "PUT") && (
                    <FormField label="Request body (JSON)">
                      <CodeEditorPanel value={devBody} language="json" onChange={setDevBody} rows={6} ariaLabel="OpenSearch request JSON" />
                    </FormField>
                  )}
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button
                      variant="primary"
                      onClick={async () => {
                        const cleanPath = devPath.startsWith("/") ? devPath : `/${devPath}`;
                        const url = `http://${host}:8080${cleanPath}`;
                        try {
                          const r = await fetch(url, {
                            method: devMethod,
                            headers: devMethod === "POST" || devMethod === "PUT" ? { "Content-Type": "application/json" } : undefined,
                            body: devMethod === "POST" || devMethod === "PUT" ? devBody : undefined,
                          });
                          const raw = await r.text();
                          let formatted = raw;
                          try { formatted = JSON.stringify(JSON.parse(raw), null, 2); } catch { /* leave raw */ }
                          setExplorerOut(formatted || `HTTP ${r.status}`);
                        } catch (e) { setExplorerOut(`Error: ${String(e)}`); }
                      }}
                    >
                      Execute
                    </Button>
                    <Button onClick={() => void loadIndices(selectedDomain)}>List indices</Button>
                  </SpaceBetween>
                  {explorerOut && (
                    <FormField label="Response">
                      <CodeEditorPanel readOnly language="json" value={explorerOut} rows={8} ariaLabel="OpenSearch response JSON" />
                    </FormField>
                  )}
                </SpaceBetween>
              ),
            },
          ]}
        />
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedName, domains, panelOpenNonce, busy, activeRegion, devMethod, devPath, devBody, explorerOut, indicesRows, indicesErr]);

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

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create domain"
        description="Deploy a managed OpenSearch domain for search and log analytics."
        service="opensearch"
        view="domains"
        iconId="opensearch"
        submitLabel="Create domain"
        loading={busy}
        submitDisabled={!domName.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
        summary={
          <Container header={<Header variant="h2">Domain summary</Header>}>
            <KeyValuePairs
              items={[
                { label: "Domain name", value: domName.trim() || "—" },
                { label: "Engine", value: engine },
                { label: "Instance type", value: instType },
                { label: "Instance count", value: instCount },
                { label: "EBS volume", value: `${ebsSize} GiB` },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Domain configuration</Header>}>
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
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2">Cluster &amp; storage</Header>}>
          <ColumnLayout columns={3}>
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
          </ColumnLayout>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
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

      <Table<OpenSearchDomain>
        {...col.tableProps}
        stickyHeader={false}
        onSelectionChange={({ detail }) => {
          col.setSelectedItems(detail.selectedItems);
          if (detail.selectedItems.length === 1) setPanelOpenNonce((n) => n + 1);
        }}
        header={
          <Header
            variant="h1"
            counter={col.headerCounter}
            info={<AwsInfoLink service="opensearch" view="domains" />}
            description="Managed OpenSearch clusters for search and log analytics"
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => refresh()} />
                <ButtonDropdown
                  disabled={col.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteDomainsModal([...col.selectedItems]);
                  }}
                  items={[{ id: "delete", text: col.selectedItems.length > 1 ? `Delete (${col.selectedItems.length})` : "Delete" }]}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => { setDomName(""); setEngine("OpenSearch_2.11"); setInstType("t3.small.search"); setInstCount("1"); setEbsSize("10"); setCreateOpen(true); }}>
                  Create domain
                </Button>
              </SpaceBetween>
            }
          >
            Domains
          </Header>
        }
      />
      <AwsConfirmDeleteModal
        visible={deleteDomainsModal !== null}
        title={`Delete domain${(deleteDomainsModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="domain"
        resourceNames={(deleteDomainsModal ?? []).map((d) => d.DomainName)}
        confirmWord={(deleteDomainsModal?.length ?? 0) === 1 ? deleteDomainsModal![0].DomainName : "delete"}
        loading={busy}
        onDismiss={() => setDeleteDomainsModal(null)}
        onConfirm={async () => {
          const items = deleteDomainsModal ?? [];
          if (items.length === 0) return;
          setBusy(true);
          try {
            for (const d of items) {
              await awsRest("es", "DeleteDomain", "DELETE", `/2021-01-01/opensearch/domain/${encodeURIComponent(d.DomainName)}`, { region: activeRegion });
            }
            notifySuccess(`Deleted ${items.length} domain(s)`);
            col.setSelectedItems([]);
            setDeleteDomainsModal(null);
            await refresh();
          } catch (e) {
            notifyError("DeleteDomain failed", (e as Error).message);
          } finally {
            setBusy(false);
          }
        }}
      />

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
