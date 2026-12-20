import type { ReactNode } from "react";
import { AWS_OFFICIAL_RESOURCE_SVGS, parseSanitizedSvg } from "./awsOfficialRegistry";

export type ResourceIconType =
  | "vpc"
  | "subnet"
  | "route-table"
  | "igw"
  | "nat"
  | "eip"
  | "peering"
  | "vpce"
  | "sg"
  | "nacl"
  | "instance"
  | "volume"
  | "snapshot"
  | "bucket"
  | "object"
  | "key"
  | "user"
  | "group"
  | "role"
  | "policy"
  | "instance-profile"
  | "function"
  | "event-source"
  | "alb"
  | "target-group"
  | "api"
  | "distribution"
  | "user-pool"
  | "table"
  | "db-instance"
  | "cache-cluster"
  | "queue"
  | "topic"
  | "event-bus"
  | "rule"
  | "state-machine"
  | "stream"
  | "repository"
  | "cluster"
  | "service"
  | "task"
  | "nodegroup"
  | "account"
  | "ou"
  | "scp"
  | "guardrail"
  | "parameter"
  | "secret"
  | "log-group"
  | "metric"
  | "trail"
  | "alarm"
  | "dashboard"
  | "config-rule"
  | "detector"
  | "finding"
  | "trace"
  | "xray-group"
  | "hosted-zone"
  | "dns-record"
  | "health-check"
  | "certificate"
  | "web-acl"
  | "ip-set"
  | "launch-template"
  | "asg"
  | "tgw"
  | "tgw-attachment"
  | "tgw-rtb"
  | "glue-database"
  | "glue-table"
  | "glue-crawler"
  | "glue-job"
  | "athena-workgroup"
  | "athena-query"
  | "opensearch-domain"
  | "git-repo"
  | "git-branch"
  | "build-project"
  | "pipeline"
  | "backup-vault"
  | "backup-plan"
  | "backup-job"
  | "file-system"
  | "mount-target"
  | "access-point"
  | "cfn-stack"
  | "cfn-changeset"
  | "reachability-analyzer"
  | "mq-broker"
  | "redshift-cluster"
  | string;

const RES_COLORS: Record<string, string> = {
  vpc: "#8C4FFF",
  subnet: "#8C4FFF",
  "route-table": "#8C4FFF",
  igw: "#8C4FFF",
  nat: "#8C4FFF",
  eip: "#8C4FFF",
  peering: "#8C4FFF",
  vpce: "#8C4FFF",
  sg: "#DD344C",
  nacl: "#DD344C",
  alb: "#8C4FFF",
  "target-group": "#8C4FFF",
  api: "#8C4FFF",
  distribution: "#8C4FFF",
  stream: "#8C4FFF",
  instance: "#ED7100",
  volume: "#3F8624",
  snapshot: "#3F8624",
  function: "#ED7100",
  "event-source": "#ED7100",
  repository: "#ED7100",
  cluster: "#ED7100",
  service: "#ED7100",
  task: "#ED7100",
  nodegroup: "#ED7100",
  bucket: "#3F8624",
  object: "#3F8624",
  key: "#DD344C",
  user: "#DD344C",
  group: "#DD344C",
  role: "#DD344C",
  policy: "#DD344C",
  "instance-profile": "#DD344C",
  "user-pool": "#DD344C",
  secret: "#DD344C",
  guardrail: "#DD344C",
  scp: "#DD344C",
  table: "#3B48CC",
  "db-instance": "#3B48CC",
  "cache-cluster": "#3B48CC",
  queue: "#E7157B",
  topic: "#E7157B",
  "event-bus": "#E7157B",
  rule: "#E7157B",
  "state-machine": "#E7157B",
  "reachability-analyzer": "#8C4FFF",
  "mq-broker": "#E7157B",
  "redshift-cluster": "#8C4FFF",
  account: "#E7157B",
  ou: "#E7157B",
  parameter: "#E7157B",
  "log-group": "#E7157B",
  metric: "#E7157B",
  trail: "#E7157B",
  alarm: "#E7157B",
  dashboard: "#E7157B",
  "config-rule": "#E7157B",
  detector: "#DD344C",
  finding: "#DD344C",
  trace: "#E7157B",
  "xray-group": "#E7157B",
  "hosted-zone": "#8C4FFF",
  "dns-record": "#8C4FFF",
  "health-check": "#8C4FFF",
  certificate: "#DD344C",
  "web-acl": "#DD344C",
  "ip-set": "#DD344C",
  "launch-template": "#ED7100",
  asg: "#ED7100",
  tgw: "#8C4FFF",
  "tgw-attachment": "#8C4FFF",
  "tgw-rtb": "#8C4FFF",
  "glue-database": "#8C4FFF",
  "glue-table": "#8C4FFF",
  "glue-crawler": "#8C4FFF",
  "glue-job": "#8C4FFF",
  "athena-workgroup": "#8C4FFF",
  "athena-query": "#8C4FFF",
  "opensearch-domain": "#8C4FFF",
  "git-repo": "#3B48CC",
  "git-branch": "#3B48CC",
  "build-project": "#3B48CC",
  pipeline: "#3B48CC",
  "backup-vault": "#3F8624",
  "backup-plan": "#3F8624",
  "backup-job": "#3F8624",
  "file-system": "#3F8624",
  "mount-target": "#3F8624",
  "access-point": "#3F8624",
  "cfn-stack": "#E7157B",
  "cfn-changeset": "#E7157B",
};

