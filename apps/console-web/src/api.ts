import type { CapabilityManifest } from "./capabilities";

export class SessionExpiredError extends Error {
  status = 410;
  constructor() {
    super("session_expired");
  }
}

export class HttpError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

export function shouldRetryQuery(failureCount: number, error: unknown): boolean {
  if (error instanceof SessionExpiredError) return false;
  if (error && typeof error === "object" && "status" in error) {
    const status = (error as { status?: unknown }).status;
    if (status === 401 || status === 403 || status === 404 || status === 410) {
      return false;
    }
  }
  const msg = error instanceof Error ? error.message : String(error ?? "");
  if (/\b(API|HTTP)\s+(401|403|404|410)\b/i.test(msg)) return false;
  return failureCount < 1;
}

export type HomeCounts = Record<string, number | Record<string, string> | undefined> & {
  errors?: Record<string, string>;
};

export interface AccountOption {
  id: string;
  name: string;
  email: string;
  role: string;
  parent_id?: string;
}

export interface SessionInfo {
  session_id: string;
  account_id: string;
  management_account_id?: string;
  organization_id?: string;
  access_portal?: boolean;
  accounts?: AccountOption[];
  regions: string[];
  active_region?: string;
  air_gapped: boolean;
  principal_arn: string;
  expires_at: string;
  cli_env: string;
}

export interface AccessPortalProfile {
  role_name: string;
  display_name: string;
  role_arn: string;
  source: "management" | "org" | "sso" | "iam" | string;
  permission_set_arn?: string;
  managed_policies?: string[];
}

export interface AccessPortalAccount {
  id: string;
  name: string;
  email: string;
  status: string;
  parent_id?: string;
  ou_path: string;
  control_tower_governed: boolean;
  enabled_controls_count: number;
  scps: string[];
  profiles: AccessPortalProfile[];
}

export interface AccessPortalData {
  organization: {
    id: string;
    arn: string;
    master_account_id: string;
    feature_set: string;
  } | null;
  identity_store_id: string;
  portal_user: string;
  landing_zone: {
    status: string;
    regions: string[];
  } | null;
  accounts: AccessPortalAccount[];
}

export interface AccessPortalCredentials {
  account_id: string;
  principal_arn: string;
  access_key_id: string;
  secret_access_key: string;
  session_token?: string;
  expires_at?: string;
  cli_env: string;
  credentials_ini: string;
}

export interface SearchResultItem {
  id: string;
  name: string;
  service: string;
  view: string;
  resource_type: string;
  region: string;
  detail: string;
}

export interface OrgRoot {
  Id: string;
  Arn: string;
  Name: string;
}

export interface OrgOU {
  id: string;
  arn: string;
  name: string;
  parent_id: string;
}

export interface OrgAccount {
  id: string;
  arn: string;
  name: string;
  email: string;
  status: string;
  parent_id: string;
}

export interface OrgPolicy {
  PolicySummary: {
    Id: string;
    Arn: string;
    Name: string;
    Description?: string;
    Type: string;
    AwsManaged: boolean;
  };
  Content: string;
}

export interface OrgAttachment {
  policy_id: string;
  target_id: string;
}

export interface OrgsOverview {
  organization: {
    Id: string;
    Arn: string;
    MasterAccountId: string;
    MasterAccountEmail: string;
  } | null;
  roots: OrgRoot[];
  ous: OrgOU[];
  accounts: OrgAccount[];
  policies: OrgPolicy[];
  attachments: OrgAttachment[];
  delegated_admins?: Array<{ Id: string; Name: string; ServicePrincipal: string; Email?: string; Status?: string }>;
  tags?: Record<string, Array<{ Key: string; Value: string }>>;
}

export interface CTControlDef {
  identifier: string;
  name: string;
  behavior: "PREVENTIVE" | "DETECTIVE";
  severity: string;
  description: string;
}

export interface CTEnabledControl {
  arn: string;
  controlIdentifier: string;
  targetIdentifier: string;
  target_ou_id: string;
  behavior: string;
  policy_id?: string;
  status: string;
}

export interface CTFinding {
  control_identifier: string;
  control_name: string;
  target_ou_id: string;
  account_id: string;
  resource_id: string;
  status: "COMPLIANT" | "NON_COMPLIANT";
  message: string;
}

export interface CTOverview {
  landing_zone: {
    arn: string;
    version: string;
    status: string;
    root_id: string;
    security_ou_id: string;
    sandbox_ou_id: string;
    core_accounts: string[];
    regions: string[];
  } | null;
  catalog: CTControlDef[];
  enabled_controls: CTEnabledControl[];
  findings: CTFinding[];
  ous: Array<{ Id: string; Arn: string; Name: string }>;
}

export async function apiGet<T>(path: string, signal?: AbortSignal): Promise<T> {
  const res = await fetch(path, { credentials: "same-origin", signal });
  if (res.status === 410) throw new SessionExpiredError();
  if (!res.ok) throw new HttpError(res.status, `API ${res.status}: ${await res.text()}`);
  return (await res.json()) as T;
}

