import { useQuery } from "@tanstack/react-query";
import Header from "@cloudscape-design/components/header";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import { apiGet } from "../api";

interface VPCOverview {
  vpcs: { id: string; cidr_block: string; state: string }[] | null;
  subnets: { id: string; vpc_id: string; cidr_block: string; availability_zone: string }[] | null;
  route_tables: { id: string; vpc_id: string; subnet_ids?: string[] }[] | null;
  security_groups: { id: string; vpc_id: string; name: string }[] | null;
  network_acls: { id: string; vpc_id: string; is_default: boolean }[] | null;
  vpc_endpoints: { id: string; vpc_id: string; service_name: string; type: string; eni_ip?: string; state: string }[] | null;
}

export function VPCPage() {
  const { data, isLoading } = useQuery({ queryKey: ["vpc"], queryFn: () => apiGet<VPCOverview>("/api/console/vpc/overview") });
  return (
    <SpaceBetween size="l">
      <Header variant="h1">VPC & Endpoints</Header>
      <Table
        loading={isLoading}
        header={<Header variant="h2">VPCs</Header>}
        items={data?.vpcs ?? []}
        columnDefinitions={[
          { id: "id", header: "VPC ID", cell: (v) => v.id },
          { id: "cidr", header: "CIDR", cell: (v) => v.cidr_block },
          { id: "state", header: "State", cell: (v) => v.state },
        ]}
      />
      <Table
        loading={isLoading}
        header={<Header variant="h2">Subnets</Header>}
        items={data?.subnets ?? []}
        columnDefinitions={[
          { id: "id", header: "Subnet ID", cell: (s) => s.id },
          { id: "vpc", header: "VPC ID", cell: (s) => s.vpc_id },
          { id: "cidr", header: "CIDR", cell: (s) => s.cidr_block },
          { id: "az", header: "AZ", cell: (s) => s.availability_zone },
        ]}
      />
      <Table
        loading={isLoading}
        header={<Header variant="h2">VPC Endpoints</Header>}
        items={data?.vpc_endpoints ?? []}
        columnDefinitions={[
          { id: "id", header: "Endpoint ID", cell: (v) => v.id },
          { id: "svc", header: "Service", cell: (v) => v.service_name },
          { id: "type", header: "Type", cell: (v) => v.type },
          { id: "ip", header: "ENI IP", cell: (v) => v.eni_ip || "—" },
          { id: "state", header: "State", cell: (v) => v.state },
        ]}
      />
      <Table
        loading={isLoading}
        header={<Header variant="h2">Security Groups</Header>}
        items={data?.security_groups ?? []}
        columnDefinitions={[
          { id: "id", header: "Group ID", cell: (g) => g.id },
          { id: "name", header: "Name", cell: (g) => g.name },
          { id: "vpc", header: "VPC ID", cell: (g) => g.vpc_id },
        ]}
      />
      <Table
        loading={isLoading}
        header={<Header variant="h2">Network ACLs (stateless)</Header>}
        items={data?.network_acls ?? []}
        columnDefinitions={[
          { id: "id", header: "ACL ID", cell: (a) => a.id },
          { id: "vpc", header: "VPC ID", cell: (a) => a.vpc_id },
          { id: "def", header: "Default", cell: (a) => String(a.is_default) },
        ]}
      />
    </SpaceBetween>
  );
}
