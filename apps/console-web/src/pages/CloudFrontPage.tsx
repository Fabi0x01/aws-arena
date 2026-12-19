import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Checkbox from "@cloudscape-design/components/checkbox";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import { fetchCloudFrontDetail, fetchEdgeOverview } from "../api";
import { awsProxy, awsRest, escapeXml, extractXmlBlocks } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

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

  // CloudFront is global — always pass region: undefined so BFF uses primaryRegion.
  const q = useQuery({ queryKey: ["edge", activeRegion], queryFn: () => fetchEdgeOverview(activeRegion) });
  const dists = q.data?.distributions ?? [];
  const col = useResourceCollection({
    items: dists,
    filterText: (d) => `${d.Id || ""} ${d.DomainName || ""} ${d.Status || ""} ${d.Comment || ""}`,
  });

  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [originDomain, setOriginDomain] = useState("");
  const [comment, setComment] = useState("Arena CloudFront distribution");
  const [invPath, setInvPath] = useState("/*");
  const [editComment, setEditComment] = useState("");
  const [editEnabled, setEditEnabled] = useState(true);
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
    enabled: view === "oac",
  });
  const [oacOpen, setOacOpen] = useState(false);
  const [oacName, setOacName] = useState("");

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
    setSelectedId(null);
    clearSplitPanel();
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
                      { label: "Distribution ID", value: <span className="aws-mono">{d.Id}</span> },
                      {
                        label: "Edge URL",
                        value: <a href={`http://${edgeHost}/`} target="_blank" rel="noreferrer">{edgeHost}</a>,
                      },
                      { label: "Status", value: <StatusIndicator type="success">{detail?.summary?.status || d.Status || "Deployed"}</StatusIndicator> },
                      { label: "ETag", value: <span className="aws-mono">{etag || "—"}</span> },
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
                      onClick={() =>
                        run("Deleted distribution", async () => {
                          await awsRest("cloudfront", "DeleteDistribution", "DELETE", `/2020-05-31/distribution/${encodeURIComponent(d.Id!)}`, {
                            headers: { "If-Match": etag },
                          });
                          setSelectedId(null);
                        })
                      }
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
    const oacs = oacQ.data ?? [];
    return (
      <SpaceBetween size="l">
        <Table
          loading={oacQ.isLoading}
          items={oacs}
          header={
            <Header
              variant="h1"
              counter={`(${oacs.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => oacQ.refetch()} />
                  <Button variant="primary" onClick={() => { setOacName(""); setOacOpen(true); }}>Create origin access control</Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="cloudfront" size="md" /><span>Origin access controls</span></span>
            </Header>
          }
          columnDefinitions={[
            { id: "name", header: "Name", cell: (o) => o.Name || "—" },
            { id: "id", header: "ID", cell: (o) => <span className="aws-mono">{o.Id}</span> },
            { id: "type", header: "Origin type", cell: (o) => o.OriginAccessControlOriginType },
            { id: "sig", header: "Signing", cell: (o) => `${o.SigningBehavior} (${o.SigningProtocol})` },
            {
              id: "act",
              header: "Action",
              cell: (o) => (
                <Button
                  variant="inline-link"
                  onClick={() =>
                    run("Deleted OAC", async () => {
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
                    })
                  }
                >
                  Delete
                </Button>
              ),
            },
          ]}
          empty={<Box textAlign="center">No origin access controls yet.</Box>}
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
      </SpaceBetween>
    );
  }

  return (
    <SpaceBetween size="l">
      <Table
        loading={q.isLoading}
        selectionType="single"
        selectedItems={dists.filter((d) => d.Id === selectedId)}
        onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.Id || null)}
        trackBy="Id"
        header={
          <Header
            variant="h1"
            counter={`(${col.filteredItems.length}/${dists.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <Button variant="primary" onClick={() => { setOriginDomain(""); setCreateOpen(true); }}>
                  Create distribution
                </Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="cloudfront" size="md" /><span>Distributions</span></span>
          </Header>
        }
        filter={col.filterControl("Filter distributions")}
        pagination={col.paginationControl()}
        preferences={col.preferencesControl()}
        items={col.pageItems}
        columnDefinitions={[
          { id: "id", header: "ID", cell: (d) => <ResourceLabel type="distribution"><Link onFollow={() => setSelectedId(d.Id || null)}>{d.Id || "—"}</Link></ResourceLabel> },
          { id: "domain", header: "Domain name", cell: (d) => <span className="aws-mono">{d.DomainName || "—"}</span> },
          { id: "status", header: "Status", cell: (d) => <StatusIndicator type="success">{d.Status || "Deployed"}</StatusIndicator> },
          { id: "comment", header: "Comment", cell: (d) => d.Comment || "—" },
        ]}
        empty={<Box textAlign="center">No CloudFront distributions yet.</Box>}
      />

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create distribution"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCreateOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  run("Created CloudFront distribution", async () => {
                    const xml = `<?xml version="1.0" encoding="UTF-8"?><DistributionConfig xmlns="http://cloudfront.amazonaws.com/doc/2020-05-31/"><CallerReference>cf-${Date.now()}</CallerReference><Comment>${escapeXml(comment)}</Comment><Enabled>true</Enabled><Origins><Quantity>1</Quantity><Items><Origin><Id>origin1</Id><DomainName>${escapeXml(originDomain.trim())}</DomainName><CustomOriginConfig><HTTPPort>80</HTTPPort><HTTPSPort>443</HTTPSPort><OriginProtocolPolicy>http-only</OriginProtocolPolicy></CustomOriginConfig></Origin></Items></Origins><DefaultCacheBehavior><TargetOriginId>origin1</TargetOriginId><ViewerProtocolPolicy>allow-all</ViewerProtocolPolicy><ForwardedValues><QueryString>false</QueryString><Cookies><Forward>none</Forward></Cookies></ForwardedValues><MinTTL>0</MinTTL></DefaultCacheBehavior></DistributionConfig>`;
                    await awsRest("cloudfront", "CreateDistribution", "POST", "/2020-05-31/distribution", {
                      body: xml,
                      headers: { "Content-Type": "application/xml" },
                    });
                    setCreateOpen(false);
                  })
                }
              >
                Create distribution
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Origin domain" description="S3 bucket endpoint or ALB DNS name">
            <Input value={originDomain} onChange={({ detail }) => setOriginDomain(detail.value)} placeholder="my-bucket.s3.us-east-1.amazonaws.com" />
          </FormField>
          <FormField label="Comment"><Input value={comment} onChange={({ detail }) => setComment(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
