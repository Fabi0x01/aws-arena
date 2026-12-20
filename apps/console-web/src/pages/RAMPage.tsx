import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface ShareRow {
  resourceShareArn: string;
  name: string;
  owningAccountId: string;
  status: string;
}

export function RAMPage() {
  const { route, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const owner = route.view === "shared-with-me" ? "OTHER-ACCOUNTS" : "SELF";

  const q = useQuery({
    queryKey: ["ram", owner, activeRegion],
    queryFn: () => awsRest<{ resourceShares?: ShareRow[] }>("ram", "GetResourceShares", "POST", "/getresourceshares", {
      body: { resourceOwner: owner },
      region: activeRegion,
      parseJson: true,
    }),
  });
  const col = useResourceCollection({
    items: q.data?.resourceShares ?? [],
    filterText: (s) => `${s.name} ${s.resourceShareArn} ${s.owningAccountId}`,
    resetKey: `${activeRegion}:${owner}`,
  });

  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("");
  const [resourceArn, setResourceArn] = useState("");
  const [principal, setPrincipal] = useState("");
  const [busy, setBusy] = useState(false);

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

  const handleDelete = async (shareArn: string) => {
    setBusy(true);
    try {
      await awsRest("ram", "DeleteResourceShare", "DELETE", `/deleteresourceshare?resourceShareArn=${encodeURIComponent(shareArn)}`, { region: activeRegion });
      notifySuccess("Deleted resource share");
      qc.invalidateQueries({ queryKey: ["ram"] });
    } catch (e) {
      notifyError("Delete share failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Share Subnets and Transit Gateways across accounts, OUs, and Organizations."
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button iconName="refresh" onClick={() => void q.refetch()}>Refresh</Button>
            {owner === "SELF" && <Button variant="primary" onClick={() => setCreateOpen(true)}>Create resource share</Button>}
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs">
          <ServiceIcon id="ram" size="sm" />
          <span>{owner === "SELF" ? "RAM: Shared by me" : "RAM: Shared with me"}</span>
        </SpaceBetween>
      </Header>

      {q.error && <AccessDeniedAlert error={q.error} />}

      <Table
        loading={q.isLoading}
        items={col.pageItems}
        trackBy="resourceShareArn"
        filter={col.filterControl("Filter resource shares")}
        pagination={col.paginationControl()}
        preferences={col.preferencesControl()}
        empty={<Box textAlign="center" color="text-body-secondary">No resource shares found.</Box>}
        columnDefinitions={[
          { id: "name", header: "Share name", cell: (s) => s.name },
          { id: "owner", header: "Owner account", cell: (s) => s.owningAccountId },
          { id: "status", header: "Status", cell: (s) => <StatusIndicator type="success">{s.status}</StatusIndicator> },
          {
            id: "actions",
            header: "Actions",
            cell: (s) => owner === "SELF" ? (
              <Button disabled={busy} onClick={() => void handleDelete(s.resourceShareArn)}>Delete</Button>
            ) : null,
          },
        ]}
      />

      {createOpen && (
        <Modal
          visible
          onDismiss={() => setCreateOpen(false)}
          header="Create resource share"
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
            <FormField label="Share name"><Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="shared-tgw" /></FormField>
            <FormField label="Resource ARNs (comma-separated)"><Input value={resourceArn} onChange={({ detail }) => setResourceArn(detail.value)} placeholder="arn:aws:ec2:us-east-1:111111111111:transit-gateway/tgw-..." /></FormField>
            <FormField label="Principals (Account ID, OU ARN, or Org ARN)"><Input value={principal} onChange={({ detail }) => setPrincipal(detail.value)} placeholder="222222222222" /></FormField>
          </SpaceBetween>
        </Modal>
      )}
    </SpaceBetween>
  );
}
