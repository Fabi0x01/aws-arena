import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface AppConfigApp {
  Id?: string;
  Name?: string;
  Description?: string;
}

export function AppConfigPage() {
  const { activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  const q = useQuery({
    queryKey: ["appconfig", activeRegion],
    queryFn: () => awsRest<{ Items?: AppConfigApp[] }>("appconfig", "ListApplications", "GET", "/applications", { region: activeRegion, parseJson: true }),
  });

  const apps = q.data?.Items ?? [];
  const col = useResourceCollection({
    items: apps,
    filterText: (a) => `${a.Name || ""} ${a.Id || ""} ${a.Description || ""}`,
    resetKey: activeRegion,
  });

  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("");
  const [desc, setDesc] = useState("");
  const [busy, setBusy] = useState(false);

  const handleCreate = async () => {
    setBusy(true);
    try {
      await awsRest("appconfig", "CreateApplication", "POST", "/applications", { body: { Name: name.trim(), Description: desc.trim() }, region: activeRegion, parseJson: true });
      notifySuccess(`Created AppConfig application ${name.trim()}`);
      setCreateOpen(false);
      setName("");
      setDesc("");
      qc.invalidateQueries({ queryKey: ["appconfig"] });
    } catch (e) {
      notifyError("Create application failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async (id: string) => {
    setBusy(true);
    try {
      await awsRest("appconfig", "DeleteApplication", "DELETE", `/applications/${encodeURIComponent(id)}`, { region: activeRegion });
      notifySuccess(`Deleted AppConfig application ${id}`);
      qc.invalidateQueries({ queryKey: ["appconfig"] });
    } catch (e) {
      notifyError("Delete application failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Deploy dynamic configuration and feature flags safely."
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button iconName="refresh" onClick={() => void q.refetch()}>Refresh</Button>
            <Button variant="primary" onClick={() => setCreateOpen(true)}>Create application</Button>
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs">
          <ServiceIcon id="appconfig" size="sm" />
          <span>AWS AppConfig Applications</span>
        </SpaceBetween>
      </Header>

      {q.isError && <AccessDeniedAlert error={q.error} />}

      <Table
        loading={q.isLoading}
        items={col.pageItems}
        trackBy="Id"
        filter={col.filterControl("Filter applications")}
        pagination={col.paginationControl()}
        preferences={col.preferencesControl()}
        empty={<Box textAlign="center" color="text-body-secondary">No AppConfig applications found.</Box>}
        columnDefinitions={[
          { id: "name", header: "Name", cell: (a) => a.Name || "—" },
          { id: "id", header: "ID", cell: (a) => a.Id || "—" },
          { id: "desc", header: "Description", cell: (a) => a.Description || "—" },
          {
            id: "actions",
            header: "Actions",
            cell: (a) => a.Id ? (
              <Button disabled={busy} onClick={() => void handleDelete(a.Id!)}>Delete</Button>
            ) : null,
          },
        ]}
      />

      {createOpen && (
        <Modal
          visible
          onDismiss={() => setCreateOpen(false)}
          header="Create AppConfig application"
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
            <FormField label="Name">
              <Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="feature-flags" />
            </FormField>
            <FormField label="Description">
              <Input value={desc} onChange={({ detail }) => setDesc(detail.value)} placeholder="Application runtime flags" />
            </FormField>
          </SpaceBetween>
        </Modal>
      )}
    </SpaceBetween>
  );
}
