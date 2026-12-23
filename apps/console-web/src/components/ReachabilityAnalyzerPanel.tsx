import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { awsQuery } from "../awsClient";
import { AccessDeniedAlert } from "./AccessDeniedAlert";
import { useAwsCollection, type AwsColumnDef } from "./AwsCollection";
import { ResourceLabel } from "./ResourceTable";
import { AwsCopyableValue } from "./aws/AwsCopyableValue";
import { AwsInfoLink } from "./aws/AwsInfoLink";
import { useConsole, useFlash } from "../context/ConsoleContext";

function directChildText(el: Element, tag: string): string {
  for (let i = 0; i < el.children.length; i++) {
    const child = el.children[i];
    if (child.localName === tag) {
      return (child.textContent ?? "").trim();
    }
  }
  return "";
}

function parseNIPXml(xml: string): Array<Record<string, string>> {
  const doc = new DOMParser().parseFromString(xml, "application/xml");
  const setEl = doc.getElementsByTagName("networkInsightsPathSet")[0];
  if (!setEl) return [];
  const out: Array<Record<string, string>> = [];
  for (let i = 0; i < setEl.children.length; i++) {
    const item = setEl.children[i];
    if (item.localName !== "item") continue;
    out.push({
      networkInsightsPathId: directChildText(item, "networkInsightsPathId"),
      source: directChildText(item, "source"),
      destination: directChildText(item, "destination"),
      protocol: directChildText(item, "protocol"),
      destinationPort: directChildText(item, "destinationPort"),
    });
  }
  return out;
}

type PathHop = {
  sequenceNumber: number;
  componentId: string;
  vpcId: string;
  subnetId: string;
  summary: string;
};

interface NIAItem {
  networkInsightsAnalysisId: string;
  networkInsightsPathId: string;
  status: string;
  networkPathFound: string;
  explanationCode: string;
  componentId: string;
  forwardHops?: PathHop[];
  returnHops?: PathHop[];
}

function parsePathHops(el: Element | undefined): PathHop[] {
  if (!el) return [];
  const hops: PathHop[] = [];
  for (let i = 0; i < el.children.length; i++) {
    const item = el.children[i];
    if (item.localName !== "item") continue;
    const compEl = item.getElementsByTagName("component")[0];
    const vpcEl = item.getElementsByTagName("vpc")[0];
    const subEl = item.getElementsByTagName("subnet")[0];
    const detEl = item.getElementsByTagName("additionalDetails")[0];
    hops.push({
      sequenceNumber: Number(directChildText(item, "sequenceNumber") || i + 1),
      componentId: compEl ? directChildText(compEl, "id") : "",
      vpcId: vpcEl ? directChildText(vpcEl, "id") : "",
      subnetId: subEl ? directChildText(subEl, "id") : "",
      summary: detEl ? directChildText(detEl, "additionalDetailType") : "",
    });
  }
  return hops.sort((a, b) => a.sequenceNumber - b.sequenceNumber);
}

function parseNIAXml(xml: string): NIAItem[] {
  const doc = new DOMParser().parseFromString(xml, "application/xml");
  const setEl = doc.getElementsByTagName("networkInsightsAnalysisSet")[0];
  if (!setEl) return [];
  const out: NIAItem[] = [];
  for (let i = 0; i < setEl.children.length; i++) {
    const item = setEl.children[i];
    if (item.localName !== "item") continue;
    let explanationCode = "";
    let componentId = "";
    let forwardEl: Element | undefined;
    let returnEl: Element | undefined;
    for (let j = 0; j < item.children.length; j++) {
      const child = item.children[j];
      if (child.localName === "forwardPathComponentSet") forwardEl = child;
      if (child.localName === "returnPathComponentSet") returnEl = child;
      if (child.localName === "explanationSet") {
        const expItem = child.getElementsByTagName("item")[0];
        if (expItem) {
          explanationCode = directChildText(expItem, "explanationCode");
          const compEl = expItem.getElementsByTagName("component")[0];
          if (compEl) componentId = directChildText(compEl, "id");
        }
      }
    }
    out.push({
      networkInsightsAnalysisId: directChildText(item, "networkInsightsAnalysisId"),
      networkInsightsPathId: directChildText(item, "networkInsightsPathId"),
      status: directChildText(item, "status"),
      networkPathFound: directChildText(item, "networkPathFound"),
      explanationCode: explanationCode || directChildText(item, "explanationCode"),
      componentId,
      forwardHops: parsePathHops(forwardEl),
      returnHops: parsePathHops(returnEl),
    });
  }
  return out;
}

