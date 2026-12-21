import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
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

const AUTH_OPTIONS = [
  { label: "API_KEY", value: "API_KEY" },
  { label: "AWS_IAM", value: "AWS_IAM" },
  { label: "AMAZON_COGNITO_USER_POOLS", value: "AMAZON_COGNITO_USER_POOLS" },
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

  useEffect(() => {
    if (col.selectedItems.length !== 1) {
      clearSplitPanel();
      return;
    }
    const api = col.selectedItems[0];
    setSplitPanel({
      header: `API: ${api.name || api.apiId || ""}`,
      content: (
        <KeyValuePairs
          columns={2}
          items={[
            { label: "API name", value: api.name || "—" },
            { label: "API ID", value: <AwsCopyableValue value={api.apiId} copyLabel="API ID" /> },
            { label: "ARN", value: <AwsCopyableValue value={api.arn} copyLabel="API ARN" /> },
            { label: "Authentication type", value: api.authenticationType || "—" },
            { label: "GraphQL URL", value: <AwsCopyableValue value={api.uris?.GRAPHQL} copyLabel="GraphQL URL" /> },
            { label: "Realtime URL", value: <AwsCopyableValue value={api.uris?.REALTIME} copyLabel="Realtime URL" /> },
            { label: "Live query example", value: <AwsCopyableValue value={`curl -X POST ${api.uris?.GRAPHQL || `http://${api.apiId}.appsync.ingress.localhost/graphql`} -H "x-api-key: <KEY>" -H "Content-Type: application/json" -d '{"query":"query { hello }"}'`} copyLabel="GraphQL curl" /> },
          ]}
        />
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [col.selectedItems]);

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
