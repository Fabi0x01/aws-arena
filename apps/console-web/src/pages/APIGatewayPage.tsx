import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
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
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import {
  fetchAPIGatewayHttpDetail,
  fetchAPIGatewayRestDetail,
  fetchEdgeOverview,
} from "../api";
import { awsRest, prettyJson } from "../awsClient";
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
import { ServiceIcon } from "../icons/ServiceIcons";

interface RestApiRow {
  id?: string;
  name?: string;
  description?: string;
}

interface HttpApiRow {
  apiId?: string;
  name?: string;
  protocolType?: string;
  apiEndpoint?: string;
}

interface APIKeyItem {
  id?: string;
  name?: string;
  enabled?: boolean;
  value?: string;
}

interface UsagePlanItem {
  id?: string;
  name?: string;
  description?: string;
}

export function APIGatewayPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "http" ? "http" : route.view === "keys" ? "keys" : "rest";
  useLayoutContentType(view === "keys" ? "default" : "table");
  const q = useQuery({ queryKey: ["edge", activeRegion], queryFn: () => fetchEdgeOverview(activeRegion) });

  const lastDeepLinkRef = useRef<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("");
  const [desc, setDesc] = useState("");
  const [stageName, setStageName] = useState("prod");
  const [busy, setBusy] = useState(false);
  const [deleteModal, setDeleteModal] = useState<
    | { kind: "rest"; items: RestApiRow[] }
    | { kind: "http"; items: HttpApiRow[] }
    | { kind: "keys"; items: APIKeyItem[] }
    | { kind: "plans"; items: UsagePlanItem[] }
    | null
  >(null);

  const restApis = (q.data?.rest_apis ?? []) as RestApiRow[];
  const httpApis = (q.data?.http_apis ?? []) as HttpApiRow[];

  const restSelectRef = useRef<((items: readonly RestApiRow[]) => void) | null>(null);
  const httpSelectRef = useRef<((items: readonly HttpApiRow[]) => void) | null>(null);

  const restColumns = useMemo<AwsColumnDef<RestApiRow>[]>(
    () => [
      {
        id: "name",
        header: "Name",
        alwaysVisible: true,
        sortValue: (a) => a.name || a.id || "",
        cell: (a) => <ResourceLabel type="api"><Link onFollow={() => restSelectRef.current?.([a])}>{a.name || a.id}</Link></ResourceLabel>,
      },
      {
        id: "id",
        header: "ID",
        sortValue: (a) => a.id || "",
        cell: (a) => <AwsCopyableValue value={a.id} copyLabel="API ID" />,
      },
      {
        id: "desc",
        header: "Description",
        sortValue: (a) => a.description || "",
        cell: (a) => a.description || "—",
      },
    ],
    [],
  );

  const httpColumns = useMemo<AwsColumnDef<HttpApiRow>[]>(
    () => [
      {
        id: "name",
        header: "Name",
        alwaysVisible: true,
        sortValue: (a) => a.name || a.apiId || "",
        cell: (a) => <ResourceLabel type="api"><Link onFollow={() => httpSelectRef.current?.([a])}>{a.name || a.apiId}</Link></ResourceLabel>,
      },
      {
        id: "id",
        header: "API ID",
        sortValue: (a) => a.apiId || "",
        cell: (a) => <AwsCopyableValue value={a.apiId} copyLabel="API ID" />,
      },
      {
        id: "proto",
        header: "Protocol",
        sortValue: (a) => a.protocolType || "HTTP",
        cell: (a) => a.protocolType || "HTTP",
      },
      {
        id: "ep",
        header: "Endpoint",
        sortValue: (a) => a.apiEndpoint || "",
        cell: (a) => <AwsCopyableValue value={a.apiEndpoint} copyLabel="API Endpoint" />,
      },
    ],
    [],
  );

  const restCol = useAwsCollection<RestApiRow>({
    items: restApis,
    columnDefinitions: restColumns,
    trackBy: (a) => a.id || a.name || "",
    storageKey: "apigateway.rest",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter REST APIs",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (a) => a.name },
      { key: "id", propertyLabel: "API ID", getValue: (a) => a.id },
      { key: "description", propertyLabel: "Description", getValue: (a) => a.description },
    ],
    resetKey: `${activeRegion}:${view}`,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No REST APIs",
    emptySubtitle: "No REST APIs yet.",
    emptyAction: <Button variant="primary" onClick={() => { setName(""); setDesc(""); setCreateOpen(true); }}>Create API</Button>,
    tableLabel: "REST APIs",
  });

  const httpCol = useAwsCollection<HttpApiRow>({
    items: httpApis,
    columnDefinitions: httpColumns,
    trackBy: (a) => a.apiId || a.name || "",
    storageKey: "apigateway.http",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter HTTP APIs",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (a) => a.name },
      { key: "id", propertyLabel: "API ID", getValue: (a) => a.apiId },
      { key: "protocol", propertyLabel: "Protocol", getValue: (a) => a.protocolType || "HTTP" },
      { key: "endpoint", propertyLabel: "Endpoint", getValue: (a) => a.apiEndpoint },
    ],
    resetKey: `${activeRegion}:${view}`,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No HTTP APIs",
    emptySubtitle: "No HTTP APIs yet.",
    emptyAction: <Button variant="primary" onClick={() => { setName(""); setDesc(""); setCreateOpen(true); }}>Create API</Button>,
    tableLabel: "HTTP APIs",
  });

  restSelectRef.current = restCol.setSelectedItems;
  httpSelectRef.current = httpCol.setSelectedItems;

  const selectedId =
    view === "rest"
      ? (restCol.selectedItems.length === 1 ? (restCol.selectedItems[0].id || null) : null)
      : view === "http"
        ? (httpCol.selectedItems.length === 1 ? (httpCol.selectedItems[0].apiId || null) : null)
        : null;

  // REST v1 detail state
  const restDetailQ = useQuery({
    queryKey: ["apigw-rest-detail", activeRegion, selectedId],
    queryFn: () => fetchAPIGatewayRestDetail(selectedId!, activeRegion),
    enabled: view === "rest" && Boolean(selectedId) && restApis.some((a) => a.id === selectedId),
  });
  const [resPathPart, setResPathPart] = useState("items");
  const [resParentId, setResParentId] = useState("");
  const [methodResId, setMethodResId] = useState("");
  const [methodVerb, setMethodVerb] = useState("GET");
  const [intType, setIntType] = useState("MOCK");
  const [intUri, setIntUri] = useState("");
  const [authName, setAuthName] = useState("jwt-auth");
  const [authArn, setAuthArn] = useState("");
  const [testResult, setTestResult] = useState<string>("");
  const [liveMethod, setLiveMethod] = useState("GET");
  const [livePath, setLivePath] = useState("/prod/items");
  const [liveApiKey, setLiveApiKey] = useState("");
  const [liveAuthHdr, setLiveAuthHdr] = useState("");
  const [liveBody, setLiveBody] = useState("");
  const [liveResp, setLiveResp] = useState("");

  // HTTP v2 detail state
  const httpDetailQ = useQuery({
    queryKey: ["apigw-http-detail", activeRegion, selectedId],
    queryFn: () => fetchAPIGatewayHttpDetail(selectedId!, activeRegion),
    enabled: view === "http" && Boolean(selectedId) && httpApis.some((a) => a.apiId === selectedId),
  });
  const [routeKey, setRouteKey] = useState("GET /hello");
  const [routeTarget, setRouteTarget] = useState("");
  const [v2IntType, setV2IntType] = useState("HTTP_PROXY");
  const [v2IntUri, setV2IntUri] = useState("https://example.com");
  const [v2AuthName, setV2AuthName] = useState("http-auth");
  const [v2AuthIssuer, setV2AuthIssuer] = useState("https://cognito-idp.us-east-1.amazonaws.com/pool");
  const [v2AuthAud, setV2AuthAud] = useState("client-id");

  // API Keys & Usage Plans state
  const keysQ = useQuery({
    queryKey: ["apigw-keys", activeRegion],
    queryFn: async () => {
      const res = await awsRest<{ items?: APIKeyItem[]; item?: APIKeyItem[] }>("apigateway", "GetApiKeys", "GET", "/apikeys?includeValues=true", { region: activeRegion, parseJson: true });
      return res.items ?? res.item ?? [];
    },
    enabled: view === "keys",
  });
  const plansQ = useQuery({
    queryKey: ["apigw-plans", activeRegion],
    queryFn: async () => {
      const res = await awsRest<{ items?: UsagePlanItem[]; item?: UsagePlanItem[] }>("apigateway", "GetUsagePlans", "GET", "/usageplans", { region: activeRegion, parseJson: true });
      return res.items ?? res.item ?? [];
    },
    enabled: view === "keys",
  });
  const [keyName, setKeyName] = useState("");
  const [planName, setPlanName] = useState("");
  const [linkPlanId, setLinkPlanId] = useState("");
  const [linkKeyId, setLinkKeyId] = useState("");

  const keyColumns = useMemo<AwsColumnDef<APIKeyItem>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (k) => k.name || "", cell: (k) => k.name || "—" },
      { id: "id", header: "Key ID", sortValue: (k) => k.id || "", cell: (k) => <AwsCopyableValue value={k.id} copyLabel="Key ID" /> },
      { id: "val", header: "Value", sortValue: (k) => k.value || "", cell: (k) => <AwsCopyableValue value={k.value} copyLabel="Key value" /> },
    ],
    [],
  );

  const planColumns = useMemo<AwsColumnDef<UsagePlanItem>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (p) => p.name || "", cell: (p) => p.name || "—" },
      { id: "id", header: "Plan ID", sortValue: (p) => p.id || "", cell: (p) => <AwsCopyableValue value={p.id} copyLabel="Plan ID" /> },
      { id: "desc", header: "Description", sortValue: (p) => p.description || "", cell: (p) => p.description || "—" },
    ],
    [],
  );

  const keysCol = useAwsCollection<APIKeyItem>({
    items: keysQ.data ?? [],
    columnDefinitions: keyColumns,
    trackBy: (k) => k.id || k.name || "",
    storageKey: "apigateway.keys",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter API keys",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (k) => k.name },
      { key: "id", propertyLabel: "Key ID", getValue: (k) => k.id },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: keysQ.isLoading,
    emptyTitle: "No API keys",
    emptySubtitle: "No API keys yet.",
    tableLabel: "API keys",
  });

  const plansCol = useAwsCollection<UsagePlanItem>({
    items: plansQ.data ?? [],
    columnDefinitions: planColumns,
    trackBy: (p) => p.id || p.name || "",
    storageKey: "apigateway.plans",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter usage plans",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (p) => p.name },
      { key: "id", propertyLabel: "Plan ID", getValue: (p) => p.id },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: plansQ.isLoading,
    emptyTitle: "No usage plans",
    emptySubtitle: "No usage plans yet.",
    tableLabel: "Usage plans",
  });

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      qc.invalidateQueries({ queryKey: ["edge"] });
      qc.invalidateQueries({ queryKey: ["apigw-rest-detail"] });
      qc.invalidateQueries({ queryKey: ["apigw-http-detail"] });
      qc.invalidateQueries({ queryKey: ["apigw-keys"] });
      qc.invalidateQueries({ queryKey: ["apigw-plans"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    setResParentId("");
    setMethodResId("");
    setTestResult("");
    setLinkPlanId("");
    setLinkKeyId("");
    clearSplitPanel();
    restCol.setSelectedItems([]);
    httpCol.setSelectedItems([]);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, activeRegion, clearSplitPanel]);

  useEffect(() => {
    const rid = route.resourceId;
    if (!rid) {
      lastDeepLinkRef.current = null;
      return;
    }
    const key = `${activeRegion}:${view}:${rid}`;
    if (lastDeepLinkRef.current === key) return;
    if (view === "rest") {
      const match = restApis.find((a) => a.id === rid || a.name === rid);
      if (match?.id) {
        lastDeepLinkRef.current = key;
        restCol.setSelectedItems([match]);
      }
    } else if (view === "http") {
      const match = httpApis.find((a) => a.apiId === rid || a.name === rid);
      if (match?.apiId) {
        lastDeepLinkRef.current = key;
        httpCol.setSelectedItems([match]);
      }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [route.resourceId, view, activeRegion, restApis, httpApis]);

  useEffect(() => {
    setResParentId("");
    setMethodResId("");
    setTestResult("");
  }, [selectedId]);

  useEffect(() => {
    const firstRes = restDetailQ.data?.resources?.[0]?.id || "";
    if (firstRes && !resParentId) setResParentId(firstRes);
    if (firstRes && !methodResId) setMethodResId(firstRes);
  }, [restDetailQ.data, resParentId, methodResId]);

  useEffect(() => {
    if (!selectedId || view === "keys") {
      clearSplitPanel();
      return;
    }
    if (view === "rest") {
      const api = restApis.find((a) => a.id === selectedId);
      if (!api?.id) { clearSplitPanel(); return; }
      const detail = restDetailQ.data;
      const resources = detail?.resources ?? [];
      const stages = detail?.stages ?? [];
      const authorizers = detail?.authorizers ?? [];
      setSplitPanel({
        header: `REST API: ${api.name || api.id}`,
        content: (
          <Tabs
            tabs={[
              {
                id: "resources",
                label: `Resources (${resources.length})`,
                content: (
                  <SpaceBetween size="m">
                    <KeyValuePairs columns={2} items={[{ label: "API ID", value: <AwsCopyableValue value={api.id} copyLabel="API ID" /> }, { label: "Description", value: api.description || "—" }]} />
                    <Table
                      variant="embedded"
                      items={resources}
                      columnDefinitions={[
                        { id: "path", header: "Path", cell: (r) => <span className="aws-mono">{r.path || "/"}</span> },
                        { id: "id", header: "Resource ID", cell: (r) => <span className="aws-mono">{r.id || "—"}</span> },
                        { id: "methods", header: "Methods", cell: (r) => Object.keys(r.resourceMethods || {}).join(", ") || "—" },
                        {
                          id: "act",
                          header: "Actions",
                          cell: (r) =>
                            r.path === "/" ? "Root" : (
                              <Button
                                variant="inline-link"
                                onClick={() => r.id && run("Deleted resource", () => awsRest("apigateway", "DeleteResource", "DELETE", `/restapis/${encodeURIComponent(api.id!)}/resources/${encodeURIComponent(r.id!)}`, { region: activeRegion }))}
                              >
                                Delete
                              </Button>
                            ),
                        },
                      ]}
                      empty={<Box textAlign="center">No resources loaded.</Box>}
                    />
                    <ColumnLayout columns={3}>
                      <FormField label="Parent resource ID"><Input value={resParentId} onChange={({ detail: d }) => setResParentId(d.value)} placeholder="root-id" /></FormField>
                      <FormField label="Path part"><Input value={resPathPart} onChange={({ detail: d }) => setResPathPart(d.value)} placeholder="items" /></FormField>
                      <FormField label="Action">
                        <Button
                          disabled={!resParentId.trim() || !resPathPart.trim()}
                          onClick={() => run("Created resource", () => awsRest("apigateway", "CreateResource", "POST", `/restapis/${encodeURIComponent(api.id!)}/resources/${encodeURIComponent(resParentId.trim())}`, { region: activeRegion, body: { pathPart: resPathPart.trim() } }))}
                        >
                          Create resource
                        </Button>
                      </FormField>
                    </ColumnLayout>
                    <Container header={<Header variant="h3">Method, integration & test invoke</Header>}>
                      <SpaceBetween size="s">
                        <ColumnLayout columns={4}>
                          <FormField label="Resource ID"><Input value={methodResId} onChange={({ detail: d }) => setMethodResId(d.value)} placeholder="resource-id" /></FormField>
                          <FormField label="HTTP verb">
                            <Select selectedOption={{ value: methodVerb, label: methodVerb }} onChange={({ detail: d }) => setMethodVerb(d.selectedOption.value || "GET")} options={["GET", "POST", "PUT", "DELETE", "ANY"].map((v) => ({ value: v, label: v }))} />
                          </FormField>
                          <FormField label="Integration type">
                            <Select selectedOption={{ value: intType, label: intType }} onChange={({ detail: d }) => setIntType(d.selectedOption.value || "MOCK")} options={["MOCK", "HTTP_PROXY", "AWS_PROXY"].map((v) => ({ value: v, label: v }))} />
                          </FormField>
                          <FormField label="Integration URI"><Input value={intUri} onChange={({ detail: d }) => setIntUri(d.value)} placeholder="optional for MOCK" /></FormField>
                        </ColumnLayout>
                        <SpaceBetween direction="horizontal" size="xs">
                          <Button
                            disabled={!methodResId.trim()}
                            onClick={() => run("Put method", () => awsRest("apigateway", "PutMethod", "PUT", `/restapis/${encodeURIComponent(api.id!)}/resources/${encodeURIComponent(methodResId.trim())}/methods/${encodeURIComponent(methodVerb)}`, { region: activeRegion, body: { authorizationType: "NONE" } }))}
                          >
                            Put method
                          </Button>
                          <Button
                            disabled={!methodResId.trim()}
                            onClick={() => run("Put integration", async () => {
                              const base = `/restapis/${encodeURIComponent(api.id!)}/resources/${encodeURIComponent(methodResId.trim())}/methods/${encodeURIComponent(methodVerb)}`;
                              const payload: Record<string, unknown> = { type: intType };
                              if (intType === "MOCK") {
                                payload.requestTemplates = { "application/json": '{"statusCode":200}' };
                              } else {
                                payload.httpMethod = methodVerb === "ANY" ? "POST" : methodVerb;
                                payload.uri = intUri.trim();
                              }
                              await awsRest("apigateway", "PutIntegration", "PUT", `${base}/integration`, { region: activeRegion, body: payload });
                              await awsRest("apigateway", "PutMethodResponse", "PUT", `${base}/responses/200`, { region: activeRegion, body: { statusCode: "200" } });
                              await awsRest("apigateway", "PutIntegrationResponse", "PUT", `${base}/integration/responses/200`, { region: activeRegion, body: { statusCode: "200" } });
                            })}
                          >
                            Put integration + 200
                          </Button>
                          <Button
                            variant="primary"
                            disabled={!methodResId.trim()}
                            onClick={() => run("Test invoke succeeded", async () => {
                              const res = await awsRest("apigateway", "TestInvokeMethod", "POST", `/restapis/${encodeURIComponent(api.id!)}/resources/${encodeURIComponent(methodResId.trim())}/methods/${encodeURIComponent(methodVerb)}`, { region: activeRegion, body: {} });
                              setTestResult(typeof res === "string" ? res : prettyJson(res));
                            })}
                          >
                            Test invoke
                          </Button>
                          <Button
                            disabled={!methodResId.trim()}
                            onClick={() => run("Deleted method", () => awsRest("apigateway", "DeleteMethod", "DELETE", `/restapis/${encodeURIComponent(api.id!)}/resources/${encodeURIComponent(methodResId.trim())}/methods/${encodeURIComponent(methodVerb)}`, { region: activeRegion }))}
                          >
                            Delete method
                          </Button>
                        </SpaceBetween>
                        {testResult && <Textarea readOnly rows={4} value={prettyJson(testResult)} className="aws-code-editor" />}
                      </SpaceBetween>
                    </Container>
                  </SpaceBetween>
                ),
              },
              {
                id: "stages",
                label: `Stages (${stages.length})`,
                content: (
                  <SpaceBetween size="m">
                    <SpaceBetween direction="horizontal" size="xs">
                      <Input value={stageName} onChange={({ detail: d }) => setStageName(d.value)} placeholder="Stage name" />
                      <Button variant="primary" onClick={() => run(`Deployed ${api.id} to ${stageName}`, () => awsRest("apigateway", "CreateDeployment", "POST", `/restapis/${encodeURIComponent(api.id!)}/deployments`, { region: activeRegion, body: { stageName } }))}>
                        Deploy stage
                      </Button>
                    </SpaceBetween>
                    <Table
                      variant="embedded"
                      items={stages}
                      columnDefinitions={[
                        { id: "name", header: "Stage", cell: (s) => s.stageName || "—" },
                        { id: "dep", header: "Deployment ID", cell: (s) => <span className="aws-mono">{s.deploymentId || "—"}</span> },
                        {
                          id: "act",
                          header: "Action",
                          cell: (s) => s.stageName && (
                            <Button variant="inline-link" onClick={() => run("Deleted stage", () => awsRest("apigateway", "DeleteStage", "DELETE", `/restapis/${encodeURIComponent(api.id!)}/stages/${encodeURIComponent(s.stageName!)}`, { region: activeRegion }))}>
                              Delete
                            </Button>
                          ),
                        },
                      ]}
                      empty={<Box textAlign="center">No stages deployed.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
              {
                id: "authorizers",
                label: `Authorizers (${authorizers.length})`,
                content: (
                  <SpaceBetween size="m">
                    <ColumnLayout columns={3}>
                      <FormField label="Name"><Input value={authName} onChange={({ detail: d }) => setAuthName(d.value)} /></FormField>
                      <FormField label="Cognito User Pool ARN"><Input value={authArn} onChange={({ detail: d }) => setAuthArn(d.value)} placeholder="arn:aws:cognito-idp:..." /></FormField>
                      <FormField label="Action">
                        <Button
                          disabled={!authName.trim() || !authArn.trim()}
                          onClick={() => run("Created authorizer", () => awsRest("apigateway", "CreateAuthorizer", "POST", `/restapis/${encodeURIComponent(api.id!)}/authorizers`, { region: activeRegion, body: { name: authName.trim(), type: "COGNITO_USER_POOLS", providerARNs: [authArn.trim()], identitySource: "method.request.header.Authorization" } }))}
                        >
                          Add authorizer
                        </Button>
                      </FormField>
                    </ColumnLayout>
                    <Table
                      variant="embedded"
                      items={authorizers}
                      columnDefinitions={[
                        { id: "name", header: "Name", cell: (a) => a.name || "—" },
                        { id: "type", header: "Type", cell: (a) => a.type || "—" },
                        {
                          id: "act",
                          header: "Action",
                          cell: (a) => a.id && (
                            <Button variant="inline-link" onClick={() => run("Deleted authorizer", () => awsRest("apigateway", "DeleteAuthorizer", "DELETE", `/restapis/${encodeURIComponent(api.id!)}/authorizers/${encodeURIComponent(a.id!)}`, { region: activeRegion }))}>
                              Delete
                            </Button>
                          ),
                        },
                      ]}
                      empty={<Box textAlign="center">No authorizers configured.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
              {
                id: "live-test",
                label: "Test endpoint",
                content: (
                  <SpaceBetween size="s">
                    <Box fontSize="body-s" color="text-body-secondary">
                      Endpoint: <span className="aws-mono">http://{api.id}.apigw.ingress.localhost:8080</span>
                    </Box>
                    <ColumnLayout columns={2}>
                      <FormField label="Method">
                        <Select selectedOption={{ value: liveMethod, label: liveMethod }} onChange={({ detail: d }) => setLiveMethod(d.selectedOption.value || "GET")} options={["GET", "POST", "PUT", "DELETE"].map((v) => ({ value: v, label: v }))} />
                      </FormField>
                      <FormField label="Stage + path"><Input value={livePath} onChange={({ detail: d }) => setLivePath(d.value)} placeholder="/prod/items" /></FormField>
                      <FormField label="x-api-key (optional)"><Input value={liveApiKey} onChange={({ detail: d }) => setLiveApiKey(d.value)} /></FormField>
                      <FormField label="Authorization header (optional)"><Input value={liveAuthHdr} onChange={({ detail: d }) => setLiveAuthHdr(d.value)} placeholder="Bearer <jwt>" /></FormField>
                    </ColumnLayout>
                    {liveMethod !== "GET" && (
                      <FormField label="JSON body"><Textarea rows={3} value={liveBody} onChange={({ detail: d }) => setLiveBody(d.value)} /></FormField>
                    )}
                    <Button
                      variant="primary"
                      onClick={async () => {
                        const headers: Record<string, string> = {};
                        if (liveApiKey.trim()) headers["x-api-key"] = liveApiKey.trim();
                        if (liveAuthHdr.trim()) headers.Authorization = liveAuthHdr.trim();
                        if (liveMethod !== "GET" && liveBody.trim()) headers["Content-Type"] = "application/json";
                        const targetUrl = `http://${api.id}.apigw.ingress.localhost:8080${livePath.startsWith("/") ? livePath : `/${livePath}`}`;
                        try {
                          const resp = await fetch(targetUrl, { method: liveMethod, headers, body: liveMethod !== "GET" && liveBody.trim() ? liveBody : undefined });
                          setLiveResp(`HTTP ${resp.status}\n${await resp.text()}`);
                        } catch (e) {
                          setLiveResp(`Request error (try curl ${targetUrl}): ${e instanceof Error ? e.message : String(e)}`);
                        }
                      }}
                    >
                      Send request
                    </Button>
                    {liveResp && <Textarea readOnly rows={5} value={liveResp} />}
                  </SpaceBetween>
                ),
              },
            ]}
          />
        ),
      });
    } else {
      const api = httpApis.find((a) => a.apiId === selectedId);
      if (!api?.apiId) { clearSplitPanel(); return; }
      const detail = httpDetailQ.data;
      const routes = detail?.routes ?? [];
      const integrations = detail?.integrations ?? [];
      const stages = detail?.stages ?? [];
      const authorizers = detail?.authorizers ?? [];
      setSplitPanel({
        header: `HTTP API: ${api.name || api.apiId}`,
        content: (
          <Tabs
            tabs={[
              {
                id: "routes",
                label: `Routes (${routes.length})`,
                content: (
                  <SpaceBetween size="m">
                    <KeyValuePairs columns={3} items={[{ label: "API ID", value: <AwsCopyableValue value={api.apiId} copyLabel="API ID" /> }, { label: "Protocol", value: api.protocolType || "HTTP" }, { label: "Endpoint", value: <AwsCopyableValue value={api.apiEndpoint} copyLabel="Endpoint" /> }]} />
                    <ColumnLayout columns={3}>
                      <FormField label="Route key"><Input value={routeKey} onChange={({ detail: d }) => setRouteKey(d.value)} placeholder="GET /items" /></FormField>
                      <FormField label="Target (optional)"><Input value={routeTarget} onChange={({ detail: d }) => setRouteTarget(d.value)} placeholder="integrations/<id>" /></FormField>
                      <FormField label="Action">
                        <Button onClick={() => run("Created route", () => awsRest("apigateway", "CreateRoute", "POST", `/v2/apis/${encodeURIComponent(api.apiId!)}/routes`, { region: activeRegion, body: routeTarget.trim() ? { routeKey, target: routeTarget.trim() } : { routeKey } }))}>
                          Add route
                        </Button>
                      </FormField>
                    </ColumnLayout>
                    <Table
                      variant="embedded"
                      items={routes}
                      columnDefinitions={[
                        { id: "key", header: "Route key", cell: (r) => <span className="aws-mono">{r.routeKey || "—"}</span> },
                        { id: "tgt", header: "Target", cell: (r) => <span className="aws-mono">{r.target || "—"}</span> },
                        {
                          id: "act",
                          header: "Action",
                          cell: (r) => r.routeId && (
                            <Button variant="inline-link" onClick={() => run("Deleted route", () => awsRest("apigateway", "DeleteRoute", "DELETE", `/v2/apis/${encodeURIComponent(api.apiId!)}/routes/${encodeURIComponent(r.routeId!)}`, { region: activeRegion }))}>
                              Delete
                            </Button>
                          ),
                        },
                      ]}
                      empty={<Box textAlign="center">No routes configured.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
              {
                id: "integrations",
                label: `Integrations (${integrations.length})`,
                content: (
                  <SpaceBetween size="m">
                    <ColumnLayout columns={3}>
                      <FormField label="Type">
                        <Select selectedOption={{ value: v2IntType, label: v2IntType }} onChange={({ detail: d }) => setV2IntType(d.selectedOption.value || "HTTP_PROXY")} options={[{ value: "HTTP_PROXY", label: "HTTP_PROXY (v1.0)" }, { value: "AWS_PROXY", label: "AWS_PROXY (v2.0)" }]} />
                      </FormField>
                      <FormField label="Integration URI"><Input value={v2IntUri} onChange={({ detail: d }) => setV2IntUri(d.value)} /></FormField>
                      <FormField label="Action">
                        <Button
                          onClick={() => run("Created integration", () => awsRest("apigateway", "CreateIntegration", "POST", `/v2/apis/${encodeURIComponent(api.apiId!)}/integrations`, {
                            region: activeRegion,
                            body: {
                              integrationType: v2IntType,
                              integrationMethod: v2IntType === "AWS_PROXY" ? "POST" : "GET",
                              integrationUri: v2IntUri.trim(),
                              payloadFormatVersion: v2IntType === "HTTP_PROXY" ? "1.0" : "2.0",
                            },
                          }))}
                        >
                          Add integration
                        </Button>
                      </FormField>
                    </ColumnLayout>
                    <Table
                      variant="embedded"
                      items={integrations}
                      columnDefinitions={[
                        { id: "id", header: "ID", cell: (i) => <span className="aws-mono">{i.integrationId || "—"}</span> },
                        { id: "type", header: "Type", cell: (i) => i.integrationType || "—" },
                        { id: "pfv", header: "Payload", cell: (i) => i.payloadFormatVersion || "—" },
                        { id: "uri", header: "URI", cell: (i) => <span className="aws-mono">{i.integrationUri || "—"}</span> },
                        {
                          id: "act",
                          header: "Action",
                          cell: (i) => i.integrationId && (
                            <Button variant="inline-link" onClick={() => run("Deleted integration", () => awsRest("apigateway", "DeleteIntegration", "DELETE", `/v2/apis/${encodeURIComponent(api.apiId!)}/integrations/${encodeURIComponent(i.integrationId!)}`, { region: activeRegion }))}>
                              Delete
                            </Button>
                          ),
                        },
                      ]}
                      empty={<Box textAlign="center">No integrations configured.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
              {
                id: "stages",
                label: `Stages (${stages.length})`,
                content: (
                  <SpaceBetween size="m">
                    <SpaceBetween direction="horizontal" size="xs">
                      <Input value={stageName} onChange={({ detail: d }) => setStageName(d.value)} placeholder="prod" />
                      <Button onClick={() => run("Created stage", () => awsRest("apigateway", "CreateStage", "POST", `/v2/apis/${encodeURIComponent(api.apiId!)}/stages`, { region: activeRegion, body: { stageName, autoDeploy: true } }))}>
                        Create stage
                      </Button>
                    </SpaceBetween>
                    <Table
                      variant="embedded"
                      items={stages}
                      columnDefinitions={[
                        { id: "name", header: "Stage", cell: (s) => s.stageName || "—" },
                        { id: "auto", header: "Auto deploy", cell: (s) => (s.autoDeploy ? "Yes" : "No") },
                        {
                          id: "act",
                          header: "Action",
                          cell: (s) => s.stageName && (
                            <Button variant="inline-link" onClick={() => run("Deleted stage", () => awsRest("apigateway", "DeleteStage", "DELETE", `/v2/apis/${encodeURIComponent(api.apiId!)}/stages/${encodeURIComponent(s.stageName!)}`, { region: activeRegion }))}>
                              Delete
                            </Button>
                          ),
                        },
                      ]}
                      empty={<Box textAlign="center">No stages configured.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
              {
                id: "authorizers",
                label: `Authorizers (${authorizers.length})`,
                content: (
                  <SpaceBetween size="m">
                    <ColumnLayout columns={4}>
                      <FormField label="Name"><Input value={v2AuthName} onChange={({ detail: d }) => setV2AuthName(d.value)} /></FormField>
                      <FormField label="Issuer"><Input value={v2AuthIssuer} onChange={({ detail: d }) => setV2AuthIssuer(d.value)} /></FormField>
                      <FormField label="Audience"><Input value={v2AuthAud} onChange={({ detail: d }) => setV2AuthAud(d.value)} /></FormField>
                      <FormField label="Action">
                        <Button
                          onClick={() => run("Created HTTP authorizer", () => awsRest("apigateway", "CreateAuthorizer", "POST", `/v2/apis/${encodeURIComponent(api.apiId!)}/authorizers`, {
                            region: activeRegion,
                            body: {
                              name: v2AuthName.trim(),
                              authorizerType: "JWT",
                              identitySource: ["$request.header.Authorization"],
                              jwtConfiguration: { issuer: v2AuthIssuer.trim(), audience: [v2AuthAud.trim()] },
                            },
                          }))}
                        >
                          Add JWT authorizer
                        </Button>
                      </FormField>
                    </ColumnLayout>
                    <Table
                      variant="embedded"
                      items={authorizers}
                      columnDefinitions={[
                        { id: "name", header: "Name", cell: (a) => a.name || "—" },
                        { id: "type", header: "Type", cell: (a) => a.authorizerType || "—" },
                        {
                          id: "act",
                          header: "Action",
                          cell: (a) => a.authorizerId && (
                            <Button variant="inline-link" onClick={() => run("Deleted authorizer", () => awsRest("apigateway", "DeleteAuthorizer", "DELETE", `/v2/apis/${encodeURIComponent(api.apiId!)}/authorizers/${encodeURIComponent(a.authorizerId!)}`, { region: activeRegion }))}>
                              Delete
                            </Button>
                          ),
                        },
                      ]}
                      empty={<Box textAlign="center">No authorizers configured.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
              {
                id: "live-test-http",
                label: "Test endpoint",
                content: (
                  <SpaceBetween size="s">
                    <Box fontSize="body-s" color="text-body-secondary">
                      Endpoint: <span className="aws-mono">{api.apiEndpoint || `http://${api.apiId}.apigw.ingress.localhost:8080`}</span>
                    </Box>
                    <ColumnLayout columns={2}>
                      <FormField label="Method">
                        <Select selectedOption={{ value: liveMethod, label: liveMethod }} onChange={({ detail: d }) => setLiveMethod(d.selectedOption.value || "GET")} options={["GET", "POST", "PUT", "DELETE"].map((v) => ({ value: v, label: v }))} />
                      </FormField>
                      <FormField label="Path"><Input value={livePath} onChange={({ detail: d }) => setLivePath(d.value)} placeholder="/hello" /></FormField>
                      <FormField label="Authorization header (optional)"><Input value={liveAuthHdr} onChange={({ detail: d }) => setLiveAuthHdr(d.value)} placeholder="Bearer <jwt>" /></FormField>
                    </ColumnLayout>
                    {liveMethod !== "GET" && (
                      <FormField label="JSON body"><Textarea rows={3} value={liveBody} onChange={({ detail: d }) => setLiveBody(d.value)} /></FormField>
                    )}
                    <Button
                      variant="primary"
                      onClick={async () => {
                        const headers: Record<string, string> = {};
                        if (liveAuthHdr.trim()) headers.Authorization = liveAuthHdr.trim();
                        if (liveMethod !== "GET" && liveBody.trim()) headers["Content-Type"] = "application/json";
                        const base = (api.apiEndpoint || `http://${api.apiId}.apigw.ingress.localhost:8080`).replace(/\/$/, "");
                        const targetUrl = `${base}${livePath.startsWith("/") ? livePath : `/${livePath}`}`;
                        try {
                          const resp = await fetch(targetUrl, { method: liveMethod, headers, body: liveMethod !== "GET" && liveBody.trim() ? liveBody : undefined });
                          setLiveResp(`HTTP ${resp.status}\n${await resp.text()}`);
                        } catch (e) {
                          setLiveResp(`Request error (try curl ${targetUrl}): ${e instanceof Error ? e.message : String(e)}`);
                        }
                      }}
                    >
                      Send request
                    </Button>
                    {liveResp && <Textarea readOnly rows={5} value={liveResp} />}
                  </SpaceBetween>
                ),
              },
            ]}
          />
        ),
      });
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedId, view, q.data, restDetailQ.data, httpDetailQ.data, stageName, routeKey, routeTarget, resParentId, resPathPart, methodResId, methodVerb, intType, intUri, authName, authArn, testResult, v2IntType, v2IntUri, v2AuthName, v2AuthIssuer, v2AuthAud, liveMethod, livePath, liveApiKey, liveAuthHdr, liveBody, liveResp, activeRegion]);

  const confirmDeleteModal = (
    <AwsConfirmDeleteModal
      visible={deleteModal !== null}
      title={`Delete ${
        deleteModal?.kind === "rest"
          ? "REST API"
          : deleteModal?.kind === "http"
            ? "HTTP API"
            : deleteModal?.kind === "keys"
              ? "API key"
              : "usage plan"
      }${(deleteModal?.items.length ?? 0) === 1 ? "" : "s"}`}
      resourceType={
        deleteModal?.kind === "rest"
          ? "REST API"
          : deleteModal?.kind === "http"
            ? "HTTP API"
            : deleteModal?.kind === "keys"
              ? "API key"
              : "usage plan"
      }
      resourceNames={
        deleteModal?.kind === "rest"
          ? deleteModal.items.map((a) => a.name || a.id || "")
          : deleteModal?.kind === "http"
            ? deleteModal.items.map((a) => a.name || a.apiId || "")
            : (deleteModal?.items ?? []).map((x) => x.name || x.id || "")
      }
      confirmWord="delete"
      loading={busy}
      onDismiss={() => setDeleteModal(null)}
      onConfirm={() => {
        if (!deleteModal) return;
        const { kind, items } = deleteModal;
        void run(`Deleted ${items.length} item(s)`, async () => {
          if (kind === "rest") {
            for (const a of items) {
              if (a.id) await awsRest("apigateway", "DeleteRestApi", "DELETE", `/restapis/${encodeURIComponent(a.id)}`, { region: activeRegion });
            }
            restCol.setSelectedItems([]);
          } else if (kind === "http") {
            for (const a of items) {
              if (a.apiId) await awsRest("apigateway", "DeleteApi", "DELETE", `/v2/apis/${encodeURIComponent(a.apiId)}`, { region: activeRegion });
            }
            httpCol.setSelectedItems([]);
          } else if (kind === "keys") {
            for (const k of items) {
              if (k.id) await awsRest("apigateway", "DeleteApiKey", "DELETE", `/apikeys/${encodeURIComponent(k.id)}`, { region: activeRegion });
            }
            keysCol.setSelectedItems([]);
          } else if (kind === "plans") {
            for (const p of items) {
              if (p.id) await awsRest("apigateway", "DeleteUsagePlan", "DELETE", `/usageplans/${encodeURIComponent(p.id)}`, { region: activeRegion });
            }
            plansCol.setSelectedItems([]);
          }
          setDeleteModal(null);
        });
      }}
    />
  );

  if (view === "keys") {
    const keys = keysQ.data ?? [];
    const plans = plansQ.data ?? [];
    return (
      <SpaceBetween size="l">
        <Header variant="h1" info={<AwsInfoLink service="apigateway" view="keys" />}>
          <span className="aws-page-title-wrap"><ServiceIcon id="apigateway" size="md" /><span>API keys & usage plans</span></span>
        </Header>
        <Table
          {...keysCol.tableProps}
          variant="container"
          stickyHeader={false}
          header={
            <Header
              variant="h2"
              counter={keysCol.headerCounter}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh API keys" onClick={() => keysQ.refetch()} />
                  <ButtonDropdown
                    disabled={keysCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") setDeleteModal({ kind: "keys", items: [...keysCol.selectedItems] });
                    }}
                    items={[{ id: "delete", text: keysCol.selectedItems.length > 1 ? `Delete (${keysCol.selectedItems.length})` : "Delete" }]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Input value={keyName} onChange={({ detail }) => setKeyName(detail.value)} placeholder="my-api-key" />
                  <Button variant="primary" disabled={!keyName.trim()} loading={busy} onClick={() => run("Created API key", async () => { await awsRest("apigateway", "CreateApiKey", "POST", "/apikeys", { region: activeRegion, body: { name: keyName.trim(), enabled: true } }); setKeyName(""); })}>
                    Create API key
                  </Button>
                </SpaceBetween>
              }
            >
              API keys
            </Header>
          }
        />
        <SpaceBetween size="m">
          <Table
            {...plansCol.tableProps}
            variant="container"
            stickyHeader={false}
            header={
              <Header
                variant="h2"
                counter={plansCol.headerCounter}
                actions={
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button iconName="refresh" ariaLabel="Refresh usage plans" onClick={() => plansQ.refetch()} />
                    <ButtonDropdown
                      disabled={plansCol.selectedItems.length === 0 || busy}
                      onItemClick={({ detail }) => {
                        if (detail.id === "delete") setDeleteModal({ kind: "plans", items: [...plansCol.selectedItems] });
                      }}
                      items={[{ id: "delete", text: plansCol.selectedItems.length > 1 ? `Delete (${plansCol.selectedItems.length})` : "Delete" }]}
                    >
                      Actions
                    </ButtonDropdown>
                    <Input value={planName} onChange={({ detail }) => setPlanName(detail.value)} placeholder="gold-plan" />
                    <Button variant="primary" disabled={!planName.trim()} loading={busy} onClick={() => run("Created usage plan", async () => { await awsRest("apigateway", "CreateUsagePlan", "POST", "/usageplans", { region: activeRegion, body: { name: planName.trim() } }); setPlanName(""); })}>
                      Create usage plan
                    </Button>
                  </SpaceBetween>
                }
              >
                Usage plans
              </Header>
            }
          />
          <Container header={<Header variant="h3">Link API key to usage plan</Header>}>
            <SpaceBetween direction="horizontal" size="xs">
              <Select selectedOption={linkPlanId ? { value: linkPlanId, label: linkPlanId } : null} onChange={({ detail }) => setLinkPlanId(detail.selectedOption.value || "")} options={plans.map((p) => ({ value: p.id || "", label: `${p.name} (${p.id})` }))} placeholder="Select usage plan" />
              <Select selectedOption={linkKeyId ? { value: linkKeyId, label: linkKeyId } : null} onChange={({ detail }) => setLinkKeyId(detail.selectedOption.value || "")} options={keys.map((k) => ({ value: k.id || "", label: `${k.name} (${k.id})` }))} placeholder="Select API key" />
              <Button disabled={!linkPlanId || !linkKeyId} onClick={() => run("Linked API key to usage plan", () => awsRest("apigateway", "CreateUsagePlanKey", "POST", `/usageplans/${encodeURIComponent(linkPlanId)}/keys`, { region: activeRegion, body: { keyId: linkKeyId, keyType: "API_KEY" } }))}>
                Attach key
              </Button>
            </SpaceBetween>
          </Container>
        </SpaceBetween>
        {confirmDeleteModal}
      </SpaceBetween>
    );
  }

  if (createOpen) {
    const isRest = view === "rest";
    return (
      <AwsCreatePage
        title={isRest ? "Create REST API" : "Create HTTP API"}
        description={
          isRest
            ? "Build a full-featured REST API (v1) with stages, authorizers, and usage plans."
            : "Build a low-latency, cost-effective HTTP API (v2)."
        }
        service="apigateway"
        view={view}
        iconId="apigateway"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!name.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() =>
          void run("Created API", async () => {
            if (isRest) {
              await awsRest("apigateway", "CreateRestApi", "POST", "/restapis", { region: activeRegion, body: { name: name.trim(), description: desc } });
            } else {
              await awsRest("apigateway", "CreateApi", "POST", "/v2/apis", { region: activeRegion, body: { name: name.trim(), protocolType: "HTTP" } });
            }
            setCreateOpen(false);
          })
        }
        summary={
          <Container header={<Header variant="h2">API summary</Header>}>
            <KeyValuePairs
              items={[
                { label: "Protocol", value: isRest ? "REST (v1)" : "HTTP (v2)" },
                { label: "API name", value: name.trim() || "—" },
                { label: "Region", value: activeRegion },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">API details</Header>}>
          <SpaceBetween size="m">
            <FormField label="API name">
              <Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="orders-api" />
            </FormField>
            <FormField label="Description - optional">
              <Input value={desc} onChange={({ detail }) => setDesc(detail.value)} />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {view === "rest" ? (
        <Table
          {...restCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={restCol.headerCounter}
              info={<AwsInfoLink service="apigateway" view="rest" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh REST APIs" onClick={() => q.refetch()} />
                  <ButtonDropdown
                    disabled={restCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") setDeleteModal({ kind: "rest", items: [...restCol.selectedItems] });
                    }}
                    items={[{ id: "delete", text: restCol.selectedItems.length > 1 ? `Delete APIs (${restCol.selectedItems.length})` : "Delete" }]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => { setName(""); setDesc(""); setCreateOpen(true); }}>Create API</Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="apigateway" size="md" /><span>REST APIs (v1)</span></span>
            </Header>
          }
        />
      ) : (
        <Table
          {...httpCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={httpCol.headerCounter}
              info={<AwsInfoLink service="apigateway" view="http" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh HTTP APIs" onClick={() => q.refetch()} />
                  <ButtonDropdown
                    disabled={httpCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") setDeleteModal({ kind: "http", items: [...httpCol.selectedItems] });
                    }}
                    items={[{ id: "delete", text: httpCol.selectedItems.length > 1 ? `Delete APIs (${httpCol.selectedItems.length})` : "Delete" }]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => { setName(""); setDesc(""); setCreateOpen(true); }}>Create API</Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="apigateway" size="md" /><span>HTTP APIs (v2)</span></span>
            </Header>
          }
        />
      )}

      {confirmDeleteModal}
    </SpaceBetween>
  );
}
