import { describe, expect, it } from "vitest";
import { isOperationVerified, supportedServices, type CapabilityManifest } from "../capabilities";

const manifest: CapabilityManifest = {
  version: 1,
  services: [
    {
      id: "iam",
      display_name: "IAM",
      tier: "go-authoritative",
      operations: [{ name: "CreateRole", tier: "go-authoritative", verified: true, check_types: [] }],
    },
    {
      id: "organizations",
      display_name: "Organizations",
      tier: "unsupported",
      operations: [{ name: "CreateAccount", tier: "unsupported", verified: false, check_types: [] }],
    },
  ],
};

describe("CapabilityGuard", () => {
  it("exposes only verified supported services and operations", () => {
    expect(isOperationVerified(manifest, "iam", "CreateRole")).toBe(true);
    expect(isOperationVerified(manifest, "organizations", "CreateAccount")).toBe(false);
    expect(isOperationVerified(manifest, "s3", "UnknownOp")).toBe(false);

    const svcs = supportedServices(manifest);
    expect(svcs.map((s) => s.id)).toEqual(["iam"]);
  });
});
