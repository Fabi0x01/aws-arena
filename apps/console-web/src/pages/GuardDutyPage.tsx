import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { fetchGuardDutyOverview, type GuardDutyDetector, type GuardDutyFinding } from "../api";
import { awsRest, prettyJson } from "../awsClient";
import { ResourceLabel } from "../components/ResourceTable";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

const SAMPLE_TYPES = [
  { label: "UnauthorizedAccess:EC2/SSHBruteForce", value: "UnauthorizedAccess:EC2/SSHBruteForce" },
  { label: "Recon:EC2/PortProbeUnprotectedPort", value: "Recon:EC2/PortProbeUnprotectedPort" },
  { label: "UnauthorizedAccess:IAMUser/InstanceCredentialExfiltration.OutsideAWS", value: "UnauthorizedAccess:IAMUser/InstanceCredentialExfiltration.OutsideAWS" },
  { label: "Impact:S3/AnomalousBehavior.Delete", value: "Impact:S3/AnomalousBehavior.Delete" },
];

function severityBadge(sev?: number) {
  const n = sev ?? 0;
  if (n >= 7) return <StatusIndicator type="error">High ({n})</StatusIndicator>;
  if (n >= 4) return <StatusIndicator type="warning">Medium ({n})</StatusIndicator>;
  return <StatusIndicator type="info">Low ({n})</StatusIndicator>;
}