function renderResourceGlyph(type: string, stroke: string): ReactNode {
  const s = { stroke, strokeWidth: 1.65, strokeLinecap: "round" as const, strokeLinejoin: "round" as const, fill: "none" };
  switch (type) {
    case "vpc":
      return <path d="M5.5 14h9a3 3 0 0 0 .5-5.95A4.2 4.2 0 0 0 6.8 7a2.8 2.8 0 0 0-1.3 7z" {...s} />;
    case "subnet":
      return (
        <>
          <rect x="3" y="3" width="14" height="14" rx="2" {...s} strokeDasharray="3 2" />
          <rect x="6.5" y="6.5" width="7" height="7" rx="1" {...s} />
        </>
      );
    case "route-table":
      return (
        <>
          <rect x="3" y="3.5" width="14" height="13" rx="1.5" {...s} />
          <path d="M3 8h14M8.5 8v8.5" {...s} />
        </>
      );
    case "igw":
    case "nat":
    case "peering":
      return (
        <>
          <circle cx="5" cy="10" r="2" {...s} />
          <circle cx="15" cy="10" r="2" {...s} />
          <path d="M7 10h6M11 7.5l2.5 2.5L11 12.5" {...s} />
        </>
      );
    case "eip":
      return (
        <>
          <circle cx="10" cy="10" r="6" {...s} />
          <path d="M10 6.5v7M6.5 10h7" {...s} />
        </>
      );
    case "vpce":
      return (
        <>
          <rect x="3" y="5" width="6" height="10" rx="1.2" {...s} />
          <rect x="11" y="5" width="6" height="10" rx="1.2" {...s} />
          <path d="M9 10h2" {...s} strokeWidth={2} />
        </>
      );
    case "sg":
    case "nacl":
    case "guardrail":
      return (
        <>
          <path d="M10 2.5l6 2.5v4.3c0 3.4-2.5 6.1-6 7.2-3.5-1.1-6-3.8-6-7.2V5l6-2.5z" {...s} />
          <path d="M7.5 9.8l1.8 1.8 3.2-3.2" {...s} />
        </>
      );
    case "instance":
      return (
        <>
          <rect x="5.5" y="5.5" width="9" height="9" rx="1.2" {...s} />
          <path d="M8 3v2.5M12 3v2.5M8 14.5V17M12 14.5V17M3 8h2.5M3 12h2.5M14.5 8H17M14.5 12H17" {...s} />
        </>
      );
    case "volume":
    case "snapshot":
      return (
        <>
          <rect x="3.5" y="4.5" width="13" height="11" rx="1.5" {...s} />
          <path d="M3.5 9h13" {...s} />
          <circle cx="6.8" cy="12.5" r="0.9" fill={stroke} />
        </>
      );
    case "bucket":
      return (
        <>
          <ellipse cx="10" cy="5.5" rx="5.5" ry="2.2" {...s} />
          <path d="M4.5 5.5l1.2 9.2c.2 1.1 2 2 4.3 2s4.1-.9 4.3-2l1.2-9.2" {...s} />
        </>
      );
    case "object":
      return (
        <>
          <path d="M5 3h7l3 3v11a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1z" {...s} />
          <path d="M12 3v3h3" {...s} />
        </>
      );
    case "key":
      return (
        <>
          <circle cx="7.2" cy="10" r="3.1" {...s} />
          <path d="M10.3 10H17M14.8 10v2.4M16.8 10v1.6" {...s} />
        </>
      );
    case "user":
      return (
        <>
          <circle cx="10" cy="6.8" r="2.8" {...s} />
          <path d="M4.5 16.5c.7-3.1 2.7-4.8 5.5-4.8s4.8 1.7 5.5 4.8" {...s} />
        </>
      );
    case "group":
      return (
        <>
          <circle cx="7.8" cy="7.2" r="2.2" {...s} />
          <circle cx="13.2" cy="7.8" r="1.9" {...s} />
          <path d="M3.5 16c.5-2.6 2-4 4.3-4s3.8 1.4 4.3 4M12.5 12.2c1.8 0 3.2 1.2 3.8 3.6" {...s} />
        </>
      );
    case "role":
    case "instance-profile":
      return (
        <>
          <path d="M10 3l6 3.5v7L10 17l-6-3.5v-7L10 3z" {...s} />
          <circle cx="10" cy="9.2" r="1.7" {...s} />
          <path d="M7.2 13.5c.6-1.2 1.5-1.8 2.8-1.8s2.2.6 2.8 1.8" {...s} />
        </>
      );
    case "policy":
    case "scp":
      return (
        <>
          <path d="M5 3h10a1 1 0 0 1 1 1v12a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1z" {...s} />
          <path d="M7 7h6M7 10h6M7 13h4" {...s} />
        </>
      );
    case "function":
      return <path d="M5.5 16l4-7.5M7.5 4h2l4.8 12h1.5" {...s} strokeWidth={1.9} />;
    case "event-source":
    case "rule":
    case "event-bus":
      return (
        <>
          <circle cx="5" cy="10" r="1.6" fill={stroke} />
          <circle cx="15" cy="5.5" r="1.6" fill={stroke} />
          <circle cx="15" cy="14.5" r="1.6" fill={stroke} />
          <path d="M6.6 9.3l6.8-3.1M6.6 10.7l6.8 3.1" {...s} />
        </>
      );
    case "alb":
    case "target-group":
      return (
        <>
          <circle cx="4.8" cy="10" r="1.9" {...s} />
          <circle cx="15.2" cy="5.8" r="1.7" {...s} />
          <circle cx="15.2" cy="14.2" r="1.7" {...s} />
          <path d="M6.7 9.2l6.8-2.8M6.7 10.8l6.8 2.8" {...s} />
        </>
      );
    case "api":
      return (
        <>
          <path d="M3.5 10h12M12 6.5l4 3.5-4 3.5" {...s} />
          <path d="M5 4.5v11" {...s} />
        </>
      );
    case "distribution":
      return (
        <>
          <circle cx="10" cy="10" r="6.5" {...s} />
          <ellipse cx="10" cy="10" rx="2.9" ry="6.5" {...s} strokeWidth={1.25} />
          <path d="M3.8 10h12.4" {...s} strokeWidth={1.25} />
        </>
      );
    case "user-pool":
      return (
        <>
          <circle cx="10" cy="7.2" r="2.5" {...s} />
          <path d="M5 16c.6-2.7 2.4-4.2 5-4.2s4.4 1.5 5 4.2" {...s} />
        </>
      );
    case "table":
      return (
        <>
          <rect x="3" y="3.5" width="14" height="13" rx="1.4" {...s} />
          <path d="M3 7.8h14M3 12h14M8 7.8v8.7" {...s} />
        </>
      );
    case "db-instance":
      return (
        <>
          <ellipse cx="10" cy="5.5" rx="5.5" ry="2.1" {...s} />
          <path d="M4.5 5.5v9c0 1.2 2.5 2.1 5.5 2.1s5.5-.9 5.5-2.1v-9" {...s} />
          <path d="M4.5 10c0 1.2 2.5 2.1 5.5 2.1s5.5-.9 5.5-2.1" {...s} />
        </>
      );
    case "cache-cluster":
      return (
        <>
          <path d="M10 3.5L16 6.8 10 10 4 6.8 10 3.5z" {...s} />
          <path d="M4 10.5L10 13.8l6-3.3M4 13.8L10 17l6-3.2" {...s} />
        </>
      );
    case "queue":
      return (
        <>
          <rect x="3.2" y="5.5" width="3.3" height="9" rx="0.8" {...s} />
          <rect x="8.3" y="5.5" width="3.3" height="9" rx="0.8" {...s} />
          <rect x="13.5" y="5.5" width="3.3" height="9" rx="0.8" {...s} />
        </>
      );
    case "topic":
      return (
        <>
          <circle cx="5.5" cy="10" r="2" {...s} />
          <path d="M9.5 6.8a4.5 4.5 0 0 1 0 6.4M12.5 4.2a8 8 0 0 1 0 11.6" {...s} />
        </>
      );
    case "state-machine":
      return (
        <>
          <rect x="7.2" y="3" width="5.6" height="3.6" rx="0.8" {...s} />
          <rect x="3" y="13.2" width="5.6" height="3.6" rx="0.8" {...s} />
          <rect x="11.4" y="13.2" width="5.6" height="3.6" rx="0.8" {...s} />
          <path d="M10 6.6v3.4M5.8 13.2V10h8.4v3.2" {...s} />
        </>
      );
    case "stream":
      return (
        <>
          <path d="M3 7.5c2.2-2.2 4.5-2.2 6.8 0s4.6 2.2 7.2 0" {...s} />
          <path d="M3 12.5c2.2-2.2 4.5-2.2 6.8 0s4.6 2.2 7.2 0" {...s} />
        </>
      );
    case "repository":
    case "cluster":
    case "service":
    case "task":
    case "nodegroup":
      return (
        <>
          <path d="M10 3l6 3.5v7L10 17l-6-3.5v-7L10 3z" {...s} />
          <path d="M10 10l6-3.5M10 10L4 6.5M10 10v7" {...s} />
        </>
      );
    case "account":
    case "ou":
      return (
        <>
          <rect x="7.5" y="3" width="5" height="4" rx="0.8" {...s} />
          <rect x="3" y="13" width="4.5" height="4" rx="0.8" {...s} />
          <rect x="12.5" y="13" width="4.5" height="4" rx="0.8" {...s} />
          <path d="M10 7v3M5.2 13v-3h9.6v3" {...s} />
        </>
      );
    case "parameter":
      return (
        <>
          <rect x="3.5" y="4" width="13" height="12" rx="1.4" {...s} />
          <path d="M6.5 8.5l2 1.5-2 1.5M10 11.5h3.5" {...s} />
        </>
      );
    case "secret":
      return (
        <>
          <rect x="4.5" y="9" width="11" height="7" rx="1.4" {...s} />
          <path d="M7 9V6.8a3 3 0 0 1 6 0V9" {...s} />
        </>
      );
    case "log-group":
      return (
        <>
          <path d="M4 5.5h12M4 10h12M4 14.5h8" {...s} />
        </>
      );
    case "metric":
    case "trail":
      return (
        <>
          <path d="M3.5 15.5h13" {...s} />
          <path d="M5 12l3-3.5 2.5 2L15 5.5" {...s} />
        </>
      );
    case "alarm":
      return (
        <>
          <circle cx="10" cy="10.5" r="5.5" {...s} />
          <path d="M10 7.5v3l2 1.5M4.5 4.5l2-1.5M15.5 4.5l-2-1.5" {...s} />
        </>
      );
    case "dashboard":
      return (
        <>
          <rect x="3" y="3.5" width="6" height="6" rx="1" {...s} />
          <rect x="11" y="3.5" width="6" height="4" rx="1" {...s} />
          <rect x="11" y="9.5" width="6" height="7" rx="1" {...s} />
          <rect x="3" y="11.5" width="6" height="5" rx="1" {...s} />
        </>
      );
    case "config-rule":
      return (
        <>
          <rect x="3.5" y="3.5" width="13" height="13" rx="2" {...s} />
          <path d="M6.8 10.2l2.1 2.1 4.3-4.6" {...s} />
        </>
      );
    case "detector":
    case "finding":
      return (
        <>
          <path d="M10 3l6.5 2.8v4.6c0 3.7-2.6 6.2-6.5 7.4-3.9-1.2-6.5-3.7-6.5-7.4V5.8L10 3z" {...s} />
          <path d="M10 7.5v3.5M10 13.5h.01" {...s} />
        </>
      );
    case "trace":
    case "xray-group":
      return (
        <>
          <circle cx="5" cy="10" r="2" {...s} />
          <circle cx="15" cy="5.5" r="2" {...s} />
          <circle cx="15" cy="14.5" r="2" {...s} />
          <path d="M7 9.2l6-2.8M7 10.8l6 2.8" {...s} />
        </>
      );
    case "hosted-zone":
      return (
        <>
          <circle cx="10" cy="10" r="6.5" {...s} />
          <ellipse cx="10" cy="10" rx="3" ry="6.5" {...s} />
          <path d="M3.8 10h12.4M5 6.8h10M5 13.2h10" {...s} strokeWidth={1.2} />
        </>
      );
    case "dns-record":
      return (
        <>
          <rect x="3" y="4.5" width="14" height="11" rx="1.5" {...s} />
          <path d="M6 8h8M6 11.5h5" {...s} />
        </>
      );
    case "health-check":
      return (
        <>
          <path d="M2.8 10.5h3.2l1.8-4.5 2.6 8.5 2.1-5.2 1.2 1.2h3.5" {...s} />
        </>
      );
    case "certificate":
      return (
        <>
          <rect x="3.5" y="3.5" width="13" height="9.5" rx="1.5" {...s} />
          <path d="M6.5 7h7M6.5 9.8h4" {...s} />
          <circle cx="13.5" cy="13.5" r="2.2" {...s} />
          <path d="M12.3 15.5L11.5 18l2-1 2 1-.8-2.5" {...s} strokeWidth={1.3} />
        </>
      );
    case "web-acl":
      return (
        <>
          <path d="M10 2.5l6.5 2.8v4.5c0 3.7-2.6 6.2-6.5 7.4-3.9-1.2-6.5-3.7-6.5-7.4V5.3L10 2.5z" {...s} />
          <path d="M7.5 8h5M7.5 11h5" {...s} />
        </>
      );
    case "ip-set":
      return (
        <>
          <rect x="3" y="4" width="14" height="4.8" rx="1" {...s} />
          <rect x="3" y="11.2" width="14" height="4.8" rx="1" {...s} />
          <circle cx="6" cy="6.4" r="0.9" fill={stroke} />
          <circle cx="6" cy="13.6" r="0.9" fill={stroke} />
        </>
      );
    case "launch-template":
      return (
        <>
          <rect x="3.5" y="3.5" width="10.5" height="10.5" rx="1.4" {...s} />
          <path d="M6.5 16.5H15a1.5 1.5 0 0 0 1.5-1.5V6.5" {...s} />
          <path d="M6.5 7.5h4.5M6.5 10.5h3" {...s} />
        </>
      );
    case "asg":
      return (
        <>
          <rect x="3.5" y="6.5" width="5" height="7" rx="1" {...s} />
          <rect x="11.5" y="6.5" width="5" height="7" rx="1" {...s} />
          <path d="M8.5 10h3M10 3.5l2 2M10 3.5l-2 2M10 16.5l2-2M10 16.5l-2-2" {...s} />
        </>
      );
    case "tgw":
      return (
        <>
          <circle cx="10" cy="10" r="2.6" {...s} />
          <path d="M10 3.2v4.2M10 12.6v4.2M3.2 10h4.2M12.6 10h4.2M5.2 5.2l3 3M11.8 11.8l3 3M14.8 5.2l-3 3M8.2 11.8l-3 3" {...s} />
        </>
      );
    case "tgw-attachment":
      return (
        <>
          <circle cx="5.5" cy="10" r="2.4" {...s} />
          <rect x="12" y="7" width="5" height="6" rx="1" {...s} />
          <path d="M7.9 10H12" {...s} strokeWidth={2} />
        </>
      );
    case "tgw-rtb":
      return (
        <>
          <rect x="3" y="3.5" width="14" height="13" rx="1.5" {...s} />
          <path d="M3 7.8h14M8.5 7.8v8.7M10.5 11h4M10.5 13.8h3" {...s} />
        </>
      );
    case "glue-database":
      return (
        <>
          <ellipse cx="10" cy="5.5" rx="5.8" ry="2.2" {...s} />
          <path d="M4.2 5.5v9c0 1.2 2.6 2.2 5.8 2.2s5.8-1 5.8-2.2v-9M4.2 10c0 1.2 2.6 2.2 5.8 2.2s5.8-1 5.8-2.2" {...s} />
        </>
      );
    case "glue-table":
      return (
        <>
          <rect x="3" y="3.5" width="14" height="13" rx="1.5" {...s} />
          <path d="M3 7.5h14M3 12h14M8 7.5v9" {...s} />
        </>
      );
    case "glue-crawler":
    case "glue-job":
      return (
        <>
          <path d="M4 10h8M10 6l4 4-4 4" {...s} />
          <circle cx="15.5" cy="10" r="1.8" {...s} />
        </>
      );
    case "athena-workgroup":
      return (
        <>
          <rect x="3.5" y="4" width="13" height="12" rx="1.5" {...s} />
          <path d="M6.5 8h7M6.5 11.5h4.5" {...s} />
        </>
      );
    case "athena-query":
      return (
        <>
          <circle cx="9" cy="9" r="5" {...s} />
          <path d="M12.8 12.8l4 4" {...s} />
        </>
      );
    case "opensearch-domain":
      return (
        <>
          <circle cx="9" cy="9" r="4.8" {...s} />
          <path d="M12.6 12.6l3.9 3.9M7 9h4M9 7v4" {...s} />
        </>
      );
    case "git-repo":
      return (
        <>
          <path d="M5 4v12a1 1 0 0 0 1 1h9V4H5z" {...s} />
          <path d="M5 13h10M8 7h4" {...s} />
        </>
      );
    case "git-branch":
      return (
        <>
          <circle cx="6" cy="5.5" r="1.7" {...s} />
          <circle cx="6" cy="14.5" r="1.7" {...s} />
          <circle cx="14" cy="7.5" r="1.7" {...s} />
          <path d="M6 7.2v5.6M6 12.5c0-2 8-1.5 8-3.3" {...s} />
        </>
      );
    case "build-project":
      return (
        <>
          <path d="M10 3l6.5 3.5v7L10 17l-6.5-3.5v-7L10 3z" {...s} />
          <path d="M7.5 10l2 2 3.5-4" {...s} />
        </>
      );
    case "pipeline":
      return (
        <>
          <circle cx="4.5" cy="10" r="1.8" {...s} />
          <circle cx="10" cy="10" r="1.8" {...s} />
          <circle cx="15.5" cy="10" r="1.8" {...s} />
          <path d="M6.3 10h1.9M11.8 10h1.9" {...s} />
        </>
      );
    case "backup-vault":
      return (
        <>
          <rect x="3.5" y="4" width="13" height="12" rx="2" {...s} />
          <circle cx="10" cy="10" r="2.6" {...s} />
          <path d="M10 7.4V6M10 14v-1.4" {...s} />
        </>
      );
    case "backup-plan":
    case "backup-job":
      return (
        <>
          <path d="M10 3.8a6.2 6.2 0 1 0 5.4 3.2" {...s} />
          <path d="M15.6 3.8v3.4h-3.4M10 7v3.2l2.2 1.4" {...s} />
        </>
      );
    case "file-system":
      return (
        <>
          <path d="M3 6.5a1.5 1.5 0 0 1 1.5-1.5h4l1.5 2h5.5A1.5 1.5 0 0 1 17 8.5v6a1.5 1.5 0 0 1-1.5 1.5h-11A1.5 1.5 0 0 1 3 14.5v-8z" {...s} />
        </>
      );
    case "mount-target":
      return (
        <>
          <circle cx="10" cy="10" r="3.2" {...s} />
          <path d="M3.5 10h3.3M13.2 10h3.3M10 3.5v3.3M10 13.2v3.3" {...s} />
        </>
      );
    case "access-point":
      return (
        <>
          <rect x="4" y="6" width="6" height="8" rx="1" {...s} />
          <path d="M10 10h6M13.5 7.5L16 10l-2.5 2.5" {...s} />
        </>
      );
    case "cfn-stack":
      return (
        <>
          <path d="M10 3.5L3.5 7 10 10.5 16.5 7 10 3.5z" {...s} />
          <path d="M3.5 10.5L10 14l6.5-3.5M3.5 13.8L10 17.3l6.5-3.5" {...s} />
        </>
      );
    case "cfn-changeset":
      return (
        <>
          <rect x="3.5" y="3.5" width="13" height="13" rx="1.5" {...s} />
          <path d="M7 8h6M10 5.5v5M7 13h6" {...s} />
        </>
      );
    default:
      return <rect x="4" y="4" width="12" height="12" rx="2" {...s} />;
  }
}

