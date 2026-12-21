import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface PolicyStore { policyStoreId?: string; arn?: string; description?: string; createdDate?: string; }
interface AVPPolicy { policyId?: string; policyType?: string; createdDate?: string; definition?: { static?: { statement?: string; description?: string } }; }
interface AuthzResult { decision?: string; determiningPolicies?: Array<{ policyId?: string }>; errors?: Array<{ errorDescription?: string }>; }

const SAMPLE_CEDAR = `permit(\n  principal == User::"alice",\n  action == Action::"view",\n  resource == Document::"doc1"\n);`;

export function VerifiedPermissionsPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "policies" ? "policies" : route.view === "tester" ? "tester" : "policy-stores";
  useLayoutContentType(view === "tester" ? "default" : "table");

  const storesQ = useQuery({
    queryKey: ["avp", "stores", activeRegion],
    queryFn: () => awsJson<{ policyStores?: PolicyStore[] }>("verifiedpermissions", "VerifiedPermissions", "ListPolicyStores", {}, "1.0", activeRegion),
  });
  const stores = useMemo(() => storesQ.data?.policyStores ?? [], [storesQ.data?.policyStores]);
  const [selectedStoreId, setSelectedStoreId] = useState("");
  const effStoreId = selectedStoreId || stores[0]?.policyStoreId || "";

  const policiesQ = useQuery({
    queryKey: ["avp", "policies", activeRegion, effStoreId],
    queryFn: () =>
      awsJson<{ policies?: AVPPolicy[] }>("verifiedpermissions", "VerifiedPermissions", "ListPolicies", { policyStoreId: effStoreId }, "1.0", activeRegion),
    enabled: view === "policies" && !!effStoreId,
  });
  const policies = useMemo(() => policiesQ.data?.policies ?? [], [policiesQ.data?.policies]);

  const storeCols = useMemo<AwsColumnDef<PolicyStore>[]>(() => [
    { id: "id", header: "Policy store ID", alwaysVisible: true, sortValue: (r) => r.policyStoreId || "", cell: (r) => <AwsCopyableValue value={r.policyStoreId} copyLabel="policy store ID" /> },
    { id: "desc", header: "Description", cell: (r) => r.description || "—" },
    { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.arn} copyLabel="ARN" /> },
  ], []);
  const polCols = useMemo<AwsColumnDef<AVPPolicy>[]>(() => [
    { id: "id", header: "Policy ID", alwaysVisible: true, sortValue: (r) => r.policyId || "", cell: (r) => <AwsCopyableValue value={r.policyId} copyLabel="policy ID" /> },
    { id: "type", header: "Type", cell: (r) => r.policyType || "STATIC" },
  ], []);

  const storeCol = useAwsCollection({ items: stores, columnDefinitions: storeCols, trackBy: (r) => r.policyStoreId || "", storageKey: "avp.stores", selectionType: "single", emptyTitle: "No policy stores" });
  const polCol = useAwsCollection({ items: policies, columnDefinitions: polCols, trackBy: (r) => r.policyId || "", storageKey: "avp.policies", selectionType: "single", emptyTitle: "No Cedar policies" });

  const [createOpen, setCreateOpen] = useState(false);
  const [desc, setDesc] = useState("");
  const [cedar, setCedar] = useState(SAMPLE_CEDAR);
  const [schemaText, setSchemaText] = useState('{"MyApp":{"entityTypes":{"User":{},"Document":{}},"actions":{"view":{}}}}');
  const [editPolText, setEditPolText] = useState("");
  const [busy, setBusy] = useState(false);

  // Tester state
  const [principal, setPrincipal] = useState("User::alice");
  const [action, setAction] = useState("Action::view");
  const [resource, setResource] = useState("Document::doc1");
  const [contextJson, setContextJson] = useState("{}");
  const [entitiesJson, setEntitiesJson] = useState('{"entityList":[]}');
  const [authzResult, setAuthzResult] = useState<AuthzResult | null>(null);

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));
  const parseRef = (ref: string) => {
    const idx = ref.indexOf("::");
    return idx > 0 ? { entityType: ref.slice(0, idx), entityId: ref.slice(idx + 2).replace(/"/g, "") } : { entityType: "Entity", entityId: ref };
  };

  const selStore = view === "policy-stores" ? storeCol.selectedItems[0] : undefined;
  const selPol = view === "policies" ? polCol.selectedItems[0] : undefined;

  useEffect(() => {
    if (!selStore?.policyStoreId) return;
    void awsJson<{ schema?: string }>("verifiedpermissions", "VerifiedPermissions", "GetSchema", { policyStoreId: selStore.policyStoreId }, "1.0", activeRegion)
      .then((r) => { if (r.schema) setSchemaText(r.schema); })
      .catch(() => {});
  }, [selStore?.policyStoreId, activeRegion]);

  useEffect(() => {
    if (!selPol?.policyId || !effStoreId) return;
    setEditPolText(selPol.definition?.static?.statement || "");
    void awsJson<AVPPolicy>("verifiedpermissions", "VerifiedPermissions", "GetPolicy", { policyStoreId: effStoreId, policyId: selPol.policyId }, "1.0", activeRegion)
      .then((r) => setEditPolText(r.definition?.static?.statement || ""))
      .catch(() => {});
  }, [selPol?.policyId, effStoreId, activeRegion]);

  const saveSchema = async () => {
    if (!selStore?.policyStoreId) return;
    setBusy(true);
    try {
      await awsJson("verifiedpermissions", "VerifiedPermissions", "PutSchema", {
        policyStoreId: selStore.policyStoreId,
        definition: { cedarJson: schemaText },
      }, "1.0", activeRegion);
      notifySuccess("Saved Cedar schema");
    } catch (e) { notifyError("PutSchema failed", errMsg(e)); } finally { setBusy(false); }
  };

  const updatePolicy = async () => {
    if (!selPol?.policyId || !effStoreId) return;
    setBusy(true);
    try {
      await awsJson("verifiedpermissions", "VerifiedPermissions", "UpdatePolicy", {
        policyStoreId: effStoreId,
        policyId: selPol.policyId,
        definition: { static: { statement: editPolText } },
      }, "1.0", activeRegion);
      notifySuccess("Updated Cedar policy");
      await qc.invalidateQueries({ queryKey: ["avp", "policies"] });
    } catch (e) { notifyError("UpdatePolicy failed", errMsg(e)); } finally { setBusy(false); }
  };

  useEffect(() => {
    if (selStore) {
      setSplitPanel({
        header: `Policy store: ${selStore.policyStoreId || ""}`,
        open: true,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs
              columns={2}
              items={[
                { label: "Policy store ID", value: <AwsCopyableValue value={selStore.policyStoreId} copyLabel="ID" /> },
                { label: "Description", value: selStore.description || "—" },
                { label: "ARN", value: <AwsCopyableValue value={selStore.arn} copyLabel="ARN" /> },
              ]}
            />
            <FormField label="Cedar schema (JSON)">
              <Textarea rows={6} value={schemaText} onChange={({ detail }) => setSchemaText(detail.value)} />
            </FormField>
            <Button variant="primary" loading={busy} onClick={() => void saveSchema()}>Save schema</Button>
          </SpaceBetween>
        ),
      });
    } else if (selPol) {
      setSplitPanel({
        header: `Policy: ${selPol.policyId || ""}`,
        open: true,
        content: (
          <SpaceBetween size="m">
            <FormField label="Cedar policy statement">
              <Textarea rows={7} value={editPolText} onChange={({ detail }) => setEditPolText(detail.value)} />
            </FormField>
            <Button variant="primary" loading={busy} onClick={() => void updatePolicy()}>Update policy</Button>
          </SpaceBetween>
        ),
      });
    } else {
      clearSplitPanel();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selStore, selPol, schemaText, editPolText, busy]);

  const handleCreate = async () => {
    setBusy(true);
    try {
      if (view === "policy-stores") {
        const res = await awsJson<{ policyStoreId?: string }>(
          "verifiedpermissions", "VerifiedPermissions", "CreatePolicyStore",
          { validationSettings: { mode: "OFF" }, description: desc || "Policy store created in AWS Arena" },
          "1.0", activeRegion,
        );
        if (res.policyStoreId) setSelectedStoreId(res.policyStoreId);
        notifySuccess(`Created policy store ${res.policyStoreId || ""}`);
        await qc.invalidateQueries({ queryKey: ["avp", "stores"] });
      } else if (effStoreId) {
        await awsJson(
          "verifiedpermissions", "VerifiedPermissions", "CreatePolicy",
          { policyStoreId: effStoreId, definition: { static: { statement: cedar, description: desc || "Cedar policy" } } },
          "1.0", activeRegion,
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
    try {
      if (view === "policy-stores" && storeCol.selectedItems[0]?.policyStoreId) {
        await awsJson("verifiedpermissions", "VerifiedPermissions", "DeletePolicyStore", { policyStoreId: storeCol.selectedItems[0].policyStoreId }, "1.0", activeRegion);
        await qc.invalidateQueries({ queryKey: ["avp", "stores"] });
      } else if (view === "policies" && polCol.selectedItems[0]?.policyId && effStoreId) {
        await awsJson("verifiedpermissions", "VerifiedPermissions", "DeletePolicy", { policyStoreId: effStoreId, policyId: polCol.selectedItems[0].policyId }, "1.0", activeRegion);
        await qc.invalidateQueries({ queryKey: ["avp", "policies"] });
      }
      notifySuccess("Deleted");
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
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
        "verifiedpermissions", "VerifiedPermissions", "IsAuthorized",
        {
          policyStoreId: effStoreId,
          principal: pRef,
          action: { actionType: aRef.entityType, actionId: aRef.entityId },
          resource: rRef,
          ...(ctxObj ? { context: ctxObj } : {}),
          ...(entObj ? { entities: entObj } : {}),
        },
        "1.0", activeRegion,
      );
      setAuthzResult(res);
    } catch (e) {
      notifyError("IsAuthorized failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const storeOpts = stores.map((s) => ({ label: `${s.policyStoreId}${s.description ? ` — ${s.description}` : ""}`, value: s.policyStoreId || "" }));

  if (createOpen) {
    return (
      <AwsCreatePage
        title={view === "policy-stores" ? "Create policy store" : "Create Cedar policy"}
        description="Evaluated locally by the native Go Cedar authorization engine."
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
            <FormField label="Description"><Input value={desc} onChange={({ detail }) => setDesc(detail.value)} placeholder="App authorization store" /></FormField>
            {view === "policies" && (
              <FormField label="Cedar policy statement">
                <Textarea rows={8} value={cedar} onChange={({ detail }) => setCedar(detail.value)} />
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
        <Header variant="h1" info={<AwsInfoLink service="verifiedpermissions" view={view} />}>
          <SpaceBetween direction="horizontal" size="xs" alignItems="center">
            <ServiceIcon id="verifiedpermissions" size="md" />
            <span>Cedar authorization tester</span>
          </SpaceBetween>
        </Header>
        <Container header={<Header variant="h2">IsAuthorized request</Header>}>
          <SpaceBetween size="m">
            <FormField label="Policy store">
              <Select selectedOption={storeOpts.find((o) => o.value === effStoreId) ?? null} onChange={({ detail }) => setSelectedStoreId(detail.selectedOption.value || "")} options={storeOpts} placeholder="Select policy store" />
            </FormField>
            <FormField label="Principal (Type::id)"><Input value={principal} onChange={({ detail }) => setPrincipal(detail.value)} /></FormField>
            <FormField label="Action (Type::id)"><Input value={action} onChange={({ detail }) => setAction(detail.value)} /></FormField>
            <FormField label="Resource (Type::id)"><Input value={resource} onChange={({ detail }) => setResource(detail.value)} /></FormField>
            <FormField label="Context (JSON) - optional"><Textarea rows={3} value={contextJson} onChange={({ detail }) => setContextJson(detail.value)} /></FormField>
            <FormField label="Entities (JSON) - optional"><Textarea rows={4} value={entitiesJson} onChange={({ detail }) => setEntitiesJson(detail.value)} /></FormField>
            <Button variant="primary" loading={busy} disabled={!effStoreId} onClick={() => void runIsAuthorized()}>Evaluate IsAuthorized</Button>
          </SpaceBetween>
        </Container>
        {authzResult && (
          <Container header={<Header variant="h2">Decision</Header>}>
            <SpaceBetween size="s">
              <StatusIndicator type={authzResult.decision === "ALLOW" ? "success" : "error"}>
                {authzResult.decision || "DENY"}
              </StatusIndicator>
              <Box variant="code">{JSON.stringify(authzResult, null, 2)}</Box>
            </SpaceBetween>
          </Container>
        )}
      </SpaceBetween>
    );
  }

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        info={<AwsInfoLink service="verifiedpermissions" view={view} />}
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button disabled={(view === "policy-stores" ? storeCol : polCol).selectedItems.length === 0} onClick={() => void handleDelete()}>Delete</Button>
            <Button variant="primary" disabled={view === "policies" && !effStoreId} onClick={() => setCreateOpen(true)}>Create</Button>
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs" alignItems="center">
          <ServiceIcon id="verifiedpermissions" size="md" />
          <span>Amazon Verified Permissions</span>
        </SpaceBetween>
      </Header>
      {storesQ.error && <AccessDeniedAlert error={storesQ.error} />}
      {policiesQ.error && view === "policies" && <AccessDeniedAlert error={policiesQ.error} />}
      {view === "policy-stores" && <Table {...storeCol.tableProps} header={<Header variant="h2" counter={`(${stores.length})`}>Policy stores</Header>} loading={storesQ.isLoading} />}
      {view === "policies" && (
        <SpaceBetween size="m">
          <Container>
            <FormField label="Active policy store">
              <Select selectedOption={storeOpts.find((o) => o.value === effStoreId) ?? null} onChange={({ detail }) => setSelectedStoreId(detail.selectedOption.value || "")} options={storeOpts} placeholder="Select policy store" />
            </FormField>
          </Container>
          <Table {...polCol.tableProps} header={<Header variant="h2" counter={`(${policies.length})`}>Policies</Header>} loading={policiesQ.isLoading} />
        </SpaceBetween>
      )}
    </SpaceBetween>
  );
}
