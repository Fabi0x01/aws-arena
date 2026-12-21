import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Checkbox from "@cloudscape-design/components/checkbox";
import Container from "@cloudscape-design/components/container";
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
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  AwsSubnetMultiselect,
  AwsVpcSelect,
  useAwsCollection,
  type AwsColumnDef,
  type AwsPropertyFilterDef,
} from "../components/aws";
import { ResourceLabel } from "../components/ResourceTable";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { useVPCOverview } from "./VPCPage";

const TGW_FILTERS: AwsPropertyFilterDef<TGWSummary>[] = [
  { key: "id", propertyLabel: "Transit gateway ID", getValue: (t) => t.id },
  { key: "description", propertyLabel: "Description", getValue: (t) => t.description },
  { key: "state", propertyLabel: "State", operators: ["=", "!="], getValue: (t) => t.state },
  { key: "asn", propertyLabel: "Amazon side ASN", operators: ["=", "!=", ">", "<"], getValue: (t) => t.amazonSideAsn ?? 64512 },
];

const ATT_FILTERS: AwsPropertyFilterDef<TGWAttachment>[] = [
  { key: "id", propertyLabel: "Attachment ID", getValue: (a) => a.id },
  { key: "tgw", propertyLabel: "Transit gateway ID", getValue: (a) => a.transitGatewayId },
  { key: "vpc", propertyLabel: "VPC ID", getValue: (a) => a.vpcId },
  { key: "state", propertyLabel: "State", operators: ["=", "!="], getValue: (a) => a.state },
];

const TGW_RTB_FILTERS: AwsPropertyFilterDef<TGWRouteTable>[] = [
  { key: "id", propertyLabel: "Route table ID", getValue: (r) => r.id },
  { key: "tgw", propertyLabel: "Transit gateway ID", getValue: (r) => r.transitGatewayId },
  { key: "state", propertyLabel: "State", operators: ["=", "!="], getValue: (r) => r.state },
  { key: "defa", propertyLabel: "Default association", operators: ["=", "!="], getValue: (r) => (r.defaultAssociation ? "yes" : "no") },
  { key: "defp", propertyLabel: "Default propagation", operators: ["=", "!="], getValue: (r) => (r.defaultPropagation ? "yes" : "no") },
];

