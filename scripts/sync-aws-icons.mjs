#!/usr/bin/env node
/**
 * Sync and sanitize official AWS Architecture Icons (Icon-package_07312026)
 * into apps/console-web/src/icons/aws-official/ and regenerate
 * apps/console-web/src/icons/awsOfficialRegistry.ts.
 *
 * Usage:
 *   node scripts/sync-aws-icons.mjs --zip /path/to/Icon-package_07312026.zip
 *   node scripts/sync-aws-icons.mjs   # downloads official ZIP to a temp dir
 */
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const REPO_ROOT = path.resolve(__dirname, "..");
const ICONS_DIR = path.join(REPO_ROOT, "apps/console-web/src/icons/aws-official");
const REGISTRY_PATH = path.join(
  REPO_ROOT,
  "apps/console-web/src/icons/awsOfficialRegistry.ts",
);

export const AWS_ICON_PACKAGE_URL =
  "https://d1.awsstatic.com/onedam/marketing-channels/website/public/shared/architecture-icon-release/Icon-package_07312026.5846e92413caa21490223536cc97f1269e44fa92.zip";

/**
 * Every ServiceDef.id in SERVICE_CATALOG (44) plus extra service IDs used
 * directly in console pages/ServiceIcons.tsx (ebs, vpce, firehose).
 * Each maps to a unique official Arch_*_32.svg inside Icon-package_07312026.
 */
