import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Checkbox from "@cloudscape-design/components/checkbox";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import Multiselect from "@cloudscape-design/components/multiselect";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import {
  fetchTGWOverview,
  type TGWAttachment,
  type TGWRoute,
  type TGWRouteTable,
  type TGWSummary,
} from "../api";
import { awsQuery } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";
import { useVPCOverview } from "./VPCPage";

export function TransitGatewayPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel, splitPanelOpen } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view =
    route.view === "attachments"
      ? "attachments"
      : route.view === "route-tables"
        ? "route-tables"
        : "gateways";

  const q = useQuery({
    queryKey: ["tgw-overview", activeRegion],
    queryFn: () => fetchTGWOverview(activeRegion),
  });
  const vpcQ = useVPCOverview();

  const tgws = q.data?.transit_gateways ?? [];
  const attachments = q.data?.attachments ?? [];
  const routeTables = q.data?.route_tables ?? [];
  const vpcs = vpcQ.data?.vpcs ?? [];
  const subnets = vpcQ.data?.subnets ?? [];

  const tgwCol = useResourceCollection({
    items: tgws,
    filterText: (t) => `${t.id} ${t.description || ""} ${t.state}`,
    resetKey: `${activeRegion}-${view}`,
  });
  const attCol = useResourceCollection({
    items: attachments,
    filterText: (a) => `${a.id} ${a.transitGatewayId} ${a.vpcId}`,
    resetKey: `${activeRegion}-${view}`,
  });
  const rtbCol = useResourceCollection({
    items: routeTables,
    filterText: (r) => `${r.id} ${r.transitGatewayId}`,
    resetKey: `${activeRegion}-${view}`,
  });

  const [selectedTgwId, setSelectedTgwId] = useState<string | null>(null);
  const [selectedAttId, setSelectedAttId] = useState<string | null>(null);
  const [selectedRtbId, setSelectedRtbId] = useState<string | null>(null);
  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;
  const lastRtbRef = useRef<string | null>(null);

  // Create TGW modal
  const [createTgwOpen, setCreateTgwOpen] = useState(false);
  const [tgwDesc, setTgwDesc] = useState("");
  const [tgwAsn, setTgwAsn] = useState("64512");

  // Create Attachment modal
  const [createAttOpen, setCreateAttOpen] = useState(false);
  const [attTgwId, setAttTgwId] = useState("");
  const [attVpcId, setAttVpcId] = useState("");
  const [attSubIds, setAttSubIds] = useState<string[]>([]);

  // Create Route Table modal
  const [createRtbOpen, setCreateRtbOpen] = useState(false);
  const [rtbTgwId, setRtbTgwId] = useState("");

  // Create Static / Blackhole Route modal
  const [routeModalOpen, setRouteModalOpen] = useState(false);
  const [routeCidr, setRouteCidr] = useState("");
  const [routeBlackhole, setRouteBlackhole] = useState(false);
  const [routeAttId, setRouteAttId] = useState("");

  // Attachment selection for Assoc / Propagate controls inside SplitPanel
  const [ctrlAttId, setCtrlAttId] = useState("");

  const [busy, setBusy] = useState(false);

  const selectedTgw = selectedTgwId ? tgws.find((t) => t.id === selectedTgwId) ?? null : null;
  const selectedAtt = selectedAttId ? attachments.find((a) => a.id === selectedAttId) ?? null : null;
  const selectedRtb = selectedRtbId ? routeTables.find((r) => r.id === selectedRtbId) ?? null : null;

  useEffect(() => {
    setSelectedTgwId(null);
    setSelectedAttId(null);
    setSelectedRtbId(null);
    setCreateTgwOpen(false);
    setCreateAttOpen(false);
    setCreateRtbOpen(false);
    setRouteModalOpen(false);
    lastRtbRef.current = null;
    clearSplitPanel();
  }, [view, activeRegion, clearSplitPanel]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      await qc.invalidateQueries({ queryKey: ["tgw-overview"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (view !== "route-tables" || !selectedRtb) {
      if (view === "route-tables") {
        lastRtbRef.current = null;
        clearSplitPanel();
      }
      return;
    }
    const isNew = lastRtbRef.current !== selectedRtb.id;
    lastRtbRef.current = selectedRtb.id;
    const tgwAtts = attachments.filter((a) => a.transitGatewayId === selectedRtb.transitGatewayId);
    const activeCtrlAtt = ctrlAttId && tgwAtts.some((a) => a.id === ctrlAttId) ? ctrlAttId : tgwAtts[0]?.id || "";

    setSplitPanel({
      open: isNew ? true : splitOpenRef.current,
      header: `TGW route table: ${selectedRtb.id}`,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={3}
            items={[
              { label: "Transit gateway", value: <span className="aws-mono">{selectedRtb.transitGatewayId}</span> },
              { label: "Default association", value: selectedRtb.defaultAssociation ? "Yes" : "No" },
              { label: "Default propagation", value: selectedRtb.defaultPropagation ? "Yes" : "No" },
            ]}
          />
          <Tabs
            tabs={[
              {
                id: "routes",
                label: `Routes (${selectedRtb.routes?.length ?? 0})`,
                content: (
                  <SpaceBetween size="s">
                    <Box>
                      <Button
                        variant="primary"
                        onClick={() => {
                          setRouteCidr("");
                          setRouteBlackhole(false);
                          setRouteAttId(tgwAtts[0]?.id || "");
                          setRouteModalOpen(true);
                        }}
                      >
                        Create static route
                      </Button>
                    </Box>
                    <Table<TGWRoute>
                      variant="embedded"
                      items={selectedRtb.routes ?? []}
                      trackBy={(r) => `${r.cidr}:${r.type}:${r.state}`}
                      columnDefinitions={[
                        { id: "cidr", header: "Destination CIDR", cell: (r) => <span className="aws-mono">{r.cidr}</span> },
                        { id: "type", header: "Type", cell: (r) => r.type },
                        {
                          id: "state",
                          header: "State",
                          cell: (r) =>
                            r.state === "blackhole" ? (
                              <StatusIndicator type="error">blackhole</StatusIndicator>
                            ) : (
                              <StatusIndicator type="success">{r.state}</StatusIndicator>
                            ),
                        },
                        { id: "att", header: "Attachment", cell: (r) => <span className="aws-mono">{r.attachmentId || "—"}</span> },
                        { id: "vpc", header: "VPC", cell: (r) => <span className="aws-mono">{r.vpcId || "—"}</span> },
                        {
                          id: "act",
                          header: "Action",
                          cell: (r) =>
                            r.type === "static" ? (
                              <Button
                                variant="inline-link"
                                disabled={busy}
                                onClick={() =>
                                  run(`Deleted static route ${r.cidr}`, () =>
                                    awsQuery(
                                      "ec2",
                                      "DeleteTransitGatewayRoute",
                                      {
                                        TransitGatewayRouteTableId: selectedRtb.id,
                                        DestinationCidrBlock: r.cidr,
                                      },
                                      activeRegion,
                                    ),
                                  )
                                }
                              >
                                Delete
                              </Button>
                            ) : null,
                        },
                      ]}
                      empty={<Box textAlign="center">No routes in this table.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
              {
                id: "controls",
                label: "Associations & propagations",
                content: (
                  <SpaceBetween size="m">
                    <FormField label="Select VPC attachment">
                      <Select
                        selectedOption={
                          activeCtrlAtt
                            ? {
                                value: activeCtrlAtt,
                                label: `${activeCtrlAtt} (${tgwAtts.find((a) => a.id === activeCtrlAtt)?.vpcId || ""})`,
                              }
                            : null
                        }
                        onChange={({ detail }) => setCtrlAttId(detail.selectedOption.value || "")}
                        options={tgwAtts.map((a) => ({ value: a.id, label: `${a.id} (${a.vpcId})` }))}
                        placeholder="No attachments for this TGW"
                      />
                    </FormField>
                    <SpaceBetween direction="horizontal" size="xs">
                      <Button
                        disabled={!activeCtrlAtt || busy}
                        onClick={() =>
                          run("Associated attachment", () =>
                            awsQuery(
                              "ec2",
                              "AssociateTransitGatewayRouteTable",
                              {
                                TransitGatewayRouteTableId: selectedRtb.id,
                                TransitGatewayAttachmentId: activeCtrlAtt,
                              },
                              activeRegion,
                            ),
                          )
                        }
                      >
                        Associate
                      </Button>
                      <Button
                        disabled={!activeCtrlAtt || busy}
                        onClick={() =>
                          run("Disassociated attachment", () =>
                            awsQuery(
                              "ec2",
                              "DisassociateTransitGatewayRouteTable",
                              {
                                TransitGatewayRouteTableId: selectedRtb.id,
                                TransitGatewayAttachmentId: activeCtrlAtt,
                              },
                              activeRegion,
                            ),
                          )
                        }
                      >
                        Disassociate
                      </Button>
                      <Button
                        disabled={!activeCtrlAtt || busy}
                        onClick={() =>
                          run("Enabled propagation", () =>
                            awsQuery(
                              "ec2",
                              "EnableTransitGatewayRouteTablePropagation",
                              {
                                TransitGatewayRouteTableId: selectedRtb.id,
                                TransitGatewayAttachmentId: activeCtrlAtt,
                              },
                              activeRegion,
                            ),
                          )
                        }
                      >
                        Enable propagation
                      </Button>
                      <Button
                        disabled={!activeCtrlAtt || busy}
                        onClick={() =>
                          run("Disabled propagation", () =>
                            awsQuery(
                              "ec2",
                              "DisableTransitGatewayRouteTablePropagation",
                              {
                                TransitGatewayRouteTableId: selectedRtb.id,
                                TransitGatewayAttachmentId: activeCtrlAtt,
                              },
                              activeRegion,
                            ),
                          )
                        }
                      >
                        Disable propagation
                      </Button>
                    </SpaceBetween>
                  </SpaceBetween>
                ),
              },
            ]}
          />
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, selectedRtb, attachments, ctrlAttId, activeRegion, busy, panelOpenNonce]);

  const errEntries = Object.entries(q.data?.errors ?? {});
  const banners = (
    <>
      {q.isError && <Alert type="error">{String(q.error)}</Alert>}
      {errEntries.length > 0 && (
        <Alert type="warning" header="Transit Gateway reported errors">
          {errEntries.map(([k, v]) => (
            <div key={k}>
              <strong>{k}:</strong> {v}
            </div>
          ))}
        </Alert>
      )}
    </>
  );

  if (view === "attachments") {
    const filteredSubnets = subnets.filter((s) => !attVpcId || s.vpc_id === attVpcId);
    return (
      <SpaceBetween size="l">
        {banners}
        <Table<TGWAttachment>
          loading={q.isLoading}
          selectionType="single"
          selectedItems={selectedAtt ? attachments.filter((a) => a.id === selectedAtt.id) : []}
          onSelectionChange={({ detail }) => setSelectedAttId(detail.selectedItems[0]?.id || null)}
          trackBy="id"
          header={
            <Header
              variant="h1"
              counter={`(${attCol.filteredItems.length}/${attachments.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => q.refetch()} />
                  <Button
                    disabled={!selectedAtt || busy}
                    onClick={() =>
                      selectedAtt &&
                      run(`Deleted attachment ${selectedAtt.id}`, async () => {
                        await awsQuery(
                          "ec2",
                          "DeleteTransitGatewayVpcAttachment",
                          { TransitGatewayAttachmentId: selectedAtt.id },
                          activeRegion,
                        );
                        setSelectedAttId(null);
                      })
                    }
                  >
                    Delete
                  </Button>
                  <Button
                    variant="primary"
                    onClick={() => {
                      setAttTgwId(tgws[0]?.id || "");
                      setAttVpcId(vpcs[0]?.id || "");
                      setAttSubIds([]);
                      setCreateAttOpen(true);
                    }}
                  >
                    Create attachment
                  </Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap">
                <ServiceIcon id="transitgateway" size="md" />
                <span>Transit gateway attachments</span>
              </span>
            </Header>
          }
          filter={attCol.filterControl("Find attachments")}
          pagination={attCol.paginationControl()}
          preferences={attCol.preferencesControl()}
          items={attCol.pageItems}
          columnDefinitions={[
            { id: "id", header: "Attachment ID", cell: (a) => <ResourceLabel type="tgw-attachment" name={a.id} /> },
            { id: "tgw", header: "Transit gateway ID", cell: (a) => <span className="aws-mono">{a.transitGatewayId}</span> },
            { id: "vpc", header: "VPC ID", cell: (a) => <ResourceLabel type="vpc" name={a.vpcId} /> },
            { id: "subs", header: "Subnets", cell: (a) => <span className="aws-mono">{(a.subnetIds ?? []).join(", ") || "—"}</span> },
            {
              id: "state",
              header: "State",
              cell: (a) => <StatusIndicator type={a.state === "available" ? "success" : "info"}>{a.state}</StatusIndicator>,
            },
          ]}
          empty={<Box textAlign="center">No VPC attachments yet.</Box>}
        />

        <Modal
          visible={createAttOpen}
          onDismiss={() => setCreateAttOpen(false)}
          header="Create VPC attachment"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button onClick={() => setCreateAttOpen(false)}>Cancel</Button>
                <Button
                  variant="primary"
                  loading={busy}
                  disabled={!attTgwId || !attVpcId || attSubIds.length === 0}
                  onClick={() =>
                    run("Created VPC attachment", async () => {
                      const params: Record<string, string> = {
                        TransitGatewayId: attTgwId,
                        VpcId: attVpcId,
                      };
                      attSubIds.forEach((id, i) => {
                        params[`SubnetIds.${i + 1}`] = id;
                      });
                      await awsQuery("ec2", "CreateTransitGatewayVpcAttachment", params, activeRegion);
                      setCreateAttOpen(false);
                    })
                  }
                >
                  Create attachment
                </Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <FormField label="Transit gateway">
              <Select
                selectedOption={attTgwId ? { value: attTgwId, label: attTgwId } : null}
                onChange={({ detail }) => setAttTgwId(detail.selectedOption.value || "")}
                options={tgws.map((t) => ({ value: t.id, label: t.description ? `${t.id} (${t.description})` : t.id }))}
              />
            </FormField>
            <FormField label="VPC">
              <Select
                selectedOption={attVpcId ? { value: attVpcId, label: attVpcId } : null}
                onChange={({ detail }) => {
                  setAttVpcId(detail.selectedOption.value || "");
                  setAttSubIds([]);
                }}
                options={vpcs.map((v) => ({ value: v.id, label: `${v.id} (${v.cidr_block})` }))}
              />
            </FormField>
            <FormField label="Subnets">
              <Multiselect
                selectedOptions={attSubIds.map((id) => ({ value: id, label: id }))}
                onChange={({ detail }) => setAttSubIds(detail.selectedOptions.map((o) => o.value || ""))}
                options={filteredSubnets.map((s) => ({ value: s.id, label: `${s.id} (${s.cidr_block})` }))}
              />
            </FormField>
          </SpaceBetween>
        </Modal>
      </SpaceBetween>
    );
  }

  if (view === "route-tables") {
    return (
      <SpaceBetween size="l">
        {banners}
        <Table<TGWRouteTable>
          loading={q.isLoading}
          selectionType="single"
          selectedItems={selectedRtb ? routeTables.filter((r) => r.id === selectedRtb.id) : []}
          onSelectionChange={({ detail }) => {
            const next = detail.selectedItems[0]?.id || null;
            setSelectedRtbId(next);
            if (next) {
              lastRtbRef.current = null;
              setPanelOpenNonce((n) => n + 1);
            }
          }}
          trackBy="id"
          header={
            <Header
              variant="h1"
              counter={`(${rtbCol.filteredItems.length}/${routeTables.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => q.refetch()} />
                  <Button
                    disabled={!selectedRtb || busy}
                    onClick={() =>
                      selectedRtb &&
                      run(`Deleted route table ${selectedRtb.id}`, async () => {
                        await awsQuery(
                          "ec2",
                          "DeleteTransitGatewayRouteTable",
                          { TransitGatewayRouteTableId: selectedRtb.id },
                          activeRegion,
                        );
                        setSelectedRtbId(null);
                      })
                    }
                  >
                    Delete
                  </Button>
                  <Button
                    variant="primary"
                    onClick={() => {
                      setRtbTgwId(tgws[0]?.id || "");
                      setCreateRtbOpen(true);
                    }}
                  >
                    Create route table
                  </Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap">
                <ServiceIcon id="transitgateway" size="md" />
                <span>Transit gateway route tables</span>
              </span>
            </Header>
          }
          filter={rtbCol.filterControl("Find route tables")}
          pagination={rtbCol.paginationControl()}
          preferences={rtbCol.preferencesControl()}
          items={rtbCol.pageItems}
          columnDefinitions={[
            {
              id: "id",
              header: "Route table ID",
              cell: (r) => (
                <ResourceLabel type="tgw-rtb">
                  <Link
                    onFollow={(ev) => {
                      ev.preventDefault();
                      setSelectedRtbId(r.id);
                      lastRtbRef.current = null;
                      setPanelOpenNonce((n) => n + 1);
                    }}
                  >
                    {r.id}
                  </Link>
                </ResourceLabel>
              ),
            },
            { id: "tgw", header: "Transit gateway ID", cell: (r) => <span className="aws-mono">{r.transitGatewayId}</span> },
            { id: "defa", header: "Default association", cell: (r) => (r.defaultAssociation ? "Yes" : "No") },
            { id: "defp", header: "Default propagation", cell: (r) => (r.defaultPropagation ? "Yes" : "No") },
            { id: "cnt", header: "Routes", cell: (r) => String(r.routes?.length ?? 0) },
            {
              id: "state",
              header: "State",
              cell: (r) => <StatusIndicator type={r.state === "available" ? "success" : "info"}>{r.state}</StatusIndicator>,
            },
          ]}
          empty={<Box textAlign="center">No Transit Gateway route tables.</Box>}
        />

        <Modal
          visible={createRtbOpen}
          onDismiss={() => setCreateRtbOpen(false)}
          header="Create Transit Gateway route table"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button onClick={() => setCreateRtbOpen(false)}>Cancel</Button>
                <Button
                  variant="primary"
                  loading={busy}
                  disabled={!rtbTgwId}
                  onClick={() =>
                    run("Created TGW route table", async () => {
                      await awsQuery("ec2", "CreateTransitGatewayRouteTable", { TransitGatewayId: rtbTgwId }, activeRegion);
                      setCreateRtbOpen(false);
                    })
                  }
                >
                  Create
                </Button>
              </SpaceBetween>
            </Box>
          }
        >
          <FormField label="Transit gateway">
            <Select
              selectedOption={rtbTgwId ? { value: rtbTgwId, label: rtbTgwId } : null}
              onChange={({ detail }) => setRtbTgwId(detail.selectedOption.value || "")}
              options={tgws.map((t) => ({ value: t.id, label: t.id }))}
            />
          </FormField>
        </Modal>

        <Modal
          visible={routeModalOpen}
          onDismiss={() => setRouteModalOpen(false)}
          header={`Create static route in ${selectedRtb?.id || ""}`}
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button onClick={() => setRouteModalOpen(false)}>Cancel</Button>
                <Button
                  variant="primary"
                  loading={busy}
                  disabled={!selectedRtb || !routeCidr.trim() || (!routeBlackhole && !routeAttId)}
                  onClick={() =>
                    selectedRtb &&
                    run(`Created route ${routeCidr.trim()}`, async () => {
                      const params: Record<string, string> = {
                        TransitGatewayRouteTableId: selectedRtb.id,
                        DestinationCidrBlock: routeCidr.trim(),
                      };
                      if (routeBlackhole) {
                        params.Blackhole = "true";
                      } else {
                        params.TransitGatewayAttachmentId = routeAttId;
                      }
                      await awsQuery("ec2", "CreateTransitGatewayRoute", params, activeRegion);
                      setRouteModalOpen(false);
                    })
                  }
                >
                  Create route
                </Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <FormField label="Destination CIDR">
              <Input value={routeCidr} onChange={({ detail }) => setRouteCidr(detail.value)} placeholder="10.72.0.0/16" />
            </FormField>
            <Checkbox checked={routeBlackhole} onChange={({ detail }) => setRouteBlackhole(detail.checked)}>
              Blackhole (drop matching traffic)
            </Checkbox>
            {!routeBlackhole && (
              <FormField label="Attachment">
                <Select
                  selectedOption={routeAttId ? { value: routeAttId, label: routeAttId } : null}
                  onChange={({ detail }) => setRouteAttId(detail.selectedOption.value || "")}
                  options={attachments
                    .filter((a) => !selectedRtb || a.transitGatewayId === selectedRtb.transitGatewayId)
                    .map((a) => ({ value: a.id, label: `${a.id} (${a.vpcId})` }))}
                />
              </FormField>
            )}
          </SpaceBetween>
        </Modal>
      </SpaceBetween>
    );
  }

  return (
    <SpaceBetween size="l">
      {banners}
      <Table<TGWSummary>
        loading={q.isLoading}
        selectionType="single"
        selectedItems={selectedTgw ? tgws.filter((t) => t.id === selectedTgw.id) : []}
        onSelectionChange={({ detail }) => setSelectedTgwId(detail.selectedItems[0]?.id || null)}
        trackBy="id"
        header={
          <Header
            variant="h1"
            counter={`(${tgwCol.filteredItems.length}/${tgws.length})`}
            description="Hub-and-spoke L3 routing connecting multiple VPCs with real route table propagation and blackholes."
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <Button
                  disabled={!selectedTgw || busy}
                  onClick={() =>
                    selectedTgw &&
                    run(`Deleted transit gateway ${selectedTgw.id}`, async () => {
                      await awsQuery("ec2", "DeleteTransitGateway", { TransitGatewayId: selectedTgw.id }, activeRegion);
                      setSelectedTgwId(null);
                    })
                  }
                >
                  Delete
                </Button>
                <Button
                  variant="primary"
                  onClick={() => {
                    setTgwDesc("");
                    setTgwAsn("64512");
                    setCreateTgwOpen(true);
                  }}
                >
                  Create transit gateway
                </Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap">
              <ServiceIcon id="transitgateway" size="md" />
              <span>Transit gateways</span>
            </span>
          </Header>
        }
        filter={tgwCol.filterControl("Find transit gateways")}
        pagination={tgwCol.paginationControl()}
        preferences={tgwCol.preferencesControl()}
        items={tgwCol.pageItems}
        columnDefinitions={[
          { id: "id", header: "Transit gateway ID", cell: (t) => <ResourceLabel type="tgw" name={t.id} /> },
          {
            id: "state",
            header: "State",
            cell: (t) => <StatusIndicator type={t.state === "available" ? "success" : "info"}>{t.state}</StatusIndicator>,
          },
          { id: "asn", header: "Amazon side ASN", cell: (t) => String(t.amazonSideAsn ?? 64512) },
          { id: "rtb", header: "Default route table", cell: (t) => <span className="aws-mono">{t.defaultRouteTableId || "—"}</span> },
          { id: "desc", header: "Description", cell: (t) => t.description || "—" },
        ]}
        empty={<Box textAlign="center">No transit gateways in {activeRegion}.</Box>}
      />

      <Modal
        visible={createTgwOpen}
        onDismiss={() => setCreateTgwOpen(false)}
        header="Create transit gateway"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCreateTgwOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  run("Created transit gateway", async () => {
                    await awsQuery(
                      "ec2",
                      "CreateTransitGateway",
                      {
                        Description: tgwDesc.trim() || undefined,
                        "Options.AmazonSideAsn": Number(tgwAsn) || 64512,
                      },
                      activeRegion,
                    );
                    setCreateTgwOpen(false);
                  })
                }
              >
                Create transit gateway
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Description">
            <Input value={tgwDesc} onChange={({ detail }) => setTgwDesc(detail.value)} placeholder="core-hub" />
          </FormField>
          <FormField label="Amazon side ASN">
            <Input type="number" value={tgwAsn} onChange={({ detail }) => setTgwAsn(detail.value)} />
          </FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
