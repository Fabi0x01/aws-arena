import { useState } from "react";
import Alert from "@cloudscape-design/components/alert";
import Container from "@cloudscape-design/components/container";
import ExpandableSection from "@cloudscape-design/components/expandable-section";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import RadioGroup from "@cloudscape-design/components/radio-group";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Textarea from "@cloudscape-design/components/textarea";
import Tiles from "@cloudscape-design/components/tiles";
import { AwsCreatePage } from "../../components/aws";

const STARTER_PY = `def handler(event, context):\n    return {"statusCode": 200, "body": f"Hello {event.get('name', 'AWS Arena')}!"}\n`;
const STARTER_JS = `export const handler = async (event) => {\n  return { statusCode: 200, body: "Hello from Node.js!" };\n};\n`;

const BLUEPRINTS = [
  {
    id: "hello-world-python",
    label: "hello-world-python",
    description: "A starter AWS Lambda function in Python 3.12.",
    runtime: "python3.12",
    handler: "index.handler",
    code: STARTER_PY,
  },
  {
    id: "api-gateway-proxy-node",
    label: "api-gateway-proxy-node",
    description: "HTTP API / REST API proxy response handler in Node.js 22.x.",
    runtime: "nodejs22.x",
    handler: "index.handler",
    code: `export const handler = async (event) => {\n  return {\n    statusCode: 200,\n    headers: { "Content-Type": "application/json" },\n    body: JSON.stringify({ path: event.path || "/", ok: true }),\n  };\n};\n`,
  },
  {
    id: "s3-get-object-python",
    label: "s3-get-object-python",
    description: "Processes S3 ObjectCreated events.",
    runtime: "python3.12",
    handler: "index.handler",
    code: `import urllib.parse\n\ndef handler(event, context):\n    record = event["Records"][0]\n    bucket = record["s3"]["bucket"]["name"]\n    key = urllib.parse.unquote_plus(record["s3"]["object"]["key"])\n    return {"bucket": bucket, "key": key}\n`,
  },
  {
    id: "sqs-batch-python",
    label: "sqs-batch-python",
    description: "Processes SQS message batches safely.",
    runtime: "python3.12",
    handler: "index.handler",
    code: `def handler(event, context):\n    records = event.get("Records", [])\n    for rec in records:\n        print("Processing message:", rec.get("messageId"))\n    return {"processed": len(records)}\n`,
  },
];

export interface LambdaCreateFunctionViewProps {
  roles: Array<{ arn: string; name: string }>;
  iamError?: boolean;
  defaultRoleArn?: string;
  busy?: boolean;
  onCancel: () => void;
  onSubmit: (payload: {
    function_name: string;
    runtime: string;
    handler: string;
    role: string;
    code_text: string;
  }) => void;
}

