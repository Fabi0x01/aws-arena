import { useQuery } from "@tanstack/react-query";
import Button from "@cloudscape-design/components/button";
import Header from "@cloudscape-design/components/header";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import { apiGet } from "../api";

interface EC2Instance {
  id: string;
  instance_type: string;
  state: string;
  private_ip: string;
  public_ip?: string;
  subnet_id: string;
}

interface EBSVolume {
  id: string;
  size_gb: number;
  state: string;
  encrypted: boolean;
  kms_key_id?: string;
  instance_id?: string;
}

export function EC2Page({ onConnect }: { onConnect: (instanceId: string) => void }) {
  const { data: instData, isLoading } = useQuery({
    queryKey: ["ec2-instances"],
    queryFn: () => apiGet<{ instances: EC2Instance[] | null }>("/api/console/ec2/instances"),
  });
  const { data: volData } = useQuery({
    queryKey: ["ec2-volumes"],
    queryFn: () => apiGet<{ volumes: EBSVolume[] | null }>("/api/console/ec2/volumes"),
  });

  return (
    <SpaceBetween size="l">
      <Header variant="h1">EC2 & EBS</Header>
      <Table
        loading={isLoading}
        header={<Header variant="h2">Instances</Header>}
        items={instData?.instances ?? []}
        columnDefinitions={[
          { id: "id", header: "Instance ID", cell: (i) => i.id },
          { id: "type", header: "Type", cell: (i) => i.instance_type },
          { id: "state", header: "State", cell: (i) => i.state },
          { id: "priv", header: "Private IP", cell: (i) => i.private_ip },
          {
            id: "pub",
            header: "Public / Ingress URL",
            cell: (i) =>
              i.public_ip ? (
                <a href={`http://${i.public_ip.replaceAll(".", "-")}.ingress.localhost:8080`} target="_blank" rel="noreferrer">
                  {i.public_ip}
                </a>
              ) : (
                "—"
              ),
          },
          {
            id: "connect",
            header: "Connect",
            cell: (i) => (
              <Button disabled={i.state !== "running"} onClick={() => onConnect(i.id)}>
                Instance Connect
              </Button>
            ),
          },
        ]}
      />
      <Table
        header={<Header variant="h2">EBS Volumes</Header>}
        items={volData?.volumes ?? []}
        columnDefinitions={[
          { id: "id", header: "Volume ID", cell: (v) => v.id },
          { id: "size", header: "Size (GiB)", cell: (v) => v.size_gb },
          { id: "state", header: "State", cell: (v) => v.state },
          { id: "enc", header: "Encrypted", cell: (v) => (v.encrypted ? `Yes (${v.kms_key_id || "default"})` : "No") },
          { id: "inst", header: "Attached to", cell: (v) => v.instance_id || "—" },
        ]}
      />
    </SpaceBetween>
  );
}
