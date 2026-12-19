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
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import { createLoadBalancer, fetchELBv2Overview } from "../api";
import { isOperationVerified, type CapabilityManifest } from "../capabilities";

export function LoadBalancersPage({ manifest }: { manifest: CapabilityManifest }) {
  const qc = useQueryClient();
  const canCreate = isOperationVerified(manifest, "elasticloadbalancing", "CreateLoadBalancer");
  const q = useQuery({ queryKey: ["elbv2"], queryFn: fetchELBv2Overview });

  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [lbType, setLbType] = useState({ label: "Application (ALB)", value: "application" });
  const [scheme, setScheme] = useState({ label: "internet-facing", value: "internet-facing" });
  const [subnets, setSubnets] = useState("");
  const [sgs, setSgs] = useState("");
  const [err, setErr] = useState("");

  const createM = useMutation({
    mutationFn: () =>
      createLoadBalancer({
        name: name.trim(),
        type: lbType.value,
        scheme: scheme.value,
        subnet_ids: subnets.split(",").map((s) => s.trim()).filter(Boolean),
        security_group_ids: sgs.split(",").map((s) => s.trim()).filter(Boolean),
      }),
    onSuccess: () => {
      setErr("");
      setOpen(false);
      setName("");
      qc.invalidateQueries({ queryKey: ["elbv2"] });
    },
    onError: (e) => setErr(e instanceof Error ? e.message : "Failed to create load balancer"),
  });

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Application & Network Load Balancers with active VPC target health evaluation"
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button onClick={() => q.refetch()}>Refresh</Button>
            {canCreate && (
              <Button variant="primary" onClick={() => { setErr(""); setOpen(true); }}>
                Create load balancer
              </Button>
            )}
          </SpaceBetween>
        }
      >
        Load Balancers (ELBv2)
      </Header>

      {q.isError && (
        <Alert type="error" action={<Button onClick={() => q.refetch()}>Retry</Button>}>
          {q.error instanceof Error ? q.error.message : "Failed to load ELBv2 overview"}
        </Alert>
      )}

      <Table
        header={<Header variant="h2">Load balancers ({q.data?.load_balancers.length ?? 0})</Header>}
        loading={q.isLoading}
        items={q.data?.load_balancers ?? []}
        empty={<Box textAlign="center">No load balancers</Box>}
        columnDefinitions={[
          { id: "name", header: "Name", cell: (lb) => lb.LoadBalancerName },
          { id: "type", header: "Type", cell: (lb) => <Badge color="blue">{lb.Type}</Badge> },
          { id: "scheme", header: "Scheme", cell: (lb) => lb.Scheme },
          {
            id: "dns",
            header: "Ingress DNS",
            cell: (lb) => (
              <a href={`http://${lb.DNSName}:8080`} target="_blank" rel="noreferrer">
                {lb.DNSName}
              </a>
            ),
          },
          { id: "vpc", header: "VPC", cell: (lb) => lb.VpcId },
          { id: "state", header: "State", cell: (lb) => <Badge color="green">{lb.State || "active"}</Badge> },
        ]}
      />

      <Table
        header={<Header variant="h2">Target groups ({q.data?.target_groups.length ?? 0})</Header>}
        items={q.data?.target_groups ?? []}
        empty={<Box textAlign="center">No target groups</Box>}
        columnDefinitions={[
          { id: "name", header: "Name", cell: (tg) => tg.TargetGroupName },
          { id: "proto", header: "Protocol / Port", cell: (tg) => `${tg.Protocol}:${tg.Port}` },
          { id: "vpc", header: "VPC", cell: (tg) => tg.VpcId },
          {
            id: "health",
            header: "Targets & health",
            cell: (tg) =>
              tg.health && tg.health.length > 0 ? (
                <SpaceBetween size="xxs">
                  {tg.health.map((h) => (
                    <div key={`${h.target_id}:${h.port}`}>
                      <Badge color={h.state === "healthy" ? "green" : "red"}>
                        {h.target_id}:{h.port} ({h.state})
                      </Badge>{" "}
                      {h.description && <Box variant="small" display="inline">{h.description}</Box>}
                    </div>
                  ))}
                </SpaceBetween>
              ) : (
                "No registered targets"
              ),
          },
        ]}
      />

      <Table
        header={<Header variant="h2">Listeners ({q.data?.listeners.length ?? 0}) · Rules ({q.data?.rules.length ?? 0})</Header>}
        items={q.data?.listeners ?? []}
        empty={<Box textAlign="center">No listeners</Box>}
        columnDefinitions={[
          { id: "arn", header: "Listener ARN", cell: (l) => l.ListenerArn },
          { id: "lb", header: "Load Balancer", cell: (l) => l.LoadBalancerArn },
          { id: "port", header: "Port", cell: (l) => `${l.Protocol}:${l.Port}` },
        ]}
      />

      <Modal
        visible={open}
        onDismiss={() => setOpen(false)}
        header="Create load balancer"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={createM.isPending} onClick={() => createM.mutate()}>
                Create
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          {err && <Alert type="error">{err}</Alert>}
          <FormField label="Name">
            <Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="web-alb" />
          </FormField>
          <FormField label="Type">
            <Select
              selectedOption={lbType}
              options={[
                { label: "Application (ALB)", value: "application" },
                { label: "Network (NLB)", value: "network" },
              ]}
              onChange={({ detail }) => setLbType({ label: detail.selectedOption.label || "", value: detail.selectedOption.value || "application" })}
            />
          </FormField>
          <FormField label="Scheme">
            <Select
              selectedOption={scheme}
              options={[
                { label: "internet-facing", value: "internet-facing" },
                { label: "internal", value: "internal" },
              ]}
              onChange={({ detail }) => setScheme({ label: detail.selectedOption.label || "", value: detail.selectedOption.value || "internet-facing" })}
            />
          </FormField>
          <FormField label="Subnet IDs (comma-separated)">
            <Input value={subnets} onChange={({ detail }) => setSubnets(detail.value)} placeholder="subnet-..." />
          </FormField>
          <FormField label="Security Group IDs (comma-separated)">
            <Input value={sgs} onChange={({ detail }) => setSgs(detail.value)} placeholder="sg-..." />
          </FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
