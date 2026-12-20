import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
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
  const { activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  const q = useQuery({
    queryKey: ["appsync", activeRegion],
    queryFn: () => awsRest<{ graphqlApis?: GraphqlApi[] }>("appsync", "ListGraphqlApis", "GET", "/v1/apis", { region: activeRegion, parseJson: true }),
  });

  const apis = q.data?.graphqlApis ?? [];
  const col = useResourceCollection({
    items: apis,
    filterText: (a) => `${a.name || ""} ${a.apiId || ""} ${a.authenticationType || ""}`,
    resetKey: activeRegion,
  });

  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("");
  const [authType, setAuthType] = useState("API_KEY");
  const [busy, setBusy] = useState(false);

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

  const handleDelete = async (apiId: string) => {
    setBusy(true);
    try {
      await awsRest("appsync", "DeleteGraphqlApi", "DELETE", `/v1/apis/${encodeURIComponent(apiId)}`, { region: activeRegion });
      notifySuccess(`Deleted AppSync API ${apiId}`);
      qc.invalidateQueries({ queryKey: ["appsync"] });
    } catch (e) {
      notifyError("Delete API failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Build and manage GraphQL APIs."
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button iconName="refresh" onClick={() => void q.refetch()}>Refresh</Button>
            <Button variant="primary" onClick={() => setCreateOpen(true)}>Create API</Button>
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs">
          <ServiceIcon id="appsync" size="sm" />
          <span>AWS AppSync APIs</span>
        </SpaceBetween>
      </Header>

      {q.isError && <AccessDeniedAlert error={q.error} />}

      <Table
        loading={q.isLoading}
        items={col.pageItems}
        trackBy="apiId"
        filter={col.filterControl("Filter GraphQL APIs")}
        pagination={col.paginationControl()}
        preferences={col.preferencesControl()}
        empty={<Box textAlign="center" color="text-body-secondary">No GraphQL APIs found.</Box>}
        columnDefinitions={[
          { id: "name", header: "Name", cell: (a) => <ResourceLabel type="api" name={a.name || a.apiId || "—"} /> },
          { id: "id", header: "API ID", cell: (a) => a.apiId || "—" },
          { id: "auth", header: "Authentication", cell: (a) => a.authenticationType || "—" },
          { id: "uri", header: "Endpoint", cell: (a) => a.uris?.GRAPHQL || "—" },
          {
            id: "actions",
            header: "Actions",
            cell: (a) => a.apiId ? (
              <Button disabled={busy} onClick={() => void handleDelete(a.apiId!)}>Delete</Button>
            ) : null,
          },
        ]}
      />

      {createOpen && (
        <Modal
          visible
          onDismiss={() => setCreateOpen(false)}
          header="Create GraphQL API"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" onClick={() => setCreateOpen(false)}>Cancel</Button>
                <Button variant="primary" loading={busy} disabled={!name.trim()} onClick={() => void handleCreate()}>Create</Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <FormField label="API name">
              <Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="my-graphql-api" />
            </FormField>
            <FormField label="Default authentication mode">
              <Select
                selectedOption={AUTH_OPTIONS.find((o) => o.value === authType) ?? AUTH_OPTIONS[0]}
                onChange={({ detail }) => setAuthType(detail.selectedOption.value || "API_KEY")}
                options={AUTH_OPTIONS}
              />
            </FormField>
          </SpaceBetween>
        </Modal>
      )}
    </SpaceBetween>
  );
}
