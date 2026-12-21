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
import StatusIndicator from "@cloudscape-design/components/status-indicator";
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

interface ShareRow {
  resourceShareArn: string;
  name: string;
  owningAccountId: string;
  status: string;
}

export function RAMPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const owner = route.view === "shared-with-me" ? "OTHER-ACCOUNTS" : "SELF";
  useLayoutContentType("table");

  const q = useQuery({
    queryKey: ["ram", owner, activeRegion],
    queryFn: () => awsRest<{ resourceShares?: ShareRow[] }>("ram", "GetResourceShares", "POST", "/getresourceshares", {
      body: { resourceOwner: owner },
      region: activeRegion,
      parseJson: true,
    }),
  });

  const selectRef = useRef<((items: readonly ShareRow[]) => void) | null>(null);
  const columns = useMemo<AwsColumnDef<ShareRow>[]>(
    () => [
      { id: "name", header: "Share name", alwaysVisible: true, sortValue: (s) => s.name, cell: (s) => <Link onFollow={() => selectRef.current?.([s])}>{s.name}</Link> },
      { id: "owner", header: "Owner account", sortValue: (s) => s.owningAccountId, cell: (s) => <AwsCopyableValue value={s.owningAccountId} copyLabel="Owner account ID" /> },
      { id: "status", header: "Status", sortValue: (s) => s.status, cell: (s) => <StatusIndicator type="success">{s.status}</StatusIndicator> },
      { id: "arn", header: "ARN", defaultVisible: false, sortValue: (s) => s.resourceShareArn, cell: (s) => <AwsCopyableValue value={s.resourceShareArn} copyLabel="Share ARN" /> },
    ],
    [],
  );

  const col = useAwsCollection<ShareRow>({
    items: q.data?.resourceShares ?? [],
    columnDefinitions: columns,
    trackBy: (s) => s.resourceShareArn,
    storageKey: `ram.${owner}`,
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter resource shares",
    filteringProperties: [
      { key: "name", propertyLabel: "Share name", getValue: (s) => s.name },
      { key: "owner", propertyLabel: "Owner account", getValue: (s) => s.owningAccountId },
      { key: "status", propertyLabel: "Status", getValue: (s) => s.status },
    ],
    resetKey: `${activeRegion}:${owner}`,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No resource shares",
    emptySubtitle: "No resource shares found.",
    tableLabel: "RAM resource shares",
  });
  selectRef.current = col.setSelectedItems;

  const [createOpen, setCreateOpen] = useState(false);
  const [deleteModal, setDeleteModal] = useState<ShareRow[] | null>(null);
  const [name, setName] = useState("");
  const [resourceArn, setResourceArn] = useState("");
  const [principal, setPrincipal] = useState("");
  const [editShare, setEditShare] = useState<ShareRow | null>(null);
  const [editName, setEditName] = useState("");
  const [editAllowExt, setEditAllowExt] = useState("true");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (col.selectedItems.length !== 1) { clearSplitPanel(); return; }
    const s = col.selectedItems[0];
    setSplitPanel({
      header: `Resource share: ${s.name}`,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Share name", value: s.name },
              { label: "Status", value: <StatusIndicator type="success">{s.status}</StatusIndicator> },
              { label: "Owner account", value: <AwsCopyableValue value={s.owningAccountId} copyLabel="Owner account ID" /> },
              { label: "Share ARN", value: <AwsCopyableValue value={s.resourceShareArn} copyLabel="Share ARN" /> },
            ]}
          />
          <SpaceBetween direction="horizontal" size="xs">
            <Button onClick={() => { setEditShare(s); setEditName(s.name); setEditAllowExt("true"); }}>
              Edit resource share
            </Button>
          </SpaceBetween>
        </SpaceBetween>
      ),
    });
  }, [col.selectedItems, setSplitPanel, clearSplitPanel]);

  const handleCreate = async () => {
    setBusy(true);
    try {
      await awsRest("ram", "CreateResourceShare", "POST", "/createresourceshare", {
        body: {
          name: name.trim(),
          resourceArns: resourceArn.split(",").map((s) => s.trim()).filter(Boolean),
          principals: principal.split(",").map((s) => s.trim()).filter(Boolean),
        },
        region: activeRegion,
        parseJson: true,
      });
      notifySuccess(`Created RAM resource share ${name.trim()}`);
      setCreateOpen(false);
      setName("");
      qc.invalidateQueries({ queryKey: ["ram"] });
    } catch (e) {
      notifyError("Create share failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create resource share"
        description="Share AWS resources across accounts, organizational units, or your entire organization."
        service="ram"
        view={route.view || "shared-by-me"}
        iconId="ram"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!name.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
      >
        <Container header={<Header variant="h2">Resource share details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Share name">
              <Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="shared-tgw" />
            </FormField>
            <FormField label="Resource ARNs (comma-separated)">
              <Input value={resourceArn} onChange={({ detail }) => setResourceArn(detail.value)} placeholder="arn:aws:ec2:us-east-1:111111111111:transit-gateway/tgw-..." />
            </FormField>
            <FormField label="Principals (Account ID, OU ARN, or Org ARN)">
              <Input value={principal} onChange={({ detail }) => setPrincipal(detail.value)} placeholder="222222222222" />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {q.error && <AccessDeniedAlert error={q.error} />}

      <Table<ShareRow>
        {...col.tableProps}
        stickyHeader={false}
        header={
          <Header
            variant="h1"
            counter={col.headerCounter}
            info={<AwsInfoLink service="ram" view={route.view || "shared-by-me"} />}
            description="Share Subnets and Transit Gateways across accounts, OUs, and Organizations."
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => void q.refetch()}>Refresh</Button>
                {owner === "SELF" && (
                  <>
                    <ButtonDropdown
                      disabled={col.selectedItems.length === 0 || busy}
                      onItemClick={({ detail }) => {
                        if (detail.id === "delete") setDeleteModal([...col.selectedItems]);
                      }}
                      items={[{ id: "delete", text: col.selectedItems.length > 1 ? `Delete (${col.selectedItems.length})` : "Delete" }]}
                    >
                      Actions
                    </ButtonDropdown>
                    <Button variant="primary" onClick={() => setCreateOpen(true)}>Create resource share</Button>
                  </>
                )}
              </SpaceBetween>
            }
          >
            <SpaceBetween direction="horizontal" size="xs">
              <ServiceIcon id="ram" size="sm" />
              <span>{owner === "SELF" ? "RAM: Shared by me" : "RAM: Shared with me"}</span>
            </SpaceBetween>
          </Header>
        }
      />

      <AwsConfirmDeleteModal
        visible={deleteModal !== null}
        title={`Delete resource share${(deleteModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="resource share"
        resourceNames={(deleteModal ?? []).map((s) => s.name)}
        confirmWord={(deleteModal?.length ?? 0) === 1 ? deleteModal![0].name : "delete"}
        loading={busy}
        onDismiss={() => setDeleteModal(null)}
        onConfirm={async () => {
          const items = deleteModal ?? [];
          if (items.length === 0) return;
          setBusy(true);
          try {
            for (const s of items) {
              await awsRest("ram", "DeleteResourceShare", "DELETE", `/deleteresourceshare?resourceShareArn=${encodeURIComponent(s.resourceShareArn)}`, { region: activeRegion });
            }
            notifySuccess(`Deleted ${items.length} resource share(s)`);
            col.setSelectedItems([]);
            setDeleteModal(null);
            qc.invalidateQueries({ queryKey: ["ram"] });
          } catch (e) {
            notifyError("Delete share failed", e instanceof Error ? e.message : String(e));
          } finally {
            setBusy(false);
          }
        }}
      />

      <Modal
        visible={editShare !== null}
        onDismiss={() => setEditShare(null)}
        header={`Edit resource share ${editShare?.name || ""}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setEditShare(null)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={async () => {
                  if (!editShare) return;
                  setBusy(true);
                  try {
                    await awsRest("ram", "UpdateResourceShare", "POST", "/updateresourceshare", {
                      body: {
                        resourceShareArn: editShare.resourceShareArn,
                        name: editName.trim() || editShare.name,
                        allowExternalPrincipals: editAllowExt === "true",
                      },
                      region: activeRegion,
                      parseJson: true,
                    });
                    notifySuccess(`Updated ${editName.trim() || editShare.name}`);
                    setEditShare(null);
                    qc.invalidateQueries({ queryKey: ["ram"] });
                  } catch (e) {
                    notifyError("Update share failed", e instanceof Error ? e.message : String(e));
                  } finally {
                    setBusy(false);
                  }
                }}
              >
                Save
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Share name">
            <Input value={editName} onChange={({ detail }) => setEditName(detail.value)} />
          </FormField>
          <FormField label="Allow external principals">
            <Input value={editAllowExt} onChange={({ detail }) => setEditAllowExt(detail.value)} placeholder="true or false" />
          </FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
