import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import ColumnLayout from "@cloudscape-design/components/column-layout";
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
import Tiles from "@cloudscape-design/components/tiles";
import {
  apiGet,
  fetchELBv2Overview,
  type LoadBalancer,
  type TargetGroup,
} from "../api";
import { awsQuery } from "../awsClient";
import type { CapabilityManifest } from "../capabilities";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  AwsSecurityGroupMultiselect,
  AwsSubnetMultiselect,
  useAwsCollection,
  type AwsColumnDef,
  type AwsPropertyFilterDef,
} from "../components/aws";
import { ResourceLabel } from "../components/ResourceTable";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { useVPCOverview } from "./VPCPage";

const LB_FILTERS: AwsPropertyFilterDef<LoadBalancer>[] = [
  { key: "name", propertyLabel: "Name", getValue: (lb) => lb.name },
  { key: "dns_name", propertyLabel: "DNS name", getValue: (lb) => lb.dns_name },
  { key: "type", propertyLabel: "Type", operators: ["=", "!="], getValue: (lb) => lb.type },
  { key: "scheme", propertyLabel: "Scheme", operators: ["=", "!="], getValue: (lb) => lb.scheme },
  { key: "state", propertyLabel: "State", operators: ["=", "!="], getValue: (lb) => lb.state },
];

const TG_FILTERS: AwsPropertyFilterDef<TargetGroup>[] = [
  { key: "name", propertyLabel: "Name", getValue: (tg) => tg.name },
  { key: "protocol", propertyLabel: "Protocol", operators: ["=", "!="], getValue: (tg) => tg.protocol },
  { key: "port", propertyLabel: "Port", operators: ["=", "!=", ">", "<"], getValue: (tg) => tg.port },
  { key: "vpc_id", propertyLabel: "VPC ID", getValue: (tg) => tg.vpc_id },
];

