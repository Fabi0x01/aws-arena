import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Container from "@cloudscape-design/components/container";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import Tiles from "@cloudscape-design/components/tiles";
import Toggle from "@cloudscape-design/components/toggle";
import Wizard from "@cloudscape-design/components/wizard";
import { apiGet } from "../api";
import { awsJson, base64ToUtf8, prettyJson, utf8ToBase64 } from "../awsClient";
import { ResourceLabel } from "../components/ResourceTable";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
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
  const [keyType, setKeyType] = useState<"SYMMETRIC_DEFAULT" | "RSA_2048">("SYMMETRIC_DEFAULT");
  const [keyUsage, setKeyUsage] = useState<"ENCRYPT_DECRYPT" | "SIGN_VERIFY">("ENCRYPT_DECRYPT");
  const [createAlias, setCreateAlias] = useState("");
  const [scheduleDeleteOpen, setScheduleDeleteOpen] = useState(false);
  const [pendingDays, setPendingDays] = useState("7");
  const [policyDraft, setPolicyDraft] = useState("");
  const [plaintext, setPlaintext] = useState("hello aws-arena");
  const [ciphertext, setCiphertext] = useState("");
  const [decrypted, setDecrypted] = useState("");
  const [dataKeyOut, setDataKeyOut] = useState<{ plain: string; cipher: string } | null>(null);
  const [sigOut, setSigOut] = useState("");
  const [verifyResult, setVerifyResult] = useState<boolean | null>(null);
  const [newAlias, setNewAlias] = useState("");
  const [grantee, setGrantee] = useState("arn:aws:iam::111111111111:role/ArenaAdmin");
  const [tagKey, setTagKey] = useState("");
  const [tagVal, setTagVal] = useState("");
  const [busy, setBusy] = useState(false);
  const [createStep, setCreateStep] = useState(0);

  useLayoutContentType(createOpen ? "wizard" : "table");

  const keysQ = useQuery({
    queryKey: ["kms-keys", activeRegion],
    queryFn: () => apiGet<{ Keys?: KMSKeySummary[]; Aliases?: KMSAlias[] }>(`/api/console/kms/keys?region=${encodeURIComponent(activeRegion)}`),
  });
  const detailQ = useQuery({
    queryKey: ["kms-key", activeRegion, selectedKeyId],
    queryFn: () => apiGet<KMSKeyDetail>(`/api/console/kms/key?keyId=${encodeURIComponent(selectedKeyId!)}&region=${encodeURIComponent(activeRegion)}`),
    enabled: Boolean(selectedKeyId),
  });
  const allAliases = useMemo(() => keysQ.data?.Aliases ?? [], [keysQ.data?.Aliases]);
  const keyAliasesText = (keyId: string) =>
    allAliases
      .filter((a) => a.TargetKeyId === keyId)
      .map((a) => a.AliasName)
      .join(", ");

  const keyColumns = useMemo<AwsColumnDef<KMSKeySummary>[]>(
    () => [
      {
        id: "id",
        header: "Key ID",
        alwaysVisible: true,
        sortValue: (k) => k.KeyId,
        cell: (k) => (
          <ResourceLabel type="key">
            <Link onFollow={() => setSelectedKeyId(k.KeyId)}>{k.KeyId}</Link>
          </ResourceLabel>
        ),
      },
      {
        id: "alias",
        header: "Alias",
        sortValue: (k) => keyAliasesText(k.KeyId),
        cell: (k) => <span className="aws-mono">{keyAliasesText(k.KeyId) || "—"}</span>,
      },
      {
        id: "arn",
        header: "ARN",
        sortValue: (k) => k.KeyArn,
        cell: (k) => <AwsCopyableValue value={k.KeyArn} copyLabel="Key ARN" />,
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [allAliases],
  );

  const keysCol = useAwsCollection<KMSKeySummary>({
    items: keysQ.data?.Keys ?? [],
    columnDefinitions: keyColumns,
    trackBy: (k) => k.KeyId,
    storageKey: "kms.keys",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter keys",
    filteringProperties: [
      { key: "keyId", propertyLabel: "Key ID", getValue: (k) => k.KeyId },
      {
        key: "alias",
        propertyLabel: "Alias",
        getValue: (k) => allAliases.filter((a) => a.TargetKeyId === k.KeyId).map((a) => a.AliasName),
      },
      { key: "arn", propertyLabel: "ARN", getValue: (k) => k.KeyArn },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: keysQ.isLoading,
    emptyTitle: "No customer managed keys",
    emptySubtitle: "No customer managed keys yet.",
    emptyAction: <Button variant="primary" onClick={() => setCreateOpen(true)}>Create key</Button>,
    tableLabel: "Customer managed keys",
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
    setSigOut("");
    setVerifyResult(null);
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
      const res = await awsJson<{ KeyMetadata?: { KeyId?: string } }>(
        "kms",
        "TrentService",
        "CreateKey",
        {
          Description: desc || "Arena CMK",
          KeySpec: keyType,
          KeyUsage: keyUsage,
        },
        "1.1",
        activeRegion,
      );
      const newKeyId = res?.KeyMetadata?.KeyId;
      const trimmedAlias = createAlias.trim();
      if (newKeyId && trimmedAlias) {
        const aliasName = trimmedAlias.startsWith("alias/") ? trimmedAlias : `alias/${trimmedAlias}`;
        await awsJson("kms", "TrentService", "CreateAlias", { AliasName: aliasName, TargetKeyId: newKeyId }, "1.1", activeRegion);
      }
      setCreateOpen(false);
      setDesc("");
      setCreateAlias("");
      setKeyType("SYMMETRIC_DEFAULT");
      setKeyUsage("ENCRYPT_DECRYPT");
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
                      { label: "Key ID", value: <AwsCopyableValue value={selectedKeyId} copyLabel="Key ID" /> },
                      { label: "Key ARN", value: <AwsCopyableValue value={meta?.Arn || keysQ.data?.Keys?.find((k) => k.KeyId === selectedKeyId)?.KeyArn} copyLabel="Key ARN" /> },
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
                    <Button
                      loading={busy}
                      onClick={() =>
                        runKMS("Signed message", async () => {
                          const msgB64 = btoa(unescape(encodeURIComponent(plaintext)));
                          const res = await awsJson<{ Signature?: string }>(
                            "kms",
                            "TrentService",
                            "Sign",
                            { KeyId: selectedKeyId, Message: msgB64, MessageType: "RAW", SigningAlgorithm: "RSASSA_PKCS1_V1_5_SHA_256" },
                            "1.1",
                            activeRegion,
                          );
                          setSigOut(res.Signature || "");
                          setVerifyResult(null);
                        })
                      }
                    >
                      Sign
                    </Button>
                    <Button
                      loading={busy}
                      disabled={!sigOut}
                      onClick={() =>
                        runKMS("Verified signature", async () => {
                          const msgB64 = btoa(unescape(encodeURIComponent(plaintext)));
                          const res = await awsJson<{ SignatureValid?: boolean }>(
                            "kms",
                            "TrentService",
                            "Verify",
                            { KeyId: selectedKeyId, Message: msgB64, MessageType: "RAW", SigningAlgorithm: "RSASSA_PKCS1_V1_5_SHA_256", Signature: sigOut },
                            "1.1",
                            activeRegion,
                          );
                          setVerifyResult(Boolean(res.SignatureValid));
                        })
                      }
                    >
                      Verify
                    </Button>
                  </SpaceBetween>
                  {sigOut && (
                    <FormField label="Signature (base64)">
                      <Textarea rows={2} className="aws-code-editor" value={sigOut} onChange={({ detail }) => setSigOut(detail.value)} />
                    </FormField>
                  )}
                  {verifyResult !== null && (
                    <StatusIndicator type={verifyResult ? "success" : "error"}>
                      {verifyResult ? "Signature valid" : "Signature invalid"}
                    </StatusIndicator>
                  )}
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

  if (createOpen) {
    return (
      <Wizard
        activeStepIndex={createStep}
        onNavigate={({ detail }) => setCreateStep(detail.requestedStepIndex)}
        onCancel={() => { setCreateOpen(false); setCreateStep(0); }}
        onSubmit={() => { setCreateStep(0); void handleCreate(); }}
        isLoadingNextStep={busy}
        submitButtonText="Create key"
        i18nStrings={{
          stepNumberLabel: (n) => `Step ${n}`,
          collapsedStepsLabel: (n, total) => `Step ${n} of ${total}`,
          cancelButton: "Cancel",
          previousButton: "Previous",
          nextButton: "Next",
          submitButton: "Create key",
          optional: "optional",
        }}
        steps={[
          {
            title: "Configure key",
            description: "Choose key type and key usage.",
            content: (
              <Container header={<Header variant="h2">Key type &amp; usage</Header>}>
                <SpaceBetween size="l">
                  <FormField label="Key type">
                    <Tiles
                      value={keyType}
                      onChange={({ detail }) => setKeyType((detail.value as "SYMMETRIC_DEFAULT" | "RSA_2048") || "SYMMETRIC_DEFAULT")}
                      columns={2}
                      items={[
                        { value: "SYMMETRIC_DEFAULT", label: "Symmetric", description: "A single encryption key for encrypt and decrypt operations." },
                        { value: "RSA_2048", label: "Asymmetric (RSA_2048)", description: "Public and private key pair for encryption or signing." },
                      ]}
                    />
                  </FormField>
                  <FormField label="Key usage">
                    <Select
                      selectedOption={{ value: keyUsage, label: keyUsage === "ENCRYPT_DECRYPT" ? "Encrypt and decrypt" : "Sign and verify" }}
                      onChange={({ detail }) => setKeyUsage((detail.selectedOption.value as "ENCRYPT_DECRYPT" | "SIGN_VERIFY") || "ENCRYPT_DECRYPT")}
                      options={[
                        { value: "ENCRYPT_DECRYPT", label: "Encrypt and decrypt" },
                        { value: "SIGN_VERIFY", label: "Sign and verify" },
                      ]}
                    />
                  </FormField>
                </SpaceBetween>
              </Container>
            ),
          },
          {
            title: "Add labels",
            isOptional: true,
            description: "Create an alias and description for your KMS key.",
            content: (
              <Container header={<Header variant="h2">Alias &amp; description</Header>}>
                <SpaceBetween size="m">
                  <FormField label="Alias - optional" description="Must start with alias/ (added automatically if omitted).">
                    <Input value={createAlias} onChange={({ detail }) => setCreateAlias(detail.value)} placeholder="alias/my-app-key" />
                  </FormField>
                  <FormField label="Description">
                    <Input value={desc} onChange={({ detail }) => setDesc(detail.value)} placeholder="App encryption key" />
                  </FormField>
                </SpaceBetween>
              </Container>
            ),
          },
          {
            title: "Define key administrative permissions",
            isOptional: true,
            description: "Review default IAM account root permissions for this key.",
            content: (
              <Container header={<Header variant="h2">Key policy defaults</Header>}>
                <Box color="text-body-secondary">
                  By default, AWS Arena grants administrative access to the account root principal. You can customize the full key policy JSON after creation from the SplitPanel Policy tab.
                </Box>
              </Container>
            ),
          },
          {
            title: "Review and create",
            description: "Verify your KMS key settings before creating.",
            content: (
              <Container header={<Header variant="h2">Key configuration summary</Header>}>
                <KeyValuePairs
                  columns={2}
                  items={[
                    { label: "Key type", value: keyType === "SYMMETRIC_DEFAULT" ? "Symmetric" : "Asymmetric (RSA_2048)" },
                    { label: "Key usage", value: keyUsage === "ENCRYPT_DECRYPT" ? "Encrypt and decrypt" : "Sign and verify" },
                    { label: "Alias", value: createAlias || "None" },
                    { label: "Description", value: desc || "Arena CMK" },
                  ]}
                />
              </Container>
            ),
          },
        ]}
      />
    );
  }

  return (
    <SpaceBetween size="l">
      <Table
        {...keysCol.tableProps}
        stickyHeader={false}
        selectedItems={keys.filter((k) => k.KeyId === selectedKeyId)}
        onSelectionChange={({ detail }) => {
          const next = detail.selectedItems[0]?.KeyId || null;
          setSelectedKeyId(next);
          keysCol.setSelectedItems(detail.selectedItems);
        }}
        header={
          <Header
            variant="h1"
            counter={keysCol.headerCounter}
            info={<AwsInfoLink service="kms" view="keys" />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh keys" onClick={() => keysQ.refetch()} />
                <ButtonDropdown
                  disabled={!selectedKeyId || busy}
                  onItemClick={({ detail }) => {
                    if (!selectedKeyId) return;
                    if (detail.id === "enable") {
                      void runKMS("Enabled key", async () => { await awsJson("kms", "TrentService", "EnableKey", { KeyId: selectedKeyId }, "1.1", activeRegion); });
                    } else if (detail.id === "disable") {
                      void runKMS("Disabled key", async () => { await awsJson("kms", "TrentService", "DisableKey", { KeyId: selectedKeyId }, "1.1", activeRegion); });
                    } else if (detail.id === "schedule-delete") {
                      setPendingDays("7");
                      setScheduleDeleteOpen(true);
                    } else if (detail.id === "cancel-delete") {
                      void runKMS("Cancelled deletion", async () => { await awsJson("kms", "TrentService", "CancelKeyDeletion", { KeyId: selectedKeyId }, "1.1", activeRegion); });
                    }
                  }}
                  items={[
                    { id: "enable", text: "Enable" },
                    { id: "disable", text: "Disable" },
                    { id: "schedule-delete", text: "Schedule key deletion" },
                    { id: "cancel-delete", text: "Cancel key deletion" },
                  ]}
                >
                  Key actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => setCreateOpen(true)}>Create key</Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="kms" size="md" /><span>Customer managed keys</span></span>
          </Header>
        }
      />

      <AwsConfirmDeleteModal
        visible={scheduleDeleteOpen}
        title="Schedule key deletion"
        resourceType="KMS key"
        resourceNames={selectedKeyId ? [selectedKeyId] : []}
        confirmWord="confirm"
        confirmLabel="Schedule deletion"
        loading={busy}
        warningMessage={
          <SpaceBetween size="s">
            <Box>Scheduling deletion disables the key and deletes it permanently after the waiting period.</Box>
            <FormField label="Waiting period (days)">
              <Select
                selectedOption={{ value: pendingDays, label: `${pendingDays} days` }}
                onChange={({ detail }) => setPendingDays(detail.selectedOption.value || "7")}
                options={[
                  { value: "7", label: "7 days" },
                  { value: "14", label: "14 days" },
                  { value: "21", label: "21 days" },
                  { value: "30", label: "30 days" },
                ]}
              />
            </FormField>
          </SpaceBetween>
        }
        onDismiss={() => setScheduleDeleteOpen(false)}
        onConfirm={() => {
          if (!selectedKeyId) return;
          const days = Number(pendingDays) || 7;
          void runKMS(`Scheduled deletion (${days} days)`, async () => {
            await awsJson("kms", "TrentService", "ScheduleKeyDeletion", { KeyId: selectedKeyId, PendingWindowInDays: days }, "1.1", activeRegion);
            setScheduleDeleteOpen(false);
          });
        }}
      />
    </SpaceBetween>
  );
}