export function TransitGatewayPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel, splitPanelOpen } = useConsole();
  useLayoutContentType("table");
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

  const tgwCols: AwsColumnDef<TGWSummary>[] = [
    {
      id: "id",
      header: "Transit gateway ID",
      alwaysVisible: true,
      sortValue: (t) => t.id,
      cell: (t) => (
        <AwsCopyableValue value={t.id} copyLabel={`TGW ID ${t.id}`}>
          <ResourceLabel type="tgw" name={<span className="aws-mono">{t.id}</span>} />
        </AwsCopyableValue>
      ),
    },
    { id: "state", header: "State", sortValue: (t) => t.state, cell: (t) => <StatusIndicator type={t.state === "available" ? "success" : "info"}>{t.state}</StatusIndicator> },
    { id: "asn", header: "Amazon side ASN", sortValue: (t) => t.amazonSideAsn ?? 64512, cell: (t) => String(t.amazonSideAsn ?? 64512) },
    { id: "rtb", header: "Default route table", sortValue: (t) => t.defaultRouteTableId || "", cell: (t) => <AwsCopyableValue value={t.defaultRouteTableId} copyLabel="Default route table" /> },
    { id: "desc", header: "Description", sortValue: (t) => t.description || "", cell: (t) => t.description || "—" },
  ];

  const attCols: AwsColumnDef<TGWAttachment>[] = [
    {
      id: "id",
      header: "Attachment ID",
      alwaysVisible: true,
      sortValue: (a) => a.id,
      cell: (a) => (
        <AwsCopyableValue value={a.id} copyLabel={`attachment ID ${a.id}`}>
          <ResourceLabel type="tgw-attachment" name={<span className="aws-mono">{a.id}</span>} />
        </AwsCopyableValue>
      ),
    },
    { id: "tgw", header: "Transit gateway ID", sortValue: (a) => a.transitGatewayId, cell: (a) => <AwsCopyableValue value={a.transitGatewayId} copyLabel="TGW ID" /> },
    { id: "vpc", header: "VPC ID", sortValue: (a) => a.vpcId, cell: (a) => <AwsCopyableValue value={a.vpcId} copyLabel="VPC ID"><ResourceLabel type="vpc" name={<span className="aws-mono">{a.vpcId}</span>} /></AwsCopyableValue> },
    { id: "subs", header: "Subnets", sortValue: (a) => (a.subnetIds ?? []).join(","), cell: (a) => <span className="aws-mono">{(a.subnetIds ?? []).join(", ") || "—"}</span> },
    { id: "state", header: "State", sortValue: (a) => a.state, cell: (a) => <StatusIndicator type={a.state === "available" ? "success" : "info"}>{a.state}</StatusIndicator> },
  ];

  const rtbCols: AwsColumnDef<TGWRouteTable>[] = [
    {
      id: "id",
      header: "Route table ID",
      alwaysVisible: true,
      sortValue: (r) => r.id,
      cell: (r) => (
        <AwsCopyableValue
          value={r.id}
          copyLabel={`TGW route table ID ${r.id}`}
          onFollow={() => {
            rtbCol.setSelectedItems([r]);
            setSelectedRtbId(r.id);
            lastRtbRef.current = null;
            setPanelOpenNonce((n) => n + 1);
          }}
        >
          <ResourceLabel type="tgw-rtb" name={<span className="aws-mono">{r.id}</span>} />
        </AwsCopyableValue>
      ),
    },
    { id: "tgw", header: "Transit gateway ID", sortValue: (r) => r.transitGatewayId, cell: (r) => <AwsCopyableValue value={r.transitGatewayId} copyLabel="TGW ID" /> },
    { id: "defa", header: "Default association", sortValue: (r) => (r.defaultAssociation ? 1 : 0), cell: (r) => (r.defaultAssociation ? "Yes" : "No") },
    { id: "defp", header: "Default propagation", sortValue: (r) => (r.defaultPropagation ? 1 : 0), cell: (r) => (r.defaultPropagation ? "Yes" : "No") },
    { id: "cnt", header: "Routes", sortValue: (r) => r.routes?.length ?? 0, cell: (r) => String(r.routes?.length ?? 0) },
    { id: "state", header: "State", sortValue: (r) => r.state, cell: (r) => <StatusIndicator type={r.state === "available" ? "success" : "info"}>{r.state}</StatusIndicator> },
  ];

  const tgwCol = useAwsCollection<TGWSummary>({
    items: tgws,
    columnDefinitions: tgwCols,
    trackBy: "id",
    storageKey: "tgw.gateways",
    selectionType: "multi",
    filteringProperties: TGW_FILTERS,
    freeTextFilter: (t) => `${t.id} ${t.description || ""} ${t.state}`,
    filteringPlaceholder: "Find transit gateways",
    resetKey: `${activeRegion}-${view}`,
    loading: q.isLoading,
    emptyTitle: "No transit gateways",
    emptySubtitle: `No transit gateways in ${activeRegion}.`,
    tableLabel: "Transit gateways",
  });
  const attCol = useAwsCollection<TGWAttachment>({
    items: attachments,
    columnDefinitions: attCols,
    trackBy: "id",
    storageKey: "tgw.attachments",
    selectionType: "multi",
    filteringProperties: ATT_FILTERS,
    freeTextFilter: (a) => `${a.id} ${a.transitGatewayId} ${a.vpcId}`,
    filteringPlaceholder: "Find attachments",
    resetKey: `${activeRegion}-${view}`,
    loading: q.isLoading,
    emptyTitle: "No attachments",
    emptySubtitle: "No VPC attachments yet.",
    tableLabel: "Transit gateway attachments",
  });
  const rtbCol = useAwsCollection<TGWRouteTable>({
    items: routeTables,
    columnDefinitions: rtbCols,
    trackBy: "id",
    storageKey: "tgw.route-tables",
    selectionType: "multi",
    filteringProperties: TGW_RTB_FILTERS,
    freeTextFilter: (r) => `${r.id} ${r.transitGatewayId}`,
    filteringPlaceholder: "Find route tables",
    resetKey: `${activeRegion}-${view}`,
    loading: q.isLoading,
    emptyTitle: "No route tables",
    emptySubtitle: "No Transit Gateway route tables.",
    tableLabel: "Transit gateway route tables",
  });

  const [selectedTgwId, setSelectedTgwId] = useState<string | null>(null);
  const [selectedAttId, setSelectedAttId] = useState<string | null>(null);
  const [selectedRtbId, setSelectedRtbId] = useState<string | null>(null);
  const [deleteModal, setDeleteModal] = useState<{
    title: string;
    resourceType: string;
    names: string[];
    onConfirm: () => Promise<void>;
  } | null>(null);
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

  // T48: Modify TGW & Peering attachment modals
  const [modifyTgwOpen, setModifyTgwOpen] = useState(false);
  const [modifyDesc, setModifyDesc] = useState("");
  const [peerOpen, setPeerOpen] = useState(false);
  const [peerTargetTgwId, setPeerTargetTgwId] = useState("");
  const [peerAttId, setPeerAttId] = useState("");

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
              {
                id: "tags",
                label: "Tags",
                content: (
                  <Box color="text-body-secondary">
                    Resource <span className="aws-mono">{selectedRtb.id}</span> (use EC2 CreateTags / DeleteTags to manage resource tags).
                  </Box>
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
    if (createAttOpen) {
      return (
        <AwsCreatePage
          title="Create transit gateway attachment"
          iconId="transitgateway"
          service="transitgateway"
          view="attachments"
          description="Attach a VPC to a transit gateway for hub-and-spoke routing."
          submitLabel="Create attachment"
          loading={busy}
          submitDisabled={!attTgwId || !attVpcId || attSubIds.length === 0}
          onCancel={() => setCreateAttOpen(false)}
          onSubmit={() =>
            void run("Created VPC attachment", async () => {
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
          summary={
            <Container header={<Header variant="h2">Summary</Header>}>
              <KeyValuePairs
                columns={1}
                items={[
                  { label: "Transit gateway", value: attTgwId || "—" },
                  { label: "VPC", value: attVpcId || "—" },
                  { label: "Subnets", value: `${attSubIds.length} selected` },
                ]}
              />
            </Container>
          }
        >
          <Container header={<Header variant="h2">Attachment configuration</Header>}>
            <SpaceBetween size="m">
              <FormField label="Transit gateway">
                <Select
                  selectedOption={attTgwId ? { value: attTgwId, label: attTgwId } : null}
                  onChange={({ detail }) => setAttTgwId(detail.selectedOption.value || "")}
                  options={tgws.map((t) => ({ value: t.id, label: t.description ? `${t.id} (${t.description})` : t.id }))}
                />
              </FormField>
              <FormField label="VPC">
                <AwsVpcSelect
                  vpcs={vpcs}
                  value={attVpcId}
                  onChange={(nextVpc) => {
                    setAttVpcId(nextVpc);
                    setAttSubIds([]);
                  }}
                />
              </FormField>
              <FormField label="Subnets">
                <AwsSubnetMultiselect
                  subnets={filteredSubnets}
                  values={attSubIds}
                  onChange={setAttSubIds}
                />
              </FormField>
            </SpaceBetween>
          </Container>
        </AwsCreatePage>
      );
    }
    return (
      <SpaceBetween size="l">
        {banners}
        <Table<TGWAttachment>
          {...attCol.tableProps}
          onSelectionChange={({ detail }) => {
            attCol.setSelectedItems(detail.selectedItems);
            setSelectedAttId(detail.selectedItems.length === 1 ? detail.selectedItems[0].id : null);
          }}
          header={
            <Header
              variant="awsui-h1-sticky"
              counter={attCol.headerCounter}
              info={<AwsInfoLink service="transitgateway" view="attachments" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh attachments" onClick={() => q.refetch()} />
                  <ButtonDropdown
                    disabled={attCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") {
                        const list = [...attCol.selectedItems];
                        setDeleteModal({
                          title: "Delete VPC attachments",
                          resourceType: "attachment",
                          names: list.map((a) => a.id),
                          onConfirm: async () => {
                            for (const a of list) {
                              await awsQuery("ec2", "DeleteTransitGatewayVpcAttachment", { TransitGatewayAttachmentId: a.id }, activeRegion);
                            }
                          },
                        });
                      }
                    }}
                    items={[{ id: "delete", text: "Delete attachment" }]}
                  >
                    Actions
                  </ButtonDropdown>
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
              Transit gateway attachments
            </Header>
          }
        />

        <AwsConfirmDeleteModal
          visible={deleteModal !== null}
          title={deleteModal?.title || "Delete resources"}
          resourceType={deleteModal?.resourceType || "resource"}
          resourceNames={deleteModal?.names || []}
          loading={busy}
          onDismiss={() => setDeleteModal(null)}
          onConfirm={() => {
            if (!deleteModal) return;
            const target = deleteModal;
            void run(target.title, async () => {
              await target.onConfirm();
              setDeleteModal(null);
              setSelectedAttId(null);
            });
          }}
        />

      </SpaceBetween>
    );
  }

  if (view === "route-tables") {
    if (createRtbOpen) {
      return (
        <AwsCreatePage
          title="Create transit gateway route table"
          iconId="transitgateway"
          service="transitgateway"
          view="route-tables"
          description="Create a route table to control routing between transit gateway attachments."
          submitLabel="Create"
          loading={busy}
          submitDisabled={!rtbTgwId}
          onCancel={() => setCreateRtbOpen(false)}
          onSubmit={() =>
            void run("Created TGW route table", async () => {
              await awsQuery("ec2", "CreateTransitGatewayRouteTable", { TransitGatewayId: rtbTgwId }, activeRegion);
              setCreateRtbOpen(false);
            })
          }
        >
          <Container header={<Header variant="h2">Route table configuration</Header>}>
            <FormField label="Transit gateway">
              <Select
                selectedOption={rtbTgwId ? { value: rtbTgwId, label: rtbTgwId } : null}
                onChange={({ detail }) => setRtbTgwId(detail.selectedOption.value || "")}
                options={tgws.map((t) => ({ value: t.id, label: t.id }))}
              />
            </FormField>
          </Container>
        </AwsCreatePage>
      );
    }
    return (
      <SpaceBetween size="l">
        {banners}
        <Table<TGWRouteTable>
          {...rtbCol.tableProps}
          onSelectionChange={({ detail }) => {
            rtbCol.setSelectedItems(detail.selectedItems);
            const next = detail.selectedItems.length === 1 ? detail.selectedItems[0].id : null;
            setSelectedRtbId(next);
            if (next) {
              lastRtbRef.current = null;
              setPanelOpenNonce((n) => n + 1);
            }
          }}
          header={
            <Header
              variant="awsui-h1-sticky"
              counter={rtbCol.headerCounter}
              info={<AwsInfoLink service="transitgateway" view="route-tables" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh route tables" onClick={() => q.refetch()} />
                  <ButtonDropdown
                    disabled={rtbCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") {
                        const list = [...rtbCol.selectedItems];
                        setDeleteModal({
                          title: "Delete route tables",
                          resourceType: "route table",
                          names: list.map((r) => r.id),
                          onConfirm: async () => {
                            for (const r of list) {
                              await awsQuery("ec2", "DeleteTransitGatewayRouteTable", { TransitGatewayRouteTableId: r.id }, activeRegion);
                            }
                          },
                        });
                      }
                    }}
                    items={[{ id: "delete", text: "Delete route table" }]}
                  >
                    Actions
                  </ButtonDropdown>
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
              Transit gateway route tables
            </Header>
          }
        />

        <AwsConfirmDeleteModal
          visible={deleteModal !== null}
          title={deleteModal?.title || "Delete resources"}
          resourceType={deleteModal?.resourceType || "resource"}
          resourceNames={deleteModal?.names || []}
          loading={busy}
          onDismiss={() => setDeleteModal(null)}
          onConfirm={() => {
            if (!deleteModal) return;
            const target = deleteModal;
            void run(target.title, async () => {
              await target.onConfirm();
              setDeleteModal(null);
              setSelectedRtbId(null);
            });
          }}
        />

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

  if (createTgwOpen) {
    return (
      <AwsCreatePage
        title="Create transit gateway"
        iconId="transitgateway"
        service="transitgateway"
        view="gateways"
        description="A transit gateway acts as a regional network hub to interconnect your VPCs."
        submitLabel="Create transit gateway"
        loading={busy}
        onCancel={() => setCreateTgwOpen(false)}
        onSubmit={() =>
          void run("Created transit gateway", async () => {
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
        summary={
          <Container header={<Header variant="h2">Summary</Header>}>
            <KeyValuePairs
              columns={1}
              items={[
                { label: "Description", value: tgwDesc.trim() || "—" },
                { label: "Amazon side ASN", value: tgwAsn || "64512" },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Transit gateway configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Description">
              <Input value={tgwDesc} onChange={({ detail }) => setTgwDesc(detail.value)} placeholder="core-hub" />
            </FormField>
            <FormField label="Amazon side ASN">
              <Input type="number" value={tgwAsn} onChange={({ detail }) => setTgwAsn(detail.value)} />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {banners}
      <Table<TGWSummary>
        {...tgwCol.tableProps}
        onSelectionChange={({ detail }) => {
          tgwCol.setSelectedItems(detail.selectedItems);
          setSelectedTgwId(detail.selectedItems.length === 1 ? detail.selectedItems[0].id : null);
        }}
        header={
          <Header
            variant="awsui-h1-sticky"
            counter={tgwCol.headerCounter}
            info={<AwsInfoLink service="transitgateway" view="gateways" />}
            description="Hub-and-spoke L3 routing connecting multiple VPCs with real route table propagation and blackholes."
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh transit gateways" onClick={() => q.refetch()} />
                <ButtonDropdown
                  disabled={tgwCol.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "modify" && selectedTgw) {
                      setModifyDesc(selectedTgw.description || "");
                      setModifyTgwOpen(true);
                    }
                    if (detail.id === "peer" && selectedTgw) {
                      setPeerTargetTgwId(tgws.find((t) => t.id !== selectedTgw.id)?.id || "");
                      setPeerOpen(true);
                    }
                    if (detail.id === "delete") {
                      const list = [...tgwCol.selectedItems];
                      setDeleteModal({
                        title: "Delete transit gateways",
                        resourceType: "transit gateway",
                        names: list.map((t) => t.id),
                        onConfirm: async () => {
                          for (const t of list) {
                            await awsQuery("ec2", "DeleteTransitGateway", { TransitGatewayId: t.id }, activeRegion);
                          }
                        },
                      });
                    }
                  }}
                  items={[
                    { id: "modify", text: "Modify transit gateway", disabled: tgwCol.selectedItems.length !== 1 },
                    { id: "peer", text: "Create peering attachment", disabled: tgwCol.selectedItems.length !== 1 || tgws.length < 2 },
                    { id: "delete", text: "Delete transit gateway" },
                  ]}
                >
                  Actions
                </ButtonDropdown>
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
            Transit gateways
          </Header>
        }
      />

      <AwsConfirmDeleteModal
        visible={deleteModal !== null}
        title={deleteModal?.title || "Delete resources"}
        resourceType={deleteModal?.resourceType || "resource"}
        resourceNames={deleteModal?.names || []}
        loading={busy}
        onDismiss={() => setDeleteModal(null)}
        onConfirm={() => {
          if (!deleteModal) return;
          const target = deleteModal;
          void run(target.title, async () => {
            await target.onConfirm();
            setDeleteModal(null);
            setSelectedTgwId(null);
          });
        }}
      />

      <Modal
        visible={modifyTgwOpen}
        onDismiss={() => setModifyTgwOpen(false)}
        header={`Modify transit gateway ${selectedTgw?.id || ""}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setModifyTgwOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  selectedTgw &&
                  run(`Modified ${selectedTgw.id}`, async () => {
                    await awsQuery("ec2", "ModifyTransitGateway", { TransitGatewayId: selectedTgw.id, Description: modifyDesc }, activeRegion);
                    setModifyTgwOpen(false);
                  })
                }
              >
                Save
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="Description">
          <Input value={modifyDesc} onChange={({ detail }) => setModifyDesc(detail.value)} />
        </FormField>
      </Modal>

      <Modal
        visible={peerOpen}
        onDismiss={() => setPeerOpen(false)}
        header={`Create peering attachment from ${selectedTgw?.id || ""}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setPeerOpen(false)}>Cancel</Button>
              <Button
                disabled={!peerAttId.trim() || busy}
                onClick={() =>
                  run(`Rejected peering ${peerAttId}`, () =>
                    awsQuery("ec2", "RejectTransitGatewayPeeringAttachment", { TransitGatewayAttachmentId: peerAttId.trim() }, activeRegion),
                  )
                }
              >
                Reject
              </Button>
              <Button
                disabled={!peerAttId.trim() || busy}
                onClick={() =>
                  run(`Accepted peering ${peerAttId}`, () =>
                    awsQuery("ec2", "AcceptTransitGatewayPeeringAttachment", { TransitGatewayAttachmentId: peerAttId.trim() }, activeRegion),
                  )
                }
              >
                Accept
              </Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!selectedTgw || !peerTargetTgwId}
                onClick={() =>
                  selectedTgw &&
                  run("Created TGW peering attachment", async () => {
                    const xml = await awsQuery(
                      "ec2",
                      "CreateTransitGatewayPeeringAttachment",
                      { TransitGatewayId: selectedTgw.id, PeerTransitGatewayId: peerTargetTgwId },
                      activeRegion,
                    );
                    const m = xml.match(/<transitGatewayAttachmentId>([^<]+)<\/transitGatewayAttachmentId>/);
                    if (m) setPeerAttId(m[1]);
                  })
                }
              >
                Create peering
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Peer transit gateway">
            <Select
              selectedOption={peerTargetTgwId ? { value: peerTargetTgwId, label: peerTargetTgwId } : null}
              onChange={({ detail }) => setPeerTargetTgwId(detail.selectedOption.value || "")}
              options={tgws.filter((t) => t.id !== selectedTgw?.id).map((t) => ({ value: t.id, label: `${t.id} (${t.description || "no description"})` }))}
            />
          </FormField>
          <FormField label="Peering attachment ID (for Accept / Reject)">
            <Input value={peerAttId} onChange={({ detail }) => setPeerAttId(detail.value)} placeholder="tgw-attach-..." />
          </FormField>
        </SpaceBetween>
      </Modal>

    </SpaceBetween>
  );
}
