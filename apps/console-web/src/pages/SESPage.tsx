import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { useAwsCollection, type AwsColumnDef } from "../components/AwsCollection";
import { AwsConfirmDeleteModal } from "../components/aws/AwsConfirmDeleteModal";
import { AwsCopyableValue } from "../components/aws/AwsCopyableValue";
import { AwsCreatePage } from "../components/aws/AwsCreatePage";
import { AwsInfoLink } from "../components/aws/AwsInfoLink";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface EmailIdentity {
  IdentityType?: string;
  IdentityName?: string;
  SendingEnabled?: boolean;
  VerificationStatus?: string;
}

interface ConfigSetRow {
  name: string;
}

interface SESInboxMessage {
  id: string;
  from: string;
  to?: string[];
  subject: string;
  bodyText?: string;
  bodyHtml?: string;
  raw?: string;
  eventType?: string;
  source?: string;
  sentAt: string;
}

export function SESPage() {
  useLayoutContentType("table");
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view =
    route.view === "configuration-sets"
      ? "configuration-sets"
      : route.view === "inbox"
        ? "inbox"
        : "identities";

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
  const inboxQ = useQuery({
    queryKey: ["ses", "inbox"],
    queryFn: async () => {
      const res = await fetch("/api/console/ses/inbox", { credentials: "same-origin" });
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      return (await res.json()) as { messages?: SESInboxMessage[] };
    },
    enabled: view === "inbox",
  });

  const identities = useMemo(() => idQ.data?.EmailIdentities ?? [], [idQ.data?.EmailIdentities]);
  const configSets = useMemo<ConfigSetRow[]>(
    () => (csQ.data?.ConfigurationSets ?? []).map((name) => ({ name })),
    [csQ.data?.ConfigurationSets],
  );
  const inboxMessages = useMemo(() => inboxQ.data?.messages ?? [], [inboxQ.data?.messages]);

  const [createIdOpen, setCreateIdOpen] = useState(false);
  const [emailIdentity, setEmailIdentity] = useState("");
  const [createCSOpen, setCreateCSOpen] = useState(false);
  const [csName, setCSName] = useState("");
  const [sendOpen, setSendOpen] = useState(false);
  const [fromAddr, setFromAddr] = useState("");
  const [toAddr, setToAddr] = useState("");
  const [subject, setSubject] = useState("Hello from AWS Arena");
  const [bodyText, setBodyText] = useState("Test message");
  const [deleteModal, setDeleteModal] = useState<EmailIdentity[] | null>(null);
  const [busy, setBusy] = useState(false);

  const idColumns = useMemo<AwsColumnDef<EmailIdentity>[]>(
    () => [
      {
        id: "name",
        header: "Identity",
        alwaysVisible: true,
        sortValue: (i) => i.IdentityName || "",
        cell: (i) =>
          i.IdentityName ? (
            <AwsCopyableValue
              value={i.IdentityName}
              copyLabel="Identity"
              monospace={false}
              onFollow={() => idCol.setSelectedItems([i])}
            />
          ) : (
            "—"
          ),
      },
      {
        id: "type",
        header: "Type",
        sortValue: (i) => i.IdentityType || "",
        cell: (i) => i.IdentityType || "—",
      },
      {
        id: "status",
        header: "Status",
        sortValue: (i) => i.VerificationStatus || (i.SendingEnabled ? "VERIFIED" : "PENDING"),
        cell: (i) => (
          <StatusIndicator type={i.SendingEnabled || i.VerificationStatus === "SUCCESS" ? "success" : "pending"}>
            {i.VerificationStatus || (i.SendingEnabled ? "VERIFIED" : "PENDING")}
          </StatusIndicator>
        ),
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [],
  );

  const csColumns = useMemo<AwsColumnDef<ConfigSetRow>[]>(
    () => [
      {
        id: "name",
        header: "Configuration set name",
        alwaysVisible: true,
        sortValue: (c) => c.name,
        cell: (c) => (
          <AwsCopyableValue
            value={c.name}
            copyLabel="Configuration set"
            monospace={false}
            onFollow={() => csCol.setSelectedItems([c])}
          />
        ),
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [],
  );

  const idCol = useAwsCollection<EmailIdentity>({
    items: identities,
    columnDefinitions: idColumns,
    trackBy: (i) => i.IdentityName || "",
    storageKey: "ses.identities",
    selectionType: "multi",
    filterMode: "property",
    stickyHeader: false,
    filteringPlaceholder: "Filter identities",
    defaultSortingColumnId: "name",
    filteringProperties: [
      { key: "name", propertyLabel: "Identity", getValue: (i) => i.IdentityName },
      { key: "type", propertyLabel: "Type", getValue: (i) => i.IdentityType },
      {
        key: "status",
        propertyLabel: "Status",
        getValue: (i) => i.VerificationStatus || (i.SendingEnabled ? "VERIFIED" : "PENDING"),
      },
    ],
    emptyTitle: "No verified identities",
    emptySubtitle: "No verified identities found.",
    resetKey: `${activeRegion}-${view}`,
    loading: idQ.isLoading,
    tableLabel: "SES verified identities",
  });

  const inboxColumns = useMemo<AwsColumnDef<SESInboxMessage>[]>(
    () => [
      { id: "subject", header: "Subject", alwaysVisible: true, sortValue: (m) => m.subject || "", cell: (m) => m.subject || "(no subject)" },
      { id: "from", header: "From", sortValue: (m) => m.from || "", cell: (m) => m.from || "—" },
      { id: "to", header: "To", cell: (m) => (m.to ?? []).join(", ") || "—" },
      { id: "sentAt", header: "Sent at", sortValue: (m) => m.sentAt || "", cell: (m) => m.sentAt || "—" },
    ],
    [],
  );

  const inboxCol = useAwsCollection<SESInboxMessage>({
    items: inboxMessages,
    columnDefinitions: inboxColumns,
    trackBy: (m) => m.id,
    storageKey: "ses.inbox",
    selectionType: "single",
    filterMode: "property",
    stickyHeader: false,
    filteringPlaceholder: "Filter captured emails",
    emptyTitle: "Mock inbox is empty",
    emptySubtitle: "Emails sent via SES SendEmail appear here.",
    resetKey: `${activeRegion}-${view}`,
    loading: inboxQ.isLoading,
    tableLabel: "SES mock inbox",
  });

  const handleClearInbox = async () => {
    setBusy(true);
    try {
      const res = await fetch("/api/console/ses/inbox", { method: "DELETE", credentials: "same-origin" });
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      notifySuccess("Cleared SES mock inbox");
      await qc.invalidateQueries({ queryKey: ["ses", "inbox"] });
    } catch (e) {
      notifyError("Clear inbox failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const csCol = useAwsCollection<ConfigSetRow>({
    items: configSets,
    columnDefinitions: csColumns,
    trackBy: "name",
    storageKey: "ses.configsets",
    selectionType: "multi",
    filterMode: "property",
    stickyHeader: false,
    filteringPlaceholder: "Filter configuration sets",
    defaultSortingColumnId: "name",
    filteringProperties: [
      { key: "name", propertyLabel: "Configuration set name", getValue: (c) => c.name },
    ],
    emptyTitle: "No configuration sets",
    emptySubtitle: "No configuration sets found.",
    resetKey: `${activeRegion}-${view}`,
    loading: csQ.isLoading,
    tableLabel: "SES configuration sets",
  });

  const selectedId = view === "identities" && idCol.selectedItems.length === 1 ? idCol.selectedItems[0] : undefined;
  const selectedCS = view === "configuration-sets" && csCol.selectedItems.length === 1 ? csCol.selectedItems[0] : undefined;
  const selectedEmail = view === "inbox" && inboxCol.selectedItems.length === 1 ? inboxCol.selectedItems[0] : undefined;

  useEffect(() => {
    if (selectedEmail) {
      setSplitPanel({
        header: `Email: ${selectedEmail.subject || "(no subject)"}`,
        open: true,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs
              columns={2}
              items={[
                { label: "From", value: selectedEmail.from || "—" },
                { label: "To", value: (selectedEmail.to ?? []).join(", ") || "—" },
                { label: "Source", value: selectedEmail.source || "ses" },
                { label: "Event type", value: selectedEmail.eventType || "Send" },
              ]}
            />
            {selectedEmail.bodyText && (
              <Box>
                <Box variant="awsui-key-label">Plain text body</Box>
                <Box variant="code">{selectedEmail.bodyText}</Box>
              </Box>
            )}
            {selectedEmail.bodyHtml && (
              <Box>
                <Box variant="awsui-key-label">HTML preview (sandboxed)</Box>
                <iframe
                  title="SES HTML email preview"
                  sandbox=""
                  srcDoc={selectedEmail.bodyHtml}
                  style={{ width: "100%", height: "240px", border: "1px solid #d5dbdb", borderRadius: "4px", background: "#fff" }}
                />
              </Box>
            )}
          </SpaceBetween>
        ),
      });
    } else if (selectedId) {
      setSplitPanel({
        header: `Identity: ${selectedId.IdentityName || "—"}`,
        open: true,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs
              columns={3}
              items={[
                { label: "Identity", value: <AwsCopyableValue value={selectedId.IdentityName} copyLabel="Identity" monospace={false} /> },
                { label: "Type", value: selectedId.IdentityType || "—" },
                {
                  label: "Status",
                  value: (
                    <StatusIndicator type={selectedId.SendingEnabled || selectedId.VerificationStatus === "SUCCESS" ? "success" : "pending"}>
                      {selectedId.VerificationStatus || (selectedId.SendingEnabled ? "VERIFIED" : "PENDING")}
                    </StatusIndicator>
                  ),
                },
              ]}
            />
            <SpaceBetween direction="horizontal" size="xs">
              <Button
                onClick={() => {
                  setFromAddr(selectedId.IdentityName || "");
                  setSendOpen(true);
                }}
              >
                Send test email
              </Button>
              {selectedId.IdentityName && (
                <Button disabled={busy} onClick={() => setDeleteModal([selectedId])}>
                  Delete identity
                </Button>
              )}
            </SpaceBetween>
          </SpaceBetween>
        ),
      });
    } else if (selectedCS) {
      setSplitPanel({
        header: `Configuration set: ${selectedCS.name}`,
        open: true,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Configuration set name", value: <AwsCopyableValue value={selectedCS.name} copyLabel="Configuration set" monospace={false} /> },
              { label: "Region", value: activeRegion },
            ]}
          />
        ),
      });
    } else {
      clearSplitPanel();
    }
    return () => clearSplitPanel();
  }, [selectedEmail, selectedId, selectedCS, activeRegion, busy, setSplitPanel, clearSplitPanel]);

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

  const handleDeleteIdentities = async (rows: EmailIdentity[]) => {
    setBusy(true);
    try {
      for (const row of rows) {
        if (!row.IdentityName) continue;
        await awsRest("ses", "DeleteEmailIdentity", "DELETE", `/v2/email/identities/${encodeURIComponent(row.IdentityName)}`, { region: activeRegion });
      }
      notifySuccess(`Deleted ${rows.length} SES identity(ies)`);
      idCol.setSelectedItems([]);
      setDeleteModal(null);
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
      // CreateConfigurationSet may return empty HTTP 200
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

  if (createIdOpen) {
    return (
      <AwsCreatePage
        title="Create identity"
        description="Verify an email address or domain identity to send emails through Amazon SES."
        service="ses"
        view="identities"
        iconId="ses"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!emailIdentity.trim()}
        onCancel={() => setCreateIdOpen(false)}
        onSubmit={() => void handleCreateIdentity()}
      >
        <Container header={<Header variant="h2">Identity details</Header>}>
          <FormField label="Email address or domain">
            <Input value={emailIdentity} onChange={({ detail }) => setEmailIdentity(detail.value)} placeholder="noreply@example.com" />
          </FormField>
        </Container>
      </AwsCreatePage>
    );
  }

  if (createCSOpen) {
    return (
      <AwsCreatePage
        title="Create configuration set"
        description="Group rules for email sending, event publishing, and reputation tracking."
        service="ses"
        view="configuration-sets"
        iconId="ses"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!csName.trim()}
        onCancel={() => setCreateCSOpen(false)}
        onSubmit={() => void handleCreateCS()}
      >
        <Container header={<Header variant="h2">Configuration set details</Header>}>
          <FormField label="Configuration set name">
            <Input value={csName} onChange={({ detail }) => setCSName(detail.value)} placeholder="transactional-events" />
          </FormField>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      <Alert type="info">
        Sending outbound email requires a verified sender identity in Amazon SES.
      </Alert>

      {activeErr && <AccessDeniedAlert error={activeErr} />}

      {view === "inbox" ? (
        <Table
          {...inboxCol.tableProps}
          header={
            <Header
              variant="awsui-h1-sticky"
              counter={inboxCol.headerCounter}
              info={<AwsInfoLink service="ses" view="inbox" ariaLabel="SES mock inbox info" />}
              description="Local inbox capturing SES v2, SES v1 Query, raw MIME, and SMTP messages (127.0.0.1:1025)."
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh" onClick={() => void inboxQ.refetch()} />
                  <Button disabled={inboxMessages.length === 0 || busy} onClick={() => void handleClearInbox()}>Clear inbox</Button>
                  <Button variant="primary" onClick={() => setSendOpen(true)}>Send test email</Button>
                </SpaceBetween>
              }
            >
              <SpaceBetween direction="horizontal" size="xs">
                <ServiceIcon id="ses" size="sm" />
                <span>SES Mock Inbox</span>
              </SpaceBetween>
            </Header>
          }
        />
      ) : view === "identities" ? (
        <Table
          {...idCol.tableProps}
          header={
            <Header
              variant="awsui-h1-sticky"
              counter={idCol.headerCounter}
              info={<AwsInfoLink service="ses" view="identities" ariaLabel="SES identities info" />}
              description="Amazon Simple Email Service (v2) identities, configuration sets, and outbound email."
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh" onClick={() => void idQ.refetch()} />
                  <Button onClick={() => setSendOpen(true)}>Send test email</Button>
                  <ButtonDropdown
                    disabled={idCol.selectedItems.length === 0 || busy}
                    items={[
                      {
                        id: "delete",
                        text: idCol.selectedItems.length > 1 ? `Delete (${idCol.selectedItems.length})` : "Delete",
                      },
                    ]}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") setDeleteModal(idCol.selectedItems);
                    }}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => setCreateIdOpen(true)}>Create identity</Button>
                </SpaceBetween>
              }
            >
              <SpaceBetween direction="horizontal" size="xs">
                <ServiceIcon id="ses" size="sm" />
                <span>SES Verified Identities</span>
              </SpaceBetween>
            </Header>
          }
        />
      ) : (
        <Table
          {...csCol.tableProps}
          header={
            <Header
              variant="awsui-h1-sticky"
              counter={csCol.headerCounter}
              info={<AwsInfoLink service="ses" view="configuration-sets" ariaLabel="SES configuration sets info" />}
              description="Amazon Simple Email Service (v2) identities, configuration sets, and outbound email."
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh" onClick={() => void csQ.refetch()} />
                  <Button onClick={() => setSendOpen(true)}>Send test email</Button>
                  <Button variant="primary" onClick={() => setCreateCSOpen(true)}>Create configuration set</Button>
                </SpaceBetween>
              }
            >
              <SpaceBetween direction="horizontal" size="xs">
                <ServiceIcon id="ses" size="sm" />
                <span>SES Configuration Sets</span>
              </SpaceBetween>
            </Header>
          }
        />
      )}

      {sendOpen && (
        <Modal
          visible
          onDismiss={() => setSendOpen(false)}
          header="Send test email"
          closeAriaLabel="Close modal"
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

      {deleteModal !== null && (
        <AwsConfirmDeleteModal
          visible
          title={deleteModal.length === 1 ? "Delete email identity" : "Delete email identities"}
          resourceType="identity"
          resourceNames={deleteModal.map((i) => i.IdentityName || "")}
          loading={busy}
          onDismiss={() => setDeleteModal(null)}
          onConfirm={() => void handleDeleteIdentities(deleteModal)}
        />
      )}
    </SpaceBetween>
  );
}
