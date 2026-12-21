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
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import Tiles from "@cloudscape-design/components/tiles";
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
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

interface GraphqlApi {
  apiId?: string;
  name?: string;
  authenticationType?: string;
  arn?: string;
  uris?: Record<string, string>;
}
interface ApiKeyItem { id?: string; description?: string; expires?: number; }
interface DataSourceItem { name?: string; type?: string; lambdaConfig?: { lambdaFunctionArn?: string }; dynamodbConfig?: { tableName?: string }; httpConfig?: { endpoint?: string }; }
interface ResolverItem { typeName?: string; fieldName?: string; dataSourceName?: string; }

const DS_TYPES = [
  { label: "NONE", value: "NONE" },
  { label: "AWS_LAMBDA", value: "AWS_LAMBDA" },
  { label: "AMAZON_DYNAMODB", value: "AMAZON_DYNAMODB" },
  { label: "HTTP", value: "HTTP" },
];

export function AppSyncPage() {
  const { activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  useLayoutContentType("table");

  const q = useQuery({
    queryKey: ["appsync", activeRegion],
    queryFn: () => awsRest<{ graphqlApis?: GraphqlApi[] }>("appsync", "ListGraphqlApis", "GET", "/v1/apis", { region: activeRegion, parseJson: true }),
  });

  const apis = q.data?.graphqlApis ?? [];
  const selectRef = useRef<((items: readonly GraphqlApi[]) => void) | null>(null);

  const columns = useMemo<AwsColumnDef<GraphqlApi>[]>(
    () => [
      {
        id: "name",
        header: "Name",
        alwaysVisible: true,
        sortValue: (a) => a.name || a.apiId || "",
        cell: (a) => (
          <ResourceLabel type="api">
            <Link onFollow={() => selectRef.current?.([a])}>{a.name || a.apiId || "—"}</Link>
          </ResourceLabel>
        ),
      },
      {
        id: "id",
        header: "API ID",
        sortValue: (a) => a.apiId || "",
        cell: (a) => <AwsCopyableValue value={a.apiId} copyLabel="API ID" />,
      },
      {
        id: "auth",
        header: "Authentication",
        sortValue: (a) => a.authenticationType || "",
        cell: (a) => a.authenticationType || "—",
      },
      {
        id: "uri",
        header: "Endpoint",
        sortValue: (a) => a.uris?.GRAPHQL || "",
        cell: (a) => <AwsCopyableValue value={a.uris?.GRAPHQL} copyLabel="GraphQL URL" />,
      },
    ],
    [],
  );

  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("");
  const [authType, setAuthType] = useState("API_KEY");
  const [deleteTargets, setDeleteTargets] = useState<GraphqlApi[] | null>(null);
  const [busy, setBusy] = useState(false);

  // SplitPanel interactive state
  const [schemaSDL, setSchemaSDL] = useState("type Query {\n  hello(name: String): String\n}");
  const [dsName, setDsName] = useState("");
  const [dsType, setDsType] = useState("NONE");
  const [dsTarget, setDsTarget] = useState("");
  const [resTypeName, setResTypeName] = useState("Query");
  const [resField, setResField] = useState("");
  const [resDS, setResDS] = useState("");
  const [queryText, setQueryText] = useState('query {\n  hello(name: "world")\n}');
  const [queryKeyHeader, setQueryKeyHeader] = useState("");
  const [queryOutput, setQueryOutput] = useState("");

  const col = useAwsCollection<GraphqlApi>({
    items: apis,
    columnDefinitions: columns,
    trackBy: (a) => a.apiId || a.name || "",
    storageKey: "appsync.apis",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter GraphQL APIs",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (a) => a.name },
      { key: "id", propertyLabel: "API ID", getValue: (a) => a.apiId },
      { key: "auth", propertyLabel: "Authentication", getValue: (a) => a.authenticationType },
      { key: "endpoint", propertyLabel: "Endpoint", getValue: (a) => a.uris?.GRAPHQL },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No GraphQL APIs",
    emptySubtitle: "No GraphQL APIs found.",
    emptyAction: <Button variant="primary" onClick={() => setCreateOpen(true)}>Create API</Button>,
    tableLabel: "AWS AppSync APIs",
  });
  selectRef.current = col.setSelectedItems;

  const activeAPI = col.selectedItems.length === 1 ? col.selectedItems[0] : undefined;
  const activeApiId = activeAPI?.apiId;

  const keysQ = useQuery({
    queryKey: ["appsync", "keys", activeRegion, activeApiId],
    queryFn: () => awsRest<{ apiKeys?: ApiKeyItem[] }>("appsync", "ListApiKeys", "GET", `/v1/apis/${encodeURIComponent(activeApiId!)}/apikeys`, { region: activeRegion, parseJson: true }),
    enabled: Boolean(activeApiId),
  });
  const dsQ = useQuery({
    queryKey: ["appsync", "ds", activeRegion, activeApiId],
    queryFn: () => awsRest<{ dataSources?: DataSourceItem[] }>("appsync", "ListDataSources", "GET", `/v1/apis/${encodeURIComponent(activeApiId!)}/datasources`, { region: activeRegion, parseJson: true }),
    enabled: Boolean(activeApiId),
  });
  const resQ = useQuery({
    queryKey: ["appsync", "resolvers", activeRegion, activeApiId],
    queryFn: () => awsRest<{ resolvers?: ResolverItem[] }>("appsync", "ListResolvers", "GET", `/v1/apis/${encodeURIComponent(activeApiId!)}/types/Query/resolvers`, { region: activeRegion, parseJson: true }),
    enabled: Boolean(activeApiId),
  });

  useEffect(() => {
    if (!activeAPI?.apiId) {
      clearSplitPanel();
      return;
    }
    const api = activeAPI;
    const keys = keysQ.data?.apiKeys ?? [];
    const dataSources = dsQ.data?.dataSources ?? [];
    const resolvers = resQ.data?.resolvers ?? [];
    const gqlUrl = api.uris?.GRAPHQL || `http://${api.apiId}.appsync.ingress.localhost/graphql`;

    const createKey = async () => {
      setBusy(true);
      try {
        await awsRest("appsync", "CreateApiKey", "POST", `/v1/apis/${encodeURIComponent(api.apiId!)}/apikeys`, { region: activeRegion, body: { description: "Console key" }, parseJson: true });
        notifySuccess("Created API key");
        await qc.invalidateQueries({ queryKey: ["appsync", "keys"] });
      } catch (e) {
        notifyError("Create API key failed", String(e));
      } finally { setBusy(false); }
    };

    const deleteKey = async (id: string) => {
      await awsRest("appsync", "DeleteApiKey", "DELETE", `/v1/apis/${encodeURIComponent(api.apiId!)}/apikeys/${encodeURIComponent(id)}`, { region: activeRegion });
      await qc.invalidateQueries({ queryKey: ["appsync", "keys"] });
    };

    const saveSchema = async () => {
      setBusy(true);
      try {
        await awsRest("appsync", "StartSchemaCreation", "POST", `/v1/apis/${encodeURIComponent(api.apiId!)}/schemacreation`, {
          region: activeRegion,
          body: { definition: btoa(schemaSDL) },
          parseJson: true,
        });
        notifySuccess("Saved GraphQL schema");
      } catch (e) {
        notifyError("Save schema failed", String(e));
      } finally { setBusy(false); }
    };

    const createDS = async () => {
      if (!dsName.trim()) return;
      setBusy(true);
      try {
        const body: Record<string, unknown> = { name: dsName.trim(), type: dsType };
        if (dsType === "AWS_LAMBDA" && dsTarget.trim()) body.lambdaConfig = { lambdaFunctionArn: dsTarget.trim() };
        if (dsType === "AMAZON_DYNAMODB" && dsTarget.trim()) body.dynamodbConfig = { tableName: dsTarget.trim() };
        if (dsType === "HTTP" && dsTarget.trim()) body.httpConfig = { endpoint: dsTarget.trim() };
        await awsRest("appsync", "CreateDataSource", "POST", `/v1/apis/${encodeURIComponent(api.apiId!)}/datasources`, { region: activeRegion, body, parseJson: true });
        notifySuccess(`Created data source ${dsName.trim()}`);
        setDsName(""); setDsTarget("");
        await qc.invalidateQueries({ queryKey: ["appsync", "ds"] });
      } catch (e) {
        notifyError("Create data source failed", String(e));
      } finally { setBusy(false); }
    };

    const createResolver = async () => {
      if (!resField.trim() || !(resDS || dataSources[0]?.name)) return;
      setBusy(true);
      try {
        await awsRest("appsync", "CreateResolver", "POST", `/v1/apis/${encodeURIComponent(api.apiId!)}/types/${encodeURIComponent(resTypeName)}/resolvers`, {
          region: activeRegion,
          body: { fieldName: resField.trim(), dataSourceName: resDS || dataSources[0]?.name },
          parseJson: true,
        });
        notifySuccess(`Created resolver ${resTypeName}.${resField.trim()}`);
        setResField("");
        await qc.invalidateQueries({ queryKey: ["appsync", "resolvers"] });
      } catch (e) {
        notifyError("Create resolver failed", String(e));
      } finally { setBusy(false); }
    };

    const runQuery = async () => {
      setBusy(true);
      try {
        const headers: Record<string, string> = { "Content-Type": "application/json" };
        const key = queryKeyHeader.trim() || keys[0]?.id || "";
        if (api.authenticationType === "API_KEY" && key) headers["x-api-key"] = key;
        if (api.authenticationType === "AMAZON_COGNITO_USER_POOLS" && key) headers.Authorization = key.startsWith("Bearer ") ? key : `Bearer ${key}`;
        const resp = await fetch(gqlUrl, { method: "POST", headers, body: JSON.stringify({ query: queryText }) });
        const text = await resp.text();
        setQueryOutput(`HTTP ${resp.status}\n${text}`);
      } catch (e) {
        setQueryOutput(`Network error (use curl from terminal): ${e instanceof Error ? e.message : String(e)}`);
      } finally { setBusy(false); }
    };

    setSplitPanel({
      header: `API: ${api.name || api.apiId || ""}`,
      content: (
        <Tabs
          tabs={[
            {
              id: "settings",
              label: "Settings & API Keys",
              content: (
                <SpaceBetween size="m">
                  <KeyValuePairs
                    columns={2}
                    items={[
                      { label: "API name", value: api.name || "—" },
                      { label: "API ID", value: <AwsCopyableValue value={api.apiId} copyLabel="API ID" /> },
                      { label: "ARN", value: <AwsCopyableValue value={api.arn} copyLabel="API ARN" /> },
                      { label: "Authentication type", value: api.authenticationType || "—" },
                      { label: "GraphQL URL", value: <AwsCopyableValue value={gqlUrl} copyLabel="GraphQL URL" /> },
                      { label: "Realtime URL", value: <AwsCopyableValue value={api.uris?.REALTIME} copyLabel="Realtime URL" /> },
                      { label: "Live query example", value: <AwsCopyableValue value={`curl -X POST ${gqlUrl} -H "x-api-key: ${keys[0]?.id || "<KEY>"}" -H "Content-Type: application/json" -d '{"query":"query { hello }"}'`} copyLabel="GraphQL curl" /> },
                    ]}
                  />
                  <Container header={<Header variant="h3" counter={`(${keys.length})`} actions={<Button disabled={busy} onClick={() => void createKey()}>Create API key</Button>}>API keys</Header>}>
                    {keys.length === 0 ? <Box color="text-body-secondary">No API keys created.</Box> : (
                      <SpaceBetween size="xs">
                        {keys.map((k) => (
                          <SpaceBetween key={k.id} direction="horizontal" size="m" alignItems="center">
                            <AwsCopyableValue value={k.id} copyLabel="API key" />
                            <span>{k.description || ""}</span>
                            {k.id && <Button variant="inline-link" onClick={() => void deleteKey(k.id!)}>Delete</Button>}
                          </SpaceBetween>
                        ))}
                      </SpaceBetween>
                    )}
                  </Container>
                </SpaceBetween>
              ),
            },
            {
              id: "schema",
              label: "Schema",
              content: (
                <SpaceBetween size="m">
                  <FormField label="GraphQL SDL">
                    <Textarea rows={10} value={schemaSDL} onChange={({ detail }) => setSchemaSDL(detail.value)} />
                  </FormField>
                  <Button variant="primary" loading={busy} onClick={() => void saveSchema()}>Save schema</Button>
                </SpaceBetween>
              ),
            },
            {
              id: "ds",
              label: `Data sources & Resolvers (${dataSources.length}/${resolvers.length})`,
              content: (
                <SpaceBetween size="m">
                  <Container header={<Header variant="h3">Create data source</Header>}>
                    <SpaceBetween size="s">
                      <ColumnLayout columns={3}>
                        <FormField label="Name"><Input value={dsName} onChange={({ detail }) => setDsName(detail.value)} placeholder="noneDS" /></FormField>
                        <FormField label="Type"><Select selectedOption={DS_TYPES.find((t) => t.value === dsType) ?? DS_TYPES[0]} onChange={({ detail }) => setDsType(detail.selectedOption.value || "NONE")} options={DS_TYPES} /></FormField>
                        <FormField label="Target (ARN / Table / URL)"><Input value={dsTarget} onChange={({ detail }) => setDsTarget(detail.value)} /></FormField>
                      </ColumnLayout>
                      <Button disabled={!dsName.trim() || busy} onClick={() => void createDS()}>Add data source</Button>
                      {dataSources.map((d) => (
                        <SpaceBetween key={d.name} direction="horizontal" size="m" alignItems="center">
                          <strong>{d.name}</strong><span>{d.type}</span>
                          <Button variant="inline-link" onClick={async () => {
                            await awsRest("appsync", "DeleteDataSource", "DELETE", `/v1/apis/${encodeURIComponent(api.apiId!)}/datasources/${encodeURIComponent(d.name!)}`, { region: activeRegion });
                            await qc.invalidateQueries({ queryKey: ["appsync", "ds"] });
                          }}>Delete</Button>
                        </SpaceBetween>
                      ))}
                    </SpaceBetween>
                  </Container>
                  <Container header={<Header variant="h3">Attach resolver</Header>}>
                    <SpaceBetween size="s">
                      <ColumnLayout columns={3}>
                        <FormField label="Parent type"><Select selectedOption={{ value: resTypeName, label: resTypeName }} onChange={({ detail }) => setResTypeName(detail.selectedOption.value || "Query")} options={[{ value: "Query", label: "Query" }, { value: "Mutation", label: "Mutation" }]} /></FormField>
                        <FormField label="Field name"><Input value={resField} onChange={({ detail }) => setResField(detail.value)} placeholder="hello" /></FormField>
                        <FormField label="Data source"><Select selectedOption={resDS ? { value: resDS, label: resDS } : (dataSources[0]?.name ? { value: dataSources[0].name, label: dataSources[0].name } : null)} onChange={({ detail }) => setResDS(detail.selectedOption.value || "")} options={dataSources.map((d) => ({ value: d.name || "", label: d.name || "" }))} /></FormField>
                      </ColumnLayout>
                      <Button disabled={!resField.trim() || busy} onClick={() => void createResolver()}>Add resolver</Button>
                      {resolvers.map((r) => (
                        <Box key={`${r.typeName}.${r.fieldName}`}>{r.typeName}.{r.fieldName} → <strong>{r.dataSourceName}</strong></Box>
                      ))}
                    </SpaceBetween>
                  </Container>
                </SpaceBetween>
              ),
            },
            {
              id: "queries",
              label: "Queries",
              content: (
                <SpaceBetween size="s">
                  <FormField label={api.authenticationType === "API_KEY" ? "x-api-key (defaults to first key)" : "Authorization token (optional)"}>
                    <Input value={queryKeyHeader} onChange={({ detail }) => setQueryKeyHeader(detail.value)} placeholder={keys[0]?.id || ""} />
                  </FormField>
                  <FormField label="GraphQL query">
                    <Textarea rows={6} value={queryText} onChange={({ detail }) => setQueryText(detail.value)} />
                  </FormField>
                  <Button variant="primary" loading={busy} onClick={() => void runQuery()}>Run query</Button>
                  {queryOutput && <Textarea readOnly rows={6} value={queryOutput} />}
                </SpaceBetween>
              ),
            },
          ]}
        />
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [col.selectedItems, keysQ.data, dsQ.data, resQ.data, schemaSDL, dsName, dsType, dsTarget, resTypeName, resField, resDS, queryText, queryKeyHeader, queryOutput, busy]);

  const handleCreate = async () => {
    setBusy(true);
    try {
      await awsRest("appsync", "CreateGraphqlApi", "POST", "/v1/apis", { body: { name: name.trim(), authenticationType: authType }, region: activeRegion, parseJson: true });
      notifySuccess(`Created AppSync API ${name.trim()}`);
      setCreateOpen(false);
      setName("");
      qc.invalidateQueries({ queryKey: ["appsync"] });
    } catch (e) {
      notifyError("Create API failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleConfirmDelete = async () => {
    if (!deleteTargets || deleteTargets.length === 0) return;
    setBusy(true);
    try {
      for (const a of deleteTargets) {
        if (!a.apiId) continue;
        await awsRest("appsync", "DeleteGraphqlApi", "DELETE", `/v1/apis/${encodeURIComponent(a.apiId)}`, { region: activeRegion });
      }
      notifySuccess(`Deleted ${deleteTargets.length} AppSync API(s)`);
      col.setSelectedItems([]);
      setDeleteTargets(null);
      qc.invalidateQueries({ queryKey: ["appsync"] });
    } catch (e) {
      notifyError("Delete API failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create GraphQL API"
        description="Build a managed GraphQL API powered by AWS AppSync."
        service="appsync"
        view="apis"
        iconId="appsync"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!name.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
      >
        <Container header={<Header variant="h2">API details</Header>}>
          <SpaceBetween size="m">
            <FormField label="API name">
              <Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="my-graphql-api" />
            </FormField>
            <FormField label="Default authentication mode">
              <Tiles
                value={authType}
                onChange={({ detail }) => setAuthType(detail.value || "API_KEY")}
                columns={3}
                items={[
                  { value: "API_KEY", label: "API Key", description: "Simple key-based auth for public APIs." },
                  { value: "AWS_IAM", label: "AWS IAM", description: "SigV4 authentication with IAM policies." },
                  { value: "AMAZON_COGNITO_USER_POOLS", label: "Cognito User Pools", description: "OAuth/JWT tokens from Cognito." },
                ]}
              />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {q.isError && <AccessDeniedAlert error={q.error} />}

      <Table
        {...col.tableProps}
        stickyHeader={false}
        header={
          <Header
            variant="h1"
            counter={col.headerCounter}
            info={<AwsInfoLink service="appsync" view="apis" />}
            description="Build and manage GraphQL APIs."
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh APIs" onClick={() => void q.refetch()} />
                <ButtonDropdown
                  disabled={col.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteTargets([...col.selectedItems]);
                  }}
                  items={[{ id: "delete", text: col.selectedItems.length > 1 ? `Delete APIs (${col.selectedItems.length})` : "Delete" }]}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => setCreateOpen(true)}>Create API</Button>
              </SpaceBetween>
            }
          >
            <SpaceBetween direction="horizontal" size="xs">
              <ServiceIcon id="appsync" size="sm" />
              <span>AWS AppSync APIs</span>
            </SpaceBetween>
          </Header>
        }
      />

      <AwsConfirmDeleteModal
        visible={deleteTargets !== null}
        title={`Delete API${(deleteTargets?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="GraphQL API"
        resourceNames={(deleteTargets ?? []).map((a) => a.name || a.apiId || "")}
        confirmWord={(deleteTargets?.length ?? 0) === 1 ? (deleteTargets?.[0].name || "delete") : "delete"}
        loading={busy}
        onDismiss={() => setDeleteTargets(null)}
        onConfirm={() => void handleConfirmDelete()}
      />
    </SpaceBetween>
  );
}
