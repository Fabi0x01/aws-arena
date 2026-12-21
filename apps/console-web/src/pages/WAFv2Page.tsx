import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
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
import Textarea from "@cloudscape-design/components/textarea";
import Tiles from "@cloudscape-design/components/tiles";
import {
  fetchELBv2Overview,
  fetchWAFv2Overview,
  type WAFIPSet,
  type WAFWebACLEntry,
} from "../api";
import { awsJson } from "../awsClient";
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

const SCOPE_OPTIONS = [
  { value: "REGIONAL", label: "Regional resources (ALB, API Gateway)" },
  { value: "CLOUDFRONT", label: "CloudFront distributions (Global)" },
];

const RULE_PRESETS: Array<{ id: string; label: string; rule: Record<string, unknown> }> = [
  {
    id: "common",
    label: "AWSManagedRulesCommonRuleSet",
    rule: {
      Name: "AWS-AWSManagedRulesCommonRuleSet",
      Priority: 10,
      OverrideAction: { None: {} },
      Statement: { ManagedRuleGroupStatement: { VendorName: "AWS", Name: "AWSManagedRulesCommonRuleSet" } },
      VisibilityConfig: { SampledRequestsEnabled: true, CloudWatchMetricsEnabled: true, MetricName: "CommonRuleSet" },
    },
  },
  {
    id: "sqli-managed",
    label: "AWSManagedRulesSQLiRuleSet",
    rule: {
      Name: "AWS-AWSManagedRulesSQLiRuleSet",
      Priority: 20,
      OverrideAction: { None: {} },
      Statement: { ManagedRuleGroupStatement: { VendorName: "AWS", Name: "AWSManagedRulesSQLiRuleSet" } },
      VisibilityConfig: { SampledRequestsEnabled: true, CloudWatchMetricsEnabled: true, MetricName: "SQLiRuleSet" },
    },
  },
  {
    id: "rate-limit",
    label: "Rate-based limit (100 req/5m)",
    rule: {
      Name: "RateLimit100",
      Priority: 30,
      Action: { Block: {} },
      Statement: { RateBasedStatement: { Limit: 100, AggregateKeyType: "IP" } },
      VisibilityConfig: { SampledRequestsEnabled: true, CloudWatchMetricsEnabled: true, MetricName: "RateLimit100" },
    },
  },
  {
    id: "block-admin",
    label: "Block /admin URI",
    rule: {
      Name: "BlockAdminPath",
      Priority: 40,
      Action: { Block: {} },
      Statement: {
        ByteMatchStatement: {
          SearchString: btoa("/admin"),
          FieldToMatch: { UriPath: {} },
          TextTransformations: [{ Priority: 0, Type: "LOWERCASE" }],
          PositionalConstraint: "STARTS_WITH",
        },
      },
      VisibilityConfig: { SampledRequestsEnabled: true, CloudWatchMetricsEnabled: true, MetricName: "BlockAdminPath" },
    },
  },
  {
    id: "sqli-body",
    label: "SQLi Match Body",
    rule: {
      Name: "BlockSQLiBody",
      Priority: 50,
      Action: { Block: {} },
      Statement: {
        SqliMatchStatement: {
          FieldToMatch: { Body: {} },
          TextTransformations: [{ Priority: 0, Type: "URL_DECODE" }],
        },
      },
      VisibilityConfig: { SampledRequestsEnabled: true, CloudWatchMetricsEnabled: true, MetricName: "BlockSQLiBody" },
    },
  },
];