export function LoadBalancersPage({
  manifest: _manifest,
  embeddedView,
}: {
  manifest?: CapabilityManifest;
  embeddedView?: "load-balancers" | "target-groups";
}) {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  useLayoutContentType("table");
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = embeddedView || (route.view === "target-groups" ? "target-groups" : "load-balancers");

  const elbQ = useQuery({ queryKey: ["elbv2", activeRegion], queryFn: () => fetchELBv2Overview(activeRegion) });
  const vpcQ = useVPCOverview();
  const instQ = useQuery({
    queryKey: ["ec2-instances", activeRegion],
    queryFn: () => apiGet<{ instances: Array<{ id: string; state: string; private_ip: string }> }>(`/api/console/ec2/instances?region=${encodeURIComponent(activeRegion)}`),
  });

  const lbs = elbQ.data?.load_balancers ?? [];
  const tgs = elbQ.data?.target_groups ?? [];
  const lbCols: AwsColumnDef<LoadBalancer>[] = [
    {
      id: "name",
      header: "Name",
      alwaysVisible: true,
      sortValue: (lb) => lb.name,
      cell: (lb) => (
        <ResourceLabel type="alb">
          <Link onFollow={() => { lbCol.setSelectedItems([lb]); setSelectedArn(lb.arn); }}>{lb.name}</Link>
        </ResourceLabel>
      ),
    },
    {
      id: "dns",
      header: "DNS name",
      sortValue: (lb) => lb.dns_name,
      cell: (lb) => (
        <AwsCopyableValue value={lb.dns_name} copyLabel={`DNS name ${lb.dns_name}`}>
          <a href={`http://${lb.dns_name}:8080`} target="_blank" rel="noreferrer">
            {lb.dns_name}
          </a>
        </AwsCopyableValue>
      ),
    },
    { id: "type", header: "Type", sortValue: (lb) => lb.type, cell: (lb) => lb.type },
    { id: "scheme", header: "Scheme", sortValue: (lb) => lb.scheme, cell: (lb) => lb.scheme },
    { id: "state", header: "State", sortValue: (lb) => lb.state, cell: (lb) => <StatusIndicator type="success">{lb.state}</StatusIndicator> },
    { id: "arn", header: "ARN", defaultVisible: false, sortValue: (lb) => lb.arn, cell: (lb) => <AwsCopyableValue value={lb.arn} copyLabel="Load balancer ARN" /> },
  ];
  const tgCols: AwsColumnDef<TargetGroup>[] = [
    {
      id: "name",
      header: "Name",
      alwaysVisible: true,
      sortValue: (t) => t.name,
      cell: (t) => (
        <ResourceLabel type="target-group">
          <Link onFollow={() => { tgCol.setSelectedItems([t]); setSelectedArn(t.arn); }}>{t.name}</Link>
        </ResourceLabel>
      ),
    },
    { id: "proto", header: "Protocol", sortValue: (t) => t.protocol, cell: (t) => t.protocol },
    { id: "port", header: "Port", sortValue: (t) => t.port, cell: (t) => t.port },
    { id: "vpc", header: "VPC ID", sortValue: (t) => t.vpc_id, cell: (t) => <AwsCopyableValue value={t.vpc_id} copyLabel={`VPC ID ${t.vpc_id}`} /> },
    {
      id: "health",
      header: "Healthy / Total",
      sortValue: (t) => (t.health || []).filter((h) => h.state === "healthy").length,
      cell: (t) => {
        const list = t.health || [];
        const ok = list.filter((h) => h.state === "healthy").length;
        return `${ok} / ${list.length}`;
      },
    },
    { id: "arn", header: "ARN", defaultVisible: false, sortValue: (t) => t.arn, cell: (t) => <AwsCopyableValue value={t.arn} copyLabel="Target group ARN" /> },
  ];
  const lbCol = useAwsCollection<LoadBalancer>({
    items: lbs,
    columnDefinitions: lbCols,
    trackBy: "arn",
    storageKey: "elbv2.load-balancers",
    selectionType: "multi",
    filteringProperties: LB_FILTERS,
    freeTextFilter: (lb) => `${lb.name} ${lb.dns_name} ${lb.type} ${lb.scheme} ${lb.state}`,
    filteringPlaceholder: "Filter load balancers",
    resetKey: `${activeRegion}-${view}`,
    loading: elbQ.isLoading,
    emptyTitle: "No load balancers",
    emptySubtitle: "No load balancers yet.",
    tableLabel: "Load Balancers",
  });
  const tgCol = useAwsCollection<TargetGroup>({
    items: tgs,
    columnDefinitions: tgCols,
    trackBy: "arn",
    storageKey: "elbv2.target-groups",
    selectionType: "multi",
    filteringProperties: TG_FILTERS,
    freeTextFilter: (tg) => `${tg.name} ${tg.protocol} ${tg.port} ${tg.vpc_id}`,
    filteringPlaceholder: "Filter target groups",
    resetKey: `${activeRegion}-${view}`,
    loading: elbQ.isLoading,
    emptyTitle: "No target groups",
    emptySubtitle: "No target groups yet.",
    tableLabel: "Target Groups",
  });
  const listeners = elbQ.data?.listeners ?? [];
  const rules = elbQ.data?.rules ?? [];
  const vpcs = vpcQ.data?.vpcs ?? [];
  const subnets = vpcQ.data?.subnets ?? [];
  const sgs = vpcQ.data?.security_groups ?? [];
  const instances = instQ.data?.instances ?? [];

  const [selectedArn, setSelectedArn] = useState<string | null>(null);
  const [deleteLbsModal, setDeleteLbsModal] = useState<LoadBalancer[] | null>(null);
  const [deleteTgsModal, setDeleteTgsModal] = useState<TargetGroup[] | null>(null);
  const [busy, setBusy] = useState(false);

  // LB create modal
  const [lbOpen, setLbOpen] = useState(false);
  const [lbName, setLbName] = useState("");
  const [lbType, setLbType] = useState("application");
  const [lbScheme, setLbScheme] = useState("internet-facing");
  const [lbSubnets, setLbSubnets] = useState<string[]>([]);
  const [lbSgs, setLbSgs] = useState<string[]>([]);

  // TG create modal
  const [tgOpen, setTgOpen] = useState(false);
  const [tgName, setTgName] = useState("");
  const [tgType, setTgType] = useState("instance");
  const [tgProto, setTgProto] = useState("HTTP");
  const [tgPort, setTgPort] = useState("80");
  const [tgVpc, setTgVpc] = useState("");
  const [tgHealthPath, setTgHealthPath] = useState("/");

  // Register target modal
  const [regModal, setRegModal] = useState<TargetGroup | null>(null);
  const [regInst, setRegInst] = useState("");
  const [regPort, setRegPort] = useState("80");

  // Create listener modal
  const [lstModal, setLstModal] = useState<LoadBalancer | null>(null);
  const [lstPort, setLstPort] = useState("80");
  const [lstProto, setLstProto] = useState("HTTP");
  const [lstCertArn, setLstCertArn] = useState("");
  const [lstTgArn, setLstTgArn] = useState("");

  // Create rule modal
  const [ruleModal, setRuleModal] = useState<{ listenerArn: string } | null>(null);
  const [rulePriority, setRulePriority] = useState("10");
  const [rulePath, setRulePath] = useState("/api/*");
  const [ruleTgArn, setRuleTgArn] = useState("");

  // M9 edit modals & attributes/network/tags state
  const [editLstModal, setEditLstModal] = useState<{ arn: string; port: string; proto: string; tgArn: string } | null>(null);
  const [editRuleModal, setEditRuleModal] = useState<{ arn: string; path: string; tgArn: string } | null>(null);
  const [attrKey, setAttrKey] = useState("idle_timeout.timeout_seconds");
  const [attrVal, setAttrVal] = useState("60");
  const [netSubs, setNetSubs] = useState<string[]>([]);
  const [netSgs, setNetSgs] = useState<string[]>([]);
  const [hcPath, setHcPath] = useState("/");
  const [hcInterval, setHcInterval] = useState("30");
  const [hcTimeout, setHcTimeout] = useState("5");
  const [hcHealthy, setHcHealthy] = useState("5");
  const [hcUnhealthy, setHcUnhealthy] = useState("2");
  const [hcMatcher, setHcMatcher] = useState("200");
  const [tgAttrKey, setTgAttrKey] = useState("deregistration_delay.timeout_seconds");
  const [tgAttrVal, setTgAttrVal] = useState("300");
  const [tagKey, setTagKey] = useState("");
  const [tagVal, setTagVal] = useState("");

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      qc.invalidateQueries({ queryKey: ["elbv2"] });
      qc.invalidateQueries({ queryKey: ["home-counts"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    setSelectedArn(null);
    clearSplitPanel();
  }, [view, activeRegion, clearSplitPanel]);

  useEffect(() => {
    if (!selectedArn) return;
    if (view === "load-balancers") {
      const lb = lbs.find((x) => x.arn === selectedArn);
      if (lb) {
        setNetSubs(lb.subnet_ids || []);
        setNetSgs(lb.security_group_ids || []);
      }
    } else {
      const tg = tgs.find((x) => x.arn === selectedArn);
      if (tg) {
        setHcPath(tg.health_check_path || "/");
        setHcInterval(String(tg.health_check_interval_seconds || 30));
        setHcTimeout(String(tg.health_check_timeout_seconds || 5));
        setHcHealthy(String(tg.healthy_threshold_count || 5));
        setHcUnhealthy(String(tg.unhealthy_threshold_count || 2));
        setHcMatcher(tg.matcher_http_code || "200");
      }
    }
  }, [selectedArn, view, lbs, tgs]);

  useEffect(() => {
    if (!selectedArn) {
      clearSplitPanel();
      return;
    }
    if (view === "load-balancers") {
      const lb = lbs.find((x) => x.arn === selectedArn);
      if (!lb) { clearSplitPanel(); return; }
      const lbListeners = listeners.filter((l) => l.load_balancer_arn === lb.arn);
      const lbAttrs = Object.entries(lb.attributes || {});
      const lbTags = Object.entries(lb.tags || {});
      setSplitPanel({
        header: `Load balancer: ${lb.name}`,
        content: (
          <Tabs
            tabs={[
              {
                id: "desc",
                label: "Description",
                content: (
                  <KeyValuePairs
                    columns={3}
                    items={[
                      { label: "DNS name", value: <a href={`http://${lb.dns_name}:8080`} target="_blank" rel="noreferrer">{lb.dns_name}</a> },
                      { label: "Type", value: lb.type },
                      { label: "Scheme", value: lb.scheme },
                      { label: "VPC ID", value: <span className="aws-mono">{lb.vpc_id}</span> },
                      { label: "State", value: <StatusIndicator type="success">{lb.state}</StatusIndicator> },
                    ]}
                  />
                ),
              },
              {
                id: "listeners",
                label: `Listeners and rules (${lbListeners.length})`,
                content: (
                  <SpaceBetween size="m">
                    <Button onClick={() => { setLstTgArn(tgs[0]?.arn || ""); setLstModal(lb); }}>
                      Add listener
                    </Button>
                    {lbListeners.map((l) => {
                      const lRules = rules.filter((r) => r.listener_arn === l.arn);
                      return (
                        <Container
                          key={l.arn}
                          header={
                            <Header
                              variant="h3"
                              actions={
                                <SpaceBetween direction="horizontal" size="xs">
                                  <Button onClick={() => setEditLstModal({ arn: l.arn, port: String(l.port), proto: l.protocol, tgArn: tgs[0]?.arn || "" })}>
                                    Edit listener
                                  </Button>
                                  <Button onClick={() => { setRuleTgArn(tgs[0]?.arn || ""); setRuleModal({ listenerArn: l.arn }); }}>
                                    Add rule
                                  </Button>
                                  <Button onClick={() => run("Deleted listener", () => awsQuery("elasticloadbalancing", "DeleteListener", { ListenerArn: l.arn }, activeRegion))}>
                                    Delete listener
                                  </Button>
                                </SpaceBetween>
                              }
                            >
                              {l.protocol}:{l.port}
                            </Header>
                          }
                        >
                          {lRules.length === 0 ? (
                            <Box color="text-body-secondary">Default forward rule active.</Box>
                          ) : (
                            <SpaceBetween size="xs">
                              {lRules.map((rl) => (
                                <div key={rl.arn} style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
                                  <span>Priority {rl.priority}</span>
                                  <SpaceBetween direction="horizontal" size="xs">
                                    <Button variant="inline-link" onClick={() => setEditRuleModal({ arn: rl.arn, path: "/api/*", tgArn: tgs[0]?.arn || "" })}>
                                      Edit rule
                                    </Button>
                                    <Button
                                      variant="inline-link"
                                      onClick={() => run("Deleted rule", () => awsQuery("elasticloadbalancing", "DeleteRule", { RuleArn: rl.arn }, activeRegion))}
                                    >
                                      Delete rule
                                    </Button>
                                  </SpaceBetween>
                                </div>
                              ))}
                            </SpaceBetween>
                          )}
                        </Container>
                      );
                    })}
                  </SpaceBetween>
                ),
              },
              {
                id: "attrs",
                label: "Attributes",
                content: (
                  <SpaceBetween size="m">
                    {(() => {
                      const dpEnabled = lbAttrs.some(([k, v]) => k === "deletion_protection.enabled" && v === "true");
                      return (
                        <SpaceBetween direction="horizontal" size="xs" alignItems="center">
                          <StatusIndicator type={dpEnabled ? "success" : "stopped"}>
                            Deletion protection: {dpEnabled ? "Enabled" : "Disabled"}
                          </StatusIndicator>
                          <Button
                            onClick={() =>
                              run(dpEnabled ? "Disabled deletion protection" : "Enabled deletion protection", () =>
                                awsQuery(
                                  "elasticloadbalancing",
                                  "ModifyLoadBalancerAttributes",
                                  {
                                    LoadBalancerArn: lb.arn,
                                    "Attributes.member.1.Key": "deletion_protection.enabled",
                                    "Attributes.member.1.Value": dpEnabled ? "false" : "true",
                                  },
                                  activeRegion,
                                ),
                              )
                            }
                          >
                            {dpEnabled ? "Disable deletion protection" : "Enable deletion protection"}
                          </Button>
                        </SpaceBetween>
                      );
                    })()}
                    <ColumnLayout columns={3}>
                      <FormField label="Key"><Input value={attrKey} onChange={({ detail }) => setAttrKey(detail.value)} /></FormField>
                      <FormField label="Value"><Input value={attrVal} onChange={({ detail }) => setAttrVal(detail.value)} /></FormField>
                      <FormField label="Action">
                        <Button onClick={() => run("Updated LB attributes", () => awsQuery("elasticloadbalancing", "ModifyLoadBalancerAttributes", { LoadBalancerArn: lb.arn, "Attributes.member.1.Key": attrKey, "Attributes.member.1.Value": attrVal }, activeRegion))}>
                          Save attribute
                        </Button>
                      </FormField>
                    </ColumnLayout>
                    <Table
                      variant="embedded"
                      items={lbAttrs.map(([k, v]) => ({ key: k, value: v }))}
                      columnDefinitions={[
                        { id: "k", header: "Key", cell: (a) => <span className="aws-mono">{a.key}</span> },
                        { id: "v", header: "Value", cell: (a) => a.value },
                      ]}
                      empty={<Box textAlign="center">Default attributes active.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
              {
                id: "network",
                label: "Network & Security",
                content: (
                  <SpaceBetween size="m">
                    <FormField label="Subnets (same VPC)">
                      <AwsSubnetMultiselect
                        subnets={subnets}
                        values={netSubs}
                        onChange={setNetSubs}
                        vpcId={lb.vpc_id || undefined}
                      />
                    </FormField>
                    <Button disabled={netSubs.length === 0} onClick={() => run("Updated subnets", () => { const p: Record<string, string> = { LoadBalancerArn: lb.arn }; netSubs.forEach((s, i) => { p[`Subnets.member.${i + 1}`] = s; }); return awsQuery("elasticloadbalancing", "SetSubnets", p, activeRegion); })}>
                      Apply subnets
                    </Button>
                    <FormField label="Security groups (same VPC)">
                      <AwsSecurityGroupMultiselect
                        securityGroups={sgs}
                        values={netSgs}
                        onChange={setNetSgs}
                        vpcId={lb.vpc_id || undefined}
                      />
                    </FormField>
                    <Button disabled={netSgs.length === 0} onClick={() => run("Updated security groups", () => { const p: Record<string, string> = { LoadBalancerArn: lb.arn }; netSgs.forEach((g, i) => { p[`SecurityGroups.member.${i + 1}`] = g; }); return awsQuery("elasticloadbalancing", "SetSecurityGroups", p, activeRegion); })}>
                      Apply security groups
                    </Button>
                  </SpaceBetween>
                ),
              },
              {
                id: "tags",
                label: `Tags (${lbTags.length})`,
                content: (
                  <SpaceBetween size="m">
                    <ColumnLayout columns={3}>
                      <FormField label="Key"><Input value={tagKey} onChange={({ detail }) => setTagKey(detail.value)} /></FormField>
                      <FormField label="Value"><Input value={tagVal} onChange={({ detail }) => setTagVal(detail.value)} /></FormField>
                      <FormField label="Action">
                        <Button disabled={!tagKey.trim()} onClick={() => run("Added tag", async () => { await awsQuery("elasticloadbalancing", "AddTags", { "ResourceArns.member.1": lb.arn, "Tags.member.1.Key": tagKey.trim(), "Tags.member.1.Value": tagVal }, activeRegion); setTagKey(""); setTagVal(""); })}>
                          Add tag
                        </Button>
                      </FormField>
                    </ColumnLayout>
                    <Table
                      variant="embedded"
                      items={lbTags.map(([k, v]) => ({ key: k, value: v }))}
                      columnDefinitions={[
                        { id: "k", header: "Key", cell: (t) => <span className="aws-mono">{t.key}</span> },
                        { id: "v", header: "Value", cell: (t) => t.value },
                        { id: "rm", header: "Action", cell: (t) => <Button variant="inline-link" onClick={() => run("Removed tag", () => awsQuery("elasticloadbalancing", "RemoveTags", { "ResourceArns.member.1": lb.arn, "TagKeys.member.1": t.key }, activeRegion))}>Remove</Button> },
                      ]}
                      empty={<Box textAlign="center">No tags.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
            ]}
          />
        ),
      });
    } else {
      const tg = tgs.find((x) => x.arn === selectedArn);
      if (!tg) { clearSplitPanel(); return; }
      const tgAttrs = Object.entries(tg.attributes || {});
      const tgTags = Object.entries(tg.tags || {});
      setSplitPanel({
        header: `Target group: ${tg.name}`,
        content: (
          <Tabs
            tabs={[
              {
                id: "targets",
                label: "Targets",
                content: (
                  <SpaceBetween size="s">
                    <Button onClick={() => { setRegInst(instances[0]?.id || ""); setRegPort(String(tg.port)); setRegModal(tg); }}>
                      Register targets
                    </Button>
                    <Table
                      variant="embedded"
                      items={tg.health || []}
                      columnDefinitions={[
                        { id: "id", header: "Target ID", cell: (h) => <span className="aws-mono">{h.target_id}</span> },
                        { id: "port", header: "Port", cell: (h) => h.port },
                        {
                          id: "st",
                          header: "Health status",
                          cell: (h) => (
                            <StatusIndicator type={h.state === "healthy" ? "success" : h.state === "unhealthy" ? "error" : "pending"}>
                              {h.state}
                            </StatusIndicator>
                          ),
                        },
                        { id: "reason", header: "Details", cell: (h) => h.description || h.reason || "—" },
                        {
                          id: "act",
                          header: "Action",
                          cell: (h) => (
                            <Button
                              variant="inline-link"
                              onClick={() =>
                                run("Deregistered target", () =>
                                  awsQuery("elasticloadbalancing", "DeregisterTargets", {
                                    TargetGroupArn: tg.arn,
                                    "Targets.member.1.Id": h.target_id,
                                    "Targets.member.1.Port": h.port,
                                  }, activeRegion),
                                )
                              }
                            >
                              Deregister
                            </Button>
                          ),
                        },
                      ]}
                      empty={<Box textAlign="center">No targets registered.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
              {
                id: "health",
                label: "Health checks",
                content: (
                  <SpaceBetween size="m">
                    <ColumnLayout columns={3}>
                      <FormField label="Path"><Input value={hcPath} onChange={({ detail }) => setHcPath(detail.value)} /></FormField>
                      <FormField label="Interval (s)"><Input value={hcInterval} onChange={({ detail }) => setHcInterval(detail.value)} /></FormField>
                      <FormField label="Timeout (s)"><Input value={hcTimeout} onChange={({ detail }) => setHcTimeout(detail.value)} /></FormField>
                      <FormField label="Healthy threshold"><Input value={hcHealthy} onChange={({ detail }) => setHcHealthy(detail.value)} /></FormField>
                      <FormField label="Unhealthy threshold"><Input value={hcUnhealthy} onChange={({ detail }) => setHcUnhealthy(detail.value)} /></FormField>
                      <FormField label="Matcher HTTP code"><Input value={hcMatcher} onChange={({ detail }) => setHcMatcher(detail.value)} /></FormField>
                    </ColumnLayout>
                    <Button variant="primary" onClick={() => run("Updated health check", () => awsQuery("elasticloadbalancing", "ModifyTargetGroup", { TargetGroupArn: tg.arn, HealthCheckPath: hcPath, HealthCheckIntervalSeconds: hcInterval, HealthCheckTimeoutSeconds: hcTimeout, HealthyThresholdCount: hcHealthy, UnhealthyThresholdCount: hcUnhealthy, "Matcher.HttpCode": hcMatcher }, activeRegion))}>
                      Save health checks
                    </Button>
                  </SpaceBetween>
                ),
              },
              {
                id: "attrs",
                label: "Attributes",
                content: (
                  <SpaceBetween size="m">
                    <ColumnLayout columns={3}>
                      <FormField label="Key"><Input value={tgAttrKey} onChange={({ detail }) => setTgAttrKey(detail.value)} /></FormField>
                      <FormField label="Value"><Input value={tgAttrVal} onChange={({ detail }) => setTgAttrVal(detail.value)} /></FormField>
                      <FormField label="Action">
                        <Button onClick={() => run("Updated TG attributes", () => awsQuery("elasticloadbalancing", "ModifyTargetGroupAttributes", { TargetGroupArn: tg.arn, "Attributes.member.1.Key": tgAttrKey, "Attributes.member.1.Value": tgAttrVal }, activeRegion))}>
                          Save attribute
                        </Button>
                      </FormField>
                    </ColumnLayout>
                    <Table
                      variant="embedded"
                      items={tgAttrs.map(([k, v]) => ({ key: k, value: v }))}
                      columnDefinitions={[
                        { id: "k", header: "Key", cell: (a) => <span className="aws-mono">{a.key}</span> },
                        { id: "v", header: "Value", cell: (a) => a.value },
                      ]}
                      empty={<Box textAlign="center">Default attributes active.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
              {
                id: "tags",
                label: `Tags (${tgTags.length})`,
                content: (
                  <SpaceBetween size="m">
                    <ColumnLayout columns={3}>
                      <FormField label="Key"><Input value={tagKey} onChange={({ detail }) => setTagKey(detail.value)} /></FormField>
                      <FormField label="Value"><Input value={tagVal} onChange={({ detail }) => setTagVal(detail.value)} /></FormField>
                      <FormField label="Action">
                        <Button disabled={!tagKey.trim()} onClick={() => run("Added tag", async () => { await awsQuery("elasticloadbalancing", "AddTags", { "ResourceArns.member.1": tg.arn, "Tags.member.1.Key": tagKey.trim(), "Tags.member.1.Value": tagVal }, activeRegion); setTagKey(""); setTagVal(""); })}>
                          Add tag
                        </Button>
                      </FormField>
                    </ColumnLayout>
                    <Table
                      variant="embedded"
                      items={tgTags.map(([k, v]) => ({ key: k, value: v }))}
                      columnDefinitions={[
                        { id: "k", header: "Key", cell: (t) => <span className="aws-mono">{t.key}</span> },
                        { id: "v", header: "Value", cell: (t) => t.value },
                        { id: "rm", header: "Action", cell: (t) => <Button variant="inline-link" onClick={() => run("Removed tag", () => awsQuery("elasticloadbalancing", "RemoveTags", { "ResourceArns.member.1": tg.arn, "TagKeys.member.1": t.key }, activeRegion))}>Remove</Button> },
                      ]}
                      empty={<Box textAlign="center">No tags.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
            ]}
          />
        ),
      });
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedArn, view, elbQ.data, instQ.data, activeRegion, attrKey, attrVal, netSubs, netSgs, hcPath, hcInterval, hcTimeout, hcHealthy, hcUnhealthy, hcMatcher, tgAttrKey, tgAttrVal, tagKey, tagVal]);

  if (lbOpen) {
    return (
      <AwsCreatePage
        title="Create load balancer"
        iconId="elbv2"
        service="elbv2"
        view="load-balancers"
        description="Distribute incoming application or network traffic across multiple targets."
        submitLabel="Create load balancer"
        loading={busy}
        submitDisabled={!lbName.trim()}
        onCancel={() => setLbOpen(false)}
        onSubmit={() =>
          void run("Created load balancer", async () => {
            const params: Record<string, string> = { Name: lbName.trim(), Type: lbType, Scheme: lbScheme };
            lbSubnets.forEach((s, i) => { params[`Subnets.member.${i + 1}`] = s; });
            lbSgs.forEach((g, i) => { params[`SecurityGroups.member.${i + 1}`] = g; });
            await awsQuery("elasticloadbalancing", "CreateLoadBalancer", params);
            setLbOpen(false);
          })
        }
        summary={
          <Container header={<Header variant="h2">Summary</Header>}>
            <KeyValuePairs
              columns={1}
              items={[
                { label: "Name", value: lbName.trim() || "—" },
                { label: "Type", value: lbType === "application" ? "Application (ALB)" : "Network (NLB)" },
                { label: "Scheme", value: lbScheme },
                { label: "Subnets", value: `${lbSubnets.length} selected` },
                { label: "Security groups", value: `${lbSgs.length} selected` },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Load balancer type</Header>}>
          <Tiles
            value={lbType}
            onChange={({ detail }) => setLbType(detail.value || "application")}
            columns={2}
            items={[
              { value: "application", label: "Application Load Balancer", description: "HTTP/HTTPS routing with listeners, rules, and path matching." },
              { value: "network", label: "Network Load Balancer", description: "High-performance TCP/UDP load balancing." },
            ]}
          />
        </Container>
        <Container header={<Header variant="h2">Basic configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Load balancer name"><Input value={lbName} onChange={({ detail }) => setLbName(detail.value)} placeholder="app-alb" /></FormField>
            <FormField label="Scheme">
              <Select
                selectedOption={{ value: lbScheme, label: lbScheme }}
                onChange={({ detail }) => setLbScheme(detail.selectedOption.value || "internet-facing")}
                options={[{ value: "internet-facing", label: "Internet-facing" }, { value: "internal", label: "Internal" }]}
              />
            </FormField>
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2">Network mapping & security</Header>}>
          <SpaceBetween size="m">
            <FormField label="Subnets">
              <AwsSubnetMultiselect
                subnets={subnets}
                values={lbSubnets}
                onChange={setLbSubnets}
              />
            </FormField>
            <FormField label="Security groups">
              <AwsSecurityGroupMultiselect
                securityGroups={sgs}
                values={lbSgs}
                onChange={setLbSgs}
              />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  if (tgOpen) {
    return (
      <AwsCreatePage
        title="Create target group"
        iconId="elbv2"
        service="elbv2"
        view="target-groups"
        description="Route requests to registered targets and monitor health checks."
        submitLabel="Create target group"
        loading={busy}
        submitDisabled={!tgName.trim()}
        onCancel={() => setTgOpen(false)}
        onSubmit={() =>
          void run("Created target group", async () => {
            await awsQuery("elasticloadbalancing", "CreateTargetGroup", {
              Name: tgName.trim(),
              TargetType: tgType,
              ...(tgType === "lambda" ? {} : { Protocol: tgProto, Port: tgPort, VpcId: tgVpc }),
              HealthCheckPath: tgHealthPath,
            });
            setTgOpen(false);
          })
        }
        summary={
          <Container header={<Header variant="h2">Summary</Header>}>
            <KeyValuePairs
              columns={1}
              items={[
                { label: "Name", value: tgName.trim() || "—" },
                { label: "Protocol : Port", value: `${tgProto}:${tgPort}` },
                { label: "VPC", value: tgVpc || "—" },
                { label: "Health check", value: tgHealthPath || "/" },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Basic configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Target group name"><Input value={tgName} onChange={({ detail }) => setTgName(detail.value)} placeholder="app-tg" /></FormField>
            <FormField label="Target type">
              <Select
                selectedOption={{ value: tgType, label: tgType === "lambda" ? "Lambda function" : tgType === "ip" ? "IP addresses" : "Instances" }}
                onChange={({ detail }) => setTgType(detail.selectedOption.value || "instance")}
                options={[
                  { value: "instance", label: "Instances" },
                  { value: "ip", label: "IP addresses" },
                  { value: "lambda", label: "Lambda function" },
                ]}
              />
            </FormField>
            {tgType !== "lambda" && (
              <>
                <ColumnLayout columns={2}>
                  <FormField label="Protocol"><Select selectedOption={{ value: tgProto, label: tgProto }} onChange={({ detail }) => setTgProto(detail.selectedOption.value || "HTTP")} options={[{ value: "HTTP", label: "HTTP" }, { value: "HTTPS", label: "HTTPS" }, { value: "TCP", label: "TCP" }, { value: "TLS", label: "TLS" }]} /></FormField>
                  <FormField label="Port"><Input value={tgPort} onChange={({ detail }) => setTgPort(detail.value)} /></FormField>
                </ColumnLayout>
                <FormField label="VPC"><Select selectedOption={tgVpc ? { value: tgVpc, label: tgVpc } : null} onChange={({ detail }) => setTgVpc(detail.selectedOption.value || "")} options={vpcs.map((v) => ({ value: v.id, label: v.id }))} /></FormField>
              </>
            )}
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2">Health checks</Header>}>
          <FormField label="Health check path"><Input value={tgHealthPath} onChange={({ detail }) => setTgHealthPath(detail.value)} /></FormField>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      <AccessDeniedAlert error={elbQ.error} errors={elbQ.data?.errors} />
      {view === "load-balancers" ? (
        <Table
          {...lbCol.tableProps}
          onSelectionChange={({ detail }) => {
            lbCol.setSelectedItems(detail.selectedItems);
            setSelectedArn(detail.selectedItems.length === 1 ? detail.selectedItems[0].arn : null);
          }}
          header={
            <Header
              variant="awsui-h1-sticky"
              counter={lbCol.headerCounter}
              info={<AwsInfoLink service="elbv2" view="load-balancers" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh load balancers" onClick={() => elbQ.refetch()} />
                  <ButtonDropdown
                    disabled={lbCol.selectedItems.length === 0}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") {
                        setDeleteLbsModal([...lbCol.selectedItems]);
                      }
                    }}
                    items={[{ id: "delete", text: "Delete load balancer" }]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => { setLbName(""); setLbSubnets([]); setLbSgs([]); setLbOpen(true); }}>
                    Create load balancer
                  </Button>
                </SpaceBetween>
              }
            >
              Load Balancers
            </Header>
          }
        />
      ) : (
        <Table
          {...tgCol.tableProps}
          onSelectionChange={({ detail }) => {
            tgCol.setSelectedItems(detail.selectedItems);
            setSelectedArn(detail.selectedItems.length === 1 ? detail.selectedItems[0].arn : null);
          }}
          header={
            <Header
              variant="awsui-h1-sticky"
              counter={tgCol.headerCounter}
              info={<AwsInfoLink service="elbv2" view="target-groups" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh target groups" onClick={() => elbQ.refetch()} />
                  <ButtonDropdown
                    disabled={tgCol.selectedItems.length === 0}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") {
                        setDeleteTgsModal([...tgCol.selectedItems]);
                      }
                    }}
                    items={[{ id: "delete", text: "Delete target group" }]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => { setTgVpc(vpcs[0]?.id || ""); setTgName(""); setTgOpen(true); }}>
                    Create target group
                  </Button>
                </SpaceBetween>
              }
            >
              Target Groups
            </Header>
          }
        />
      )}

      <AwsConfirmDeleteModal
        visible={deleteLbsModal !== null}
        title="Delete load balancers"
        resourceType="load balancer"
        resourceNames={(deleteLbsModal ?? []).map((lb) => lb.name)}
        loading={busy}
        onDismiss={() => setDeleteLbsModal(null)}
        onConfirm={() => {
          const list = deleteLbsModal ?? [];
          void run("Deleted load balancer(s)", async () => {
            for (const lb of list) {
              await awsQuery("elasticloadbalancing", "DeleteLoadBalancer", { LoadBalancerArn: lb.arn }, activeRegion);
            }
            setDeleteLbsModal(null);
            setSelectedArn(null);
          });
        }}
      />
      <AwsConfirmDeleteModal
        visible={deleteTgsModal !== null}
        title="Delete target groups"
        resourceType="target group"
        resourceNames={(deleteTgsModal ?? []).map((t) => t.name)}
        loading={busy}
        onDismiss={() => setDeleteTgsModal(null)}
        onConfirm={() => {
          const list = deleteTgsModal ?? [];
          void run("Deleted target group(s)", async () => {
            for (const t of list) {
              await awsQuery("elasticloadbalancing", "DeleteTargetGroup", { TargetGroupArn: t.arn }, activeRegion);
            }
            setDeleteTgsModal(null);
            setSelectedArn(null);
          });
        }}
      />

      {/* Register Targets Modal */}
      <Modal
        visible={regModal !== null}
        onDismiss={() => setRegModal(null)}
        header={`Register targets: ${regModal?.name}`}
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setRegModal(null)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => regModal && run("Registered target", async () => { await awsQuery("elasticloadbalancing", "RegisterTargets", { TargetGroupArn: regModal.arn, "Targets.member.1.Id": regInst, "Targets.member.1.Port": regPort }); setRegModal(null); })}>Register</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="EC2 instance">
            <Select selectedOption={regInst ? { value: regInst, label: regInst } : null} onChange={({ detail }) => setRegInst(detail.selectedOption.value || "")} options={instances.map((i) => ({ value: i.id, label: `${i.id} (${i.private_ip}, ${i.state})` }))} />
          </FormField>
          <FormField label="Port"><Input value={regPort} onChange={({ detail }) => setRegPort(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>

      {/* Add Listener Modal */}
      <Modal
        visible={lstModal !== null}
        onDismiss={() => setLstModal(null)}
        header={`Add listener to ${lstModal?.name}`}
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setLstModal(null)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => lstModal && run("Created listener", async () => { await awsQuery("elasticloadbalancing", "CreateListener", { LoadBalancerArn: lstModal.arn, Protocol: lstProto, Port: lstPort, "DefaultActions.member.1.Type": "forward", "DefaultActions.member.1.TargetGroupArn": lstTgArn, ...((lstProto === "HTTPS" || lstProto === "TLS") && lstCertArn.trim() ? { "Certificates.member.1.CertificateArn": lstCertArn.trim() } : {}) }); setLstCertArn(""); setLstModal(null); })}>Create listener</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <ColumnLayout columns={2}>
            <FormField label="Protocol"><Select selectedOption={{ value: lstProto, label: lstProto }} onChange={({ detail }) => { const v = detail.selectedOption.value || "HTTP"; setLstProto(v); if (v === "HTTPS" || v === "TLS") setLstPort("443"); }} options={[{ value: "HTTP", label: "HTTP" }, { value: "HTTPS", label: "HTTPS" }, { value: "TCP", label: "TCP" }, { value: "TLS", label: "TLS" }]} /></FormField>
            <FormField label="Port"><Input value={lstPort} onChange={({ detail }) => setLstPort(detail.value)} /></FormField>
          </ColumnLayout>
          {(lstProto === "HTTPS" || lstProto === "TLS") && (
            <FormField label="ACM certificate ARN" description="Optional certificate attached to this HTTPS/TLS listener.">
              <Input value={lstCertArn} onChange={({ detail }) => setLstCertArn(detail.value)} placeholder="arn:aws:acm:us-east-1:111111111111:certificate/..." />
            </FormField>
          )}
          <FormField label="Forward to target group"><Select selectedOption={lstTgArn ? { value: lstTgArn, label: lstTgArn } : null} onChange={({ detail }) => setLstTgArn(detail.selectedOption.value || "")} options={tgs.map((t) => ({ value: t.arn, label: t.name }))} /></FormField>
        </SpaceBetween>
      </Modal>

      {/* Add Rule Modal */}
      <Modal
        visible={ruleModal !== null}
        onDismiss={() => setRuleModal(null)}
        header="Add listener rule"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setRuleModal(null)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => ruleModal && run("Created rule", async () => { await awsQuery("elasticloadbalancing", "CreateRule", { ListenerArn: ruleModal.listenerArn, Priority: rulePriority, "Conditions.member.1.Field": "path-pattern", "Conditions.member.1.Values.member.1": rulePath, "Actions.member.1.Type": "forward", "Actions.member.1.TargetGroupArn": ruleTgArn }); setRuleModal(null); })}>Create rule</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="Priority"><Input value={rulePriority} onChange={({ detail }) => setRulePriority(detail.value)} /></FormField>
          <FormField label="Path pattern"><Input value={rulePath} onChange={({ detail }) => setRulePath(detail.value)} /></FormField>
          <FormField label="Forward to target group"><Select selectedOption={ruleTgArn ? { value: ruleTgArn, label: ruleTgArn } : null} onChange={({ detail }) => setRuleTgArn(detail.selectedOption.value || "")} options={tgs.map((t) => ({ value: t.arn, label: t.name }))} /></FormField>
        </SpaceBetween>
      </Modal>
      {/* Edit Listener Modal */}
      <Modal
        visible={editLstModal !== null}
        onDismiss={() => setEditLstModal(null)}
        header="Edit listener"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setEditLstModal(null)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => editLstModal && run("Updated listener", async () => { await awsQuery("elasticloadbalancing", "ModifyListener", { ListenerArn: editLstModal.arn, Protocol: editLstModal.proto, Port: editLstModal.port, ...(editLstModal.tgArn ? { "DefaultActions.member.1.Type": "forward", "DefaultActions.member.1.TargetGroupArn": editLstModal.tgArn } : {}) }, activeRegion); setEditLstModal(null); })}>Save</Button></SpaceBetween></Box>}
      >
        {editLstModal && (
          <SpaceBetween size="m">
            <ColumnLayout columns={2}>
              <FormField label="Protocol"><Select selectedOption={{ value: editLstModal.proto, label: editLstModal.proto }} onChange={({ detail }) => setEditLstModal({ ...editLstModal, proto: detail.selectedOption.value || "HTTP" })} options={[{ value: "HTTP", label: "HTTP" }, { value: "TCP", label: "TCP" }]} /></FormField>
              <FormField label="Port"><Input value={editLstModal.port} onChange={({ detail }) => setEditLstModal({ ...editLstModal, port: detail.value })} /></FormField>
            </ColumnLayout>
            <FormField label="Default target group"><Select selectedOption={editLstModal.tgArn ? { value: editLstModal.tgArn, label: editLstModal.tgArn } : null} onChange={({ detail }) => setEditLstModal({ ...editLstModal, tgArn: detail.selectedOption.value || "" })} options={tgs.map((t) => ({ value: t.arn, label: t.name }))} /></FormField>
          </SpaceBetween>
        )}
      </Modal>

      {/* Edit Rule Modal */}
      <Modal
        visible={editRuleModal !== null}
        onDismiss={() => setEditRuleModal(null)}
        header="Edit listener rule"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setEditRuleModal(null)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => editRuleModal && run("Updated rule", async () => { await awsQuery("elasticloadbalancing", "ModifyRule", { RuleArn: editRuleModal.arn, "Conditions.member.1.Field": "path-pattern", "Conditions.member.1.Values.member.1": editRuleModal.path, ...(editRuleModal.tgArn ? { "Actions.member.1.Type": "forward", "Actions.member.1.TargetGroupArn": editRuleModal.tgArn } : {}) }, activeRegion); setEditRuleModal(null); })}>Save</Button></SpaceBetween></Box>}
      >
        {editRuleModal && (
          <SpaceBetween size="m">
            <FormField label="Path pattern"><Input value={editRuleModal.path} onChange={({ detail }) => setEditRuleModal({ ...editRuleModal, path: detail.value })} /></FormField>
            <FormField label="Forward to target group"><Select selectedOption={editRuleModal.tgArn ? { value: editRuleModal.tgArn, label: editRuleModal.tgArn } : null} onChange={({ detail }) => setEditRuleModal({ ...editRuleModal, tgArn: detail.selectedOption.value || "" })} options={tgs.map((t) => ({ value: t.arn, label: t.name }))} /></FormField>
          </SpaceBetween>
        )}
      </Modal>
    </SpaceBetween>
  );
}
