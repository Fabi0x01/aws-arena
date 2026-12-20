import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { awsQuery } from "../awsClient";
import { AccessDeniedAlert } from "./AccessDeniedAlert";
import { ResourceLabel, useResourceCollection } from "./ResourceTable";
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

function parseNIAXml(xml: string): Array<Record<string, string>> {
  const doc = new DOMParser().parseFromString(xml, "application/xml");
  const setEl = doc.getElementsByTagName("networkInsightsAnalysisSet")[0];
  if (!setEl) return [];
  const out: Array<Record<string, string>> = [];
  for (let i = 0; i < setEl.children.length; i++) {
    const item = setEl.children[i];
    if (item.localName !== "item") continue;
    let explanationCode = "";
    let componentId = "";
    for (let j = 0; j < item.children.length; j++) {
      const child = item.children[j];
      if (child.localName === "explanationSet") {
        const expItem = child.getElementsByTagName("item")[0];
        if (expItem) {
          explanationCode = directChildText(expItem, "explanationCode");
          const compEl = expItem.getElementsByTagName("component")[0];
          if (compEl) componentId = directChildText(compEl, "id");
        }
        break;
      }
    }
    out.push({
      networkInsightsAnalysisId: directChildText(item, "networkInsightsAnalysisId"),
      networkInsightsPathId: directChildText(item, "networkInsightsPathId"),
      status: directChildText(item, "status"),
      networkPathFound: directChildText(item, "networkPathFound"),
      explanationCode: explanationCode || directChildText(item, "explanationCode"),
      componentId,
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

  const pathsCol = useResourceCollection({
    items: pathsQ.data ?? [],
    filterText: (p) => `${p.networkInsightsPathId || ""} ${p.source || ""} ${p.destination || ""}`,
    resetKey: activeRegion,
  });
  const analysesCol = useResourceCollection({
    items: analysesQ.data ?? [],
    filterText: (a) => `${a.networkInsightsAnalysisId || ""} ${a.networkInsightsPathId || ""} ${a.explanationCode || ""}`,
    resetKey: activeRegion,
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

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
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
        header={<Header variant="h2">Paths</Header>}
        loading={pathsQ.isLoading}
        items={pathsCol.pageItems}
        trackBy="networkInsightsPathId"
        filter={pathsCol.filterControl("Filter paths")}
        pagination={pathsCol.paginationControl()}
        preferences={pathsCol.preferencesControl()}
        empty={<Box textAlign="center" color="text-body-secondary">No reachability paths defined.</Box>}
        columnDefinitions={[
          { id: "id", header: "Path ID", cell: (p) => <ResourceLabel type="reachability-analyzer" name={p.networkInsightsPathId || "—"} /> },
          { id: "source", header: "Source", cell: (p) => p.source || "—" },
          { id: "dest", header: "Destination", cell: (p) => p.destination || "—" },
          { id: "proto", header: "Protocol/Port", cell: (p) => `${p.protocol || "tcp"}:${p.destinationPort || "*"}` },
          {
            id: "actions",
            header: "Actions",
            cell: (p) => p.networkInsightsPathId ? (
              <SpaceBetween direction="horizontal" size="xs">
                <Button disabled={busy} onClick={() => void handleRun(p.networkInsightsPathId!)}>Analyze</Button>
                <Button disabled={busy} onClick={() => void handleDelete(p.networkInsightsPathId!)}>Delete</Button>
              </SpaceBetween>
            ) : null,
          },
        ]}
      />

      <Table
        header={<Header variant="h2">Analyses</Header>}
        loading={analysesQ.isLoading}
        items={analysesCol.pageItems}
        trackBy="networkInsightsAnalysisId"
        filter={analysesCol.filterControl("Filter analyses")}
        pagination={analysesCol.paginationControl()}
        preferences={analysesCol.preferencesControl()}
        empty={<Box textAlign="center" color="text-body-secondary">Run an analysis to inspect hop-by-hop reachability.</Box>}
        columnDefinitions={[
          { id: "id", header: "Analysis ID", cell: (a) => a.networkInsightsAnalysisId || "—" },
          { id: "path", header: "Path ID", cell: (a) => a.networkInsightsPathId || "—" },
          {
            id: "found",
            header: "Reachability status",
            cell: (a) => a.networkPathFound === "true"
              ? <StatusIndicator type="success">Reachable</StatusIndicator>
              : <StatusIndicator type="error">Not reachable</StatusIndicator>,
          },
          {
            id: "explanation",
            header: "Explanation",
            cell: (a) => a.explanationCode
              ? <Badge color="red">{a.explanationCode}</Badge>
              : <Badge color="green">PATH_FOUND</Badge>,
          },
        ]}
      />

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