export const SERVICE_ICON_MAP = {
  ec2: "Architecture-Service-Icons_07312026/Arch_Compute/32/Arch_Amazon-EC2_32.svg",
  lambda: "Architecture-Service-Icons_07312026/Arch_Compute/32/Arch_AWS-Lambda_32.svg",
  autoscaling:
    "Architecture-Service-Icons_07312026/Arch_Compute/32/Arch_Amazon-EC2-Auto-Scaling_32.svg",
  ecr: "Architecture-Service-Icons_07312026/Arch_Containers/32/Arch_Amazon-Elastic-Container-Registry_32.svg",
  ecs: "Architecture-Service-Icons_07312026/Arch_Containers/32/Arch_Amazon-Elastic-Container-Service_32.svg",
  eks: "Architecture-Service-Icons_07312026/Arch_Containers/32/Arch_Amazon-Elastic-Kubernetes-Service_32.svg",
  s3: "Architecture-Service-Icons_07312026/Arch_Storage/32/Arch_Amazon-Simple-Storage-Service_32.svg",
  efs: "Architecture-Service-Icons_07312026/Arch_Storage/32/Arch_Amazon-EFS_32.svg",
  ebs: "Architecture-Service-Icons_07312026/Arch_Storage/32/Arch_Amazon-Elastic-Block-Store_32.svg",
  backup: "Architecture-Service-Icons_07312026/Arch_Storage/32/Arch_AWS-Backup_32.svg",
  dynamodb: "Architecture-Service-Icons_07312026/Arch_Databases/32/Arch_Amazon-DynamoDB_32.svg",
  rds: "Architecture-Service-Icons_07312026/Arch_Databases/32/Arch_Amazon-RDS_32.svg",
  elasticache:
    "Architecture-Service-Icons_07312026/Arch_Databases/32/Arch_Amazon-ElastiCache_32.svg",
  vpc: "Architecture-Service-Icons_07312026/Arch_Networking-Content-Delivery/32/Arch_Amazon-Virtual-Private-Cloud_32.svg",
  vpce: "Architecture-Service-Icons_07312026/Arch_Networking-Content-Delivery/32/Arch_AWS-PrivateLink_32.svg",
  elbv2:
    "Architecture-Service-Icons_07312026/Arch_Networking-Content-Delivery/32/Arch_Elastic-Load-Balancing_32.svg",
  apigateway:
    "Architecture-Service-Icons_07312026/Arch_Networking-Content-Delivery/32/Arch_Amazon-API-Gateway_32.svg",
  cloudfront:
    "Architecture-Service-Icons_07312026/Arch_Networking-Content-Delivery/32/Arch_Amazon-CloudFront_32.svg",
  route53:
    "Architecture-Service-Icons_07312026/Arch_Networking-Content-Delivery/32/Arch_Amazon-Route-53_32.svg",
  transitgateway:
    "Architecture-Service-Icons_07312026/Arch_Networking-Content-Delivery/32/Arch_AWS-Transit-Gateway_32.svg",
  iam: "Architecture-Service-Icons_07312026/Arch_Security-Identity/32/Arch_AWS-Identity-and-Access-Management_32.svg",
  kms: "Architecture-Service-Icons_07312026/Arch_Security-Identity/32/Arch_AWS-Key-Management-Service_32.svg",
  secretsmanager:
    "Architecture-Service-Icons_07312026/Arch_Security-Identity/32/Arch_AWS-Secrets-Manager_32.svg",
  cognito:
    "Architecture-Service-Icons_07312026/Arch_Security-Identity/32/Arch_Amazon-Cognito_32.svg",
  acm: "Architecture-Service-Icons_07312026/Arch_Security-Identity/32/Arch_AWS-Certificate-Manager_32.svg",
  wafv2: "Architecture-Service-Icons_07312026/Arch_Security-Identity/32/Arch_AWS-WAF_32.svg",
  guardduty:
    "Architecture-Service-Icons_07312026/Arch_Security-Identity/32/Arch_Amazon-GuardDuty_32.svg",
  sqs: "Architecture-Service-Icons_07312026/Arch_Application-Integration/32/Arch_Amazon-Simple-Queue-Service_32.svg",
  sns: "Architecture-Service-Icons_07312026/Arch_Application-Integration/32/Arch_Amazon-Simple-Notification-Service_32.svg",
  eventbridge:
    "Architecture-Service-Icons_07312026/Arch_Application-Integration/32/Arch_Amazon-EventBridge_32.svg",
  stepfunctions:
    "Architecture-Service-Icons_07312026/Arch_Application-Integration/32/Arch_AWS-Step-Functions_32.svg",
  kinesis: "Architecture-Service-Icons_07312026/Arch_Analytics/32/Arch_Amazon-Kinesis_32.svg",
  firehose:
    "Architecture-Service-Icons_07312026/Arch_Analytics/32/Arch_Amazon-Data-Firehose_32.svg",
  organizations:
    "Architecture-Service-Icons_07312026/Arch_Management-Tools/32/Arch_AWS-Organizations_32.svg",
  controltower:
    "Architecture-Service-Icons_07312026/Arch_Management-Tools/32/Arch_AWS-Control-Tower_32.svg",
  ssm: "Architecture-Service-Icons_07312026/Arch_Management-Tools/32/Arch_AWS-Systems-Manager_32.svg",
  cloudwatch:
    "Architecture-Service-Icons_07312026/Arch_Management-Tools/32/Arch_Amazon-CloudWatch_32.svg",
  cloudtrail:
    "Architecture-Service-Icons_07312026/Arch_Management-Tools/32/Arch_AWS-CloudTrail_32.svg",
  config: "Architecture-Service-Icons_07312026/Arch_Management-Tools/32/Arch_AWS-Config_32.svg",
  xray: "Architecture-Service-Icons_07312026/Arch_Developer-Tools/32/Arch_AWS-X-Ray_32.svg",
  glue: "Architecture-Service-Icons_07312026/Arch_Analytics/32/Arch_AWS-Glue_32.svg",
  athena: "Architecture-Service-Icons_07312026/Arch_Analytics/32/Arch_Amazon-Athena_32.svg",
  opensearch:
    "Architecture-Service-Icons_07312026/Arch_Analytics/32/Arch_Amazon-OpenSearch-Service_32.svg",
  codecommit:
    "Architecture-Service-Icons_07312026/Arch_Developer-Tools/32/Arch_AWS-CodeCommit_32.svg",
  codebuild:
    "Architecture-Service-Icons_07312026/Arch_Developer-Tools/32/Arch_AWS-CodeBuild_32.svg",
  codepipeline:
    "Architecture-Service-Icons_07312026/Arch_Developer-Tools/32/Arch_AWS-CodePipeline_32.svg",
  cloudformation:
    "Architecture-Service-Icons_07312026/Arch_Management-Tools/32/Arch_AWS-CloudFormation_32.svg",
  appsync:
    "Architecture-Service-Icons_07312026/Arch_Application-Integration/32/Arch_AWS-AppSync_32.svg",
  ses: "Architecture-Service-Icons_07312026/Arch_Business-Applications/32/Arch_Amazon-Simple-Email-Service_32.svg",
  msk: "Architecture-Service-Icons_07312026/Arch_Analytics/32/Arch_Amazon-Managed-Streaming-for-Apache-Kafka_32.svg",
  mq: "Architecture-Service-Icons_07312026/Arch_Application-Integration/32/Arch_Amazon-MQ_32.svg",
  codedeploy:
    "Architecture-Service-Icons_07312026/Arch_Developer-Tools/32/Arch_AWS-CodeDeploy_32.svg",
  batch:
    "Architecture-Service-Icons_07312026/Arch_Compute/32/Arch_AWS-Batch_32.svg",
  redshift:
    "Architecture-Service-Icons_07312026/Arch_Analytics/32/Arch_Amazon-Redshift_32.svg",
  appconfig:
    "Architecture-Service-Icons_07312026/Arch_Management-Tools/32/Arch_AWS-AppConfig_32.svg",
  sso: "Architecture-Service-Icons_07312026/Arch_Security-Identity/32/Arch_AWS-IAM-Identity-Center_32.svg",
  billing:
    "Architecture-Service-Icons_07312026/Arch_Cloud-Financial-Management/32/Arch_AWS-Cost-Explorer_32.svg",
  "resource-groups":
    "Architecture-Service-Icons_07312026/Arch_Management-Tools/32/Arch_AWS-Resource-Explorer_32.svg",
  ram: "Architecture-Service-Icons_07312026/Arch_Security-Identity/32/Arch_AWS-Resource-Access-Manager_32.svg",
  securityhub:
    "Architecture-Service-Icons_07312026/Arch_Security-Identity/32/Arch_AWS-Security-Hub_32.svg",
};

/**
 * Every concrete ResourceIconType in apps/console-web/src/icons/ResourceIcons.tsx (88).
 * Prefers official Res_*_48.svg / Res_*_48_Light.svg; uses Group or Arch_*_32.svg
 * when the 07312026 package has no dedicated Res_* entry.
 */
