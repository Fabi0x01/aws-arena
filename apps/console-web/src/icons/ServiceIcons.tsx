import type { ReactNode } from "react";
import { AWS_OFFICIAL_SERVICE_SVGS, parseSanitizedSvg } from "./awsOfficialRegistry";

export type ServiceIconSize = "xs" | "sm" | "md" | "lg";

const SIZE_PX: Record<ServiceIconSize, number> = {
  xs: 18,
  sm: 22,
  md: 28,
  lg: 36,
};

const SERVICE_COLORS: Record<string, string> = {
  // Compute & Containers
  ec2: "#ED7100",
  lambda: "#ED7100",
  autoscaling: "#ED7100",
  ecr: "#ED7100",
  ecs: "#ED7100",
  eks: "#ED7100",
  // Storage
  s3: "#3F8624",
  efs: "#3F8624",
  ebs: "#3F8624",
  backup: "#3F8624",
  // Database
  dynamodb: "#3B48CC",
  rds: "#3B48CC",
  elasticache: "#3B48CC",
  // Networking & Content Delivery
  vpc: "#8C4FFF",
  vpce: "#8C4FFF",
  elbv2: "#8C4FFF",
  apigateway: "#8C4FFF",
  cloudfront: "#8C4FFF",
  route53: "#8C4FFF",
  transitgateway: "#8C4FFF",
  // Security, Identity & Compliance
  iam: "#DD344C",
  sts: "#DD344C",
  kms: "#DD344C",
  secretsmanager: "#DD344C",
  cognito: "#DD344C",
  acm: "#DD344C",
  wafv2: "#DD344C",
  guardduty: "#DD344C",
  // Application Integration & Management
  sqs: "#E7157B",
  sns: "#E7157B",
  eventbridge: "#E7157B",
  stepfunctions: "#E7157B",
  scheduler: "#E7157B",
  organizations: "#E7157B",
  controltower: "#E7157B",
  ssm: "#E7157B",
  cloudwatch: "#E7157B",
  cloudtrail: "#E7157B",
  config: "#E7157B",
  xray: "#E7157B",
  cloudformation: "#E7157B",
  // Analytics & DevOps
  kinesis: "#8C4FFF",
  firehose: "#8C4FFF",
  glue: "#8C4FFF",
  athena: "#8C4FFF",
  opensearch: "#8C4FFF",
  codecommit: "#3B48CC",
  codebuild: "#3B48CC",
  codepipeline: "#3B48CC",
  // M20 services
  appsync: "#E7157B",
  ses: "#DD344C",
  msk: "#8C4FFF",
  mq: "#E7157B",
  codedeploy: "#3B48CC",
  batch: "#ED7100",
  redshift: "#8C4FFF",
  appconfig: "#E7157B",
  sso: "#DD344C",
  billing: "#3F8624",
  "resource-groups": "#E7157B",
  ram: "#DD344C",
  securityhub: "#DD344C",
  cloudmap: "#8C4FFF",
  accessanalyzer: "#DD344C",
  networkfirewall: "#8C4FFF",
  acmpca: "#DD344C",
  dms: "#3B48CC",
  // Floci expansion packs 1-3
  bedrock: "#01A88D",
  iot: "#3F8624",
  codeartifact: "#C925D1",
  verifiedpermissions: "#DD344C",
  lakeformation: "#8C4FFF",
  globalaccelerator: "#8C4FFF",
  datasync: "#01A88D",
  transfer: "#01A88D",
  servicecatalog: "#E7157B",
  elasticbeanstalk: "#ED7100",
  cloudhsmv2: "#DD344C",
  docdb: "#3B48CC",
  memorydb: "#3B48CC",
  "application-autoscaling": "#ED7100",
  neptune: "#3B48CC",
  swf: "#E7157B",
  kinesisanalyticsv2: "#8C4FFF",
  account: "#DD344C",
};

