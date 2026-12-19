import type { CapabilityManifest } from "./capabilities";

export class SessionExpiredError extends Error {
  constructor() {
    super("session_expired");
  }
}

export interface SessionInfo {
  session_id: string;
  account_id: string;
  regions: string[];
  air_gapped: boolean;
  principal_arn: string;
  expires_at: string;
  cli_env: string;
}

export async function apiGet<T>(path: string): Promise<T> {
  const res = await fetch(path, { credentials: "same-origin" });
  if (res.status === 410) {
    throw new SessionExpiredError();
  }
  if (!res.ok) {
    throw new Error(`API ${res.status}: ${await res.text()}`);
  }
  return (await res.json()) as T;
}

export const fetchCapabilities = () => apiGet<CapabilityManifest>("/api/console/capabilities");
export const fetchSession = () => apiGet<SessionInfo>("/api/console/session");
export const fetchHomeCounts = () => apiGet<Record<string, number>>("/api/console/home");
