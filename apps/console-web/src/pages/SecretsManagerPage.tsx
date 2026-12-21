import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Checkbox from "@cloudscape-design/components/checkbox";
import Container from "@cloudscape-design/components/container";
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
import Tiles from "@cloudscape-design/components/tiles";
import Wizard from "@cloudscape-design/components/wizard";
import { apiGet, fetchOpsOverview } from "../api";
import { awsJson, prettyJson } from "../awsClient";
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

interface SecretSummaryRow {
  Name?: string;
  ARN?: string;
  Description?: string;
}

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
  useLayoutContentType("table");

  const q = useQuery({ queryKey: ["ops", activeRegion], queryFn: () => fetchOpsOverview("", "", activeRegion) });
  const secrets = (q.data?.secrets ?? []) as SecretSummaryRow[];

  const selectSecretRef = useRef<((items: readonly SecretSummaryRow[]) => void) | null>(null);
  const secretColumns = useMemo<AwsColumnDef<SecretSummaryRow>[]>(
    () => [
      {
        id: "name",
        header: "Secret name",
        alwaysVisible: true,
        sortValue: (s) => s.Name || "",
        cell: (s) => (
          <ResourceLabel type="secret">
            <Link onFollow={() => selectSecretRef.current?.([s])}>{s.Name}</Link>
          </ResourceLabel>
        ),
      },
      {
        id: "description",
        header: "Description",
        sortValue: (s) => s.Description || "",
        cell: (s) => s.Description || "—",
      },
      {
        id: "arn",
        header: "ARN",
        sortValue: (s) => s.ARN || "",
        cell: (s) => <AwsCopyableValue value={s.ARN} copyLabel="Secret ARN" />,
      },
    ],
    [],
  );

  const col = useAwsCollection<SecretSummaryRow>({
    items: secrets,
    columnDefinitions: secretColumns,
    trackBy: (s) => s.Name || s.ARN || "",
    storageKey: "secretsmanager.secrets",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter secrets",
    filteringProperties: [
      { key: "name", propertyLabel: "Secret name", getValue: (s) => s.Name },
      { key: "description", propertyLabel: "Description", getValue: (s) => s.Description },
      { key: "arn", propertyLabel: "ARN", getValue: (s) => s.ARN },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No secrets",
    emptySubtitle: "No secrets yet.",
    emptyAction: (
      <Button variant="primary" onClick={() => { setNewName(""); setNewDesc(""); setCreateOpen(true); }}>
        Store a new secret
      </Button>
    ),
    tableLabel: "Secrets",
  });
  selectSecretRef.current = col.setSelectedItems;

  const selectedName = col.selectedItems.length === 1 ? (col.selectedItems[0].Name || null) : null;
  const lastDeepLinkRef = useRef<string | null>(null);
  const [revealed, setRevealed] = useState<string | null>(null);
  const [editVal, setEditVal] = useState("");
  const [editDesc, setEditDesc] = useState("");
  const [policyDraft, setPolicyDraft] = useState("");
  const [tagKey, setTagKey] = useState("");
  const [tagVal, setTagVal] = useState("");
  const [rotLambdaArn, setRotLambdaArn] = useState("");
  const [rotDays, setRotDays] = useState("30");
  const [createOpen, setCreateOpen] = useState(false);
  const [deleteTargets, setDeleteTargets] = useState<SecretSummaryRow[] | null>(null);
  const [forceDelete, setForceDelete] = useState(false);
  const [newName, setNewName] = useState("");
  const [newDesc, setNewDesc] = useState("");
  const [newVal, setNewVal] = useState('{"password":"change-me"}');
  const [busy, setBusy] = useState(false);
  const [createStep, setCreateStep] = useState(0);
  const [secretType, setSecretType] = useState("other");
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
    col.setSelectedItems([]);
    // eslint-disable-next-line react-hooks/exhaustive-deps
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
      col.setSelectedItems([match]);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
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
                      { label: "ARN", value: <AwsCopyableValue value={desc?.ARN || col.selectedItems[0]?.ARN} copyLabel="Secret ARN" /> },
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
                    <pre
                      className="aws-mono"
                      style={{
                        margin: 0,
                        padding: 10,
                        borderRadius: 6,
                        background: "var(--color-background-container-header, rgba(128, 128, 128, 0.12))",
                        border: "1px solid var(--color-border-divider-default, rgba(128, 128, 128, 0.25))",
                        fontSize: 12,
                      }}
                    >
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
              id: "rotation",
              label: "Rotation",
              content: (
                <SpaceBetween size="m">
                  <KeyValuePairs
                    columns={2}
                    items={[
                      { label: "Rotation enabled", value: (desc as { RotationEnabled?: boolean } | undefined)?.RotationEnabled ? "Yes" : "No" },
                      { label: "Rotation Lambda ARN", value: (desc as { RotationLambdaARN?: string } | undefined)?.RotationLambdaARN || "—" },
                    ]}
                  />
                  <FormField label="Rotation Lambda ARN">
                    <Input value={rotLambdaArn} onChange={({ detail }) => setRotLambdaArn(detail.value)} placeholder="arn:aws:lambda:us-east-1:111111111111:function:rotator" />
                  </FormField>
                  <FormField label="Rotate automatically every (days)">
                    <Input type="number" value={rotDays} onChange={({ detail }) => setRotDays(detail.value)} />
                  </FormField>
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button
                      variant="primary"
                      loading={busy}
                      onClick={() =>
                        run("Configured secret rotation", () =>
                          awsJson(
                            "secretsmanager",
                            "secretsmanager",
                            "RotateSecret",
                            {
                              SecretId: selectedName,
                              ...(rotLambdaArn.trim() ? { RotationLambdaARN: rotLambdaArn.trim() } : {}),
                              RotationRules: { AutomaticallyAfterDays: Math.max(1, Number(rotDays) || 30) },
                            },
                            "1.1",
                            activeRegion,
                          ),
                        )
                      }
                    >
                      Save rotation config
                    </Button>
                    <Button
                      loading={busy}
                      onClick={() =>
                        run("Triggered secret rotation", () =>
                          awsJson("secretsmanager", "secretsmanager", "RotateSecret", { SecretId: selectedName }, "1.1", activeRegion),
                        )
                      }
                    >
                      Rotate secret immediately
                    </Button>
                    <Button
                      loading={busy}
                      onClick={() =>
                        run("Cancelled secret rotation", () =>
                          awsJson("secretsmanager", "secretsmanager", "CancelRotateSecret", { SecretId: selectedName }, "1.1", activeRegion),
                        )
                      }
                    >
                      Disable rotation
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

  if (createOpen) {
    return (
      <Wizard
        activeStepIndex={createStep}
        onNavigate={({ detail }) => setCreateStep(detail.requestedStepIndex)}
        onCancel={() => { setCreateOpen(false); setCreateStep(0); }}
        onSubmit={() =>
          void run("Created secret", async () => {
            await awsJson(
              "secretsmanager",
              "secretsmanager",
              "CreateSecret",
              { Name: newName.trim(), Description: newDesc, SecretString: newVal },
              "1.1",
              activeRegion,
            );
            setCreateOpen(false);
            setCreateStep(0);
          })
        }
        isLoadingNextStep={busy}
        submitButtonText="Store"
        i18nStrings={{
          stepNumberLabel: (n) => `Step ${n}`,
          collapsedStepsLabel: (n, total) => `Step ${n} of ${total}`,
          cancelButton: "Cancel",
          previousButton: "Previous",
          nextButton: "Next",
          submitButton: "Store",
          optional: "optional",
        }}
        steps={[
          {
            title: "Choose secret type",
            description: "Select the type of secret and enter its key/value or plaintext value.",
            content: (
              <Container header={<Header variant="h2">Secret type &amp; value</Header>}>
                <SpaceBetween size="l">
                  <Tiles
                    value={secretType}
                    onChange={({ detail }) => setSecretType(detail.value || "other")}
                    columns={2}
                    items={[
                      { value: "other", label: "Other type of secret", description: "API keys, OAuth tokens, JSON key/value pairs, or plaintext." },
                      { value: "rds", label: "Credentials for Amazon RDS database", description: "Store database username, password, and host metadata." },
                    ]}
                  />
                  <FormField label="Secret value">
                    <Textarea rows={6} className="aws-code-editor" value={newVal} onChange={({ detail }) => setNewVal(detail.value)} />
                  </FormField>
                </SpaceBetween>
              </Container>
            ),
          },
          {
            title: "Configure secret",
            description: "Provide a name and description for your secret.",
            content: (
              <Container header={<Header variant="h2">Secret name and description</Header>}>
                <SpaceBetween size="m">
                  <FormField label="Secret name" description="Up to 512 characters (e.g. app/db/password).">
                    <Input value={newName} onChange={({ detail }) => setNewName(detail.value)} placeholder="app/db/password" />
                  </FormField>
                  <FormField label="Description - optional">
                    <Input value={newDesc} onChange={({ detail }) => setNewDesc(detail.value)} placeholder="Database credentials" />
                  </FormField>
                </SpaceBetween>
              </Container>
            ),
          },
          {
            title: "Review and store",
            description: "Confirm secret details before storing in Secrets Manager.",
            content: (
              <Container header={<Header variant="h2">Review</Header>}>
                <KeyValuePairs
                  columns={2}
                  items={[
                    { label: "Secret name", value: newName.trim() || "—" },
                    { label: "Secret type", value: secretType === "rds" ? "RDS credentials" : "Other type of secret" },
                    { label: "Description", value: newDesc || "—" },
                    { label: "Region", value: activeRegion },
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
        {...col.tableProps}
        stickyHeader={false}
        header={
          <Header
            variant="h1"
            counter={col.headerCounter}
            info={<AwsInfoLink service="secretsmanager" view="secrets" />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh secrets" onClick={() => q.refetch()} />
                <ButtonDropdown
                  disabled={col.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") {
                      setForceDelete(false);
                      setDeleteTargets([...col.selectedItems]);
                    }
                  }}
                  items={[
                    { id: "delete", text: col.selectedItems.length > 1 ? `Delete secrets (${col.selectedItems.length})` : "Delete secret" },
                  ]}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => { setNewName(""); setNewDesc(""); setCreateOpen(true); }}>Store a new secret</Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="secretsmanager" size="md" /><span>Secrets</span></span>
          </Header>
        }
      />

      <AwsConfirmDeleteModal
        visible={deleteTargets !== null}
        title={`Delete secret${(deleteTargets?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="secret"
        resourceNames={(deleteTargets ?? []).map((s) => s.Name || s.ARN || "")}
        confirmWord={(deleteTargets?.length ?? 0) === 1 ? (deleteTargets?.[0].Name || "delete") : "delete"}
        confirmLabel="Delete"
        loading={busy}
        warningMessage={
          <SpaceBetween size="s">
            <Box>Scheduled deletion retains secrets for a recovery window unless force delete is enabled.</Box>
            <Checkbox checked={forceDelete} onChange={({ detail }) => setForceDelete(detail.checked)}>
              Force delete without recovery window
            </Checkbox>
          </SpaceBetween>
        }
        onDismiss={() => setDeleteTargets(null)}
        onConfirm={() => {
          const items = deleteTargets ?? [];
          if (items.length === 0) return;
          void run(`Deleted ${items.length} secret(s)`, async () => {
            for (const s of items) {
              const id = s.Name || s.ARN;
              if (!id) continue;
              await awsJson(
                "secretsmanager",
                "secretsmanager",
                "DeleteSecret",
                forceDelete
                  ? { SecretId: id, ForceDeleteWithoutRecovery: true }
                  : { SecretId: id, RecoveryWindowInDays: 7 },
                "1.1",
                activeRegion,
              );
            }
            col.setSelectedItems([]);
            setDeleteTargets(null);
          });
        }}
      />
    </SpaceBetween>
  );
}
