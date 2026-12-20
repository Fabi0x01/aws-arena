// @ts-expect-error @types/node is not installed in console-web devDependencies
import fs from "node:fs";
// @ts-expect-error @types/node is not installed in console-web devDependencies
import path from "node:path";
// @ts-expect-error @types/node is not installed in console-web devDependencies
import { fileURLToPath } from "node:url";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  AWS_OFFICIAL_RESOURCE_SVGS,
  AWS_OFFICIAL_SERVICE_SVGS,
  parseSanitizedSvg,
} from "../icons/awsOfficialRegistry";
import { ResourceIcon } from "../icons/ResourceIcons";
import { ServiceIcon } from "../icons/ServiceIcons";
import { SERVICE_CATALOG } from "../serviceCatalog";
import { ConsoleShell } from "../components/ConsoleShell";
import { ConsoleProvider, useConsole } from "../context/ConsoleContext";
import { applyAwsConsoleTheme, resolveEffectiveMode } from "../theme";
import { getHelpContent } from "../helpContent";
import type { CapabilityManifest } from "../capabilities";
import type { SessionInfo } from "../api";
// @ts-expect-error ESM script without .d.ts
import { sanitizeAwsSvg } from "../../../../scripts/sync-aws-icons.mjs";

const mockReset = vi.hoisted(() => vi.fn());
const mockApplyTheme = vi.hoisted(() =>
  vi.fn((_params: { theme: { tokens: Record<string, { light: string; dark: string }> } }) => ({
    reset: mockReset,
  })),
);

vi.mock("@cloudscape-design/components/theming", () => ({
  applyTheme: mockApplyTheme,
}));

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

interface MockMediaQueryList {
  matches: boolean;
  media: string;
  onchange: ((e: MediaQueryListEvent) => void) | null;
  addEventListener: (type: string, listener: (e: MediaQueryListEvent) => void) => void;
  removeEventListener: (type: string, listener: (e: MediaQueryListEvent) => void) => void;
  addListener: (listener: (e: MediaQueryListEvent) => void) => void;
  removeListener: (listener: (e: MediaQueryListEvent) => void) => void;
  dispatchEvent: () => boolean;
  fireChange: (nextMatches: boolean) => void;
}

function installMatchMediaMock(initialDark: boolean): MockMediaQueryList {
  const listeners = new Set<(e: MediaQueryListEvent) => void>();
  const mql: MockMediaQueryList = {
    matches: initialDark,
    media: "(prefers-color-scheme: dark)",
    onchange: null,
    addEventListener: (_type, listener) => {
      listeners.add(listener);
    },
    removeEventListener: (_type, listener) => {
      listeners.delete(listener);
    },
    addListener: (listener) => {
      listeners.add(listener);
    },
    removeListener: (listener) => {
      listeners.delete(listener);
    },
    dispatchEvent: () => true,
    fireChange: (nextMatches: boolean) => {
      mql.matches = nextMatches;
      const evt = { matches: nextMatches, media: mql.media } as MediaQueryListEvent;
      for (const listener of Array.from(listeners)) {
        listener(evt);
      }
      mql.onchange?.(evt);
    },
  };
  Object.defineProperty(window, "matchMedia", {
    writable: true,
    configurable: true,
    value: vi.fn((query: string) => (query === "(prefers-color-scheme: dark)" ? mql : mql)),
  });
  return mql;
}

const TEST_SESSION: SessionInfo = {
  session_id: "s-m16",
  account_id: "111122223333",
  management_account_id: "111122223333",
  regions: ["us-east-1"],
  air_gapped: false,
  principal_arn: "arn:aws:iam::111122223333:role/ArenaAdmin",
  expires_at: "2027-01-01T00:00:00Z",
  cli_env: "export AWS_ENDPOINT_URL=http://localhost:8080",
};

const TEST_MANIFEST: CapabilityManifest = {
  version: 1,
  services: [
    { id: "ec2", display_name: "EC2", protocol: "query", tier: "go-authoritative", operations: [] },
  ],
};

function HelpTriggerHarness() {
  const { openHelp, toggleThemeMode, themeMode, effectiveThemeMode } = useConsole();
  return (
    <div>
      <button type="button" onClick={() => openHelp("ec2", "instances")}>
        Open EC2 Help
      </button>
      <button type="button" onClick={() => toggleThemeMode("system")}>
        Use System Theme
      </button>
      <span data-testid="theme-state">
        {themeMode}:{effectiveThemeMode}
      </span>
    </div>
  );
}