export interface ResourceIconProps {
  type: ResourceIconType;
  size?: number;
  color?: string;
}

export function ResourceIcon({ type, size = 18, color }: ResourceIconProps) {
  const officialRaw = AWS_OFFICIAL_RESOURCE_SVGS[type];
  if (officialRaw) {
    const { viewBox, innerHtml } = parseSanitizedSvg(officialRaw);
    return (
      <svg
        width={size}
        height={size}
        viewBox={viewBox}
        className="aws-res-icon"
        aria-hidden="true"
        style={{ flexShrink: 0, display: "inline-block", verticalAlign: "middle" }}
        dangerouslySetInnerHTML={{ __html: innerHtml }}
      />
    );
  }
  const stroke = color || RES_COLORS[type] || "#5F6B7A";
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 20 20"
      className="aws-res-icon"
      aria-hidden="true"
      style={{ flexShrink: 0, display: "inline-block", verticalAlign: "middle" }}
    >
      {renderResourceGlyph(type, stroke)}
    </svg>
  );
}

/* Crisp SVG icons for top navigation chrome (replaces Unicode/emoji symbols). */

export function SearchSvg({ size = 15 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" aria-hidden="true">
      <circle cx="8.8" cy="8.8" r="5.5" />
      <path d="M13 13l4.2 4.2" />
    </svg>
  );
}