export const RESOURCE_ICON_MAP = {
  vpc: "Resource-Icons_07312026/Res_Networking-Content-Delivery/Res_Amazon-VPC_Virtual-private-cloud-VPC_48.svg",
  subnet: "Architecture-Group-Icons_07312026/Public-subnet_32.svg",
  "route-table":
    "Resource-Icons_07312026/Res_Networking-Content-Delivery/Res_Amazon-Route-53_Route-Table_48.svg",
  igw: "Resource-Icons_07312026/Res_Networking-Content-Delivery/Res_Amazon-VPC_Internet-Gateway_48.svg",
  nat: "Resource-Icons_07312026/Res_Networking-Content-Delivery/Res_Amazon-VPC_NAT-Gateway_48.svg",
  eip: "Resource-Icons_07312026/Res_Compute/Res_Amazon-EC2_Elastic-IP-Address_48.svg",
  peering:
    "Resource-Icons_07312026/Res_Networking-Content-Delivery/Res_Amazon-VPC_Peering-Connection_48.svg",
  vpce: "Resource-Icons_07312026/Res_Networking-Content-Delivery/Res_Amazon-VPC_Endpoints_48.svg",
  sg: "Resource-Icons_07312026/Res_General-Icons/Res_48_Light/Res_Shield_48_Light.svg",
  nacl: "Resource-Icons_07312026/Res_Networking-Content-Delivery/Res_Amazon-VPC_Network-Access-Control-List_48.svg",
  instance: "Resource-Icons_07312026/Res_Compute/Res_Amazon-EC2_Instance_48.svg",
  volume:
    "Resource-Icons_07312026/Res_Storage/Res_Amazon-Elastic-Block-Store_Volume_48.svg",
  snapshot:
    "Resource-Icons_07312026/Res_Storage/Res_Amazon-Elastic-Block-Store_Snapshot_48.svg",
  bucket:
    "Resource-Icons_07312026/Res_Storage/Res_Amazon-Simple-Storage-Service_Bucket_48.svg",
  object:
    "Resource-Icons_07312026/Res_Storage/Res_Amazon-Simple-Storage-Service_Object_48.svg",
  key: "Resource-Icons_07312026/Res_Security-Identity/Res_AWS-Identity-Access-Management_Data-Encryption-Key_48.svg",
  user: "Resource-Icons_07312026/Res_General-Icons/Res_48_Light/Res_User_48_Light.svg",
  group: "Resource-Icons_07312026/Res_General-Icons/Res_48_Light/Res_Users_48_Light.svg",
  role: "Resource-Icons_07312026/Res_Security-Identity/Res_AWS-Identity-Access-Management_Role_48.svg",
  policy:
    "Resource-Icons_07312026/Res_Security-Identity/Res_AWS-Identity-Access-Management_Permissions_48.svg",
  "instance-profile":
    "Resource-Icons_07312026/Res_Security-Identity/Res_AWS-Identity-Access-Management_IAM-Roles-Anywhere_48.svg",
  function: "Resource-Icons_07312026/Res_Compute/Res_AWS-Lambda_Lambda-Function_48.svg",
  "event-source":
    "Resource-Icons_07312026/Res_Application-Integration/Res_Amazon-EventBridge_Pipes_48.svg",
  alb: "Resource-Icons_07312026/Res_Networking-Content-Delivery/Res_Elastic-Load-Balancing_Application-Load-Balancer_48.svg",
  "target-group":
    "Resource-Icons_07312026/Res_Networking-Content-Delivery/Res_Elastic-Load-Balancing_Network-Load-Balancer_48.svg",
  api: "Resource-Icons_07312026/Res_Networking-Content-Delivery/Res_Amazon-API-Gateway_Endpoint_48.svg",
  distribution:
    "Resource-Icons_07312026/Res_Networking-Content-Delivery/Res_Amazon-CloudFront_Download-Distribution_48.svg",
  "user-pool":
    "Resource-Icons_07312026/Res_General-Icons/Res_48_Light/Res_Authenticated-User_48_Light.svg",
  table: "Resource-Icons_07312026/Res_Databases/Res_Amazon-DynamoDB_Table_48.svg",
  "db-instance":
    "Resource-Icons_07312026/Res_Databases/Res_Amazon-Aurora_Amazon-RDS-Instance_48.svg",
  "cache-cluster":
    "Resource-Icons_07312026/Res_Databases/Res_Amazon-ElastiCache_Cache-Node_48.svg",
  queue:
    "Resource-Icons_07312026/Res_Application-Integration/Res_Amazon-Simple-Queue-Service_Queue_48.svg",
  topic:
    "Resource-Icons_07312026/Res_Application-Integration/Res_Amazon-Simple-Notification-Service_Topic_48.svg",
  "event-bus":
    "Resource-Icons_07312026/Res_Application-Integration/Res_Amazon-EventBridge_Default-Event-Bus_48.svg",
  rule: "Resource-Icons_07312026/Res_Application-Integration/Res_Amazon-EventBridge_Rule_48.svg",
  "state-machine":
    "Architecture-Service-Icons_07312026/Arch_Application-Integration/32/Arch_AWS-Step-Functions_32.svg",
  stream:
    "Resource-Icons_07312026/Res_General-Icons/Res_48_Light/Res_Data-Stream_48_Light.svg",
  repository:
    "Resource-Icons_07312026/Res_Containers/Res_Amazon-Elastic-Container-Registry_Registry_48.svg",
  cluster:
    "Resource-Icons_07312026/Res_Containers/Res_Amazon-Elastic-Container-Service_Container-1_48.svg",
  service:
    "Resource-Icons_07312026/Res_Containers/Res_Amazon-Elastic-Container-Service_Service_48.svg",
  task: "Resource-Icons_07312026/Res_Containers/Res_Amazon-Elastic-Container-Service_Task_48.svg",
  nodegroup:
    "Resource-Icons_07312026/Res_Containers/Res_Amazon-Elastic-Container-Service_Container-2_48.svg",
  account:
    "Resource-Icons_07312026/Res_Management-Governance/Res_AWS-Organizations_Account_48.svg",
  ou: "Resource-Icons_07312026/Res_Management-Governance/Res_AWS-Organizations_Organizational-Unit_48.svg",
  scp: "Resource-Icons_07312026/Res_General-Icons/Res_48_Light/Res_JSON-Script_48_Light.svg",
  guardrail:
    "Resource-Icons_07312026/Res_Management-Governance/Res_AWS-Systems-Manager_Compliance_48.svg",
  parameter:
    "Resource-Icons_07312026/Res_Management-Governance/Res_AWS-Systems-Manager_Parameter-Store_48.svg",
  secret:
    "Resource-Icons_07312026/Res_General-Icons/Res_48_Light/Res_SSL-padlock_48_Light.svg",
  "log-group":
    "Resource-Icons_07312026/Res_Management-Governance/Res_Amazon-CloudWatch_Logs_48.svg",
  metric:
    "Resource-Icons_07312026/Res_General-Icons/Res_48_Light/Res_Metrics_48_Light.svg",
  trail:
    "Resource-Icons_07312026/Res_Management-Governance/Res_AWS-CloudTrail_CloudTrail-Lake_48.svg",
  alarm:
    "Resource-Icons_07312026/Res_Management-Governance/Res_Amazon-CloudWatch_Alarm_48.svg",
  dashboard:
    "Resource-Icons_07312026/Res_General-Icons/Res_48_Light/Res_AWS-Management-Console_48_Light.svg",
  "config-rule":
    "Resource-Icons_07312026/Res_Management-Governance/Res_AWS-Trusted-Advisor_Checklist_48.svg",
  detector:
    "Resource-Icons_07312026/Res_General-Icons/Res_48_Light/Res_Alert_48_Light.svg",
  finding:
    "Resource-Icons_07312026/Res_Security-Identity/Res_AWS-Security-Hub_Finding_48.svg",
  trace:
    "Resource-Icons_07312026/Res_Analytics/Res_Amazon-OpenSearch-Service_Traces_48.svg",
  "xray-group":
    "Resource-Icons_07312026/Res_Analytics/Res_Amazon-OpenSearch-Service_Observability_48.svg",
  "hosted-zone":
    "Resource-Icons_07312026/Res_Networking-Content-Delivery/Res_Amazon-Route-53-Hosted-Zone_48.svg",
  "dns-record":
    "Resource-Icons_07312026/Res_Networking-Content-Delivery/Res_Amazon-Route-53_Resolver_48.svg",
  "health-check":
    "Resource-Icons_07312026/Res_Networking-Content-Delivery/Res_Amazon-Route-53_Readiness-Checks_48.svg",
  certificate:
    "Resource-Icons_07312026/Res_Security-Identity/Res_AWS-Certificate-Manager_Certificate-Authority_48.svg",
  "web-acl":
    "Resource-Icons_07312026/Res_Security-Identity/Res_AWS-WAF_Filtering-Rule_48.svg",
  "ip-set": "Resource-Icons_07312026/Res_Security-Identity/Res_AWS-WAF_Rule_48.svg",
  "launch-template":
    "Resource-Icons_07312026/Res_Compute/Res_Amazon-EC2_Instances_48.svg",
  asg: "Resource-Icons_07312026/Res_Compute/Res_Amazon-EC2_Auto-Scaling_48.svg",
  tgw: "Architecture-Service-Icons_07312026/Arch_Networking-Content-Delivery/32/Arch_AWS-Transit-Gateway_32.svg",
  "tgw-attachment":
    "Resource-Icons_07312026/Res_Networking-Content-Delivery/Res_AWS-Transit-Gateway_Attachment_48.svg",
  "tgw-rtb":
    "Resource-Icons_07312026/Res_Networking-Content-Delivery/Res_AWS-Cloud-WAN_Transit-Gateway-Route-Table-Attachment_48.svg",
  "glue-database":
    "Resource-Icons_07312026/Res_Analytics/Res_AWS-Glue_Data-Catalog_48.svg",
  "glue-table":
    "Resource-Icons_07312026/Res_General-Icons/Res_48_Light/Res_Data-Table_48_Light.svg",
  "glue-crawler": "Resource-Icons_07312026/Res_Analytics/Res_AWS-Glue_Crawler_48.svg",
  "glue-job":
    "Resource-Icons_07312026/Res_Analytics/Res_AWS-Glue_Data-Quality_48.svg",
  "athena-workgroup":
    "Resource-Icons_07312026/Res_Analytics/Res_Amazon-Athena_Data-Source-Connectors_48.svg",
  "athena-query":
    "Resource-Icons_07312026/Res_General-Icons/Res_48_Light/Res_Magnifying-Glass_48_Light.svg",
  "opensearch-domain":
    "Resource-Icons_07312026/Res_Analytics/Res_Amazon-OpenSearch-Service_Cluster-Administrator-Node_48.svg",
  "git-repo":
    "Resource-Icons_07312026/Res_General-Icons/Res_48_Light/Res_Git-Repository_48_Light.svg",
  "git-branch":
    "Resource-Icons_07312026/Res_General-Icons/Res_48_Light/Res_Source-Code_48_Light.svg",
  "build-project":
    "Resource-Icons_07312026/Res_General-Icons/Res_48_Light/Res_Toolkit_48_Light.svg",
  pipeline:
    "Resource-Icons_07312026/Res_General-Icons/Res_48_Light/Res_Gear_48_Light.svg",
  "backup-vault":
    "Resource-Icons_07312026/Res_Storage/Res_AWS-Backup_Backup-Vault_48.svg",
  "backup-plan":
    "Resource-Icons_07312026/Res_Storage/Res_AWS-Backup_Backup-Plan_48.svg",
  "backup-job":
    "Resource-Icons_07312026/Res_Storage/Res_AWS-Backup_Backup-Restore_48.svg",
  "file-system":
    "Resource-Icons_07312026/Res_Storage/Res_Amazon-Elastic-File-System_File-System_48.svg",
  "mount-target":
    "Resource-Icons_07312026/Res_Storage/Res_Amazon-Elastic-File-System_EFS-Standard_48.svg",
  "access-point":
    "Resource-Icons_07312026/Res_Storage/Res_Amazon-Simple-Storage-Service_General-Access-Points_48.svg",
  "cfn-stack":
    "Resource-Icons_07312026/Res_Management-Governance/Res_AWS-CloudFormation_Stack_48.svg",
  "cfn-changeset":
    "Resource-Icons_07312026/Res_Management-Governance/Res_AWS-CloudFormation_Change-Set_48.svg",
  "reachability-analyzer":
    "Resource-Icons_07312026/Res_Networking-Content-Delivery/Res_Amazon-VPC_Reachability-Analyzer_48.svg",
  "mq-broker":
    "Resource-Icons_07312026/Res_Application-Integration/Res_Amazon-MQ_Broker_48.svg",
  "redshift-cluster":
    "Resource-Icons_07312026/Res_Analytics/Res_Amazon-Redshift_RA3_48.svg",
};

