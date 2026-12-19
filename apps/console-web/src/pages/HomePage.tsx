import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
import ExpandableSection from "@cloudscape-design/components/expandable-section";
import Grid from "@cloudscape-design/components/grid";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import { fetchHomeCounts, type SessionInfo } from "../api";
import { formatAccountId } from "../awsClient";
import { ServiceTile } from "../components/AwsTopHeader";
import { useConsole } from "../context/ConsoleContext";
import { ResourceIcon, StarSvg, type ResourceIconType } from "../icons/ResourceIcons";
import { findService, regionDisplayName, SERVICE_CATALOG } from "../serviceCatalog";

const RESOURCE_TILES: Array<{ key: string; label: string; service: string; view: string; resType: ResourceIconType }> = [
  { key: "ec2", label: "EC2 Instances", service: "ec2", view: "instances", resType: "instance" },
  { key: "ebs", label: "EBS Volumes", service: "ec2", view: "volumes", resType: "volume" },
  { key: "vpc", label: "VPCs", service: "vpc", view: "vpcs", resType: "vpc" },
  { key: "s3", label: "S3 Buckets", service: "s3", view: "buckets", resType: "bucket" },
  { key: "iam", label: "IAM Principals", service: "iam", view: "users", resType: "user" },
  { key: "kms", label: "KMS Keys", service: "kms", view: "keys", resType: "key" },
  { key: "lambda_functions", label: "Lambda Functions", service: "lambda", view: "functions", resType: "function" },
  { key: "load_balancers", label: "Load Balancers", service: "elbv2", view: "load-balancers", resType: "alb" },
  { key: "target_groups", label: "Target Groups", service: "elbv2", view: "target-groups", resType: "target-group" },
  { key: "ecr_repositories", label: "ECR Repositories", service: "ecr", view: "repositories", resType: "repository" },
  { key: "ecs_clusters", label: "ECS Clusters", service: "ecs", view: "clusters", resType: "cluster" },
  { key: "eks_clusters", label: "EKS Clusters", service: "eks", view: "clusters", resType: "nodegroup" },
  { key: "audit_events", label: "CloudTrail Events", service: "cloudtrail", view: "events", resType: "trail" },
];

const QUICK_SOLUTIONS = [
  { title: "Launch a virtual machine", desc: "Start an EC2 instance inside a VPC subnet with security groups.", service: "ec2", view: "launch" },
  { title: "Create an S3 bucket", desc: "Store objects and author IAM bucket policies.", service: "s3", view: "buckets" },
  { title: "Build a Lambda function", desc: "Deploy Python/Node.js serverless code with triggers.", service: "lambda", view: "functions" },
  { title: "Configure VPC & Endpoints", desc: "Manage subnets, routes, NACLs, SGs, and VPCE policies.", service: "vpc", view: "vpcs" },
  { title: "Simulate IAM policies", desc: "Test effective allow, implicitDeny, and explicitDeny.", service: "iam", view: "simulator" },
  { title: "Inspect CloudTrail events", desc: "Review allowed and denied API calls across this session.", service: "cloudtrail", view: "events" },
];

