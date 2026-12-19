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