const ALLOWED_TAGS = new Map([
  ["svg", "svg"],
  ["g", "g"],
  ["path", "path"],
  ["rect", "rect"],
  ["circle", "circle"],
  ["ellipse", "ellipse"],
  ["polygon", "polygon"],
  ["polyline", "polyline"],
  ["line", "line"],
  ["defs", "defs"],
  ["clippath", "clipPath"],
  ["lineargradient", "linearGradient"],
  ["radialgradient", "radialGradient"],
  ["stop", "stop"],
]);

const ALLOWED_ATTRS = new Map([
  ["id", "id"],
  ["viewbox", "viewBox"],
  ["width", "width"],
  ["height", "height"],
  ["version", "version"],
  ["xmlns", "xmlns"],
  ["x", "x"],
  ["y", "y"],
  ["x1", "x1"],
  ["y1", "y1"],
  ["x2", "x2"],
  ["y2", "y2"],
  ["cx", "cx"],
  ["cy", "cy"],
  ["r", "r"],
  ["rx", "rx"],
  ["ry", "ry"],
  ["d", "d"],
  ["points", "points"],
  ["fill", "fill"],
  ["fill-opacity", "fill-opacity"],
  ["fill-rule", "fill-rule"],
  ["stroke", "stroke"],
  ["stroke-opacity", "stroke-opacity"],
  ["stroke-width", "stroke-width"],
  ["stroke-linecap", "stroke-linecap"],
  ["stroke-linejoin", "stroke-linejoin"],
  ["stroke-dasharray", "stroke-dasharray"],
  ["stroke-dashoffset", "stroke-dashoffset"],
  ["stroke-miterlimit", "stroke-miterlimit"],
  ["opacity", "opacity"],
  ["clip-rule", "clip-rule"],
  ["clip-path", "clip-path"],
  ["transform", "transform"],
  ["offset", "offset"],
  ["stop-color", "stop-color"],
  ["stop-opacity", "stop-opacity"],
  ["gradientunits", "gradientUnits"],
  ["gradienttransform", "gradientTransform"],
  ["spreadmethod", "spreadMethod"],
  ["fx", "fx"],
  ["fy", "fy"],
]);

