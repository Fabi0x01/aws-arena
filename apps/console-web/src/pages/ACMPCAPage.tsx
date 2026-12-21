import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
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
}

const CA_TYPES = [
  { label: "ROOT", value: "ROOT" },
  { label: "SUBORDINATE", value: "SUBORDINATE" },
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
      { id: "type", header: "Type", sortValue: (c) => c.Type || "", cell: (c) => c.Type || "ROOT" },
      { id: "status", header: "Status", sortValue: (c) => c.Status || "", cell: (c) => <StatusIndicator type="success">{c.Status || "ACTIVE"}</StatusIndicator> },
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
  const [createOpen, setCreateOpen] = useState(false);
  const [caType, setCaType] = useState("ROOT");
  const [deleteTarget, setDeleteTarget] = useState<PrivateCA | null>(null);
  const [busy, setBusy] = useState(false);

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  useEffect(() => {
    if (!sel) {
      clearSplitPanel();
      return;
    }
    setSplitPanel({
      header: "Private CA details",
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={2}
            items={[
              { label: "ARN", value: <AwsCopyableValue value={sel.Arn} copyLabel="CA ARN" /> },
              { label: "Type", value: sel.Type || "ROOT" },
              { label: "Status", value: <StatusIndicator type="success">{sel.Status || "ACTIVE"}</StatusIndicator> },
            ]}
          />
          {issuedPem && (
            <Box>
              <Box variant="awsui-key-label">Last issued X.509 certificate (PEM)</Box>
              <AwsCopyableValue value={issuedPem} copyLabel="Certificate PEM" />
            </Box>
          )}
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sel, issuedPem]);

  const handleCreate = async () => {
    setBusy(true);
    try {
      await awsJson("acm-pca", "ACMPrivateCA", "CreateCertificateAuthority", {
        CertificateAuthorityType: caType,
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
      }, "1.1", activeRegion);
      if (issued.CertificateArn) {
        const cert = await awsJson<{ Certificate?: string }>("acm-pca", "ACMPrivateCA", "GetCertificate", {
          CertificateArn: issued.CertificateArn,
        }, "1.1", activeRegion);
        setIssuedPem(cert.Certificate || "");
      }
      notifySuccess("Issued X.509 certificate");
    } catch (e) {
      notifyError("Issue certificate failed", errMsg(e));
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
        description="Provision a self-signed ECDSA P-256 AWS Private Certificate Authority."
        service="acmpca"
        view="cas"
        iconId="acmpca"
        submitLabel="Create CA"
        loading={busy}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
      >
        <Container header={<Header variant="h2">CA mode</Header>}>
          <FormField label="Certificate authority type">
            <Select
              selectedOption={CA_TYPES.find((o) => o.value === caType) ?? CA_TYPES[0]}
              onChange={(e) => setCaType(e.detail.selectedOption.value || "ROOT")}
              options={CA_TYPES}
            />
          </FormField>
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
                <Button disabled={!sel?.Arn} loading={busy} onClick={() => void handleIssue()}>Issue certificate</Button>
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
