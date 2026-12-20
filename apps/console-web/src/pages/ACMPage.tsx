import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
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
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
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

  const col = useResourceCollection({
    items: certs,
    filterText: (c) => `${c.DomainName || ""} ${c.CertificateArn} ${c.Status || ""}`,
    resetKey: activeRegion,
  });

  const [selectedArn, setSelectedArn] = useState<string | null>(null);
  const [selectedZoneId, setSelectedZoneId] = useState<string>("");
  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;
  const lastArnRef = useRef<string | null>(null);

  const [reqOpen, setReqOpen] = useState(false);
  const [domainName, setDomainName] = useState("");
  const [sansText, setSansText] = useState("");
  const [busy, setBusy] = useState(false);

  const selectedCert = selectedArn ? certs.find((c) => c.CertificateArn === selectedArn) ?? null : null;

  useEffect(() => {
    setSelectedArn(null);
    setReqOpen(false);
    lastArnRef.current = null;
    clearSplitPanel();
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
              {
                label: "ARN",
                value: (
                  <CopyToClipboard
                    variant="inline"
                    textToCopy={selectedCert.CertificateArn}
                    copyButtonText={selectedCert.CertificateArn}
                    copySuccessText="Copied"
                    copyErrorText="Failed"
                  />
                ),
              },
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
              {
                id: "cname",
                header: "CNAME name",
                cell: (o) => <span className="aws-mono">{o.ResourceRecord?.Name || "—"}</span>,
              },
              {
                id: "val",
                header: "CNAME value",
                cell: (o) => <span className="aws-mono">{o.ResourceRecord?.Value || "—"}</span>,
              },
            ]}
            empty={<Box>No DNS validation records.</Box>}
          />
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedCert, zones, selectedZoneId, activeRegion, busy, panelOpenNonce]);

  const errEntries = Object.entries(q.data?.errors ?? {});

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
        loading={q.isLoading}
        selectionType="single"
        selectedItems={selectedCert ? certs.filter((c) => c.CertificateArn === selectedCert.CertificateArn) : []}
        onSelectionChange={({ detail }) => {
          const next = detail.selectedItems[0]?.CertificateArn || null;
          setSelectedArn(next);
          if (next) {
            lastArnRef.current = null;
            setPanelOpenNonce((n) => n + 1);
          }
        }}
        trackBy="CertificateArn"
        header={
          <Header
            variant="h1"
            counter={`(${col.filteredItems.length}/${certs.length})`}
            description="Request public TLS certificates and validate with one click using Route 53."
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => { void q.refetch(); void zonesQ.refetch(); }} />
                <Button
                  disabled={!selectedCert || busy}
                  onClick={() =>
                    selectedCert &&
                    run(`Deleted certificate ${selectedCert.DomainName || selectedCert.CertificateArn}`, async () => {
                      await awsJson("acm", "CertificateManager", "DeleteCertificate", {
                        CertificateArn: selectedCert.CertificateArn,
                      }, "1.1", activeRegion);
                      setSelectedArn(null);
                    })
                  }
                >
                  Delete
                </Button>
                <Button
                  variant="primary"
                  onClick={() => {
                    setDomainName("");
                    setSansText("");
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
        filter={col.filterControl("Filter certificates")}
        pagination={col.paginationControl()}
        preferences={col.preferencesControl()}
        items={col.pageItems}
        columnDefinitions={[
          {
            id: "domain",
            header: "Domain name",
            cell: (c) => (
              <ResourceLabel type="certificate">
                <Link
                  onFollow={(ev) => {
                    ev.preventDefault();
                    setSelectedArn(c.CertificateArn);
                    lastArnRef.current = null;
                    setPanelOpenNonce((n) => n + 1);
                  }}
                >
                  {c.DomainName || c.CertificateArn}
                </Link>
              </ResourceLabel>
            ),
          },
          { id: "status", header: "Status", cell: (c) => certStatusBadge(c.Status) },
          { id: "type", header: "Type", cell: (c) => c.Type || "AMAZON_ISSUED" },
          {
            id: "method",
            header: "Validation method",
            cell: (c) => c.DomainValidationOptions?.[0]?.ValidationMethod || "DNS",
          },
          { id: "arn", header: "Certificate ARN", cell: (c) => <span className="aws-mono">{c.CertificateArn}</span> },
        ]}
        empty={<Box textAlign="center">No certificates in {activeRegion}.</Box>}
      />

      <Modal
        visible={reqOpen}
        onDismiss={() => setReqOpen(false)}
        header="Request a public certificate"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setReqOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!domainName.trim()}
                onClick={() =>
                  run(`Requested certificate for ${domainName.trim()}`, async () => {
                    const sans = sansText
                      .split(/\r?\n/)
                      .map((s) => s.trim())
                      .filter(Boolean);
                    await awsJson(
                      "acm",
                      "CertificateManager",
                      "RequestCertificate",
                      {
                        DomainName: domainName.trim(),
                        ValidationMethod: "DNS",
                        ...(sans.length > 0 ? { SubjectAlternativeNames: sans } : {}),
                      },
                      "1.1",
                      activeRegion,
                    );
                    setReqOpen(false);
                  })
                }
              >
                Request
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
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
              rows={3}
              value={sansText}
              onChange={({ detail }) => setSansText(detail.value)}
              placeholder="*.arena.example.com"
            />
          </FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
