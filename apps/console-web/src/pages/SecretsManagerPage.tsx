import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import { apiGet, fetchOpsOverview } from "../api";
import { awsJson } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

export function SecretsManagerPage() {
  const { activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["ops", activeRegion], queryFn: () => fetchOpsOverview("", "", activeRegion) });
  const secrets = q.data?.secrets ?? [];
  const col = useResourceCollection({
    items: secrets,
    filterText: (s) => `${s.Name || ""} ${s.ARN || ""}`,
  });

  const [selectedName, setSelectedName] = useState<string | null>(null);
  const [revealed, setRevealed] = useState<string | null>(null);
  const [editVal, setEditVal] = useState("");
  const [createOpen, setCreateOpen] = useState(false);
  const [newName, setNewName] = useState("");
  const [newVal, setNewVal] = useState('{"password":"change-me"}');
  const [busy, setBusy] = useState(false);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try { await fn(); notifySuccess(label); qc.invalidateQueries({ queryKey: ["ops"] }); }
    catch (e) { notifyError(`${label} failed`, e instanceof Error ? e.message : String(e)); }
    finally { setBusy(false); }
  };

  useEffect(() => {
    setRevealed(null);
    setEditVal("");
  }, [selectedName]);

  useEffect(() => {
    if (!selectedName) { clearSplitPanel(); return; }
    if (!secrets.some((s) => s.Name === selectedName)) { clearSplitPanel(); return; }
    setSplitPanel({
      header: `Secret: ${selectedName}`,
      content: (
        <SpaceBetween size="m">
          <SpaceBetween direction="horizontal" size="xs">
            <Button
              variant="primary"
              loading={busy}
              onClick={async () => {
                setBusy(true);
                try {
                  const res = await apiGet<{ SecretString?: string }>(`/api/console/secrets/value?secretId=${encodeURIComponent(selectedName)}&region=${encodeURIComponent(activeRegion)}`);
                  const val = res.SecretString ?? "";
                  setRevealed(val);
                  setEditVal(val);
                } catch (e) {
                  notifyError("GetSecretValue failed", e instanceof Error ? e.message : String(e));
                } finally {
                  setBusy(false);
                }
              }}
            >
              Retrieve secret value
            </Button>
            {revealed !== null && (
              <CopyToClipboard textToCopy={revealed} copyButtonText="Copy value" copySuccessText="Copied" copyErrorText="Failed" />
            )}
          </SpaceBetween>
          {revealed !== null && (
            <pre className="aws-mono" style={{ margin: 0, padding: 10, borderRadius: 6, background: "rgba(15,20,26,0.06)", fontSize: 12 }}>
              {revealed}
            </pre>
          )}
          <FormField label="Update secret value (PutSecretValue)">
            <Textarea rows={4} className="aws-code-editor" value={editVal} onChange={({ detail }) => setEditVal(detail.value)} />
          </FormField>
          <Button
            loading={busy}
            onClick={() => run("Updated secret value", async () => { await awsJson("secretsmanager", "secretsmanager", "PutSecretValue", { SecretId: selectedName, SecretString: editVal }, "1.1", activeRegion); setRevealed(editVal); })}
          >
            Save new value
          </Button>
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedName, secrets, revealed, editVal, busy, activeRegion]);

  return (
    <SpaceBetween size="l">
      <Table
        loading={q.isLoading}
        selectionType="single"
        selectedItems={secrets.filter((s) => s.Name === selectedName)}
        onSelectionChange={({ detail }) => { setRevealed(null); setEditVal(""); setSelectedName(detail.selectedItems[0]?.Name || null); }}
        trackBy="Name"
        header={
          <Header
            variant="h1"
            counter={`(${col.filteredItems.length}/${secrets.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <Button disabled={!selectedName} onClick={() => selectedName && run("Deleted secret", () => awsJson("secretsmanager", "secretsmanager", "DeleteSecret", { SecretId: selectedName, ForceDeleteWithoutRecovery: true }, "1.1", activeRegion))}>Delete</Button>
                <Button variant="primary" onClick={() => { setNewName(""); setCreateOpen(true); }}>Store a new secret</Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="secretsmanager" size="md" /><span>Secrets</span></span>
          </Header>
        }
        filter={col.filterControl("Filter secrets")}
        pagination={col.paginationControl()}
        preferences={col.preferencesControl()}
        items={col.pageItems}
        columnDefinitions={[
          { id: "name", header: "Secret name", cell: (s) => <ResourceLabel type="secret"><Link onFollow={() => setSelectedName(s.Name || null)}>{s.Name}</Link></ResourceLabel> },
          { id: "arn", header: "ARN", cell: (s) => <span className="aws-mono">{s.ARN || "—"}</span> },
        ]}
        empty={<Box textAlign="center">No secrets yet.</Box>}
      />

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Store a new secret"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setCreateOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Created secret", async () => { await awsJson("secretsmanager", "secretsmanager", "CreateSecret", { Name: newName.trim(), SecretString: newVal }, "1.1", activeRegion); setCreateOpen(false); })}>Store</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="Secret name"><Input value={newName} onChange={({ detail }) => setNewName(detail.value)} placeholder="app/db/password" /></FormField>
          <FormField label="Secret value"><Textarea rows={5} className="aws-code-editor" value={newVal} onChange={({ detail }) => setNewVal(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
