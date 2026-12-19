import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import { attachTCPProxy, fetchDataOverview, setTCPProxyHostPort } from "../api";
import type { CapabilityManifest } from "../capabilities";

export function IntegrationDataPage({ manifest }: { manifest: CapabilityManifest }) {
  const qc = useQueryClient();
  const hasSvc = (id: string) => manifest.services.some((s) => s.id === id && s.tier !== "unsupported");
  const q = useQuery({ queryKey: ["data"], queryFn: fetchDataOverview });
  const errs = Object.entries(q.data?.errors ?? {});

  const [proxyOpen, setProxyOpen] = useState(false);
  const [proxyKind, setProxyKind] = useState("rds");
  const [proxyRes, setProxyRes] = useState("");
  const [proxySubnet, setProxySubnet] = useState("");
  const [proxySG, setProxySG] = useState("");
  const [proxyPort, setProxyPort] = useState("5432");
  const [proxyUpstream, setProxyUpstream] = useState("");
  const [proxyHostPort, setProxyHostPort] = useState("0");
  const [proxyErr, setProxyErr] = useState("");

  const attachM = useMutation({
    mutationFn: () =>
      attachTCPProxy({
        kind: proxyKind,
        resource_id: proxyRes.trim(),
        subnet_id: proxySubnet.trim(),
        security_group_ids: proxySG.split(",").map((s) => s.trim()).filter(Boolean),
        listen_port: Number(proxyPort) || 5432,
        upstream_addr: proxyUpstream.trim(),
        host_port: Number(proxyHostPort) || 0,
      }),
    onSuccess: () => {
      setProxyErr("");
      setProxyOpen(false);
      qc.invalidateQueries({ queryKey: ["data"] });
    },
    onError: (e) => setProxyErr(e instanceof Error ? e.message : "Failed to attach TCP proxy"),
  });

  const hostPortM = useMutation({
    mutationFn: ({ id, hostPort }: { id: string; hostPort: number }) => setTCPProxyHostPort(id, hostPort),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["data"] }),
    onError: (e) => setProxyErr(e instanceof Error ? e.message : "Failed to update host port"),
  });

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="DynamoDB, SQS, SNS, EventBridge, Step Functions, Kinesis, RDS, and ElastiCache"
        actions={<Button onClick={() => q.refetch()}>Refresh</Button>}
      >
        Data &amp; Integration
      </Header>

      {q.isError && (
        <Alert type="error" action={<Button onClick={() => q.refetch()}>Retry</Button>}>
          {q.error instanceof Error ? q.error.message : "Failed to load Data overview"}
        </Alert>
      )}
      {errs.map(([svc, msg]) => (
        <Alert key={svc} type="warning" header={`${svc} warning`}>
          {msg}
        </Alert>
      ))}
      {proxyErr && !proxyOpen && <Alert type="error">{proxyErr}</Alert>}

      <Tabs
        tabs={[
          {
            id: "dynamodb",
            label: "DynamoDB",
            content: (
              <Table
                header={<Header variant="h2">Tables ({q.data?.tables.length ?? 0})</Header>}
                loading={q.isLoading}
                items={(q.data?.tables ?? []).map((name) => ({ name }))}
                empty={<Box textAlign="center">No DynamoDB tables</Box>}
                columnDefinitions={[{ id: "name", header: "Table name", cell: (t) => t.name }]}
              />
            ),
          },
          {
            id: "messaging",
            label: "Messaging & Workflows",
            content: (
              <SpaceBetween size="m">
                {hasSvc("sqs") && (
                  <Table
                    header={<Header variant="h2">SQS Queues ({q.data?.queues.length ?? 0})</Header>}
                    items={(q.data?.queues ?? []).map((url) => ({ url }))}
                    empty={<Box textAlign="center">No SQS queues</Box>}
                    columnDefinitions={[{ id: "url", header: "Queue URL", cell: (x) => x.url }]}
                  />
                )}
                {hasSvc("sns") && (
                  <Table
                    header={<Header variant="h2">SNS Topics ({q.data?.topics.length ?? 0})</Header>}
                    items={(q.data?.topics ?? []).map((arn) => ({ arn }))}
                    empty={<Box textAlign="center">No SNS topics</Box>}
                    columnDefinitions={[{ id: "arn", header: "Topic ARN", cell: (x) => x.arn }]}
                  />
                )}
                {hasSvc("events") && (
                  <Table
                    header={<Header variant="h2">EventBridge Buses ({q.data?.buses.length ?? 0})</Header>}
                    items={q.data?.buses ?? []}
                    empty={<Box textAlign="center">No event buses</Box>}
                    columnDefinitions={[
                      { id: "name", header: "Name", cell: (b) => b.Name || "-" },
                      { id: "arn", header: "ARN", cell: (b) => b.Arn || "-" },
                    ]}
                  />
                )}
                {hasSvc("states") && (
                  <Table
                    header={<Header variant="h2">Step Functions ({q.data?.state_machines.length ?? 0})</Header>}
                    items={q.data?.state_machines ?? []}
                    empty={<Box textAlign="center">No state machines</Box>}
                    columnDefinitions={[
                      { id: "name", header: "Name", cell: (s) => s.name || "-" },
                      { id: "status", header: "Status", cell: (s) => s.status || "-" },
                      { id: "arn", header: "ARN", cell: (s) => s.stateMachineArn || "-" },
                    ]}
                  />
                )}
                {hasSvc("kinesis") && (
                  <Table
                    header={<Header variant="h2">Kinesis Streams ({q.data?.streams.length ?? 0})</Header>}
                    items={(q.data?.streams ?? []).map((name) => ({ name }))}
                    empty={<Box textAlign="center">No Kinesis streams</Box>}
                    columnDefinitions={[{ id: "name", header: "Stream name", cell: (s) => s.name }]}
                  />
                )}
              </SpaceBetween>
            ),
          },
          {
            id: "databases",
            label: "Managed Databases",
            content: (
              <SpaceBetween size="m">
                <Table
                  header={<Header variant="h2">RDS Instances ({q.data?.db_instances.length ?? 0})</Header>}
                  items={q.data?.db_instances ?? []}
                  empty={<Box textAlign="center">No RDS instances</Box>}
                  columnDefinitions={[
                    { id: "id", header: "Identifier", cell: (db) => db.DBInstanceIdentifier || "-" },
                    { id: "eng", header: "Engine", cell: (db) => db.Engine || "-" },
                    { id: "st", header: "Status", cell: (db) => db.DBInstanceStatus || "-" },
                    { id: "ep", header: "Endpoint", cell: (db) => (db.Address ? `${db.Address}:${db.Port}` : "-") },
                    {
                      id: "act",
                      header: "VPC Proxy",
                      cell: (db) => (
                        <Button
                          onClick={() => {
                            setProxyKind("rds");
                            setProxyRes(db.DBInstanceIdentifier || "");
                            setProxyPort(db.Port || "5432");
                            setProxyUpstream(db.Address ? `${db.Address}:${db.Port}` : "");
                            setProxyErr("");
                            setProxyOpen(true);
                          }}
                        >
                          Attach VPC TCP Proxy
                        </Button>
                      ),
                    },
                  ]}
                />
                <Table
                  header={<Header variant="h2">ElastiCache Clusters ({q.data?.cache_clusters.length ?? 0})</Header>}
                  items={q.data?.cache_clusters ?? []}
                  empty={<Box textAlign="center">No ElastiCache clusters</Box>}
                  columnDefinitions={[
                    { id: "id", header: "Cluster ID", cell: (c) => c.CacheClusterId || "-" },
                    { id: "eng", header: "Engine", cell: (c) => c.Engine || "-" },
                    { id: "st", header: "Status", cell: (c) => c.CacheClusterStatus || "-" },
                    { id: "ep", header: "Endpoint", cell: (c) => (c.Address ? `${c.Address}:${c.Port}` : "-") },
                    {
                      id: "act",
                      header: "VPC Proxy",
                      cell: (c) => (
                        <Button
                          onClick={() => {
                            setProxyKind("elasticache");
                            setProxyRes(c.CacheClusterId || "");
                            setProxyPort(c.Port || "6379");
                            setProxyUpstream(c.Address ? `${c.Address}:${c.Port}` : "");
                            setProxyErr("");
                            setProxyOpen(true);
                          }}
                        >
                          Attach VPC TCP Proxy
                        </Button>
                      ),
                    },
                  ]}
                />
                <Table
                  header={<Header variant="h2">Active VPC TCP Proxies ({q.data?.tcp_proxies.length ?? 0})</Header>}
                  items={q.data?.tcp_proxies ?? []}
                  empty={<Box textAlign="center">No VPC TCP proxies attached</Box>}
                  columnDefinitions={[
                    { id: "id", header: "Proxy ID", cell: (p) => p.id },
                    { id: "ip", header: "VPC ENI", cell: (p) => `${p.private_ip}:${p.listen_port} (${p.subnet_id})` },
                    { id: "up", header: "Upstream", cell: (p) => p.upstream_addr },
                    {
                      id: "hp",
                      header: "Host Port (127.0.0.1)",
                      cell: (p) =>
                        p.host_port > 0 ? <Badge color="blue">127.0.0.1:{p.host_port}</Badge> : <Badge color="grey">VPC only</Badge>,
                    },
                    {
                      id: "toggle",
                      header: "Host Binding",
                      cell: (p) => (
                        <Button
                          onClick={() =>
                            hostPortM.mutate({
                              id: p.id,
                              hostPort: p.host_port > 0 ? 0 : 10000 + (p.listen_port % 20000),
                            })
                          }
                        >
                          {p.host_port > 0 ? "Disable host port" : "Expose 127.0.0.1"}
                        </Button>
                      ),
                    },
                  ]}
                />
              </SpaceBetween>
            ),
          },
        ]}
      />

      <Modal
        visible={proxyOpen}
        onDismiss={() => setProxyOpen(false)}
        header={`Attach VPC TCP Proxy (${proxyKind}:${proxyRes})`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setProxyOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={attachM.isPending} onClick={() => attachM.mutate()}>
                Attach
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          {proxyErr && <Alert type="error">{proxyErr}</Alert>}
          <FormField label="Subnet ID">
            <Input value={proxySubnet} onChange={({ detail }) => setProxySubnet(detail.value)} placeholder="subnet-..." />
          </FormField>
          <FormField label="Security Group IDs (comma-separated)">
            <Input value={proxySG} onChange={({ detail }) => setProxySG(detail.value)} placeholder="sg-..." />
          </FormField>
          <FormField label="Listen port">
            <Input value={proxyPort} onChange={({ detail }) => setProxyPort(detail.value)} />
          </FormField>
          <FormField label="Upstream address (ip:port)">
            <Input value={proxyUpstream} onChange={({ detail }) => setProxyUpstream(detail.value)} />
          </FormField>
          <FormField label="Optional 127.0.0.1 host port (0 = VPC only)">
            <Input value={proxyHostPort} onChange={({ detail }) => setProxyHostPort(detail.value)} />
          </FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
