import { useQuery } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Header from "@cloudscape-design/components/header";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import { fetchEdgeOverview } from "../api";
import type { CapabilityManifest } from "../capabilities";

export function EdgePage({ manifest }: { manifest: CapabilityManifest }) {
  const q = useQuery({ queryKey: ["edge"], queryFn: fetchEdgeOverview });
  const hasSvc = (id: string) => manifest.services.some((s) => s.id === id && s.tier !== "unsupported");
  const errs = Object.entries(q.data?.errors ?? {});

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="API Gateway REST/HTTP APIs, Cognito User Pools, and CloudFront distributions"
        actions={<Button onClick={() => q.refetch()}>Refresh</Button>}
      >
        Edge &amp; API
      </Header>

      {q.isError && (
        <Alert type="error" action={<Button onClick={() => q.refetch()}>Retry</Button>}>
          {q.error instanceof Error ? q.error.message : "Failed to load Edge overview"}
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
            id: "apigw",
            label: "API Gateway",
            content: (
              <SpaceBetween size="m">
                {hasSvc("apigateway") && (
                  <Table
                    header={<Header variant="h2">REST APIs (v1) ({q.data?.rest_apis.length ?? 0})</Header>}
                    loading={q.isLoading}
                    items={q.data?.rest_apis ?? []}
                    empty={<Box textAlign="center">No REST APIs</Box>}
                    columnDefinitions={[
                      { id: "id", header: "ID", cell: (a) => a.id || "-" },
                      { id: "name", header: "Name", cell: (a) => a.name || "-" },
                      {
                        id: "url",
                        header: "Edge URL",
                        cell: (a) =>
                          a.id ? (
                            <a href={`http://${a.id}.apigw.ingress.localhost:8080`} target="_blank" rel="noreferrer">
                              {`${a.id}.apigw.ingress.localhost`}
                            </a>
                          ) : "-",
                      },
                    ]}
                  />
                )}
                {hasSvc("apigatewayv2") && (
                  <Table
                    header={<Header variant="h2">HTTP APIs (v2) ({q.data?.http_apis.length ?? 0})</Header>}
                    items={q.data?.http_apis ?? []}
                    empty={<Box textAlign="center">No HTTP APIs</Box>}
                    columnDefinitions={[
                      { id: "id", header: "API ID", cell: (a) => a.apiId || "-" },
                      { id: "name", header: "Name", cell: (a) => a.name || "-" },
                      { id: "proto", header: "Protocol", cell: (a) => a.protocolType || "HTTP" },
                    ]}
                  />
                )}
              </SpaceBetween>
            ),
          },
          {
            id: "cognito",
            label: "Cognito User Pools",
            content: (
              <Table
                header={<Header variant="h2">User Pools ({q.data?.user_pools.length ?? 0})</Header>}
                items={q.data?.user_pools ?? []}
                empty={<Box textAlign="center">No Cognito user pools</Box>}
                columnDefinitions={[
                  { id: "id", header: "Pool ID", cell: (p) => p.Id || "-" },
                  { id: "name", header: "Name", cell: (p) => p.Name || "-" },
                ]}
              />
            ),
          },
          {
            id: "cloudfront",
            label: "CloudFront",
            content: (
              <Table
                header={<Header variant="h2">Distributions ({q.data?.distributions.length ?? 0})</Header>}
                items={q.data?.distributions ?? []}
                empty={<Box textAlign="center">No CloudFront distributions</Box>}
                columnDefinitions={[
                  { id: "id", header: "Distribution ID", cell: (d) => d.Id || "-" },
                  {
                    id: "edge",
                    header: "Local Edge URL",
                    cell: (d) =>
                      d.Id ? (
                        <a href={`http://${d.Id.toLowerCase()}.cf.ingress.localhost:8080`} target="_blank" rel="noreferrer">
                          {`${d.Id.toLowerCase()}.cf.ingress.localhost`}
                        </a>
                      ) : "-",
                  },
                  { id: "status", header: "Status", cell: (d) => d.Status || "-" },
                  { id: "comment", header: "Comment", cell: (d) => d.Comment || "-" },
                ]}
              />
            ),
          },
        ]}
      />
    </SpaceBetween>
  );
}