function SampledRequestsPanel({ webAclArn, wafRegion }: { webAclArn: string; wafRegion: string }) {
  const [items, setItems] = useState<Array<{ Action?: string; RuleNameWithinRuleGroup?: string; Request?: { ClientIP?: string; Method?: string; URI?: string } }>>([]);
  const [loading, setLoading] = useState(false);
  const load = async () => {
    if (!webAclArn) return;
    setLoading(true);
    try {
      const res = await awsJson<{ SampledRequests?: typeof items }>(
        "wafv2",
        "AWSWAF_20190729",
        "GetSampledRequests",
        { WebAclArn: webAclArn, MaxItems: 25 },
        "1.1",
        wafRegion,
      );
      setItems(res.SampledRequests ?? []);
    } catch {
      setItems([]);
    } finally {
      setLoading(false);
    }
  };
  return (
    <SpaceBetween size="xs">
      <Header
        variant="h3"
        actions={
          <Button iconName="refresh" loading={loading} onClick={() => void load()}>
            Load sampled requests
          </Button>
        }
      >
        Sampled requests ({items.length})
      </Header>
      <Table
        variant="embedded"
        items={items}
        columnDefinitions={[
          { id: "act", header: "Action", cell: (r) => <StatusIndicator type={r.Action === "BLOCK" ? "error" : "success"}>{r.Action || "—"}</StatusIndicator> },
          { id: "rule", header: "Rule", cell: (r) => r.RuleNameWithinRuleGroup || "—" },
          { id: "ip", header: "Client IP", cell: (r) => <span className="aws-mono">{r.Request?.ClientIP || "—"}</span> },
          { id: "m", header: "Method", cell: (r) => r.Request?.Method || "—" },
          { id: "uri", header: "URI", cell: (r) => <span className="aws-mono">{r.Request?.URI || "—"}</span> },
        ]}
        empty={<Box textAlign="center">No sampled requests loaded yet.</Box>}
      />
    </SpaceBetween>
  );
}

