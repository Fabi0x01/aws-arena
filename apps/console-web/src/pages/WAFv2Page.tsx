import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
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
import Textarea from "@cloudscape-design/components/textarea";
import {
  fetchELBv2Overview,
  fetchWAFv2Overview,
  type WAFIPSet,
  type WAFWebACLEntry,
} from "../api";
import { awsJson } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

const SCOPE_OPTIONS = [
  { value: "REGIONAL", label: "Regional resources (ALB, API Gateway)" },
  { value: "CLOUDFRONT", label: "CloudFront distributions (Global)" },
];

export function WAFv2Page() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel, splitPanelOpen } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "ip-sets" ? "ip-sets" : "web-acls";

  const [scope, setScope] = useState<"REGIONAL" | "CLOUDFRONT">("REGIONAL");
  const wafRegion = scope === "CLOUDFRONT" ? "us-east-1" : activeRegion;

  const q = useQuery({
    queryKey: ["wafv2-overview", scope, wafRegion],
    queryFn: () => fetchWAFv2Overview(scope, wafRegion),
  });
  const elbQ = useQuery({
    queryKey: ["elbv2-overview", activeRegion],
    queryFn: () => fetchELBv2Overview(activeRegion),
  });

  const webACLs = q.data?.web_acls ?? [];
  const ipSets = q.data?.ip_sets ?? [];
  const loadBalancers = elbQ.data?.load_balancers ?? [];

  const aclCol = useResourceCollection({
    items: webACLs,
    filterText: (w) => `${w.summary.Name || ""} ${w.summary.Id || ""} ${w.summary.ARN || ""}`,
    resetKey: `${scope}-${wafRegion}-${view}`,
  });
  const ipCol = useResourceCollection({
    items: ipSets,
    filterText: (s) => `${s.Name || ""} ${s.Id || ""} ${(s.Addresses ?? []).join(" ")}`,
    resetKey: `${scope}-${wafRegion}-${view}`,
  });

  const [selectedAclId, setSelectedAclId] = useState<string | null>(null);
  const [selectedIpSetId, setSelectedIpSetId] = useState<string | null>(null);
  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;
  const lastAclRef = useRef<string | null>(null);

  // Create WebACL modal
  const [createAclOpen, setCreateAclOpen] = useState(false);
  const [aclName, setAclName] = useState("");
  const [aclDesc, setAclDesc] = useState("");
  const [aclDefault, setAclDefault] = useState<"ALLOW" | "BLOCK">("ALLOW");

  // Associate resource modal
  const [assocOpen, setAssocOpen] = useState(false);
  const [assocArn, setAssocArn] = useState("");

  // Create / Edit IP Set modals
  const [createIpOpen, setCreateIpOpen] = useState(false);
  const [ipName, setIpName] = useState("");
  const [ipVersion, setIpVersion] = useState<"IPV4" | "IPV6">("IPV4");
  const [ipAddrs, setIpAddrs] = useState("");
  const [editIpTarget, setEditIpTarget] = useState<WAFIPSet | null>(null);

  const [busy, setBusy] = useState(false);

  const selectedAcl = selectedAclId
    ? webACLs.find((w) => (w.summary.Id || w.summary.ARN) === selectedAclId) ?? null
    : null;
  const selectedIpSet = selectedIpSetId
    ? ipSets.find((s) => (s.Id || s.ARN) === selectedIpSetId) ?? null
    : null;

  useEffect(() => {
    setSelectedAclId(null);
    setSelectedIpSetId(null);
    setCreateAclOpen(false);
    setAssocOpen(false);
    setCreateIpOpen(false);
    setEditIpTarget(null);
    lastAclRef.current = null;
    clearSplitPanel();
  }, [view, scope, activeRegion, clearSplitPanel]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      await qc.invalidateQueries({ queryKey: ["wafv2-overview"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (view !== "web-acls" || !selectedAcl) {
      if (view === "web-acls") {
        lastAclRef.current = null;
        clearSplitPanel();
      }
      return;
    }
    const idKey = selectedAcl.summary.Id || selectedAcl.summary.ARN || "";
    const isNew = lastAclRef.current !== idKey;
    lastAclRef.current = idKey;
    const arns = selectedAcl.resourceArns ?? [];

    setSplitPanel({
      open: isNew ? true : splitOpenRef.current,
      header: `Web ACL: ${selectedAcl.summary.Name || idKey}`,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Name", value: selectedAcl.summary.Name || "—" },
              { label: "ID", value: <span className="aws-mono">{selectedAcl.summary.Id || "—"}</span> },
              { label: "Scope", value: scope },
              { label: "ARN", value: <span className="aws-mono">{selectedAcl.summary.ARN || "—"}</span> },
            ]}
          />
          <Header
            variant="h3"
            actions={
              <Button
                variant="primary"
                onClick={() => {
                  setAssocArn(loadBalancers[0]?.arn || "");
                  setAssocOpen(true);
                }}
              >
                Associate resource
              </Button>
            }
          >
            Associated AWS resources ({arns.length})
          </Header>
          <Table<string>
            variant="embedded"
            items={arns}
            trackBy={(a) => a}
            columnDefinitions={[
              { id: "arn", header: "Resource ARN", cell: (a) => <span className="aws-mono">{a}</span> },
              {
                id: "act",
                header: "Action",
                cell: (a) => (
                  <Button
                    variant="inline-link"
                    disabled={busy}
                    onClick={() =>
                      run("Disassociated resource", () =>
                        awsJson(
                          "wafv2",
                          "AWSWAF_20190729",
                          "DisassociateWebACL",
                          { ResourceArn: a },
                          "1.1",
                          wafRegion,
                        ),
                      )
                    }
                  >
                    Disassociate
                  </Button>
                ),
              },
            ]}
            empty={<Box textAlign="center">No resources associated with this Web ACL.</Box>}
          />
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, selectedAcl, scope, wafRegion, loadBalancers, busy, panelOpenNonce]);

  const errEntries = Object.entries(q.data?.errors ?? {});
  const scopeSelector = (
    <div style={{ minWidth: 260 }}>
      <Select
        selectedOption={SCOPE_OPTIONS.find((o) => o.value === scope) ?? SCOPE_OPTIONS[0]}
        onChange={({ detail }) =>
          setScope(detail.selectedOption.value === "CLOUDFRONT" ? "CLOUDFRONT" : "REGIONAL")
        }
        options={SCOPE_OPTIONS}
      />
    </div>
  );

  const banners = (
    <>
      {q.isError && <Alert type="error">{String(q.error)}</Alert>}
      {q.data?.truncated && (
        <Alert type="info">Showing the first 20 items; use AWS CLI for the complete list.</Alert>
      )}
      {errEntries.length > 0 && (
        <Alert type="warning" header="WAFv2 reported errors">
          {errEntries.map(([k, v]) => (
            <div key={k}>
              <strong>{k}:</strong> {v}
            </div>
          ))}
        </Alert>
      )}
    </>
  );

  if (view === "ip-sets") {
    return (
      <SpaceBetween size="l">
        {banners}
        <Table<WAFIPSet>
          loading={q.isLoading}
          selectionType="single"
          selectedItems={selectedIpSet ? ipSets.filter((s) => (s.Id || s.ARN) === (selectedIpSet.Id || selectedIpSet.ARN)) : []}
          onSelectionChange={({ detail }) =>
            setSelectedIpSetId(detail.selectedItems[0]?.Id || detail.selectedItems[0]?.ARN || null)
          }
          trackBy={(s) => s.Id || s.ARN || s.Name || ""}
          header={
            <Header
              variant="h1"
              counter={`(${ipCol.filteredItems.length}/${ipSets.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  {scopeSelector}
                  <Button iconName="refresh" onClick={() => q.refetch()} />
                  <Button
                    disabled={!selectedIpSet || busy}
                    onClick={() => {
                      if (!selectedIpSet) return;
                      setIpAddrs((selectedIpSet.Addresses ?? []).join("\n"));
                      setEditIpTarget(selectedIpSet);
                    }}
                  >
                    Edit CIDRs
                  </Button>
                  <Button
                    disabled={!selectedIpSet || busy}
                    onClick={() =>
                      selectedIpSet &&
                      run(`Deleted IP set ${selectedIpSet.Name || selectedIpSet.Id}`, async () => {
                        await awsJson(
                          "wafv2",
                          "AWSWAF_20190729",
                          "DeleteIPSet",
                          {
                            Name: selectedIpSet.Name,
                            Id: selectedIpSet.Id,
                            Scope: scope,
                            LockToken: selectedIpSet.LockToken || "",
                          },
                          "1.1",
                          wafRegion,
                        );
                        setSelectedIpSetId(null);
                      })
                    }
                  >
                    Delete
                  </Button>
                  <Button
                    variant="primary"
                    onClick={() => {
                      setIpName("");
                      setIpVersion("IPV4");
                      setIpAddrs("10.0.0.0/8");
                      setCreateIpOpen(true);
                    }}
                  >
                    Create IP set
                  </Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap">
                <ServiceIcon id="wafv2" size="md" />
                <span>IP sets</span>
              </span>
            </Header>
          }
          filter={ipCol.filterControl("Filter IP sets")}
          pagination={ipCol.paginationControl()}
          preferences={ipCol.preferencesControl()}
          items={ipCol.pageItems}
          columnDefinitions={[
            { id: "name", header: "Name", cell: (s) => <ResourceLabel type="ip-set" name={s.Name || s.Id || "—"} /> },
            { id: "ver", header: "IP version", cell: (s) => s.IPAddressVersion || "IPV4" },
            {
              id: "addrs",
              header: "CIDR addresses",
              cell: (s) => <span className="aws-mono">{(s.Addresses ?? []).join(", ") || "—"}</span>,
            },
            { id: "id", header: "ID", cell: (s) => <span className="aws-mono">{s.Id || "—"}</span> },
          ]}
          empty={<Box textAlign="center">No IP sets found for scope {scope}.</Box>}
        />

        <Modal
          visible={createIpOpen}
          onDismiss={() => setCreateIpOpen(false)}
          header="Create IP set"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button onClick={() => setCreateIpOpen(false)}>Cancel</Button>
                <Button
                  variant="primary"
                  loading={busy}
                  disabled={!ipName.trim()}
                  onClick={() =>
                    run(`Created IP set ${ipName.trim()}`, async () => {
                      const addrs = ipAddrs
                        .split(/\r?\n/)
                        .map((s) => s.trim())
                        .filter(Boolean);
                      await awsJson(
                        "wafv2",
                        "AWSWAF_20190729",
                        "CreateIPSet",
                        {
                          Name: ipName.trim(),
                          Scope: scope,
                          IPAddressVersion: ipVersion,
                          Addresses: addrs,
                        },
                        "1.1",
                        wafRegion,
                      );
                      setCreateIpOpen(false);
                    })
                  }
                >
                  Create IP set
                </Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <FormField label="IP set name">
              <Input value={ipName} onChange={({ detail }) => setIpName(detail.value)} placeholder="blocked-cidrs" />
            </FormField>
            <FormField label="IP version">
              <Select
                selectedOption={{ value: ipVersion, label: ipVersion }}
                onChange={({ detail }) => setIpVersion(detail.selectedOption.value === "IPV6" ? "IPV6" : "IPV4")}
                options={[
                  { value: "IPV4", label: "IPv4" },
                  { value: "IPV6", label: "IPv6" },
                ]}
              />
            </FormField>
            <FormField label="IP addresses (CIDR)" description="One CIDR block per line.">
              <Textarea rows={4} value={ipAddrs} onChange={({ detail }) => setIpAddrs(detail.value)} />
            </FormField>
          </SpaceBetween>
        </Modal>

        <Modal
          visible={Boolean(editIpTarget)}
          onDismiss={() => setEditIpTarget(null)}
          header={`Edit CIDRs: ${editIpTarget?.Name || ""}`}
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button onClick={() => setEditIpTarget(null)}>Cancel</Button>
                <Button
                  variant="primary"
                  loading={busy}
                  onClick={() =>
                    editIpTarget &&
                    run(`Updated IP set ${editIpTarget.Name}`, async () => {
                      const addrs = ipAddrs
                        .split(/\r?\n/)
                        .map((s) => s.trim())
                        .filter(Boolean);
                      await awsJson(
                        "wafv2",
                        "AWSWAF_20190729",
                        "UpdateIPSet",
                        {
                          Name: editIpTarget.Name,
                          Id: editIpTarget.Id,
                          Scope: scope,
                          LockToken: editIpTarget.LockToken || "",
                          Addresses: addrs,
                        },
                        "1.1",
                        wafRegion,
                      );
                      setEditIpTarget(null);
                    })
                  }
                >
                  Save
                </Button>
              </SpaceBetween>
            </Box>
          }
        >
          <FormField label="IP addresses (CIDR)" description="One CIDR block per line.">
            <Textarea rows={5} value={ipAddrs} onChange={({ detail }) => setIpAddrs(detail.value)} />
          </FormField>
        </Modal>
      </SpaceBetween>
    );
  }

  return (
    <SpaceBetween size="l">
      {banners}
      <Table<WAFWebACLEntry>
        loading={q.isLoading}
        selectionType="single"
        selectedItems={
          selectedAcl
            ? webACLs.filter((w) => (w.summary.Id || w.summary.ARN) === (selectedAcl.summary.Id || selectedAcl.summary.ARN))
            : []
        }
        onSelectionChange={({ detail }) => {
          const item = detail.selectedItems[0];
          const next = item ? item.summary.Id || item.summary.ARN || null : null;
          setSelectedAclId(next);
          if (next) {
            lastAclRef.current = null;
            setPanelOpenNonce((n) => n + 1);
          }
        }}
        trackBy={(w) => w.summary.Id || w.summary.ARN || w.summary.Name || ""}
        header={
          <Header
            variant="h1"
            counter={`(${aclCol.filteredItems.length}/${webACLs.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                {scopeSelector}
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <Button
                  disabled={!selectedAcl || busy}
                  onClick={() =>
                    selectedAcl &&
                    run(`Deleted Web ACL ${selectedAcl.summary.Name || selectedAcl.summary.Id}`, async () => {
                      await awsJson(
                        "wafv2",
                        "AWSWAF_20190729",
                        "DeleteWebACL",
                        {
                          Name: selectedAcl.summary.Name,
                          Id: selectedAcl.summary.Id,
                          Scope: scope,
                          LockToken: selectedAcl.summary.LockToken || "",
                        },
                        "1.1",
                        wafRegion,
                      );
                      setSelectedAclId(null);
                    })
                  }
                >
                  Delete
                </Button>
                <Button
                  variant="primary"
                  onClick={() => {
                    setAclName("");
                    setAclDesc("");
                    setAclDefault("ALLOW");
                    setCreateAclOpen(true);
                  }}
                >
                  Create web ACL
                </Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap">
              <ServiceIcon id="wafv2" size="md" />
              <span>Web ACLs</span>
            </span>
          </Header>
        }
        filter={aclCol.filterControl("Filter web ACLs")}
        pagination={aclCol.paginationControl()}
        preferences={aclCol.preferencesControl()}
        items={aclCol.pageItems}
        columnDefinitions={[
          {
            id: "name",
            header: "Name",
            cell: (w) => (
              <ResourceLabel type="web-acl">
                <Link
                  onFollow={(ev) => {
                    ev.preventDefault();
                    setSelectedAclId(w.summary.Id || w.summary.ARN || null);
                    lastAclRef.current = null;
                    setPanelOpenNonce((n) => n + 1);
                  }}
                >
                  {w.summary.Name || w.summary.Id || "—"}
                </Link>
              </ResourceLabel>
            ),
          },
          { id: "id", header: "ID", cell: (w) => <span className="aws-mono">{w.summary.Id || "—"}</span> },
          {
            id: "assoc",
            header: "Associated resources",
            cell: (w) =>
              w.resourceArns.length > 0 ? (
                <StatusIndicator type="success">{w.resourceArns.length} attached</StatusIndicator>
              ) : (
                "0"
              ),
          },
          { id: "arn", header: "ARN", cell: (w) => <span className="aws-mono">{w.summary.ARN || "—"}</span> },
        ]}
        empty={<Box textAlign="center">No Web ACLs found for scope {scope}.</Box>}
      />

      <Modal
        visible={createAclOpen}
        onDismiss={() => setCreateAclOpen(false)}
        header="Create web ACL"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCreateAclOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!aclName.trim()}
                onClick={() =>
                  run(`Created Web ACL ${aclName.trim()}`, async () => {
                    const name = aclName.trim();
                    await awsJson(
                      "wafv2",
                      "AWSWAF_20190729",
                      "CreateWebACL",
                      {
                        Name: name,
                        Scope: scope,
                        Description: aclDesc.trim() || undefined,
                        DefaultAction: aclDefault === "BLOCK" ? { Block: {} } : { Allow: {} },
                        Rules: [],
                        VisibilityConfig: {
                          SampledRequestsEnabled: true,
                          CloudWatchMetricsEnabled: true,
                          MetricName: name.replace(/[^a-zA-Z0-9_-]/g, "_"),
                        },
                      },
                      "1.1",
                      wafRegion,
                    );
                    setCreateAclOpen(false);
                  })
                }
              >
                Create web ACL
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Web ACL name">
            <Input value={aclName} onChange={({ detail }) => setAclName(detail.value)} placeholder="edge-protect" />
          </FormField>
          <FormField label="Description">
            <Input value={aclDesc} onChange={({ detail }) => setAclDesc(detail.value)} />
          </FormField>
          <FormField label="Default action">
            <Select
              selectedOption={{ value: aclDefault, label: aclDefault === "BLOCK" ? "Block" : "Allow" }}
              onChange={({ detail }) => setAclDefault(detail.selectedOption.value === "BLOCK" ? "BLOCK" : "ALLOW")}
              options={[
                { value: "ALLOW", label: "Allow" },
                { value: "BLOCK", label: "Block" },
              ]}
            />
          </FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={assocOpen}
        onDismiss={() => setAssocOpen(false)}
        header={`Associate resource with ${selectedAcl?.summary.Name || ""}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setAssocOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!selectedAcl?.summary.ARN || !assocArn.trim()}
                onClick={() =>
                  selectedAcl?.summary.ARN &&
                  run("Associated resource with Web ACL", async () => {
                    await awsJson(
                      "wafv2",
                      "AWSWAF_20190729",
                      "AssociateWebACL",
                      {
                        WebACLArn: selectedAcl.summary.ARN,
                        ResourceArn: assocArn.trim(),
                      },
                      "1.1",
                      wafRegion,
                    );
                    setAssocOpen(false);
                  })
                }
              >
                Associate
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          {loadBalancers.length > 0 && (
            <FormField label="Pick an ALB">
              <Select
                selectedOption={
                  loadBalancers.find((lb) => lb.arn === assocArn)
                    ? { value: assocArn, label: loadBalancers.find((lb) => lb.arn === assocArn)!.name || assocArn }
                    : null
                }
                onChange={({ detail }) => setAssocArn(detail.selectedOption.value || "")}
                options={loadBalancers.map((lb) => ({
                  value: lb.arn,
                  label: `${lb.name || lb.arn} (${lb.type || "application"})`,
                }))}
                placeholder="Select load balancer"
              />
            </FormField>
          )}
          <FormField label="Resource ARN">
            <Input
              value={assocArn}
              onChange={({ detail }) => setAssocArn(detail.value)}
              placeholder="arn:aws:elasticloadbalancing:..."
            />
          </FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