export function GuardDutyPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel, splitPanelOpen } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "detectors" ? "detectors" : "findings";
  useLayoutContentType("table");

  const q = useQuery({
    queryKey: ["guardduty-overview", activeRegion],
    queryFn: () => fetchGuardDutyOverview(activeRegion),
  });
  const detectors = q.data?.detectors ?? [];
  const findings = q.data?.findings ?? [];

  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;
  const lastFindingRef = useRef<string | null>(null);
  const selectFindingRef = useRef<((items: readonly GuardDutyFinding[]) => void) | null>(null);

  const [sampleOpen, setSampleOpen] = useState(false);
  const [sampleType, setSampleType] = useState(SAMPLE_TYPES[0].value);
  const [editDet, setEditDet] = useState<GuardDutyDetector | null>(null);
  const [freq, setFreq] = useState("FIFTEEN_MINUTES");
  const [deleteDetsModal, setDeleteDetsModal] = useState<GuardDutyDetector[] | null>(null);
  const [busy, setBusy] = useState(false);

  const detColumns = useMemo<AwsColumnDef<GuardDutyDetector>[]>(
    () => [
      { id: "id", header: "Detector ID", alwaysVisible: true, sortValue: (d) => d.detectorId, cell: (d) => <ResourceLabel type="detector"><AwsCopyableValue value={d.detectorId} copyLabel="Detector ID" /></ResourceLabel> },
      { id: "st", header: "Status", sortValue: (d) => d.status || "ENABLED", cell: (d) => <StatusIndicator type={d.status === "ENABLED" ? "success" : "stopped"}>{d.status || "ENABLED"}</StatusIndicator> },
      { id: "freq", header: "Publishing frequency", sortValue: (d) => d.findingPublishingFrequency || "SIX_HOURS", cell: (d) => d.findingPublishingFrequency || "SIX_HOURS" },
      { id: "created", header: "Created at", sortValue: (d) => d.createdAt || "", cell: (d) => d.createdAt || "—" },
    ],
    [],
  );

  const findColumns = useMemo<AwsColumnDef<GuardDutyFinding>[]>(
    () => [
      { id: "sev", header: "Severity", sortValue: (f) => f.severity ?? 0, cell: (f) => severityBadge(f.severity) },
      {
        id: "type",
        header: "Type",
        alwaysVisible: true,
        sortValue: (f) => f.type || f.id,
        cell: (f) => (
          <ResourceLabel type="finding">
            <Link
              onFollow={() => {
                selectFindingRef.current?.([f]);
                lastFindingRef.current = null;
                setPanelOpenNonce((n) => n + 1);
              }}
            >
              {f.type || f.id}
            </Link>
          </ResourceLabel>
        ),
      },
      { id: "title", header: "Title", sortValue: (f) => f.title || "", cell: (f) => f.title || "—" },
      { id: "st", header: "Status", sortValue: (f) => (f.service?.archived ? "Archived" : "Active"), cell: (f) => (f.service?.archived ? "Archived" : "Active") },
      { id: "upd", header: "Updated", sortValue: (f) => f.updatedAt || "", cell: (f) => f.updatedAt || "—" },
    ],
    [],
  );

  const detCol = useAwsCollection<GuardDutyDetector>({
    items: detectors,
    columnDefinitions: detColumns,
    trackBy: (d) => d.detectorId,
    storageKey: "guardduty.detectors",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter detectors",
    filteringProperties: [
      { key: "id", propertyLabel: "Detector ID", getValue: (d) => d.detectorId },
      { key: "status", propertyLabel: "Status", getValue: (d) => d.status || "ENABLED" },
      { key: "frequency", propertyLabel: "Publishing frequency", getValue: (d) => d.findingPublishingFrequency },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No detectors",
    emptySubtitle: `No GuardDuty detectors enabled in ${activeRegion}.`,
    tableLabel: "GuardDuty detectors",
  });

  const findCol = useAwsCollection<GuardDutyFinding>({
    items: findings,
    columnDefinitions: findColumns,
    trackBy: (f) => f.id,
    storageKey: "guardduty.findings",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter findings",
    filteringProperties: [
      { key: "type", propertyLabel: "Type", getValue: (f) => f.type },
      { key: "title", propertyLabel: "Title", getValue: (f) => f.title },
      { key: "status", propertyLabel: "Status", getValue: (f) => (f.service?.archived ? "Archived" : "Active") },
      { key: "severity", propertyLabel: "Severity", getValue: (f) => ((f.severity ?? 0) >= 7 ? "High" : (f.severity ?? 0) >= 4 ? "Medium" : "Low") },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No findings",
    emptySubtitle: "No findings recorded yet.",
    tableLabel: "GuardDuty findings",
  });
  selectFindingRef.current = findCol.setSelectedItems;

  const selectedFinding = findCol.selectedItems.length === 1 ? findCol.selectedItems[0] : null;
  const selectedDet = detCol.selectedItems.length === 1 ? detCol.selectedItems[0] : null;

  useEffect(() => {
    findCol.setSelectedItems([]);
    detCol.setSelectedItems([]);
    setSampleOpen(false);
    setEditDet(null);
    lastFindingRef.current = null;
    clearSplitPanel();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeRegion, view, clearSplitPanel]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      await qc.invalidateQueries({ queryKey: ["guardduty-overview"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (view !== "findings" || !selectedFinding) {
      if (view === "findings") {
        lastFindingRef.current = null;
        clearSplitPanel();
      }
      return;
    }
    const isNew = lastFindingRef.current !== selectedFinding.id;
    lastFindingRef.current = selectedFinding.id;
    const raw = prettyJson(selectedFinding);
    setSplitPanel({
      open: isNew ? true : splitOpenRef.current,
      header: `Finding: ${selectedFinding.type || selectedFinding.id}`,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Severity", value: severityBadge(selectedFinding.severity) },
              { label: "Status", value: selectedFinding.service?.archived ? "Archived" : "Active" },
              { label: "Detector", value: <AwsCopyableValue value={selectedFinding.detectorId} copyLabel="Detector ID" /> },
            ]}
          />
          {selectedFinding.description && <Box>{selectedFinding.description}</Box>}
          <CopyToClipboard textToCopy={raw} copyButtonText="Copy JSON" copySuccessText="Copied" copyErrorText="Failed" />
          <pre className="aws-mono" style={{ margin: 0, fontSize: 12, overflowX: "auto", maxHeight: 320 }}>{raw}</pre>
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, selectedFinding, panelOpenNonce]);

  const errEntries = Object.entries(q.data?.errors ?? {});
  const errorBanner = (
    <>
      {q.isError && <Alert type="error">{String(q.error)}</Alert>}
      {q.data?.truncated && (
        <Alert type="info">Results truncated to the first batch; inspect via AWS CLI for complete findings.</Alert>
      )}
      {errEntries.length > 0 && (
        <Alert type="warning" header="GuardDuty reported errors">
          {errEntries.map(([k, v]) => (
            <div key={k}><strong>{k}:</strong> {v}</div>
          ))}
        </Alert>
      )}
    </>
  );

  if (view === "detectors") {
    return (
      <SpaceBetween size="l">
        {errorBanner}
        <Table<GuardDutyDetector>
          {...detCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={detCol.headerCounter}
              info={<AwsInfoLink service="guardduty" view="detectors" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => q.refetch()} />
                  <ButtonDropdown
                    disabled={detCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "edit" && selectedDet) {
                        setFreq(selectedDet.findingPublishingFrequency || "SIX_HOURS");
                        setEditDet(selectedDet);
                      } else if (detail.id === "delete") {
                        setDeleteDetsModal([...detCol.selectedItems]);
                      }
                    }}
                    items={[
                      { id: "edit", text: "Edit frequency", disabled: !selectedDet },
                      { id: "delete", text: detCol.selectedItems.length > 1 ? `Delete (${detCol.selectedItems.length})` : "Delete" },
                    ]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button
                    variant="primary"
                    loading={busy}
                    onClick={() =>
                      run("Created GuardDuty detector", () =>
                        awsRest("guardduty", "CreateDetector", "POST", "/detector", { body: { enable: true, findingPublishingFrequency: "SIX_HOURS" }, region: activeRegion }),
                      )
                    }
                  >
                    Create detector
                  </Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="guardduty" size="md" /><span>Detectors</span></span>
            </Header>
          }
        />
        <Modal
          visible={Boolean(editDet)}
          onDismiss={() => setEditDet(null)}
          header={`Update detector ${editDet?.detectorId || ""}`}
          footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setEditDet(null)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => editDet && run("Updated detector", async () => { await awsRest("guardduty", "UpdateDetector", "POST", `/detector/${encodeURIComponent(editDet.detectorId)}`, { body: { enable: true, findingPublishingFrequency: freq }, region: activeRegion }); setEditDet(null); })}>Save</Button></SpaceBetween></Box>}
        >
          <FormField label="Finding publishing frequency">
            <Select
              selectedOption={{ label: freq, value: freq }}
              onChange={({ detail }) => setFreq(detail.selectedOption.value || "FIFTEEN_MINUTES")}
              options={["FIFTEEN_MINUTES", "ONE_HOUR", "SIX_HOURS"].map((v) => ({ label: v, value: v }))}
            />
          </FormField>
        </Modal>
        <AwsConfirmDeleteModal
          visible={deleteDetsModal !== null}
          title={`Delete detector${(deleteDetsModal?.length ?? 0) === 1 ? "" : "s"}`}
          resourceType="detector"
          resourceNames={(deleteDetsModal ?? []).map((d) => d.detectorId)}
          confirmWord={(deleteDetsModal?.length ?? 0) === 1 ? deleteDetsModal![0].detectorId : "delete"}
          loading={busy}
          onDismiss={() => setDeleteDetsModal(null)}
          onConfirm={async () => {
            const items = deleteDetsModal ?? [];
            if (items.length === 0) return;
            await run(`Deleted ${items.length} detector(s)`, async () => {
              for (const d of items) {
                await awsRest("guardduty", "DeleteDetector", "DELETE", `/detector/${encodeURIComponent(d.detectorId)}`, { region: activeRegion });
              }
              detCol.setSelectedItems([]);
              setDeleteDetsModal(null);
            });
          }}
        />
      </SpaceBetween>
    );
  }

  const activeDetectorId = detectors[0]?.detectorId || "";
  const bulkArchive = async (archive: boolean) => {
    const grouped = new Map<string, string[]>();
    for (const f of findCol.selectedItems) {
      if (!f.detectorId) continue;
      grouped.set(f.detectorId, [...(grouped.get(f.detectorId) ?? []), f.id]);
    }
    await run(archive ? "Archived finding(s)" : "Unarchived finding(s)", async () => {
      for (const [detId, ids] of grouped.entries()) {
        const path = `/detector/${encodeURIComponent(detId)}/findings/${archive ? "archive" : "unarchive"}`;
        await awsRest("guardduty", archive ? "ArchiveFindings" : "UnarchiveFindings", "POST", path, {
          body: { findingIds: ids },
          region: activeRegion,
        });
      }
    });
  };

  return (
    <SpaceBetween size="l">
      {errorBanner}
      <Table<GuardDutyFinding>
        {...findCol.tableProps}
        stickyHeader={false}
        onSelectionChange={({ detail }) => {
          findCol.setSelectedItems(detail.selectedItems);
          if (detail.selectedItems.length === 1) {
            lastFindingRef.current = null;
            setPanelOpenNonce((n) => n + 1);
          }
        }}
        header={
          <Header
            variant="h1"
            counter={findCol.headerCounter}
            info={<AwsInfoLink service="guardduty" view="findings" />}
            description={activeDetectorId ? `Detector: ${activeDetectorId} (${detectors[0]?.status || "ENABLED"})` : undefined}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <Button
                  disabled={findCol.selectedItems.length === 0 || busy}
                  onClick={() => void bulkArchive(!selectedFinding?.service?.archived)}
                >
                  {selectedFinding?.service?.archived ? "Unarchive" : "Archive"}
                </Button>
                <Button
                  variant="primary"
                  disabled={!activeDetectorId || busy}
                  onClick={() => setSampleOpen(true)}
                >
                  Generate sample findings
                </Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="guardduty" size="md" /><span>Findings</span></span>
          </Header>
        }
      />
      <Modal
        visible={sampleOpen}
        onDismiss={() => setSampleOpen(false)}
        header="Generate sample GuardDuty findings"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setSampleOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => activeDetectorId && run("Generated sample finding", async () => { await awsRest("guardduty", "CreateSampleFindings", "POST", `/detector/${encodeURIComponent(activeDetectorId)}/findings/create`, { body: { findingTypes: [sampleType] }, region: activeRegion }); setSampleOpen(false); })}>Generate</Button></SpaceBetween></Box>}
      >
        <FormField label="Finding type">
          <Select
            selectedOption={SAMPLE_TYPES.find((t) => t.value === sampleType) ?? SAMPLE_TYPES[0]}
            onChange={({ detail }) => setSampleType(detail.selectedOption.value || SAMPLE_TYPES[0].value)}
            options={SAMPLE_TYPES}
          />
        </FormField>
      </Modal>
    </SpaceBetween>
  );
}
