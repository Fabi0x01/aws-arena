import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { CodeEditorPanel } from "../components/CodeEditorPanel";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";

interface PolicyStore {
  policyStoreId?: string;
  arn?: string;
  description?: string;
  createdDate?: string;
}
interface AVPPolicy {
  policyId?: string;
  policyType?: string;
  createdDate?: string;
  definition?: { static?: { statement?: string; description?: string } };
}
interface AuthzResult {
  decision?: string;
  determiningPolicies?: Array<{ policyId?: string }>;
  errors?: Array<{ errorDescription?: string }>;
}

const SAMPLE_CEDAR = `permit(\n  principal == User::"alice",\n  action == Action::"view",\n  resource == Document::"doc1"\n);`;

export function VerifiedPermissionsPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view =
    route.view === "policies" ? "policies" : route.view === "tester" ? "tester" : "policy-stores";
  useLayoutContentType(view === "tester" ? "default" : "table");

  const storesQ = useQuery({
    queryKey: ["avp", "stores", activeRegion],
    queryFn: () =>
      awsJson<{ policyStores?: PolicyStore[] }>(
        "verifiedpermissions",
        "VerifiedPermissions",
        "ListPolicyStores",
        {},
        "1.0",
        activeRegion,
      ),
  });
  const stores = useMemo(() => storesQ.data?.policyStores ?? [], [storesQ.data?.policyStores]);
  const [selectedStoreId, setSelectedStoreId] = useState("");
  const effStoreId = selectedStoreId || stores[0]?.policyStoreId || "";

  const policiesQ = useQuery({
    queryKey: ["avp", "policies", activeRegion, effStoreId],
    queryFn: () =>
      awsJson<{ policies?: AVPPolicy[] }>(
        "verifiedpermissions",
        "VerifiedPermissions",
        "ListPolicies",
        { policyStoreId: effStoreId },
        "1.0",
        activeRegion,
      ),
    enabled: view === "policies" && !!effStoreId,
  });
  const policies = useMemo(() => policiesQ.data?.policies ?? [], [policiesQ.data?.policies]);

  const storeCols = useMemo<AwsColumnDef<PolicyStore>[]>(
    () => [
      { id: "id", header: "Policy store ID", alwaysVisible: true, sortValue: (r) => r.policyStoreId || "", cell: (r) => <AwsCopyableValue value={r.policyStoreId} copyLabel="policy store ID" /> },
      { id: "desc", header: "Description", sortValue: (r) => r.description || "", cell: (r) => r.description || "—" },
      { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.arn} copyLabel="ARN" /> },
    ],
    [],
  );
  const polCols = useMemo<AwsColumnDef<AVPPolicy>[]>(
    () => [
      { id: "id", header: "Policy ID", alwaysVisible: true, sortValue: (r) => r.policyId || "", cell: (r) => <AwsCopyableValue value={r.policyId} copyLabel="policy ID" /> },
      { id: "type", header: "Type", sortValue: (r) => r.policyType || "", cell: (r) => r.policyType || "STATIC" },
      { id: "desc", header: "Description", cell: (r) => r.definition?.static?.description || "—" },
    ],
    [],
  );

  const storeCol = useAwsCollection({
    items: stores,
    columnDefinitions: storeCols,
    trackBy: (r) => r.policyStoreId || "",
    storageKey: "avp.stores",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter policy stores",
    filteringProperties: [
      { key: "id", propertyLabel: "Policy store ID", getValue: (r) => r.policyStoreId },
      { key: "description", propertyLabel: "Description", getValue: (r) => r.description },
    ],
    emptyTitle: "No policy stores",
    emptySubtitle: "Create a policy store to manage Cedar schemas and authorization policies.",
  });
  const polCol = useAwsCollection({
    items: policies,
    columnDefinitions: polCols,
    trackBy: (r) => r.policyId || "",
    storageKey: "avp.policies",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter Cedar policies",
    filteringProperties: [
      { key: "id", propertyLabel: "Policy ID", getValue: (r) => r.policyId },
      { key: "type", propertyLabel: "Type", getValue: (r) => r.policyType },
    ],
    emptyTitle: "No Cedar policies",
    emptySubtitle: "Create a static Cedar policy in the selected policy store.",
  });

  const [createOpen, setCreateOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [desc, setDesc] = useState("");
  const [cedar, setCedar] = useState(SAMPLE_CEDAR);
  const [schemaText, setSchemaText] = useState(
    JSON.stringify({ MyApp: { entityTypes: { User: {}, Document: {} }, actions: { view: {} } } }, null, 2),
  );
  const [editPolText, setEditPolText] = useState("");
  const [busy, setBusy] = useState(false);

  const [principal, setPrincipal] = useState("User::alice");
  const [action, setAction] = useState("Action::view");
  const [resource, setResource] = useState("Document::doc1");
  const [contextJson, setContextJson] = useState("{}");
  const [entitiesJson, setEntitiesJson] = useState('{\n  "entityList": []\n}');
  const [authzResult, setAuthzResult] = useState<AuthzResult | null>(null);

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));
  const parseRef = (ref: string) => {
    const idx = ref.indexOf("::");
    return idx > 0
      ? { entityType: ref.slice(0, idx), entityId: ref.slice(idx + 2).replace(/"/g, "") }
      : { entityType: "Entity", entityId: ref };
  };

  const selStore = view === "policy-stores" ? storeCol.selectedItems[0] : undefined;
  const selPol = view === "policies" ? polCol.selectedItems[0] : undefined;

  useEffect(() => {
    if (!selStore?.policyStoreId) return;
    void awsJson<{ schema?: string }>(
      "verifiedpermissions",
      "VerifiedPermissions",
      "GetSchema",
      { policyStoreId: selStore.policyStoreId },
      "1.0",
      activeRegion,
    )
      .then((r) => {
        if (r.schema) setSchemaText(r.schema);
      })
      .catch(() => {});
  }, [selStore?.policyStoreId, activeRegion]);

  useEffect(() => {
    if (!selPol?.policyId || !effStoreId) return;
    setEditPolText(selPol.definition?.static?.statement || "");
    void awsJson<AVPPolicy>(
      "verifiedpermissions",
      "VerifiedPermissions",
      "GetPolicy",
      { policyStoreId: effStoreId, policyId: selPol.policyId },
      "1.0",
      activeRegion,
    )
      .then((r) => setEditPolText(r.definition?.static?.statement || ""))
      .catch(() => {});
  }, [selPol?.policyId, effStoreId, activeRegion]);

  const saveSchema = async () => {
    if (!selStore?.policyStoreId) return;
    setBusy(true);
    try {
      await awsJson(
        "verifiedpermissions",
        "VerifiedPermissions",
        "PutSchema",
        { policyStoreId: selStore.policyStoreId, definition: { cedarJson: schemaText } },
        "1.0",
        activeRegion,
      );
      notifySuccess("Saved Cedar schema");
    } catch (e) {
      notifyError("PutSchema failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const updatePolicy = async () => {
    if (!selPol?.policyId || !effStoreId) return;
    setBusy(true);
    try {
      await awsJson(
        "verifiedpermissions",
        "VerifiedPermissions",
        "UpdatePolicy",
        {
          policyStoreId: effStoreId,
          policyId: selPol.policyId,
          definition: { static: { statement: editPolText } },
        },
        "1.0",
        activeRegion,
      );
      notifySuccess("Updated Cedar policy");
      await qc.invalidateQueries({ queryKey: ["avp", "policies"] });
    } catch (e) {
      notifyError("UpdatePolicy failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (selStore) {
      setSplitPanel({
        header: `Policy store: ${selStore.policyStoreId || ""}`,
        open: true,
        content: (
          <Tabs
            tabs={[
              {
                id: "details",
                label: "Details",
                content: (
                  <KeyValuePairs
                    columns={2}
                    items={[
                      { label: "Policy store ID", value: <AwsCopyableValue value={selStore.policyStoreId} copyLabel="ID" /> },
                      { label: "Description", value: selStore.description || "—" },
                      { label: "ARN", value: <AwsCopyableValue value={selStore.arn} copyLabel="ARN" /> },
                    ]}
                  />
                ),
              },
              {
                id: "schema",
                label: "Schema",
                content: (
                  <SpaceBetween size="m">
                    <CodeEditorPanel
                      value={schemaText}
                      language="json"
                      onChange={setSchemaText}
                      rows={10}
                      ariaLabel="Cedar schema JSON"
                    />
                    <Button variant="primary" loading={busy} onClick={() => void saveSchema()}>
                      Save schema
                    </Button>
                  </SpaceBetween>
                ),
              },
            ]}
          />
        ),
      });
    } else if (selPol) {
      setSplitPanel({
        header: `Policy: ${selPol.policyId || ""}`,
        open: true,
        content: (
          <Tabs
            tabs={[
              {
                id: "statement",
                label: "Policy statement",
                content: (
                  <SpaceBetween size="m">
                    <CodeEditorPanel
                      value={editPolText}
                      language="text"
                      filename={`${selPol.policyId || "policy"}.cedar`}
                      onChange={setEditPolText}
                      rows={10}
                      ariaLabel="Cedar policy statement"
                    />
                    <Button variant="primary" loading={busy} onClick={() => void updatePolicy()}>
                      Update policy
                    </Button>
                  </SpaceBetween>
                ),
              },
              {
                id: "details",
                label: "Details",
                content: (
                  <KeyValuePairs
                    columns={2}
                    items={[
                      { label: "Policy ID", value: <AwsCopyableValue value={selPol.policyId} copyLabel="ID" /> },
                      { label: "Type", value: selPol.policyType || "STATIC" },
                      { label: "Description", value: selPol.definition?.static?.description || "—" },
                    ]}
                  />
                ),
              },
            ]}
          />
        ),
      });
    } else {
      clearSplitPanel();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selStore, selPol, schemaText, editPolText, busy]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  const handleCreate = async () => {
    setBusy(true);
    try {
      if (view === "policy-stores") {
        const res = await awsJson<{ policyStoreId?: string }>(
          "verifiedpermissions",
          "VerifiedPermissions",
          "CreatePolicyStore",
          { validationSettings: { mode: "OFF" }, description: desc || "Application policy store" },
          "1.0",
          activeRegion,
        );
        if (res.policyStoreId) setSelectedStoreId(res.policyStoreId);
        notifySuccess(`Created policy store ${res.policyStoreId || ""}`);
        await qc.invalidateQueries({ queryKey: ["avp", "stores"] });
      } else if (effStoreId) {
        await awsJson(
          "verifiedpermissions",
          "VerifiedPermissions",
          "CreatePolicy",
          {
            policyStoreId: effStoreId,
            definition: { static: { statement: cedar, description: desc || "Cedar policy" } },
          },
          "1.0",
          activeRegion,
        );
        notifySuccess("Created Cedar policy");
        await qc.invalidateQueries({ queryKey: ["avp", "policies"] });
      }
      setCreateOpen(false);
      setDesc("");
    } catch (e) {
      notifyError("Create failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    setBusy(true);
    try {
      if (view === "policy-stores" && selStore?.policyStoreId) {
        await awsJson(
          "verifiedpermissions",
          "VerifiedPermissions",
          "DeletePolicyStore",
          { policyStoreId: selStore.policyStoreId },
          "1.0",
          activeRegion,
        );
        await qc.invalidateQueries({ queryKey: ["avp", "stores"] });
      } else if (view === "policies" && selPol?.policyId && effStoreId) {
        await awsJson(
          "verifiedpermissions",
          "VerifiedPermissions",
          "DeletePolicy",
          { policyStoreId: effStoreId, policyId: selPol.policyId },
          "1.0",
          activeRegion,
        );
        await qc.invalidateQueries({ queryKey: ["avp", "policies"] });
      }
      notifySuccess("Deleted");
      setDeleteOpen(false);
      clearSplitPanel();
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const runIsAuthorized = async () => {
    if (!effStoreId) return;
    setBusy(true);
    try {
      const pRef = parseRef(principal);
      const aRef = parseRef(action);
      const rRef = parseRef(resource);
      let ctxObj: Record<string, unknown> | undefined;
      let entObj: Record<string, unknown> | undefined;
      if (contextJson.trim() && contextJson.trim() !== "{}") {
        ctxObj = JSON.parse(contextJson) as Record<string, unknown>;
      }
      if (entitiesJson.trim()) {
        entObj = JSON.parse(entitiesJson) as Record<string, unknown>;
      }
      const res = await awsJson<AuthzResult>(
        "verifiedpermissions",
        "VerifiedPermissions",
        "IsAuthorized",
        {
          policyStoreId: effStoreId,
          principal: pRef,
          action: { actionType: aRef.entityType, actionId: aRef.entityId },
          resource: rRef,
          ...(ctxObj ? { context: ctxObj } : {}),
          ...(entObj ? { entities: entObj } : {}),
        },
        "1.0",
        activeRegion,
      );
      setAuthzResult(res);
    } catch (e) {
      notifyError("IsAuthorized failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const storeOpts = stores.map((s) => ({
    label: `${s.policyStoreId}${s.description ? ` — ${s.description}` : ""}`,
    value: s.policyStoreId || "",
  }));

  if (createOpen) {
    return (
      <AwsCreatePage
        title={view === "policy-stores" ? "Create policy store" : "Create Cedar policy"}
        description="Fine-grained authorization evaluated using Cedar policies."
        service="verifiedpermissions"
        view={view}
        iconId="verifiedpermissions"
        submitLabel="Create"
        loading={busy}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
      >
        <Container header={<Header variant="h2">Definition</Header>}>
          <SpaceBetween size="m">
            <FormField label="Description">
              <Input value={desc} onChange={({ detail }) => setDesc(detail.value)} placeholder="App authorization store" />
            </FormField>
            {view === "policies" && (
              <FormField label="Cedar policy statement">
                <CodeEditorPanel
                  value={cedar}
                  language="text"
                  filename="policy.cedar"
                  onChange={setCedar}
                  rows={10}
                  ariaLabel="Cedar policy statement"
                />
              </FormField>
            )}
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  if (view === "tester") {
    return (
      <SpaceBetween size="l">
        <Header
          variant="h1"
          info={<AwsInfoLink service="verifiedpermissions" view={view} />}
          description="Evaluate IsAuthorized requests against your Cedar policy store."
        >
          Authorization test bench
        </Header>
        <Container header={<Header variant="h2">IsAuthorized request</Header>}>
          <SpaceBetween size="m">
            <FormField label="Policy store">
              <Select
                selectedOption={storeOpts.find((o) => o.value === effStoreId) ?? null}
                onChange={({ detail }) => setSelectedStoreId(detail.selectedOption.value || "")}
                options={storeOpts}
                placeholder="Select policy store"
              />
            </FormField>
            <FormField label="Principal (Type::id)">
              <Input value={principal} onChange={({ detail }) => setPrincipal(detail.value)} />
            </FormField>
            <FormField label="Action (Type::id)">
              <Input value={action} onChange={({ detail }) => setAction(detail.value)} />
            </FormField>
            <FormField label="Resource (Type::id)">
              <Input value={resource} onChange={({ detail }) => setResource(detail.value)} />
            </FormField>
            <FormField label="Context (JSON) - optional">
              <CodeEditorPanel value={contextJson} language="json" onChange={setContextJson} rows={4} ariaLabel="Context JSON" />
            </FormField>
            <FormField label="Entities (JSON) - optional">
              <CodeEditorPanel value={entitiesJson} language="json" onChange={setEntitiesJson} rows={6} ariaLabel="Entities JSON" />
            </FormField>
            <Button variant="primary" loading={busy} disabled={!effStoreId} onClick={() => void runIsAuthorized()}>
              Evaluate IsAuthorized
            </Button>
          </SpaceBetween>
        </Container>
        {authzResult && (
          <Container header={<Header variant="h2">Decision</Header>}>
            <SpaceBetween size="s">
              <StatusIndicator type={authzResult.decision === "ALLOW" ? "success" : "error"}>
                {authzResult.decision || "DENY"}
              </StatusIndicator>
              <CodeEditorPanel readOnly language="json" value={JSON.stringify(authzResult, null, 2)} rows={8} />
            </SpaceBetween>
          </Container>
        )}
      </SpaceBetween>
    );
  }

  const activeCol = view === "policy-stores" ? storeCol : polCol;
  const activeCount = view === "policy-stores" ? stores.length : policies.length;
  const activeLoading = view === "policy-stores" ? storesQ.isLoading : policiesQ.isLoading;
  const deleteTargetName = view === "policy-stores" ? selStore?.policyStoreId : selPol?.policyId;

  return (
    <>
      {storesQ.error && (
        <Box padding={{ bottom: "s" }}>
          <AccessDeniedAlert error={storesQ.error} />
        </Box>
      )}
      {policiesQ.error && view === "policies" && (
        <Box padding={{ bottom: "s" }}>
          <AccessDeniedAlert error={policiesQ.error} />
        </Box>
      )}
      {view === "policies" && (
        <Box padding={{ bottom: "m" }}>
          <Container>
            <FormField label="Active policy store">
              <Select
                selectedOption={storeOpts.find((o) => o.value === effStoreId) ?? null}
                onChange={({ detail }) => setSelectedStoreId(detail.selectedOption.value || "")}
                options={storeOpts}
                placeholder="Select policy store"
              />
            </FormField>
          </Container>
        </Box>
      )}
      <Table
        {...(activeCol.tableProps as Record<string, unknown>)}
        items={activeCol.tableProps.items as never[]}
        columnDefinitions={activeCol.tableProps.columnDefinitions as never[]}
        variant="full-page"
        stickyHeader
        loading={activeLoading}
        header={
          <Header
            variant="awsui-h1-sticky"
            counter={`(${activeCount})`}
            info={<AwsInfoLink service="verifiedpermissions" view={view} />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button
                  iconName="refresh"
                  ariaLabel="Refresh"
                  onClick={() => void qc.invalidateQueries({ queryKey: ["avp"] })}
                />
                <ButtonDropdown
                  disabled={activeCol.selectedItems.length === 0}
                  items={[{ id: "delete", text: "Delete" }]}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteOpen(true);
                  }}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" disabled={view === "policies" && !effStoreId} onClick={() => setCreateOpen(true)}>
                  {view === "policy-stores" ? "Create policy store" : "Create policy"}
                </Button>
              </SpaceBetween>
            }
          >
            Amazon Verified Permissions
          </Header>
        }
      />
      <AwsConfirmDeleteModal
        visible={deleteOpen}
        title={view === "policy-stores" ? "Delete policy store" : "Delete Cedar policy"}
        resourceType={view === "policy-stores" ? "policy store" : "policy"}
        resourceNames={deleteTargetName ? [deleteTargetName] : []}
        loading={busy}
        onDismiss={() => setDeleteOpen(false)}
        onConfirm={() => void handleDelete()}
      />
    </>
  );
}
