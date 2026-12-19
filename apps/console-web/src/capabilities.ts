export interface CapabilityOperation {
  name: string;
  tier: string;
  verified: boolean;
  check_types: string[];
}

export interface CapabilityService {
  id: string;
  display_name: string;
  protocol?: string;
  tier: string;
  operations: CapabilityOperation[];
}

export interface CapabilityManifest {
  version: number;
  services: CapabilityService[];
}

export function supportedServices(manifest?: CapabilityManifest | null): CapabilityService[] {
  if (!manifest?.services) return [];
  return manifest.services.filter((s) => s.tier !== "unsupported" && s.operations.some((op) => op.verified));
}

export function isOperationVerified(manifest: CapabilityManifest | null | undefined, service: string, action: string): boolean {
  if (!manifest?.services) return false;
  const svc = manifest.services.find((s) => s.id.toLowerCase() === service.toLowerCase());
  if (!svc || svc.tier === "unsupported") return false;
  return svc.operations.some((op) => op.name.toLowerCase() === action.toLowerCase() && op.verified && op.tier !== "unsupported");
}