describe("Milestone 16 Theme, AppLayoutToolbar & Contextual Help Drawer", () => {
  beforeEach(() => {
    window.localStorage.clear();
    window.location.hash = "#ec2/instances";
    mockApplyTheme.mockClear();
    mockReset.mockClear();
  });

  afterEach(() => {
    delete document.documentElement.dataset.arenaTheme;
  });

  it("resolves system theme mode via matchMedia and reacts to live OS changes", () => {
    const mql = installMatchMediaMock(true);
    expect(resolveEffectiveMode("system")).toBe("dark");
    expect(resolveEffectiveMode("light")).toBe("light");
    expect(resolveEffectiveMode("dark")).toBe("dark");

    mql.matches = false;
    expect(resolveEffectiveMode("system")).toBe("light");

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <ConsoleProvider regions={["us-east-1"]}>
          <HelpTriggerHarness />
        </ConsoleProvider>
      </QueryClientProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Use System Theme" }));
    expect(document.documentElement.dataset.arenaTheme).toBe("light");
    expect(screen.getByTestId("theme-state")).toHaveTextContent("system:light");

    act(() => {
      mql.fireChange(true);
    });
    expect(document.documentElement.dataset.arenaTheme).toBe("dark");
    expect(screen.getByTestId("theme-state")).toHaveTextContent("system:dark");

    act(() => {
      mql.fireChange(false);
    });
    expect(document.documentElement.dataset.arenaTheme).toBe("light");
    expect(screen.getByTestId("theme-state")).toHaveTextContent("system:light");
  });

  it("applies AWS Visual Refresh primary orange button tokens via Cloudscape applyTheme", () => {
    const cleanup = applyAwsConsoleTheme();
    expect(mockApplyTheme).toHaveBeenCalledTimes(1);
    const callArg = mockApplyTheme.mock.calls[0][0];
    expect(callArg.theme.tokens.colorBackgroundButtonPrimaryDefault).toEqual({
      light: "#ec7211",
      dark: "#ec7211",
    });
    expect(callArg.theme.tokens.colorBackgroundButtonPrimaryHover).toEqual({
      light: "#eb5f07",
      dark: "#eb5f07",
    });
    expect(callArg.theme.tokens.colorBackgroundButtonPrimaryActive).toEqual({
      light: "#d55805",
      dark: "#d55805",
    });
    expect(callArg.theme.tokens.colorTextButtonPrimaryDefault).toEqual({
      light: "#0f141a",
      dark: "#0f141a",
    });
    expect(callArg.theme.tokens.colorTextButtonPrimaryHover).toEqual({
      light: "#0f141a",
      dark: "#0f141a",
    });
    expect(callArg.theme.tokens.colorTextButtonPrimaryActive).toEqual({
      light: "#0f141a",
      dark: "#0f141a",
    });
    cleanup();
    expect(mockReset).toHaveBeenCalledTimes(1);
  });

  it("returns structured contextual help content for known and unknown routes", () => {
    const ec2Help = getHelpContent("ec2", "instances");
    expect(ec2Help.title.length).toBeGreaterThan(0);
    expect(ec2Help.summary.length).toBeGreaterThan(0);
    expect(ec2Help.sections.length).toBeGreaterThan(0);
    expect(ec2Help.sections[0].heading.length).toBeGreaterThan(0);
    expect(ec2Help.sections[0].body.length).toBeGreaterThan(0);
    expect(Array.isArray(ec2Help.links)).toBe(true);

    const fallbackHelp = getHelpContent("unknown", "view");
    expect(fallbackHelp.title.length).toBeGreaterThan(0);
    expect(fallbackHelp.summary.length).toBeGreaterThan(0);
    expect(fallbackHelp.sections.length).toBeGreaterThan(0);
  });

  it("renders HelpPanel drawer inside ConsoleShell AppLayoutToolbar when openHelp is called", () => {
    installMatchMediaMock(false);
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <ConsoleProvider regions={["us-east-1"]}>
          <ConsoleShell
            session={TEST_SESSION}
            manifest={TEST_MANIFEST}
            onRoleChanged={() => {}}
            shellTarget={null}
            onOpenShell={() => {}}
          >
            <HelpTriggerHarness />
          </ConsoleShell>
        </ConsoleProvider>
      </QueryClientProvider>,
    );

    const ec2Help = getHelpContent("ec2", "instances");
    fireEvent.click(screen.getByRole("button", { name: "Open EC2 Help" }));
    expect(screen.getByRole("heading", { name: ec2Help.title })).toBeInTheDocument();
    expect(screen.getByText(ec2Help.summary)).toBeInTheDocument();
  });
});
