import { useEffect, useState } from "react";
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
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import { apiGet } from "../api";
import { awsJson, base64ToUtf8, prettyJson, utf8ToBase64 } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface KMSKeySummary {
  KeyId: string;
  KeyArn: string;
}

interface KMSKeyDetail {
  metadata?: { KeyMetadata?: { KeyId?: string; Arn?: string; Description?: string; KeyState?: string; KeyUsage?: string } };
  policy?: string;
}

export function KMSPage() {
  const { activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  const [selectedKeyId, setSelectedKeyId] = useState<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [desc, setDesc] = useState("");
  const [policyDraft, setPolicyDraft] = useState("");
  const [plaintext, setPlaintext] = useState("hello aws-arena");
  const [ciphertext, setCiphertext] = useState("");
  const [decrypted, setDecrypted] = useState("");
  const [busy, setBusy] = useState(false);

  const keysQ = useQuery({
    queryKey: ["kms-keys", activeRegion],
    queryFn: () => apiGet<{ Keys?: KMSKeySummary[] }>(`/api/console/kms/keys?region=${encodeURIComponent(activeRegion)}`),
  });
  const detailQ = useQuery({
    queryKey: ["kms-key", activeRegion, selectedKeyId],
    queryFn: () => apiGet<KMSKeyDetail>(`/api/console/kms/key?keyId=${encodeURIComponent(selectedKeyId!)}&region=${encodeURIComponent(activeRegion)}`),
    enabled: Boolean(selectedKeyId),
  });
  const keysCol = useResourceCollection({
    items: keysQ.data?.Keys ?? [],
    filterText: (k) => `${k.KeyId} ${k.KeyArn}`,
  });

  useEffect(() => {
    setSelectedKeyId(null);
  }, [activeRegion]);

  useEffect(() => {
    setPolicyDraft("");
    setCiphertext("");
    setDecrypted("");
  }, [selectedKeyId]);

  useEffect(() => {
    if (detailQ.data?.policy) {
      setPolicyDraft(prettyJson(detailQ.data.policy));
    } else if (detailQ.data) {
      setPolicyDraft("");
    }
  }, [detailQ.data]);

  const handleCreate = async () => {
    setBusy(true);
    try {
      await awsJson("kms", "TrentService", "CreateKey", { Description: desc || "Arena CMK", KeyUsage: "ENCRYPT_DECRYPT" }, "1.1", activeRegion);
      notifySuccess("Created KMS key");
      setCreateOpen(false);
      setDesc("");
      qc.invalidateQueries({ queryKey: ["kms-keys"] });
      qc.invalidateQueries({ queryKey: ["home-counts"] });
    } catch (e) {
      notifyError("CreateKey failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleSavePolicy = async () => {
    if (!selectedKeyId) return;
    setBusy(true);
    try {
      JSON.parse(policyDraft);
      await awsJson("kms", "TrentService", "PutKeyPolicy", { KeyId: selectedKeyId, PolicyName: "default", Policy: policyDraft }, "1.1", activeRegion);
      notifySuccess("Updated KMS key policy");
      qc.invalidateQueries({ queryKey: ["kms-key", activeRegion, selectedKeyId] });
    } catch (e) {
      notifyError("PutKeyPolicy failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleEncrypt = async () => {
    if (!selectedKeyId) return;
    setBusy(true);
    try {
      const res = await awsJson<{ CiphertextBlob: string }>(
        "kms",
        "TrentService",
        "Encrypt",
        { KeyId: selectedKeyId, Plaintext: utf8ToBase64(plaintext) },
        "1.1",
        activeRegion,
      );
      setCiphertext(res.CiphertextBlob || "");
      notifySuccess("Encrypted plaintext with KMS key");
    } catch (e) {
      notifyError("Encrypt failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDecrypt = async () => {
    if (!ciphertext.trim()) return;
    setBusy(true);
    try {
      const res = await awsJson<{ Plaintext: string }>(
        "kms",
        "TrentService",
        "Decrypt",
        { KeyId: selectedKeyId || undefined, CiphertextBlob: ciphertext.trim() },
        "1.1",
        activeRegion,
      );
      setDecrypted(base64ToUtf8(res.Plaintext || ""));
      notifySuccess("Decrypted ciphertext");
    } catch (e) {
      notifyError("Decrypt failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (!selectedKeyId) {
      clearSplitPanel();
      return;
    }
    const meta = detailQ.data?.metadata?.KeyMetadata;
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
                      { label: "Key state", value: meta?.KeyState || "Enabled" },
                      { label: "Usage", value: meta?.KeyUsage || "ENCRYPT_DECRYPT" },
                      { label: "Description", value: meta?.Description || "—" },
                    ]}
                  />
                  <Textarea rows={10} className="aws-code-editor" value={policyDraft} onChange={({ detail }) => setPolicyDraft(detail.value)} />
                  <Button variant="primary" loading={busy} onClick={handleSavePolicy}>Save key policy</Button>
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
                  </SpaceBetween>
                  {ciphertext && (
                    <FormField label="CiphertextBlob (base64)">
                      <SpaceBetween size="xs">
                        <Textarea rows={3} className="aws-code-editor" value={ciphertext} onChange={({ detail }) => setCiphertext(detail.value)} />
                        <CopyToClipboard textToCopy={ciphertext} copyButtonText="Copy ciphertext" copySuccessText="Copied" copyErrorText="Failed" />
                      </SpaceBetween>
                    </FormField>
                  )}
                  {decrypted && (
                    <Box>Decrypted plaintext: <strong className="aws-mono">{decrypted}</strong></Box>
                  )}
                </SpaceBetween>
              ),
            },
          ]}
        />
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedKeyId, detailQ.data, policyDraft, plaintext, ciphertext, decrypted, busy, activeRegion]);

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
