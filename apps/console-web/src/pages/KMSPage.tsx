import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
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
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import Toggle from "@cloudscape-design/components/toggle";
import { apiGet } from "../api";
import { awsJson, base64ToUtf8, prettyJson, utf8ToBase64 } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface KMSKeySummary {
  KeyId: string;
  KeyArn: string;
}

interface KMSAlias {
  AliasName: string;
  AliasArn?: string;
  TargetKeyId?: string;
}

interface KMSGrant {
  GrantId: string;
  GranteePrincipal: string;
  Operations?: string[];
}

interface KMSTag {
  TagKey: string;
  TagValue: string;
}

interface KMSKeyDetail {
  metadata?: { KeyMetadata?: { KeyId?: string; Arn?: string; Description?: string; KeyState?: string; KeyUsage?: string } };
  policy?: string;
  aliases?: KMSAlias[];
  rotation_enabled?: boolean;
  grants?: KMSGrant[];
  tags?: KMSTag[];
}

export function KMSPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  const [selectedKeyId, setSelectedKeyId] = useState<string | null>(null);
  const lastDeepLinkRef = useRef<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [desc, setDesc] = useState("");
  const [policyDraft, setPolicyDraft] = useState("");
  const [plaintext, setPlaintext] = useState("hello aws-arena");
  const [ciphertext, setCiphertext] = useState("");
  const [decrypted, setDecrypted] = useState("");
  const [dataKeyOut, setDataKeyOut] = useState<{ plain: string; cipher: string } | null>(null);
  const [newAlias, setNewAlias] = useState("");
  const [grantee, setGrantee] = useState("arn:aws:iam::111111111111:role/ArenaAdmin");
  const [tagKey, setTagKey] = useState("");
  const [tagVal, setTagVal] = useState("");
  const [busy, setBusy] = useState(false);

  const keysQ = useQuery({
    queryKey: ["kms-keys", activeRegion],
    queryFn: () => apiGet<{ Keys?: KMSKeySummary[]; Aliases?: KMSAlias[] }>(`/api/console/kms/keys?region=${encodeURIComponent(activeRegion)}`),
  });
  const detailQ = useQuery({
    queryKey: ["kms-key", activeRegion, selectedKeyId],
    queryFn: () => apiGet<KMSKeyDetail>(`/api/console/kms/key?keyId=${encodeURIComponent(selectedKeyId!)}&region=${encodeURIComponent(activeRegion)}`),
    enabled: Boolean(selectedKeyId),
  });
  const allAliases = keysQ.data?.Aliases ?? [];
  const keysCol = useResourceCollection({
    items: keysQ.data?.Keys ?? [],
    filterText: (k) => `${k.KeyId} ${k.KeyArn} ${allAliases.filter((a) => a.TargetKeyId === k.KeyId).map((a) => a.AliasName).join(" ")}`,
    resetKey: activeRegion,
  });

  useEffect(() => {
    setSelectedKeyId(null);
  }, [activeRegion]);

  useEffect(() => {
    const rid = route.resourceId;
    if (!rid) {
      lastDeepLinkRef.current = null;
      return;
    }
    const key = `${activeRegion}:${rid}`;
    if (lastDeepLinkRef.current === key) return;
    const keys = keysQ.data?.Keys ?? [];
    const aliasMatch = allAliases.find((a) => a.AliasName === rid);
    const match = keys.find(
      (k) => k.KeyId === rid || k.KeyArn === rid || (aliasMatch && k.KeyId === aliasMatch.TargetKeyId),
    );
    if (match?.KeyId) {
      lastDeepLinkRef.current = key;
      setSelectedKeyId(match.KeyId);
    }
  }, [route.resourceId, activeRegion, keysQ.data?.Keys, allAliases]);

  useEffect(() => {
    setPolicyDraft("");
    setCiphertext("");
    setDecrypted("");
    setDataKeyOut(null);
    setNewAlias("");
    setTagKey("");
    setTagVal("");
    setGrantee("");
  }, [selectedKeyId]);

  useEffect(() => {
    if (detailQ.data?.policy) {
      setPolicyDraft(prettyJson(detailQ.data.policy));
    } else if (detailQ.data) {
      setPolicyDraft("");
    }
  }, [detailQ.data]);

  const runKMS = async (label: string, fn: () => Promise<void>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      qc.invalidateQueries({ queryKey: ["kms-keys"] });
      if (selectedKeyId) qc.invalidateQueries({ queryKey: ["kms-key", activeRegion, selectedKeyId] });
      qc.invalidateQueries({ queryKey: ["home-counts"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleCreate = () =>
    runKMS("Created KMS key", async () => {
      await awsJson("kms", "TrentService", "CreateKey", { Description: desc || "Arena CMK", KeyUsage: "ENCRYPT_DECRYPT" }, "1.1", activeRegion);
      setCreateOpen(false);
      setDesc("");
    });

  const handleSavePolicy = () =>
    runKMS("Updated KMS key policy", async () => {
      if (!selectedKeyId) return;
      JSON.parse(policyDraft);
      await awsJson("kms", "TrentService", "PutKeyPolicy", { KeyId: selectedKeyId, PolicyName: "default", Policy: policyDraft }, "1.1", activeRegion);
    });

  const handleEncrypt = () =>
    runKMS("Encrypted plaintext with KMS key", async () => {
      if (!selectedKeyId) return;
      const res = await awsJson<{ CiphertextBlob: string }>(
        "kms", "TrentService", "Encrypt",
        { KeyId: selectedKeyId, Plaintext: utf8ToBase64(plaintext) },
        "1.1", activeRegion,
      );
      setCiphertext(res.CiphertextBlob || "");
    });

  const handleDecrypt = () =>
    runKMS("Decrypted ciphertext", async () => {
      if (!ciphertext.trim()) return;
      const res = await awsJson<{ Plaintext: string }>(
        "kms", "TrentService", "Decrypt",
        { KeyId: selectedKeyId || undefined, CiphertextBlob: ciphertext.trim() },
        "1.1", activeRegion,
      );
      setDecrypted(base64ToUtf8(res.Plaintext || ""));
    });

  const handleGenerateDataKey = () =>
    runKMS("Generated AES_256 data key", async () => {
      if (!selectedKeyId) return;
      const res = await awsJson<{ Plaintext: string; CiphertextBlob: string }>(
        "kms", "TrentService", "GenerateDataKey",
        { KeyId: selectedKeyId, KeySpec: "AES_256" },
        "1.1", activeRegion,
      );
      setDataKeyOut({ plain: res.Plaintext || "", cipher: res.CiphertextBlob || "" });
    });

  useEffect(() => {
    if (!selectedKeyId) {
      clearSplitPanel();
      return;
    }
    const meta = detailQ.data?.metadata?.KeyMetadata;
    const keyAliases = (detailQ.data?.aliases ?? []).filter((a) => !a.TargetKeyId || a.TargetKeyId === selectedKeyId);
    const grants = detailQ.data?.grants ?? [];
    const tags = detailQ.data?.tags ?? [];
    const rotEnabled = Boolean(detailQ.data?.rotation_enabled);

    setSplitPanel({
      header: `KMS Key: ${selectedKeyId}`,
      content: (
        <Tabs
          tabs={[
            {
              id: "policy",
              label: "Key policy",
              content: (
                <SpaceBetween size="s">
                  <KeyValuePairs
                    columns={3}
                    items={[
                      { label: "Key state", value: detailQ.isLoading ? <StatusIndicator type="loading">Loading</StatusIndicator> : <StatusIndicator type={meta?.KeyState === "Enabled" ? "success" : "warning"}>{meta?.KeyState || "Unknown"}</StatusIndicator> },
                      { label: "Usage", value: meta?.KeyUsage || "ENCRYPT_DECRYPT" },
                      { label: "Description", value: meta?.Description || "—" },
                    ]}
                  />
                  <Textarea rows={9} className="aws-code-editor" value={policyDraft} onChange={({ detail }) => setPolicyDraft(detail.value)} />
                  <Button variant="primary" loading={busy} onClick={handleSavePolicy}>Save key policy</Button>
                </SpaceBetween>
              ),
            },
            {
              id: "aliases",
              label: `Aliases (${keyAliases.length})`,
              content: (
                <SpaceBetween size="m">
                  <SpaceBetween direction="horizontal" size="xs">
                    <Input value={newAlias} onChange={({ detail }) => setNewAlias(detail.value)} placeholder="alias/my-app-key" />
                    <Button
                      variant="primary"
                      loading={busy}
                      disabled={!newAlias.trim()}
                      onClick={() =>
                        runKMS("Created alias", async () => {
                          const nm = newAlias.trim().startsWith("alias/") ? newAlias.trim() : `alias/${newAlias.trim()}`;
                          await awsJson("kms", "TrentService", "CreateAlias", { AliasName: nm, TargetKeyId: selectedKeyId }, "1.1", activeRegion);
                          setNewAlias("");
                        })
                      }
                    >
                      Create alias
                    </Button>
                  </SpaceBetween>
                  <Table
                    variant="embedded"
                    items={keyAliases}
                    columnDefinitions={[
                      { id: "name", header: "Alias name", cell: (a) => <span className="aws-mono">{a.AliasName}</span> },
                      {
                        id: "del",
                        header: "Action",
                        cell: (a) => (
                          <Button
                            variant="inline-link"
                            onClick={() => runKMS("Deleted alias", async () => { await awsJson("kms", "TrentService", "DeleteAlias", { AliasName: a.AliasName }, "1.1", activeRegion); })}
                          >
                            Delete
                          </Button>
                        ),
                      },
                    ]}
                    empty={<Box>No aliases for this key.</Box>}
                  />
                </SpaceBetween>
              ),
            },
            {
              id: "rotation",
              label: "Key rotation",
              content: (
                <SpaceBetween size="m">
                  <Toggle
                    checked={rotEnabled}
                    disabled={busy}
                    onChange={({ detail }) =>
                      runKMS(detail.checked ? "Enabled key rotation" : "Disabled key rotation", async () => {
                        await awsJson("kms", "TrentService", detail.checked ? "EnableKeyRotation" : "DisableKeyRotation", { KeyId: selectedKeyId }, "1.1", activeRegion);
                      })
                    }
                  >
                    Automatically rotate this KMS key every year
                  </Toggle>
                  <Box color="text-body-secondary">Current status: {rotEnabled ? "Enabled" : "Disabled"}</Box>
                </SpaceBetween>
              ),
            },
            {
              id: "crypto",
              label: "Cryptographic test",
              content: (
                <SpaceBetween size="m">
                  <FormField label="Plaintext">
                    <Input value={plaintext} onChange={({ detail }) => setPlaintext(detail.value)} />
                  </FormField>
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button variant="primary" loading={busy} onClick={handleEncrypt}>Encrypt</Button>
                    <Button loading={busy} disabled={!ciphertext} onClick={handleDecrypt}>Decrypt</Button>
                    <Button loading={busy} onClick={handleGenerateDataKey}>GenerateDataKey (AES_256)</Button>
                  </SpaceBetween>
                  {ciphertext && (
                    <FormField label="CiphertextBlob (base64)">
                      <SpaceBetween size="xs">
                        <Textarea rows={3} className="aws-code-editor" value={ciphertext} onChange={({ detail }) => setCiphertext(detail.value)} />
                        <CopyToClipboard textToCopy={ciphertext} copyButtonText="Copy ciphertext" copySuccessText="Copied" copyErrorText="Failed" />
                      </SpaceBetween>
                    </FormField>
                  )}
                  {decrypted && <Box>Decrypted plaintext: <strong className="aws-mono">{decrypted}</strong></Box>}
                  {dataKeyOut && (
                    <Box>
                      <div>Plaintext key (b64): <span className="aws-mono">{dataKeyOut.plain}</span></div>
                      <div>Encrypted key (b64): <span className="aws-mono">{dataKeyOut.cipher.slice(0, 48)}…</span></div>
                    </Box>
                  )}
                </SpaceBetween>
              ),
            },
            {
              id: "grants-tags",
              label: `Grants & Tags (${grants.length}/${tags.length})`,
              content: (
                <SpaceBetween size="l">
                  <SpaceBetween size="s">
                    <Box variant="h4">Grants</Box>
                    <SpaceBetween direction="horizontal" size="xs">
                      <Input value={grantee} onChange={({ detail }) => setGrantee(detail.value)} placeholder="Grantee principal ARN" />
                      <Button
                        loading={busy}
                        onClick={() =>
                          runKMS("Created grant", async () => {
                            await awsJson("kms", "TrentService", "CreateGrant", { KeyId: selectedKeyId, GranteePrincipal: grantee.trim(), Operations: ["Encrypt", "Decrypt"] }, "1.1", activeRegion);
                          })
                        }
                      >
                        Create grant
                      </Button>
                    </SpaceBetween>
                    <Table
                      variant="embedded"
                      items={grants}
                      columnDefinitions={[
                        { id: "id", header: "Grant ID", cell: (g) => <span className="aws-mono">{g.GrantId.slice(0, 16)}…</span> },
                        { id: "gr", header: "Grantee", cell: (g) => <span className="aws-mono">{g.GranteePrincipal}</span> },
                        { id: "ops", header: "Operations", cell: (g) => (g.Operations || []).join(", ") },
                        {
                          id: "rev",
                          header: "Action",
                          cell: (g) => (
                            <Button variant="inline-link" onClick={() => runKMS("Revoked grant", async () => { await awsJson("kms", "TrentService", "RevokeGrant", { KeyId: selectedKeyId, GrantId: g.GrantId }, "1.1", activeRegion); })}>
                              Revoke
                            </Button>
                          ),
                        },
                      ]}
                      empty={<Box>No grants.</Box>}
                    />
                  </SpaceBetween>
                  <SpaceBetween size="s">
                    <Box variant="h4">Tags</Box>
                    <SpaceBetween direction="horizontal" size="xs">
                      <Input value={tagKey} onChange={({ detail }) => setTagKey(detail.value)} placeholder="Key" />
                      <Input value={tagVal} onChange={({ detail }) => setTagVal(detail.value)} placeholder="Value" />
                      <Button
                        loading={busy}
                        disabled={!tagKey.trim()}
                        onClick={() =>
                          runKMS("Tagged KMS key", async () => {
                            await awsJson("kms", "TrentService", "TagResource", { KeyId: selectedKeyId, Tags: [{ TagKey: tagKey.trim(), TagValue: tagVal }] }, "1.1", activeRegion);
                            setTagKey("");
                            setTagVal("");
                          })
                        }
                      >
                        Add tag
                      </Button>
                    </SpaceBetween>
                    <Table
                      variant="embedded"
                      items={tags}
                      columnDefinitions={[
                        { id: "k", header: "Key", cell: (t) => <span className="aws-mono">{t.TagKey}</span> },
                        { id: "v", header: "Value", cell: (t) => t.TagValue },
                        {
                          id: "d",
                          header: "Action",
                          cell: (t) => (
                            <Button variant="inline-link" onClick={() => runKMS("Removed tag", async () => { await awsJson("kms", "TrentService", "UntagResource", { KeyId: selectedKeyId, TagKeys: [t.TagKey] }, "1.1", activeRegion); })}>
                              Delete
                            </Button>
                          ),
                        },
                      ]}
                      empty={<Box>No tags.</Box>}
                    />
                  </SpaceBetween>
                </SpaceBetween>
              ),
            },
          ]}
        />
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedKeyId, detailQ.data, policyDraft, plaintext, ciphertext, decrypted, dataKeyOut, newAlias, grantee, tagKey, tagVal, busy, activeRegion]);

  const keys = keysQ.data?.Keys ?? [];
  return (
    <SpaceBetween size="l">
      <Table
        loading={keysQ.isLoading}
        selectionType="single"
        selectedItems={keys.filter((k) => k.KeyId === selectedKeyId)}
        onSelectionChange={({ detail }) => setSelectedKeyId(detail.selectedItems[0]?.KeyId || null)}
        trackBy="KeyId"
        header={
          <Header
            variant="h1"
            counter={`(${keysCol.filteredItems.length}/${keys.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => keysQ.refetch()} />
                <Button disabled={!selectedKeyId || busy} onClick={() => selectedKeyId && runKMS("Enabled key", async () => { await awsJson("kms", "TrentService", "EnableKey", { KeyId: selectedKeyId }, "1.1", activeRegion); })}>Enable</Button>
                <Button disabled={!selectedKeyId || busy} onClick={() => selectedKeyId && runKMS("Disabled key", async () => { await awsJson("kms", "TrentService", "DisableKey", { KeyId: selectedKeyId }, "1.1", activeRegion); })}>Disable</Button>
                <Button disabled={!selectedKeyId || busy} onClick={() => selectedKeyId && runKMS("Scheduled deletion (7 days)", async () => { await awsJson("kms", "TrentService", "ScheduleKeyDeletion", { KeyId: selectedKeyId, PendingWindowInDays: 7 }, "1.1", activeRegion); })}>Schedule deletion</Button>
                <Button disabled={!selectedKeyId || busy} onClick={() => selectedKeyId && runKMS("Cancelled deletion", async () => { await awsJson("kms", "TrentService", "CancelKeyDeletion", { KeyId: selectedKeyId }, "1.1", activeRegion); })}>Cancel deletion</Button>
                <Button variant="primary" onClick={() => setCreateOpen(true)}>Create key</Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="kms" size="md" /><span>Customer managed keys</span></span>
          </Header>
        }
        filter={keysCol.filterControl("Filter keys")}
        pagination={keysCol.paginationControl()}
        preferences={keysCol.preferencesControl()}
        items={keysCol.pageItems}
        columnDefinitions={[
          { id: "id", header: "Key ID", cell: (k) => <ResourceLabel type="key"><Link onFollow={() => setSelectedKeyId(k.KeyId)}>{k.KeyId}</Link></ResourceLabel> },
          { id: "alias", header: "Alias", cell: (k) => <span className="aws-mono">{allAliases.filter((a) => a.TargetKeyId === k.KeyId).map((a) => a.AliasName).join(", ") || "—"}</span> },
          { id: "arn", header: "ARN", cell: (k) => <span className="aws-mono">{k.KeyArn}</span> },
        ]}
        empty={<Box textAlign="center">No customer managed keys yet.</Box>}
      />

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create KMS key"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCreateOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} onClick={handleCreate}>Create key</Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="Description">
          <Input value={desc} onChange={({ detail }) => setDesc(detail.value)} placeholder="App encryption key" />
        </FormField>
      </Modal>
    </SpaceBetween>
  );
}
