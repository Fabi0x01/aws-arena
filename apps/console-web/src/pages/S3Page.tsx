import { useQuery } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Container from "@cloudscape-design/components/container";
import Header from "@cloudscape-design/components/header";
import SpaceBetween from "@cloudscape-design/components/space-between";
import { apiGet } from "../api";

export function S3Page() {
  const { data } = useQuery({ queryKey: ["s3"], queryFn: () => apiGet<{ xml: string }>("/api/console/s3/buckets") });
  const matches = [...(data?.xml ?? "").matchAll(/<Name>([^<]+)<\/Name>/g)].map((m) => m[1]);
  return (
    <SpaceBetween size="l">
      <Header variant="h1">S3 Buckets</Header>
      <Container>
        {matches.length === 0 ? (
          <Box>No buckets in this session yet.</Box>
        ) : (
          <ul>
            {matches.map((name) => (
              <li key={name}>{name}</li>
            ))}
          </ul>
        )}
      </Container>
    </SpaceBetween>
  );
}
