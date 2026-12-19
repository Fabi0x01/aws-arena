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
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import { fetchEdgeOverview } from "../api";
import { awsJson } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

export function CognitoPage() {
  const { activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["edge", activeRegion], queryFn: () => fetchEdgeOverview(activeRegion) });
  const pools = q.data?.user_pools ?? [];
  const col = useResourceCollection({
    items: pools,
    filterText: (p) => `${p.Name || ""} ${p.Id || ""}`,
  });

  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [poolName, setPoolName] = useState("");
  const [clientName, setClientName] = useState("web-client");
  const [clients, setClients] = useState<Array<{ ClientId?: string; ClientName?: string }>>([]);
  const [busy, setBusy] = useState(false);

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
    setClients([]);
  }, [selectedId]);

  useEffect(() => {
    if (!selectedId) {
      clearSplitPanel();
      return;
    }
    const pool = pools.find((p) => p.Id === selectedId);
    if (!pool?.Id) { clearSplitPanel(); return; }
    setSplitPanel({
      header: `User pool: ${pool.Name || pool.Id}`,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs columns={2} items={[{ label: "User pool ID", value: <span className="aws-mono">{pool.Id}</span> }, { label: "Name", value: pool.Name || "—" }]} />
          <SpaceBetween direction="horizontal" size="xs">
            <Input value={clientName} onChange={({ detail }) => setClientName(detail.value)} placeholder="app-client" />
            <Button
              variant="primary"
              onClick={() =>
                run("Created app client", async () => {
                  const res = await awsJson<{ UserPoolClient?: { ClientId?: string; ClientName?: string } }>(
                    "cognito-idp",
                    "AWSCognitoIdentityProviderService",
                    "CreateUserPoolClient",
                    { UserPoolId: pool.Id, ClientName: clientName.trim() },
                    "1.1",
                    activeRegion,
                  );
                  if (res.UserPoolClient) setClients((prev) => [...prev, res.UserPoolClient!]);
                })
              }
            >
              Create app client
            </Button>
          </SpaceBetween>
          {clients.length > 0 && (
            <Table
              variant="embedded"
              items={clients}
              columnDefinitions={[
                { id: "name", header: "Client name", cell: (c) => c.ClientName || "—" },
                { id: "id", header: "Client ID", cell: (c) => <span className="aws-mono">{c.ClientId || "—"}</span> },
              ]}
            />
          )}
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedId, q.data, clientName, clients, activeRegion]);

  return (
    <SpaceBetween size="l">
      <Table
        loading={q.isLoading}
        selectionType="single"
        selectedItems={pools.filter((p) => p.Id === selectedId)}
        onSelectionChange={({ detail }) => { setClients([]); setSelectedId(detail.selectedItems[0]?.Id || null); }}
        trackBy="Id"
        header={
          <Header
            variant="h1"
            counter={`(${col.filteredItems.length}/${pools.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <Button
                  disabled={!selectedId}
                  onClick={() => selectedId && run("Deleted user pool", () => awsJson("cognito-idp", "AWSCognitoIdentityProviderService", "DeleteUserPool", { UserPoolId: selectedId }, "1.1", activeRegion))}
                >
                  Delete
                </Button>
                <Button variant="primary" onClick={() => { setPoolName(""); setCreateOpen(true); }}>Create user pool</Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="cognito" size="md" /><span>User pools</span></span>
          </Header>
        }
        filter={col.filterControl("Filter user pools")}
        pagination={col.paginationControl()}
        preferences={col.preferencesControl()}
        items={col.pageItems}
        columnDefinitions={[
          { id: "name", header: "Pool name", cell: (p) => <ResourceLabel type="user-pool"><Link onFollow={() => setSelectedId(p.Id || null)}>{p.Name || p.Id}</Link></ResourceLabel> },
          { id: "id", header: "Pool ID", cell: (p) => <span className="aws-mono">{p.Id}</span> },
        ]}
        empty={<Box textAlign="center">No Cognito user pools yet.</Box>}
      />

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create user pool"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setCreateOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Created user pool", async () => { await awsJson("cognito-idp", "AWSCognitoIdentityProviderService", "CreateUserPool", { PoolName: poolName.trim() }, "1.1", activeRegion); setCreateOpen(false); })}>Create</Button></SpaceBetween></Box>}
      >
        <FormField label="Pool name"><Input value={poolName} onChange={({ detail }) => setPoolName(detail.value)} placeholder="app-users" /></FormField>
      </Modal>
    </SpaceBetween>
  );
}
