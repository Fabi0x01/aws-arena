import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Checkbox from "@cloudscape-design/components/checkbox";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import { awsRest } from "../awsClient";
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
interface LiveMqttMsg {
  topic: string;
  payload: string;
  qos?: number;
  retained?: boolean;
  timestamp: string;
}

const RULE_ACTION_TYPES = [
  { label: "None (SQL evaluate only)", value: "none" },
  { label: "Republish to MQTT topic", value: "republish" },
  { label: "Invoke Lambda function (ARN)", value: "lambda" },
  { label: "Send message to SQS queue (URL)", value: "sqs" },
  { label: "Publish to SNS topic (ARN)", value: "sns" },
];

export function IoTCorePage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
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
  const epQ = useQuery({
    queryKey: ["iot", "endpoint", activeRegion],
    queryFn: () => awsRest<{ endpointAddress?: string }>("iot", "DescribeEndpoint", "GET", "/endpoint", { parseJson: true, region: activeRegion }),
    enabled: view === "mqtt",
  });

  const things = useMemo(() => thingsQ.data?.things ?? [], [thingsQ.data?.things]);
  const certs = useMemo(() => certsQ.data?.certificates ?? [], [certsQ.data?.certificates]);
  const policies = useMemo(() => polsQ.data?.policies ?? [], [polsQ.data?.policies]);
  const rules = useMemo(() => rulesQ.data?.rules ?? [], [rulesQ.data?.rules]);
  const retained = useMemo(() => retainedQ.data?.retainedTopics ?? [], [retainedQ.data?.retainedTopics]);

  const thingCols = useMemo<AwsColumnDef<IoTThing>[]>(
    () => [
      { id: "name", header: "Thing name", alwaysVisible: true, sortValue: (r) => r.thingName || "", cell: (r) => r.thingName || "—" },
      { id: "type", header: "Type", sortValue: (r) => r.thingTypeName || "", cell: (r) => r.thingTypeName || "—" },
      { id: "ver", header: "Version", sortValue: (r) => r.version ?? 1, cell: (r) => String(r.version ?? 1) },
      { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.thingArn} copyLabel="ARN" /> },
    ],
    [],
  );
  const certCols = useMemo<AwsColumnDef<IoTCert>[]>(
    () => [
      { id: "id", header: "Certificate ID", alwaysVisible: true, sortValue: (r) => r.certificateId || "", cell: (r) => <AwsCopyableValue value={r.certificateId} copyLabel="certificate ID" /> },
      { id: "status", header: "Status", sortValue: (r) => r.status || "", cell: (r) => <StatusIndicator type={r.status === "ACTIVE" ? "success" : "stopped"}>{r.status || "INACTIVE"}</StatusIndicator> },
      { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.certificateArn} copyLabel="ARN" /> },
    ],
    [],
  );
  const polCols = useMemo<AwsColumnDef<IoTPolicy>[]>(
    () => [
      { id: "name", header: "Policy name", alwaysVisible: true, sortValue: (r) => r.policyName || "", cell: (r) => r.policyName || "—" },
      { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.policyArn} copyLabel="ARN" /> },
    ],
    [],
  );
  const ruleCols = useMemo<AwsColumnDef<IoTRule>[]>(
    () => [
      { id: "name", header: "Rule name", alwaysVisible: true, sortValue: (r) => r.ruleName || "", cell: (r) => r.ruleName || "—" },
      { id: "topic", header: "Topic pattern", sortValue: (r) => r.topicPattern || "", cell: (r) => r.topicPattern || "—" },
      { id: "status", header: "State", sortValue: (r) => (r.ruleDisabled ? "Disabled" : "Enabled"), cell: (r) => <StatusIndicator type={r.ruleDisabled ? "stopped" : "success"}>{r.ruleDisabled ? "Disabled" : "Enabled"}</StatusIndicator> },
      { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.ruleArn} copyLabel="ARN" /> },
    ],
    [],
  );

  const thingCol = useAwsCollection({
    items: things,
    columnDefinitions: thingCols,
    trackBy: (r) => r.thingName || "",
    storageKey: "iot.things",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter things",
    filteringProperties: [
      { key: "name", propertyLabel: "Thing name", getValue: (r) => r.thingName },
      { key: "type", propertyLabel: "Type", getValue: (r) => r.thingTypeName },
    ],
    emptyTitle: "No IoT things",
    emptySubtitle: "Register a thing to represent a connected device in AWS IoT Core.",
  });
  const certCol = useAwsCollection({
    items: certs,
    columnDefinitions: certCols,
    trackBy: (r) => r.certificateId || "",
    storageKey: "iot.certs",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter certificates",
    filteringProperties: [
      { key: "id", propertyLabel: "Certificate ID", getValue: (r) => r.certificateId },
      { key: "status", propertyLabel: "Status", getValue: (r) => r.status },
    ],
    emptyTitle: "No certificates",
    emptySubtitle: "Create an X.509 certificate for mutual TLS device authentication.",
  });
  const polCol = useAwsCollection({
    items: policies,
    columnDefinitions: polCols,
    trackBy: (r) => r.policyName || "",
    storageKey: "iot.policies",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter policies",
    filteringProperties: [{ key: "name", propertyLabel: "Policy name", getValue: (r) => r.policyName }],
    emptyTitle: "No IoT policies",
    emptySubtitle: "Create an IoT policy to authorize MQTT actions for devices.",
  });
  const ruleCol = useAwsCollection({
    items: rules,
    columnDefinitions: ruleCols,
    trackBy: (r) => r.ruleName || "",
    storageKey: "iot.rules",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter topic rules",
    filteringProperties: [
      { key: "name", propertyLabel: "Rule name", getValue: (r) => r.ruleName },
      { key: "topic", propertyLabel: "Topic pattern", getValue: (r) => r.topicPattern },
    ],
    emptyTitle: "No topic rules",
    emptySubtitle: "Create a SQL rule to route incoming MQTT messages to AWS services.",
  });

  const [createOpen, setCreateOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [nameInput, setNameInput] = useState("");
  const [sqlInput, setSqlInput] = useState("SELECT * FROM 'sensors/+'");
  const [actionType, setActionType] = useState("none");
  const [actionTarget, setActionTarget] = useState("");
  const [policyDoc, setPolicyDoc] = useState(
    JSON.stringify(
      { Version: "2012-10-17", Statement: [{ Effect: "Allow", Action: ["iot:Connect", "iot:Publish", "iot:Subscribe"], Resource: "*" }] },
      null,
      2,
    ),
  );
  const [busy, setBusy] = useState(false);

  const [shadowOpen, setShadowOpen] = useState(false);
  const [shadowJson, setShadowJson] = useState('{"state":{"reported":{"temperature":22.5}}}');
  const [createdCertPem, setCreatedCertPem] = useState<string | null>(null);
  const [polDetailDoc, setPolDetailDoc] = useState<string>("");
  const [ruleDetail, setRuleDetail] = useState<{ sql?: string; actions?: unknown[] } | null>(null);

  const [topic, setTopic] = useState("sensors/temp-01");
  const [payload, setPayload] = useState('{"temperature":23.4,"unit":"C"}');
  const [retainFlag, setRetainFlag] = useState(true);
  const [subFilter, setSubFilter] = useState("sensors/#");
  const [wsConnected, setWsConnected] = useState(false);
  const [liveMsgs, setLiveMsgs] = useState<LiveMqttMsg[]>([]);
  const wsRef = useRef<WebSocket | null>(null);

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const selThing = view === "things" ? thingCol.selectedItems[0] : undefined;
  const selCert = view === "certificates" ? certCol.selectedItems[0] : undefined;
  const selPol = view === "policies" ? polCol.selectedItems[0] : undefined;
  const selRule = view === "rules" ? ruleCol.selectedItems[0] : undefined;

  useEffect(() => {
    if (!selPol?.policyName) {
      setPolDetailDoc("");
      return;
    }
    void awsRest<{ policyDocument?: string }>("iot", "GetPolicy", "GET", `/policies/${encodeURIComponent(selPol.policyName)}`, {
      parseJson: true,
      region: activeRegion,
    })
      .then((r) => setPolDetailDoc(r.policyDocument || ""))
      .catch(() => setPolDetailDoc(""));
  }, [selPol?.policyName, activeRegion]);

  useEffect(() => {
    if (!selRule?.ruleName) {
      setRuleDetail(null);
      return;
    }
    void awsRest<{ rule?: { sql?: string; actions?: unknown[] } }>("iot", "GetTopicRule", "GET", `/rules/${encodeURIComponent(selRule.ruleName)}`, {
      parseJson: true,
      region: activeRegion,
    })
      .then((r) => setRuleDetail(r.rule || null))
      .catch(() => setRuleDetail(null));
  }, [selRule?.ruleName, activeRegion]);

  useEffect(() => {
    return () => {
      if (wsRef.current) {
        wsRef.current.close();
        wsRef.current = null;
      }
    };
  }, []);

  const toggleCertStatus = async (cert: IoTCert) => {
    if (!cert.certificateId) return;
    const next = cert.status === "ACTIVE" ? "INACTIVE" : "ACTIVE";
    setBusy(true);
    try {
      await awsRest("iot", "UpdateCertificate", "PUT", `/certificates/${encodeURIComponent(cert.certificateId)}?newStatus=${next}`, {
        region: activeRegion,
      });
      notifySuccess(`Certificate set to ${next}`);
      await qc.invalidateQueries({ queryKey: ["iot", "certs"] });
    } catch (e) {
      notifyError("UpdateCertificate failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (selThing) {
      setSplitPanel({
        header: `Thing: ${selThing.thingName || ""}`,
        open: true,
        content: (
          <Tabs
            tabs={[
              {
                id: "details",
                label: "Details",
                content: (
                  <SpaceBetween size="m">
                    <KeyValuePairs
                      columns={2}
                      items={[
                        { label: "Thing name", value: selThing.thingName || "—" },
                        { label: "Type", value: selThing.thingTypeName || "Default" },
                        { label: "Version", value: String(selThing.version ?? 1) },
                        { label: "ARN", value: <AwsCopyableValue value={selThing.thingArn} copyLabel="ARN" /> },
                      ]}
                    />
                    <Button onClick={() => void openShadow()}>View / Edit Device Shadow</Button>
                  </SpaceBetween>
                ),
              },
            ]}
          />
        ),
      });
    } else if (selCert) {
      setSplitPanel({
        header: `Certificate: ${selCert.certificateId?.slice(0, 12) || ""}`,
        open: true,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs
              columns={2}
              items={[
                { label: "Certificate ID", value: <AwsCopyableValue value={selCert.certificateId} copyLabel="ID" /> },
                { label: "Status", value: <StatusIndicator type={selCert.status === "ACTIVE" ? "success" : "stopped"}>{selCert.status || "INACTIVE"}</StatusIndicator> },
                { label: "ARN", value: <AwsCopyableValue value={selCert.certificateArn} copyLabel="ARN" /> },
              ]}
            />
            <Button loading={busy} onClick={() => void toggleCertStatus(selCert)}>
              {selCert.status === "ACTIVE" ? "Deactivate certificate" : "Activate certificate"}
            </Button>
          </SpaceBetween>
        ),
      });
    } else if (selPol) {
      setSplitPanel({
        header: `Policy: ${selPol.policyName || ""}`,
        open: true,
        content: (
          <Tabs
            tabs={[
              {
                id: "doc",
                label: "Policy document",
                content: <CodeEditorPanel readOnly language="json" value={polDetailDoc} rows={10} />,
              },
              {
                id: "details",
                label: "Details",
                content: (
                  <KeyValuePairs
                    columns={2}
                    items={[
                      { label: "Policy name", value: selPol.policyName || "—" },
                      { label: "ARN", value: <AwsCopyableValue value={selPol.policyArn} copyLabel="ARN" /> },
                    ]}
                  />
                ),
              },
            ]}
          />
        ),
      });
    } else if (selRule) {
      setSplitPanel({
        header: `Rule: ${selRule.ruleName || ""}`,
        open: true,
        content: (
          <Tabs
            tabs={[
              {
                id: "sql",
                label: "SQL & Actions",
                content: (
                  <SpaceBetween size="s">
                    <FormField label="SQL statement">
                      <CodeEditorPanel readOnly language="text" value={ruleDetail?.sql || ""} rows={3} />
                    </FormField>
                    <FormField label="Actions">
                      <CodeEditorPanel readOnly language="json" value={JSON.stringify(ruleDetail?.actions ?? [], null, 2)} rows={6} />
                    </FormField>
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
                      { label: "Rule name", value: selRule.ruleName || "—" },
                      { label: "Topic pattern", value: selRule.topicPattern || "—" },
                      { label: "State", value: <StatusIndicator type={selRule.ruleDisabled ? "stopped" : "success"}>{selRule.ruleDisabled ? "Disabled" : "Enabled"}</StatusIndicator> },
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
  }, [selThing, selCert, selPol, selRule, polDetailDoc, ruleDetail, busy]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  const handleCreate = async () => {
    if (!nameInput.trim()) return;
    setBusy(true);
    try {
      const n = nameInput.trim();
      if (view === "things") {
        await awsRest("iot", "CreateThing", "POST", `/things/${encodeURIComponent(n)}`, { region: activeRegion, body: {}, parseJson: true });
        await qc.invalidateQueries({ queryKey: ["iot", "things"] });
      } else if (view === "policies") {
        await awsRest("iot", "CreatePolicy", "POST", `/policies/${encodeURIComponent(n)}`, {
          region: activeRegion,
          body: { policyDocument: policyDoc },
          parseJson: true,
        });
        await qc.invalidateQueries({ queryKey: ["iot", "policies"] });
      } else if (view === "rules") {
        const actions: Array<Record<string, unknown>> = [];
        const t = actionTarget.trim();
        if (actionType === "republish" && t) actions.push({ republish: { topic: t, qos: 0 } });
        else if (actionType === "lambda" && t) actions.push({ lambda: { functionArn: t } });
        else if (actionType === "sqs" && t) actions.push({ sqs: { queueUrl: t } });
        else if (actionType === "sns" && t) actions.push({ sns: { targetArn: t } });
        await awsRest("iot", "CreateTopicRule", "POST", `/rules/${encodeURIComponent(n)}`, {
          region: activeRegion,
          body: { sql: sqlInput, actions },
          parseJson: true,
        });
        await qc.invalidateQueries({ queryKey: ["iot", "rules"] });
      }
      notifySuccess(`Created ${n}`);
      setCreateOpen(false);
      setNameInput("");
      setActionTarget("");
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
        "iot",
        "CreateKeysAndCertificate",
        "POST",
        "/keys-and-certificate?setAsActive=true",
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
      const text = await awsRest<string>("iotdata", "GetThingShadow", "GET", `/things/${encodeURIComponent(sel.thingName)}/shadow`, {
        region: activeRegion,
      });
      if (text.trim()) setShadowJson(text);
    } catch {
      setShadowJson('{"state":{"reported":{"temperature":22.5}}}');
    }
  };

  const updateShadow = async () => {
    const sel = thingCol.selectedItems[0];
    if (!sel?.thingName) return;
    try {
      await awsRest("iotdata", "UpdateThingShadow", "POST", `/things/${encodeURIComponent(sel.thingName)}/shadow`, {
        region: activeRegion,
        body: shadowJson,
        headers: { "Content-Type": "application/json" },
      });
      notifySuccess(`Updated shadow for ${sel.thingName}`);
      setShadowOpen(false);
    } catch (e) {
      notifyError("UpdateThingShadow failed", errMsg(e));
    }
  };

  const handleDelete = async () => {
    setBusy(true);
    try {
      if (view === "things" && selThing?.thingName) {
        await awsRest("iot", "DeleteThing", "DELETE", `/things/${encodeURIComponent(selThing.thingName)}`, { region: activeRegion });
        await qc.invalidateQueries({ queryKey: ["iot", "things"] });
      } else if (view === "certificates" && selCert?.certificateId) {
        await awsRest("iot", "UpdateCertificate", "PUT", `/certificates/${encodeURIComponent(selCert.certificateId)}?newStatus=INACTIVE`, {
          region: activeRegion,
        });
        await awsRest("iot", "DeleteCertificate", "DELETE", `/certificates/${encodeURIComponent(selCert.certificateId)}`, {
          region: activeRegion,
        });
        await qc.invalidateQueries({ queryKey: ["iot", "certs"] });
      } else if (view === "policies" && selPol?.policyName) {
        await awsRest("iot", "DeletePolicy", "DELETE", `/policies/${encodeURIComponent(selPol.policyName)}`, { region: activeRegion });
        await qc.invalidateQueries({ queryKey: ["iot", "policies"] });
      } else if (view === "rules" && selRule?.ruleName) {
        await awsRest("iot", "DeleteTopicRule", "DELETE", `/rules/${encodeURIComponent(selRule.ruleName)}`, { region: activeRegion });
        await qc.invalidateQueries({ queryKey: ["iot", "rules"] });
      }
      notifySuccess("Deleted resource");
      setDeleteOpen(false);
      clearSplitPanel();
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const subscribeLive = () => {
    if (!subFilter.trim()) return;
    if (wsRef.current && wsRef.current.readyState === WebSocket.OPEN) {
      wsRef.current.send(JSON.stringify({ action: "subscribe", topic: subFilter.trim() }));
      notifySuccess(`Subscribed to ${subFilter.trim()}`);
      return;
    }
    const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
    const ws = new WebSocket(`${proto}//${window.location.host}/ws/iot/mqtt`);
    ws.onopen = () => {
      setWsConnected(true);
      ws.send(JSON.stringify({ action: "subscribe", topic: subFilter.trim() }));
      notifySuccess(`Connected & subscribed to ${subFilter.trim()}`);
    };
    ws.onmessage = (ev) => {
      try {
        const msg = JSON.parse(String(ev.data)) as LiveMqttMsg;
        setLiveMsgs((prev) => [msg, ...prev].slice(0, 50));
      } catch {
        // ignore malformed frame
      }
    };
    ws.onclose = () => setWsConnected(false);
    ws.onerror = () => notifyError("MQTT WebSocket error", "Could not connect to /ws/iot/mqtt");
    wsRef.current = ws;
  };

  const disconnectLive = () => {
    wsRef.current?.close();
    wsRef.current = null;
    setWsConnected(false);
  };

  const publishMqtt = async () => {
    if (!topic.trim()) return;
    setBusy(true);
    try {
      await awsRest("iotdata", "Publish", "POST", `/topics/${encodeURIComponent(topic.trim())}${retainFlag ? "?retain=true" : ""}`, {
        region: activeRegion,
        body: payload,
        headers: { "Content-Type": "application/json" },
      });
      notifySuccess(`Published ${retainFlag ? "retained " : ""}message to ${topic.trim()}`);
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
        description="Provision and configure an AWS IoT Core resource."
        service="iot"
        view={view}
        iconId="iot"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!nameInput.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
      >
        <Container header={<Header variant="h2">Resource details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Name">
              <Input value={nameInput} onChange={({ detail }) => setNameInput(detail.value)} placeholder="sensor-01" />
            </FormField>
            {view === "policies" && (
              <FormField label="Policy document (JSON)">
                <CodeEditorPanel value={policyDoc} language="json" onChange={setPolicyDoc} rows={10} ariaLabel="IoT policy JSON" />
              </FormField>
            )}
            {view === "rules" && (
              <SpaceBetween size="m">
                <FormField label="Rule SQL statement" description="Supports SELECT fields FROM 'topic/+' WHERE temp > 25">
                  <CodeEditorPanel value={sqlInput} language="text" onChange={setSqlInput} rows={3} ariaLabel="IoT Rule SQL" />
                </FormField>
                <FormField label="Action">
                  <Select
                    selectedOption={RULE_ACTION_TYPES.find((o) => o.value === actionType) ?? RULE_ACTION_TYPES[0]}
                    onChange={({ detail }) => setActionType(detail.selectedOption.value || "none")}
                    options={RULE_ACTION_TYPES}
                  />
                </FormField>
                {actionType !== "none" && (
                  <FormField label={actionType === "republish" ? "Target MQTT topic" : actionType === "sqs" ? "Queue URL" : "Target ARN"}>
                    <Input value={actionTarget} onChange={({ detail }) => setActionTarget(detail.value)} />
                  </FormField>
                )}
              </SpaceBetween>
            )}
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  if (view === "mqtt") {
    return (
      <SpaceBetween size="l">
        <Header
          variant="h1"
          info={<AwsInfoLink service="iot" view={view} />}
          description={`MQTT 3.1.1 TCP broker endpoint: ${epQ.data?.endpointAddress || "localhost:1883"}`}
        >
          MQTT test client
        </Header>
        {retainedQ.error && <AccessDeniedAlert error={retainedQ.error} />}
        <ColumnLayout columns={2}>
          <Container
            header={
              <Header
                variant="h2"
                actions={
                  <StatusIndicator type={wsConnected ? "success" : "stopped"}>
                    {wsConnected ? "Connected" : "Disconnected"}
                  </StatusIndicator>
                }
              >
                Subscribe to a topic
              </Header>
            }
          >
            <SpaceBetween size="m">
              <FormField label="Topic filter" description="Supports MQTT wildcards + and #">
                <Input value={subFilter} onChange={({ detail }) => setSubFilter(detail.value)} />
              </FormField>
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="primary" onClick={subscribeLive}>Subscribe</Button>
                <Button disabled={!wsConnected} onClick={disconnectLive}>Disconnect</Button>
                <Button disabled={liveMsgs.length === 0} onClick={() => setLiveMsgs([])}>Clear</Button>
              </SpaceBetween>
            </SpaceBetween>
          </Container>
          <Container header={<Header variant="h2">Publish to a topic</Header>}>
            <SpaceBetween size="m">
              <FormField label="Topic name">
                <Input value={topic} onChange={({ detail }) => setTopic(detail.value)} />
              </FormField>
              <FormField label="Message payload (JSON)">
                <CodeEditorPanel value={payload} language="json" onChange={setPayload} rows={5} ariaLabel="MQTT payload" />
              </FormField>
              <Checkbox checked={retainFlag} onChange={({ detail }) => setRetainFlag(detail.checked)}>
                Retain message
              </Checkbox>
              <Button variant="primary" loading={busy} onClick={() => void publishMqtt()}>
                Publish
              </Button>
            </SpaceBetween>
          </Container>
        </ColumnLayout>
        <Container header={<Header variant="h2" counter={`(${liveMsgs.length})`}>Live received messages</Header>}>
          <Table
            items={liveMsgs}
            columnDefinitions={[
              { id: "time", header: "Timestamp", cell: (r) => r.timestamp },
              { id: "topic", header: "Topic", cell: (r) => r.topic },
              { id: "payload", header: "Payload", cell: (r) => <Box variant="code">{r.payload}</Box> },
              { id: "ret", header: "Retained", cell: (r) => (r.retained ? "Yes" : "No") },
            ]}
            empty={<Box textAlign="center" color="inherit">Subscribe to a topic filter to receive live MQTT messages.</Box>}
          />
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

  const activeCol = view === "things" ? thingCol : view === "certificates" ? certCol : view === "policies" ? polCol : ruleCol;
  const activeCount =
    view === "things" ? things.length : view === "certificates" ? certs.length : view === "policies" ? policies.length : rules.length;
  const activeLoading =
    view === "things"
      ? thingsQ.isLoading
      : view === "certificates"
        ? certsQ.isLoading
        : view === "policies"
          ? polsQ.isLoading
          : rulesQ.isLoading;
  const activeError =
    view === "things" ? thingsQ.error : view === "certificates" ? certsQ.error : view === "policies" ? polsQ.error : rulesQ.error;
  const deleteTargetName =
    view === "things"
      ? selThing?.thingName
      : view === "certificates"
        ? selCert?.certificateId
        : view === "policies"
          ? selPol?.policyName
          : selRule?.ruleName;

  const actionItems =
    view === "things"
      ? [
          { id: "shadow", text: "Device Shadow", disabled: !selThing },
          { id: "delete", text: "Delete", disabled: !selThing },
        ]
      : [{ id: "delete", text: "Delete", disabled: activeCol.selectedItems.length === 0 }];

  return (
    <>
      {activeError && (
        <Box padding={{ bottom: "s" }}>
          <AccessDeniedAlert error={activeError} />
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
            info={<AwsInfoLink service="iot" view={view} />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh" onClick={() => void qc.invalidateQueries({ queryKey: ["iot"] })} />
                <ButtonDropdown
                  disabled={activeCol.selectedItems.length === 0}
                  items={actionItems}
                  onItemClick={({ detail }) => {
                    if (detail.id === "shadow") void openShadow();
                    if (detail.id === "delete") setDeleteOpen(true);
                  }}
                >
                  Actions
                </ButtonDropdown>
                {view === "certificates" ? (
                  <Button variant="primary" loading={busy} onClick={() => void createCert()}>
                    Create certificate
                  </Button>
                ) : (
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>
                    Create
                  </Button>
                )}
              </SpaceBetween>
            }
          >
            AWS IoT Core
          </Header>
        }
      />

      <AwsConfirmDeleteModal
        visible={deleteOpen}
        title={`Delete IoT ${view === "policies" ? "policy" : view.slice(0, -1)}`}
        resourceType={view === "policies" ? "policy" : view === "rules" ? "topic rule" : view.slice(0, -1)}
        resourceNames={deleteTargetName ? [deleteTargetName] : []}
        loading={busy}
        onDismiss={() => setDeleteOpen(false)}
        onConfirm={() => void handleDelete()}
      />

      <Modal
        visible={shadowOpen}
        onDismiss={() => setShadowOpen(false)}
        header={`Device Shadow: ${selThing?.thingName || ""}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setShadowOpen(false)}>Cancel</Button>
              <Button variant="primary" onClick={() => void updateShadow()}>Update shadow</Button>
            </SpaceBetween>
          </Box>
        }
      >
        <CodeEditorPanel value={shadowJson} language="json" onChange={setShadowJson} rows={12} ariaLabel="Device shadow JSON" />
      </Modal>
      <Modal
        visible={createdCertPem !== null}
        onDismiss={() => setCreatedCertPem(null)}
        header="X.509 certificate created"
        footer={
          <Box float="right">
            <Button variant="primary" onClick={() => setCreatedCertPem(null)}>Done</Button>
          </Box>
        }
      >
        <SpaceBetween size="s">
          <AwsCopyableValue value={createdCertPem || ""} copyLabel="PEM" />
          <Textarea rows={10} readOnly value={createdCertPem || ""} />
        </SpaceBetween>
      </Modal>
    </>
  );
}
