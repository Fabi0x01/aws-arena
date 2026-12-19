import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import {
  createLambdaFunction,
  deleteLambdaFunction,
  fetchLambdaFunctions,
  invokeLambdaFunction,
  type LambdaFunction,
} from "../api";
import { isOperationVerified, type CapabilityManifest } from "../capabilities";

const DEFAULT_CODE: Record<string, string> = {
  "python3.12": "def handler(event, context):\n    return {'statusCode': 200, 'body': 'hello from python'}\n",
  "nodejs22.x": "export const handler = async (event) => ({ statusCode: 200, body: 'hello from node' });\n",
  "provided.al2023": "#!/bin/sh\necho '{\"ok\":true}'\n",
};

export function LambdaPage({ manifest }: { manifest: CapabilityManifest }) {
  const qc = useQueryClient();
  const canCreate = isOperationVerified(manifest, "lambda", "CreateFunction");
  const canInvoke = isOperationVerified(manifest, "lambda", "Invoke");
  const canDelete = isOperationVerified(manifest, "lambda", "DeleteFunction");

  const q = useQuery({ queryKey: ["lambda"], queryFn: fetchLambdaFunctions });

  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("");
  const [runtime, setRuntime] = useState({ label: "Python 3.12", value: "python3.12" });
  const [handler, setHandler] = useState("index.handler");
  const [role, setRole] = useState("arn:aws:iam::111111111111:role/ArenaAdmin");
  const [codeText, setCodeText] = useState(DEFAULT_CODE["python3.12"]);
  const [subnetIds, setSubnetIds] = useState("");
  const [sgIds, setSgIds] = useState("");
  const [createErr, setCreateErr] = useState("");

  const [selectedFn, setSelectedFn] = useState<LambdaFunction | null>(null);
  const [invPayload, setInvPayload] = useState('{"hello":"arena"}');
  const [invOutput, setInvOutput] = useState("");
  const [invErr, setInvErr] = useState("");

  const createM = useMutation({
    mutationFn: () =>
      createLambdaFunction({
        function_name: name.trim(),
        runtime: runtime.value,
        handler: handler.trim(),
        role: role.trim(),
        code_text: codeText,
        subnet_ids: subnetIds.split(",").map((s) => s.trim()).filter(Boolean),
        security_group_ids: sgIds.split(",").map((s) => s.trim()).filter(Boolean),
      }),
    onSuccess: () => {
      setCreateErr("");
      setCreateOpen(false);
      setName("");
      qc.invalidateQueries({ queryKey: ["lambda"] });
    },
    onError: (e) => {
      setCreateErr(e instanceof Error ? e.message : "Failed to create function");
    },
  });

  const invokeM = useMutation({
    mutationFn: (fnName: string) => invokeLambdaFunction(fnName, invPayload),
    onSuccess: (data) => {
      setInvErr("");
      setInvOutput(`HTTP ${data.status_code}\n${data.payload}`);
    },
    onError: (e) => {
      setInvErr(e instanceof Error ? e.message : "Invocation failed");
    },
  });

  const deleteM = useMutation({
    mutationFn: (fnName: string) => deleteLambdaFunction(fnName),
    onSuccess: () => {
      setSelectedFn(null);
      qc.invalidateQueries({ queryKey: ["lambda"] });
    },
  });

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Go-authoritative multi-language Lambda functions running inside isolated RIE containers"
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button onClick={() => q.refetch()}>Refresh</Button>
            {canCreate && (
              <Button variant="primary" onClick={() => { setCreateErr(""); setCreateOpen(true); }}>
                Create function
              </Button>
            )}
          </SpaceBetween>
        }
      >
        AWS Lambda
      </Header>

      {q.isError && (
        <Alert
          type="error"
          action={<Button onClick={() => q.refetch()}>Retry</Button>}
        >
          {q.error instanceof Error ? q.error.message : "Failed to load Lambda functions"}
        </Alert>
      )}

      <Table
        header={<Header variant="h2">Functions ({q.data?.functions.length ?? 0})</Header>}
        loading={q.isLoading}
        items={q.data?.functions ?? []}
        empty={<Box textAlign="center">No Lambda functions yet</Box>}
        columnDefinitions={[
          { id: "name", header: "Function name", cell: (f) => f.FunctionName },
          { id: "rt", header: "Runtime", cell: (f) => f.Runtime },
          { id: "handler", header: "Handler", cell: (f) => f.Handler },
          {
            id: "vpc",
            header: "VPC",
            cell: (f) =>
              f.VpcConfig?.SubnetIds?.length ? (
                <Badge color="blue">{f.VpcConfig.SubnetIds.join(", ")}</Badge>
              ) : (
                <Badge color="grey">None</Badge>
              ),
          },
          { id: "mod", header: "Last modified", cell: (f) => f.LastModified },
          {
            id: "act",
            header: "Actions",
            cell: (f) => (
              <SpaceBetween direction="horizontal" size="xs">
                {canInvoke && <Button onClick={() => { setSelectedFn(f); setInvOutput(""); setInvErr(""); }}>Test invoke</Button>}
                {canDelete && <Button onClick={() => deleteM.mutate(f.FunctionName)}>Delete</Button>}
              </SpaceBetween>
            ),
          },
        ]}
      />

      {selectedFn && (
        <Container
          header={
            <Header
              variant="h2"
              actions={<Button onClick={() => setSelectedFn(null)}>Close</Button>}
            >
              Test invoke: {selectedFn.FunctionName}
            </Header>
          }
        >
          <SpaceBetween size="m">
            {invErr && <Alert type="error">{invErr}</Alert>}
            <FormField label="Event JSON payload">
              <Textarea value={invPayload} onChange={({ detail }) => setInvPayload(detail.value)} rows={4} />
            </FormField>
            <Button variant="primary" loading={invokeM.isPending} onClick={() => invokeM.mutate(selectedFn.FunctionName)}>
              Invoke
            </Button>
            {invOutput && (
              <Box variant="code">
                <pre style={{ margin: 0, whiteSpace: "pre-wrap" }}>{invOutput}</pre>
              </Box>
            )}
          </SpaceBetween>
        </Container>
      )}

      <Table
        header={<Header variant="h2">Event source mappings ({q.data?.event_sources.length ?? 0})</Header>}
        items={q.data?.event_sources ?? []}
        empty={<Box textAlign="center">No event source mappings</Box>}
        columnDefinitions={[
          { id: "uuid", header: "UUID", cell: (e) => e.UUID },
          { id: "src", header: "Event source ARN", cell: (e) => e.EventSourceArn },
          { id: "fn", header: "Function", cell: (e) => e.FunctionName || e.FunctionArn },
          { id: "bs", header: "Batch size", cell: (e) => e.BatchSize },
          { id: "st", header: "State", cell: (e) => <Badge color={e.State === "Enabled" ? "green" : "grey"}>{e.State}</Badge> },
        ]}
      />

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create Lambda function"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCreateOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={createM.isPending} onClick={() => createM.mutate()}>
                Create
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          {createErr && <Alert type="error">{createErr}</Alert>}
          <FormField label="Function name">
            <Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="my-handler" />
          </FormField>
          <FormField label="Runtime">
            <Select
              selectedOption={runtime}
              options={[
                { label: "Python 3.12", value: "python3.12" },
                { label: "Node.js 22", value: "nodejs22.x" },
                { label: "Custom (provided.al2023)", value: "provided.al2023" },
              ]}
              onChange={({ detail }) => {
                const v = detail.selectedOption.value || "python3.12";
                setRuntime({ label: detail.selectedOption.label || v, value: v });
                setCodeText(DEFAULT_CODE[v] || DEFAULT_CODE["python3.12"]);
              }}
            />
          </FormField>
          <FormField label="Handler">
            <Input value={handler} onChange={({ detail }) => setHandler(detail.value)} />
          </FormField>
          <FormField label="Execution role ARN">
            <Input value={role} onChange={({ detail }) => setRole(detail.value)} />
          </FormField>
          <FormField label="Inline source code">
            <Textarea value={codeText} onChange={({ detail }) => setCodeText(detail.value)} rows={6} />
          </FormField>
          <FormField label="VPC Subnet IDs (optional, comma-separated)">
            <Input value={subnetIds} onChange={({ detail }) => setSubnetIds(detail.value)} placeholder="subnet-..." />
          </FormField>
          <FormField label="VPC Security Group IDs (optional, comma-separated)">
            <Input value={sgIds} onChange={({ detail }) => setSgIds(detail.value)} placeholder="sg-..." />
          </FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
