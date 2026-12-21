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
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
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

interface AppConfigApp {
  Id?: string;
  Name?: string;
  Description?: string;
}

export function AppConfigPage() {
  const { activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  useLayoutContentType("table");

  const q = useQuery({
    queryKey: ["appconfig", activeRegion],
    queryFn: () => awsRest<{ Items?: AppConfigApp[] }>("appconfig", "ListApplications", "GET", "/applications", { region: activeRegion, parseJson: true }),
  });

  const selectRef = useRef<((items: readonly AppConfigApp[]) => void) | null>(null);
  const columns = useMemo<AwsColumnDef<AppConfigApp>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (a) => a.Name || "", cell: (a) => <Link onFollow={() => selectRef.current?.([a])}>{a.Name || "—"}</Link> },
      { id: "id", header: "ID", sortValue: (a) => a.Id || "", cell: (a) => <AwsCopyableValue value={a.Id} copyLabel="Application ID" /> },
      { id: "desc", header: "Description", sortValue: (a) => a.Description || "", cell: (a) => a.Description || "—" },
    ],
    [],
  );

  const col = useAwsCollection<AppConfigApp>({
    items: q.data?.Items ?? [],
    columnDefinitions: columns,
    trackBy: (a) => a.Id || a.Name || "",
    storageKey: "appconfig.applications",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter applications",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (a) => a.Name },
      { key: "id", propertyLabel: "ID", getValue: (a) => a.Id },
      { key: "description", propertyLabel: "Description", getValue: (a) => a.Description },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No applications",
    emptySubtitle: "No AppConfig applications found.",
    emptyAction: <Button variant="primary" onClick={() => setCreateOpen(true)}>Create application</Button>,
    tableLabel: "AppConfig applications",
  });
  selectRef.current = col.setSelectedItems;

  const [createOpen, setCreateOpen] = useState(false);
  const [deleteModal, setDeleteModal] = useState<AppConfigApp[] | null>(null);
  const [name, setName] = useState("");
  const [desc, setDesc] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (col.selectedItems.length !== 1) { clearSplitPanel(); return; }
    const a = col.selectedItems[0];
    setSplitPanel({
      header: `Application: ${a.Name || a.Id || ""}`,
      content: (
        <KeyValuePairs
          columns={2}
          items={[
            { label: "Name", value: a.Name || "—" },
            { label: "ID", value: <AwsCopyableValue value={a.Id} copyLabel="Application ID" /> },
            { label: "Description", value: a.Description || "—" },
          ]}
        />
      ),
    });
  }, [col.selectedItems, setSplitPanel, clearSplitPanel]);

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

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create application"
        description="Organize runtime configurations and feature flags in AWS AppConfig."
        service="appconfig"
        view="applications"
        iconId="appconfig"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!name.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
      >
        <Container header={<Header variant="h2">Application details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Name">
              <Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="feature-flags" />
            </FormField>
            <FormField label="Description - optional">
              <Input value={desc} onChange={({ detail }) => setDesc(detail.value)} placeholder="Application runtime flags" />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {q.isError && <AccessDeniedAlert error={q.error} />}

      <Table<AppConfigApp>
        {...col.tableProps}
        stickyHeader={false}
        header={
          <Header
            variant="h1"
            counter={col.headerCounter}
            info={<AwsInfoLink service="appconfig" view="applications" />}
            description="Deploy dynamic configuration and feature flags safely."
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => void q.refetch()} />
                <ButtonDropdown
                  disabled={col.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteModal([...col.selectedItems]);
                  }}
                  items={[{ id: "delete", text: col.selectedItems.length > 1 ? `Delete (${col.selectedItems.length})` : "Delete" }]}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => setCreateOpen(true)}>Create application</Button>
              </SpaceBetween>
            }
          >
            <SpaceBetween direction="horizontal" size="xs">
              <ServiceIcon id="appconfig" size="sm" />
              <span>AWS AppConfig Applications</span>
            </SpaceBetween>
          </Header>
        }
      />

      <AwsConfirmDeleteModal
        visible={deleteModal !== null}
        title={`Delete application${(deleteModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="application"
        resourceNames={(deleteModal ?? []).map((a) => a.Name || a.Id || "")}
        confirmWord={(deleteModal?.length ?? 0) === 1 ? deleteModal![0].Name || deleteModal![0].Id || "delete" : "delete"}
        loading={busy}
        onDismiss={() => setDeleteModal(null)}
        onConfirm={async () => {
          const items = deleteModal ?? [];
          if (items.length === 0) return;
          setBusy(true);
          try {
            for (const a of items) {
              if (a.Id) await awsRest("appconfig", "DeleteApplication", "DELETE", `/applications/${encodeURIComponent(a.Id)}`, { region: activeRegion });
            }
            notifySuccess(`Deleted ${items.length} application(s)`);
            col.setSelectedItems([]);
            setDeleteModal(null);
            qc.invalidateQueries({ queryKey: ["appconfig"] });
          } catch (e) {
            notifyError("Delete application failed", e instanceof Error ? e.message : String(e));
          } finally {
            setBusy(false);
          }
        }}
      />
    </SpaceBetween>
  );
}