export function TerminalSvg({ size = 16 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <rect x="2.5" y="3.5" width="15" height="13" rx="2" />
      <path d="M6 8l3 2.5L6 13M10.5 13H14" />
    </svg>
  );
}

export function BellSvg({ size = 16 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M15 8a5 5 0 0 0-10 0c0 4.8-2 6.2-2 6.2h14s-2-1.4-2-6.2z" />
      <path d="M8.5 16.5a1.8 1.8 0 0 0 3 0" />
    </svg>
  );
}

export function SettingsSvg({ size = 16 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <circle cx="10" cy="10" r="2.7" />
      <path d="M10 2.5v2M10 15.5v2M2.5 10h2M15.5 10h2M4.7 4.7l1.4 1.4M13.9 13.9l1.4 1.4M15.3 4.7l-1.4 1.4M6.1 13.9l-1.4 1.4" />
    </svg>
  );
}

export function StarSvg({ filled = false, size = 14 }: { filled?: boolean; size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 20 20" fill={filled ? "#FF9900" : "none"} stroke={filled ? "#FF9900" : "currentColor"} strokeWidth="1.7" strokeLinejoin="round" aria-hidden="true">
      <path d="M10 2.8l2.2 4.5 5 .7-3.6 3.5.9 5-4.5-2.4-4.5 2.4.9-5L2.8 8l5-.7L10 2.8z" />
    </svg>
  );
}

export function GlobeSvg({ size = 14 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth="1.6" aria-hidden="true">
      <circle cx="10" cy="10" r="7" />
      <ellipse cx="10" cy="10" rx="3" ry="7" />
      <path d="M3.2 10h13.6" />
    </svg>
  );
}

export function ChevronDownSvg({ size = 12 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M4 6l4 4 4-4" />
    </svg>
  );
}

export function HelpSvg({ size = 16 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <circle cx="10" cy="10" r="7.5" />
      <path d="M7.6 7.8a2.5 2.5 0 0 1 4.8.8c0 1.6-2.4 2-2.4 3.4" />
      <circle cx="10" cy="14.7" r="0.6" fill="currentColor" stroke="none" />
    </svg>
  );
}

export function ActivitySvg({ size = 16 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M2 10h3.2l2.1-5.5 3.6 11 2.2-5.5H18" />
    </svg>
  );
}
