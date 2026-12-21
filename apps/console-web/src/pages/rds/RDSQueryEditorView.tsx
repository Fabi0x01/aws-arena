import { useState } from "react";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import { awsRest } from "../../awsClient";
import { AccessDeniedAlert } from "../../components/AccessDeniedAlert";
import { useConsole, useFlash } from "../../context/ConsoleContext";

interface ExecuteResp {
  columnMetadata?: Array<{ name?: string; label?: string }>;
  records?: Array<Array<{ stringValue?: string; longValue?: number; doubleValue?: number; booleanValue?: boolean; isNull?: boolean }>>;
  numberOfRecordsUpdated?: number;
}

export function RDSQueryEditorView({ defaultResourceArn = "" }: { defaultResourceArn?: string }) {
  const { activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const [resourceArn, setResourceArn] = useState(defaultResourceArn);
  const [database, setDatabase] = useState("appdb");
  const [sql, setSql] = useState("SELECT 1 AS ok;");
  const [txId, setTxId] = useState<string | null>(null);
  const [result, setResult] = useState<ExecuteResp | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const runSQL = async () => {
    if (!resourceArn.trim() || !sql.trim()) return;
    setBusy(true);
    setErr(null);
    try {
      const payload: Record<string, unknown> = {
        resourceArn: resourceArn.trim(),
        database: database.trim() || undefined,
        sql,
      };
      if (txId) payload.transactionId = txId;
      const res = await awsRest<ExecuteResp>("rds-data", "ExecuteStatement", "POST", "/Execute", {
        region: activeRegion,
        body: payload,
        parseJson: true,
      });
      setResult(res);
      notifySuccess("Statement executed");
    } catch (e) {
      setErr(errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const beginTx = async () => {
    if (!resourceArn.trim()) return;
    try {
      const res = await awsRest<{ transactionId?: string }>("rds-data", "BeginTransaction", "POST", "/BeginTransaction", {
        region: activeRegion,
        body: { resourceArn: resourceArn.trim(), database: database.trim() || undefined },
        parseJson: true,
      });
      setTxId(res.transactionId || null);
      notifySuccess(`Transaction started: ${res.transactionId}`);
    } catch (e) {
      notifyError("BeginTransaction failed", errMsg(e));
    }
  };

  const finishTx = async (op: "CommitTransaction" | "RollbackTransaction", path: string) => {
    if (!txId) return;
    try {
      await awsRest("rds-data", op, "POST", path, { region: activeRegion, body: { transactionId: txId }, parseJson: true });
      notifySuccess(op === "CommitTransaction" ? "Transaction committed" : "Transaction rolled back");
      setTxId(null);
    } catch (e) {
      notifyError(`${op} failed`, errMsg(e));
    }
  };

  const columns = (result?.columnMetadata ?? []).map((c, idx) => ({
    id: `col-${idx}`,
    header: c.label || c.name || `col_${idx}`,
    cell: (row: Array<{ stringValue?: string; longValue?: number; doubleValue?: number; booleanValue?: boolean; isNull?: boolean }>) => {
      const cell = row[idx];
      if (!cell || cell.isNull) return "NULL";
      if (cell.stringValue !== undefined) return cell.stringValue;
      if (cell.longValue !== undefined) return String(cell.longValue);
      if (cell.doubleValue !== undefined) return String(cell.doubleValue);
      if (cell.booleanValue !== undefined) return String(cell.booleanValue);
      return "";
    },
  }));

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Execute SQL directly against Go-managed RDS containers or embedded SQLite fallback via RDS Data API (rds-data)."
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            {!txId ? (
              <Button disabled={!resourceArn.trim()} onClick={beginTx}>Begin transaction</Button>
            ) : (
              <>
                <StatusIndicator type="in-progress">TX: {txId}</StatusIndicator>
                <Button onClick={() => finishTx("RollbackTransaction", "/RollbackTransaction")}>Rollback</Button>
                <Button onClick={() => finishTx("CommitTransaction", "/CommitTransaction")}>Commit</Button>
              </>
            )}
            <Button variant="primary" loading={busy} disabled={!resourceArn.trim()} onClick={runSQL}>Run SQL</Button>
          </SpaceBetween>
        }
      >
        RDS Query Editor (Data API)
      </Header>
      {err && <AccessDeniedAlert error={new Error(err)} title="SQL execution failed" />}
      <Container header={<Header variant="h2">Statement</Header>}>
        <SpaceBetween size="m">
          <FormField label="DB Instance or Cluster ARN">
            <Input value={resourceArn} onChange={({ detail }) => setResourceArn(detail.value)} placeholder="arn:aws:rds:us-east-1:111111111111:db:my-db" />
          </FormField>
          <FormField label="Database name">
            <Input value={database} onChange={({ detail }) => setDatabase(detail.value)} placeholder="appdb" />
          </FormField>
          <FormField label="SQL">
            <Textarea rows={6} value={sql} onChange={({ detail }) => setSql(detail.value)} />
          </FormField>
        </SpaceBetween>
      </Container>
      {result && (
        <Container header={<Header variant="h2">Results</Header>}>
          {columns.length > 0 ? (
            <Table items={result.records ?? []} columnDefinitions={columns} empty={<Box>0 rows returned.</Box>} />
          ) : (
            <StatusIndicator type="success">
              Updated {result.numberOfRecordsUpdated ?? 0} row(s).
            </StatusIndicator>
          )}
        </Container>
      )}
    </SpaceBetween>
  );
}
