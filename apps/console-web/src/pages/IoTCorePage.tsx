import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import { awsRest } from "../awsClient";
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

interface IoTThing {
  thingName?: string;
  thingArn?: string;
  thingTypeName?: string;
  version?: number;
}
interface IoTCert {
  certificateId?: string;
  certificateArn?: string;
  status?: string;
  creationDate?: number;
}
interface IoTPolicy {
  policyName?: string;
  policyArn?: string;
}
interface IoTRule {
  ruleName?: string;
  ruleArn?: string;
  topicPattern?: string;
  ruleDisabled?: boolean;
}
interface RetainedMsg {
  topic?: string;
  payloadSize?: number;
  qos?: number;
}

export function IoTCorePage() {
  const { route, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view =
    route.view === "certificates"
      ? "certificates"
      : route.view === "policies"
        ? "policies"
        : route.view === "rules"
          ? "rules"
          : route.view === "mqtt"
            ? "mqtt"
            : "things";
  useLayoutContentType(view === "mqtt" ? "default" : "table");

  const thingsQ = useQuery({
    queryKey: ["iot", "things", activeRegion],
    queryFn: () => awsRest<{ things?: IoTThing[] }>("iot", "ListThings", "GET", "/things", { parseJson: true, region: activeRegion }),
    enabled: view === "things",
  });
  const certsQ = useQuery({
    queryKey: ["iot", "certs", activeRegion],
    queryFn: () => awsRest<{ certificates?: IoTCert[] }>("iot", "ListCertificates", "GET", "/certificates", { parseJson: true, region: activeRegion }),
    enabled: view === "certificates",
  });
  const polsQ = useQuery({
    queryKey: ["iot", "policies", activeRegion],
    queryFn: () => awsRest<{ policies?: IoTPolicy[] }>("iot", "ListPolicies", "GET", "/policies", { parseJson: true, region: activeRegion }),
    enabled: view === "policies",
  });
  const rulesQ = useQuery({
    queryKey: ["iot", "rules", activeRegion],
    queryFn: () => awsRest<{ rules?: IoTRule[] }>("iot", "ListTopicRules", "GET", "/rules", { parseJson: true, region: activeRegion }),
    enabled: view === "rules",
  });
  const retainedQ = useQuery({
    queryKey: ["iotdata", "retained", activeRegion],
    queryFn: () => awsRest<{ retainedTopics?: RetainedMsg[] }>("iotdata", "ListRetainedMessages", "GET", "/retainedMessage", { parseJson: true, region: activeRegion }),
    enabled: view === "mqtt",
  });

  const things = useMemo(() => thingsQ.data?.things ?? [], [thingsQ.data?.things]);
  const certs = useMemo(() => certsQ.data?.certificates ?? [], [certsQ.data?.certificates]);
  const policies = useMemo(() => polsQ.data?.policies ?? [], [polsQ.data?.policies]);
  const rules = useMemo(() => rulesQ.data?.rules ?? [], [rulesQ.data?.rules]);
  const retained = useMemo(() => retainedQ.data?.retainedTopics ?? [], [retainedQ.data?.retainedTopics]);

  const thingCols = useMemo<AwsColumnDef<IoTThing>[]>(() => [
    { id: "name", header: "Thing name", alwaysVisible: true, sortValue: (r) => r.thingName || "", cell: (r) => r.thingName || "—" },
    { id: "type", header: "Type", cell: (r) => r.thingTypeName || "—" },
    { id: "ver", header: "Version", cell: (r) => String(r.version ?? 1) },
    { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.thingArn} copyLabel="ARN" /> },
  ], []);
  const certCols = useMemo<AwsColumnDef<IoTCert>[]>(() => [
    { id: "id", header: "Certificate ID", alwaysVisible: true, sortValue: (r) => r.certificateId || "", cell: (r) => <AwsCopyableValue value={r.certificateId} copyLabel="certificate ID" /> },
    { id: "status", header: "Status", cell: (r) => <StatusIndicator type={r.status === "ACTIVE" ? "success" : "stopped"}>{r.status || "INACTIVE"}</StatusIndicator> },
    { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.certificateArn} copyLabel="ARN" /> },
  ], []);
  const polCols = useMemo<AwsColumnDef<IoTPolicy>[]>(() => [
    { id: "name", header: "Policy name", alwaysVisible: true, sortValue: (r) => r.policyName || "", cell: (r) => r.policyName || "—" },
    { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.policyArn} copyLabel="ARN" /> },
  ], []);
  const ruleCols = useMemo<AwsColumnDef<IoTRule>[]>(() => [
    { id: "name", header: "Rule name", alwaysVisible: true, sortValue: (r) => r.ruleName || "", cell: (r) => r.ruleName || "—" },
    { id: "topic", header: "Topic pattern", cell: (r) => r.topicPattern || "—" },
    { id: "status", header: "State", cell: (r) => <StatusIndicator type={r.ruleDisabled ? "stopped" : "success"}>{r.ruleDisabled ? "Disabled" : "Enabled"}</StatusIndicator> },
    { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.ruleArn} copyLabel="ARN" /> },
  ], []);

  const thingCol = useAwsCollection({ items: things, columnDefinitions: thingCols, trackBy: (r) => r.thingName || "", storageKey: "iot.things", selectionType: "single", emptyTitle: "No IoT things" });
  const certCol = useAwsCollection({ items: certs, columnDefinitions: certCols, trackBy: (r) => r.certificateId || "", storageKey: "iot.certs", selectionType: "single", emptyTitle: "No certificates" });
  const polCol = useAwsCollection({ items: policies, columnDefinitions: polCols, trackBy: (r) => r.policyName || "", storageKey: "iot.policies", selectionType: "single", emptyTitle: "No IoT policies" });
  const ruleCol = useAwsCollection({ items: rules, columnDefinitions: ruleCols, trackBy: (r) => r.ruleName || "", storageKey: "iot.rules", selectionType: "single", emptyTitle: "No topic rules" });

  const [createOpen, setCreateOpen] = useState(false);
  const [nameInput, setNameInput] = useState("");
  const [sqlInput, setSqlInput] = useState("SELECT * FROM 'sensors/+'");
  const [policyDoc, setPolicyDoc] = useState(JSON.stringify({ Version: "2012-10-17", Statement: [{ Effect: "Allow", Action: ["iot:Connect", "iot:Publish", "iot:Subscribe"], Resource: "*" }] }, null, 2));
  const [busy, setBusy] = useState(false);

  // Shadow modal
  const [shadowOpen, setShadowOpen] = useState(false);
  const [shadowJson, setShadowJson] = useState('{"state":{"reported":{"temperature":22.5}}}');

  // Cert created modal
  const [createdCertPem, setCreatedCertPem] = useState<string | null>(null);

  // MQTT publish
  const [topic, setTopic] = useState("sensors/temp-01");
  const [payload, setPayload] = useState('{"temperature":23.4,"unit":"C"}');

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleCreate = async () => {
    if (!nameInput.trim()) return;
    setBusy(true);
    try {
      const n = nameInput.trim();
      if (view === "things") {
        await awsRest("iot", "CreateThing", "POST", `/things/${encodeURIComponent(n)}`, { region: activeRegion, body: {}, parseJson: true });
        await qc.invalidateQueries({ queryKey: ["iot", "things"] });
      } else if (view === "policies") {
        await awsRest("iot", "CreatePolicy", "POST", `/policies/${encodeURIComponent(n)}`, { region: activeRegion, body: { policyDocument: policyDoc }, parseJson: true });
        await qc.invalidateQueries({ queryKey: ["iot", "policies"] });
      } else if (view === "rules") {
        await awsRest("iot", "CreateTopicRule", "POST", `/rules/${encodeURIComponent(n)}`, { region: activeRegion, body: { sql: sqlInput, actions: [] }, parseJson: true });
        await qc.invalidateQueries({ queryKey: ["iot", "rules"] });
      }
      notifySuccess(`Created ${n}`);
      setCreateOpen(false);
      setNameInput("");
    } catch (e) {
      notifyError("Create failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const createCert = async () => {
    setBusy(true);
    try {
      const res = await awsRest<{ certificateId?: string; certificatePem?: string }>(
        "iot", "CreateKeysAndCertificate", "POST", "/keys-and-certificate?setAsActive=true",
        { region: activeRegion, body: {}, parseJson: true },
      );
      setCreatedCertPem(res.certificatePem || "Certificate issued.");
      notifySuccess(`Issued X.509 certificate ${res.certificateId || ""}`);
      await qc.invalidateQueries({ queryKey: ["iot", "certs"] });
    } catch (e) {
      notifyError("CreateKeysAndCertificate failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const openShadow = async () => {
    const sel = thingCol.selectedItems[0];
    if (!sel?.thingName) return;
    setShadowOpen(true);
    try {
      const text = await awsRest<string>("iotdata", "GetThingShadow", "GET", `/things/${encodeURIComponent(sel.thingName)}/shadow`, { region: activeRegion });
      if (text.trim()) setShadowJson(text);
    } catch {
      setShadowJson('{"state":{"reported":{"temperature":22.5}}}');
    }
  };

  const updateShadow = async () => {
    const sel = thingCol.selectedItems[0];
    if (!sel?.thingName) return;
    try {
      await awsRest("iotdata", "UpdateThingShadow", "POST", `/things/${encodeURIComponent(sel.thingName)}/shadow`, { region: activeRegion, body: shadowJson, headers: { "Content-Type": "application/json" } });
      notifySuccess(`Updated shadow for ${sel.thingName}`);
      setShadowOpen(false);
    } catch (e) {
      notifyError("UpdateThingShadow failed", errMsg(e));
    }
  };

  const handleDelete = async () => {
    try {
      if (view === "things" && thingCol.selectedItems[0]?.thingName) {
        const n = thingCol.selectedItems[0].thingName;
        await awsRest("iot", "DeleteThing", "DELETE", `/things/${encodeURIComponent(n)}`, { region: activeRegion });
        await qc.invalidateQueries({ queryKey: ["iot", "things"] });
      } else if (view === "certificates" && certCol.selectedItems[0]?.certificateId) {
        const id = certCol.selectedItems[0].certificateId;
        await awsRest("iot", "UpdateCertificate", "PUT", `/certificates/${encodeURIComponent(id)}?newStatus=INACTIVE`, { region: activeRegion });
        await awsRest("iot", "DeleteCertificate", "DELETE", `/certificates/${encodeURIComponent(id)}`, { region: activeRegion });
        await qc.invalidateQueries({ queryKey: ["iot", "certs"] });
      } else if (view === "policies" && polCol.selectedItems[0]?.policyName) {
        const n = polCol.selectedItems[0].policyName;
        await awsRest("iot", "DeletePolicy", "DELETE", `/policies/${encodeURIComponent(n)}`, { region: activeRegion });
        await qc.invalidateQueries({ queryKey: ["iot", "policies"] });
      } else if (view === "rules" && ruleCol.selectedItems[0]?.ruleName) {
        const n = ruleCol.selectedItems[0].ruleName;
        await awsRest("iot", "DeleteTopicRule", "DELETE", `/rules/${encodeURIComponent(n)}`, { region: activeRegion });
        await qc.invalidateQueries({ queryKey: ["iot", "rules"] });
      }
      notifySuccess("Deleted resource");
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    }
  };

  const publishMqtt = async () => {
    if (!topic.trim()) return;
    setBusy(true);
    try {
      await awsRest("iotdata", "Publish", "POST", `/topics/${encodeURIComponent(topic.trim())}?retain=true`, {
        region: activeRegion,
        body: payload,
        headers: { "Content-Type": "application/json" },
      });
      notifySuccess(`Published retained message to ${topic.trim()}`);
      await qc.invalidateQueries({ queryKey: ["iotdata", "retained"] });
    } catch (e) {
      notifyError("Publish failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title={`Create IoT ${view === "things" ? "thing" : view === "policies" ? "policy" : "topic rule"}`}
        description="Provision an AWS IoT Core resource in your local Floci environment."
        breadcrumbs={[
          { text: "AWS IoT Core", href: "#iot/things" },
          { text: view, href: `#iot/${view}` },
          { text: "Create", href: `#iot/${view}` },
        ]}
        submitText="Create"
        submitting={busy}
        disableSubmit={!nameInput.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={handleCreate}
      >
        <Container header={<Header variant="h2">Resource details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Name">
              <Input value={nameInput} onChange={({ detail }) => setNameInput(detail.value)} placeholder="sensor-01" />
            </FormField>
            {view === "policies" && (
              <FormField label="Policy document (JSON)">
                <Textarea rows={8} value={policyDoc} onChange={({ detail }) => setPolicyDoc(detail.value)} />
              </FormField>
            )}
            {view === "rules" && (
              <FormField label="Rule SQL statement">
                <Input value={sqlInput} onChange={({ detail }) => setSqlInput(detail.value)} />
              </FormField>
            )}
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  if (view === "mqtt") {
    return (
      <SpaceBetween size="l">
        <Header variant="h1" info={<AwsInfoLink service="iot" view={view} />}>
          <SpaceBetween direction="horizontal" size="xs" alignItems="center">
            <ServiceIcon id="iot" size="md" />
            <span>MQTT test client</span>
          </SpaceBetween>
        </Header>
        {retainedQ.error && <AccessDeniedAlert error={retainedQ.error} />}
        <Container header={<Header variant="h2">Publish to a topic</Header>}>
          <SpaceBetween size="m">
            <FormField label="Topic name">
              <Input value={topic} onChange={({ detail }) => setTopic(detail.value)} />
            </FormField>
            <FormField label="Message payload (JSON)">
              <Textarea rows={4} value={payload} onChange={({ detail }) => setPayload(detail.value)} />
            </FormField>
            <Button variant="primary" loading={busy} onClick={publishMqtt}>Publish (retained)</Button>
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2" counter={`(${retained.length})`}>Retained messages</Header>}>
          <Table
            items={retained}
            columnDefinitions={[
              { id: "topic", header: "Topic", cell: (r) => r.topic || "—" },
              { id: "size", header: "Payload size", cell: (r) => `${r.payloadSize ?? 0} B` },
              { id: "qos", header: "QoS", cell: (r) => String(r.qos ?? 0) },
            ]}
            empty={<Box textAlign="center" color="inherit">No retained messages yet.</Box>}
          />
        </Container>
      </SpaceBetween>
    );
  }

  const canDelete =
    (view === "things" && thingCol.selectedItems.length > 0) ||
    (view === "certificates" && certCol.selectedItems.length > 0) ||
    (view === "policies" && polCol.selectedItems.length > 0) ||
    (view === "rules" && ruleCol.selectedItems.length > 0);

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        info={<AwsInfoLink service="iot" view={view} />}
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            {view === "things" && (
              <Button disabled={thingCol.selectedItems.length === 0} onClick={openShadow}>Device Shadow</Button>
            )}
            <Button disabled={!canDelete} onClick={handleDelete}>Delete</Button>
            {view === "certificates" ? (
              <Button variant="primary" loading={busy} onClick={createCert}>Create certificate</Button>
            ) : (
              <Button variant="primary" onClick={() => setCreateOpen(true)}>Create</Button>
            )}
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs" alignItems="center">
          <ServiceIcon id="iot" size="md" />
          <span>AWS IoT Core</span>
        </SpaceBetween>
      </Header>
      {thingsQ.error && view === "things" && <AccessDeniedAlert error={thingsQ.error} />}
      {certsQ.error && view === "certificates" && <AccessDeniedAlert error={certsQ.error} />}
      {polsQ.error && view === "policies" && <AccessDeniedAlert error={polsQ.error} />}
      {rulesQ.error && view === "rules" && <AccessDeniedAlert error={rulesQ.error} />}
      {view === "things" && <Table {...thingCol.tableProps} header={<Header variant="h2" counter={`(${things.length})`}>Things</Header>} loading={thingsQ.isLoading} />}
      {view === "certificates" && <Table {...certCol.tableProps} header={<Header variant="h2" counter={`(${certs.length})`}>Certificates</Header>} loading={certsQ.isLoading} />}
      {view === "policies" && <Table {...polCol.tableProps} header={<Header variant="h2" counter={`(${policies.length})`}>Policies</Header>} loading={polsQ.isLoading} />}
      {view === "rules" && <Table {...ruleCol.tableProps} header={<Header variant="h2" counter={`(${rules.length})`}>Topic rules</Header>} loading={rulesQ.isLoading} />}

      <Modal visible={shadowOpen} onDismiss={() => setShadowOpen(false)} header={`Device Shadow: ${thingCol.selectedItems[0]?.thingName || ""}`} footer={<SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setShadowOpen(false)}>Cancel</Button><Button variant="primary" onClick={updateShadow}>Update shadow</Button></SpaceBetween>}>
        <Textarea rows={10} value={shadowJson} onChange={({ detail }) => setShadowJson(detail.value)} />
      </Modal>
      <Modal visible={createdCertPem !== null} onDismiss={() => setCreatedCertPem(null)} header="X.509 certificate created" footer={<Button variant="primary" onClick={() => setCreatedCertPem(null)}>Done</Button>}>
        <SpaceBetween size="s">
          <AwsCopyableValue value={createdCertPem || ""} copyLabel="PEM" />
          <Textarea rows={10} readOnly value={createdCertPem || ""} />
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
