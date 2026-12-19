import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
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
import Textarea from "@cloudscape-design/components/textarea";
import {
  createOrgAccount,
  createOU,
  createSCP,
  fetchOrgsOverview,
  moveOrgAccount,
  setupOrganization,
  updateSCPAttachment,
} from "../api";

export function OrganizationsPage() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["organizations"], queryFn: fetchOrgsOverview });
  const [err, setErr] = useState("");
  const [ouOpen, setOuOpen] = useState(false);
  const [ouName, setOuName] = useState("");
  const [acctOpen, setAcctOpen] = useState(false);
  const [acctName, setAcctName] = useState("");
  const [acctEmail, setAcctEmail] = useState("");
  const [scpOpen, setScpOpen] = useState(false);
  const [scpName, setScpName] = useState("");
  const [scpJson, setScpJson] = useState(
    '{\n  "Version": "2012-10-17",\n  "Statement": [{"Effect": "Deny", "Action": "ec2:TerminateInstances", "Resource": "*"}]\n}'
  );
  const [moveTarget, setMoveTarget] = useState<string>("");
  const [moveAcct, setMoveAcct] = useState<string>("");
  const [attachPolicy, setAttachPolicy] = useState<string>("");
  const [attachTarget, setAttachTarget] = useState<string>("");

  const refresh = async () => {
    await qc.invalidateQueries({ queryKey: ["organizations"] });
    await qc.invalidateQueries({ queryKey: ["session"] });
  };

  const run = async (fn: () => Promise<unknown>): Promise<boolean> => {
    setErr("");
    try {
      await fn();
      await refresh();
      return true;
    } catch (e) {
      setErr(e instanceof Error ? e.message : "Operation failed");
      return false;
    }
  };

  if (q.isLoading) return <Box padding="l">Loading Organizations…</Box>;
  if (q.isError) {
    return (
      <Container header={<Header variant="h1">AWS Organizations</Header>}>
        <SpaceBetween size="m">
          <Alert type="error">
            {q.error instanceof Error ? q.error.message : "Failed to load Organizations overview"}
          </Alert>
          <Button onClick={() => q.refetch()}>Retry</Button>
        </SpaceBetween>
      </Container>
    );
  }
  const data = q.data;
  if (!data || !data.organization) {
    return (
      <Container header={<Header variant="h1">AWS Organizations</Header>}>
        <SpaceBetween size="m">
          {err && <Alert type="error">{err}</Alert>}
          <Box>No organization is enabled in this session yet.</Box>
          <Button variant="primary" onClick={() => run(setupOrganization)}>
            Create Organization
          </Button>
        </SpaceBetween>
      </Container>
    );
  }

  const rootID = data.roots[0]?.Id ?? "";
  const parentOptions = [
    { label: `Root (${rootID})`, value: rootID },
    ...data.ous.map((o) => ({ label: `OU: ${o.name} (${o.id})`, value: o.id })),
  ];
  const allTargets = [
    ...parentOptions,
    ...data.accounts.map((a) => ({ label: `Account: ${a.name} (${a.id})`, value: a.id })),
  ];

  return (
    <SpaceBetween size="l">
      {err && <Alert type="error" dismissible onDismiss={() => setErr("")}>{err}</Alert>}
      <Container header={<Header variant="h1">AWS Organizations</Header>}>
        <KeyValuePairs
          columns={3}
          items={[
            { label: "Organization ID", value: data.organization.Id },
            { label: "Management Account", value: data.organization.MasterAccountId },
            { label: "Root ID", value: rootID },
          ]}
        />
      </Container>

      <Table
        header={
          <Header
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button onClick={() => setOuOpen(true)}>Create OU</Button>
                <Button variant="primary" onClick={() => setAcctOpen(true)}>Create Account</Button>
              </SpaceBetween>
            }
          >
            Accounts ({data.accounts.length})
          </Header>
        }
        items={data.accounts}
        columnDefinitions={[
          { id: "id", header: "Account ID", cell: (a) => a.id },
          { id: "name", header: "Name", cell: (a) => a.name },
          { id: "email", header: "Email", cell: (a) => a.email },
          { id: "parent", header: "Parent", cell: (a) => a.parent_id },
          { id: "status", header: "Status", cell: (a) => <StatusIndicator type="success">{a.status}</StatusIndicator> },
          {
            id: "actions",
            header: "Actions",
            cell: (a) => (
              <Button onClick={() => { setMoveAcct(a.id); setMoveTarget(a.parent_id); }}>
                Move
              </Button>
            ),
          },
        ]}
      />

      <Table
        header={<Header>Organizational Units ({data.ous.length})</Header>}
        items={data.ous}
        columnDefinitions={[
          { id: "id", header: "OU ID", cell: (o) => o.id },
          { id: "name", header: "Name", cell: (o) => o.name },
          { id: "parent", header: "Parent", cell: (o) => o.parent_id },
        ]}
      />

      <Table
        header={
          <Header actions={<Button variant="primary" onClick={() => setScpOpen(true)}>Create SCP</Button>}>
            Service Control Policies ({data.policies.length})
          </Header>
        }
        items={data.policies}
        columnDefinitions={[
          { id: "id", header: "Policy ID", cell: (p) => p.PolicySummary.Id },
          { id: "name", header: "Name", cell: (p) => p.PolicySummary.Name },
          { id: "managed", header: "Managed", cell: (p) => (p.PolicySummary.AwsManaged ? "AWS" : "Customer") },
          {
            id: "targets",
            header: "Attached Targets",
            cell: (p) => {
              const tids = data.attachments.filter((a) => a.policy_id === p.PolicySummary.Id).map((a) => a.target_id);
              return tids.length ? tids.join(", ") : "None";
            },
          },
          {
            id: "actions",
            header: "Attach / Detach",
            cell: (p) => (
              <Button onClick={() => { setAttachPolicy(p.PolicySummary.Id); setAttachTarget(rootID); }}>
                Manage
              </Button>
            ),
          },
        ]}
      />

      <Modal
        visible={ouOpen}
        onDismiss={() => setOuOpen(false)}
        header="Create Organizational Unit"
        footer={
          <SpaceBetween direction="horizontal" size="xs">
            <Button onClick={() => setOuOpen(false)}>Cancel</Button>
            <Button
              variant="primary"
              onClick={async () => {
                if (await run(() => createOU(rootID, ouName))) {
                  setOuOpen(false);
                  setOuName("");
                }
              }}
            >
              Create
            </Button>
          </SpaceBetween>
        }
      >
        <FormField label="OU Name">
          <Input value={ouName} onChange={({ detail }) => setOuName(detail.value)} placeholder="Production" />
        </FormField>
      </Modal>

      <Modal
        visible={acctOpen}
        onDismiss={() => setAcctOpen(false)}
        header="Create Member Account"
        footer={
          <SpaceBetween direction="horizontal" size="xs">
            <Button onClick={() => setAcctOpen(false)}>Cancel</Button>
            <Button
              variant="primary"
              onClick={async () => {
                if (await run(() => createOrgAccount(acctName, acctEmail))) {
                  setAcctOpen(false);
                  setAcctName("");
                  setAcctEmail("");
                }
              }}
            >
              Create
            </Button>
          </SpaceBetween>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Account Name">
            <Input value={acctName} onChange={({ detail }) => setAcctName(detail.value)} placeholder="Workload" />
          </FormField>
          <FormField label="Email">
            <Input value={acctEmail} onChange={({ detail }) => setAcctEmail(detail.value)} placeholder="workload@arena.local" />
          </FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={Boolean(moveAcct)}
        onDismiss={() => setMoveAcct("")}
        header={`Move Account ${moveAcct}`}
        footer={
          <SpaceBetween direction="horizontal" size="xs">
            <Button onClick={() => setMoveAcct("")}>Cancel</Button>
            <Button
              variant="primary"
              onClick={async () => {
                if (await run(() => moveOrgAccount(moveAcct, moveTarget))) {
                  setMoveAcct("");
                }
              }}
            >
              Move
            </Button>
          </SpaceBetween>
        }
      >
        <FormField label="Destination Parent">
          <Select
            options={parentOptions}
            selectedOption={parentOptions.find((o) => o.value === moveTarget) ?? null}
            onChange={({ detail }) => setMoveTarget(detail.selectedOption.value || "")}
          />
        </FormField>
      </Modal>

      <Modal
        visible={scpOpen}
        onDismiss={() => setScpOpen(false)}
        header="Create Service Control Policy"
        footer={
          <SpaceBetween direction="horizontal" size="xs">
            <Button onClick={() => setScpOpen(false)}>Cancel</Button>
            <Button
              variant="primary"
              onClick={async () => {
                if (await run(() => createSCP(scpName, "Custom SCP", scpJson))) {
                  setScpOpen(false);
                  setScpName("");
                }
              }}
            >
              Create
            </Button>
          </SpaceBetween>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Policy Name">
            <Input value={scpName} onChange={({ detail }) => setScpName(detail.value)} placeholder="DenyTerminate" />
          </FormField>
          <FormField label="JSON Policy Document">
            <Textarea rows={6} value={scpJson} onChange={({ detail }) => setScpJson(detail.value)} />
          </FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={Boolean(attachPolicy)}
        onDismiss={() => setAttachPolicy("")}
        header={`Attach / Detach ${attachPolicy}`}
        footer={
          <SpaceBetween direction="horizontal" size="xs">
            <Button onClick={() => setAttachPolicy("")}>Close</Button>
            <Button
              onClick={async () => {
                if (await run(() => updateSCPAttachment("detach", attachPolicy, attachTarget))) {
                  setAttachPolicy("");
                }
              }}
            >
              Detach
            </Button>
            <Button
              variant="primary"
              onClick={async () => {
                if (await run(() => updateSCPAttachment("attach", attachPolicy, attachTarget))) {
                  setAttachPolicy("");
                }
              }}
            >
              Attach
            </Button>
          </SpaceBetween>
        }
      >
        <FormField label="Target">
          <Select
            options={allTargets}
            selectedOption={allTargets.find((o) => o.value === attachTarget) ?? null}
            onChange={({ detail }) => setAttachTarget(detail.selectedOption.value || "")}
          />
        </FormField>
      </Modal>
    </SpaceBetween>
  );
}
