import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { fetchEdgeOverview } from "../api";
import { awsRest, escapeXml } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

export function CloudFrontPage() {
  const { activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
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
  const [busy, setBusy] = useState(false);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      qc.invalidateQueries({ queryKey: ["edge"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (!selectedId) {
      clearSplitPanel();
      return;
    }
    const d = dists.find((x) => x.Id === selectedId);
    if (!d?.Id) {
      clearSplitPanel();
      return;
    }
    setSplitPanel({
      header: `Distribution: ${d.Id}`,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={3}
            items={[
              { label: "Distribution ID", value: <span className="aws-mono">{d.Id}</span> },
              {
                label: "Domain name",
                value: d.DomainName ? <a href={`http://${d.DomainName}:8080`} target="_blank" rel="noreferrer">{d.DomainName}</a> : "—",
              },
              { label: "Status", value: <StatusIndicator type="success">{d.Status || "Deployed"}</StatusIndicator> },
            ]}
          />
          <SpaceBetween direction="horizontal" size="xs">
            <Input value={invPath} onChange={({ detail }) => setInvPath(detail.value)} placeholder="/*" />
            <Button
              variant="primary"
              loading={busy}
              onClick={() =>
                run("Created invalidation", () => {
                  const xml = `<?xml version="1.0" encoding="UTF-8"?><InvalidationBatch xmlns="http://cloudfront.amazonaws.com/doc/2020-05-31/"><Paths><Quantity>1</Quantity><Items><Path>${escapeXml(invPath)}</Path></Items></Paths><CallerReference>inv-${Date.now()}</CallerReference></InvalidationBatch>`;
                  return awsRest("cloudfront", "CreateInvalidation", "POST", `/2020-05-31/distribution/${encodeURIComponent(d.Id!)}/invalidation`, {
                    region: activeRegion,
                    body: xml,
                    headers: { "Content-Type": "application/xml" },
                  });
                })
              }
            >
              Create invalidation
            </Button>
          </SpaceBetween>
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedId, q.data, invPath, busy, activeRegion]);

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
                <Button
                  disabled={!selectedId}
                  onClick={() => selectedId && run("Deleted distribution", () => awsRest("cloudfront", "DeleteDistribution", "DELETE", `/2020-05-31/distribution/${encodeURIComponent(selectedId)}`, { region: activeRegion }))}
                >
                  Delete
                </Button>
                <Button variant="primary" onClick={() => setCreateOpen(true)}>Create distribution</Button>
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
          { id: "id", header: "ID", cell: (d) => <ResourceLabel type="distribution"><Link onFollow={() => setSelectedId(d.Id || null)}>{d.Id}</Link></ResourceLabel> },
          { id: "dom", header: "Domain name", cell: (d) => d.DomainName ? <a href={`http://${d.DomainName}:8080`} target="_blank" rel="noreferrer">{d.DomainName}</a> : "—" },
          { id: "st", header: "Status", cell: (d) => <StatusIndicator type="success">{d.Status || "Deployed"}</StatusIndicator> },
          { id: "cmt", header: "Comment", cell: (d) => d.Comment || "—" },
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
                    const ref = `cf-${Date.now()}`;
                    const xml = `<?xml version="1.0" encoding="UTF-8"?><DistributionConfig xmlns="http://cloudfront.amazonaws.com/doc/2020-05-31/"><CallerReference>${ref}</CallerReference><Comment>${escapeXml(comment)}</Comment><Enabled>true</Enabled><DefaultCacheBehavior><TargetOriginId>origin-1</TargetOriginId><ViewerProtocolPolicy>allow-all</ViewerProtocolPolicy><ForwardedValues><QueryString>false</QueryString><Cookies><Forward>none</Forward></Cookies></ForwardedValues><TrustedSigners><Enabled>false</Enabled><Quantity>0</Quantity></TrustedSigners><MinTTL>0</MinTTL></DefaultCacheBehavior><Origins><Quantity>1</Quantity><Items><Origin><Id>origin-1</Id><DomainName>${escapeXml(originDomain.trim())}</DomainName><CustomOriginConfig><HTTPPort>80</HTTPPort><HTTPSPort>443</HTTPSPort><OriginProtocolPolicy>http-only</OriginProtocolPolicy></CustomOriginConfig></Origin></Items></Origins></DistributionConfig>`;
                    await awsRest("cloudfront", "CreateDistribution", "POST", "/2020-05-31/distribution", {
                      region: activeRegion,
                      body: xml,
                      headers: { "Content-Type": "application/xml" },
                    });
                    setCreateOpen(false);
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
          <FormField label="Origin domain"><Input value={originDomain} onChange={({ detail }) => setOriginDomain(detail.value)} placeholder="my-bucket.s3.amazonaws.com" /></FormField>
          <FormField label="Comment"><Input value={comment} onChange={({ detail }) => setComment(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
