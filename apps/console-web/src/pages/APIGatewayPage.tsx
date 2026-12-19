import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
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
import Table from "@cloudscape-design/components/table";
import { fetchEdgeOverview } from "../api";
import { awsRest } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

export function APIGatewayPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "http" ? "http" : "rest";
  const q = useQuery({ queryKey: ["edge", activeRegion], queryFn: () => fetchEdgeOverview(activeRegion) });

  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("");
  const [desc, setDesc] = useState("");
  const [stageName, setStageName] = useState("prod");
  const [routeKey, setRouteKey] = useState("GET /hello");
  const [busy, setBusy] = useState(false);

  const restApis = q.data?.rest_apis ?? [];
  const httpApis = q.data?.http_apis ?? [];
  const restCol = useResourceCollection({
    items: restApis,
    filterText: (a) => `${a.name || ""} ${a.id || ""} ${a.description || ""}`,
  });
  const httpCol = useResourceCollection({
    items: httpApis,
    filterText: (a) => `${a.name || ""} ${a.apiId || ""} ${a.protocolType || ""} ${a.apiEndpoint || ""}`,
  });

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      qc.invalidateQueries({ queryKey: ["edge"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    setSelectedId(null);
    clearSplitPanel();
  }, [view, clearSplitPanel]);

  useEffect(() => {
    if (!selectedId) {
      clearSplitPanel();
      return;
    }
    if (view === "rest") {
      const api = restApis.find((a) => a.id === selectedId);
      if (!api?.id) { clearSplitPanel(); return; }
      setSplitPanel({
        header: `REST API: ${api.name || api.id}`,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs columns={2} items={[{ label: "API ID", value: api.id }, { label: "Description", value: api.description || "—" }]} />
            <SpaceBetween direction="horizontal" size="xs">
              <Input value={stageName} onChange={({ detail }) => setStageName(detail.value)} placeholder="Stage name" />
              <Button variant="primary" onClick={() => run(`Deployed ${api.id} to ${stageName}`, () => awsRest("apigateway", "CreateDeployment", "POST", `/restapis/${encodeURIComponent(api.id!)}/deployments`, { region: activeRegion, body: { stageName } }))}>
                Deploy stage
              </Button>
            </SpaceBetween>
          </SpaceBetween>
        ),
      });
    } else {
      const api = httpApis.find((a) => a.apiId === selectedId);
      if (!api?.apiId) { clearSplitPanel(); return; }
      setSplitPanel({
        header: `HTTP API: ${api.name || api.apiId}`,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs columns={3} items={[{ label: "API ID", value: api.apiId }, { label: "Protocol", value: api.protocolType || "HTTP" }, { label: "Endpoint", value: api.apiEndpoint || "—" }]} />
            <SpaceBetween direction="horizontal" size="xs">
              <Input value={routeKey} onChange={({ detail }) => setRouteKey(detail.value)} placeholder="GET /items" />
              <Button onClick={() => run("Created route", () => awsRest("apigateway", "CreateRoute", "POST", `/v2/apis/${encodeURIComponent(api.apiId!)}/routes`, { region: activeRegion, body: { routeKey } }))}>
                Add route
              </Button>
              <Button onClick={() => run("Created stage", () => awsRest("apigateway", "CreateStage", "POST", `/v2/apis/${encodeURIComponent(api.apiId!)}/stages`, { region: activeRegion, body: { stageName, autoDeploy: true } }))}>
                Create stage
              </Button>
            </SpaceBetween>
          </SpaceBetween>
        ),
      });
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedId, view, q.data, stageName, routeKey, activeRegion]);

  return (
    <SpaceBetween size="l">
      {view === "rest" ? (
        <Table
          loading={q.isLoading}
          selectionType="single"
          selectedItems={restApis.filter((a) => a.id === selectedId)}
          onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.id || null)}
          trackBy="id"
          header={
            <Header
              variant="h1"
              counter={`(${restCol.filteredItems.length}/${restApis.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => q.refetch()} />
                  <Button disabled={!selectedId} onClick={() => selectedId && run("Deleted REST API", () => awsRest("apigateway", "DeleteRestApi", "DELETE", `/restapis/${encodeURIComponent(selectedId)}`, { region: activeRegion }))}>Delete</Button>
                  <Button variant="primary" onClick={() => { setName(""); setDesc(""); setCreateOpen(true); }}>Create REST API</Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="apigateway" size="md" /><span>REST APIs (v1)</span></span>
            </Header>
          }
          filter={restCol.filterControl("Filter REST APIs")}
          pagination={restCol.paginationControl()}
          preferences={restCol.preferencesControl()}
          items={restCol.pageItems}
          columnDefinitions={[
            { id: "name", header: "Name", cell: (a) => <ResourceLabel type="api"><Link onFollow={() => setSelectedId(a.id || null)}>{a.name || a.id}</Link></ResourceLabel> },
            { id: "id", header: "ID", cell: (a) => <span className="aws-mono">{a.id}</span> },
            { id: "desc", header: "Description", cell: (a) => a.description || "—" },
          ]}
          empty={<Box textAlign="center">No REST APIs yet.</Box>}
        />
      ) : (
        <Table
          loading={q.isLoading}
          selectionType="single"
          selectedItems={httpApis.filter((a) => a.apiId === selectedId)}
          onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.apiId || null)}
          trackBy="apiId"
          header={
            <Header
              variant="h1"
              counter={`(${httpCol.filteredItems.length}/${httpApis.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => q.refetch()} />
                  <Button disabled={!selectedId} onClick={() => selectedId && run("Deleted HTTP API", () => awsRest("apigateway", "DeleteApi", "DELETE", `/v2/apis/${encodeURIComponent(selectedId)}`, { region: activeRegion }))}>Delete</Button>
                  <Button variant="primary" onClick={() => { setName(""); setCreateOpen(true); }}>Create HTTP API</Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="apigateway" size="md" /><span>HTTP APIs (v2)</span></span>
            </Header>
          }
          filter={httpCol.filterControl("Filter HTTP APIs")}
          pagination={httpCol.paginationControl()}
          preferences={httpCol.preferencesControl()}
          items={httpCol.pageItems}
          columnDefinitions={[
            { id: "name", header: "Name", cell: (a) => <ResourceLabel type="api"><Link onFollow={() => setSelectedId(a.apiId || null)}>{a.name || a.apiId}</Link></ResourceLabel> },
            { id: "id", header: "API ID", cell: (a) => <span className="aws-mono">{a.apiId}</span> },
            { id: "proto", header: "Protocol", cell: (a) => a.protocolType || "HTTP" },
            { id: "ep", header: "Endpoint", cell: (a) => a.apiEndpoint || "—" },
          ]}
          empty={<Box textAlign="center">No HTTP APIs yet.</Box>}
        />
      )}

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header={view === "rest" ? "Create REST API" : "Create HTTP API"}
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setCreateOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run(`Created ${view === "rest" ? "REST" : "HTTP"} API`, async () => { if (view === "rest") { await awsRest("apigateway", "CreateRestApi", "POST", "/restapis", { region: activeRegion, body: { name: name.trim(), description: desc.trim() } }); } else { await awsRest("apigateway", "CreateApi", "POST", "/v2/apis", { region: activeRegion, body: { name: name.trim(), protocolType: "HTTP" } }); } setCreateOpen(false); })}>Create</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="API name"><Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="orders-api" /></FormField>
          {view === "rest" && (
            <FormField label="Description"><Input value={desc} onChange={({ detail }) => setDesc(detail.value)} /></FormField>
          )}
          {view === "http" && (
            <FormField label="Protocol"><Select selectedOption={{ value: "HTTP", label: "HTTP" }} onChange={() => {}} options={[{ value: "HTTP", label: "HTTP" }]} /></FormField>
          )}
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