export function HomePage({ session }: { session: SessionInfo }) {
  const { navigate, recentlyVisited, favorites, toggleFavorite, activeRegion } = useConsole();
  const [svcQuery, setSvcQuery] = useState("");
  const { data: counts, refetch, isFetching } = useQuery({
    queryKey: ["home-counts", activeRegion],
    queryFn: () => fetchHomeCounts(activeRegion),
  });

  const dirServices = SERVICE_CATALOG.filter((s) => {
    const q = svcQuery.trim().toLowerCase();
    if (!q) return true;
    return (
      s.name.toLowerCase().includes(q) ||
      s.category.toLowerCase().includes(q) ||
      s.description.toLowerCase().includes(q)
    );
  });

  const recentServices = recentlyVisited
    .map((id) => findService(id))
    .filter((s): s is NonNullable<typeof s> => Boolean(s));
  const favServices = favorites
    .map((id) => findService(id))
    .filter((s): s is NonNullable<typeof s> => Boolean(s));

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description={`Local AWS cloud simulator — ${regionDisplayName(activeRegion)} (${activeRegion})`}
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button iconName="refresh" loading={isFetching} onClick={() => refetch()}>
              Refresh
            </Button>
            <Button variant="primary" onClick={() => navigate("ec2", "launch")}>
              Launch instance
            </Button>
          </SpaceBetween>
        }
      >
        Console Home
      </Header>

      <Grid gridDefinition={[{ colspan: { default: 12, m: 7 } }, { colspan: { default: 12, m: 5 } }]}>
        <SpaceBetween size="l">
          <Container header={<Header variant="h2">Recently visited</Header>}>
            {recentServices.length === 0 ? (
              <Box color="text-body-secondary">Services you open will appear here.</Box>
            ) : (
              <ColumnLayout columns={3}>
                {recentServices.map((s) => (
                  <div key={s.id} style={{ display: "flex", alignItems: "center", gap: 8, padding: "4px 0" }}>
                    <ServiceTile id={s.id} size="sm" />
                    <Link
                      href={`#${s.id}/${s.defaultView}`}
                      onFollow={(e) => {
                        e.preventDefault();
                        navigate(s.id, s.defaultView);
                      }}
                    >
                      {s.name}
                    </Link>
                  </div>
                ))}
              </ColumnLayout>
            )}
          </Container>

          <Container header={<Header variant="h2" description="Live counts for the active account">Resource summary</Header>}>
            <div className="aws-home-grid">
              {RESOURCE_TILES.map((t) => (
                <button
                  key={t.key}
                  type="button"
                  className="aws-home-metric"
                  onClick={() => navigate(t.service, t.view)}
                >
                  <div className="aws-home-metric-head">
                    <Box variant="awsui-key-label">{t.label}</Box>
                    <ResourceIcon type={t.resType} size={17} />
                  </div>
                  <Box variant="awsui-value-large">{counts?.[t.key] ?? 0}</Box>
                </button>
              ))}
            </div>
          </Container>

          <Container header={<Header variant="h2">Build a solution</Header>}>
            <ColumnLayout columns={2} variant="text-grid">
              {QUICK_SOLUTIONS.map((q) => (
                <div key={q.title} style={{ display: "flex", alignItems: "flex-start", gap: 10 }}>
                  <ServiceTile id={q.service} />
                  <div>
                    <div>
                      <Link
                        href={`#${q.service}/${q.view}`}
                        onFollow={(e) => {
                          e.preventDefault();
                          navigate(q.service, q.view);
                        }}
                      >
                        <strong>{q.title}</strong>
                      </Link>
                    </div>
                    <Box variant="small" color="text-body-secondary">
                      {q.desc}
                    </Box>
                  </div>
                </div>
              ))}
            </ColumnLayout>
          </Container>
        </SpaceBetween>

        <SpaceBetween size="l">
          <Container header={<Header variant="h2">Session &amp; account health</Header>}>
            <SpaceBetween size="m">
              <KeyValuePairs
                columns={2}
                items={[
                  {
                    label: "Status",
                    value: <StatusIndicator type="success">Running</StatusIndicator>,
                  },
                  {
                    label: "Account ID",
                    value: (
                      <CopyToClipboard
                        textToCopy={session.account_id}
                        copyButtonText={formatAccountId(session.account_id)}
                        copySuccessText="Copied"
                        copyErrorText="Failed"
                        variant="inline"
                      />
                    ),
                  },
                  { label: "Session ID", value: <span className="aws-mono">{session.session_id}</span> },
                  {
                    label: "Network isolation",
                    value: session.air_gapped ? (
                      <StatusIndicator type="info">Air-gapped (VPCE)</StatusIndicator>
                    ) : (
                      <StatusIndicator type="success">Standard</StatusIndicator>
                    ),
                  },
                ]}
              />
              <Box variant="small" color="text-body-secondary">
                Active principal: <span className="aws-mono">{session.principal_arn}</span>
              </Box>
              <ExpandableSection headerText="CLI credentials (export AWS_...)">
                <SpaceBetween size="xs">
                  <pre
                    className="aws-mono"
                    style={{
                      margin: 0,
                      padding: 10,
                      fontSize: 11,
                      borderRadius: 6,
                      background: "rgba(15, 20, 26, 0.06)",
                      whiteSpace: "pre-wrap",
                      wordBreak: "break-all",
                    }}
                  >
                    {session.cli_env}
                  </pre>
                  <CopyToClipboard
                    textToCopy={session.cli_env}
                    copyButtonText="Copy CLI exports"
                    copySuccessText="Copied CLI exports"
                    copyErrorText="Copy failed"
                  />
                </SpaceBetween>
              </ExpandableSection>
            </SpaceBetween>
          </Container>

          <Container header={<Header variant="h2">Favorites</Header>}>
            {favServices.length === 0 ? (
              <Box color="text-body-secondary">Open Services and click the star icon to pin favorites.</Box>
            ) : (
              <SpaceBetween size="xs">
                {favServices.map((s) => (
                  <div key={s.id} style={{ display: "flex", alignItems: "center", gap: 10 }}>
                    <ServiceTile id={s.id} size="sm" />
                    <Link
                      href={`#${s.id}/${s.defaultView}`}
                      onFollow={(e) => {
                        e.preventDefault();
                        navigate(s.id, s.defaultView);
                      }}
                    >
                      {s.name}
                    </Link>
                    <Box variant="small" color="text-body-secondary">
                      — {s.description}
                    </Box>
                  </div>
                ))}
              </SpaceBetween>
            )}
          </Container>
        </SpaceBetween>
      </Grid>

      <Container
        header={
          <Header
            variant="h2"
            counter={`(${dirServices.length}/${SERVICE_CATALOG.length})`}
            description="Browse all available services and pin shortcuts to the top bar"
            actions={
              <Input
                value={svcQuery}
                onChange={({ detail }) => setSvcQuery(detail.value)}
                placeholder="Filter services..."
              />
            }
          >
            All services
          </Header>
        }
      >
        <div className="aws-service-dir-grid">
          {dirServices.map((s) => {
            const starred = favorites.includes(s.id);
            return (
              <div key={s.id} className="aws-service-dir-card">
                <div style={{ display: "flex", alignItems: "center", gap: 10, minWidth: 0 }}>
                  <ServiceTile id={s.id} size="md" />
                  <div style={{ minWidth: 0 }}>
                    <div>
                      <Link
                        href={`#${s.id}/${s.defaultView}`}
                        onFollow={(e) => {
                          e.preventDefault();
                          navigate(s.id, s.defaultView);
                        }}
                      >
                        <strong>{s.shortName}</strong>
                      </Link>
                    </div>
                    <Box variant="small" color="text-body-secondary">
                      {s.category}
                    </Box>
                  </div>
                </div>
                <button
                  type="button"
                  className={`aws-star-btn ${starred ? "starred" : ""}`}
                  aria-label={starred ? `Remove ${s.name} from favorites` : `Add ${s.name} to favorites`}
                  onClick={() => toggleFavorite(s.id)}
                >
                  <StarSvg filled={starred} />
                </button>
              </div>
            );
          })}
        </div>
      </Container>
    </SpaceBetween>
  );
}
