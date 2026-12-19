import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import { fetchOpsOverview } from "../api";
import type { CapabilityManifest } from "../capabilities";

interface OpsSecurityPageProps {
  manifest: CapabilityManifest;
  onOpenShell: (target: { path: string; title: string } | null) => void;
}

export function OpsSecurityPage({ manifest, onOpenShell }: OpsSecurityPageProps) {
  const [svcFilter, setSvcFilter] = useState("");
  const [actFilter, setActFilter] = useState("");
  const q = useQuery({
    queryKey: ["ops", svcFilter, actFilter],
    queryFn: () => fetchOpsOverview(svcFilter, actFilter),
  });
  const hasSvc = (id: string) => manifest.services.some((s) => s.id === id && s.tier !== "unsupported");
  const errs = Object.entries(q.data?.errors ?? {});

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="SSM Session Manager, Secrets Manager, Parameter Store, CloudWatch Logs/Metrics, and CloudTrail Audit"
        actions={<Button onClick={() => q.refetch()}>Refresh</Button>}
      >
        Ops &amp; Security
      </Header>

      {q.isError && (
        <Alert type="error" action={<Button onClick={() => q.refetch()}>Retry</Button>}>
          {q.error instanceof Error ? q.error.message : "Failed to load Ops overview"}
        </Alert>
      )}
      {errs.map(([svc, msg]) => (
        <Alert key={svc} type="warning" header={`${svc} warning`}>
          {msg}
        </Alert>
      ))}

      <Tabs
        tabs={[
          {
            id: "ssm",
            label: "SSM Session Manager",
            content: (
              <Table
                header={<Header variant="h2">Managed instances ({q.data?.instances.length ?? 0})</Header>}
                loading={q.isLoading}
                items={q.data?.instances ?? []}
                empty={<Box textAlign="center">No EC2 instances</Box>}
                columnDefinitions={[
                  { id: "id", header: "Instance ID", cell: (i) => i.id },
                  { id: "state", header: "State", cell: (i) => i.state },
                  { id: "ip", header: "Private IP", cell: (i) => i.private_ip || "-" },
                  {
                    id: "ready",
                    header: "SSM Readiness",
                    cell: (i) =>
                      i.ssm_ready ? (
                        <Badge color="green">Ready</Badge>
                      ) : (
                        <SpaceBetween size="xxs" direction="horizontal">
                          <Badge color="red">Blocked</Badge>
                          <Box variant="small">{i.ssm_reason}</Box>
                        </SpaceBetween>
                      ),
                  },
                  {
                    id: "act",
                    header: "Session",
                    cell: (i) => (
                      <Button
                        disabled={!i.ssm_ready}
                        onClick={() =>
                          onOpenShell({
                            path: `/ws/terminal/ssm/${i.id}`,
                            title: `SSM Session: ${i.id}`,
                          })
                        }
                      >
                        Start SSM Session
                      </Button>
                    ),
                  },
                ]}
              />
            ),
          },
          {
            id: "secrets",
            label: "Secrets & Parameters",
            content: (
              <SpaceBetween size="m">
                {hasSvc("secretsmanager") && (
                  <Table
                    header={<Header variant="h2">Secrets Manager ({q.data?.secrets.length ?? 0})</Header>}
                    items={q.data?.secrets ?? []}
                    empty={<Box textAlign="center">No secrets</Box>}
                    columnDefinitions={[
                      { id: "name", header: "Name", cell: (s) => s.Name || "-" },
                      { id: "arn", header: "ARN", cell: (s) => s.ARN || "-" },
                    ]}
                  />
                )}
                {hasSvc("ssm") && (
                  <Table
                    header={<Header variant="h2">SSM Parameter Store ({q.data?.parameters.length ?? 0})</Header>}
                    items={q.data?.parameters ?? []}
                    empty={<Box textAlign="center">No parameters</Box>}
                    columnDefinitions={[
                      { id: "name", header: "Name", cell: (p) => p.Name || "-" },
                      { id: "type", header: "Type", cell: (p) => p.Type || "-" },
                    ]}
                  />
                )}
              </SpaceBetween>
            ),
          },
          {
            id: "observability",
            label: "CloudWatch Logs & Metrics",
            content: (
              <SpaceBetween size="m">
                <Table
                  header={<Header variant="h2">Log Groups ({q.data?.log_groups.length ?? 0})</Header>}
                  items={q.data?.log_groups ?? []}
                  empty={<Box textAlign="center">No log groups</Box>}
                  columnDefinitions={[
                    { id: "name", header: "Log group", cell: (g) => g.logGroupName || "-" },
                    { id: "bytes", header: "Stored bytes", cell: (g) => g.storedBytes ?? 0 },
                  ]}
                />
                <Table
                  header={<Header variant="h2">Metrics ({q.data?.metrics.length ?? 0})</Header>}
                  items={q.data?.metrics ?? []}
                  empty={<Box textAlign="center">No metrics</Box>}
                  columnDefinitions={[
                    { id: "ns", header: "Namespace", cell: (m) => m.Namespace || "-" },
                    { id: "name", header: "Metric name", cell: (m) => m.MetricName || "-" },
                  ]}
                />
              </SpaceBetween>
            ),
          },
          {
            id: "cloudtrail",
            label: "CloudTrail Audit",
            content: (
              <SpaceBetween size="m">
                <SpaceBetween direction="horizontal" size="s">
                  <Input
                    value={svcFilter}
                    onChange={({ detail }) => setSvcFilter(detail.value)}
                    placeholder="Filter service (e.g. s3)"
                  />
                  <Input
                    value={actFilter}
                    onChange={({ detail }) => setActFilter(detail.value)}
                    placeholder="Filter action (e.g. PutObject)"
                  />
                </SpaceBetween>
                <Table
                  header={<Header variant="h2">Gateway Audit Events ({q.data?.audit_events.length ?? 0})</Header>}
                  items={q.data?.audit_events ?? []}
                  empty={<Box textAlign="center">No matching audit events</Box>}
                  columnDefinitions={[
                    { id: "ts", header: "Timestamp", cell: (e) => e.timestamp },
                    { id: "svc", header: "Service", cell: (e) => e.service },
                    { id: "act", header: "Action", cell: (e) => e.action },
                    { id: "prin", header: "Principal", cell: (e) => e.principal_arn },
                    {
                      id: "res",
                      header: "Decision",
                      cell: (e) =>
                        e.allowed ? (
                          <Badge color="green">Allow</Badge>
                        ) : (
                          <Badge color="red">{e.error_code || "Deny"}</Badge>
                        ),
                    },
                  ]}
                />
              </SpaceBetween>
            ),
          },
        ]}
      />
    </SpaceBetween>
  );
}