export async function apiPost<T>(path: string, body?: unknown): Promise<T> {
  const res = await fetch(path, {
    method: "POST",
    credentials: "same-origin",
    headers: { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (res.status === 410) throw new SessionExpiredError();
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new HttpError(res.status, (data as { error?: string })?.error || `HTTP ${res.status}`);
  return data as T;
}

export async function apiPut<T>(path: string, body?: unknown): Promise<T> {
  const res = await fetch(path, {
    method: "PUT",
    credentials: "same-origin",
    headers: { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (res.status === 410) throw new SessionExpiredError();
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new HttpError(res.status, (data as { error?: string })?.error || `HTTP ${res.status}`);
  return data as T;
}

function withRegion(path: string, region?: string): string {
  if (!region) return path;
  const sep = path.includes("?") ? "&" : "?";
  return `${path}${sep}region=${encodeURIComponent(region)}`;
}

export const fetchCapabilities = () => apiGet<CapabilityManifest>("/api/console/capabilities");
export const fetchSession = (region?: string) => apiGet<SessionInfo>(withRegion("/api/console/session", region));
export const fetchHomeCounts = (region?: string) => apiGet<HomeCounts>(withRegion("/api/console/home", region));
export const searchResources = (q: string, region?: string, signal?: AbortSignal) =>
  apiGet<{ items: SearchResultItem[]; region: string }>(
    withRegion(`/api/console/search?q=${encodeURIComponent(q)}`, region),
    signal,
  );

export const switchRole = (
  role_arn: string,
  session_name = "console-user",
  external_id = "",
  from_management = false,
  policy = "",
  duration_seconds?: number,
) => {
  const payload: Record<string, unknown> = {
    role_arn,
    session_name,
    external_id,
    from_management,
  };
  if (policy.trim()) {
    payload.policy = policy.trim();
  }
  if (duration_seconds !== undefined) {
    payload.duration_seconds = duration_seconds;
  }
  return apiPost<{ principal_arn: string; account_id: string; expires_at?: string }>("/api/console/switch-role", payload);
};
export const switchBack = () => apiPost<{ status: string }>("/api/console/switch-back");

export const fetchOrgsOverview = () => apiGet<OrgsOverview>("/api/console/organizations/overview");
export const setupOrganization = () => apiPost("/api/console/organizations/setup");
export const createOU = (parent_id: string, name: string) => apiPost("/api/console/organizations/ous", { parent_id, name });
export const createOrgAccount = (name: string, email: string) => apiPost("/api/console/organizations/accounts", { name, email });
export const moveOrgAccount = (account_id: string, destination_parent_id: string) =>
  apiPost("/api/console/organizations/move-account", { account_id, destination_parent_id });
export const createSCP = (name: string, description: string, content: string) =>
  apiPost("/api/console/organizations/policies", { name, description, content });
export const updateSCPAttachment = (action: "attach" | "detach", policy_id: string, target_id: string) =>
  apiPost("/api/console/organizations/attachments", { action, policy_id, target_id });

export const fetchCTOverview = () => apiGet<CTOverview>("/api/console/controltower/overview");
export const setupLandingZone = () => apiPost("/api/console/controltower/landing-zone");
export const toggleCTControl = (action: "enable" | "disable", control_identifier: string, target_identifier: string) =>
  apiPost("/api/console/controltower/controls", { action, control_identifier, target_identifier });
export const provisionCTAccount = (name: string, email: string, target_ou_id: string) =>
  apiPost("/api/console/controltower/provision-account", { name, email, target_ou_id });

// --- Milestone 4 ---
export interface ECRRepository {
  repositoryArn: string;
  registryId: string;
  repositoryName: string;
  repositoryUri: string;
  createdAt: number;
  imageTagMutability: string;
  imageScanningConfiguration?: { scanOnPush: boolean };
}

export interface ECRImage {
  registryId: string;
  repositoryName: string;
  imageDigest: string;
  imageTags?: string[];
  imageSizeInBytes: number;
  imagePushedAt: number;
  imageManifestMediaType?: string;
  imageScanStatus?: { status: string; description?: string };
  imageScanFindingsSummary?: {
    imageScanCompletedAt: number;
    findingSeverityCounts?: Record<string, number>;
  };
}

export interface ECROverview {
  registry_endpoint: string;
  repositories: ECRRepository[];
  images: Record<string, ECRImage[]>;
  policies: Record<string, string>;
  lifecycle_policies?: Record<string, string>;
  tags?: Record<string, Record<string, string>>;
  errors?: Record<string, string>;
}

export interface ECSTag {
  key: string;
  value: string;
}

export interface ECSCluster {
  clusterArn: string;
  clusterName: string;
  status: string;
  runningTasksCount: number;
  pendingTasksCount: number;
  activeServicesCount: number;
  tags?: ECSTag[];
}

export interface ECSTaskDef {
  taskDefinitionArn: string;
  family: string;
  revision: number;
  status: string;
  networkMode: string;
  cpu?: string;
  memory?: string;
  taskRoleArn?: string;
  executionRoleArn?: string;
  containerDefinitions: Array<{
    name: string;
    image: string;
    environment?: Array<{ name: string; value: string }>;
    secrets?: Array<{ name: string; valueFrom: string }>;
    portMappings?: Array<{ containerPort: number }>;
    logConfiguration?: { logDriver: string; options?: Record<string, string> };
  }>;
}

export interface ECSServiceEvent {
  id: string;
  createdAt: number;
  message: string;
}

export interface ECSServiceDef {
  serviceArn: string;
  serviceName: string;
  clusterArn: string;
  taskDefinition: string;
  desiredCount: number;
  runningCount: number;
  pendingCount: number;
  launchType: string;
  status: string;
  enableExecuteCommand?: boolean;
  events?: ECSServiceEvent[];
  tags?: ECSTag[];
  loadBalancers?: Array<{ targetGroupArn?: string; containerName?: string; containerPort?: number }>;
}

export interface ECSTask {
  taskArn: string;
  clusterArn: string;
  taskDefinitionArn: string;
  lastStatus: string;
  desiredStatus: string;
  stoppedReason?: string;
  privateIp?: string;
  enableExecuteCommand?: boolean;
  tags?: ECSTag[];
  createdAt: number;
  containers?: Array<{ name: string; image: string; lastStatus: string }>;
}

export interface ECSOverview {
  clusters: ECSCluster[];
  services: ECSServiceDef[];
  tasks: ECSTask[];
  task_definitions: ECSTaskDef[];
  families?: string[];
  errors?: Record<string, string>;
}

export interface EKSCluster {
  name: string;
  arn: string;
  version: string;
  endpoint: string;
  roleArn: string;
  status: string;
  resourcesVpcConfig?: {
    vpcId?: string;
    subnetIds?: string[];
    securityGroupIds?: string[];
    endpointPublicAccess?: boolean;
    endpointPrivateAccess?: boolean;
  };
  accessConfig?: { authenticationMode?: string; bootstrapClusterCreatorAdminPermissions?: boolean };
  certificateAuthority?: { data?: string };
  identity?: { oidc?: { issuer?: string } };
  tags?: Record<string, string>;
}

export interface EKSNodegroup {
  nodegroupName: string;
  nodegroupArn: string;
  clusterName: string;
  version: string;
  status: string;
  nodeRole: string;
  scalingConfig?: { minSize: number; maxSize: number; desiredSize: number };
  tags?: Record<string, string>;
}

export interface EKSAddon {
  addonName: string;
  clusterName: string;
  addonVersion: string;
  status: string;
  addonArn: string;
  serviceAccountRoleArn?: string;
  createdAt: number;
  modifiedAt: number;
  tags?: Record<string, string>;
}

export interface EKSAccessEntry {
  clusterName: string;
  principalArn: string;
  accessEntryArn: string;
  username: string;
  kubernetesGroups?: string[];
}

export interface EKSPolicyAssoc {
  policyArn: string;
  accessScope: { type: string; namespaces?: string[] };
  clusterName?: string;
  principalArn?: string;
}

export interface EKSOverview {
  clusters: EKSCluster[];
  nodegroups: EKSNodegroup[];
  access_entries: EKSAccessEntry[];
  policies: EKSPolicyAssoc[];
  addons?: EKSAddon[];
  errors?: Record<string, string>;
}

export interface EKSWorkloads {
  nodes: Array<{ name: string; status: string; roles: string; version: string }>;
  pods: Array<{ namespace: string; name: string; status: string; ready: string; node: string }>;
  services: Array<{ namespace: string; name: string; type: string; cluster_ip: string; ports: string }>;
}

export const fetchECROverview = (region?: string) =>
  apiGet<ECROverview>(withRegion("/api/console/ecr/overview", region));
export const fetchECSOverview = (region?: string) => apiGet<ECSOverview>(withRegion("/api/console/ecs/overview", region));
export const fetchECSTaskLogs = (taskId: string, region?: string) =>
  apiGet<{ logs: string }>(withRegion(`/api/console/ecs/tasks/${encodeURIComponent(taskId)}/logs`, region));
export const fetchEKSOverview = (region?: string) => apiGet<EKSOverview>(withRegion("/api/console/eks/overview", region));
export const fetchEKSKubeconfig = (name: string, region?: string) =>
  apiGet<{ kubeconfig_yaml: string; endpoint: string; update_kubeconfig_cmd: string }>(
    withRegion(`/api/console/eks/clusters/${encodeURIComponent(name)}/kubeconfig`, region),
  );
export const fetchEKSWorkloads = (name: string, region?: string) =>
  apiGet<EKSWorkloads>(withRegion(`/api/console/eks/clusters/${encodeURIComponent(name)}/workloads`, region));
export const fetchEKSPodLogs = (cluster: string, namespace: string, pod: string, tail = 200, region?: string) =>
  apiGet<{ logs: string; tail: number }>(
    withRegion(`/api/console/eks/clusters/${encodeURIComponent(cluster)}/pods/${encodeURIComponent(namespace)}/${encodeURIComponent(pod)}/logs?tail=${tail}`, region),
  );

// --- Milestone 3 ---
export interface LambdaFunction {
  FunctionName: string;
  FunctionArn: string;
  Runtime: string;
  Role: string;
  Handler: string;
  Timeout: number;
  MemorySize: number;
  CodeSize: number;
  LastModified: string;
  State: string;
  VpcConfig?: { VpcId?: string; SubnetIds?: string[]; SecurityGroupIds?: string[] };
}

export interface EventSourceMapping {
  UUID: string;
  EventSourceArn: string;
  FunctionName: string;
  FunctionArn: string;
  BatchSize: number;
  State: string;
}

export interface LambdaOverview {
  functions: LambdaFunction[];
  event_sources: EventSourceMapping[];
  errors?: Record<string, string>;
}

export interface LoadBalancer {
  arn: string;
  name: string;
  dns_name: string;
  type: string;
  scheme: string;
  vpc_id: string;
  subnet_ids?: string[];
  security_group_ids?: string[];
  state: string;
  attributes?: Record<string, string>;
  tags?: Record<string, string>;
}

export interface TargetHealthDesc {
  target_id: string;
  port: number;
  state: string;
  reason: string;
  description: string;
}

export interface TargetGroup {
  arn: string;
  name: string;
  protocol: string;
  port: number;
  vpc_id: string;
  target_type?: string;
  health_check_path?: string;
  health_check_port?: number;
  health_check_interval_seconds?: number;
  health_check_timeout_seconds?: number;
  healthy_threshold_count?: number;
  unhealthy_threshold_count?: number;
  matcher_http_code?: string;
  health?: TargetHealthDesc[];
  attributes?: Record<string, string>;
  tags?: Record<string, string>;
}

export interface ELBListener {
  arn: string;
  load_balancer_arn: string;
  port: number;
  protocol: string;
}

export interface ELBRule {
  arn: string;
  listener_arn: string;
  priority: number;
}

export interface ELBv2Overview {
  load_balancers: LoadBalancer[];
  target_groups: TargetGroup[];
  listeners: ELBListener[];
  rules: ELBRule[];
  errors?: Record<string, string>;
}

export interface EdgeOverview {
  rest_apis: Array<{ id?: string; name?: string; description?: string }>;
  http_apis: Array<{ apiId?: string; name?: string; protocolType?: string; apiEndpoint?: string }>;
  user_pools: Array<{ Id?: string; Name?: string }>;
  distributions: Array<{ Id?: string; DomainName?: string; Status?: string; Comment?: string }>;
  errors?: Record<string, string>;
}

export interface TCPProxyRecord {
  id: string;
  service_kind: string;
  resource_id: string;
  subnet_id: string;
  private_ip: string;
  listen_port: number;
  upstream_addr: string;
  host_port: number;
}

export interface DataOverview {
  tables: string[];
  queues: string[];
  topics: string[];
  buses: Array<{ Name?: string; Arn?: string }>;
  state_machines: Array<{ name?: string; stateMachineArn?: string; status?: string }>;
  streams: string[];
  db_instances: Array<{ DBInstanceIdentifier?: string; Engine?: string; DBInstanceStatus?: string; Address?: string; Port?: string }>;
  cache_clusters: Array<{ CacheClusterId?: string; Engine?: string; CacheClusterStatus?: string; Address?: string; Port?: string }>;
  tcp_proxies: TCPProxyRecord[];
  errors?: Record<string, string>;
}

export interface AuditEventRecord {
  id: number;
  account_id: string;
  region: string;
  service: string;
  action: string;
  principal_arn: string;
  source_ip: string;
  allowed: boolean;
  error_code: string;
  timestamp: string;
}

export interface OpsInstanceView {
  id: string;
  state: string;
  private_ip: string;
  subnet_id: string;
  ssm_ready: boolean;
  ssm_reason: string;
}

export interface OpsOverview {
  secrets: Array<{ Name?: string; ARN?: string }>;
  parameters: Array<{ Name?: string; Type?: string }>;
  log_groups: Array<{ logGroupName?: string; storedBytes?: number }>;
  metrics: Array<{ Namespace?: string; MetricName?: string }>;
  audit_events: AuditEventRecord[];
  instances: OpsInstanceView[];
  errors?: Record<string, string>;
}

export const fetchLambdaFunctions = (region?: string) => apiGet<LambdaOverview>(withRegion("/api/console/lambda/functions", region));
export const createLambdaFunction = (
  body: {
    function_name: string;
    runtime: string;
    handler: string;
    role: string;
    code_text: string;
    subnet_ids?: string[];
    security_group_ids?: string[];
  },
  region?: string,
) => apiPost<LambdaFunction>(withRegion("/api/console/lambda/functions", region), body);
export const invokeLambdaFunction = (name: string, payload: string, region?: string, qualifier?: string) =>
  apiPost<{ status_code: number; payload: string; function_error?: string; log_result?: string }>(
    withRegion(`/api/console/lambda/functions/${encodeURIComponent(name)}/invoke`, region),
    qualifier ? { payload, qualifier } : { payload },
  );
export const deleteLambdaFunction = (name: string, region?: string) =>
  apiPost(withRegion(`/api/console/lambda/functions/${encodeURIComponent(name)}/delete`, region));

export const fetchELBv2Overview = (region?: string) => apiGet<ELBv2Overview>(withRegion("/api/console/elbv2/overview", region));
export const createLoadBalancer = (body: { name: string; type: string; scheme: string; subnet_ids: string[]; security_group_ids: string[] }) =>
  apiPost("/api/console/elbv2/load-balancers", body);

export const fetchEdgeOverview = (region?: string) => apiGet<EdgeOverview>(withRegion("/api/console/edge/overview", region));

export const fetchDataOverview = (region?: string) => apiGet<DataOverview>(withRegion("/api/console/data/overview", region));
export const attachTCPProxy = (
  body: {
    kind: string;
    resource_id: string;
    subnet_id: string;
    security_group_ids: string[];
    listen_port: number;
    upstream_addr: string;
    host_port: number;
  },
  region?: string,
) => apiPost<TCPProxyRecord>(withRegion("/api/console/data/tcp-proxy/attach", region), body);
export const setTCPProxyHostPort = (id: string, host_port: number) =>
  apiPost<TCPProxyRecord>("/api/console/data/tcp-proxy/host-port", { id, host_port });

export const fetchOpsOverview = (service = "", action = "", region?: string) => {
  const qs = new URLSearchParams();
  if (service) qs.set("service", service);
  if (action) qs.set("action", action);
  if (region) qs.set("region", region);
  const q = qs.toString();
  return apiGet<OpsOverview>(`/api/console/ops/overview${q ? `?${q}` : ""}`);
};

// --- Milestone 9 ---
export interface LambdaLayerSummary {
  LayerName: string;
  LayerArn: string;
  LatestMatchingVersion?: {
    LayerVersionArn: string;
    Version: number;
    Description?: string;
    CreatedDate?: string;
    CompatibleRuntimes?: string[];
  };
}

export interface APIGatewayRestDetail {
  api: { id?: string; name?: string; description?: string };
  resources: Array<{
    id?: string;
    parentId?: string;
    pathPart?: string;
    path?: string;
    resourceMethods?: Record<string, Record<string, unknown>>;
  }>;
  stages: Array<{ stageName?: string; deploymentId?: string; description?: string }>;
  authorizers: Array<{ id?: string; name?: string; type?: string; providerARNs?: string[] }>;
  deployments: Array<{ id?: string; description?: string; createdDate?: string }>;
  errors?: Record<string, string>;
}

export interface APIGatewayHttpDetail {
  api: { apiId?: string; name?: string; protocolType?: string; apiEndpoint?: string };
  routes: Array<{ routeId?: string; routeKey?: string; target?: string }>;
  integrations: Array<{ integrationId?: string; integrationType?: string; integrationUri?: string; payloadFormatVersion?: string }>;
  stages: Array<{ stageName?: string; autoDeploy?: boolean; defaultRouteSettings?: Record<string, unknown> }>;
  authorizers: Array<{ authorizerId?: string; name?: string; authorizerType?: string; identitySource?: string[] }>;
  errors?: Record<string, string>;
}

export interface CloudFrontDetail {
  id: string;
  etag?: string;
  distribution_xml: string;
  config_xml: string;
  invalidations: Array<{ Id?: string; CreateTime?: string; Status?: string }>;
  summary: {
    id?: string;
    arn?: string;
    domain_name?: string;
    status?: string;
    enabled?: string;
    comment?: string;
  };
  errors?: Record<string, string>;
}

export interface CognitoPoolDetail {
  pool: { Id?: string; Name?: string; Arn?: string; Status?: string; CreationDate?: number };
  users: Array<{ Username?: string; UserStatus?: string; Enabled?: boolean; Attributes?: Array<{ Name?: string; Value?: string }> }>;
  groups: Array<{ GroupName?: string; Description?: string; Precedence?: number }>;
  clients: Array<{ ClientId?: string; ClientName?: string }>;
  errors?: Record<string, string>;
}

export const fetchLambdaLayers = (region?: string) =>
  apiGet<{ layers: LambdaLayerSummary[] }>(withRegion("/api/console/lambda/layers", region));
export const fetchAPIGatewayRestDetail = (id: string, region?: string) =>
  apiGet<APIGatewayRestDetail>(withRegion(`/api/console/apigateway/rest/${encodeURIComponent(id)}/detail`, region));
export const fetchAPIGatewayHttpDetail = (id: string, region?: string) =>
  apiGet<APIGatewayHttpDetail>(withRegion(`/api/console/apigateway/http/${encodeURIComponent(id)}/detail`, region));
export const fetchCloudFrontDetail = (id: string) =>
  apiGet<CloudFrontDetail>(`/api/console/cloudfront/distributions/${encodeURIComponent(id)}/detail`);
export const fetchCognitoPoolDetail = (id: string, region?: string) =>
  apiGet<CognitoPoolDetail>(withRegion(`/api/console/cognito/pools/${encodeURIComponent(id)}/detail`, region));

// --- Milestone 10 ---
export interface DynamoDBTableDetail {
  table: {
    TableName?: string;
    TableArn?: string;
    TableStatus?: string;
    ItemCount?: number;
    KeySchema?: Array<{ AttributeName: string; KeyType: string }>;
    GlobalSecondaryIndexes?: Array<{ IndexName: string; IndexStatus?: string; KeySchema?: Array<{ AttributeName: string; KeyType: string }> }>;
  };
  ttl?: { TimeToLiveStatus?: string; AttributeName?: string } | null;
  pitr?: { ContinuousBackupsStatus?: string; PointInTimeRecoveryDescription?: { PointInTimeRecoveryStatus?: string } } | null;
  backups: Array<{ BackupArn?: string; BackupName?: string; BackupStatus?: string; TableName?: string; BackupCreationDateTime?: number }>;
  tags: Array<{ Key: string; Value: string }>;
  errors?: Record<string, string>;
}

export interface SQSQueueDetail {
  url: string;
  attributes: Record<string, string>;
  tags: Record<string, string>;
  errors?: Record<string, string>;
}

export interface SNSTopicDetail {
  arn: string;
  attributes: Record<string, string>;
  subscriptions: Array<Record<string, string>>;
  tags: Array<Record<string, string>>;
  errors?: Record<string, string>;
}

export interface SchedulerOverview {
  groups: Array<{ Name?: string; Arn?: string; State?: string }>;
  schedules: Array<{ Name?: string; GroupName?: string; Arn?: string; State?: string; ScheduleExpression?: string; Target?: { Arn?: string } }>;
  errors?: Record<string, string>;
}

export interface StateMachineDetail {
  state_machine: { stateMachineArn?: string; name?: string; definition?: string; roleArn?: string; status?: string; type?: string };
  executions: Array<{ executionArn?: string; name?: string; status?: string; startDate?: number; stopDate?: number }>;
  tags: Array<{ key: string; value: string }>;
  errors?: Record<string, string>;
}

export interface ExecutionHistoryResp {
  execution: { executionArn?: string; status?: string; input?: string; output?: string; error?: string; cause?: string };
  events: Array<{ id?: number; type?: string; timestamp?: number; stateEnteredEventDetails?: { name?: string }; stateExitedEventDetails?: { name?: string } }>;
  errors?: Record<string, string>;
}

export interface KinesisStreamDetail {
  stream: {
    StreamName?: string;
    StreamARN?: string;
    StreamStatus?: string;
    Shards?: Array<{ ShardId: string; HashKeyRange?: { StartingHashKey?: string; EndingHashKey?: string } }>;
  };
  tags: Array<{ Key: string; Value: string }>;
  errors?: Record<string, string>;
}

export interface FirehoseOverview {
  stream_names: string[];
  streams: Array<{ DeliveryStreamName?: string; DeliveryStreamARN?: string; DeliveryStreamStatus?: string; DeliveryStreamType?: string }>;
  truncated?: boolean;
  errors?: Record<string, string>;
}

export interface RDSExtras {
  snapshots: Array<Record<string, string>>;
  subnet_groups: Array<Record<string, string>>;
  parameter_groups: Array<Record<string, string>>;
  errors?: Record<string, string>;
}

export interface ElastiCacheExtras {
  replication_groups: Array<Record<string, string>>;
  snapshots: Array<Record<string, string>>;
  subnet_groups: Array<Record<string, string>>;
  errors?: Record<string, string>;
}

export const fetchDynamoDBTableDetail = (name: string, region?: string) =>
  apiGet<DynamoDBTableDetail>(withRegion(`/api/console/dynamodb/tables/${encodeURIComponent(name)}/detail`, region));
export const fetchSQSQueueDetail = (url: string, region?: string) =>
  apiGet<SQSQueueDetail>(withRegion(`/api/console/sqs/queues/detail?url=${encodeURIComponent(url)}`, region));
export const fetchSNSTopicDetail = (arn: string, region?: string) =>
  apiGet<SNSTopicDetail>(withRegion(`/api/console/sns/topics/detail?arn=${encodeURIComponent(arn)}`, region));
export const fetchEventRuleTargets = (ruleName: string, bus = "", region?: string) =>
  apiGet<{ targets: Array<{ Id?: string; Arn?: string }> }>(
    withRegion(`/api/console/events/rules/${encodeURIComponent(ruleName)}/targets${bus ? `?bus=${encodeURIComponent(bus)}` : ""}`, region),
  );
export const fetchSchedulerOverview = (region?: string) =>
  apiGet<SchedulerOverview>(withRegion("/api/console/scheduler/overview", region));
export const fetchStateMachineDetail = (arn: string, region?: string) =>
  apiGet<StateMachineDetail>(withRegion(`/api/console/states/machines/detail?arn=${encodeURIComponent(arn)}`, region));
export const fetchExecutionHistory = (arn: string, region?: string) =>
  apiGet<ExecutionHistoryResp>(withRegion(`/api/console/states/executions/history?arn=${encodeURIComponent(arn)}`, region));
export const fetchKinesisStreamDetail = (name: string, region?: string) =>
  apiGet<KinesisStreamDetail>(withRegion(`/api/console/kinesis/streams/${encodeURIComponent(name)}/detail`, region));
export const fetchFirehoseOverview = (region?: string) =>
  apiGet<FirehoseOverview>(withRegion("/api/console/firehose/overview", region));
export const fetchRDSExtras = (region?: string) =>
  apiGet<RDSExtras>(withRegion("/api/console/rds/extras", region));
export const fetchElastiCacheExtras = (region?: string) =>
  apiGet<ElastiCacheExtras>(withRegion("/api/console/elasticache/extras", region));

// --- Milestone 12: Observability, Auditing & Compliance ---
export interface CWAlarm {
  AlarmName?: string;
  AlarmArn?: string;
  AlarmDescription?: string;
  StateValue?: string;
  StateReason?: string;
  Namespace?: string;
  MetricName?: string;
  Statistic?: string;
  Threshold?: number;
  ComparisonOperator?: string;
  Period?: number;
  EvaluationPeriods?: number;
}

export interface CWDashboardEntry {
  DashboardName?: string;
  DashboardArn?: string;
  LastModified?: string | number;
  Size?: number;
}

export interface CWOverview {
  log_groups: Array<{ logGroupName?: string; retentionInDays?: number; storedBytes?: number; arn?: string }>;
  metrics: Array<{ Namespace?: string; MetricName?: string; Dimensions?: Array<{ Name: string; Value: string }> }>;
  alarms: CWAlarm[];
  dashboards: CWDashboardEntry[];
  errors?: Record<string, string>;
}

export interface CWDatapoint {
  Timestamp?: string | number;
  Average?: number;
  Maximum?: number;
  Minimum?: number;
  Sum?: number;
  SampleCount?: number;
  Unit?: string;
}

export interface ConfigOverview {
  recorders: Array<{ name?: string; arn?: string; roleARN?: string; recordingGroup?: Record<string, unknown> }>;
  recorder_statuses: Array<{ name?: string; recording?: boolean; lastStatus?: string; lastStartTime?: string | number }>;
  delivery_channels: Array<{ name?: string; s3BucketName?: string }>;
  rules: Array<{ ConfigRuleName?: string; ConfigRuleArn?: string; Description?: string; Source?: { Owner?: string; SourceIdentifier?: string }; ConfigRuleState?: string }>;
  rule_compliance: Array<{ ConfigRuleName?: string; Compliance?: { ComplianceType?: string } }>;
  compliance_summary?: {
    CompliantResourceCount?: { CappedCount?: number };
    NonCompliantResourceCount?: { CappedCount?: number };
  } | null;
  errors?: Record<string, string>;
}

export interface GuardDutyDetector {
  detectorId: string;
  status?: string;
  findingPublishingFrequency?: string;
  serviceRole?: string;
  createdAt?: string;
  updatedAt?: string;
}

export interface GuardDutyFinding {
  id: string;
  detectorId?: string;
  type?: string;
  title?: string;
  description?: string;
  severity?: number;
  region?: string;
  accountId?: string;
  createdAt?: string;
  updatedAt?: string;
  service?: { archived?: boolean; count?: number; action?: Record<string, unknown> };
  resource?: Record<string, unknown>;
}

export interface GuardDutyOverview {
  detectors: GuardDutyDetector[];
  findings: GuardDutyFinding[];
  truncated?: boolean;
  errors?: Record<string, string>;
}

export interface XRayEdge {
  ReferenceId: number;
  SummaryStatistics?: {
    OkCount?: number;
    TotalCount?: number;
    TotalResponseTime?: number;
    ErrorStatistics?: { TotalCount?: number; ThrottleCount?: number };
    FaultStatistics?: { TotalCount?: number };
  };
}

export interface XRayServiceNode {
  ReferenceId: number;
  Name: string;
  Names?: string[];
  Type?: string;
  Root?: boolean;
  State?: string;
  Edges?: XRayEdge[];
  SummaryStatistics?: {
    OkCount?: number;
    TotalCount?: number;
    TotalResponseTime?: number;
    ErrorStatistics?: { TotalCount?: number; ThrottleCount?: number };
    FaultStatistics?: { TotalCount?: number };
  };
}

export interface XRayTraceSummary {
  Id: string;
  Duration?: number;
  ResponseTime?: number;
  StartTime?: string | number;
  HasFault?: boolean;
  HasError?: boolean;
  HasThrottle?: boolean;
  Http?: { HttpStatus?: number; HttpMethod?: string; HttpURL?: string };
}

export interface XRayGroup {
  GroupName: string;
  GroupARN?: string;
  FilterExpression?: string;
}

export interface XRayOverview {
  service_graph: XRayServiceNode[];
  trace_summaries: XRayTraceSummary[];
  groups: XRayGroup[];
  errors?: Record<string, string>;
}

export const fetchCWOverview = (region?: string) =>
  apiGet<CWOverview>(withRegion("/api/console/cloudwatch/overview", region));
export const fetchCWDashboard = (name: string, region?: string) =>
  apiGet<{ DashboardName?: string; DashboardArn?: string; DashboardBody?: string }>(
    withRegion(`/api/console/cloudwatch/dashboard?name=${encodeURIComponent(name)}`, region),
  );
export const fetchCWMetricStats = (
  ns: string,
  mn: string,
  stat = "Average",
  period = 60,
  minutes = 60,
  region?: string,
  dimensions?: Array<{ Name: string; Value: string }>,
) => {
  const dimsParam =
    dimensions && dimensions.length > 0 ? `&dimensions=${encodeURIComponent(JSON.stringify(dimensions))}` : "";
  return apiGet<{ label?: string; stat: string; datapoints: CWDatapoint[] }>(
    withRegion(
      `/api/console/cloudwatch/metric-stats?namespace=${encodeURIComponent(ns)}&metricName=${encodeURIComponent(mn)}&stat=${encodeURIComponent(stat)}&period=${period}&minutes=${minutes}${dimsParam}`,
      region,
    ),
  );
};
export const fetchLogsMetricFilters = (logGroupName: string, region?: string) =>
  apiGet<{ metricFilters?: Array<{ filterName?: string; filterPattern?: string; metricTransformations?: Array<{ metricName?: string; metricNamespace?: string; metricValue?: string }> }> }>(
    withRegion(`/api/console/logs/metric-filters?logGroupName=${encodeURIComponent(logGroupName)}`, region),
  );
export const postLogsFilter = (body: { logGroupName: string; filterPattern?: string; limit?: number; region?: string }) =>
  apiPost<{ events?: Array<{ logStreamName?: string; timestamp?: number; message?: string }> }>("/api/console/logs/filter", body);
export const postLogsInsightsQuery = (body: { logGroupName: string; queryString: string; minutes?: number; region?: string }) =>
  apiPost<{ status?: string; results?: Array<Array<{ field: string; value: string }>>; statistics?: Record<string, unknown> }>(
    "/api/console/logs/insights-query",
    body,
  );
export const fetchCloudTrailEventsFiltered = (params: { service?: string; action?: string; username?: string; status?: string; region?: string; limit?: number }) => {
  const sp = new URLSearchParams();
  if (params.service) sp.set("service", params.service);
  if (params.action) sp.set("action", params.action);
  if (params.username) sp.set("username", params.username);
  if (params.status) sp.set("status", params.status);
  if (params.region) sp.set("region", params.region);
  if (params.limit) sp.set("limit", String(params.limit));
  return apiGet<{ events: AuditEventRecord[] }>(`/api/console/cloudtrail/events?${sp.toString()}`);
};
export const fetchCloudTrailDetail = (name: string, region?: string) =>
  apiGet<{ name: string; status?: Record<string, unknown> | null; event_selectors?: Array<Record<string, unknown>>; errors?: Record<string, string> }>(
    withRegion(`/api/console/cloudtrail/trail-detail?name=${encodeURIComponent(name)}`, region),
  );
export const fetchConfigOverview = (region?: string) =>
  apiGet<ConfigOverview>(withRegion("/api/console/config/overview", region));
export const fetchGuardDutyOverview = (region?: string) =>
  apiGet<GuardDutyOverview>(withRegion("/api/console/guardduty/overview", region));
export const fetchXRayOverview = (minutes = 60, region?: string) =>
  apiGet<XRayOverview>(withRegion(`/api/console/xray/overview?minutes=${minutes}`, region));
export const fetchXRayTrace = (id: string, region?: string) =>
  apiGet<{ Traces?: Array<{ Id?: string; Duration?: number; Segments?: Array<{ Id?: string; Document?: string }> }> }>(
    withRegion(`/api/console/xray/trace?id=${encodeURIComponent(id)}`, region),
  );

// --- Milestone 13: DNS, Certificates, Edge Security, Scaling & Transit Gateway ---
export interface Route53Zone {
  id: string;
  name: string;
  comment?: string;
  privateZone: boolean;
  recordCount: number;
}

export interface Route53HealthCheck {
  id: string;
  type: string;
  ipAddress?: string;
  fqdn?: string;
  port?: number;
  resourcePath?: string;
  requestInterval?: number;
  failureThreshold?: number;
}

export interface Route53Overview {
  hosted_zones: Route53Zone[];
  health_checks: Route53HealthCheck[];
  errors?: Record<string, string>;
}

export interface Route53Record {
  name: string;
  type: string;
  ttl?: number;
  values?: string[];
  aliasTarget?: {
    hostedZoneId: string;
    dnsName: string;
  };
}

export interface Route53RecordsResp {
  zone: Route53Zone | null;
  vpcs: Array<{ vpcId: string; vpcRegion: string }>;
  name_servers: string[];
  records: Route53Record[];
  errors?: Record<string, string>;
}

export interface ACMValidationOption {
  DomainName?: string;
  ValidationDomain?: string;
  ValidationStatus?: string;
  ValidationMethod?: string;
  ResourceRecord?: {
    Name?: string;
    Type?: string;
    Value?: string;
  };
}

export interface ACMCertificate {
  CertificateArn: string;
  DomainName?: string;
  SubjectAlternativeNames?: string[];
  Status?: string;
  Type?: string;
  KeyAlgorithm?: string;
  DomainValidationOptions?: ACMValidationOption[];
  CreatedAt?: string | number;
  IssuedAt?: string | number;
}

export interface ACMOverview {
  certificates: ACMCertificate[];
  truncated?: boolean;
  errors?: Record<string, string>;
}

export interface WAFWebACLEntry {
  summary: {
    Name?: string;
    Id?: string;
    ARN?: string;
    Description?: string;
    LockToken?: string;
  };
  resourceArns: string[];
}

export interface WAFIPSet {
  Name?: string;
  Id?: string;
  ARN?: string;
  Description?: string;
  IPAddressVersion?: string;
  Addresses?: string[];
  LockToken?: string;
}

export interface WAFv2Overview {
  web_acls: WAFWebACLEntry[];
  ip_sets: WAFIPSet[];
  truncated?: boolean;
  errors?: Record<string, string>;
}

export interface LaunchTemplateSummary {
  id: string;
  name: string;
  defaultVersion: number;
  latestVersion: number;
  createdAt?: string;
}

export interface ASGInstance {
  instanceId: string;
  instanceType?: string;
  lifecycleState?: string;
  healthStatus?: string;
  protectedFromScaleIn?: boolean;
}

export interface ASGGroup {
  name: string;
  arn: string;
  minSize: number;
  maxSize: number;
  desiredCapacity: number;
  subnets: string;
  healthCheckType: string;
  launchTemplateId: string;
  launchTemplateName: string;
  launchTemplateVersion: string;
  targetGroupArns: string[];
  suspendedProcesses?: string[];
  instances: ASGInstance[];
}

export interface ASGScalingPolicy {
  groupName: string;
  policyName: string;
  policyType: string;
  adjustmentType: string;
  scalingAdjustment: number;
}

export interface ASGScalingActivity {
  activityId: string;
  groupName: string;
  description: string;
  statusCode: string;
  startTime: string;
}

export interface AutoScalingOverview {
  launch_templates: LaunchTemplateSummary[];
  groups: ASGGroup[];
  policies: ASGScalingPolicy[];
  activities: ASGScalingActivity[];
  errors?: Record<string, string>;
}

export interface TGWSummary {
  id: string;
  state: string;
  description?: string;
  amazonSideAsn?: number;
  defaultRouteTableId?: string;
}

export interface TGWAttachment {
  id: string;
  transitGatewayId: string;
  vpcId: string;
  state: string;
  subnetIds: string[];
}

export interface TGWRoute {
  cidr: string;
  type: string;
  state: string;
  attachmentId?: string;
  vpcId?: string;
}

export interface TGWRouteTable {
  id: string;
  transitGatewayId: string;
  state: string;
  defaultAssociation: boolean;
  defaultPropagation: boolean;
  routes: TGWRoute[];
}

export interface TGWOverview {
  transit_gateways: TGWSummary[];
  attachments: TGWAttachment[];
  route_tables: TGWRouteTable[];
  errors?: Record<string, string>;
}

export const fetchRoute53Overview = () => apiGet<Route53Overview>("/api/console/route53/overview");
export const fetchRoute53Records = (zoneId: string) =>
  apiGet<Route53RecordsResp>(`/api/console/route53/records?zoneId=${encodeURIComponent(zoneId)}`);
export const fetchACMOverview = (region?: string) =>
  apiGet<ACMOverview>(withRegion("/api/console/acm/overview", region));
export const postACMValidateRoute53 = (body: { certificateArn: string; hostedZoneId: string; region?: string }) =>
  apiPost<{ Certificate?: ACMCertificate }>("/api/console/acm/validate-route53", body);
export const fetchWAFv2Overview = (scope: "REGIONAL" | "CLOUDFRONT" = "REGIONAL", region?: string) =>
  apiGet<WAFv2Overview>(withRegion(`/api/console/wafv2/overview?scope=${encodeURIComponent(scope)}`, region));
export const fetchAutoScalingOverview = (region?: string) =>
  apiGet<AutoScalingOverview>(withRegion("/api/console/autoscaling/overview", region));
export const fetchTGWOverview = (region?: string) =>
  apiGet<TGWOverview>(withRegion("/api/console/tgw/overview", region));

// --- Milestone 14: Analytics, DevOps & IaC ---
export interface GlueDatabase {
  Name: string;
  Description?: string;
  LocationUri?: string;
  CreateTime?: string | number;
}

export interface GlueColumn {
  Name: string;
  Type: string;
  Comment?: string;
}

export interface GlueTable {
  Name: string;
  DatabaseName: string;
  Description?: string;
  TableType?: string;
  StorageDescriptor?: {
    Location?: string;
    Columns?: GlueColumn[];
    InputFormat?: string;
    OutputFormat?: string;
  };
  CreateTime?: string | number;
}

export interface GlueCrawler {
  Name: string;
  Role?: string;
  DatabaseName?: string;
  State?: string;
  Targets?: { S3Targets?: Array<{ Path: string }> };
}

export interface GlueJob {
  Name: string;
  Role?: string;
  Description?: string;
  Command?: { Name?: string; ScriptLocation?: string; PythonVersion?: string };
  GlueVersion?: string;
  CreatedOn?: string | number;
}

export interface GlueOverview {
  databases: GlueDatabase[];
  tables: GlueTable[];
  crawlers: GlueCrawler[];
  jobs: GlueJob[];
  truncated?: boolean;
  errors?: Record<string, string>;
}

export interface AthenaWorkGroup {
  Name: string;
  State?: string;
  Description?: string;
  EngineVersion?: { SelectedEngineVersion?: string; EffectiveEngineVersion?: string };
  Configuration?: { ResultConfiguration?: { OutputLocation?: string } };
}

export interface AthenaNamedQuery {
  NamedQueryId: string;
  Name: string;
  Database?: string;
  QueryString: string;
  Description?: string;
  WorkGroup?: string;
}

export interface AthenaQueryExecution {
  QueryExecutionId: string;
  Query?: string;
  StatementType?: string;
  WorkGroup?: string;
  QueryExecutionContext?: { Database?: string };
  ResultConfiguration?: { OutputLocation?: string };
  Status?: {
    State?: string;
    StateChangeReason?: string;
    SubmissionDateTime?: string | number;
    CompletionDateTime?: string | number;
  };
  Statistics?: {
    DataScannedInBytes?: number;
    EngineExecutionTimeInMillis?: number;
  };
}

export interface AthenaOverview {
  work_groups: AthenaWorkGroup[];
  named_queries: AthenaNamedQuery[];
  query_executions: AthenaQueryExecution[];
  truncated?: boolean;
  errors?: Record<string, string>;
}

export interface AthenaResultsResp {
  execution: AthenaQueryExecution | null;
  columns: string[];
  rows: string[][];
  errors?: Record<string, string>;
}

export interface OpenSearchDomain {
  DomainId?: string;
  DomainName: string;
  ARN?: string;
  EngineVersion?: string;
  Created?: boolean;
  Deleted?: boolean;
  Processing?: boolean;
  Endpoint?: string;
  Endpoints?: Record<string, string>;
  ClusterConfig?: {
    InstanceType?: string;
    InstanceCount?: number;
    DedicatedMasterEnabled?: boolean;
  };
  EBSOptions?: {
    EBSEnabled?: boolean;
    VolumeType?: string;
    VolumeSize?: number;
  };
}

export interface OpenSearchOverview {
  domains: OpenSearchDomain[];
  truncated?: boolean;
  errors?: Record<string, string>;
}

export interface CodeCommitRepo {
  repositoryId?: string;
  repositoryName: string;
  repositoryDescription?: string;
  Arn?: string;
  cloneUrlHttp?: string;
  cloneUrlSsh?: string;
  defaultBranch?: string;
  lastModifiedDate?: string | number;
}

export interface CodeCommitOverview {
  repositories: CodeCommitRepo[];
  truncated?: boolean;
  errors?: Record<string, string>;
}

export interface CodeCommitFolder {
  commitId?: string;
  folderPath?: string;
  subFolders?: Array<{ absolutePath: string; relativePath: string; treeId?: string }>;
  files?: Array<{ absolutePath: string; relativePath: string; blobId?: string; fileMode?: string }>;
}

export interface CodeCommitRepoDetail {
  repository: CodeCommitRepo | null;
  branches: string[];
  active_branch: string;
  commit: {
    commitId?: string;
    message?: string;
    author?: { name?: string; email?: string; date?: string };
  } | null;
  folder: CodeCommitFolder | null;
  errors?: Record<string, string>;
}

export interface CodeCommitFileResp {
  file: {
    commitId?: string;
    filePath?: string;
    fileSize?: number;
    blobId?: string;
  } | null;
  text: string;
  is_binary: boolean;
  errors?: Record<string, string>;
}

export interface CodeBuildProject {
  name: string;
  arn?: string;
  description?: string;
  serviceRole?: string;
  source?: { type?: string; location?: string; buildspec?: string };
  artifacts?: { type?: string; location?: string };
  environment?: { type?: string; image?: string; computeType?: string };
  created?: string | number;
}

export interface CodeBuildBuild {
  id: string;
  arn?: string;
  projectName?: string;
  buildNumber?: number;
  buildStatus?: string;
  currentPhase?: string;
  startTime?: string | number;
  endTime?: string | number;
  phases?: Array<{ phaseType?: string; phaseStatus?: string; durationInSeconds?: number }>;
  logs?: { groupName?: string; streamName?: string };
}

export interface CodeBuildOverview {
  projects: CodeBuildProject[];
  builds: CodeBuildBuild[];
  truncated?: boolean;
  errors?: Record<string, string>;
}

export interface CodePipelineEntry {
  summary: {
    name: string;
    version?: number;
    pipelineType?: string;
    created?: string | number;
    updated?: string | number;
  };
  definition: {
    name?: string;
    roleArn?: string;
    artifactStore?: { type?: string; location?: string };
    stages?: Array<{
      name: string;
      actions: Array<{
        name: string;
        actionTypeId?: { category?: string; owner?: string; provider?: string; version?: string };
        configuration?: Record<string, string>;
      }>;
    }>;
  } | null;
  state: {
    pipelineName?: string;
    stageStates?: Array<{
      stageName: string;
      inboundTransitionState?: { enabled?: boolean };
      actionStates?: Array<{
        actionName: string;
        latestExecution?: { status?: string; summary?: string; lastStatusChange?: string | number };
      }>;
    }>;
  } | null;
  executions: Array<{
    pipelineExecutionId: string;
    status?: string;
    startTime?: string | number;
    lastUpdateTime?: string | number;
  }>;
}

export interface CodePipelineOverview {
  pipelines: CodePipelineEntry[];
  truncated?: boolean;
  errors?: Record<string, string>;
}

export interface BackupVault {
  BackupVaultName: string;
  BackupVaultArn?: string;
  NumberOfRecoveryPoints?: number;
  EncryptionKeyArn?: string;
  CreationDate?: string | number;
}

export interface BackupPlanEntry {
  summary: {
    BackupPlanId: string;
    BackupPlanName?: string;
    BackupPlanArn?: string;
    CreationDate?: string | number;
  };
  detail: {
    BackupPlan?: {
      BackupPlanName?: string;
      Rules?: Array<{
        RuleName: string;
        TargetBackupVaultName: string;
        ScheduleExpression?: string;
      }>;
    };
  } | null;
  selections: Array<{
    SelectionId: string;
    SelectionName: string;
    IamRoleArn?: string;
    BackupPlanId?: string;
  }>;
}

export interface BackupJob {
  BackupJobId: string;
  BackupVaultName?: string;
  ResourceArn?: string;
  ResourceType?: string;
  State?: string;
  CreationDate?: string | number;
}

export interface BackupRecoveryPoint {
  RecoveryPointArn: string;
  BackupVaultName?: string;
  ResourceArn?: string;
  ResourceType?: string;
  Status?: string;
  CreationDate?: string | number;
}

export interface BackupOverview {
  vaults: BackupVault[];
  plans: BackupPlanEntry[];
  jobs: BackupJob[];
  recovery_points: BackupRecoveryPoint[];
  truncated?: boolean;
  errors?: Record<string, string>;
}

export interface EFSFileSystem {
  FileSystemId: string;
  FileSystemArn?: string;
  Name?: string;
  LifeCycleState?: string;
  PerformanceMode?: string;
  ThroughputMode?: string;
  Encrypted?: boolean;
  NumberOfMountTargets?: number;
  SizeInBytes?: { Value?: number };
  CreationToken?: string;
  Tags?: Array<{ Key: string; Value: string }>;
}

export interface EFSMountTarget {
  MountTargetId: string;
  FileSystemId: string;
  SubnetId: string;
  VpcId?: string;
  AvailabilityZoneName?: string;
  IpAddress?: string;
  LifeCycleState?: string;
  NetworkInterfaceId?: string;
  SecurityGroups?: string[];
}

export interface EFSAccessPoint {
  AccessPointId: string;
  AccessPointArn?: string;
  FileSystemId: string;
  Name?: string;
  LifeCycleState?: string;
  PosixUser?: { Uid?: number; Gid?: number };
  RootDirectory?: { Path?: string };
}

export interface EFSOverview {
  file_systems: EFSFileSystem[];
  mount_targets: EFSMountTarget[];
  access_points: EFSAccessPoint[];
  truncated?: boolean;
  errors?: Record<string, string>;
}

export interface CFNStack {
  StackId: string;
  StackName: string;
  StackStatus: string;
  StackStatusReason?: string;
  Description?: string;
  CreationTime?: string;
  LastUpdatedTime?: string;
  RoleARN?: string;
  Capabilities?: string[];
  Parameters?: Array<{ ParameterKey: string; ParameterValue: string }>;
  Outputs?: Array<{ OutputKey: string; OutputValue: string; Description?: string; ExportName?: string }>;
}

export interface CFNResource {
  LogicalResourceId: string;
  PhysicalResourceId?: string;
  ResourceType: string;
  ResourceStatus: string;
  ResourceStatusReason?: string;
  Timestamp?: string;
}

export interface CFNEvent {
  EventId: string;
  Timestamp?: string;
  LogicalResourceId: string;
  PhysicalResourceId?: string;
  ResourceType?: string;
  ResourceStatus?: string;
  ResourceStatusReason?: string;
}

export interface CFNChangeSet {
  ChangeSetId: string;
  ChangeSetName: string;
  StackId?: string;
  StackName?: string;
  Status?: string;
  StatusReason?: string;
  ExecutionStatus?: string;
  Description?: string;
  CreationTime?: string;
  Changes?: Array<{
    Action: string;
    LogicalResourceId: string;
    PhysicalResourceId?: string;
    ResourceType: string;
    Replacement?: string;
  }>;
}

export interface CFNOverview {
  stacks: CFNStack[];
  errors?: Record<string, string>;
}

export interface CFNStackDetail {
  stack: CFNStack | null;
  resources: CFNResource[];
  events: CFNEvent[];
  template_body: string;
  change_sets: CFNChangeSet[];
  errors?: Record<string, string>;
}

export const fetchGlueOverview = (region?: string) =>
  apiGet<GlueOverview>(withRegion("/api/console/glue/overview", region));
export const fetchAthenaOverview = (workGroup?: string, region?: string) =>
  apiGet<AthenaOverview>(withRegion(workGroup ? `/api/console/athena/overview?workGroup=${encodeURIComponent(workGroup)}` : "/api/console/athena/overview", region));
export const fetchAthenaResults = (id: string, region?: string) =>
  apiGet<AthenaResultsResp>(withRegion(`/api/console/athena/results?id=${encodeURIComponent(id)}`, region));
export const fetchOpenSearchOverview = (region?: string) =>
  apiGet<OpenSearchOverview>(withRegion("/api/console/opensearch/overview", region));
export const fetchCodeCommitOverview = (region?: string) =>
  apiGet<CodeCommitOverview>(withRegion("/api/console/codecommit/overview", region));
export const fetchCodeCommitRepo = (name: string, branch?: string, path = "/", region?: string) => {
  const sp = new URLSearchParams({ name, path });
  if (branch) sp.set("branch", branch);
  return apiGet<CodeCommitRepoDetail>(withRegion(`/api/console/codecommit/repo?${sp.toString()}`, region));
};
export const fetchCodeCommitFile = (name: string, path: string, commit?: string, region?: string) => {
  const sp = new URLSearchParams({ name, path });
  if (commit) sp.set("commit", commit);
  return apiGet<CodeCommitFileResp>(withRegion(`/api/console/codecommit/file?${sp.toString()}`, region));
};
export const fetchCodeBuildOverview = (region?: string) =>
  apiGet<CodeBuildOverview>(withRegion("/api/console/codebuild/overview", region));
export const fetchCodePipelineOverview = (region?: string) =>
  apiGet<CodePipelineOverview>(withRegion("/api/console/codepipeline/overview", region));
export const fetchBackupOverview = (region?: string) =>
  apiGet<BackupOverview>(withRegion("/api/console/backup/overview", region));
export const fetchEFSOverview = (region?: string) =>
  apiGet<EFSOverview>(withRegion("/api/console/efs/overview", region));
export const fetchCFNOverview = (includeDeleted = false, region?: string) =>
  apiGet<CFNOverview>(withRegion(`/api/console/cloudformation/overview${includeDeleted ? "?includeDeleted=true" : ""}`, region));
export const fetchCFNStackDetail = (name: string, region?: string) =>
  apiGet<CFNStackDetail>(withRegion(`/api/console/cloudformation/stack?name=${encodeURIComponent(name)}`, region));

// --- Milestone 16: Server-Persisted Console Preferences ---
export type ConsoleFavoritesDisplay = "icon-and-text" | "icon-only";
export type ConsoleFavoritesSize = "small" | "large";
export type ConsoleAccountColor =
  | "none"
  | "pink"
  | "purple"
  | "dark-blue"
  | "light-blue"
  | "teal"
  | "green"
  | "yellow"
  | "orange"
  | "red";

export interface HomeWidgetLayout {
  id: string;
  columnSpan: number;
  rowSpan: number;
}

export interface RoleHistoryEntry {
  role_arn: string;
  account_id?: string;
  display_name?: string;
  color?: ConsoleAccountColor;
}

export interface ConsolePreferences {
  theme_mode: "light" | "dark" | "system";
  density_mode: "comfortable" | "compact";
  favorites: string[];
  favorites_display: ConsoleFavoritesDisplay;
  favorites_size: ConsoleFavoritesSize;
  recently_visited: string[];
  account_colors: Record<string, ConsoleAccountColor>;
  home_layout: HomeWidgetLayout[];
  hidden_regions: string[];
  default_region: string;
  role_history: RoleHistoryEntry[];
}

export const fetchConsolePreferences = () => apiGet<ConsolePreferences>("/api/console/preferences");
export const saveConsolePreferences = (patch: Partial<ConsolePreferences>) =>
  apiPut<ConsolePreferences>("/api/console/preferences", patch);

export const ACCOUNT_COLOR_OPTIONS: Array<{ value: ConsoleAccountColor; label: string; hex: string }> = [
  { value: "none", label: "None", hex: "transparent" },
  { value: "pink", label: "Pink", hex: "#e762a3" },
  { value: "purple", label: "Purple", hex: "#8c4fff" },
  { value: "dark-blue", label: "Dark blue", hex: "#0972d3" },
  { value: "light-blue", label: "Light blue", hex: "#38b2e3" },
  { value: "teal", label: "Teal", hex: "#00a1c9" },
  { value: "green", label: "Green", hex: "#1d8102" },
  { value: "yellow", label: "Yellow", hex: "#d49b00" },
  { value: "orange", label: "Orange", hex: "#ec7211" },
  { value: "red", label: "Red", hex: "#d91515" },
];

export const ACCOUNT_COLOR_HEX: Record<ConsoleAccountColor, string> = Object.fromEntries(
  ACCOUNT_COLOR_OPTIONS.map((o) => [o.value, o.hex]),
) as Record<ConsoleAccountColor, string>;

export interface HomeWidgetsResponse {
  region: string;
  cost: {
    current_month_usd: number;
    forecasted_usd: number;
    by_service: Array<{ service: string; usd: number }>;
  };
  health: {
    open_issues: number;
    scheduled_changes: number;
    other_notifications: number;
    items: Array<{ id?: string; title?: string; status?: string; detail?: string }>;
  };
  security: {
    score_percent: number;
    failed_controls: number;
    total_controls: number;
    high_findings: number;
    critical_findings: number;
  };
  alarms: {
    alarm: number;
    ok: number;
    insufficient_data: number;
  };
  denied_events: Array<{
    id?: number;
    service?: string;
    action?: string;
    principal_arn?: string;
    error_code?: string;
    timestamp?: string;
  }>;
}

export function formatAuditAction(ev: { service?: string; action?: string }): string {
  const action = ev.action ?? "";
  if (action.includes(":")) return action;
  return ev.service ? `${ev.service}:${action}` : action;
}

export const fetchHomeWidgets = (region?: string) =>
  apiGet<HomeWidgetsResponse>(withRegion("/api/console/home-widgets", region));

export const fetchAccessPortal = () =>
  apiGet<AccessPortalData>("/api/console/access-portal");

export const fetchAccessPortalCredentials = (body: {
  account_id: string;
  role_arn?: string;
  role_name?: string;
}) => apiPost<AccessPortalCredentials>("/api/console/access-portal/credentials", body);