export function WAFv2Page() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel, splitPanelOpen } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "ip-sets" ? "ip-sets" : "web-acls";

  const [scope, setScope] = useState<"REGIONAL" | "CLOUDFRONT">("REGIONAL");
  const wafRegion = scope === "CLOUDFRONT" ? "us-east-1" : activeRegion;
  useLayoutContentType("table");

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

  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;
  const lastAclRef = useRef<string | null>(null);
  const selectAclRef = useRef<((items: readonly WAFWebACLEntry[]) => void) | null>(null);
  const [deleteAclsModal, setDeleteAclsModal] = useState<WAFWebACLEntry[] | null>(null);
  const [deleteIpsModal, setDeleteIpsModal] = useState<WAFIPSet[] | null>(null);

  const aclColumns = useMemo<AwsColumnDef<WAFWebACLEntry>[]>(
    () => [
      {
        id: "name",
        header: "Name",
        alwaysVisible: true,
        sortValue: (w) => w.summary.Name || w.summary.Id || "",
        cell: (w) => (
          <ResourceLabel type="web-acl">
            <Link
              onFollow={(ev) => {
                ev.preventDefault();
                selectAclRef.current?.([w]);
                lastAclRef.current = null;
                setPanelOpenNonce((n) => n + 1);
              }}
            >
              {w.summary.Name || w.summary.Id || "—"}
            </Link>
          </ResourceLabel>
        ),
      },
      { id: "id", header: "ID", sortValue: (w) => w.summary.Id || "", cell: (w) => <AwsCopyableValue value={w.summary.Id} copyLabel="Web ACL ID" /> },
      {
        id: "assoc",
        header: "Associated resources",
        sortValue: (w) => w.resourceArns.length,
        cell: (w) => (w.resourceArns.length > 0 ? <StatusIndicator type="success">{w.resourceArns.length} attached</StatusIndicator> : "0"),
      },
      { id: "arn", header: "ARN", sortValue: (w) => w.summary.ARN || "", cell: (w) => <AwsCopyableValue value={w.summary.ARN} copyLabel="Web ACL ARN" /> },
    ],
    [],
  );

  const ipColumns = useMemo<AwsColumnDef<WAFIPSet>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (s) => s.Name || s.Id || "", cell: (s) => <ResourceLabel type="ip-set" name={s.Name || s.Id || "—"} /> },
      { id: "ver", header: "IP version", sortValue: (s) => s.IPAddressVersion || "IPV4", cell: (s) => s.IPAddressVersion || "IPV4" },
      { id: "addrs", header: "CIDR addresses", cell: (s) => <span className="aws-mono">{(s.Addresses ?? []).join(", ") || "—"}</span> },
      { id: "id", header: "ID", sortValue: (s) => s.Id || "", cell: (s) => <AwsCopyableValue value={s.Id} copyLabel="IP set ID" /> },
    ],
    [],
  );

  const aclCol = useAwsCollection<WAFWebACLEntry>({
    items: webACLs,
    columnDefinitions: aclColumns,
    trackBy: (w) => w.summary.Id || w.summary.ARN || w.summary.Name || "",
    storageKey: "wafv2.web-acls",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter web ACLs",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (w) => w.summary.Name },
      { key: "id", propertyLabel: "ID", getValue: (w) => w.summary.Id },
    ],
    resetKey: `${scope}-${wafRegion}-${view}`,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No Web ACLs",
    emptySubtitle: `No Web ACLs found for scope ${scope}.`,
    tableLabel: "WAFv2 Web ACLs",
  });
  selectAclRef.current = aclCol.setSelectedItems;

  const ipCol = useAwsCollection<WAFIPSet>({
    items: ipSets,
    columnDefinitions: ipColumns,
    trackBy: (s) => s.Id || s.ARN || s.Name || "",
    storageKey: "wafv2.ip-sets",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter IP sets",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (s) => s.Name },
      { key: "version", propertyLabel: "IP version", getValue: (s) => s.IPAddressVersion || "IPV4" },
    ],
    resetKey: `${scope}-${wafRegion}-${view}`,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No IP sets",
    emptySubtitle: `No IP sets found for scope ${scope}.`,
    tableLabel: "WAFv2 IP sets",
  });

  // Create WebACL modal
  const [createAclOpen, setCreateAclOpen] = useState(false);
  const [aclName, setAclName] = useState("");
  const [aclDesc, setAclDesc] = useState("");
  const [aclDefault, setAclDefault] = useState<"ALLOW" | "BLOCK">("ALLOW");
  const [aclRulePresets, setAclRulePresets] = useState<string[]>([]);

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

  const selectedAcl = aclCol.selectedItems.length === 1 ? aclCol.selectedItems[0] : null;
  const selectedIpSet = ipCol.selectedItems.length === 1 ? ipCol.selectedItems[0] : null;

  useEffect(() => {
    aclCol.setSelectedItems([]);
    ipCol.setSelectedItems([]);
    setCreateAclOpen(false);
    setAssocOpen(false);
    setCreateIpOpen(false);
    setEditIpTarget(null);
    lastAclRef.current = null;
    clearSplitPanel();
    // eslint-disable-next-line react-hooks/exhaustive-deps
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
          <SampledRequestsPanel webAclArn={selectedAcl.summary.ARN || ""} wafRegion={wafRegion} />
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
    if (createIpOpen) {
      return (
        <AwsCreatePage
          title="Create IP set"
          description="Define a set of IPv4 or IPv6 CIDR addresses to reuse in web ACL rules."
          service="wafv2"
          view="ip-sets"
          iconId="wafv2"
          submitLabel="Create IP set"
          loading={busy}
          submitDisabled={!ipName.trim()}
          onCancel={() => setCreateIpOpen(false)}
          onSubmit={() =>
            void run(`Created IP set ${ipName.trim()}`, async () => {
              const addrs = ipAddrs.split(/\r?\n/).map((s) => s.trim()).filter(Boolean);
              await awsJson(
                "wafv2",
                "AWSWAF_20190729",
                "CreateIPSet",
                { Name: ipName.trim(), Scope: scope, IPAddressVersion: ipVersion, Addresses: addrs },
                "1.1",
                wafRegion,
              );
              setCreateIpOpen(false);
            })
          }
        >
          <Container header={<Header variant="h2">IP set details</Header>}>
            <SpaceBetween size="m">
              <FormField label="IP set name">
                <Input value={ipName} onChange={({ detail }) => setIpName(detail.value)} placeholder="blocked-cidrs" />
              </FormField>
              <FormField label="Scope">
                <Box>{scope === "CLOUDFRONT" ? "Global (CloudFront — us-east-1)" : `Regional (${wafRegion})`}</Box>
              </FormField>
              <FormField label="IP version">
                <Tiles
                  value={ipVersion}
                  onChange={({ detail }) => setIpVersion(detail.value === "IPV6" ? "IPV6" : "IPV4")}
                  columns={2}
                  items={[
                    { value: "IPV4", label: "IPv4", description: "CIDR blocks like 10.0.0.0/8." },
                    { value: "IPV6", label: "IPv6", description: "CIDR blocks like 2001:db8::/32." },
                  ]}
                />
              </FormField>
              <FormField label="IP addresses (CIDR)" description="One CIDR block per line.">
                <Textarea rows={5} value={ipAddrs} onChange={({ detail }) => setIpAddrs(detail.value)} />
              </FormField>
            </SpaceBetween>
          </Container>
        </AwsCreatePage>
      );
    }

    return (
      <SpaceBetween size="l">
        {banners}
        <Table<WAFIPSet>
          {...ipCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={ipCol.headerCounter}
              info={<AwsInfoLink service="wafv2" view="ip-sets" />}
              description={scope === "CLOUDFRONT" ? "Scope: Global (CloudFront — us-east-1)" : `Scope: Regional (${wafRegion})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  {scopeSelector}
                  <Button iconName="refresh" onClick={() => q.refetch()} />
                  <ButtonDropdown
                    disabled={ipCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "edit" && selectedIpSet) {
                        setIpAddrs((selectedIpSet.Addresses ?? []).join("\n"));
                        setEditIpTarget(selectedIpSet);
                      } else if (detail.id === "delete") {
                        setDeleteIpsModal([...ipCol.selectedItems]);
                      }
                    }}
                    items={[
                      { id: "edit", text: "Edit CIDRs", disabled: !selectedIpSet },
                      { id: "delete", text: ipCol.selectedItems.length > 1 ? `Delete (${ipCol.selectedItems.length})` : "Delete" },
                    ]}
                  >
                    Actions
                  </ButtonDropdown>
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
        />
        <AwsConfirmDeleteModal
          visible={deleteIpsModal !== null}
          title={`Delete IP set${(deleteIpsModal?.length ?? 0) === 1 ? "" : "s"}`}
          resourceType="IP set"
          resourceNames={(deleteIpsModal ?? []).map((s) => s.Name || s.Id || "")}
          confirmWord={(deleteIpsModal?.length ?? 0) === 1 ? deleteIpsModal![0].Name || "delete" : "delete"}
          loading={busy}
          onDismiss={() => setDeleteIpsModal(null)}
          onConfirm={async () => {
            const items = deleteIpsModal ?? [];
            if (items.length === 0) return;
            await run(`Deleted ${items.length} IP set(s)`, async () => {
              for (const s of items) {
                await awsJson("wafv2", "AWSWAF_20190729", "DeleteIPSet", { Name: s.Name, Id: s.Id, Scope: scope, LockToken: s.LockToken || "" }, "1.1", wafRegion);
              }
              ipCol.setSelectedItems([]);
              setDeleteIpsModal(null);
            });
          }}
        />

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

  if (createAclOpen) {
    return (
      <AwsCreatePage
        title="Create web ACL"
        description="Protect your regional or CloudFront web applications against common exploits."
        service="wafv2"
        view="web-acls"
        iconId="wafv2"
        submitLabel="Create web ACL"
        loading={busy}
        submitDisabled={!aclName.trim()}
        onCancel={() => setCreateAclOpen(false)}
        onSubmit={() =>
          void run(`Created Web ACL ${aclName.trim()}`, async () => {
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
                Rules: aclRulePresets
                  .map((id) => RULE_PRESETS.find((p) => p.id === id)?.rule)
                  .filter(Boolean),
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
        summary={
          <Container header={<Header variant="h2">Summary</Header>}>
            <KeyValuePairs
              items={[
                { label: "Name", value: aclName.trim() || "—" },
                { label: "Scope", value: scope },
                { label: "Default action", value: aclDefault === "BLOCK" ? "Block" : "Allow" },
                { label: "Region", value: wafRegion },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Web ACL details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Web ACL name">
              <Input value={aclName} onChange={({ detail }) => setAclName(detail.value)} placeholder="edge-protect" />
            </FormField>
            <FormField label="Description - optional">
              <Input value={aclDesc} onChange={({ detail }) => setAclDesc(detail.value)} />
            </FormField>
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2">Default web ACL action</Header>}>
          <Tiles
            value={aclDefault}
            onChange={({ detail }) => setAclDefault(detail.value === "BLOCK" ? "BLOCK" : "ALLOW")}
            columns={2}
            items={[
              { value: "ALLOW", label: "Allow", description: "Allow requests that do not match any rule." },
              { value: "BLOCK", label: "Block", description: "Block requests that do not match any rule." },
            ]}
          />
        </Container>
        <Container header={<Header variant="h2" description="Add AWS Managed Rules or custom rule presets.">Visual rule builder (optional)</Header>}>
          <SpaceBetween size="s">
            <SpaceBetween direction="horizontal" size="xs">
              {RULE_PRESETS.map((p) => {
                const added = aclRulePresets.includes(p.id);
                return (
                  <Button
                    key={p.id}
                    variant={added ? "normal" : "normal"}
                    disabled={added}
                    onClick={() => setAclRulePresets((prev) => (prev.includes(p.id) ? prev : [...prev, p.id]))}
                  >
                    + {p.label}
                  </Button>
                );
              })}
            </SpaceBetween>
            {aclRulePresets.length > 0 && (
              <Table
                variant="embedded"
                items={aclRulePresets.map((id) => RULE_PRESETS.find((p) => p.id === id)!).filter(Boolean)}
                columnDefinitions={[
                  { id: "n", header: "Rule", cell: (r) => r.label },
                  {
                    id: "rm",
                    header: "Action",
                    cell: (r) => (
                      <Button variant="inline-link" onClick={() => setAclRulePresets((prev) => prev.filter((x) => x !== r.id))}>
                        Remove
                      </Button>
                    ),
                  },
                ]}
              />
            )}
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {banners}
      <Table<WAFWebACLEntry>
        {...aclCol.tableProps}
        stickyHeader={false}
        onSelectionChange={({ detail }) => {
          aclCol.setSelectedItems(detail.selectedItems);
          if (detail.selectedItems.length === 1) {
            lastAclRef.current = null;
            setPanelOpenNonce((n) => n + 1);
          }
        }}
        header={
          <Header
            variant="h1"
            counter={aclCol.headerCounter}
            info={<AwsInfoLink service="wafv2" view="web-acls" />}
            description={scope === "CLOUDFRONT" ? "Scope: Global (CloudFront — us-east-1)" : `Scope: Regional (${wafRegion})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                {scopeSelector}
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <ButtonDropdown
                  disabled={aclCol.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteAclsModal([...aclCol.selectedItems]);
                  }}
                  items={[{ id: "delete", text: aclCol.selectedItems.length > 1 ? `Delete (${aclCol.selectedItems.length})` : "Delete" }]}
                >
                  Actions
                </ButtonDropdown>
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
      />
      <AwsConfirmDeleteModal
        visible={deleteAclsModal !== null}
        title={`Delete web ACL${(deleteAclsModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="web ACL"
        resourceNames={(deleteAclsModal ?? []).map((w) => w.summary.Name || w.summary.Id || "")}
        confirmWord={(deleteAclsModal?.length ?? 0) === 1 ? deleteAclsModal![0].summary.Name || "delete" : "delete"}
        loading={busy}
        onDismiss={() => setDeleteAclsModal(null)}
        onConfirm={async () => {
          const items = deleteAclsModal ?? [];
          if (items.length === 0) return;
          await run(`Deleted ${items.length} Web ACL(s)`, async () => {
            for (const w of items) {
              await awsJson("wafv2", "AWSWAF_20190729", "DeleteWebACL", { Name: w.summary.Name, Id: w.summary.Id, Scope: scope, LockToken: w.summary.LockToken || "" }, "1.1", wafRegion);
            }
            aclCol.setSelectedItems([]);
            setDeleteAclsModal(null);
          });
        }}
      />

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
