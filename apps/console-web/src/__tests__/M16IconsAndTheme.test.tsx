// @ts-expect-error @types/node is not installed in console-web devDependencies
import fs from "node:fs";
// @ts-expect-error @types/node is not installed in console-web devDependencies
import path from "node:path";
// @ts-expect-error @types/node is not installed in console-web devDependencies
import { fileURLToPath } from "node:url";
import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import {
  AWS_OFFICIAL_RESOURCE_SVGS,
  AWS_OFFICIAL_SERVICE_SVGS,
} from "../icons/awsOfficialRegistry";
import { ResourceIcon } from "../icons/ResourceIcons";
import { ServiceIcon } from "../icons/ServiceIcons";
import { SERVICE_CATALOG } from "../serviceCatalog";
// @ts-expect-error ESM script without .d.ts
import { sanitizeAwsSvg } from "../../../../scripts/sync-aws-icons.mjs";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const OFFICIAL_ICONS_DIR = path.resolve(__dirname, "../icons/aws-official");

const CORE_RESOURCE_TYPES = [
  "vpc",
  "subnet",
  "route-table",
  "igw",
  "nat",
  "eip",
  "peering",
  "vpce",
  "sg",
  "nacl",
  "instance",
  "volume",
  "snapshot",
  "bucket",
  "object",
  "key",
  "user",
  "group",
  "role",
  "policy",
  "instance-profile",
  "function",
  "event-source",
  "alb",
  "target-group",
  "api",
  "distribution",
  "user-pool",
  "table",
  "db-instance",
  "cache-cluster",
  "queue",
  "topic",
  "event-bus",
  "rule",
  "state-machine",
  "stream",
  "repository",
  "cluster",
  "service",
  "task",
  "nodegroup",
  "account",
  "ou",
  "scp",
  "guardrail",
  "parameter",
  "secret",
  "log-group",
  "metric",
  "trail",
  "alarm",
  "dashboard",
  "config-rule",
  "detector",
  "finding",
  "trace",
  "xray-group",
  "hosted-zone",
  "dns-record",
  "health-check",
  "certificate",
  "web-acl",
  "ip-set",
  "launch-template",
  "asg",
  "tgw",
  "tgw-attachment",
  "tgw-rtb",
  "glue-database",
  "glue-table",
  "glue-crawler",
  "glue-job",
  "athena-workgroup",
  "athena-query",
  "opensearch-domain",
  "git-repo",
  "git-branch",
  "build-project",
  "pipeline",
  "backup-vault",
  "backup-plan",
  "backup-job",
  "file-system",
  "mount-target",
  "access-point",
  "cfn-stack",
  "cfn-changeset",
];

