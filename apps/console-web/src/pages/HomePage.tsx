import { useQuery } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Cards from "@cloudscape-design/components/cards";
import Container from "@cloudscape-design/components/container";
import Header from "@cloudscape-design/components/header";
import SpaceBetween from "@cloudscape-design/components/space-between";
import { fetchHomeCounts } from "../api";

export function HomePage({ onNavigate }: { onNavigate: (page: string) => void }) {
  const { data } = useQuery({ queryKey: ["home"], queryFn: fetchHomeCounts });
  const counts = data ?? { iam: 0, vpc: 0, ec2: 0, ebs: 0, s3: 0, kms: 0 };

  const items = [
    { id: "iam", title: "IAM", count: counts.iam, desc: "Users, roles, policies & boundaries" },
    { id: "vpc", title: "VPC & Endpoints", count: counts.vpc, desc: "Subnets, route tables, NACLs, SGs, VPCEs" },
    { id: "ec2", title: "EC2 & EBS", count: counts.ec2, desc: `${counts.ec2} instances · ${counts.ebs} volumes` },
    { id: "s3", title: "S3", count: counts.s3, desc: "Buckets, objects & bucket policies" },
    { id: "kms", title: "KMS", count: counts.kms, desc: "Keys, key policies & encryption" },
  ];

  return (
    <SpaceBetween size="l">
      <Header variant="h1" description="Independent local cloud console powered by aws-emulator & Go control plane">
        Console Home
      </Header>
      <Cards
        items={items}
        cardDefinition={{
          header: (item) => (
            <a href={`#${item.id}`} onClick={(e) => { e.preventDefault(); onNavigate(item.id === "ebs" ? "ec2" : item.id); }}>
              {item.title}
            </a>
          ),
          sections: [
            { id: "count", header: "Resources", content: (item) => <Box fontSize="display-l">{item.count}</Box> },
            { id: "desc", content: (item) => item.desc },
          ],
        }}
      />
      <Container header={<Header variant="h2">Independence Notice</Header>}>
        This console is built with the Apache 2.0 Cloudscape Design System and is not affiliated with or endorsed by AWS.
      </Container>
    </SpaceBetween>
  );
}
