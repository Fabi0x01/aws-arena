import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import { apiGet, fetchOpsOverview } from "../api";
import { awsJson, prettyJson } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface SecretDetailResp {
  description?: {
    ARN?: string;
    Name?: string;
    Description?: string;
    LastChangedDate?: number;
    DeletedDate?: number;
    Tags?: Array<{ Key: string; Value: string }>;
  };
  versions?: Array<{ VersionId: string; VersionStages?: string[]; CreatedDate?: number }>;
  resource_policy?: string;
  policy_error?: string;
}

export function SecretsManagerPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["ops", activeRegion], queryFn: () => fetchOpsOverview("", "", activeRegion) });
  const secrets = q.data?.secrets ?? [];
  const col = useResourceCollection({
    items: secrets,
    filterText: (s) => `${s.Name || ""} ${s.ARN || ""}`,
    resetKey: activeRegion,
  });

  const [selectedName, setSelectedName] = useState<string | null>(null);
  const lastDeepLinkRef = useRef<string | null>(null);
  const [revealed, setRevealed] = useState<string | null>(null);
  const [editVal, setEditVal] = useState("");
  const [editDesc, setEditDesc] = useState("");
  const [policyDraft, setPolicyDraft] = useState("");
  const [tagKey, setTagKey] = useState("");
  const [tagVal, setTagVal] = useState("");
  const [createOpen, setCreateOpen] = useState(false);
  const [newName, setNewName] = useState("");
  const [newDesc, setNewDesc] = useState("");
  const [newVal, setNewVal] = useState('{"password":"change-me"}');
  const [busy, setBusy] = useState(false);
  const activeSelRef = useRef<string>("");
  const seededKeyRef = useRef<string>("");

  const detailQ = useQuery({
    queryKey: ["secret-detail", activeRegion, selectedName],
    queryFn: () =>
      apiGet<SecretDetailResp>(
        `/api/console/secrets/detail?secretId=${encodeURIComponent(selectedName!)}&region=${encodeURIComponent(activeRegion)}`,
      ),
    enabled: Boolean(selectedName),
  });

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      qc.invalidateQueries({ queryKey: ["ops"] });
      if (selectedName) qc.invalidateQueries({ queryKey: ["secret-detail", activeRegion, selectedName] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    setSelectedName(null);
  }, [activeRegion]);

  useEffect(() => {
    const rid = route.resourceId;
    if (!rid) {
      lastDeepLinkRef.current = null;
      return;
    }
    const key = `${activeRegion}:${rid}`;
    if (lastDeepLinkRef.current === key) return;
    const match = secrets.find((s) => s.Name === rid || s.ARN === rid);
    if (match?.Name) {
      lastDeepLinkRef.current = key;
      setSelectedName(match.Name);
    }
  }, [route.resourceId, activeRegion, secrets]);

  useEffect(() => {
    activeSelRef.current = `${activeRegion}:${selectedName || ""}`;
    setRevealed(null);
    setEditVal("");
    setEditDesc("");
    setPolicyDraft("");
    setTagKey("");
    setTagVal("");
    seededKeyRef.current = "";
  }, [selectedName, activeRegion]);

  useEffect(() => {
    const curKey = `${activeRegion}:${selectedName || ""}`;
    if (!detailQ.data || !selectedName || seededKeyRef.current === curKey) return;
    seededKeyRef.current = curKey;
    setEditDesc(detailQ.data.description?.Description || "");
    setPolicyDraft(detailQ.data.resource_policy ? prettyJson(detailQ.data.resource_policy) : "");
  }, [detailQ.data, selectedName, activeRegion]);

  useEffect(() => {
    if (!selectedName || !secrets.some((s) => s.Name === selectedName)) {
      clearSplitPanel();
      return;
    }
    const desc = detailQ.data?.description;
    const versions = detailQ.data?.versions ?? [];
    const tags = desc?.Tags ?? [];

    setSplitPanel({
      header: `Secret: ${selectedName}`,
      content: (
        <Tabs
          tabs={[
            {
              id: "overview",
              label: "Overview & Value",
              content: (
                <SpaceBetween size="m">
                  {detailQ.isError && (
                    <Alert type="error" header="Failed to load secret details">
                      {detailQ.error instanceof Error ? detailQ.error.message : String(detailQ.error)}
                    </Alert>
                  )}
                  <KeyValuePairs
                    columns={2}
                    items={[
                      { label: "ARN", value: <span className="aws-mono">{desc?.ARN || "—"}</span> },
                      { label: "Description", value: desc?.Description || "—" },
                    ]}
                  />
                  <SpaceBetween direction="horizontal" size="xs">
                    <Input value={editDesc} onChange={({ detail }) => setEditDesc(detail.value)} placeholder="Update description" />
                    <Button loading={busy} onClick={() => run("Updated description", () => awsJson("secretsmanager", "secretsmanager", "UpdateSecret", { SecretId: selectedName, Description: editDesc }, "1.1", activeRegion))}>
                      Save description
                    </Button>
                  </SpaceBetween>
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button
                      variant="primary"
                      loading={busy}
                      onClick={async () => {
                        const reqKey = `${activeRegion}:${selectedName}`;
                        setBusy(true);
                        try {
                          const res = await apiGet<{ SecretString?: string }>(`/api/console/secrets/value?secretId=${encodeURIComponent(selectedName)}&region=${encodeURIComponent(activeRegion)}`);
                          if (activeSelRef.current !== reqKey) return;
                          const val = res.SecretString ?? "";
                          setRevealed(val);
                          setEditVal(val);
                        } catch (e) {
                          if (activeSelRef.current !== reqKey) return;
                          notifyError("GetSecretValue failed", e instanceof Error ? e.message : String(e));
                        } finally {
                          setBusy(false);
                        }
                      }}
                    >
                      Retrieve secret value
                    </Button>
                    <Button loading={busy} onClick={() => run("Rotated secret", () => awsJson("secretsmanager", "secretsmanager", "RotateSecret", { SecretId: selectedName }, "1.1", activeRegion))}>
                      Rotate secret
                    </Button>
                    <Button loading={busy} onClick={() => run("Restored secret", () => awsJson("secretsmanager", "secretsmanager", "RestoreSecret", { SecretId: selectedName }, "1.1", activeRegion))}>
                      Restore secret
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
            },
            {
              id: "versions",
              label: `Versions (${versions.length})`,
              content: (
                <Table
                  variant="embedded"
                  items={versions}
                  columnDefinitions={[
                    { id: "vid", header: "Version ID", cell: (v) => <span className="aws-mono">{v.VersionId}</span> },
                    { id: "stages", header: "Stages", cell: (v) => (v.VersionStages ?? []).map((st) => <Badge key={st} color={st === "AWSCURRENT" ? "green" : "grey"}>{st}</Badge>) },
                  ]}
                  empty={<Box>No versions found.</Box>}
                />
              ),
            },
            {
              id: "policy",
              label: "Resource policy",
              content: (
                <SpaceBetween size="s">
                  {detailQ.data?.policy_error && (
                    <Alert type="warning" header="Failed to load resource policy">
                      {detailQ.data.policy_error}
                    </Alert>
                  )}
                  <Textarea rows={8} className="aws-code-editor" value={policyDraft} onChange={({ detail }) => setPolicyDraft(detail.value)} placeholder='{"Version":"2012-10-17","Statement":[]}' />
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button variant="primary" loading={busy} onClick={() => run("Saved resource policy", async () => { JSON.parse(policyDraft); await awsJson("secretsmanager", "secretsmanager", "PutResourcePolicy", { SecretId: selectedName, ResourcePolicy: policyDraft }, "1.1", activeRegion); })}>
                      Save policy
                    </Button>
                    <Button loading={busy} onClick={() => run("Deleted resource policy", async () => { await awsJson("secretsmanager", "secretsmanager", "DeleteResourcePolicy", { SecretId: selectedName }, "1.1", activeRegion); setPolicyDraft(""); })}>
                      Delete policy
                    </Button>
                  </SpaceBetween>
                </SpaceBetween>
              ),
            },
            {
              id: "tags",
              label: `Tags (${tags.length})`,
              content: (
                <SpaceBetween size="s">
                  <SpaceBetween direction="horizontal" size="xs">
                    <Input value={tagKey} onChange={({ detail }) => setTagKey(detail.value)} placeholder="Key" />
                    <Input value={tagVal} onChange={({ detail }) => setTagVal(detail.value)} placeholder="Value" />
                    <Button loading={busy} disabled={!tagKey.trim()} onClick={() => run("Added tag", async () => { await awsJson("secretsmanager", "secretsmanager", "TagResource", { SecretId: selectedName, Tags: [{ Key: tagKey.trim(), Value: tagVal }] }, "1.1", activeRegion); setTagKey(""); setTagVal(""); })}>
                      Add tag
                    </Button>
                  </SpaceBetween>
                  <Table
                    variant="embedded"
                    items={tags}
                    columnDefinitions={[
                      { id: "k", header: "Key", cell: (t) => <span className="aws-mono">{t.Key}</span> },
                      { id: "v", header: "Value", cell: (t) => t.Value },
                      { id: "a", header: "Action", cell: (t) => <Button variant="inline-link" onClick={() => run("Removed tag", () => awsJson("secretsmanager", "secretsmanager", "UntagResource", { SecretId: selectedName, TagKeys: [t.Key] }, "1.1", activeRegion))}>Remove</Button> },
                    ]}
                    empty={<Box>No tags.</Box>}
                  />
                </SpaceBetween>
              ),
            },
          ]}
        />
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedName, secrets, detailQ.data, detailQ.isError, detailQ.error, revealed, editVal, editDesc, policyDraft, tagKey, tagVal, busy, activeRegion]);

  return (
    <SpaceBetween size="l">
      <Table
        loading={q.isLoading}
        selectionType="single"
        selectedItems={secrets.filter((s) => s.Name === selectedName)}
        onSelectionChange={({ detail }) => setSelectedName(detail.selectedItems[0]?.Name || null)}
        trackBy="Name"
        header={
          <Header
            variant="h1"
            counter={`(${col.filteredItems.length}/${secrets.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <Button disabled={!selectedName} onClick={() => selectedName && run("Deleted secret", () => awsJson("secretsmanager", "secretsmanager", "DeleteSecret", { SecretId: selectedName, RecoveryWindowInDays: 7 }, "1.1", activeRegion))}>Delete</Button>
                <Button variant="primary" onClick={() => { setNewName(""); setNewDesc(""); setCreateOpen(true); }}>Store a new secret</Button>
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
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setCreateOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} disabled={!newName.trim()} onClick={() => run("Created secret", async () => { await awsJson("secretsmanager", "secretsmanager", "CreateSecret", { Name: newName.trim(), Description: newDesc, SecretString: newVal }, "1.1", activeRegion); setCreateOpen(false); })}>Store</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="Secret name"><Input value={newName} onChange={({ detail }) => setNewName(detail.value)} placeholder="app/db/password" /></FormField>
          <FormField label="Description"><Input value={newDesc} onChange={({ detail }) => setNewDesc(detail.value)} placeholder="Database credentials" /></FormField>
          <FormField label="Secret value"><Textarea rows={5} className="aws-code-editor" value={newVal} onChange={({ detail }) => setNewVal(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