describe("Milestone 16 Official AWS Architecture Icons (07312026)", () => {
  it("provides a unique official SVG for every service in SERVICE_CATALOG", () => {
    const seen = new Map<string, string>();
    for (const svc of SERVICE_CATALOG) {
      const svg = AWS_OFFICIAL_SERVICE_SVGS[svc.id];
      expect(svg, `missing official SVG for service ${svc.id}`).toBeTruthy();
      expect(svg).toContain("<svg");
      expect(svg).toContain("viewBox=");
      const prev = seen.get(svg);
      expect(prev, `service ${svc.id} duplicates SVG of ${prev}`).toBeUndefined();
      seen.set(svg, svc.id);
    }

    expect(AWS_OFFICIAL_SERVICE_SVGS.ec2).not.toBe(AWS_OFFICIAL_SERVICE_SVGS.autoscaling);
    expect(AWS_OFFICIAL_SERVICE_SVGS.cloudfront).not.toBe(AWS_OFFICIAL_SERVICE_SVGS.route53);
    expect(AWS_OFFICIAL_SERVICE_SVGS.efs).toBeTruthy();
    expect(AWS_OFFICIAL_SERVICE_SVGS.ebs).toBeTruthy();
    expect(AWS_OFFICIAL_SERVICE_SVGS.efs).not.toBe(AWS_OFFICIAL_SERVICE_SVGS.ebs);
  });

  it("provides an official SVG for every ResourceIconType", () => {
    for (const resType of CORE_RESOURCE_TYPES) {
      const svg = AWS_OFFICIAL_RESOURCE_SVGS[resType];
      expect(svg, `missing official SVG for resource ${resType}`).toBeTruthy();
      expect(svg).toContain("<svg");
      expect(svg).toContain("viewBox=");
    }
  });

  it("sanitizes untrusted SVG payloads by stripping scripts, event handlers, foreignObject, and external/js links", () => {
    const dirty = [
      '<?xml version="1.0" encoding="UTF-8"?>',
      '<svg width="40" height="40" xmlns="http://www.w3.org/2000/svg" onload="x()">',
      "  <title>Test</title>",
      "  <script>alert(1)</script>",
      '  <SCRIPT type="text/javascript">alert(2)</SCRIPT>',
      "  <foreignObject><div>evil</div></foreignObject>",
      '  <a href="https://evil.example/x" xlink:href="http://evil.example/y"><rect width="10" height="10" onclick="boom()"/></a>',
      '  <image href="javascript:alert(3)" width="5" height="5" onerror="bad()" />',
      '  <use xlink:href="javascript:void(0)" />',
      '  <path d="M0 0h10v10H0z" fill="#ED7100" onmouseover="hover()" />',
      "</svg>",
    ].join("\n");

    const clean = sanitizeAwsSvg(dirty);
    expect(clean).not.toMatch(/<script/i);
    expect(clean).not.toContain("alert(1)");
    expect(clean).not.toContain("alert(2)");
    expect(clean).not.toMatch(/\bon[a-z]+\s*=/i);
    expect(clean).not.toMatch(/<foreignObject/i);
    expect(clean).not.toMatch(/https?:\/\/evil\.example/i);
    expect(clean).not.toMatch(/javascript:/i);
    expect(clean).toContain("<svg");
    expect(clean).toContain('viewBox="0 0 40 40"');
    expect(clean).toContain('fill="#ED7100"');
  });

  it("contains only sanitized official SVG files on disk in aws-official/", () => {
    expect(fs.existsSync(OFFICIAL_ICONS_DIR)).toBe(true);
    const files = fs
      .readdirSync(OFFICIAL_ICONS_DIR)
      .filter((f: string) => f.endsWith(".svg"))
      .sort();
    expect(files.length).toBeGreaterThanOrEqual(SERVICE_CATALOG.length);

    for (const file of files) {
      const content = fs.readFileSync(path.join(OFFICIAL_ICONS_DIR, file), "utf8");
      expect(content, `${file} contains <script`).not.toMatch(/<script/i);
      expect(content, `${file} contains inline event handler`).not.toMatch(/\bon[a-z]+\s*=/i);
      expect(content, `${file} contains <foreignObject`).not.toMatch(/<foreignObject/i);
      expect(content, `${file} contains external href`).not.toMatch(
        /\b(?:xlink:)?href\s*=\s*["']\s*https?:/i,
      );
      expect(content, `${file} missing <svg`).toContain("<svg");
      expect(content, `${file} missing viewBox`).toContain("viewBox=");
    }
  });

  it("renders ServiceIcon and ResourceIcon with official SVG markup and preserved classes", () => {
    const svc = render(<ServiceIcon id="ec2" size="md" />);
    const svcSvg = svc.container.querySelector("svg.aws-svc-icon.md");
    expect(svcSvg).toBeInTheDocument();
    expect(svcSvg).toHaveAttribute("width", "28");
    expect(svcSvg).toHaveAttribute("height", "28");
    expect(svcSvg).toHaveAttribute("aria-hidden", "true");
    expect(svcSvg?.innerHTML).toContain("ED7100");
    svc.unmount();

    const res = render(<ResourceIcon type="bucket" size={18} />);
    const resSvg = res.container.querySelector("svg.aws-res-icon");
    expect(resSvg).toBeInTheDocument();
    expect(resSvg).toHaveAttribute("width", "18");
    expect(resSvg).toHaveAttribute("height", "18");
    expect(resSvg).toHaveAttribute("aria-hidden", "true");
    expect(resSvg?.innerHTML).toContain("7AA116");
    res.unmount();

    // Fallback for unknown keys still renders cleanly without throwing
    const unknownSvc = render(<ServiceIcon id="nonexistent-service" size="sm" label="Unknown" />);
    const unknownSvg = unknownSvc.container.querySelector("svg.aws-svc-icon.sm");
    expect(unknownSvg).toBeInTheDocument();
    expect(unknownSvg).toHaveAttribute("role", "img");
    expect(unknownSvg).toHaveAttribute("aria-label", "Unknown");
    unknownSvc.unmount();
  });
});
