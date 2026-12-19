import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import { fetchDataOverview } from "../api";
import { awsJson, prettyJson } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

export function DynamoDBPage() {
  const { route, navigate, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view || "tables";
  const q = useQuery({ queryKey: ["data", activeRegion], queryFn: () => fetchDataOverview(activeRegion) });
  const tables = q.data?.tables ?? [];
  const tblCol = useResourceCollection({
    items: tables.map((name) => ({ name })),
    filterText: (t) => t.name,
  });

  const [selectedTable, setSelectedTable] = useState<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [tblName, setTblName] = useState("");
  const [pkName, setPkName] = useState("pk");
  const [pkType, setPkType] = useState("S");

  // Explore items state
  const [exploreTable, setExploreTable] = useState("");
  const [items, setItems] = useState<Array<Record<string, unknown>>>([]);
  const [itemJson, setItemJson] = useState('{"pk":{"S":"item-1"},"data":{"S":"hello"}}');
  const [busy, setBusy] = useState(false);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      qc.invalidateQueries({ queryKey: ["data"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const scanTable = async (name: string) => {
    setBusy(true);
    try {
      const res = await awsJson<{ Items?: Array<Record<string, unknown>> }>(
        "dynamodb",
        "DynamoDB_20120810",
        "Scan",
        { TableName: name },
        "1.0",
        activeRegion,
      );
      setItems(res.Items ?? []);
      notifySuccess(`Scanned ${res.Items?.length ?? 0} item(s) from ${name}`);
    } catch (e) {
      notifyError("Scan failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <SpaceBetween size="l">
      {view === "dashboard" && (
        <>
          <Header variant="h1">DynamoDB Dashboard</Header>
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
          <Header variant="h1">Explore items</Header>
          <Container>
            <SpaceBetween size="m">
              <SpaceBetween direction="horizontal" size="xs">
                <Select
                  selectedOption={exploreTable ? { value: exploreTable, label: exploreTable } : null}
                  onChange={({ detail }) => setExploreTable(detail.selectedOption.value || "")}
                  options={tables.map((t) => ({ value: t, label: t }))}
                  placeholder="Select table"
                />
                <Button variant="primary" disabled={!exploreTable} loading={busy} onClick={() => scanTable(exploreTable)}>
                  Scan table
                </Button>
              </SpaceBetween>
              <FormField label="PutItem JSON (DynamoDB AttributeValue format)">
                <Textarea rows={4} className="aws-code-editor" value={itemJson} onChange={({ detail }) => setItemJson(detail.value)} />
              </FormField>
              <Button
                disabled={!exploreTable}
                loading={busy}
                onClick={() =>
                  run("Put item", async () => {
                    const parsed = JSON.parse(itemJson);
                    await awsJson("dynamodb", "DynamoDB_20120810", "PutItem", { TableName: exploreTable, Item: parsed }, "1.0", activeRegion);
                    await scanTable(exploreTable);
                  })
                }
              >
                Create item (PutItem)
              </Button>
            </SpaceBetween>
          </Container>
          <Table
            header={<Header variant="h2" counter={`(${items.length})`}>Items</Header>}
            items={items}
            columnDefinitions={[
              { id: "json", header: "Item JSON", cell: (it) => <pre className="aws-mono" style={{ margin: 0, fontSize: 11 }}>{prettyJson(it)}</pre> },
            ]}
            empty={<Box textAlign="center">Select a table and click Scan table.</Box>}
          />
        </SpaceBetween>
      ) : (
        <Table
          loading={q.isLoading}
          selectionType="single"
          selectedItems={tables.filter((t) => t === selectedTable).map((name) => ({ name }))}
          onSelectionChange={({ detail }) => setSelectedTable(detail.selectedItems[0]?.name || null)}
          trackBy="name"
          header={
            <Header
              variant="h1"
              counter={`(${tblCol.filteredItems.length}/${tables.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => q.refetch()} />
                  <Button disabled={!selectedTable} onClick={() => selectedTable && run("Deleted table", () => awsJson("dynamodb", "DynamoDB_20120810", "DeleteTable", { TableName: selectedTable }, "1.0", activeRegion))}>
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => { setTblName(""); setCreateOpen(true); }}>Create table</Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="dynamodb" size="md" /><span>Tables</span></span>
            </Header>
          }
          filter={tblCol.filterControl("Filter tables")}
          pagination={tblCol.paginationControl()}
          preferences={tblCol.preferencesControl()}
          items={tblCol.pageItems}
          columnDefinitions={[
            {
              id: "name",
              header: "Table name",
              cell: (t) => (
                <ResourceLabel type="table">
                  <Link
                    onFollow={() => {
                      setExploreTable(t.name);
                      navigate("dynamodb", "explore");
                    }}
                  >
                    {t.name}
                  </Link>
                </ResourceLabel>
              ),
            },
          ]}
          empty={<Box textAlign="center">No DynamoDB tables yet.</Box>}
        />
      )}

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create DynamoDB table"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCreateOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  run("Created table", async () => {
                    await awsJson(
                      "dynamodb",
                      "DynamoDB_20120810",
                      "CreateTable",
                      {
                        TableName: tblName.trim(),
                        AttributeDefinitions: [{ AttributeName: pkName.trim(), AttributeType: pkType }],
                        KeySchema: [{ AttributeName: pkName.trim(), KeyType: "HASH" }],
                        BillingMode: "PAY_PER_REQUEST",
                      },
                      "1.0",
                      activeRegion,
                    );
                    setCreateOpen(false);
                  })
                }
              >
                Create table
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Table name"><Input value={tblName} onChange={({ detail }) => setTblName(detail.value)} placeholder="orders" /></FormField>
          <ColumnLayout columns={2}>
            <FormField label="Partition key"><Input value={pkName} onChange={({ detail }) => setPkName(detail.value)} /></FormField>
            <FormField label="Type"><Select selectedOption={{ value: pkType, label: pkType }} onChange={({ detail }) => setPkType(detail.selectedOption.value || "S")} options={[{ value: "S", label: "String (S)" }, { value: "N", label: "Number (N)" }]} /></FormField>
          </ColumnLayout>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
