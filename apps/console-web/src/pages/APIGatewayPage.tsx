import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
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
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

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
  const q = useQuery({ queryKey: ["edge", activeRegion], queryFn: () => fetchEdgeOverview(activeRegion) });

  const [selectedId, setSelectedId] = useState<string | null>(null);
  const lastDeepLinkRef = useRef<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("");
  const [desc, setDesc] = useState("");
  const [stageName, setStageName] = useState("prod");
  const [busy, setBusy] = useState(false);

  const restApis = q.data?.rest_apis ?? [];
  const httpApis = q.data?.http_apis ?? [];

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
    setSelectedId(null);
    setResParentId("");
    setMethodResId("");
    setTestResult("");
    setLinkPlanId("");
    setLinkKeyId("");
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
    if (view === "rest") {
      const match = restApis.find((a) => a.id === rid || a.name === rid);
      if (match?.id) {
        lastDeepLinkRef.current = key;
        setSelectedId(match.id);
      }
    } else if (view === "http") {
      const match = httpApis.find((a) => a.apiId === rid || a.name === rid);
      if (match?.apiId) {
        lastDeepLinkRef.current = key;
        setSelectedId(match.apiId);
      }
    }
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
                    <KeyValuePairs columns={2} items={[{ label: "API ID", value: <span className="aws-mono">{api.id}</span> }, { label: "Description", value: api.description || "—" }]} />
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
                    <KeyValuePairs columns={3} items={[{ label: "API ID", value: <span className="aws-mono">{api.apiId}</span> }, { label: "Protocol", value: api.protocolType || "HTTP" }, { label: "Endpoint", value: api.apiEndpoint || "—" }]} />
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
            ]}
          />
        ),
      });
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedId, view, q.data, restDetailQ.data, httpDetailQ.data, stageName, routeKey, routeTarget, resParentId, resPathPart, methodResId, methodVerb, intType, intUri, authName, authArn, testResult, v2IntType, v2IntUri, v2AuthName, v2AuthIssuer, v2AuthAud, activeRegion]);

  if (view === "keys") {
    const keys = keysQ.data ?? [];
    const plans = plansQ.data ?? [];
    return (
      <SpaceBetween size="l">
        <Header variant="h1">
          <span className="aws-page-title-wrap"><ServiceIcon id="apigateway" size="md" /><span>API keys & usage plans</span></span>
        </Header>
        <Container
          header={
            <Header
              variant="h2"
              counter={`(${keys.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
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
        >
          <Table
            loading={keysQ.isLoading}
            items={keys}
            columnDefinitions={[
              { id: "name", header: "Name", cell: (k) => k.name || "—" },
              { id: "id", header: "Key ID", cell: (k) => <span className="aws-mono">{k.id || "—"}</span> },
              { id: "val", header: "Value", cell: (k) => <span className="aws-mono">{k.value || "—"}</span> },
              {
                id: "act",
                header: "Action",
                cell: (k) => k.id && (
                  <Button variant="inline-link" onClick={() => run("Deleted API key", () => awsRest("apigateway", "DeleteApiKey", "DELETE", `/apikeys/${encodeURIComponent(k.id!)}`, { region: activeRegion }))}>
                    Delete
                  </Button>
                ),
              },
            ]}
            empty={<Box textAlign="center">No API keys yet.</Box>}
          />
        </Container>
        <Container
          header={
            <Header
              variant="h2"
              counter={`(${plans.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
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
        >
          <SpaceBetween size="m">
            <Table
              loading={plansQ.isLoading}
              items={plans}
              columnDefinitions={[
                { id: "name", header: "Name", cell: (p) => p.name || "—" },
                { id: "id", header: "Plan ID", cell: (p) => <span className="aws-mono">{p.id || "—"}</span> },
                {
                  id: "act",
                  header: "Action",
                  cell: (p) => p.id && (
                    <Button variant="inline-link" onClick={() => run("Deleted usage plan", () => awsRest("apigateway", "DeleteUsagePlan", "DELETE", `/usageplans/${encodeURIComponent(p.id!)}`, { region: activeRegion }))}>
                      Delete
                    </Button>
                  ),
                },
              ]}
              empty={<Box textAlign="center">No usage plans yet.</Box>}
            />
            <SpaceBetween direction="horizontal" size="xs">
              <Select selectedOption={linkPlanId ? { value: linkPlanId, label: linkPlanId } : null} onChange={({ detail }) => setLinkPlanId(detail.selectedOption.value || "")} options={plans.map((p) => ({ value: p.id || "", label: `${p.name} (${p.id})` }))} placeholder="Select usage plan" />
              <Select selectedOption={linkKeyId ? { value: linkKeyId, label: linkKeyId } : null} onChange={({ detail }) => setLinkKeyId(detail.selectedOption.value || "")} options={keys.map((k) => ({ value: k.id || "", label: `${k.name} (${k.id})` }))} placeholder="Select API key" />
              <Button disabled={!linkPlanId || !linkKeyId} onClick={() => run("Linked API key to usage plan", () => awsRest("apigateway", "CreateUsagePlanKey", "POST", `/usageplans/${encodeURIComponent(linkPlanId)}/keys`, { region: activeRegion, body: { keyId: linkKeyId, keyType: "API_KEY" } }))}>
                Attach key
              </Button>
            </SpaceBetween>
          </SpaceBetween>
        </Container>
      </SpaceBetween>
    );
  }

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
                  <Button disabled={!selectedId} onClick={() => selectedId && run("Deleted REST API", async () => { await awsRest("apigateway", "DeleteRestApi", "DELETE", `/restapis/${encodeURIComponent(selectedId)}`, { region: activeRegion }); setSelectedId(null); })}>
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => { setName(""); setDesc(""); setCreateOpen(true); }}>Create API</Button>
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
            { id: "id", header: "ID", cell: (a) => <span className="aws-mono">{a.id || "—"}</span> },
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
                  <Button disabled={!selectedId} onClick={() => selectedId && run("Deleted HTTP API", async () => { await awsRest("apigateway", "DeleteApi", "DELETE", `/v2/apis/${encodeURIComponent(selectedId)}`, { region: activeRegion }); setSelectedId(null); })}>
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => { setName(""); setDesc(""); setCreateOpen(true); }}>Create API</Button>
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
            { id: "id", header: "API ID", cell: (a) => <span className="aws-mono">{a.apiId || "—"}</span> },
            { id: "proto", header: "Protocol", cell: (a) => a.protocolType || "HTTP" },
            { id: "ep", header: "Endpoint", cell: (a) => <span className="aws-mono">{a.apiEndpoint || "—"}</span> },
          ]}
          empty={<Box textAlign="center">No HTTP APIs yet.</Box>}
        />
      )}

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header={view === "rest" ? "Create REST API" : "Create HTTP API"}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCreateOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  run("Created API", async () => {
                    if (view === "rest") {
                      await awsRest("apigateway", "CreateRestApi", "POST", "/restapis", { region: activeRegion, body: { name: name.trim(), description: desc } });
                    } else {
                      await awsRest("apigateway", "CreateApi", "POST", "/v2/apis", { region: activeRegion, body: { name: name.trim(), protocolType: "HTTP" } });
                    }
                    setCreateOpen(false);
                  })
                }
              >
                Create
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="API name"><Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="orders-api" /></FormField>
          <FormField label="Description"><Input value={desc} onChange={({ detail }) => setDesc(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
