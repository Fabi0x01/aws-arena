import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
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
import { useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface EmailIdentity {
  IdentityType?: string;
  IdentityName?: string;
  SendingEnabled?: boolean;
  VerificationStatus?: string;
}

export function SESPage() {
  const { route, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "configuration-sets" ? "configuration-sets" : "identities";

  const idQ = useQuery({
    queryKey: ["ses", "identities", activeRegion],
    queryFn: () => awsRest<{ EmailIdentities?: EmailIdentity[] }>("ses", "ListEmailIdentities", "GET", "/v2/email/identities", { region: activeRegion, parseJson: true }),
    enabled: view === "identities",
  });
  const csQ = useQuery({
    queryKey: ["ses", "config-sets", activeRegion],
    queryFn: () => awsRest<{ ConfigurationSets?: string[] }>("ses", "ListConfigurationSets", "GET", "/v2/email/configuration-sets", { region: activeRegion, parseJson: true }),
    enabled: view === "configuration-sets",
  });

  const identities = idQ.data?.EmailIdentities ?? [];
  const configSets = (csQ.data?.ConfigurationSets ?? []).map((name) => ({ name }));
  const idCol = useResourceCollection({ items: identities, filterText: (i) => `${i.IdentityName || ""} ${i.IdentityType || ""}`, resetKey: activeRegion });
  const csCol = useResourceCollection({ items: configSets, filterText: (c) => c.name, resetKey: activeRegion });

  const [createIdOpen, setCreateIdOpen] = useState(false);
  const [emailIdentity, setEmailIdentity] = useState("");
  const [createCSOpen, setCreateCSOpen] = useState(false);
  const [csName, setCSName] = useState("");
  const [sendOpen, setSendOpen] = useState(false);
  const [fromAddr, setFromAddr] = useState("");
  const [toAddr, setToAddr] = useState("");
  const [subject, setSubject] = useState("Hello from AWS Arena");
  const [bodyText, setBodyText] = useState("Test message");
  const [busy, setBusy] = useState(false);

  const handleCreateIdentity = async () => {
    setBusy(true);
    try {
      await awsRest("ses", "CreateEmailIdentity", "POST", "/v2/email/identities", { body: { EmailIdentity: emailIdentity.trim() }, region: activeRegion, parseJson: true });
      notifySuccess(`Created SES identity ${emailIdentity.trim()}`);
      setCreateIdOpen(false);
      setEmailIdentity("");
      qc.invalidateQueries({ queryKey: ["ses"] });
    } catch (e) {
      notifyError("Create identity failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteIdentity = async (idName: string) => {
    setBusy(true);
    try {
      await awsRest("ses", "DeleteEmailIdentity", "DELETE", `/v2/email/identities/${encodeURIComponent(idName)}`, { region: activeRegion });
      notifySuccess(`Deleted SES identity ${idName}`);
      qc.invalidateQueries({ queryKey: ["ses"] });
    } catch (e) {
      notifyError("Delete identity failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleCreateCS = async () => {
    setBusy(true);
    try {
      // aws-emulator returns empty HTTP 200 on CreateConfigurationSet
      await awsRest("ses", "CreateConfigurationSet", "POST", "/v2/email/configuration-sets", { body: { ConfigurationSetName: csName.trim() }, region: activeRegion });
      notifySuccess(`Created configuration set ${csName.trim()}`);
      setCreateCSOpen(false);
      setCSName("");
      qc.invalidateQueries({ queryKey: ["ses"] });
    } catch (e) {
      notifyError("Create configuration set failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleSend = async () => {
    setBusy(true);
    try {
      await awsRest("ses", "SendEmail", "POST", "/v2/email/outbound-emails", {
        body: {
          FromEmailAddress: fromAddr.trim(),
          Destination: { ToAddresses: [toAddr.trim()] },
          Content: {
            Simple: {
              Subject: { Data: subject },
              Body: { Text: { Data: bodyText } },
            },
          },
        },
        region: activeRegion,
        parseJson: true,
      });
      notifySuccess(`Sent email to ${toAddr.trim()}`);
      setSendOpen(false);
    } catch (e) {
      notifyError("Send email failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const activeErr = view === "identities" ? idQ.error : csQ.error;

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Amazon Simple Email Service (v2) identities, configuration sets, and outbound email."
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button onClick={() => setSendOpen(true)}>Send test email</Button>
            {view === "identities" ? (
              <Button variant="primary" onClick={() => setCreateIdOpen(true)}>Create identity</Button>
            ) : (
              <Button variant="primary" onClick={() => setCreateCSOpen(true)}>Create configuration set</Button>
            )}
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs">
          <ServiceIcon id="ses" size="sm" />
          <span>{view === "identities" ? "SES Verified Identities" : "SES Configuration Sets"}</span>
        </SpaceBetween>
      </Header>

      <Alert type="info">
        Sending outbound email requires a verified sender identity in Amazon SES.
      </Alert>

      {activeErr && <AccessDeniedAlert error={activeErr} />}

      {view === "identities" ? (
        <Table
          loading={idQ.isLoading}
          items={idCol.pageItems}
          trackBy="IdentityName"
          filter={idCol.filterControl("Filter identities")}
          pagination={idCol.paginationControl()}
          preferences={idCol.preferencesControl()}
          empty={<Box textAlign="center" color="text-body-secondary">No verified identities found.</Box>}
          columnDefinitions={[
            { id: "name", header: "Identity", cell: (i) => i.IdentityName || "—" },
            { id: "type", header: "Type", cell: (i) => i.IdentityType || "—" },
            {
              id: "status",
              header: "Status",
              cell: (i) => (
                <StatusIndicator type={i.SendingEnabled || i.VerificationStatus === "SUCCESS" ? "success" : "pending"}>
                  {i.VerificationStatus || (i.SendingEnabled ? "VERIFIED" : "PENDING")}
                </StatusIndicator>
              ),
            },
            {
              id: "actions",
              header: "Actions",
              cell: (i) => i.IdentityName ? (
                <Button disabled={busy} onClick={() => void handleDeleteIdentity(i.IdentityName!)}>Delete</Button>
              ) : null,
            },
          ]}
        />
      ) : (
        <Table
          loading={csQ.isLoading}
          items={csCol.pageItems}
          trackBy="name"
          filter={csCol.filterControl("Filter configuration sets")}
          pagination={csCol.paginationControl()}
          preferences={csCol.preferencesControl()}
          empty={<Box textAlign="center" color="text-body-secondary">No configuration sets found.</Box>}
          columnDefinitions={[{ id: "name", header: "Configuration set name", cell: (c) => c.name }]}
        />
      )}

      {createIdOpen && (
        <Modal
          visible
          onDismiss={() => setCreateIdOpen(false)}
          header="Create email identity"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" onClick={() => setCreateIdOpen(false)}>Cancel</Button>
                <Button variant="primary" loading={busy} disabled={!emailIdentity.trim()} onClick={() => void handleCreateIdentity()}>Create</Button>
              </SpaceBetween>
            </Box>
          }
        >
          <FormField label="Email address or domain">
            <Input value={emailIdentity} onChange={({ detail }) => setEmailIdentity(detail.value)} placeholder="noreply@example.com" />
          </FormField>
        </Modal>
      )}

      {createCSOpen && (
        <Modal
          visible
          onDismiss={() => setCreateCSOpen(false)}
          header="Create configuration set"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" onClick={() => setCreateCSOpen(false)}>Cancel</Button>
                <Button variant="primary" loading={busy} disabled={!csName.trim()} onClick={() => void handleCreateCS()}>Create</Button>
              </SpaceBetween>
            </Box>
          }
        >
          <FormField label="Configuration set name">
            <Input value={csName} onChange={({ detail }) => setCSName(detail.value)} placeholder="transactional-events" />
          </FormField>
        </Modal>
      )}

      {sendOpen && (
        <Modal
          visible
          onDismiss={() => setSendOpen(false)}
          header="Send test email"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" onClick={() => setSendOpen(false)}>Cancel</Button>
                <Button variant="primary" loading={busy} disabled={!fromAddr.trim() || !toAddr.trim()} onClick={() => void handleSend()}>Send</Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <FormField label="From (verified identity)">
              <Input value={fromAddr} onChange={({ detail }) => setFromAddr(detail.value)} placeholder="sender@example.com" />
            </FormField>
            <FormField label="To">
              <Input value={toAddr} onChange={({ detail }) => setToAddr(detail.value)} placeholder="recipient@example.com" />
            </FormField>
            <FormField label="Subject">
              <Input value={subject} onChange={({ detail }) => setSubject(detail.value)} />
            </FormField>
            <FormField label="Body">
              <Textarea value={bodyText} onChange={({ detail }) => setBodyText(detail.value)} />
            </FormField>
          </SpaceBetween>
        </Modal>
      )}
    </SpaceBetween>
  );
}