function renderGlyph(id: string): ReactNode {
  const s = { stroke: "#FFFFFF", strokeWidth: 1.75, strokeLinecap: "round" as const, strokeLinejoin: "round" as const, fill: "none" };
  switch (id) {
    case "ec2":
    case "autoscaling":
      return (
        <>
          <rect x="8" y="8" width="8" height="8" rx="1" {...s} />
          <path d="M10 4.5v3M14 4.5v3M10 16.5v3M14 16.5v3M4.5 10h3M4.5 14h3M16.5 10h3M16.5 14h3" {...s} />
        </>
      );
    case "lambda":
      return (
        <>
          <path d="M6.5 18.5L11.5 9.5M9 5.5h2.2l5.3 13h1.8" {...s} strokeWidth={2} />
        </>
      );
    case "ecr":
      return (
        <>
          <path d="M12 4.5l7 4v7l-7 4-7-4v-7l7-4z" {...s} />
          <path d="M12 12l7-3.5M12 12L5 8.5M12 12v7.5" {...s} />
          <circle cx="12" cy="12" r="1.4" fill="#FFFFFF" />
        </>
      );
    case "ecs":
      return (
        <>
          <rect x="4.5" y="5" width="6.5" height="6.5" rx="1" {...s} />
          <rect x="13" y="5" width="6.5" height="6.5" rx="1" {...s} />
          <rect x="8.75" y="13" width="6.5" height="6.5" rx="1" {...s} />
        </>
      );
    case "eks":
      return (
        <>
          <path d="M12 4l6.9 4v8L12 20l-6.9-4V8L12 4z" {...s} />
          <circle cx="12" cy="12" r="2.6" {...s} />
          <path d="M12 4v5.4M12 14.6V20M5.1 8l4.6 2.7M14.3 13.3l4.6 2.7M18.9 8l-4.6 2.7M9.7 13.3L5.1 16" {...s} strokeWidth={1.3} />
        </>
      );
    case "s3":
      return (
        <>
          <ellipse cx="12" cy="7" rx="6.5" ry="2.6" {...s} />
          <path d="M5.5 7l1.3 10.2c.2 1.4 2.4 2.5 5.2 2.5s5-1.1 5.2-2.5L18.5 7" {...s} />
          <path d="M8.5 11.2c1 .5 2.2.8 3.5.8s2.5-.3 3.5-.8" {...s} strokeWidth={1.4} />
        </>
      );
    case "efs":
    case "ebs":
      return (
        <>
          <rect x="5" y="6" width="14" height="5" rx="1.2" {...s} />
          <rect x="5" y="13" width="14" height="5" rx="1.2" {...s} />
          <circle cx="8" cy="8.5" r="0.9" fill="#FFFFFF" />
          <circle cx="8" cy="15.5" r="0.9" fill="#FFFFFF" />
        </>
      );
    case "backup":
      return (
        <>
          <path d="M12 4.5a7.5 7.5 0 1 0 6.5 3.7" {...s} />
          <path d="M18.5 4.5v4h-4" {...s} />
          <rect x="9.5" y="10" width="5" height="4.5" rx="0.8" {...s} />
        </>
      );
    case "dynamodb":
      return (
        <>
          <path d="M13.5 4.5L7 13h5l-1.5 6.5L17 11h-5l1.5-6.5z" {...s} />
        </>
      );
    case "rds":
      return (
        <>
          <ellipse cx="12" cy="6.8" rx="6.2" ry="2.3" {...s} />
          <path d="M5.8 6.8v10.4c0 1.3 2.8 2.3 6.2 2.3s6.2-1 6.2-2.3V6.8" {...s} />
          <path d="M5.8 11.8c0 1.3 2.8 2.3 6.2 2.3s6.2-1 6.2-2.3" {...s} />
        </>
      );
    case "elasticache":
      return (
        <>
          <path d="M12 4.8l6.5 3.5-6.5 3.5-6.5-3.5L12 4.8z" {...s} />
          <path d="M5.5 12l6.5 3.5 6.5-3.5M5.5 15.6L12 19.1l6.5-3.5" {...s} />
        </>
      );
    case "vpc":
    case "vpce":
      return (
        <>
          <path d="M7.5 16.5h9a3.5 3.5 0 0 0 .6-6.95A4.8 4.8 0 0 0 7.7 8.4a3.2 3.2 0 0 0-.2 8.1z" {...s} />
          <rect x="9.5" y="11" width="5" height="3.6" rx="0.6" {...s} strokeWidth={1.4} />
        </>
      );
    case "elbv2":
      return (
        <>
          <circle cx="6.2" cy="12" r="2.2" {...s} />
          <circle cx="17.8" cy="6.8" r="1.9" {...s} />
          <circle cx="17.8" cy="12" r="1.9" {...s} />
          <circle cx="17.8" cy="17.2" r="1.9" {...s} />
          <path d="M8.4 12h7.4M8.3 11l7.6-3.7M8.3 13l7.6 3.7" {...s} strokeWidth={1.5} />
        </>
      );
    case "apigateway":
      return (
        <>
          <path d="M5 12h14M14 7.5l5 4.5-5 4.5" {...s} />
          <path d="M7 6v12" {...s} />
        </>
      );
    case "cloudfront":
    case "route53":
      return (
        <>
          <circle cx="12" cy="12" r="7.2" {...s} />
          <ellipse cx="12" cy="12" rx="3.2" ry="7.2" {...s} strokeWidth={1.3} />
          <path d="M5 9.8h14M5 14.2h14" {...s} strokeWidth={1.3} />
        </>
      );
    case "transitgateway":
      return (
        <>
          <circle cx="12" cy="12" r="2.8" {...s} />
          <path d="M12 4.5v4.7M12 14.8v4.7M4.5 12h4.7M14.8 12h4.7M6.7 6.7l3.2 3.2M14.1 14.1l3.2 3.2" {...s} strokeWidth={1.5} />
        </>
      );
    case "iam":
    case "sts":
      return (
        <>
          <path d="M12 4.5l6.5 2.7v4.7c0 3.7-2.7 6.7-6.5 7.9-3.8-1.2-6.5-4.2-6.5-7.9V7.2L12 4.5z" {...s} />
          <circle cx="12" cy="10.2" r="1.8" {...s} strokeWidth={1.4} />
          <path d="M9.1 15.2c.6-1.5 1.7-2.2 2.9-2.2s2.3.7 2.9 2.2" {...s} strokeWidth={1.4} />
        </>
      );
    case "kms":
      return (
        <>
          <circle cx="9.2" cy="12" r="3.4" {...s} />
          <path d="M12.6 12H19M16.5 12v2.6M18.8 12v1.8" {...s} />
        </>
      );
    case "secretsmanager":
      return (
        <>
          <rect x="6" y="10.5" width="12" height="8" rx="1.6" {...s} />
          <path d="M8.8 10.5V8.2a3.2 3.2 0 0 1 6.4 0v2.3" {...s} />
          <circle cx="12" cy="14.5" r="1.1" fill="#FFFFFF" />
        </>
      );
    case "cognito":
      return (
        <>
          <circle cx="12" cy="8.5" r="2.7" {...s} />
          <path d="M6.8 18c.6-3 2.5-4.8 5.2-4.8s4.6 1.8 5.2 4.8" {...s} />
          <circle cx="17.5" cy="9" r="1.6" {...s} strokeWidth={1.3} />
        </>
      );
    case "acm":
    case "wafv2":
    case "guardduty":
      return (
        <>
          <path d="M12 4.5l6.5 2.7v4.7c0 3.7-2.7 6.7-6.5 7.9-3.8-1.2-6.5-4.2-6.5-7.9V7.2L12 4.5z" {...s} />
          <path d="M9.2 12l2 2 3.8-3.8" {...s} />
        </>
      );
    case "sqs":
      return (
        <>
          <rect x="4.5" y="7" width="4" height="10" rx="0.9" {...s} />
          <rect x="10" y="7" width="4" height="10" rx="0.9" {...s} />
          <rect x="15.5" y="7" width="4" height="10" rx="0.9" {...s} />
        </>
      );
    case "sns":
      return (
        <>
          <circle cx="7" cy="12" r="2.2" {...s} />
          <path d="M11.2 8.2a5.4 5.4 0 0 1 0 7.6M14.2 5.4a9.2 9.2 0 0 1 0 13.2" {...s} />
        </>
      );
    case "eventbridge":
    case "scheduler":
      return (
        <>
          <circle cx="6.2" cy="12" r="1.8" fill="#FFFFFF" />
          <circle cx="12" cy="6.2" r="1.8" fill="#FFFFFF" />
          <circle cx="17.8" cy="12" r="1.8" fill="#FFFFFF" />
          <circle cx="12" cy="17.8" r="1.8" fill="#FFFFFF" />
          <path d="M8 12h8M12 8v8" {...s} strokeWidth={1.4} />
        </>
      );
    case "stepfunctions":
      return (
        <>
          <rect x="9" y="4.5" width="6" height="4" rx="1" {...s} />
          <rect x="4.5" y="15.5" width="6" height="4" rx="1" {...s} />
          <rect x="13.5" y="15.5" width="6" height="4" rx="1" {...s} />
          <path d="M12 8.5v3.5M7.5 15.5v-3.5h9v3.5" {...s} strokeWidth={1.5} />
        </>
      );
    case "kinesis":
    case "firehose":
      return (
        <>
          <path d="M4.5 9c2.5-2.5 5-2.5 7.5 0s5 2.5 7.5 0" {...s} />
          <path d="M4.5 13c2.5-2.5 5-2.5 7.5 0s5 2.5 7.5 0" {...s} />
          <path d="M4.5 17c2.5-2.5 5-2.5 7.5 0s5 2.5 7.5 0" {...s} />
        </>
      );
    case "organizations":
      return (
        <>
          <rect x="9.5" y="4.5" width="5" height="4.2" rx="0.8" {...s} />
          <rect x="4.5" y="15.3" width="4.4" height="4.2" rx="0.8" {...s} />
          <rect x="9.8" y="15.3" width="4.4" height="4.2" rx="0.8" {...s} />
          <rect x="15.1" y="15.3" width="4.4" height="4.2" rx="0.8" {...s} />
          <path d="M12 8.7v3.4M6.7 15.3v-3.2h10.6v3.2M12 12.1v3.2" {...s} strokeWidth={1.4} />
        </>
      );
    case "controltower":
      return (
        <>
          <path d="M7.5 8.5h9l-1 4h-7l-1-4zM6 8.5l6-4 6 4M9.5 12.5L8 19.5M14.5 12.5l1.5 7M7.5 19.5h9" {...s} />
        </>
      );
    case "ssm":
      return (
        <>
          <rect x="4.8" y="5.8" width="14.4" height="12.4" rx="1.8" {...s} />
          <path d="M8 10l2.5 2L8 14M12 14h4" {...s} />
        </>
      );
    case "cloudwatch":
      return (
        <>
          <path d="M5 17.5h14" {...s} />
          <path d="M6.5 14l3.5-4 3 2.5 4.5-6" {...s} />
          <circle cx="17.5" cy="6.5" r="1.2" fill="#FFFFFF" />
        </>
      );
    case "cloudtrail":
    case "config":
    case "xray":
      return (
        <>
          <path d="M6 17.5V9.5M10 17.5V6.5M14 17.5v-5M18 17.5V8" {...s} />
          <circle cx="14" cy="9.5" r="1.5" fill="#FFFFFF" />
        </>
      );
    case "glue":
    case "athena":
    case "opensearch":
      return (
        <>
          <circle cx="10.8" cy="10.8" r="4.8" {...s} />
          <path d="M14.4 14.4L19 19" {...s} strokeWidth={2} />
        </>
      );
    case "codecommit":
    case "codebuild":
    case "codepipeline":
    case "cloudformation":
      return (
        <>
          <path d="M9.5 8.5L5.5 12l4 3.5M14.5 8.5l4 3.5-4 3.5M12.8 7l-1.6 10" {...s} />
        </>
      );
    default:
      return (
        <>
          <path d="M12 4.8l6.8 3.9v6.6L12 19.2l-6.8-3.9V8.7L12 4.8z" {...s} />
          <path d="M12 12l6.8-3.3M12 12L5.2 8.7M12 12v7.2" {...s} strokeWidth={1.4} />
        </>
      );
  }
}

