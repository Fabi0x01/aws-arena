import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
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
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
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

  const q = useQuery({
    queryKey: ["guardduty-overview", activeRegion],
    queryFn: () => fetchGuardDutyOverview(activeRegion),
  });
  const detectors = q.data?.detectors ?? [];
  const findings = q.data?.findings ?? [];

  const detCol = useResourceCollection({
    items: detectors,
    filterText: (d) => `${d.detectorId} ${d.status || ""}`,
    resetKey: activeRegion,
  });
  const findCol = useResourceCollection({
    items: findings,
    filterText: (f) => `${f.type || ""} ${f.title || ""} ${f.id}`,
    resetKey: activeRegion,
  });

  const [selectedFindingId, setSelectedFindingId] = useState<string | null>(null);
  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;
  const lastFindingRef = useRef<string | null>(null);
  const [selectedDet, setSelectedDet] = useState<GuardDutyDetector | null>(null);
  const [sampleOpen, setSampleOpen] = useState(false);
  const [sampleType, setSampleType] = useState(SAMPLE_TYPES[0].value);
  const [editDet, setEditDet] = useState<GuardDutyDetector | null>(null);
  const [freq, setFreq] = useState("FIFTEEN_MINUTES");
  const [busy, setBusy] = useState(false);

  const selectedFinding = selectedFindingId ? findings.find((f) => f.id === selectedFindingId) ?? null : null;

  useEffect(() => {
    setSelectedFindingId(null);
    setSelectedDet(null);
    setSampleOpen(false);
    setEditDet(null);
    lastFindingRef.current = null;
    clearSplitPanel();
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
              { label: "Detector", value: <span className="aws-mono">{selectedFinding.detectorId || "—"}</span> },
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
          loading={q.isLoading}
          selectionType="single"
          selectedItems={selectedDet ? detectors.filter((d) => d.detectorId === selectedDet.detectorId) : []}
          onSelectionChange={({ detail }) => setSelectedDet(detail.selectedItems[0] || null)}
          trackBy="detectorId"
          header={
            <Header
              variant="h1"
              counter={`(${detCol.filteredItems.length}/${detectors.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => q.refetch()} />
                  <Button
                    disabled={!selectedDet || busy}
                    onClick={() => {
                      if (!selectedDet) return;
                      setFreq(selectedDet.findingPublishingFrequency || "SIX_HOURS");
                      setEditDet(selectedDet);
                    }}
                  >
                    Edit frequency
                  </Button>
                  <Button
                    disabled={!selectedDet || busy}
                    onClick={() =>
                      selectedDet &&
                      run(`Deleted detector ${selectedDet.detectorId}`, async () => {
                        await awsRest("guardduty", "DeleteDetector", "DELETE", `/detector/${encodeURIComponent(selectedDet.detectorId)}`, { region: activeRegion });
                        setSelectedDet(null);
                      })
                    }
                  >
                    Delete
                  </Button>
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
          filter={detCol.filterControl("Filter detectors")}
          pagination={detCol.paginationControl()}
          preferences={detCol.preferencesControl()}
          items={detCol.pageItems}
          columnDefinitions={[
            { id: "id", header: "Detector ID", cell: (d) => <ResourceLabel type="detector" name={d.detectorId} /> },
            { id: "st", header: "Status", cell: (d) => <StatusIndicator type={d.status === "ENABLED" ? "success" : "stopped"}>{d.status || "ENABLED"}</StatusIndicator> },
            { id: "freq", header: "Publishing frequency", cell: (d) => d.findingPublishingFrequency || "SIX_HOURS" },
            { id: "created", header: "Created at", cell: (d) => d.createdAt || "—" },
          ]}
          empty={<Box textAlign="center">No GuardDuty detectors enabled in {activeRegion}.</Box>}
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
      </SpaceBetween>
    );
  }

  const activeDetectorId = detectors[0]?.detectorId || "";

  return (
    <SpaceBetween size="l">
      {errorBanner}
      <Table<GuardDutyFinding>
        loading={q.isLoading}
        selectionType="single"
        selectedItems={selectedFinding ? findings.filter((f) => f.id === selectedFinding.id) : []}
        onSelectionChange={({ detail }) => {
          const next = detail.selectedItems[0]?.id || null;
          setSelectedFindingId(next);
          if (next) {
            lastFindingRef.current = null;
            setPanelOpenNonce((n) => n + 1);
          }
        }}
        trackBy="id"
        header={
          <Header
            variant="h1"
            counter={`(${findCol.filteredItems.length}/${findings.length})`}
            description={activeDetectorId ? `Detector: ${activeDetectorId} (${detectors[0]?.status || "ENABLED"})` : undefined}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <Button
                  disabled={!selectedFinding || !selectedFinding.detectorId || busy}
                  onClick={() => {
                    if (!selectedFinding?.detectorId) return;
                    const arch = Boolean(selectedFinding.service?.archived);
                    const path = `/detector/${encodeURIComponent(selectedFinding.detectorId)}/findings/${arch ? "unarchive" : "archive"}`;
                    void run(arch ? "Unarchived finding" : "Archived finding", () =>
                      awsRest("guardduty", arch ? "UnarchiveFindings" : "ArchiveFindings", "POST", path, {
                        body: { findingIds: [selectedFinding.id] },
                        region: activeRegion,
                      }),
                    );
                  }}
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
        filter={findCol.filterControl("Filter findings")}
        pagination={findCol.paginationControl()}
        preferences={findCol.preferencesControl()}
        items={findCol.pageItems}
        columnDefinitions={[
          { id: "sev", header: "Severity", cell: (f) => severityBadge(f.severity) },
          {
            id: "type",
            header: "Type",
            cell: (f) => (
              <ResourceLabel type="finding">
                <Link
                  onFollow={() => {
                    setSelectedFindingId(f.id);
                    lastFindingRef.current = null;
                    setPanelOpenNonce((n) => n + 1);
                  }}
                >
                  {f.type || f.id}
                </Link>
              </ResourceLabel>
            ),
          },
          { id: "title", header: "Title", cell: (f) => f.title || "—" },
          { id: "st", header: "Status", cell: (f) => (f.service?.archived ? "Archived" : "Active") },
          { id: "upd", header: "Updated", cell: (f) => f.updatedAt || "—" },
        ]}
        empty={<Box textAlign="center">{activeDetectorId ? "No findings recorded yet. Generate sample findings to inspect." : "Enable a detector in Detectors & settings first."}</Box>}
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
