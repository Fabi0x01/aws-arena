import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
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
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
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

interface PrivateCA {
  Arn?: string;
  Type?: string;
  Status?: string;
  Serial?: string;
  CertificateAuthorityConfiguration?: {
    KeyAlgorithm?: string;
    SigningAlgorithm?: string;
    Subject?: { CommonName?: string; Organization?: string; Country?: string };
  };
}

const CA_TYPES = [
  { label: "ROOT", value: "ROOT" },
  { label: "SUBORDINATE", value: "SUBORDINATE" },
];
const KEY_ALGS = [
  { label: "EC_prime256v1 (P-256)", value: "EC_prime256v1" },
  { label: "EC_secp384r1 (P-384)", value: "EC_secp384r1" },
  { label: "RSA_2048", value: "RSA_2048" },
  { label: "RSA_4096", value: "RSA_4096" },
];
const REVOCATION_REASONS = [
  { label: "UNSPECIFIED", value: "UNSPECIFIED" },
  { label: "KEY_COMPROMISE", value: "KEY_COMPROMISE" },
  { label: "CESSATION_OF_OPERATION", value: "CESSATION_OF_OPERATION" },
  { label: "SUPERSEDED", value: "SUPERSEDED" },
];

export function ACMPCAPage() {
  useLayoutContentType("table");
  const { activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  const q = useQuery({
    queryKey: ["acm-pca", activeRegion],
    queryFn: () =>
      awsJson<{ CertificateAuthorities?: PrivateCA[] }>(
        "acm-pca",
        "ACMPrivateCA",
        "ListCertificateAuthorities",
        {},
        "1.1",
        activeRegion,
      ),
  });
  const cas = useMemo(() => q.data?.CertificateAuthorities ?? [], [q.data?.CertificateAuthorities]);

  const columns = useMemo<AwsColumnDef<PrivateCA>[]>(
    () => [
      { id: "arn", header: "ARN", alwaysVisible: true, sortValue: (c) => c.Arn || "", cell: (c) => <AwsCopyableValue value={c.Arn} copyLabel="CA ARN" /> },
      { id: "cn", header: "Common name", cell: (c) => c.CertificateAuthorityConfiguration?.Subject?.CommonName || "—" },
      { id: "type", header: "Type", sortValue: (c) => c.Type || "", cell: (c) => c.Type || "ROOT" },
      { id: "status", header: "Status", sortValue: (c) => c.Status || "", cell: (c) => <StatusIndicator type={c.Status === "DISABLED" ? "stopped" : "success"}>{c.Status || "ACTIVE"}</StatusIndicator> },
    ],
    [],
  );

  const col = useAwsCollection<PrivateCA>({
    items: cas,
    columnDefinitions: columns,
    trackBy: (c) => c.Arn || "",
    storageKey: "acmpca.cas",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter private CAs",
    filteringProperties: [
      { key: "arn", propertyLabel: "ARN", getValue: (c) => c.Arn },
      { key: "type", propertyLabel: "Type", getValue: (c) => c.Type },
    ],
    emptyTitle: "No AWS Private Certificate Authorities",
  });

  const sel = col.selectedItems[0];
  const [issuedPem, setIssuedPem] = useState<string>("");
  const [issuedSerial, setIssuedSerial] = useState<string>("");
  const [caCertPem, setCaCertPem] = useState<string>("");
  const [createOpen, setCreateOpen] = useState(false);
  const [caType, setCaType] = useState("ROOT");
  const [keyAlg, setKeyAlg] = useState("EC_prime256v1");
  const [commonName, setCommonName] = useState("AWS Arena Root CA");
  const [org, setOrg] = useState("AWS Arena");
  const [country, setCountry] = useState("US");
  const [issueOpen, setIssueOpen] = useState(false);
  const [csrPem, setCsrPem] = useState("");
  const [leafCN, setLeafCN] = useState("app.internal");
  const [leafSANs, setLeafSANs] = useState("app.internal, www.app.internal");
  const [validityDays, setValidityDays] = useState("365");
  const [revokeOpen, setRevokeOpen] = useState(false);
  const [revokeSerial, setRevokeSerial] = useState("");
  const [revokeReason, setRevokeReason] = useState("KEY_COMPROMISE");
  const [deleteTarget, setDeleteTarget] = useState<PrivateCA | null>(null);
  const [busy, setBusy] = useState(false);

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  useEffect(() => {
    if (!sel?.Arn) { setCaCertPem(""); return; }
    void awsJson<{ Certificate?: string }>("acm-pca", "ACMPrivateCA", "GetCertificateAuthorityCertificate", { CertificateAuthorityArn: sel.Arn }, "1.1", activeRegion)
      .then((r) => setCaCertPem(r.Certificate || ""))
      .catch(() => setCaCertPem(""));
  }, [sel?.Arn, activeRegion]);

  const handleToggleCA = async () => {
    if (!sel?.Arn) return;
    const next = sel.Status === "DISABLED" ? "ACTIVE" : "DISABLED";
    setBusy(true);
    try {
      await awsJson("acm-pca", "ACMPrivateCA", "UpdateCertificateAuthority", { CertificateAuthorityArn: sel.Arn, Status: next }, "1.1", activeRegion);
      notifySuccess(`Private CA set to ${next}`);
      await qc.invalidateQueries({ queryKey: ["acm-pca"] });
    } catch (e) {
      notifyError("Update CA failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (!sel) {
      clearSplitPanel();
      return;
    }
    setSplitPanel({
      header: "Private CA details",
      open: true,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={2}
            items={[
              { label: "ARN", value: <AwsCopyableValue value={sel.Arn} copyLabel="CA ARN" /> },
              { label: "Common name", value: sel.CertificateAuthorityConfiguration?.Subject?.CommonName || "—" },
              { label: "Type", value: sel.Type || "ROOT" },
              { label: "Key algorithm", value: sel.CertificateAuthorityConfiguration?.KeyAlgorithm || "EC_prime256v1" },
              { label: "Status", value: <StatusIndicator type={sel.Status === "DISABLED" ? "stopped" : "success"}>{sel.Status || "ACTIVE"}</StatusIndicator> },
              { label: "Serial", value: sel.Serial || "—" },
            ]}
          />
          <SpaceBetween direction="horizontal" size="xs">
            <Button onClick={() => setIssueOpen(true)}>Issue certificate</Button>
            <Button onClick={() => { setRevokeSerial(issuedSerial); setRevokeOpen(true); }}>Revoke certificate</Button>
            <Button loading={busy} onClick={() => void handleToggleCA()}>
              {sel.Status === "DISABLED" ? "Enable CA" : "Disable CA"}
            </Button>
          </SpaceBetween>
          {caCertPem && (
            <Box>
              <Box variant="awsui-key-label">CA certificate (PEM)</Box>
              <Textarea rows={4} readOnly value={caCertPem} />
            </Box>
          )}
          {issuedPem && (
            <Box>
              <Box variant="awsui-key-label">Last issued X.509 certificate (serial {issuedSerial || "—"})</Box>
              <Textarea rows={5} readOnly value={issuedPem} />
            </Box>
          )}
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sel, issuedPem, issuedSerial, caCertPem, busy]);

  const handleCreate = async () => {
    setBusy(true);
    try {
      await awsJson("acm-pca", "ACMPrivateCA", "CreateCertificateAuthority", {
        CertificateAuthorityType: caType,
        CertificateAuthorityConfiguration: {
          KeyAlgorithm: keyAlg,
          SigningAlgorithm: keyAlg.startsWith("RSA") ? "SHA256WITHRSA" : "SHA256WITHECDSA",
          Subject: { CommonName: commonName, Organization: org, Country: country },
        },
      }, "1.1", activeRegion);
      notifySuccess(`Created ${caType} Private CA`);
      setCreateOpen(false);
      await qc.invalidateQueries({ queryKey: ["acm-pca"] });
    } catch (e) {
      notifyError("Create Private CA failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleIssue = async () => {
    if (!sel?.Arn) return;
    setBusy(true);
    try {
      const issued = await awsJson<{ CertificateArn?: string }>("acm-pca", "ACMPrivateCA", "IssueCertificate", {
        CertificateAuthorityArn: sel.Arn,
        Csr: csrPem.trim() || undefined,
        CommonName: leafCN.trim() || "app.internal",
        SubjectAltNames: leafSANs.split(",").map((s) => s.trim()).filter(Boolean),
        Validity: { Value: Math.max(1, parseInt(validityDays || "365", 10) || 365), Type: "DAYS" },
      }, "1.1", activeRegion);
      if (issued.CertificateArn) {
        const cert = await awsJson<{ Certificate?: string; Serial?: string }>("acm-pca", "ACMPrivateCA", "GetCertificate", {
          CertificateArn: issued.CertificateArn,
        }, "1.1", activeRegion);
        setIssuedPem(cert.Certificate || "");
        setIssuedSerial(cert.Serial || "");
      }
      setIssueOpen(false);
      notifySuccess("Issued signed X.509 certificate");
    } catch (e) {
      notifyError("Issue certificate failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleRevoke = async () => {
    if (!sel?.Arn || !revokeSerial.trim()) return;
    setBusy(true);
    try {
      await awsJson("acm-pca", "ACMPrivateCA", "RevokeCertificate", {
        CertificateAuthorityArn: sel.Arn,
        CertificateSerial: revokeSerial.trim(),
        RevocationReason: revokeReason,
      }, "1.1", activeRegion);
      notifySuccess(`Revoked certificate serial ${revokeSerial.trim()}`);
      setRevokeOpen(false);
    } catch (e) {
      notifyError("Revoke certificate failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    if (!deleteTarget?.Arn) return;
    setBusy(true);
    try {
      await awsJson("acm-pca", "ACMPrivateCA", "DeleteCertificateAuthority", {
        CertificateAuthorityArn: deleteTarget.Arn,
      }, "1.1", activeRegion);
      notifySuccess("Deleted Private CA");
      setDeleteTarget(null);
      await qc.invalidateQueries({ queryKey: ["acm-pca"] });
    } catch (e) {
      notifyError("Delete Private CA failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create private CA"
        description="Provision a real self-signed AWS Private Certificate Authority with persisted signing key."
        service="acmpca"
        view="cas"
        iconId="acmpca"
        submitLabel="Create CA"
        loading={busy}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
      >
        <Container header={<Header variant="h2">CA configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Certificate authority type">
              <Select
                selectedOption={CA_TYPES.find((o) => o.value === caType) ?? CA_TYPES[0]}
                onChange={(e) => setCaType(e.detail.selectedOption.value || "ROOT")}
                options={CA_TYPES}
              />
            </FormField>
            <FormField label="Key algorithm">
              <Select
                selectedOption={KEY_ALGS.find((o) => o.value === keyAlg) ?? KEY_ALGS[0]}
                onChange={(e) => setKeyAlg(e.detail.selectedOption.value || "EC_prime256v1")}
                options={KEY_ALGS}
              />
            </FormField>
            <FormField label="Common name (CN)"><Input value={commonName} onChange={({ detail }) => setCommonName(detail.value)} /></FormField>
            <FormField label="Organization (O)"><Input value={org} onChange={({ detail }) => setOrg(detail.value)} /></FormField>
            <FormField label="Country (C)"><Input value={country} onChange={({ detail }) => setCountry(detail.value)} /></FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {q.isError && <AccessDeniedAlert error={q.error} />}
      <Table
        {...col.tableProps}
        header={
          <Header
            counter={`(${cas.length})`}
            info={<AwsInfoLink service="acmpca" view="cas" ariaLabel="Private CA info" />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button onClick={() => void q.refetch()} iconName="refresh" ariaLabel="Refresh" />
                <Button disabled={!sel?.Arn} onClick={() => setIssueOpen(true)}>Issue certificate</Button>
                <Button disabled={!sel?.Arn} onClick={() => sel && setDeleteTarget(sel)}>Delete</Button>
                <Button variant="primary" onClick={() => setCreateOpen(true)}>Create private CA</Button>
              </SpaceBetween>
            }
          >
            <SpaceBetween direction="horizontal" size="xs" alignItems="center">
              <ServiceIcon id="acmpca" size="sm" />
              <span>Private Certificate Authorities</span>
            </SpaceBetween>
          </Header>
        }
      />
      <Modal
        visible={issueOpen}
        onDismiss={() => setIssueOpen(false)}
        header="Issue signed X.509 certificate"
        footer={<SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setIssueOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => void handleIssue()}>Issue</Button></SpaceBetween>}
      >
        <SpaceBetween size="m">
          <FormField label="CSR (PEM) - optional" description="Leave blank to generate a quick leaf certificate with the CN and SANs below.">
            <Textarea rows={4} value={csrPem} onChange={({ detail }) => setCsrPem(detail.value)} placeholder="-----BEGIN CERTIFICATE REQUEST-----" />
          </FormField>
          <FormField label="Common name"><Input value={leafCN} onChange={({ detail }) => setLeafCN(detail.value)} /></FormField>
          <FormField label="SANs (comma-separated)"><Input value={leafSANs} onChange={({ detail }) => setLeafSANs(detail.value)} /></FormField>
          <FormField label="Validity (days)"><Input type="number" value={validityDays} onChange={({ detail }) => setValidityDays(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>
      <Modal
        visible={revokeOpen}
        onDismiss={() => setRevokeOpen(false)}
        header="Revoke certificate"
        footer={<SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setRevokeOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} disabled={!revokeSerial.trim()} onClick={() => void handleRevoke()}>Revoke</Button></SpaceBetween>}
      >
        <SpaceBetween size="m">
          <FormField label="Certificate serial (hex)"><Input value={revokeSerial} onChange={({ detail }) => setRevokeSerial(detail.value)} /></FormField>
          <FormField label="Revocation reason">
            <Select selectedOption={REVOCATION_REASONS.find((o) => o.value === revokeReason) ?? REVOCATION_REASONS[0]} onChange={({ detail }) => setRevokeReason(detail.selectedOption.value || "UNSPECIFIED")} options={REVOCATION_REASONS} />
          </FormField>
        </SpaceBetween>
      </Modal>
      <AwsConfirmDeleteModal
        visible={deleteTarget !== null}
        title="Delete private CA"
        resourceType="certificate authority"
        resourceNames={deleteTarget?.Arn ? [deleteTarget.Arn] : []}
        loading={busy}
        onDismiss={() => setDeleteTarget(null)}
        onConfirm={() => void handleDelete()}
      />
    </SpaceBetween>
  );
}