const LIGHT_BG_DARK_FILL_RE = /^#(?:232f3d|232f3e|242f3e)$/i;
const UNSAFE_VALUE_RE = /(?:javascript:|vbscript:|data:|expression\s*\(|https?:|\/\/)/i;
const SAFE_LOCAL_URL_RE = /^url\(#([a-zA-Z0-9_.:/-]+)\)$/;

function escapeXmlAttr(val) {
  return val
    .replace(/&/g, "&amp;")
    .replace(/"/g, "&quot;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;");
}

function decodeBasicEntities(val) {
  return val
    .replace(/&amp;/gi, "&")
    .replace(/&lt;/gi, "<")
    .replace(/&gt;/gi, ">")
    .replace(/&quot;/gi, '"')
    .replace(/&apos;|&#39;/gi, "'")
    .replace(/&#x([0-9a-f]+);?/gi, (_, hex) =>
      String.fromCodePoint(parseInt(hex, 16)),
    )
    .replace(/&#(\d+);?/g, (_, dec) => String.fromCodePoint(parseInt(dec, 10)));
}

function sanitizeAttrValue(canonicalName, rawVal, options) {
  const decoded = decodeBasicEntities(rawVal).replace(/[\u0000-\u001f\u007f]/g, "").trim();
  if (!decoded) return null;

  if (canonicalName === "xmlns") {
    return decoded === "http://www.w3.org/2000/svg" ? decoded : null;
  }

  if (UNSAFE_VALUE_RE.test(decoded)) {
    return null;
  }

  if (canonicalName === "id") {
    if (!/^[a-zA-Z0-9_.:/-]+$/.test(decoded)) return null;
    return decoded;
  }

  if (
    (canonicalName === "clip-path" ||
      canonicalName === "fill" ||
      canonicalName === "stroke") &&
    /url\s*\(/i.test(decoded)
  ) {
    return SAFE_LOCAL_URL_RE.test(decoded) ? decoded : null;
  }

  if (
    options.replaceDarkFills &&
    (canonicalName === "fill" || canonicalName === "stroke") &&
    LIGHT_BG_DARK_FILL_RE.test(decoded)
  ) {
    return "currentColor";
  }

  if (canonicalName === "viewBox" && !/^[\d\s.,+\-]+$/.test(decoded)) {
    return null;
  }

  if (canonicalName === "transform" && !/^[a-zA-Z0-9\s.,()+\-]+$/.test(decoded)) {
    return null;
  }

  if (/[<>]/.test(decoded)) return null;
  return decoded;
}

/**
 * Character-based attribute parser supporting whitespace or '/' separators
 * (handles `<svg/onload=...>`, `<rect x="1"onload="..."/>`, quoted & unquoted values).
 */
function parseTagAttributes(src) {
  const attrs = [];
  let i = 0;
  const n = src.length;

  while (i < n) {
    // Skip whitespace and '/' separators between attributes
    while (i < n && (src[i] === "/" || /\s/.test(src[i]))) i++;
    if (i >= n) break;

    const nameStart = i;
    while (i < n && !/[\s=/>"']/.test(src[i])) i++;
    const rawName = src.slice(nameStart, i);
    if (!rawName) {
      i++;
      continue;
    }

    while (i < n && /\s/.test(src[i])) i++;
    let rawValue = "";
    if (i < n && src[i] === "=") {
      i++;
      while (i < n && /\s/.test(src[i])) i++;
      if (i < n && (src[i] === '"' || src[i] === "'")) {
        const quote = src[i++];
        const valStart = i;
        while (i < n && src[i] !== quote) i++;
        rawValue = src.slice(valStart, i);
        if (i < n && src[i] === quote) i++;
      } else {
        const valStart = i;
        while (i < n && !/[\s>]/.test(src[i])) i++;
        rawValue = src.slice(valStart, i);
      }
    }

    attrs.push([rawName.toLowerCase(), rawValue]);
  }

  return attrs;
}

/**
 * Strict allowlist SVG sanitizer: parses tags and attributes explicitly,
 * keeps only static geometry/container elements and allowlisted safe attributes,
 * drops all text content (preventing script/style/nested-tag bypasses), and
 * enforces a root <svg> element with xmlns and viewBox.
 */
export function sanitizeAwsSvg(raw, options = {}) {
  if (typeof raw !== "string") {
    throw new TypeError("sanitizeAwsSvg expected a string");
  }

  const tokens = [];
  let i = 0;
  const n = raw.length;
  let insideSvgDepth = 0;
  const openAllowedStack = [];

  while (i < n) {
    const lt = raw.indexOf("<", i);
    if (lt === -1) break;

    // Handle comments, XML declarations, CDATA, DOCTYPE by skipping them safely
    if (raw.startsWith("<!--", lt)) {
      const end = raw.indexOf("-->", lt + 4);
      i = end === -1 ? n : end + 3;
      continue;
    }
    if (raw.startsWith("<?", lt)) {
      const end = raw.indexOf("?>", lt + 2);
      i = end === -1 ? n : end + 2;
      continue;
    }
    if (raw.startsWith("<![CDATA[", lt)) {
      const end = raw.indexOf("]]>", lt + 9);
      i = end === -1 ? n : end + 3;
      continue;
    }
    if (raw.startsWith("<!", lt)) {
      const end = raw.indexOf(">", lt + 2);
      i = end === -1 ? n : end + 1;
      continue;
    }

    // Scan to matching '>' respecting quoted attribute values
    let j = lt + 1;
    let inQuote = null;
    while (j < n) {
      const ch = raw[j];
      if (inQuote) {
        if (ch === inQuote) inQuote = null;
      } else if (ch === '"' || ch === "'") {
        inQuote = ch;
      } else if (ch === ">") {
        break;
      }
      j++;
    }
    if (j >= n) break;
    i = j + 1;

    let inner = raw.slice(lt + 1, j).trim();
    if (!inner) continue;

    // Closing tag
    if (inner.startsWith("/")) {
      const closeName = inner
        .slice(1)
        .trim()
        .split(/[\s/]/)[0]
        .toLowerCase();
      const canonical = ALLOWED_TAGS.get(closeName);
      if (canonical && openAllowedStack.length > 0) {
        const idx = openAllowedStack.lastIndexOf(canonical);
        if (idx !== -1) {
          while (openAllowedStack.length > idx) {
            const popped = openAllowedStack.pop();
            if (popped === "svg") {
              if (insideSvgDepth === 1) {
                tokens.push({ type: "close", tag: "svg" });
              }
              insideSvgDepth = Math.max(0, insideSvgDepth - 1);
            } else if (insideSvgDepth === 1) {
              tokens.push({ type: "close", tag: popped });
            }
          }
        }
      }
      continue;
    }

    // Detect self-closing trailing '/'
    let selfClosing = false;
    if (inner.endsWith("/")) {
      selfClosing = true;
      inner = inner.slice(0, -1).trim();
    }

    // Extract tag name (stops at whitespace or '/')
    let nameEnd = 0;
    while (nameEnd < inner.length && !/[\s/]/.test(inner[nameEnd])) nameEnd++;
    const rawTag = inner.slice(0, nameEnd).toLowerCase();
    const attrSrc = inner.slice(nameEnd);
    const canonical = ALLOWED_TAGS.get(rawTag);
    if (!canonical) {
      // Disallowed tags (script, style, foreignObject, animate*, set, use, image, a, etc.) are dropped.
      continue;
    }

    if (canonical === "svg") {
      if (insideSvgDepth > 0) {
        // Disallow nested <svg> elements
        continue;
      }
      insideSvgDepth = 1;
    } else if (insideSvgDepth !== 1) {
      // Ignore stray geometry elements outside the root <svg>
      continue;
    }

    const parsedAttrs = parseTagAttributes(attrSrc);
    const safeAttrs = new Map();
    for (const [k, v] of parsedAttrs) {
      const attrName = ALLOWED_ATTRS.get(k);
      if (!attrName) continue;
      const cleanVal = sanitizeAttrValue(attrName, v, options);
      if (cleanVal === null) continue;
      if (!safeAttrs.has(attrName)) {
        safeAttrs.set(attrName, cleanVal);
      }
    }

    if (canonical === "svg") {
      if (!safeAttrs.has("xmlns")) {
        safeAttrs.set("xmlns", "http://www.w3.org/2000/svg");
      }
      if (!safeAttrs.has("viewBox")) {
        const w = (safeAttrs.get("width") || "").match(/^[\d.]+/)?.[0] || "48";
        const h = (safeAttrs.get("height") || "").match(/^[\d.]+/)?.[0] || "48";
        safeAttrs.set("viewBox", `0 0 ${w} ${h}`);
      }
    }

    tokens.push({ type: "open", tag: canonical, attrs: safeAttrs, selfClosing });
    if (!selfClosing) {
      openAllowedStack.push(canonical);
    } else if (canonical === "svg") {
      insideSvgDepth = 0;
    }
  }

  // Close any unclosed allowed tags cleanly
  while (openAllowedStack.length > 0) {
    const popped = openAllowedStack.pop();
    if (popped === "svg") {
      if (insideSvgDepth === 1) tokens.push({ type: "close", tag: "svg" });
      insideSvgDepth = Math.max(0, insideSvgDepth - 1);
    } else {
      tokens.push({ type: "close", tag: popped });
    }
  }

  if (!tokens.some((t) => t.type === "open" && t.tag === "svg")) {
    throw new Error("sanitizeAwsSvg: input does not contain a valid <svg> element");
  }

  // Optionally namespace all id and url(#id) references to prevent DOM collisions
  if (options.idPrefix) {
    const prefix = options.idPrefix.replace(/[^a-zA-Z0-9_-]/g, "-");
    const ids = new Set();
    for (const t of tokens) {
      if (t.type === "open" && t.attrs.has("id")) {
        ids.add(t.attrs.get("id"));
      }
    }
    for (const t of tokens) {
      if (t.type !== "open") continue;
      if (t.attrs.has("id")) {
        const id = t.attrs.get("id");
        t.attrs.set("id", `${prefix}-${id}`);
      }
      for (const refAttr of ["clip-path", "fill", "stroke"]) {
        if (!t.attrs.has(refAttr)) continue;
        const m = t.attrs.get(refAttr).match(SAFE_LOCAL_URL_RE);
        if (m && ids.has(m[1])) {
          t.attrs.set(refAttr, `url(#${prefix}-${m[1]})`);
        }
      }
    }
  }

  // Serialize reconstructed tokens only (zero raw input survives)
  const out = [];
  for (const t of tokens) {
    if (t.type === "close") {
      out.push(`</${t.tag}>`);
    } else {
      const attrStr = [...t.attrs.entries()]
        .map(([k, v]) => ` ${k}="${escapeXmlAttr(v)}"`)
        .join("");
      out.push(t.selfClosing ? `<${t.tag}${attrStr}/>` : `<${t.tag}${attrStr}>`);
    }
  }

  return out.join("").trim();
}

function toIdent(prefix, key) {
  return `${prefix}_${key.replace(/[^a-zA-Z0-9]/g, "_")}`;
}

function parseArgs(argv) {
  let zipPath = null;
  for (let i = 0; i < argv.length; i++) {
    if (argv[i] === "--zip" && argv[i + 1]) {
      zipPath = path.resolve(argv[i + 1]);
      i++;
    }
  }
  return { zipPath };
}

function main() {
  const { zipPath: userZipPath } = parseArgs(process.argv.slice(2));
  let tempDir = null;
  let zipPath = userZipPath;

  try {
    if (!zipPath) {
      tempDir = fs.mkdtempSync(path.join(os.tmpdir(), "aws-icons-07312026-"));
      zipPath = path.join(tempDir, "Icon-package_07312026.zip");
      console.log(`Downloading ${AWS_ICON_PACKAGE_URL} ...`);
      execFileSync("curl", ["-fsSL", AWS_ICON_PACKAGE_URL, "-o", zipPath], {
        stdio: "inherit",
      });
    }

    if (!fs.existsSync(zipPath)) {
      throw new Error(`ZIP file not found: ${zipPath}`);
    }

    fs.mkdirSync(ICONS_DIR, { recursive: true });
    // Clear existing generated SVGs to avoid stale files
    for (const entry of fs.readdirSync(ICONS_DIR)) {
      if (entry.endsWith(".svg")) {
        fs.unlinkSync(path.join(ICONS_DIR, entry));
      }
    }

    const extract = (zipEntry, idPrefix, replaceDarkFills = false) => {
      const raw = execFileSync("unzip", ["-p", zipPath, zipEntry], {
        encoding: "utf8",
        maxBuffer: 10 * 1024 * 1024,
      });
      return sanitizeAwsSvg(raw, { idPrefix, replaceDarkFills });
    };

    const imports = [];
    const svcEntries = [];
    for (const [id, zipEntry] of Object.entries(SERVICE_ICON_MAP).sort(([a], [b]) =>
      a.localeCompare(b),
    )) {
      const fileName = `svc-${id}.svg`;
      const sanitized = extract(zipEntry, `aws-svc-${id}`, false);
      fs.writeFileSync(path.join(ICONS_DIR, fileName), `${sanitized}\n`, "utf8");
      const ident = toIdent("svc", id);
      imports.push(`import ${ident} from "./aws-official/${fileName}?raw";`);
      svcEntries.push(`  ${JSON.stringify(id)}: ${ident},`);
    }

    const resEntries = [];
    for (const [type, zipEntry] of Object.entries(RESOURCE_ICON_MAP).sort(([a], [b]) =>
      a.localeCompare(b),
    )) {
      const fileName = `res-${type}.svg`;
      const sanitized = extract(zipEntry, `aws-res-${type}`, true);
      fs.writeFileSync(path.join(ICONS_DIR, fileName), `${sanitized}\n`, "utf8");
      const ident = toIdent("res", type);
      imports.push(`import ${ident} from "./aws-official/${fileName}?raw";`);
      resEntries.push(`  ${JSON.stringify(type)}: ${ident},`);
    }

    const registrySource = `/// <reference types="vite/client" />
// Auto-generated by scripts/sync-aws-icons.mjs from Icon-package_07312026.
// Do not edit by hand; re-run: node scripts/sync-aws-icons.mjs [--zip <path>]
//
// Asset license note (Decision 1a): Official AWS Architecture Icons (07312026)
// are embedded locally for private/local study use and are NOT MIT-licensed.
${imports.join("\n")}

export const AWS_OFFICIAL_SERVICE_SVGS: Record<string, string> = {
${svcEntries.join("\n")}
};

export const AWS_OFFICIAL_RESOURCE_SVGS: Record<string, string> = {
${resEntries.join("\n")}
};

export interface ParsedSvgAsset {
  viewBox: string;
  innerHtml: string;
}

const parsedCache = new Map<string, ParsedSvgAsset>();
const DISALLOWED_SVG_RE =
  /<\\s*(?:script|style|foreignobject|animate\\w*|set|use|image|iframe|embed|object|meta|link|base|a)\\b|[\\s/]on[a-z]+\\s*=|javascript:|vbscript:|data:|expression\\s*\\(/i;

/**
 * Extracts viewBox and inner SVG markup from a pre-sanitized official SVG string,
 * applying a defense-in-depth guard before inline rendering.
 */
export function parseSanitizedSvg(raw: string): ParsedSvgAsset {
  const cached = parsedCache.get(raw);
  if (cached) return cached;

  if (DISALLOWED_SVG_RE.test(raw)) {
    const empty = { viewBox: "0 0 24 24", innerHtml: "" };
    parsedCache.set(raw, empty);
    return empty;
  }

  const openMatch = raw.match(/<svg\\b([^>]*)>/i);
  const closeIdx = raw.search(/<\\/svg\\s*>/i);
  if (!openMatch || closeIdx === -1) {
    return { viewBox: "0 0 24 24", innerHtml: "" };
  }

  const attrs = openMatch[1];
  const vbMatch = attrs.match(/\\bviewBox\\s*=\\s*["']([^"']+)["']/i);
  const viewBox = vbMatch ? vbMatch[1] : "0 0 48 48";
  const bodyStart = (openMatch.index ?? 0) + openMatch[0].length;
  const innerHtml = raw.slice(bodyStart, closeIdx).trim();

  const parsed = { viewBox, innerHtml };
  parsedCache.set(raw, parsed);
  return parsed;
}
`;

    fs.writeFileSync(REGISTRY_PATH, registrySource, "utf8");
    console.log(
      `Synced ${Object.keys(SERVICE_ICON_MAP).length} service icons and ${Object.keys(RESOURCE_ICON_MAP).length} resource icons to ${ICONS_DIR}`,
    );
  } finally {
    if (tempDir) {
      fs.rmSync(tempDir, { recursive: true, force: true });
    }
  }
}

const isMain =
  Boolean(process.argv[1]) &&
  import.meta.url === pathToFileURL(path.resolve(process.argv[1])).href;

if (isMain) {
  main();
}
