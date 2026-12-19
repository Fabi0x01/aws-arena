import { useQuery } from "@tanstack/react-query";
import Header from "@cloudscape-design/components/header";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import { apiGet } from "../api";

interface KMSResponse {
  Keys?: { KeyId: string; KeyArn?: string }[];
}

export function KMSPage() {
  const { data, isLoading } = useQuery({ queryKey: ["kms"], queryFn: () => apiGet<KMSResponse>("/api/console/kms/keys") });
  return (
    <SpaceBetween size="l">
      <Header variant="h1">Key Management Service (KMS)</Header>
      <Table
        loading={isLoading}
        items={data?.Keys ?? []}
        columnDefinitions={[
          { id: "id", header: "Key ID", cell: (k) => k.KeyId },
          { id: "arn", header: "Key ARN", cell: (k) => k.KeyArn || "—" },
        ]}
      />
    </SpaceBetween>
  );
}
