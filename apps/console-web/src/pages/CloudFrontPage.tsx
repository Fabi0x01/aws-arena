import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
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
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import { fetchCloudFrontDetail, fetchEdgeOverview } from "../api";
import { awsProxy, awsRest, escapeXml, extractXmlBlocks } from "../awsClient";
import { ResourceLabel } from "../components/ResourceTable";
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

interface DistributionRow {
  Id?: string;
  DomainName?: string;
  Status?: string;
  Comment?: string;
}

interface OACItem {
  Id: string;
  Name: string;
  OriginAccessControlOriginType: string;
  SigningBehavior: string;
  SigningProtocol: string;
}

export function CloudFrontPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "oac" ? "oac" : "distributions";
  useLayoutContentType("table");

  // CloudFront is global — always pass region: undefined so BFF uses primaryRegion.
  const q = useQuery({ queryKey: ["edge", activeRegion], queryFn: () => fetchEdgeOverview(activeRegion) });
  const dists = (q.data?.distributions ?? []) as DistributionRow[];

  const distSelectRef = useRef<((items: readonly DistributionRow[]) => void) | null>(null);
  const distColumns = useMemo<AwsColumnDef<DistributionRow>[]>(
    () => [
      {
        id: "id",
        header: "ID",
        alwaysVisible: true,
        sortValue: (d) => d.Id || "",
        cell: (d) => <ResourceLabel type="distribution"><Link onFollow={() => distSelectRef.current?.([d])}>{d.Id || "—"}</Link></ResourceLabel>,
      },
      {
        id: "domain",
        header: "Domain name",
        sortValue: (d) => d.DomainName || "",
        cell: (d) => <AwsCopyableValue value={d.DomainName} copyLabel="Domain name" />,
      },
      {
        id: "status",
        header: "Status",
        sortValue: (d) => d.Status || "Deployed",
        cell: (d) => <StatusIndicator type="success">{d.Status || "Deployed"}</StatusIndicator>,
      },
      {
        id: "comment",
        header: "Comment",
        sortValue: (d) => d.Comment || "",
        cell: (d) => d.Comment || "—",
      },
    ],
    [],
  );

  const col = useAwsCollection<DistributionRow>({
    items: dists,
    columnDefinitions: distColumns,
    trackBy: (d) => d.Id || d.DomainName || "",
    storageKey: "cloudfront.distributions",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter distributions",
    filteringProperties: [
      { key: "id", propertyLabel: "ID", getValue: (d) => d.Id },
      { key: "domain", propertyLabel: "Domain name", getValue: (d) => d.DomainName },
      { key: "status", propertyLabel: "Status", getValue: (d) => d.Status || "Deployed" },
      { key: "comment", propertyLabel: "Comment", getValue: (d) => d.Comment },
    ],
    resetKey: view,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No distributions",
    emptySubtitle: "No CloudFront distributions yet.",
    emptyAction: <Button variant="primary" onClick={() => { setOriginDomain(""); setCreateOpen(true); }}>Create distribution</Button>,
    tableLabel: "CloudFront distributions",
  });
  distSelectRef.current = col.setSelectedItems;

  const selectedId = col.selectedItems.length === 1 ? (col.selectedItems[0].Id || null) : null;
  const [createOpen, setCreateOpen] = useState(false);
  const [originDomain, setOriginDomain] = useState("");
  const [comment, setComment] = useState("Arena CloudFront distribution");
  const [defaultRootObject, setDefaultRootObject] = useState("index.html");
  const [viewerPolicy, setViewerPolicy] = useState("allow-all");
  const [cfCompress, setCfCompress] = useState(true);
  const [cfOacId, setCfOacId] = useState("");
  const [invPath, setInvPath] = useState("/*");
  const [editComment, setEditComment] = useState("");
  const [editEnabled, setEditEnabled] = useState(true);
  const [deleteDistModal, setDeleteDistModal] = useState<DistributionRow | null>(null);
  const [deleteOacModal, setDeleteOacModal] = useState<OACItem[] | null>(null);
  const [busy, setBusy] = useState(false);

  const detailQ = useQuery({
    queryKey: ["cf-detail", selectedId],
    queryFn: () => fetchCloudFrontDetail(selectedId!),
    enabled: view === "distributions" && Boolean(selectedId),
  });

  const oacQ = useQuery({
    queryKey: ["cf-oac"],
    queryFn: async () => {
      const xml = await awsRest("cloudfront", "ListOriginAccessControls", "GET", "/2020-05-31/origin-access-control");
      return extractXmlBlocks(xml, "OriginAccessControlSummary", ["Id", "Name", "OriginAccessControlOriginType", "SigningBehavior", "SigningProtocol"]).map((b): OACItem => ({
        Id: b.Id || "",
        Name: b.Name || "",
        OriginAccessControlOriginType: b.OriginAccessControlOriginType || "s3",
        SigningBehavior: b.SigningBehavior || "always",
        SigningProtocol: b.SigningProtocol || "sigv4",
      }));
    },
    enabled: view === "oac" || createOpen,
  });
  const [oacOpen, setOacOpen] = useState(false);
  const [oacName, setOacName] = useState("");

  const oacColumns = useMemo<AwsColumnDef<OACItem>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (o) => o.Name || "", cell: (o) => o.Name || "—" },
      { id: "id", header: "ID", sortValue: (o) => o.Id, cell: (o) => <AwsCopyableValue value={o.Id} copyLabel="OAC ID" /> },
      { id: "type", header: "Origin type", sortValue: (o) => o.OriginAccessControlOriginType, cell: (o) => o.OriginAccessControlOriginType },
      { id: "sig", header: "Signing", sortValue: (o) => `${o.SigningBehavior} (${o.SigningProtocol})`, cell: (o) => `${o.SigningBehavior} (${o.SigningProtocol})` },
    ],
    [],
  );

  const oacCol = useAwsCollection<OACItem>({
    items: oacQ.data ?? [],
    columnDefinitions: oacColumns,
    trackBy: (o) => o.Id,
    storageKey: "cloudfront.oac",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter origin access controls",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (o) => o.Name },
      { key: "id", propertyLabel: "ID", getValue: (o) => o.Id },
      { key: "type", propertyLabel: "Origin type", getValue: (o) => o.OriginAccessControlOriginType },
      { key: "signing", propertyLabel: "Signing", getValue: (o) => `${o.SigningBehavior} (${o.SigningProtocol})` },
    ],
    resetKey: view,
    stickyHeader: false,
    loading: oacQ.isLoading,
    emptyTitle: "No origin access controls",
    emptySubtitle: "No origin access controls yet.",
    emptyAction: <Button variant="primary" onClick={() => { setOacName(""); setOacOpen(true); }}>Create origin access control</Button>,
    tableLabel: "Origin access controls",
  });

  useEffect(() => {
    const s = detailQ.data?.summary;
    if (!s) return;
    setEditComment(s.comment || "");
    setEditEnabled((s.enabled || "true").toLowerCase() !== "false");
  }, [detailQ.data]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      qc.invalidateQueries({ queryKey: ["edge"] });
      qc.invalidateQueries({ queryKey: ["cf-detail"] });
      qc.invalidateQueries({ queryKey: ["cf-oac"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    col.setSelectedItems([]);
    oacCol.setSelectedItems([]);
    clearSplitPanel();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, clearSplitPanel]);

  useEffect(() => {
    if (!selectedId || view !== "distributions") {
      clearSplitPanel();
      return;
    }
    const d = dists.find((x) => x.Id === selectedId);
    if (!d?.Id) {
      clearSplitPanel();
      return;
    }
    const detail = detailQ.data;
    const invs = detail?.invalidations ?? [];
    const etag = detail?.etag || "";
    const updateConfigXml = () => {
      const raw = detail?.config_xml || "";
      const doc = new DOMParser().parseFromString(raw, "application/xml");
      if (doc.querySelector("parsererror")) {
        throw new Error("Malformed DistributionConfig XML received from CloudFront");
      }
      const root = doc.documentElement;
      const setDirect = (tag: string, val: string) => {
        const el = Array.from(root.children).find((c) => c.localName === tag);
        if (el) {
          el.textContent = val;
        } else {
          const created = doc.createElementNS(root.namespaceURI || "", tag);
          created.textContent = val;
          root.appendChild(created);
        }
      };
      setDirect("Comment", editComment);
      setDirect("Enabled", editEnabled ? "true" : "false");
      return new XMLSerializer().serializeToString(doc);
    };
    const edgeHost = `${d.Id.toLowerCase()}.cf.ingress.localhost:8080`;
    setSplitPanel({
      header: `Distribution: ${d.Id}`,
      content: (
        <Tabs
          tabs={[
            {
              id: "general",
              label: "General",
              content: (
                <SpaceBetween size="m">
                  <KeyValuePairs
                    columns={3}
                    items={[
                      { label: "Distribution ID", value: <AwsCopyableValue value={d.Id} copyLabel="Distribution ID" /> },
                      {
                        label: "Edge URL",
                        value: <a href={`http://${edgeHost}/`} target="_blank" rel="noreferrer">{edgeHost}</a>,
                      },
                      { label: "Status", value: <StatusIndicator type="success">{detail?.summary?.status || d.Status || "Deployed"}</StatusIndicator> },
                      { label: "ETag", value: <AwsCopyableValue value={etag} copyLabel="ETag" /> },
                    ]}
                  />
                  <FormField label="Comment"><Input value={editComment} onChange={({ detail: ev }) => setEditComment(ev.value)} /></FormField>
                  <Checkbox checked={editEnabled} onChange={({ detail: ev }) => setEditEnabled(ev.checked)}>Distribution enabled</Checkbox>
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button
                      variant="primary"
                      loading={busy}
                      disabled={!etag || !detail?.config_xml}
                      onClick={() =>
                        run("Updated distribution", () =>
                          awsRest("cloudfront", "UpdateDistribution", "PUT", `/2020-05-31/distribution/${encodeURIComponent(d.Id!)}/config`, {
                            body: updateConfigXml(),
                            headers: { "Content-Type": "application/xml", "If-Match": etag },
                          }),
                        )
                      }
                    >
                      Save changes
                    </Button>
                    <Button
                      disabled={!etag || (detail?.summary?.enabled || "true").toLowerCase() !== "false"}
                      onClick={() => setDeleteDistModal(d)}
                    >
                      Delete (requires disabled)
                    </Button>
                  </SpaceBetween>
                </SpaceBetween>
              ),
            },
            {
              id: "invalidations",
              label: `Invalidations (${invs.length})`,
              content: (
                <SpaceBetween size="m">
                  <SpaceBetween direction="horizontal" size="xs">
                    <Input value={invPath} onChange={({ detail: ev }) => setInvPath(ev.value)} placeholder="/*" />
                    <Button
                      variant="primary"
                      loading={busy}
                      onClick={() =>
                        run("Created invalidation", () => {
                          const xml = `<?xml version="1.0" encoding="UTF-8"?><InvalidationBatch xmlns="http://cloudfront.amazonaws.com/doc/2020-05-31/"><Paths><Quantity>1</Quantity><Items><Path>${escapeXml(invPath)}</Path></Items></Paths><CallerReference>inv-${Date.now()}</CallerReference></InvalidationBatch>`;
                          return awsRest("cloudfront", "CreateInvalidation", "POST", `/2020-05-31/distribution/${encodeURIComponent(d.Id!)}/invalidation`, {
                            body: xml,
                            headers: { "Content-Type": "application/xml" },
                          });
                        })
                      }
                    >
                      Create invalidation
                    </Button>
                  </SpaceBetween>
                  <Table
                    variant="embedded"
                    items={invs}
                    columnDefinitions={[
                      { id: "id", header: "ID", cell: (i) => <span className="aws-mono">{i.Id || "—"}</span> },
                      { id: "st", header: "Status", cell: (i) => <StatusIndicator type="success">{i.Status || "Completed"}</StatusIndicator> },
                      { id: "ts", header: "Created", cell: (i) => i.CreateTime || "—" },
                    ]}
                    empty={<Box textAlign="center">No invalidations yet.</Box>}
                  />
                </SpaceBetween>
              ),
            },
          ]}
        />
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedId, view, q.data, detailQ.data, invPath, editComment, editEnabled, busy]);

  if (view === "oac") {
    return (
      <SpaceBetween size="l">
        <Table
          {...oacCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={oacCol.headerCounter}
              info={<AwsInfoLink service="cloudfront" view="oac" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh OAC" onClick={() => oacQ.refetch()} />
                  <ButtonDropdown
                    disabled={oacCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") setDeleteOacModal([...oacCol.selectedItems]);
                    }}
                    items={[{ id: "delete", text: oacCol.selectedItems.length > 1 ? `Delete (${oacCol.selectedItems.length})` : "Delete" }]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => { setOacName(""); setOacOpen(true); }}>Create origin access control</Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="cloudfront" size="md" /><span>Origin access controls</span></span>
            </Header>
          }
        />
        <Modal
          visible={oacOpen}
          onDismiss={() => setOacOpen(false)}
          header="Create origin access control"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button onClick={() => setOacOpen(false)}>Cancel</Button>
                <Button
                  variant="primary"
                  loading={busy}
                  disabled={!oacName.trim()}
                  onClick={() =>
                    run("Created OAC", async () => {
                      const xml = `<?xml version="1.0" encoding="UTF-8"?><OriginAccessControlConfig xmlns="http://cloudfront.amazonaws.com/doc/2020-05-31/"><Name>${escapeXml(oacName.trim())}</Name><Description>Arena OAC</Description><SigningProtocol>sigv4</SigningProtocol><SigningBehavior>always</SigningBehavior><OriginAccessControlOriginType>s3</OriginAccessControlOriginType></OriginAccessControlConfig>`;
                      await awsRest("cloudfront", "CreateOriginAccessControl", "POST", "/2020-05-31/origin-access-control", {
                        body: xml,
                        headers: { "Content-Type": "application/xml" },
                      });
                      setOacOpen(false);
                    })
                  }
                >
                  Create
                </Button>
              </SpaceBetween>
            </Box>
          }
        >
          <FormField label="Name"><Input value={oacName} onChange={({ detail }) => setOacName(detail.value)} placeholder="s3-oac" /></FormField>
        </Modal>

        <AwsConfirmDeleteModal
          visible={deleteOacModal !== null}
          title={`Delete origin access control${(deleteOacModal?.length ?? 0) === 1 ? "" : "s"}`}
          resourceType="origin access control"
          resourceNames={(deleteOacModal ?? []).map((o) => o.Name || o.Id)}
          confirmWord="delete"
          loading={busy}
          onDismiss={() => setDeleteOacModal(null)}
          onConfirm={() => {
            const items = deleteOacModal ?? [];
            if (items.length === 0) return;
            void run(`Deleted ${items.length} OAC(s)`, async () => {
              for (const o of items) {
                const getResp = await awsProxy({ service: "cloudfront", action: "GetOriginAccessControl", method: "GET", path: `/2020-05-31/origin-access-control/${encodeURIComponent(o.Id)}` });
                if (getResp.status >= 400) {
                  throw new Error(`Failed to fetch OAC ETag (HTTP ${getResp.status})`);
                }
                const etag = getResp.headers.get("ETag") || getResp.headers.get("etag") || "";
                if (!etag) {
                  throw new Error("Missing ETag header from GetOriginAccessControl");
                }
                await awsRest("cloudfront", "DeleteOriginAccessControl", "DELETE", `/2020-05-31/origin-access-control/${encodeURIComponent(o.Id)}`, {
                  headers: { "If-Match": etag },
                });
              }
              oacCol.setSelectedItems([]);
              setDeleteOacModal(null);
            });
          }}
        />
      </SpaceBetween>
    );
  }

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create distribution"
        description="Deliver content with low latency using an Amazon CloudFront web distribution."
        service="cloudfront"
        view="distributions"
        iconId="cloudfront"
        submitLabel="Create distribution"
        loading={busy}
        submitDisabled={!originDomain.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() =>
          void run("Created CloudFront distribution", async () => {
            const oacXml = cfOacId ? `<OriginAccessControlId>${escapeXml(cfOacId)}</OriginAccessControlId>` : "";
            const xml = `<?xml version="1.0" encoding="UTF-8"?><DistributionConfig xmlns="http://cloudfront.amazonaws.com/doc/2020-05-31/"><CallerReference>cf-${Date.now()}</CallerReference><Comment>${escapeXml(comment)}</Comment><DefaultRootObject>${escapeXml(defaultRootObject.trim())}</DefaultRootObject><Enabled>true</Enabled><Origins><Quantity>1</Quantity><Items><Origin><Id>origin1</Id><DomainName>${escapeXml(originDomain.trim())}</DomainName>${oacXml}<CustomOriginConfig><HTTPPort>80</HTTPPort><HTTPSPort>443</HTTPSPort><OriginProtocolPolicy>http-only</OriginProtocolPolicy></CustomOriginConfig></Origin></Items></Origins><DefaultCacheBehavior><TargetOriginId>origin1</TargetOriginId><ViewerProtocolPolicy>${escapeXml(viewerPolicy)}</ViewerProtocolPolicy><Compress>${cfCompress ? "true" : "false"}</Compress><ForwardedValues><QueryString>false</QueryString><Cookies><Forward>none</Forward></Cookies></ForwardedValues><MinTTL>0</MinTTL></DefaultCacheBehavior></DistributionConfig>`;
            await awsRest("cloudfront", "CreateDistribution", "POST", "/2020-05-31/distribution", {
              body: xml,
              headers: { "Content-Type": "application/xml" },
            });
            setCreateOpen(false);
          })
        }
        summary={
          <Container header={<Header variant="h2">Distribution summary</Header>}>
            <KeyValuePairs
              items={[
                { label: "Origin domain", value: originDomain.trim() || "—" },
                { label: "Viewer protocol", value: "allow-all" },
                { label: "Origin protocol", value: "http-only" },
                { label: "Default cache TTL", value: "0s (min)" },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Origin</Header>}>
          <SpaceBetween size="m">
            <FormField label="Origin domain" description="S3 bucket endpoint or ALB DNS name">
              <Input value={originDomain} onChange={({ detail }) => setOriginDomain(detail.value)} placeholder="my-bucket.s3.us-east-1.amazonaws.com" />
            </FormField>
            <FormField label="Origin Access Control (OAC) - optional">
              <Select
                selectedOption={cfOacId ? { value: cfOacId, label: (oacQ.data ?? []).find((o) => o.Id === cfOacId)?.Name || cfOacId } : { value: "", label: "None" }}
                onChange={({ detail }) => setCfOacId(detail.selectedOption.value || "")}
                options={[{ value: "", label: "None" }, ...(oacQ.data ?? []).map((o) => ({ value: o.Id, label: `${o.Name} (${o.Id})` }))]}
              />
            </FormField>
            <FormField label="Default root object - optional">
              <Input value={defaultRootObject} onChange={({ detail }) => setDefaultRootObject(detail.value)} placeholder="index.html" />
            </FormField>
            <FormField label="Viewer protocol policy">
              <Select
                selectedOption={{ value: viewerPolicy, label: viewerPolicy }}
                onChange={({ detail }) => setViewerPolicy(detail.selectedOption.value || "allow-all")}
                options={[
                  { value: "allow-all", label: "HTTP and HTTPS (allow-all)" },
                  { value: "redirect-to-https", label: "Redirect HTTP to HTTPS" },
                  { value: "https-only", label: "HTTPS only" },
                ]}
              />
            </FormField>
            <Checkbox checked={cfCompress} onChange={({ detail }) => setCfCompress(detail.checked)}>
              Compress objects automatically (gzip)
            </Checkbox>
            <FormField label="Comment - optional">
              <Input value={comment} onChange={({ detail }) => setComment(detail.value)} />
            </FormField>
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2">Default cache behavior</Header>}>
          <KeyValuePairs
            columns={3}
            items={[
              { label: "Target origin", value: "origin1" },
              { label: "Viewer protocol policy", value: "HTTP and HTTPS (allow-all)" },
              { label: "Query strings & cookies", value: "None forwarded" },
            ]}
          />
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      <Table
        {...col.tableProps}
        stickyHeader={false}
        header={
          <Header
            variant="h1"
            counter={col.headerCounter}
            info={<AwsInfoLink service="cloudfront" view="distributions" />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh distributions" onClick={() => q.refetch()} />
                <ButtonDropdown
                  disabled={col.selectedItems.length !== 1 || busy}
                  onItemClick={({ detail }) => {
                    const target = col.selectedItems[0];
                    if (!target) return;
                    if (detail.id === "delete") setDeleteDistModal(target);
                  }}
                  items={[
                    {
                      id: "delete",
                      text: "Delete (requires disabled)",
                      disabled: !detailQ.data?.etag || (detailQ.data?.summary?.enabled || "true").toLowerCase() !== "false",
                    },
                  ]}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => { setOriginDomain(""); setCreateOpen(true); }}>
                  Create distribution
                </Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="cloudfront" size="md" /><span>Distributions</span></span>
          </Header>
        }
      />

      <AwsConfirmDeleteModal
        visible={deleteDistModal !== null}
        title="Delete distribution"
        resourceType="distribution"
        resourceNames={deleteDistModal?.Id ? [deleteDistModal.Id] : []}
        confirmWord={deleteDistModal?.Id || "delete"}
        loading={busy}
        onDismiss={() => setDeleteDistModal(null)}
        onConfirm={() => {
          const target = deleteDistModal;
          const etag = detailQ.data?.etag || "";
          if (!target?.Id || !etag) return;
          void run("Deleted distribution", async () => {
            await awsRest("cloudfront", "DeleteDistribution", "DELETE", `/2020-05-31/distribution/${encodeURIComponent(target.Id!)}`, {
              headers: { "If-Match": etag },
            });
            col.setSelectedItems([]);
            setDeleteDistModal(null);
          });
        }}
      />
    </SpaceBetween>
  );
}
