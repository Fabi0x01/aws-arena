import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import ExpandableSection from "@cloudscape-design/components/expandable-section";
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
import { fetchDataOverview, fetchDynamoDBTableDetail } from "../api";
import { awsJson, prettyJson } from "../awsClient";
import { ResourceLabel } from "../components/ResourceTable";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface BackupSummaryRow {
  BackupArn?: string;
  BackupName?: string;
  TableName?: string;
  BackupStatus?: string;
}

export function DynamoDBPage() {
  const { route, navigate, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view || "tables";
  useLayoutContentType(view === "dashboard" || view === "explore" ? "default" : "table");

  const q = useQuery({ queryKey: ["data", activeRegion], queryFn: () => fetchDataOverview(activeRegion) });
  const tables = q.data?.tables ?? [];
  const tableRows = useMemo(() => tables.map((name) => ({ name })), [tables]);
  const selectTableRef = useRef<((items: readonly { name: string }[]) => void) | null>(null);

  const tblColumns = useMemo<AwsColumnDef<{ name: string }>[]>(
    () => [
      {
        id: "name",
        header: "Name",
        alwaysVisible: true,
        sortValue: (t) => t.name,
        cell: (t) => (
          <ResourceLabel type="table">
            <Link onFollow={() => selectTableRef.current?.([t])}>{t.name}</Link>
          </ResourceLabel>
        ),
      },
      {
        id: "explore",
        header: "Actions",
        cell: (t) => (
          <Button
            variant="inline-link"
            onClick={() => {
              setExploreTable(t.name);
              navigate("dynamodb", "explore");
            }}
          >
            Explore items
          </Button>
        ),
      },
    ],
    [navigate],
  );

  const tblCol = useAwsCollection<{ name: string }>({
    items: tableRows,
    columnDefinitions: tblColumns,
    trackBy: (t) => t.name,
    storageKey: "dynamodb.tables",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter tables",
    filteringProperties: [{ key: "name", propertyLabel: "Table name", getValue: (t) => t.name }],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No tables",
    emptySubtitle: "No DynamoDB tables yet.",
    emptyAction: (
      <Button variant="primary" onClick={() => { setTblName(""); setSkName(""); setGsiName(""); setGsiPk(""); setCreateOpen(true); }}>
        Create table
      </Button>
    ),
    tableLabel: "DynamoDB tables",
  });
  selectTableRef.current = tblCol.setSelectedItems;

  const selectedTable = tblCol.selectedItems.length === 1 ? tblCol.selectedItems[0].name : null;
  const lastDeepLinkRef = useRef<string | null>(null);
  const [deleteTablesModal, setDeleteTablesModal] = useState<string[] | null>(null);
  const [deleteBackupsModal, setDeleteBackupsModal] = useState<BackupSummaryRow[] | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [tblName, setTblName] = useState("");
  const [pkName, setPkName] = useState("pk");
  const [pkType, setPkType] = useState("S");
  const [skName, setSkName] = useState("");
  const [gsiName, setGsiName] = useState("");
  const [gsiPk, setGsiPk] = useState("");

  // Explore / items state
  const [exploreTable, setExploreTable] = useState("");
  const [items, setItems] = useState<Array<Record<string, unknown>>>([]);
  const [itemJson, setItemJson] = useState('{"pk":{"S":"item-1"},"data":{"S":"hello"}}');
  const [keyJson, setKeyJson] = useState('{"pk":{"S":"item-1"}}');
  const [updateExpr, setUpdateExpr] = useState("SET #d = :v");
  const [updateNames, setUpdateNames] = useState('{"#d":"data"}');
  const [updateVals, setUpdateVals] = useState('{":v":{"S":"updated"}}');
  const [queryExpr, setQueryExpr] = useState("pk = :p");
  const [queryVals, setQueryVals] = useState('{":p":{"S":"item-1"}}');
  const [queryIndex, setQueryIndex] = useState("");

  // TTL / Backups / Tags state
  const [ttlAttr, setTtlAttr] = useState("ttl");
  const [backupName, setBackupName] = useState("");
  const [tagKey, setTagKey] = useState("");
  const [tagVal, setTagVal] = useState("");
  const [busy, setBusy] = useState(false);

  const detailQ = useQuery({
    queryKey: ["ddb-detail", activeRegion, selectedTable],
    queryFn: () => fetchDynamoDBTableDetail(selectedTable!, activeRegion),
    enabled: view === "tables" && Boolean(selectedTable) && tables.includes(selectedTable!),
  });

  const backupsQ = useQuery({
    queryKey: ["ddb-backups", activeRegion],
    queryFn: () => awsJson<{ BackupSummaries?: BackupSummaryRow[] }>("dynamodb", "DynamoDB_20120810", "ListBackups", {}, "1.0", activeRegion),
    enabled: view === "backups",
  });

  const backupColumns = useMemo<AwsColumnDef<BackupSummaryRow>[]>(
    () => [
      { id: "name", header: "Backup name", alwaysVisible: true, sortValue: (b) => b.BackupName || "", cell: (b) => b.BackupName || "—" },
      { id: "tbl", header: "Table", sortValue: (b) => b.TableName || "", cell: (b) => b.TableName || "—" },
      { id: "st", header: "Status", sortValue: (b) => b.BackupStatus || "AVAILABLE", cell: (b) => <StatusIndicator type="success">{b.BackupStatus || "AVAILABLE"}</StatusIndicator> },
      { id: "arn", header: "ARN", defaultVisible: false, sortValue: (b) => b.BackupArn || "", cell: (b) => <AwsCopyableValue value={b.BackupArn} copyLabel="Backup ARN" /> },
    ],
    [],
  );

  const backupsCol = useAwsCollection<BackupSummaryRow>({
    items: backupsQ.data?.BackupSummaries ?? [],
    columnDefinitions: backupColumns,
    trackBy: (b) => b.BackupArn || b.BackupName || "",
    storageKey: "dynamodb.backups",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter backups",
    filteringProperties: [
      { key: "name", propertyLabel: "Backup name", getValue: (b) => b.BackupName },
      { key: "table", propertyLabel: "Table", getValue: (b) => b.TableName },
      { key: "status", propertyLabel: "Status", getValue: (b) => b.BackupStatus || "AVAILABLE" },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: backupsQ.isLoading,
    emptyTitle: "No backups",
    emptySubtitle: "No DynamoDB backups yet.",
    tableLabel: "DynamoDB backups",
  });

  const [hydratedTable, setHydratedTable] = useState<string | null>(null);
  useEffect(() => {
    tblCol.setSelectedItems([]);
    backupsCol.setSelectedItems([]);
    setExploreTable("");
    setItems([]);
    setHydratedTable(null);
    clearSplitPanel();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeRegion, clearSplitPanel]);

  useEffect(() => {
    if (view !== "tables") {
      tblCol.setSelectedItems([]);
      clearSplitPanel();
    }
    if (view !== "explore") {
      setItems([]);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, clearSplitPanel]);

  useEffect(() => {
    const rid = route.resourceId;
    if (!rid) {
      lastDeepLinkRef.current = null;
      return;
    }
    const key = `${activeRegion}:${view}:${rid}`;
    if (lastDeepLinkRef.current === key) return;
    if (view === "tables") {
      const match = tables.find((t) => t === rid);
      if (match) {
        lastDeepLinkRef.current = key;
        tblCol.setSelectedItems([{ name: match }]);
      }
    } else if (view === "explore") {
      const match = tables.find((t) => t === rid);
      if (match) {
        lastDeepLinkRef.current = key;
        setExploreTable(match);
      }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [route.resourceId, view, activeRegion, tables]);

  useEffect(() => {
    setItems([]);
    setHydratedTable(null);
  }, [selectedTable]);

  useEffect(() => {
    if (!selectedTable || !detailQ.data || hydratedTable === selectedTable) return;
    if (detailQ.data.ttl?.AttributeName) {
      setTtlAttr(detailQ.data.ttl.AttributeName);
    }
    setHydratedTable(selectedTable);
  }, [selectedTable, detailQ.data, hydratedTable]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      qc.invalidateQueries({ queryKey: ["data"] });
      qc.invalidateQueries({ queryKey: ["ddb-detail"] });
      qc.invalidateQueries({ queryKey: ["ddb-backups"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const doScan = async (name: string) => {
    const res = await awsJson<{ Items?: Array<Record<string, unknown>> }>("dynamodb", "DynamoDB_20120810", "Scan", { TableName: name }, "1.0", activeRegion);
    setItems(res.Items ?? []);
    return res.Items?.length ?? 0;
  };

  const scanTable = async (name: string) => {
    setBusy(true);
    try {
      const count = await doScan(name);
      notifySuccess(`Scanned ${count} item(s) from ${name}`);
    } catch (e) {
      notifyError("Scan failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (view !== "tables" || !selectedTable || !tables.includes(selectedTable)) {
      clearSplitPanel();
      return;
    }
    const detail = detailQ.data;
    const tbl = detail?.table;
    const gsis = tbl?.GlobalSecondaryIndexes ?? [];
    const backups = detail?.backups ?? [];
    const tags = detail?.tags ?? [];
    const tableArn = tbl?.TableArn || "";
    const ttlStatus = detail?.ttl?.TimeToLiveStatus || "DISABLED";
    const pitrStatus = detail?.pitr?.PointInTimeRecoveryDescription?.PointInTimeRecoveryStatus || "DISABLED";
    const streamEnabled = Boolean((tbl as { StreamSpecification?: { StreamEnabled?: boolean } } | undefined)?.StreamSpecification?.StreamEnabled);

    setSplitPanel({
      header: `Table: ${selectedTable}`,
      content: (
        <Tabs
          tabs={[
            {
              id: "overview",
              label: "Overview & GSIs",
              content: (
                <SpaceBetween size="m">
                  <KeyValuePairs
                    columns={3}
                    items={[
                      { label: "Status", value: <StatusIndicator type="success">{tbl?.TableStatus || "ACTIVE"}</StatusIndicator> },
                      { label: "Items", value: tbl?.ItemCount ?? 0 },
                      { label: "ARN", value: <AwsCopyableValue value={tableArn} copyLabel="Table ARN" /> },
                      { label: "TTL", value: ttlStatus },
                      { label: "PITR", value: pitrStatus },
                      { label: "Streams", value: streamEnabled ? "ENABLED" : "DISABLED" },
                    ]}
                  />
                  <Button
                    loading={busy}
                    onClick={() =>
                      run(streamEnabled ? "Disabled DynamoDB Stream" : "Enabled DynamoDB Stream", () =>
                        awsJson("dynamodb", "DynamoDB_20120810", "UpdateTable", {
                          TableName: selectedTable,
                          StreamSpecification: streamEnabled
                            ? { StreamEnabled: false }
                            : { StreamEnabled: true, StreamViewType: "NEW_AND_OLD_IMAGES" },
                        }, "1.0", activeRegion),
                      )
                    }
                  >
                    {streamEnabled ? "Disable stream" : "Enable stream"}
                  </Button>
                  <Table
                    variant="embedded"
                    items={gsis}
                    columnDefinitions={[
                      { id: "name", header: "GSI name", cell: (g) => g.IndexName },
                      { id: "st", header: "Status", cell: (g) => g.IndexStatus || "ACTIVE" },
                      { id: "keys", header: "Key schema", cell: (g) => (g.KeySchema || []).map((k) => `${k.AttributeName} (${k.KeyType})`).join(", ") },
                    ]}
                    empty={<Box textAlign="center">No global secondary indexes.</Box>}
                  />
                </SpaceBetween>
              ),
            },
            {
              id: "items",
              label: "Items",
              content: (
                <SpaceBetween size="m">
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button variant="primary" loading={busy} onClick={() => scanTable(selectedTable)}>Scan table</Button>
                    <Button loading={busy} onClick={() => run("Queried table", async () => {
                      const vals = queryVals.trim() ? (JSON.parse(queryVals) as Record<string, unknown>) : {};
                      const payload: Record<string, unknown> = { TableName: selectedTable, KeyConditionExpression: queryExpr };
                      if (queryIndex) payload.IndexName = queryIndex;
                      if (Object.keys(vals).length > 0) payload.ExpressionAttributeValues = vals;
                      const res = await awsJson<{ Items?: Array<Record<string, unknown>> }>("dynamodb", "DynamoDB_20120810", "Query", payload, "1.0", activeRegion);
                      setItems(res.Items ?? []);
                    })}>Query</Button>
                  </SpaceBetween>
                  <ColumnLayout columns={3}>
                    <FormField label="KeyConditionExpression"><Input value={queryExpr} onChange={({ detail: d }) => setQueryExpr(d.value)} /></FormField>
                    <FormField label="ExpressionAttributeValues JSON"><Input value={queryVals} onChange={({ detail: d }) => setQueryVals(d.value)} /></FormField>
                    <FormField label="Index (optional)">
                      <Select
                        selectedOption={{ label: queryIndex || "Table (primary)", value: queryIndex }}
                        onChange={({ detail: d }) => setQueryIndex(d.selectedOption.value || "")}
                        options={[
                          { label: "Table (primary)", value: "" },
                          ...gsis.map((g) => ({ label: g.IndexName || "", value: g.IndexName || "" })),
                        ]}
                      />
                    </FormField>
                  </ColumnLayout>
                  <ColumnLayout columns={2}>
                    <FormField label="PutItem JSON"><Textarea rows={3} className="aws-code-editor" value={itemJson} onChange={({ detail: d }) => setItemJson(d.value)} /></FormField>
                    <FormField label="Key JSON (Update / Delete)"><Textarea rows={3} className="aws-code-editor" value={keyJson} onChange={({ detail: d }) => setKeyJson(d.value)} /></FormField>
                  </ColumnLayout>
                  <ColumnLayout columns={3}>
                    <FormField label="UpdateExpression"><Input value={updateExpr} onChange={({ detail: d }) => setUpdateExpr(d.value)} /></FormField>
                    <FormField label="Names JSON"><Input value={updateNames} onChange={({ detail: d }) => setUpdateNames(d.value)} /></FormField>
                    <FormField label="Values JSON"><Input value={updateVals} onChange={({ detail: d }) => setUpdateVals(d.value)} /></FormField>
                  </ColumnLayout>
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button onClick={() => run("Put item", async () => { await awsJson("dynamodb", "DynamoDB_20120810", "PutItem", { TableName: selectedTable, Item: JSON.parse(itemJson) }, "1.0", activeRegion); await doScan(selectedTable); })}>Put item</Button>
                    <Button onClick={() => run("Updated item", async () => {
                      const names = updateNames.trim() ? (JSON.parse(updateNames) as Record<string, string>) : {};
                      const vals = updateVals.trim() ? (JSON.parse(updateVals) as Record<string, unknown>) : {};
                      const payload: Record<string, unknown> = { TableName: selectedTable, Key: JSON.parse(keyJson), UpdateExpression: updateExpr };
                      if (Object.keys(names).length > 0) payload.ExpressionAttributeNames = names;
                      if (Object.keys(vals).length > 0) payload.ExpressionAttributeValues = vals;
                      await awsJson("dynamodb", "DynamoDB_20120810", "UpdateItem", payload, "1.0", activeRegion);
                      await doScan(selectedTable);
                    })}>Update item</Button>
                    <Button onClick={() => run("Deleted item", async () => { await awsJson("dynamodb", "DynamoDB_20120810", "DeleteItem", { TableName: selectedTable, Key: JSON.parse(keyJson) }, "1.0", activeRegion); await doScan(selectedTable); })}>Delete item</Button>
                  </SpaceBetween>
                  <Table
                    variant="embedded"
                    items={items}
                    columnDefinitions={[{ id: "raw", header: "Item JSON", cell: (it) => <pre className="aws-mono" style={{ margin: 0, fontSize: 11 }}>{prettyJson(it)}</pre> }]}
                    empty={<Box textAlign="center">Run Scan or Query to view items.</Box>}
                  />
                </SpaceBetween>
              ),
            },
            {
              id: "ttl",
              label: `TTL & Backups (${backups.length})`,
              content: (
                <SpaceBetween size="m">
                  <SpaceBetween direction="horizontal" size="xs">
                    <Input value={ttlAttr} onChange={({ detail: d }) => setTtlAttr(d.value)} placeholder="ttl" />
                    <Button onClick={() => run("Updated TTL", () => awsJson("dynamodb", "DynamoDB_20120810", "UpdateTimeToLive", { TableName: selectedTable, TimeToLiveSpecification: { Enabled: ttlStatus !== "ENABLED", AttributeName: ttlAttr } }, "1.0", activeRegion))}>
                      {ttlStatus === "ENABLED" ? "Disable TTL" : "Enable TTL"}
                    </Button>
                    <Button onClick={() => run("Toggled PITR", () => awsJson("dynamodb", "DynamoDB_20120810", "UpdateContinuousBackups", { TableName: selectedTable, PointInTimeRecoverySpecification: { PointInTimeRecoveryEnabled: pitrStatus !== "ENABLED" } }, "1.0", activeRegion))}>
                      {pitrStatus === "ENABLED" ? "Disable PITR" : "Enable PITR"}
                    </Button>
                  </SpaceBetween>
                  <SpaceBetween direction="horizontal" size="xs">
                    <Input value={backupName} onChange={({ detail: d }) => setBackupName(d.value)} placeholder="manual-backup" />
                    <Button variant="primary" disabled={!backupName.trim()} onClick={() => run("Created backup", async () => { await awsJson("dynamodb", "DynamoDB_20120810", "CreateBackup", { TableName: selectedTable, BackupName: backupName.trim() }, "1.0", activeRegion); setBackupName(""); })}>
                      Create backup
                    </Button>
                  </SpaceBetween>
                  <Table
                    variant="embedded"
                    items={backups}
                    columnDefinitions={[
                      { id: "name", header: "Backup name", cell: (b) => b.BackupName || "—" },
                      { id: "st", header: "Status", cell: (b) => b.BackupStatus || "AVAILABLE" },
                      { id: "act", header: "Action", cell: (b) => b.BackupArn && <Button variant="inline-link" onClick={() => run("Deleted backup", () => awsJson("dynamodb", "DynamoDB_20120810", "DeleteBackup", { BackupArn: b.BackupArn }, "1.0", activeRegion))}>Delete</Button> },
                    ]}
                    empty={<Box textAlign="center">No backups for this table.</Box>}
                  />
                </SpaceBetween>
              ),
            },
            {
              id: "tags",
              label: `Tags (${tags.length})`,
              content: (
                <SpaceBetween size="m">
                  <ColumnLayout columns={3}>
                    <FormField label="Key"><Input value={tagKey} onChange={({ detail: d }) => setTagKey(d.value)} /></FormField>
                    <FormField label="Value"><Input value={tagVal} onChange={({ detail: d }) => setTagVal(d.value)} /></FormField>
                    <FormField label="Action">
                      <Button disabled={!tagKey.trim() || !tableArn} onClick={() => run("Tagged table", async () => { await awsJson("dynamodb", "DynamoDB_20120810", "TagResource", { ResourceArn: tableArn, Tags: [{ Key: tagKey.trim(), Value: tagVal }] }, "1.0", activeRegion); setTagKey(""); setTagVal(""); })}>
                        Add tag
                      </Button>
                    </FormField>
                  </ColumnLayout>
                  <Table
                    variant="embedded"
                    items={tags}
                    columnDefinitions={[
                      { id: "k", header: "Key", cell: (t) => <span className="aws-mono">{t.Key}</span> },
                      { id: "v", header: "Value", cell: (t) => t.Value },
                      { id: "rm", header: "Action", cell: (t) => <Button variant="inline-link" onClick={() => run("Removed tag", () => awsJson("dynamodb", "DynamoDB_20120810", "UntagResource", { ResourceArn: tableArn, TagKeys: [t.Key] }, "1.0", activeRegion))}>Remove</Button> },
                    ]}
                    empty={<Box textAlign="center">No tags.</Box>}
                  />
                </SpaceBetween>
              ),
            },
          ]}
        />
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, selectedTable, tables, detailQ.data, items, itemJson, keyJson, updateExpr, updateNames, updateVals, queryExpr, queryVals, queryIndex, ttlAttr, backupName, tagKey, tagVal, busy, activeRegion]);

  if (view === "backups") {
    return (
      <SpaceBetween size="l">
        <Table
          {...backupsCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={backupsCol.headerCounter}
              info={<AwsInfoLink service="dynamodb" view="backups" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh backups" onClick={() => backupsQ.refetch()} />
                  <ButtonDropdown
                    disabled={backupsCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") setDeleteBackupsModal([...backupsCol.selectedItems]);
                    }}
                    items={[{ id: "delete", text: backupsCol.selectedItems.length > 1 ? `Delete backups (${backupsCol.selectedItems.length})` : "Delete" }]}
                  >
                    Actions
                  </ButtonDropdown>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="dynamodb" size="md" /><span>Backups</span></span>
            </Header>
          }
        />

        <AwsConfirmDeleteModal
          visible={deleteBackupsModal !== null}
          title={`Delete backup${(deleteBackupsModal?.length ?? 0) === 1 ? "" : "s"}`}
          resourceType="backup"
          resourceNames={(deleteBackupsModal ?? []).map((b) => b.BackupName || b.BackupArn || "")}
          confirmWord="delete"
          loading={busy}
          onDismiss={() => setDeleteBackupsModal(null)}
          onConfirm={() => {
            const list = deleteBackupsModal ?? [];
            if (list.length === 0) return;
            void run(`Deleted ${list.length} backup(s)`, async () => {
              for (const b of list) {
                if (b.BackupArn) {
                  await awsJson("dynamodb", "DynamoDB_20120810", "DeleteBackup", { BackupArn: b.BackupArn }, "1.0", activeRegion);
                }
              }
              backupsCol.setSelectedItems([]);
              setDeleteBackupsModal(null);
            });
          }}
        />
      </SpaceBetween>
    );
  }

  if (createOpen) {
    const handleCreateTable = () =>
      void run("Created table", async () => {
        const attrDefs = [{ AttributeName: pkName.trim(), AttributeType: pkType }];
        const keySchema = [{ AttributeName: pkName.trim(), KeyType: "HASH" }];
        if (skName.trim()) {
          attrDefs.push({ AttributeName: skName.trim(), AttributeType: "S" });
          keySchema.push({ AttributeName: skName.trim(), KeyType: "RANGE" });
        }
        const payload: Record<string, unknown> = {
          TableName: tblName.trim(),
          BillingMode: "PAY_PER_REQUEST",
          AttributeDefinitions: attrDefs,
          KeySchema: keySchema,
        };
        if (gsiName.trim() && gsiPk.trim()) {
          if (!attrDefs.some((a) => a.AttributeName === gsiPk.trim())) {
            attrDefs.push({ AttributeName: gsiPk.trim(), AttributeType: "S" });
          }
          payload.GlobalSecondaryIndexes = [{
            IndexName: gsiName.trim(),
            KeySchema: [{ AttributeName: gsiPk.trim(), KeyType: "HASH" }],
            Projection: { ProjectionType: "ALL" },
          }];
        }
        await awsJson("dynamodb", "DynamoDB_20120810", "CreateTable", payload, "1.0", activeRegion);
        setCreateOpen(false);
      });
    return (
      <AwsCreatePage
        title="Create table"
        description="DynamoDB is a schemaless database that requires only a table name and a primary key."
        service="dynamodb"
        view="tables"
        iconId="dynamodb"
        submitLabel="Create table"
        loading={busy}
        submitDisabled={!tblName.trim() || !pkName.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={handleCreateTable}
        summary={
          <Container header={<Header variant="h2">Table summary</Header>}>
            <KeyValuePairs
              items={[
                { label: "Table name", value: tblName.trim() || "—" },
                { label: "Partition key", value: `${pkName || "—"} (${pkType})` },
                { label: "Sort key", value: skName.trim() || "None" },
                { label: "Capacity mode", value: "On-demand (PAY_PER_REQUEST)" },
                { label: "GSI", value: gsiName.trim() || "None" },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Table details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Table name" description="3 to 255 characters.">
              <Input value={tblName} onChange={({ detail }) => setTblName(detail.value)} placeholder="orders" />
            </FormField>
            <ColumnLayout columns={2}>
              <FormField label="Partition key">
                <Input value={pkName} onChange={({ detail }) => setPkName(detail.value)} />
              </FormField>
              <FormField label="Type">
                <Select
                  selectedOption={{ value: pkType, label: pkType === "N" ? "Number (N)" : "String (S)" }}
                  onChange={({ detail }) => setPkType(detail.selectedOption.value || "S")}
                  options={[{ value: "S", label: "String (S)" }, { value: "N", label: "Number (N)" }]}
                />
              </FormField>
            </ColumnLayout>
            <FormField label="Sort key - optional">
              <Input value={skName} onChange={({ detail }) => setSkName(detail.value)} placeholder="sk" />
            </FormField>
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2">Table settings</Header>}>
          <SpaceBetween size="m">
            <FormField label="Capacity mode">
              <Tiles
                value="PAY_PER_REQUEST"
                onChange={() => {}}
                columns={2}
                items={[
                  { value: "PAY_PER_REQUEST", label: "On-demand", description: "Pay per request with instant scaling." },
                  { value: "PROVISIONED", label: "Provisioned (preview)", description: "Managed via AWS defaults in Arena.", disabled: true },
                ]}
              />
            </FormField>
            <ExpandableSection headerText="Global secondary index (optional)" defaultExpanded={Boolean(gsiName)}>
              <ColumnLayout columns={2}>
                <FormField label="GSI name">
                  <Input value={gsiName} onChange={({ detail }) => setGsiName(detail.value)} placeholder="gsi1" />
                </FormField>
                <FormField label="GSI partition key">
                  <Input value={gsiPk} onChange={({ detail }) => setGsiPk(detail.value)} placeholder="status" />
                </FormField>
              </ColumnLayout>
            </ExpandableSection>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {view === "dashboard" && (
        <>
          <Header variant="h1" info={<AwsInfoLink service="dynamodb" view="dashboard" />}>
            <span className="aws-page-title-wrap"><ServiceIcon id="dynamodb" size="md" /><span>DynamoDB Dashboard</span></span>
          </Header>
          <Container>
            <ColumnLayout columns={2}>
              <div><Box variant="awsui-key-label">Tables</Box><Link fontSize="heading-xl" onFollow={() => navigate("dynamodb", "tables")}>{tables.length}</Link></div>
              <div><Button variant="primary" onClick={() => navigate("dynamodb", "explore")}>Explore items</Button></div>
            </ColumnLayout>
          </Container>
        </>
      )}

      {view === "explore" ? (
        <SpaceBetween size="l">
          <Header variant="h1" info={<AwsInfoLink service="dynamodb" view="explore" />}>Explore items</Header>
          <Container>
            <SpaceBetween size="m">
              <FormField label="Table">
                <Select
                  selectedOption={exploreTable ? { value: exploreTable, label: exploreTable } : null}
                  onChange={({ detail }) => setExploreTable(detail.selectedOption.value || "")}
                  options={tables.map((t) => ({ value: t, label: t }))}
                  placeholder="Select table"
                />
              </FormField>
              <Tabs
                tabs={[
                  {
                    id: "scan",
                    label: "Scan",
                    content: (
                      <SpaceBetween size="s">
                        <Box color="text-body-secondary">Scan returns all items in the table.</Box>
                        <Button variant="primary" disabled={!exploreTable} loading={busy} onClick={() => scanTable(exploreTable)}>
                          Run scan
                        </Button>
                      </SpaceBetween>
                    ),
                  },
                  {
                    id: "query",
                    label: "Query",
                    content: (
                      <SpaceBetween size="s">
                        <ColumnLayout columns={2}>
                          <FormField label="KeyConditionExpression"><Input value={queryExpr} onChange={({ detail: d }) => setQueryExpr(d.value)} /></FormField>
                          <FormField label="ExpressionAttributeValues JSON"><Input value={queryVals} onChange={({ detail: d }) => setQueryVals(d.value)} /></FormField>
                        </ColumnLayout>
                        <Button
                          variant="primary"
                          disabled={!exploreTable}
                          loading={busy}
                          onClick={() =>
                            run("Queried table", async () => {
                              const vals = queryVals.trim() ? (JSON.parse(queryVals) as Record<string, unknown>) : {};
                              const payload: Record<string, unknown> = { TableName: exploreTable, KeyConditionExpression: queryExpr };
                              if (Object.keys(vals).length > 0) payload.ExpressionAttributeValues = vals;
                              const res = await awsJson<{ Items?: Array<Record<string, unknown>> }>("dynamodb", "DynamoDB_20120810", "Query", payload, "1.0", activeRegion);
                              setItems(res.Items ?? []);
                            })
                          }
                        >
                          Run query
                        </Button>
                      </SpaceBetween>
                    ),
                  },
                ]}
              />
              <FormField label="PutItem JSON (DynamoDB AttributeValue format)">
                <Textarea rows={4} className="aws-code-editor" value={itemJson} onChange={({ detail }) => setItemJson(detail.value)} />
              </FormField>
              <Button disabled={!exploreTable} loading={busy} onClick={() => run("Put item", async () => { await awsJson("dynamodb", "DynamoDB_20120810", "PutItem", { TableName: exploreTable, Item: JSON.parse(itemJson) }, "1.0", activeRegion); await doScan(exploreTable); })}>
                Put item
              </Button>
              <Table
                variant="embedded"
                items={items}
                columnDefinitions={[{ id: "raw", header: "Item JSON", cell: (it) => <pre className="aws-mono" style={{ margin: 0, fontSize: 12 }}>{prettyJson(it)}</pre> }]}
                empty={<Box textAlign="center">Run a Scan or Query to inspect items.</Box>}
              />
            </SpaceBetween>
          </Container>
        </SpaceBetween>
      ) : (
        <Table
          {...tblCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={tblCol.headerCounter}
              info={<AwsInfoLink service="dynamodb" view="tables" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh tables" onClick={() => q.refetch()} />
                  <ButtonDropdown
                    disabled={tblCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "explore" && selectedTable) {
                        setExploreTable(selectedTable);
                        navigate("dynamodb", "explore");
                      } else if (detail.id === "delete") {
                        setDeleteTablesModal(tblCol.selectedItems.map((t) => t.name));
                      }
                    }}
                    items={[
                      { id: "explore", text: "Explore items", disabled: !selectedTable },
                      { id: "delete", text: tblCol.selectedItems.length > 1 ? `Delete tables (${tblCol.selectedItems.length})` : "Delete" },
                    ]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => { setTblName(""); setSkName(""); setGsiName(""); setGsiPk(""); setCreateOpen(true); }}>Create table</Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="dynamodb" size="md" /><span>Tables</span></span>
            </Header>
          }
        />
      )}

      <AwsConfirmDeleteModal
        visible={deleteTablesModal !== null}
        title={`Delete table${(deleteTablesModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="table"
        resourceNames={deleteTablesModal ?? []}
        confirmWord={(deleteTablesModal?.length ?? 0) === 1 ? deleteTablesModal![0] : "delete"}
        loading={busy}
        onDismiss={() => setDeleteTablesModal(null)}
        onConfirm={() => {
          const names = deleteTablesModal ?? [];
          if (names.length === 0) return;
          void run(`Deleted ${names.length} table(s)`, async () => {
            for (const name of names) {
              await awsJson("dynamodb", "DynamoDB_20120810", "DeleteTable", { TableName: name }, "1.0", activeRegion);
            }
            tblCol.setSelectedItems([]);
            setDeleteTablesModal(null);
          });
        }}
      />
    </SpaceBetween>
  );
}
