import type { CapabilityManifest } from "./capabilities";

export class SessionExpiredError extends Error {
  constructor() {
    super("session_expired");
  }
}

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
  accounts?: AccountOption[];
  regions: string[];
  air_gapped: boolean;
  principal_arn: string;
  expires_at: string;
  cli_env: string;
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

export async function apiGet<T>(path: string): Promise<T> {
  const res = await fetch(path, { credentials: "same-origin" });
  if (res.status === 410) throw new SessionExpiredError();
  if (!res.ok) throw new Error(`API ${res.status}: ${await res.text()}`);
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
  if (!res.ok) throw new Error((data as { error?: string })?.error || `HTTP ${res.status}`);
  return data as T;
}

export const fetchCapabilities = () => apiGet<CapabilityManifest>("/api/console/capabilities");
export const fetchSession = () => apiGet<SessionInfo>("/api/console/session");
export const fetchHomeCounts = () => apiGet<Record<string, number>>("/api/console/home");

export const switchRole = (
  role_arn: string,
  session_name = "console-user",
  external_id = "",
  from_management = false
) =>
  apiPost<{ principal_arn: string; account_id: string }>("/api/console/switch-role", {
    role_arn,
    session_name,
    external_id,
    from_management,
  });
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
}

export interface LoadBalancer {
  LoadBalancerArn: string;
  LoadBalancerName: string;
  DNSName: string;
  Type: string;
  Scheme: string;
  VpcId: string;
  State: string;
}

export interface TargetHealthDesc {
  target_id: string;
  port: number;
  state: string;
  reason: string;
  description: string;
}

export interface TargetGroup {
  TargetGroupArn: string;
  TargetGroupName: string;
  Protocol: string;
  Port: number;
  VpcId: string;
  health?: TargetHealthDesc[];
}

export interface ELBListener {
  ListenerArn: string;
  LoadBalancerArn: string;
  Port: number;
  Protocol: string;
}

export interface ELBRule {
  RuleArn: string;
  ListenerArn: string;
  Priority: number;
}

export interface ELBv2Overview {
  load_balancers: LoadBalancer[];
  target_groups: TargetGroup[];
  listeners: ELBListener[];
  rules: ELBRule[];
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

export const fetchLambdaFunctions = () => apiGet<LambdaOverview>("/api/console/lambda/functions");
export const createLambdaFunction = (body: {
  function_name: string;
  runtime: string;
  handler: string;
  role: string;
  code_text: string;
  subnet_ids?: string[];
  security_group_ids?: string[];
}) => apiPost<LambdaFunction>("/api/console/lambda/functions", body);
export const invokeLambdaFunction = (name: string, payload: string) =>
  apiPost<{ status_code: number; payload: string }>(`/api/console/lambda/functions/${encodeURIComponent(name)}/invoke`, { payload });
export const deleteLambdaFunction = (name: string) =>
  apiPost(`/api/console/lambda/functions/${encodeURIComponent(name)}/delete`);

export const fetchELBv2Overview = () => apiGet<ELBv2Overview>("/api/console/elbv2/overview");
export const createLoadBalancer = (body: { name: string; type: string; scheme: string; subnet_ids: string[]; security_group_ids: string[] }) =>
  apiPost("/api/console/elbv2/load-balancers", body);

export const fetchEdgeOverview = () => apiGet<EdgeOverview>("/api/console/edge/overview");

export const fetchDataOverview = () => apiGet<DataOverview>("/api/console/data/overview");
export const attachTCPProxy = (body: {
  kind: string;
  resource_id: string;
  subnet_id: string;
  security_group_ids: string[];
  listen_port: number;
  upstream_addr: string;
  host_port: number;
}) => apiPost<TCPProxyRecord>("/api/console/data/tcp-proxy/attach", body);
export const setTCPProxyHostPort = (id: string, host_port: number) =>
  apiPost<TCPProxyRecord>("/api/console/data/tcp-proxy/host-port", { id, host_port });

export const fetchOpsOverview = (service = "", action = "") => {
  const qs = new URLSearchParams();
  if (service) qs.set("service", service);
  if (action) qs.set("action", action);
  const q = qs.toString();
  return apiGet<OpsOverview>(`/api/console/ops/overview${q ? `?${q}` : ""}`);
};