export function LambdaCreateFunctionView({
  roles,
  iamError = false,
  defaultRoleArn = "",
  busy = false,
  onCancel,
  onSubmit,
}: LambdaCreateFunctionViewProps) {
  const [authorMode, setAuthorMode] = useState("scratch");
  const [blueprintId, setBlueprintId] = useState(BLUEPRINTS[0].id);
  const [fnName, setFnName] = useState("");
  const [fnRuntime, setFnRuntime] = useState("python3.12");
  const [arch, setArch] = useState("x86_64");
  const [fnHandler, setFnHandler] = useState("index.handler");
  const [fnRole, setFnRole] = useState(defaultRoleArn || roles[0]?.arn || "");
  const [fnCode, setFnCode] = useState(STARTER_PY);
  const [description, setDescription] = useState("");

  const handleSelectBlueprint = (id: string) => {
    setBlueprintId(id);
    const bp = BLUEPRINTS.find((b) => b.id === id);
    if (bp) {
      setFnRuntime(bp.runtime);
      setFnHandler(bp.handler);
      setFnCode(bp.code);
    }
  };

  const selectedRoleLabel = roles.find((r) => r.arn === fnRole)?.name || fnRole || "Not selected";

  return (
    <AwsCreatePage
      title="Create function"
      iconId="lambda"
      service="lambda"
      view="functions"
      description="Create a Lambda function from scratch, a starter blueprint, or a container image configuration."
      submitLabel="Create function"
      loading={busy}
      submitDisabled={!fnName.trim() || !fnRole.trim()}
      onCancel={onCancel}
      onSubmit={() =>
        onSubmit({
          function_name: fnName.trim(),
          runtime: fnRuntime,
          handler: fnHandler.trim() || "index.handler",
          role: fnRole.trim(),
          code_text: fnCode,
        })
      }
      summary={
        <Container header={<Header variant="h2">Summary</Header>}>
          <KeyValuePairs
            columns={1}
            items={[
              { label: "Creation mode", value: authorMode === "scratch" ? "Author from scratch" : authorMode === "blueprint" ? "Use a blueprint" : "Container image" },
              { label: "Function name", value: fnName.trim() || "—" },
              { label: "Runtime", value: fnRuntime },
              { label: "Architecture", value: arch },
              { label: "Handler", value: fnHandler || "index.handler" },
              { label: "Execution role", value: selectedRoleLabel },
            ]}
          />
        </Container>
      }
    >
      <Container header={<Header variant="h2">Choose one of the following options to create your function</Header>}>
        <Tiles
          value={authorMode}
          onChange={({ detail }) => setAuthorMode(detail.value)}
          columns={3}
          items={[
            {
              value: "scratch",
              label: "Author from scratch",
              description: "Start with a simple Hello World example.",
            },
            {
              value: "blueprint",
              label: "Use a blueprint",
              description: "Build a Lambda application from sample code and configuration presets.",
            },
            {
              value: "container",
              label: "Container image",
              description: "Select a container image to deploy for your function.",
            },
          ]}
        />
      </Container>

      {authorMode === "blueprint" && (
        <Container header={<Header variant="h2">Blueprint information</Header>}>
          <FormField label="Select blueprint" description="Populates runtime, handler, and starter code below.">
            <Select
              selectedOption={{
                value: blueprintId,
                label: BLUEPRINTS.find((b) => b.id === blueprintId)?.label || blueprintId,
              }}
              onChange={({ detail }) => handleSelectBlueprint(detail.selectedOption.value || BLUEPRINTS[0].id)}
              options={BLUEPRINTS.map((b) => ({
                value: b.id,
                label: b.label,
                description: b.description,
              }))}
            />
          </FormField>
        </Container>
      )}

      {authorMode === "container" && (
        <Alert type="info">
          Local AWS Arena simulator deploys package code directly; use the starter code section below to configure your function entrypoint.
        </Alert>
      )}

      <Container header={<Header variant="h2">Basic information</Header>}>
        <SpaceBetween size="m">
          <FormField label="Function name" description="Enter a name that describes the purpose of your function.">
            <Input value={fnName} onChange={({ detail }) => setFnName(detail.value)} placeholder="hello-fn" />
          </FormField>
          <FormField label="Runtime" description="Choose the language to use to write your function.">
            <Select
              selectedOption={{ value: fnRuntime, label: fnRuntime }}
              onChange={({ detail }) => {
                const rt = detail.selectedOption.value || "python3.12";
                setFnRuntime(rt);
                if (authorMode !== "blueprint") {
                  setFnCode(rt.startsWith("node") ? STARTER_JS : STARTER_PY);
                }
              }}
              options={[
                { value: "python3.13", label: "Python 3.13" },
                { value: "python3.12", label: "Python 3.12" },
                { value: "python3.11", label: "Python 3.11" },
                { value: "nodejs22.x", label: "Node.js 22.x" },
                { value: "nodejs20.x", label: "Node.js 20.x" },
                { value: "provided.al2023", label: "Custom runtime (provided.al2023)" },
              ]}
            />
          </FormField>
          <FormField label="Architecture" description="Choose the instruction set architecture for your function code.">
            <RadioGroup
              value={arch}
              onChange={({ detail }) => setArch(detail.value)}
              items={[
                { value: "x86_64", label: "x86_64" },
                { value: "arm64", label: "arm64 (AWS Graviton2)" },
              ]}
            />
          </FormField>
          <FormField label="Handler">
            <Input value={fnHandler} onChange={({ detail }) => setFnHandler(detail.value)} placeholder="index.handler" />
          </FormField>
        </SpaceBetween>
      </Container>

      <Container header={<Header variant="h2">Permissions</Header>}>
        <ExpandableSection defaultExpanded headerText="Change default execution role">
          <FormField
            label="Execution role ARN"
            description={
              iamError
                ? "IAM roles unavailable (access denied or error); you can enter a role ARN once access is granted."
                : "Choose an existing IAM role that Lambda assumes when running your function."
            }
          >
            <Select
              selectedOption={fnRole ? { value: fnRole, label: fnRole } : null}
              onChange={({ detail }) => setFnRole(detail.selectedOption.value || "")}
              options={roles.map((r) => ({ value: r.arn, label: `${r.name} (${r.arn})` }))}
              placeholder="Select an IAM role"
            />
          </FormField>
        </ExpandableSection>
      </Container>

      <Container header={<Header variant="h2">Additional configurations</Header>}>
        <ExpandableSection defaultExpanded headerText="Starter code & metadata">
          <SpaceBetween size="m">
            <FormField label="Description (optional)">
              <Input value={description} onChange={({ detail }) => setDescription(detail.value)} placeholder="Handles incoming events" />
            </FormField>
            <FormField label="Initial code" description="You can edit multi-file packages in the native IDE after creation.">
              <Textarea rows={10} className="aws-code-editor" value={fnCode} onChange={({ detail }) => setFnCode(detail.value)} />
            </FormField>
          </SpaceBetween>
        </ExpandableSection>
      </Container>
    </AwsCreatePage>
  );
}
