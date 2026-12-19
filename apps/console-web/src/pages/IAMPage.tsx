import { useQuery } from "@tanstack/react-query";
import Header from "@cloudscape-design/components/header";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import { apiGet } from "../api";

interface IAMOverview {
  users: { name: string; arn: string }[] | null;
  roles: { name: string; arn: string; permissions_boundary?: string }[] | null;
  policies: { name: string; arn: string }[] | null;
}

export function IAMPage() {
  const { data, isLoading } = useQuery({ queryKey: ["iam"], queryFn: () => apiGet<IAMOverview>("/api/console/iam/overview") });
  return (
    <SpaceBetween size="l">
      <Header variant="h1">Identity and Access Management (IAM)</Header>
      <Table
        loading={isLoading}
        header={<Header variant="h2">Roles</Header>}
        items={data?.roles ?? []}
        columnDefinitions={[
          { id: "name", header: "Role name", cell: (r) => r.name },
          { id: "arn", header: "ARN", cell: (r) => r.arn },
          { id: "boundary", header: "Permissions boundary", cell: (r) => r.permissions_boundary || "—" },
        ]}
      />
      <Table
        loading={isLoading}
        header={<Header variant="h2">Users</Header>}
        items={data?.users ?? []}
        columnDefinitions={[
          { id: "name", header: "User name", cell: (u) => u.name },
          { id: "arn", header: "ARN", cell: (u) => u.arn },
        ]}
      />
      <Table
        loading={isLoading}
        header={<Header variant="h2">Managed Policies</Header>}
        items={data?.policies ?? []}
        columnDefinitions={[
          { id: "name", header: "Policy name", cell: (p) => p.name },
          { id: "arn", header: "ARN", cell: (p) => p.arn },
        ]}
      />
    </SpaceBetween>
  );
}
