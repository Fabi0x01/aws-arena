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
  parseSanitizedSvg,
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

  it("sanitizes adversarial SVG XSS payloads via strict allowlist", () => {
    const dirty = [
      '<?xml version="1.0" encoding="UTF-8"?>',
      '<svg/onload=alert(1) width="40" height="40" xmlns="http://www.w3.org/2000/svg">',
      "  <title>Test</title>",
      "  <style>path { fill: url(https://evil.example/track.svg); }</style>",
      "  <script>alert(1)</script >",
      "  <scr<script></script>ipt>alert(2)</script>",
      "  <foreignObject><div>evil</div></foreignObject>",
      '  <animate attributeName="x" values="0;10" onbegin="alert(3)" />',
      '  <animateTransform attributeName="transform" type="rotate" from="0" to="360" />',
      '  <animateMotion path="M0 0 L10 10" />',
      '  <set attributeName="fill" to="red" />',
      '  <meta http-equiv="refresh" content="0;url=https://evil.example" />',
      '  <link rel="stylesheet" href="https://evil.example/a.css" />',
      '  <base href="https://evil.example/" />',
      '  <a/href="javascript:alert(4)"><rect x="1"onload="alert(5)" width="10" height="10"/></a>',
      '  <use/href="https://evil.example/x"/>',
      '  <image href="javascript:alert(6)" width="5" height="5" onerror="bad()" />',
      '  <rect style=background:url(https://evil.example/x) width="4" height="4" />',
      '  <rect style="fill:url(data:image/svg+xml;base64,PHN2Zz4=)" width="4" height="4" />',
      '  <path fill="&#106;avascript:alert(7)" d="M0 0h1v1H0z" />',
      '  <path d="M0 0h10v10H0z" fill="#ED7100" onmouseover="hover()" />',
      "</svg>",
    ].join("\n");

    const clean = sanitizeAwsSvg(dirty);
    expect(clean).not.toMatch(/<script|<style|<foreignObject|<animate|<set|<meta|<link|<base|<use|<image|<a\b/i);
    expect(clean).not.toContain("alert(");
    expect(clean).not.toMatch(/[\s/]on[a-z]+\s*=/i);
    expect(clean).not.toMatch(/style\s*=/i);
    expect(clean).not.toMatch(/(?:xlink:)?href\s*=/i);
    expect(clean).not.toMatch(/https?:\/\/evil\.example/i);
    expect(clean).not.toMatch(/javascript:|vbscript:|data:|url\(/i);
    expect(clean).toContain("<svg");
    expect(clean).toContain('viewBox="0 0 40 40"');
    expect(clean).toContain('fill="#ED7100"');

    // Also verifies replaceDarkFills converts monochrome light-bg fills to currentColor
    const lightBg = '<svg width="48" height="48"><path d="M0 0h1v1H0z" fill="#232F3D"/><path d="M1 1h1v1H1z" fill="#232F3E"/><path d="M2 2h1v1H2z" fill="#242F3E"/></svg>';
    const themed = sanitizeAwsSvg(lightBg, { replaceDarkFills: true });
    expect(themed).not.toMatch(/#(?:232f3d|232f3e|242f3e)/i);
    expect(themed).toContain('fill="currentColor"');

    // Defense-in-depth runtime guard in parseSanitizedSvg
    expect(parseSanitizedSvg('<svg/onload=alert(1) viewBox="0 0 10 10"><path d="M0 0"/></svg>').innerHtml).toBe("");
    expect(parseSanitizedSvg('<svg viewBox="0 0 10 10"><style>a{}</style></svg>').innerHtml).toBe("");
  });

  it("contains only allowlisted sanitized SVG files with theme-safe fills in aws-official/", () => {
    expect(fs.existsSync(OFFICIAL_ICONS_DIR)).toBe(true);
    const files = fs
      .readdirSync(OFFICIAL_ICONS_DIR)
      .filter((f: string) => f.endsWith(".svg"))
      .sort();
    expect(files.length).toBeGreaterThanOrEqual(SERVICE_CATALOG.length);

    const expectedCurrentColor = [
      "res-athena-query.svg",
      "res-build-project.svg",
      "res-dashboard.svg",
      "res-detector.svg",
      "res-git-branch.svg",
      "res-git-repo.svg",
      "res-glue-table.svg",
      "res-group.svg",
      "res-metric.svg",
      "res-pipeline.svg",
      "res-scp.svg",
      "res-secret.svg",
      "res-sg.svg",
      "res-stream.svg",
      "res-user-pool.svg",
      "res-user.svg",
    ];

    for (const file of files) {
      const content = fs.readFileSync(path.join(OFFICIAL_ICONS_DIR, file), "utf8");
      expect(content, `${file} contains disallowed tag`).not.toMatch(
        /<(?:script|style|foreignObject|animate|set|use|image|meta|link|base|iframe|embed|object|a\b)/i,
      );
      expect(content, `${file} contains inline event handler`).not.toMatch(/[\s/]on[a-z]+\s*=/i);
      expect(content, `${file} contains style attr`).not.toMatch(/\bstyle\s*=/i);
      expect(content, `${file} contains external href`).not.toMatch(
        /\b(?:xlink:)?href\s*=\s*["']\s*https?:/i,
      );
      expect(content, `${file} contains dangerous URI or url(`).not.toMatch(
        /javascript:|vbscript:|data:|url\(/i,
      );
      expect(content, `${file} contains hardcoded dark light-bg fill`).not.toMatch(
        /#(?:232f3d|232f3e|242f3e)\b/i,
      );
      if (expectedCurrentColor.includes(file)) {
        expect(content, `${file} should use currentColor`).toContain('fill="currentColor"');
      }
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
