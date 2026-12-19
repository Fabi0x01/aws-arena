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
import {
  fetchCTOverview,
  provisionCTAccount,
  setupLandingZone,
  toggleCTControl,
} from "../api";

export function ControlTowerPage() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["controltower"], queryFn: fetchCTOverview });
  const [err, setErr] = useState("");
  const [targetOU, setTargetOU] = useState("");
  const [factoryOpen, setFactoryOpen] = useState(false);
  const [acctName, setAcctName] = useState("");
  const [acctEmail, setAcctEmail] = useState("");

  const refresh = async () => {
    await qc.invalidateQueries({ queryKey: ["controltower"] });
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

  if (q.isLoading) return <Box padding="l">Loading Control Tower…</Box>;
  if (q.isError) {
    return (
      <Container header={<Header variant="h1">Control Tower</Header>}>
        <SpaceBetween size="m">
          <Alert type="error">
            {q.error instanceof Error ? q.error.message : "Failed to load Control Tower overview"}
          </Alert>
          <Button onClick={() => q.refetch()}>Retry</Button>
        </SpaceBetween>
      </Container>
    );
  }
  const data = q.data;
  if (!data || !data.landing_zone) {
    return (
      <Container header={<Header variant="h1">Control Tower</Header>}>
        <SpaceBetween size="m">
          {err && <Alert type="error">{err}</Alert>}
          <Box>No Landing Zone is configured yet. Setting up a Landing Zone bootstraps Security OU (Log Archive &amp; Audit) and Sandbox OU.</Box>
          <Button variant="primary" onClick={() => run(setupLandingZone)}>
            Set up Landing Zone
          </Button>
        </SpaceBetween>
      </Container>
    );
  }

  const lz = data.landing_zone;
  const ouOptions = (data.ous || []).map((o) => ({ label: `${o.Name} (${o.Id})`, value: o.Id }));
  const selectedOU = targetOU || lz.sandbox_ou_id;

  return (
    <SpaceBetween size="l">
      {err && <Alert type="error" dismissible onDismiss={() => setErr("")}>{err}</Alert>}
      <Container
        header={
          <Header
            variant="h1"
            actions={<Button variant="primary" onClick={() => setFactoryOpen(true)}>Provision Account</Button>}
          >
            Control Tower Landing Zone
          </Header>
        }
      >
        <KeyValuePairs
          columns={4}
          items={[
            { label: "Status", value: <StatusIndicator type="success">{lz.status}</StatusIndicator> },
            { label: "Version", value: lz.version },
            { label: "Security OU", value: lz.security_ou_id },
            { label: "Sandbox OU", value: lz.sandbox_ou_id },
          ]}
        />
      </Container>

      <Table
        header={
          <Header
            actions={
              <Select
                options={ouOptions}
                selectedOption={ouOptions.find((o) => o.value === selectedOU) ?? null}
                onChange={({ detail }) => setTargetOU(detail.selectedOption.value || "")}
              />
            }
          >
            Guardrails ({data.catalog.length})
          </Header>
        }
        items={data.catalog}
        columnDefinitions={[
          { id: "name", header: "Control", cell: (c) => c.name },
          { id: "behavior", header: "Behavior", cell: (c) => c.behavior },
          { id: "severity", header: "Severity", cell: (c) => c.severity },
          {
            id: "status",
            header: `Status on ${selectedOU}`,
            cell: (c) => {
              const on = data.enabled_controls.some(
                (ec) => ec.controlIdentifier === c.identifier && ec.target_ou_id === selectedOU
              );
              return on ? <StatusIndicator type="success">Enabled</StatusIndicator> : <StatusIndicator type="stopped">Disabled</StatusIndicator>;
            },
          },
          {
            id: "actions",
            header: "Action",
            cell: (c) => {
              const on = data.enabled_controls.some(
                (ec) => ec.controlIdentifier === c.identifier && ec.target_ou_id === selectedOU
              );
              return on ? (
                <Button onClick={() => run(() => toggleCTControl("disable", c.identifier, selectedOU))}>Disable</Button>
              ) : (
                <Button variant="primary" onClick={() => run(() => toggleCTControl("enable", c.identifier, selectedOU))}>Enable</Button>
              );
            },
          },
        ]}
      />

      <Table
        header={<Header>Compliance Findings ({data.findings.length})</Header>}
        items={data.findings}
        empty={<Box textAlign="center">No detective guardrail findings yet.</Box>}
        columnDefinitions={[
          { id: "control", header: "Control", cell: (f) => f.control_name },
          { id: "account", header: "Account", cell: (f) => f.account_id },
          { id: "resource", header: "Resource", cell: (f) => f.resource_id },
          {
            id: "status",
            header: "Status",
            cell: (f) => (
              <StatusIndicator type={f.status === "COMPLIANT" ? "success" : "error"}>
                {f.status}
              </StatusIndicator>
            ),
          },
          { id: "msg", header: "Detail", cell: (f) => f.message },
        ]}
      />

      <Modal
        visible={factoryOpen}
        onDismiss={() => setFactoryOpen(false)}
        header="Account Factory — Provision Account"
        footer={
          <SpaceBetween direction="horizontal" size="xs">
            <Button onClick={() => setFactoryOpen(false)}>Cancel</Button>
            <Button
              variant="primary"
              onClick={async () => {
                if (await run(() => provisionCTAccount(acctName, acctEmail, selectedOU))) {
                  setFactoryOpen(false);
                  setAcctName("");
                  setAcctEmail("");
                }
              }}
            >
              Provision
            </Button>
          </SpaceBetween>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Account Name">
            <Input value={acctName} onChange={({ detail }) => setAcctName(detail.value)} placeholder="AppSandbox" />
          </FormField>
          <FormField label="Email">
            <Input value={acctEmail} onChange={({ detail }) => setAcctEmail(detail.value)} placeholder="app-sandbox@arena.local" />
          </FormField>
          <FormField label="Target OU">
            <Select
              options={ouOptions}
              selectedOption={ouOptions.find((o) => o.value === selectedOU) ?? null}
              onChange={({ detail }) => setTargetOU(detail.selectedOption.value || "")}
            />
          </FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
