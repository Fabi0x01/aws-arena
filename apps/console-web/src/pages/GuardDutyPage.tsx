import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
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
import Toggle from "@cloudscape-design/components/toggle";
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

interface GDFeature {
  name: string;
  status: string;
}

interface GDFilterRow {
  name: string;
  action?: string;
  description?: string;
  rank?: number;
}

interface GDIPSetRow {
  ipSetId: string;
  name?: string;
  format?: string;
  location?: string;
  status?: string;
}

const SAMPLE_TYPES = [
  { label: "UnauthorizedAccess:EC2/SSHBruteForce", value: "UnauthorizedAccess:EC2/SSHBruteForce" },
  { label: "Recon:EC2/PortProbeUnprotectedPort", value: "Recon:EC2/PortProbeUnprotectedPort" },
  { label: "UnauthorizedAccess:IAMUser/InstanceCredentialExfiltration.OutsideAWS", value: "UnauthorizedAccess:IAMUser/InstanceCredentialExfiltration.OutsideAWS" },
  { label: "Impact:S3/AnomalousBehavior.Delete", value: "Impact:S3/AnomalousBehavior.Delete" },
];

const IPSET_FORMATS = ["TXT", "STIX", "OTX_CSV", "ALIEN_VAULT", "PROOF_POINT", "FIRE_EYE"].map((v) => ({ label: v, value: v }));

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
  const view =
    route.view === "detectors"
      ? "detectors"
      : route.view === "filters"
        ? "filters"
        : route.view === "ip-sets"
          ? "ip-sets"
          : "findings";
  useLayoutContentType("table");

  const q = useQuery({
    queryKey: ["guardduty-overview", activeRegion],
    queryFn: () => fetchGuardDutyOverview(activeRegion),
  });
  const detectors = q.data?.detectors ?? [];
  const findings = q.data?.findings ?? [];
  const activeDetectorId = detectors[0]?.detectorId || "";

  const filtersQ = useQuery({
    queryKey: ["guardduty-filters", activeRegion, activeDetectorId],
    queryFn: async () => {
      const list = await awsRest<{ filterNames?: string[] }>(
        "guardduty",
        "ListFilters",
        "GET",
        `/detector/${encodeURIComponent(activeDetectorId)}/filter`,
        { region: activeRegion, parseJson: true },
      );
      const rows: GDFilterRow[] = [];
      for (const name of list.filterNames ?? []) {
        const f = await awsRest<GDFilterRow>(
          "guardduty",
          "GetFilter",
          "GET",
          `/detector/${encodeURIComponent(activeDetectorId)}/filter/${encodeURIComponent(name)}`,
          { region: activeRegion, parseJson: true },
        );
        rows.push({ ...f, name: f.name || name });
      }
      return rows;
    },
    enabled: Boolean(activeDetectorId) && view === "filters",
  });

  const ipSetsQ = useQuery({
    queryKey: ["guardduty-ipsets", activeRegion, activeDetectorId],
    queryFn: async () => {
      const list = await awsRest<{ ipSetIds?: string[] }>(
        "guardduty",
        "ListIPSets",
        "GET",
        `/detector/${encodeURIComponent(activeDetectorId)}/ipset`,
        { region: activeRegion, parseJson: true },
      );
      const rows: GDIPSetRow[] = [];
      for (const id of list.ipSetIds ?? []) {
        const ip = await awsRest<GDIPSetRow>(
          "guardduty",
          "GetIPSet",
          "GET",
          `/detector/${encodeURIComponent(activeDetectorId)}/ipset/${encodeURIComponent(id)}`,
          { region: activeRegion, parseJson: true },
        );
        rows.push({ ...ip, ipSetId: ip.ipSetId || id });
      }
      return rows;
    },
    enabled: Boolean(activeDetectorId) && view === "ip-sets",
  });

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

  const [filterModalOpen, setFilterModalOpen] = useState(false);
  const [filterName, setFilterName] = useState("");
  const [filterAction, setFilterAction] = useState("ARCHIVE");
  const [filterDesc, setFilterDesc] = useState("");
  const [deleteFilterRow, setDeleteFilterRow] = useState<GDFilterRow | null>(null);

  const [ipSetModalOpen, setIpSetModalOpen] = useState(false);
  const [ipSetName, setIpSetName] = useState("");
  const [ipSetFormat, setIpSetFormat] = useState("TXT");
  const [ipSetLocation, setIpSetLocation] = useState("");
  const [ipSetActivate, setIpSetActivate] = useState(true);
  const [deleteIPSetRow, setDeleteIPSetRow] = useState<GDIPSetRow | null>(null);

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

  const filterColumns = useMemo<AwsColumnDef<GDFilterRow>[]>(
    () => [
      { id: "name", header: "Filter name", alwaysVisible: true, sortValue: (f) => f.name, cell: (f) => f.name },
      { id: "action", header: "Action", sortValue: (f) => f.action || "ARCHIVE", cell: (f) => f.action || "ARCHIVE" },
      { id: "desc", header: "Description", cell: (f) => f.description || "—" },
      { id: "actions", header: "Actions", cell: (f) => <Button disabled={busy} onClick={() => setDeleteFilterRow(f)}>Delete</Button> },
    ],
    [busy],
  );

  const ipSetColumns = useMemo<AwsColumnDef<GDIPSetRow>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (r) => r.name || r.ipSetId, cell: (r) => r.name || r.ipSetId },
      { id: "id", header: "IPSet ID", cell: (r) => <AwsCopyableValue value={r.ipSetId} copyLabel="IPSet ID" /> },
      { id: "format", header: "Format", cell: (r) => r.format || "TXT" },
      { id: "loc", header: "Location", cell: (r) => r.location || "—" },
      { id: "status", header: "Status", cell: (r) => <StatusIndicator type={r.status === "ACTIVE" ? "success" : "stopped"}>{r.status || "INACTIVE"}</StatusIndicator> },
      {
        id: "actions",
        header: "Actions",
        cell: (r) => (
          <SpaceBetween direction="horizontal" size="xs">
            <Button
              disabled={busy}
              onClick={() =>
                run(`Updated IP set ${r.name || r.ipSetId}`, async () => {
                  await awsRest("guardduty", "UpdateIPSet", "POST", `/detector/${encodeURIComponent(activeDetectorId)}/ipset/${encodeURIComponent(r.ipSetId)}`, {
                    body: { activate: r.status !== "ACTIVE" },
                    region: activeRegion,
                  });
                  await qc.invalidateQueries({ queryKey: ["guardduty-ipsets"] });
                })
              }
            >
              {r.status === "ACTIVE" ? "Deactivate" : "Activate"}
            </Button>
            <Button disabled={busy} onClick={() => setDeleteIPSetRow(r)}>Delete</Button>
          </SpaceBetween>
        ),
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [busy, activeDetectorId, activeRegion],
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

  const filterCol = useAwsCollection<GDFilterRow>({
    items: filtersQ.data ?? [],
    columnDefinitions: filterColumns,
    trackBy: (f) => f.name,
    storageKey: "guardduty.filters",
    filterMode: "property",
    filteringPlaceholder: "Filter suppression rules",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (f) => f.name },
      { key: "action", propertyLabel: "Action", getValue: (f) => f.action },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: filtersQ.isLoading,
    emptyTitle: "No filters",
    emptySubtitle: "Create a filter rule to archive or highlight matching findings.",
    tableLabel: "GuardDuty filters",
  });

  const ipSetCol = useAwsCollection<GDIPSetRow>({
    items: ipSetsQ.data ?? [],
    columnDefinitions: ipSetColumns,
    trackBy: (r) => r.ipSetId,
    storageKey: "guardduty.ipsets",
    filterMode: "property",
    filteringPlaceholder: "Filter trusted IP lists",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (r) => r.name },
      { key: "status", propertyLabel: "Status", getValue: (r) => r.status },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: ipSetsQ.isLoading,
    emptyTitle: "No trusted IP lists",
    emptySubtitle: "Upload a trusted IP list to suppress alerts from known corporate IP addresses.",
    tableLabel: "GuardDuty trusted IP sets",
  });

  const selectedFinding = findCol.selectedItems.length === 1 ? findCol.selectedItems[0] : null;
  const selectedDet = detCol.selectedItems.length === 1 ? detCol.selectedItems[0] : null;
  const targetDetId = selectedDet?.detectorId || activeDetectorId;

  const detDetailQ = useQuery({
    queryKey: ["guardduty-detector", activeRegion, targetDetId],
    queryFn: () =>
      awsRest<{ detectorId: string; status: string; features?: GDFeature[] }>(
        "guardduty",
        "GetDetector",
        "GET",
        `/detector/${encodeURIComponent(targetDetId)}`,
        { region: activeRegion, parseJson: true },
      ),
    enabled: Boolean(targetDetId) && view === "detectors",
  });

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
    if (view === "detectors" && selectedDet) {
      const features = detDetailQ.data?.features ?? [];
      setSplitPanel({
        open: true,
        header: `Detector protection plans: ${selectedDet.detectorId}`,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs
              columns={2}
              items={[
                { label: "Detector ID", value: <AwsCopyableValue value={selectedDet.detectorId} copyLabel="Detector ID" /> },
                { label: "Status", value: selectedDet.status || "ENABLED" },
              ]}
            />
            {features.length === 0 ? (
              <Box color="text-body-secondary">Loading protection plans…</Box>
            ) : (
              <SpaceBetween size="xs">
                {features.map((ft) => (
                  <Toggle
                    key={ft.name}
                    checked={ft.status === "ENABLED"}
                    disabled={busy}
                    onChange={({ detail }) =>
                      void run(`${ft.name} set to ${detail.checked ? "ENABLED" : "DISABLED"}`, async () => {
                        await awsRest("guardduty", "UpdateDetector", "POST", `/detector/${encodeURIComponent(selectedDet.detectorId)}`, {
                          body: { features: [{ name: ft.name, status: detail.checked ? "ENABLED" : "DISABLED" }] },
                          region: activeRegion,
                        });
                        await qc.invalidateQueries({ queryKey: ["guardduty-detector"] });
                      })
                    }
                  >
                    {ft.name}
                  </Toggle>
                ))}
              </SpaceBetween>
            )}
          </SpaceBetween>
        ),
      });
      return;
    }
    if (view !== "findings" || !selectedFinding) {
      if (view === "findings" || view === "detectors") {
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
  }, [view, selectedFinding, selectedDet, detDetailQ.data, busy, panelOpenNonce]);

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

  if (view === "filters") {
    return (
      <SpaceBetween size="l">
        {errorBanner}
        <Table<GDFilterRow>
          {...filterCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={filterCol.headerCounter}
              info={<AwsInfoLink service="guardduty" view="filters" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => void filtersQ.refetch()} />
                  <Button variant="primary" disabled={!activeDetectorId || busy} onClick={() => setFilterModalOpen(true)}>
                    Create filter
                  </Button>
                </SpaceBetween>
              }
            >
              Filter rules
            </Header>
          }
        />
        <Modal
          visible={filterModalOpen}
          onDismiss={() => setFilterModalOpen(false)}
          header="Create GuardDuty filter"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" onClick={() => setFilterModalOpen(false)}>Cancel</Button>
                <Button
                  variant="primary"
                  loading={busy}
                  disabled={!filterName.trim() || !activeDetectorId}
                  onClick={() =>
                    void run(`Created filter ${filterName.trim()}`, async () => {
                      await awsRest("guardduty", "CreateFilter", "POST", `/detector/${encodeURIComponent(activeDetectorId)}/filter`, {
                        body: { name: filterName.trim(), action: filterAction, description: filterDesc.trim(), findingCriteria: { criterion: {} } },
                        region: activeRegion,
                      });
                      setFilterModalOpen(false);
                      setFilterName("");
                      setFilterDesc("");
                      await qc.invalidateQueries({ queryKey: ["guardduty-filters"] });
                    })
                  }
                >
                  Create
                </Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <FormField label="Filter name">
              <Input value={filterName} onChange={({ detail }) => setFilterName(detail.value)} placeholder="archive-low-severity" />
            </FormField>
            <FormField label="Action">
              <Select
                selectedOption={{ label: filterAction, value: filterAction }}
                onChange={({ detail }) => setFilterAction(detail.selectedOption.value || "ARCHIVE")}
                options={[{ label: "ARCHIVE", value: "ARCHIVE" }, { label: "NOOP", value: "NOOP" }]}
              />
            </FormField>
            <FormField label="Description">
              <Input value={filterDesc} onChange={({ detail }) => setFilterDesc(detail.value)} placeholder="Optional description" />
            </FormField>
          </SpaceBetween>
        </Modal>
        <AwsConfirmDeleteModal
          visible={deleteFilterRow !== null}
          title="Delete filter"
          resourceType="filter"
          resourceNames={deleteFilterRow ? [deleteFilterRow.name] : []}
          loading={busy}
          onDismiss={() => setDeleteFilterRow(null)}
          onConfirm={() =>
            deleteFilterRow &&
            void run(`Deleted filter ${deleteFilterRow.name}`, async () => {
              await awsRest("guardduty", "DeleteFilter", "DELETE", `/detector/${encodeURIComponent(activeDetectorId)}/filter/${encodeURIComponent(deleteFilterRow.name)}`, {
                region: activeRegion,
              });
              setDeleteFilterRow(null);
              await qc.invalidateQueries({ queryKey: ["guardduty-filters"] });
            })
          }
        />
      </SpaceBetween>
    );
  }

  if (view === "ip-sets") {
    return (
      <SpaceBetween size="l">
        {errorBanner}
        <Table<GDIPSetRow>
          {...ipSetCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={ipSetCol.headerCounter}
              info={<AwsInfoLink service="guardduty" view="ip-sets" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => void ipSetsQ.refetch()} />
                  <Button variant="primary" disabled={!activeDetectorId || busy} onClick={() => setIpSetModalOpen(true)}>
                    Add trusted IP list
                  </Button>
                </SpaceBetween>
              }
            >
              Trusted IP lists
            </Header>
          }
        />
        <Modal
          visible={ipSetModalOpen}
          onDismiss={() => setIpSetModalOpen(false)}
          header="Add trusted IP list"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" onClick={() => setIpSetModalOpen(false)}>Cancel</Button>
                <Button
                  variant="primary"
                  loading={busy}
                  disabled={!ipSetName.trim() || !ipSetLocation.trim() || !activeDetectorId}
                  onClick={() =>
                    void run(`Created IP set ${ipSetName.trim()}`, async () => {
                      await awsRest("guardduty", "CreateIPSet", "POST", `/detector/${encodeURIComponent(activeDetectorId)}/ipset`, {
                        body: { name: ipSetName.trim(), format: ipSetFormat, location: ipSetLocation.trim(), activate: ipSetActivate },
                        region: activeRegion,
                      });
                      setIpSetModalOpen(false);
                      setIpSetName("");
                      setIpSetLocation("");
                      await qc.invalidateQueries({ queryKey: ["guardduty-ipsets"] });
                    })
                  }
                >
                  Add list
                </Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <FormField label="List name">
              <Input value={ipSetName} onChange={({ detail }) => setIpSetName(detail.value)} placeholder="corporate-egress-ips" />
            </FormField>
            <FormField label="Format">
              <Select
                selectedOption={IPSET_FORMATS.find((o) => o.value === ipSetFormat) ?? IPSET_FORMATS[0]}
                onChange={({ detail }) => setIpSetFormat(detail.selectedOption.value || "TXT")}
                options={IPSET_FORMATS}
              />
            </FormField>
            <FormField label="Location (S3 URI)">
              <Input value={ipSetLocation} onChange={({ detail }) => setIpSetLocation(detail.value)} placeholder="s3://my-bucket/trusted-ips.txt" />
            </FormField>
            <Toggle checked={ipSetActivate} onChange={({ detail }) => setIpSetActivate(detail.checked)}>
              Activate immediately
            </Toggle>
          </SpaceBetween>
        </Modal>
        <AwsConfirmDeleteModal
          visible={deleteIPSetRow !== null}
          title="Delete trusted IP list"
          resourceType="IP set"
          resourceNames={deleteIPSetRow ? [deleteIPSetRow.name || deleteIPSetRow.ipSetId] : []}
          loading={busy}
          onDismiss={() => setDeleteIPSetRow(null)}
          onConfirm={() =>
            deleteIPSetRow &&
            void run(`Deleted IP set ${deleteIPSetRow.name || deleteIPSetRow.ipSetId}`, async () => {
              await awsRest("guardduty", "DeleteIPSet", "DELETE", `/detector/${encodeURIComponent(activeDetectorId)}/ipset/${encodeURIComponent(deleteIPSetRow.ipSetId)}`, {
                region: activeRegion,
              });
              setDeleteIPSetRow(null);
              await qc.invalidateQueries({ queryKey: ["guardduty-ipsets"] });
            })
          }
        />
      </SpaceBetween>
    );
  }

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
              Detectors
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
            Findings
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