export interface ServiceIconProps {
  id: string;
  size?: ServiceIconSize;
  className?: string;
  label?: string;
}

export function ServiceIcon({ id, size = "md", className, label }: ServiceIconProps) {
  const px = SIZE_PX[size];
  const officialRaw = AWS_OFFICIAL_SERVICE_SVGS[id];
  if (officialRaw) {
    const { viewBox, innerHtml } = parseSanitizedSvg(officialRaw);
    return (
      <svg
        width={px}
        height={px}
        viewBox={viewBox}
        className={`aws-svc-icon ${size}${className ? ` ${className}` : ""}`}
        role={label ? "img" : undefined}
        aria-label={label || undefined}
        aria-hidden={label ? undefined : "true"}
        style={{ flexShrink: 0, display: "inline-block", verticalAlign: "middle" }}
        dangerouslySetInnerHTML={{ __html: innerHtml }}
      />
    );
  }
  const bg = SERVICE_COLORS[id] || "#5F6B7A";
  return (
    <svg
      width={px}
      height={px}
      viewBox="0 0 24 24"
      className={`aws-svc-icon ${size}${className ? ` ${className}` : ""}`}
      role={label ? "img" : undefined}
      aria-label={label || undefined}
      aria-hidden={label ? undefined : "true"}
      style={{ flexShrink: 0, display: "inline-block", verticalAlign: "middle" }}
    >
      <rect width="24" height="24" rx="4" fill={bg} />
      {renderGlyph(id)}
    </svg>
  );
}
