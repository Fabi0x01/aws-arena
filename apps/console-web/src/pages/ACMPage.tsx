import { useEffect, useMemo, useRef, useState } from "react";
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
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import {
  fetchACMOverview,
  fetchRoute53Overview,
  postACMValidateRoute53,
  type ACMCertificate,
  type ACMValidationOption,
} from "../api";
import { awsJson } from "../awsClient";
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

function certStatusBadge(status?: string) {
  switch (status) {
    case "ISSUED":
      return <StatusIndicator type="success">Issued</StatusIndicator>;
    case "PENDING_VALIDATION":
      return <StatusIndicator type="pending">Pending validation</StatusIndicator>;
    case "FAILED":
    case "REVOKED":
    case "EXPIRED":
      return <StatusIndicator type="error">{status}</StatusIndicator>;
    default:
      return <StatusIndicator type="info">{status || "Unknown"}</StatusIndicator>;
  }
}

export function ACMPage() {
  const { activeRegion, setSplitPanel, clearSplitPanel, splitPanelOpen } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  useLayoutContentType("table");

  const q = useQuery({
    queryKey: ["acm-overview", activeRegion],
    queryFn: () => fetchACMOverview(activeRegion),
  });
  const zonesQ = useQuery({
    queryKey: ["route53-overview"],
    queryFn: fetchRoute53Overview,
  });

  const certs = q.data?.certificates ?? [];
  const zones = zonesQ.data?.hosted_zones ?? [];

  const [selectedZoneId, setSelectedZoneId] = useState<string>("");
  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;
  const lastArnRef = useRef<string | null>(null);
  const selectCertRef = useRef<((items: readonly ACMCertificate[]) => void) | null>(null);

  const [reqOpen, setReqOpen] = useState(false);
  const [importOpen, setImportOpen] = useState(false);
  const [impCert, setImpCert] = useState("");
  const [impKey, setImpKey] = useState("");
  const [impChain, setImpChain] = useState("");
  const [privateCaArn, setPrivateCaArn] = useState("");
  const [deleteCertsModal, setDeleteCertsModal] = useState<ACMCertificate[] | null>(null);
  const [domainName, setDomainName] = useState("");
  const [sansText, setSansText] = useState("");
  const [busy, setBusy] = useState(false);

  const columns = useMemo<AwsColumnDef<ACMCertificate>[]>(
    () => [
      {
        id: "domain",
        header: "Domain name",
        alwaysVisible: true,
        sortValue: (c) => c.DomainName || c.CertificateArn,
        cell: (c) => (
          <ResourceLabel type="certificate">
            <Link
              onFollow={(ev) => {
                ev.preventDefault();
                selectCertRef.current?.([c]);
                lastArnRef.current = null;
                setPanelOpenNonce((n) => n + 1);
              }}
            >
              {c.DomainName || c.CertificateArn}
            </Link>
          </ResourceLabel>
        ),
      },
      { id: "status", header: "Status", sortValue: (c) => c.Status || "", cell: (c) => certStatusBadge(c.Status) },
      { id: "type", header: "Type", sortValue: (c) => c.Type || "AMAZON_ISSUED", cell: (c) => c.Type || "AMAZON_ISSUED" },
      {
        id: "method",
        header: "Validation method",
        sortValue: (c) => c.DomainValidationOptions?.[0]?.ValidationMethod || "DNS",
        cell: (c) => c.DomainValidationOptions?.[0]?.ValidationMethod || "DNS",
      },
      { id: "arn", header: "Certificate ARN", sortValue: (c) => c.CertificateArn, cell: (c) => <AwsCopyableValue value={c.CertificateArn} copyLabel="Certificate ARN" /> },
    ],
    [],
  );

  const col = useAwsCollection<ACMCertificate>({
    items: certs,
    columnDefinitions: columns,
    trackBy: (c) => c.CertificateArn,
    storageKey: "acm.certificates",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter certificates",
    filteringProperties: [
      { key: "domain", propertyLabel: "Domain name", getValue: (c) => c.DomainName },
      { key: "status", propertyLabel: "Status", getValue: (c) => c.Status },
      { key: "type", propertyLabel: "Type", getValue: (c) => c.Type || "AMAZON_ISSUED" },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No certificates",
    emptySubtitle: `No certificates in ${activeRegion}.`,
    tableLabel: "ACM certificates",
  });
  selectCertRef.current = col.setSelectedItems;

  const selectedCert = col.selectedItems.length === 1 ? col.selectedItems[0] : null;

  useEffect(() => {
    col.setSelectedItems([]);
    setReqOpen(false);
    lastArnRef.current = null;
    clearSplitPanel();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeRegion, clearSplitPanel]);

  useEffect(() => {
    if (!selectedZoneId && zones.length > 0) {
      const preferred = zones.find((z) => !z.privateZone) ?? zones[0];
      setSelectedZoneId(preferred.id);
    }
  }, [zones, selectedZoneId]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      await qc.invalidateQueries({ queryKey: ["acm-overview"] });
      await qc.invalidateQueries({ queryKey: ["route53-overview"] });
      await qc.invalidateQueries({ queryKey: ["route53-records"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (!selectedCert) {
      lastArnRef.current = null;
      clearSplitPanel();
      return;
    }
    const isNew = lastArnRef.current !== selectedCert.CertificateArn;
    lastArnRef.current = selectedCert.CertificateArn;
    const opts = selectedCert.DomainValidationOptions ?? [];
    const zoneChoice = zones.find((z) => z.id === selectedZoneId) ?? zones[0] ?? null;

    setSplitPanel({
      open: isNew ? true : splitOpenRef.current,
      header: `Certificate: ${selectedCert.DomainName || selectedCert.CertificateArn}`,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Status", value: certStatusBadge(selectedCert.Status) },
              { label: "Type", value: selectedCert.Type || "AMAZON_ISSUED" },
              { label: "Key algorithm", value: selectedCert.KeyAlgorithm || "RSA-2048" },
              { label: "ARN", value: <AwsCopyableValue value={selectedCert.CertificateArn} copyLabel="Certificate ARN" /> },
            ]}
          />

          <Header variant="h3">1-click Route 53 validation</Header>
          <SpaceBetween direction="horizontal" size="s">
            <div style={{ minWidth: 260 }}>
              <Select
                selectedOption={
                  zoneChoice
                    ? { value: zoneChoice.id, label: `${zoneChoice.name} (${zoneChoice.privateZone ? "Private" : "Public"})` }
                    : null
                }
                onChange={({ detail }) => setSelectedZoneId(detail.selectedOption.value || "")}
                options={zones.map((z) => ({
                  value: z.id,
                  label: `${z.name} (${z.privateZone ? "Private" : "Public"})`,
                }))}
                placeholder="Select Route 53 hosted zone"
              />
            </div>
            <Button
              variant="primary"
              loading={busy}
              disabled={!zoneChoice || selectedCert.Status === "ISSUED" || !opts.some((o) => Boolean(o.ResourceRecord?.Name))}
              onClick={() =>
                zoneChoice &&
                run(`Created DNS validation records in ${zoneChoice.name}`, () =>
                  postACMValidateRoute53({
                    certificateArn: selectedCert.CertificateArn,
                    hostedZoneId: zoneChoice.id,
                    region: activeRegion,
                  }),
                )
              }
            >
              Create records in Route 53
            </Button>
          </SpaceBetween>

          <Header variant="h3">DNS validation records</Header>
          <Table<ACMValidationOption>
            variant="embedded"
            items={opts}
            trackBy={(o) => `${o.DomainName || ""}:${o.ResourceRecord?.Name || ""}`}
            columnDefinitions={[
              { id: "dom", header: "Domain", cell: (o) => o.DomainName || "—" },
              { id: "st", header: "Validation status", cell: (o) => certStatusBadge(o.ValidationStatus) },
              { id: "cname", header: "CNAME name", cell: (o) => <AwsCopyableValue value={o.ResourceRecord?.Name} copyLabel="CNAME name" /> },
              { id: "val", header: "CNAME value", cell: (o) => <AwsCopyableValue value={o.ResourceRecord?.Value} copyLabel="CNAME value" /> },
            ]}
            empty={<Box>No DNS validation records.</Box>}
          />
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedCert, zones, selectedZoneId, activeRegion, busy, panelOpenNonce]);

  const errEntries = Object.entries(q.data?.errors ?? {});

  if (reqOpen) {
    return (
      <AwsCreatePage
        title="Request a public certificate"
        description="Request a free SSL/TLS certificate validated through DNS."
        service="acm"
        view="certificates"
        iconId="acm"
        submitLabel="Request"
        loading={busy}
        submitDisabled={!domainName.trim()}
        onCancel={() => setReqOpen(false)}
        onSubmit={() =>
          void run(`Requested certificate for ${domainName.trim()}`, async () => {
            const sans = sansText.split(/\r?\n/).map((s) => s.trim()).filter(Boolean);
            await awsJson(
              "acm",
              "CertificateManager",
              "RequestCertificate",
              {
                DomainName: domainName.trim(),
                ...(privateCaArn.trim()
                  ? { CertificateAuthorityArn: privateCaArn.trim() }
                  : { ValidationMethod: "DNS" }),
                ...(sans.length > 0 ? { SubjectAlternativeNames: sans } : {}),
              },
              "1.1",
              activeRegion,
            );
            setReqOpen(false);
          })
        }
        summary={
          <Container header={<Header variant="h2">Certificate summary</Header>}>
            <KeyValuePairs
              items={[
                { label: "Domain name", value: domainName.trim() || "—" },
                { label: "Validation method", value: "DNS validation" },
                { label: "Region", value: activeRegion },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Domain names</Header>}>
          <SpaceBetween size="m">
            <FormField label="Fully qualified domain name">
              <Input
                value={domainName}
                onChange={({ detail }) => setDomainName(detail.value)}
                placeholder="app.arena.example.com"
              />
            </FormField>
            <FormField label="Subject Alternative Names (optional)" description="One domain per line.">
              <Textarea
                rows={4}
                value={sansText}
                onChange={({ detail }) => setSansText(detail.value)}
                placeholder="*.arena.example.com"
              />
            </FormField>
            <FormField label="Private CA ARN (optional)" description="Issue immediately from ACM Private CA instead of public DNS validation.">
              <Input
                value={privateCaArn}
                onChange={({ detail }) => setPrivateCaArn(detail.value)}
                placeholder="arn:aws:acm-pca:us-east-1:111111111111:certificate-authority/..."
              />
            </FormField>
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2">Validation method</Header>}>
          <Box color="text-body-secondary">
            DNS validation is enabled by default. After requesting the certificate, use the SplitPanel to create Route 53 validation records with one click.
          </Box>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {q.isError && <Alert type="error">{String(q.error)}</Alert>}
      {q.data?.truncated && (
        <Alert type="info">Showing the first 25 certificates; use AWS CLI for the complete list.</Alert>
      )}
      {errEntries.length > 0 && (
        <Alert type="warning" header="ACM reported errors">
          {errEntries.map(([k, v]) => (
            <div key={k}>
              <strong>{k}:</strong> {v}
            </div>
          ))}
        </Alert>
      )}

      <Table<ACMCertificate>
        {...col.tableProps}
        stickyHeader={false}
        onSelectionChange={({ detail }) => {
          col.setSelectedItems(detail.selectedItems);
          if (detail.selectedItems.length === 1) {
            lastArnRef.current = null;
            setPanelOpenNonce((n) => n + 1);
          }
        }}
        header={
          <Header
            variant="h1"
            counter={col.headerCounter}
            info={<AwsInfoLink service="acm" view="certificates" />}
            description="Request public TLS certificates and validate with one click using Route 53."
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => { void q.refetch(); void zonesQ.refetch(); }} />
                <ButtonDropdown
                  disabled={col.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteCertsModal([...col.selectedItems]);
                  }}
                  items={[{ id: "delete", text: col.selectedItems.length > 1 ? `Delete (${col.selectedItems.length})` : "Delete" }]}
                >
                  Actions
                </ButtonDropdown>
                <Button onClick={() => { setImpCert(""); setImpKey(""); setImpChain(""); setImportOpen(true); }}>
                  Import certificate
                </Button>
                <Button
                  variant="primary"
                  onClick={() => {
                    setDomainName("");
                    setSansText("");
                    setPrivateCaArn("");
                    setReqOpen(true);
                  }}
                >
                  Request certificate
                </Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap">
              <ServiceIcon id="acm" size="md" />
              <span>Certificates</span>
            </span>
          </Header>
        }
      />

      <AwsConfirmDeleteModal
        visible={deleteCertsModal !== null}
        title={`Delete certificate${(deleteCertsModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="certificate"
        resourceNames={(deleteCertsModal ?? []).map((c) => c.DomainName || c.CertificateArn)}
        confirmWord={(deleteCertsModal?.length ?? 0) === 1 ? deleteCertsModal![0].DomainName || "delete" : "delete"}
        loading={busy}
        onDismiss={() => setDeleteCertsModal(null)}
        onConfirm={async () => {
          const items = deleteCertsModal ?? [];
          if (items.length === 0) return;
          await run(`Deleted ${items.length} certificate(s)`, async () => {
            for (const c of items) {
              await awsJson("acm", "CertificateManager", "DeleteCertificate", { CertificateArn: c.CertificateArn }, "1.1", activeRegion);
            }
            col.setSelectedItems([]);
            setDeleteCertsModal(null);
          });
        }}
      />

      <Modal
        visible={importOpen}
        onDismiss={() => setImportOpen(false)}
        header="Import a certificate"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setImportOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!impCert.trim() || !impKey.trim()}
                onClick={() =>
                  void run("Imported certificate", async () => {
                    await awsJson(
                      "acm",
                      "CertificateManager",
                      "ImportCertificate",
                      {
                        Certificate: impCert.trim(),
                        PrivateKey: impKey.trim(),
                        ...(impChain.trim() ? { CertificateChain: impChain.trim() } : {}),
                      },
                      "1.1",
                      activeRegion,
                    );
                    setImportOpen(false);
                  })
                }
              >
                Import
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Certificate body (PEM)">
            <Textarea rows={4} value={impCert} onChange={({ detail }) => setImpCert(detail.value)} placeholder="-----BEGIN CERTIFICATE-----" />
          </FormField>
          <FormField label="Certificate private key (PEM)">
            <Textarea rows={4} value={impKey} onChange={({ detail }) => setImpKey(detail.value)} placeholder="-----BEGIN PRIVATE KEY-----" />
          </FormField>
          <FormField label="Certificate chain (PEM, optional)">
            <Textarea rows={3} value={impChain} onChange={({ detail }) => setImpChain(detail.value)} placeholder="-----BEGIN CERTIFICATE-----" />
          </FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