export function ReachabilityAnalyzerPanel() {
  const { activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  const pathsQ = useQuery({
    queryKey: ["vpc-nip", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("ec2", "DescribeNetworkInsightsPaths", {}, activeRegion);
      return parseNIPXml(xml);
    },
  });
  const analysesQ = useQuery({
    queryKey: ["vpc-nia", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("ec2", "DescribeNetworkInsightsAnalyses", {}, activeRegion);
      return parseNIAXml(xml);
    },
  });

  const [createOpen, setCreateOpen] = useState(false);
  const [source, setSource] = useState("");
  const [destination, setDestination] = useState("");
  const [port, setPort] = useState("443");
  const [protocol, setProtocol] = useState("tcp");
  const [busy, setBusy] = useState(false);

  const handleCreate = async () => {
    setBusy(true);
    try {
      await awsQuery("ec2", "CreateNetworkInsightsPath", {
        Source: source.trim(),
        Destination: destination.trim(),
        Protocol: protocol.trim() || "tcp",
        DestinationPort: port.trim() || "443",
      }, activeRegion);
      notifySuccess("Created Reachability Analyzer path");
      setCreateOpen(false);
      qc.invalidateQueries({ queryKey: ["vpc-nip"] });
    } catch (e) {
      notifyError("Create path failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleRun = async (pathId: string) => {
    setBusy(true);
    try {
      await awsQuery("ec2", "StartNetworkInsightsAnalysis", { NetworkInsightsPathId: pathId }, activeRegion);
      notifySuccess(`Started analysis for ${pathId}`);
      qc.invalidateQueries({ queryKey: ["vpc-nia"] });
    } catch (e) {
      notifyError("Analyze path failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async (pathId: string) => {
    setBusy(true);
    try {
      await awsQuery("ec2", "DeleteNetworkInsightsPath", { NetworkInsightsPathId: pathId }, activeRegion);
      notifySuccess(`Deleted path ${pathId}`);
      qc.invalidateQueries({ queryKey: ["vpc-nip"] });
    } catch (e) {
      notifyError("Delete path failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const pathColumns = useMemo<AwsColumnDef<Record<string, string>>[]>(
    () => [
      {
        id: "id",
        header: "Path ID",
        alwaysVisible: true,
        sortValue: (p) => p.networkInsightsPathId || "",
        cell: (p) => (
          <AwsCopyableValue value={p.networkInsightsPathId} copyLabel="Path ID">
            <ResourceLabel type="reachability-analyzer" name={p.networkInsightsPathId || "—"} />
          </AwsCopyableValue>
        ),
      },
      { id: "source", header: "Source", sortValue: (p) => p.source || "", cell: (p) => p.source || "—" },
      { id: "dest", header: "Destination", sortValue: (p) => p.destination || "", cell: (p) => p.destination || "—" },
      {
        id: "proto",
        header: "Protocol/Port",
        sortValue: (p) => `${p.protocol || "tcp"}:${p.destinationPort || "*"}`,
        cell: (p) => `${p.protocol || "tcp"}:${p.destinationPort || "*"}`,
      },
      {
        id: "actions",
        header: "Actions",
        cell: (p) =>
          p.networkInsightsPathId ? (
            <SpaceBetween direction="horizontal" size="xs">
              <Button disabled={busy} onClick={() => void handleRun(p.networkInsightsPathId!)}>Analyze</Button>
              <Button disabled={busy} onClick={() => void handleDelete(p.networkInsightsPathId!)}>Delete</Button>
            </SpaceBetween>
          ) : null,
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [busy],
  );

  const analysisColumns = useMemo<AwsColumnDef<NIAItem>[]>(
    () => [
      {
        id: "id",
        header: "Analysis ID",
        alwaysVisible: true,
        sortValue: (a) => a.networkInsightsAnalysisId || "",
        cell: (a) => <AwsCopyableValue value={a.networkInsightsAnalysisId} copyLabel="Analysis ID" />,
      },
      {
        id: "path",
        header: "Path ID",
        sortValue: (a) => a.networkInsightsPathId || "",
        cell: (a) => <AwsCopyableValue value={a.networkInsightsPathId} copyLabel="Path ID" />,
      },
      {
        id: "found",
        header: "Reachability status",
        sortValue: (a) => a.networkPathFound || "",
        cell: (a) =>
          a.networkPathFound === "true"
            ? <StatusIndicator type="success">Reachable</StatusIndicator>
            : <StatusIndicator type="error">Not reachable</StatusIndicator>,
      },
      {
        id: "explanation",
        header: "Explanation",
        sortValue: (a) => a.explanationCode || "PATH_FOUND",
        cell: (a) =>
          a.explanationCode
            ? <Badge color="red">{a.explanationCode}</Badge>
            : <Badge color="green">PATH_FOUND</Badge>,
      },
    ],
    [],
  );

  const pathsCol = useAwsCollection<Record<string, string>>({
    items: pathsQ.data ?? [],
    columnDefinitions: pathColumns,
    trackBy: (p) => p.networkInsightsPathId || "",
    storageKey: "vpc.reachability.paths",
    selectionType: "multi",
    filterMode: "property",
    stickyHeader: false,
    filteringPlaceholder: "Filter paths",
    defaultSortingColumnId: "id",
    filteringProperties: [
      { key: "id", propertyLabel: "Path ID", getValue: (p) => p.networkInsightsPathId },
      { key: "source", propertyLabel: "Source", getValue: (p) => p.source },
      { key: "destination", propertyLabel: "Destination", getValue: (p) => p.destination },
      { key: "protocol", propertyLabel: "Protocol", getValue: (p) => p.protocol },
    ],
    emptyTitle: "No paths",
    emptySubtitle: "No reachability paths defined.",
    resetKey: activeRegion,
    loading: pathsQ.isLoading,
    tableLabel: "Reachability Analyzer paths",
  });

  const analysesCol = useAwsCollection<NIAItem>({
    items: analysesQ.data ?? [],
    columnDefinitions: analysisColumns,
    trackBy: (a) => a.networkInsightsAnalysisId || "",
    storageKey: "vpc.reachability.analyses",
    selectionType: "single",
    filterMode: "property",
    stickyHeader: false,
    filteringPlaceholder: "Filter analyses",
    defaultSortingColumnId: "id",
    filteringProperties: [
      { key: "id", propertyLabel: "Analysis ID", getValue: (a) => a.networkInsightsAnalysisId },
      { key: "path", propertyLabel: "Path ID", getValue: (a) => a.networkInsightsPathId },
      { key: "found", propertyLabel: "Reachability status", getValue: (a) => (a.networkPathFound === "true" ? "Reachable" : "Not reachable") },
      { key: "explanation", propertyLabel: "Explanation", getValue: (a) => a.explanationCode || "PATH_FOUND" },
    ],
    emptyTitle: "No analyses",
    emptySubtitle: "Run an analysis to inspect hop-by-hop reachability.",
    resetKey: activeRegion,
    loading: analysesQ.isLoading,
    tableLabel: "Reachability Analyzer analyses",
  });

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        info={<AwsInfoLink service="vpc" view="reachability-analyzer" ariaLabel="Reachability Analyzer info" />}
        description="Analyze virtual network reachability across Security Groups, NACLs, Route Tables, NAT, Peering, TGW, and VPC Endpoints."
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button iconName="refresh" onClick={() => { void pathsQ.refetch(); void analysesQ.refetch(); }}>Refresh</Button>
            <Button variant="primary" onClick={() => setCreateOpen(true)}>Create and analyze path</Button>
          </SpaceBetween>
        }
      >
        VPC Reachability Analyzer
      </Header>

      {(pathsQ.error || analysesQ.error) && <AccessDeniedAlert error={pathsQ.error || analysesQ.error} />}

      <Table
        {...pathsCol.tableProps}
        header={<Header variant="h2" counter={pathsCol.headerCounter}>Paths</Header>}
      />

      <Table
        {...analysesCol.tableProps}
        header={<Header variant="h2" counter={analysesCol.headerCounter}>Analyses</Header>}
      />

      {analysesCol.selectedItems[0] && (
        <Container
          header={
            <Header
              variant="h2"
              description={`Analysis ${analysesCol.selectedItems[0].networkInsightsAnalysisId} · Path ${analysesCol.selectedItems[0].networkInsightsPathId}`}
            >
              Hop-by-hop path visualization
            </Header>
          }
        >
          <SpaceBetween size="m">
            {([
              ["Forward path", analysesCol.selectedItems[0].forwardHops ?? []],
              ["Return path", analysesCol.selectedItems[0].returnHops ?? []],
            ] as const).map(([label, hops]) => (
              <SpaceBetween key={label} size="xs">
                <Box variant="awsui-key-label">{label}</Box>
                {hops.length === 0 ? (
                  <Box color="text-body-secondary">No hops recorded for this direction.</Box>
                ) : (
                  <SpaceBetween direction="horizontal" size="xs">
                    {hops.map((hop, idx) => (
                      <SpaceBetween key={`${label}-${hop.sequenceNumber}-${idx}`} direction="horizontal" size="xs" alignItems="center">
                        <Box padding={{ horizontal: "s", vertical: "xs" }} variant="div">
                          <div style={{ border: "1px solid #d5dbdb", borderRadius: 6, padding: "6px 10px", background: "#fff" }}>
                            <SpaceBetween size="xxxs">
                              <StatusIndicator type={analysesCol.selectedItems[0]?.componentId === hop.componentId ? "error" : "success"}>
                                <strong>{hop.componentId || `Hop ${hop.sequenceNumber}`}</strong>
                              </StatusIndicator>
                              <Box fontSize="body-s" color="text-body-secondary">{hop.summary || hop.subnetId || hop.vpcId || "—"}</Box>
                            </SpaceBetween>
                          </div>
                        </Box>
                        {idx < hops.length - 1 && <Box color="text-body-secondary">→</Box>}
                      </SpaceBetween>
                    ))}
                  </SpaceBetween>
                )}
              </SpaceBetween>
            ))}
          </SpaceBetween>
        </Container>
      )}

      <Alert type="info">
        Stateless return-path NACL checks validate ephemeral ports (1024–65535) automatically.
      </Alert>

      {createOpen && (
        <Modal
          visible
          onDismiss={() => setCreateOpen(false)}
          header="Create Reachability Analyzer path"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" onClick={() => setCreateOpen(false)}>Cancel</Button>
                <Button variant="primary" loading={busy} disabled={!source.trim() || !destination.trim()} onClick={() => void handleCreate()}>Create path</Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <FormField label="Source ID (EC2, ENI, IGW, NAT, TGW, VPCE)"><Input value={source} onChange={({ detail }) => setSource(detail.value)} placeholder="i-abc123" /></FormField>
            <FormField label="Destination ID or IP"><Input value={destination} onChange={({ detail }) => setDestination(detail.value)} placeholder="i-def456 or igw-123" /></FormField>
            <FormField label="Protocol"><Input value={protocol} onChange={({ detail }) => setProtocol(detail.value)} /></FormField>
            <FormField label="Destination port"><Input value={port} onChange={({ detail }) => setPort(detail.value)} /></FormField>
          </SpaceBetween>
        </Modal>
      )}
    </SpaceBetween>
  );
}
