import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";
import { AwsTopHeader } from "../components/AwsTopHeader";
import { ConsoleProvider } from "../context/ConsoleContext";
import type { CapabilityManifest } from "../capabilities";
import type { SessionInfo } from "../api";

const SESSION: SessionInfo = {
  session_id: "s-ui",
  account_id: "111122223333",
  management_account_id: "111122223333",
  regions: ["us-east-1", "sa-east-1"],
  air_gapped: false,
  principal_arn: "arn:aws:iam::111122223333:role/ArenaAdmin",
  expires_at: "2027-01-01T00:00:00Z",
  cli_env: "export AWS_ENDPOINT_URL=http://localhost:8080",
};

const MANIFEST: CapabilityManifest = {
  version: 1,
  services: [
    { id: "iam", display_name: "IAM", protocol: "query", tier: "go-authoritative", operations: [{ name: "ListUsers", tier: "go-authoritative", verified: true, check_types: [] }] },
    { id: "vpc", display_name: "VPC", protocol: "query", tier: "go-authoritative", operations: [{ name: "CreateVpc", tier: "go-authoritative", verified: true, check_types: [] }] },
    { id: "ec2", display_name: "EC2", protocol: "query", tier: "go-authoritative", operations: [{ name: "RunInstances", tier: "docker-dataplane", verified: true, check_types: [] }] },
    { id: "s3", display_name: "S3", protocol: "rest-xml", tier: "emulator-native-dataplane", operations: [{ name: "ListBuckets", tier: "emulator-native-dataplane", verified: true, check_types: [] }] },
    { id: "kms", display_name: "KMS", protocol: "json-1.1", tier: "emulator-native-dataplane", operations: [{ name: "ListKeys", tier: "emulator-native-dataplane", verified: true, check_types: [] }] },
  ],
};

function renderHeader() {
  const qc = new QueryClient();
  return render(
    <QueryClientProvider client={qc}>
      <ConsoleProvider regions={SESSION.regions}>
        <AwsTopHeader
          session={SESSION}
          manifest={MANIFEST}
          onRoleChanged={() => {}}
          onOpenSwitchRole={() => {}}
          onOpenCloudShell={() => {}}
        />
      </ConsoleProvider>
    </QueryClientProvider>,
  );
}

describe("AwsTopHeader", () => {
  beforeEach(() => {
    window.localStorage.clear();
    window.location.hash = "#home";
  });

  it("opens Services mega-menu and pins/unpins favorites in the Favorites bar", () => {
    renderHeader();
    fireEvent.click(screen.getByRole("button", { name: /^Services$/i }));
    expect(screen.getByRole("dialog", { name: /All services/i })).toBeInTheDocument();

    const favNav = screen.getByRole("navigation", { name: /Favorite services/i });
    expect(favNav).not.toHaveTextContent("KMS");

    fireEvent.click(screen.getByRole("button", { name: /Add Key Management Service \(KMS\) to favorites/i }));
    expect(favNav).toHaveTextContent("KMS");
  });

  it("focuses Unified Search on Alt+S and finds deep-linked features", () => {
    renderHeader();
    fireEvent.keyDown(window, { key: "s", altKey: true });
    const input = screen.getByRole("textbox", { name: /Search for services/i });
    fireEvent.change(input, { target: { value: "policy simulator" } });
    expect(screen.getByText(/IAM > Policy simulator/i)).toBeInTheDocument();
  });

  it("toggles Light/Dark theme mode from Settings popover", () => {
    renderHeader();
    fireEvent.click(screen.getByRole("button", { name: /Settings/i }));
    fireEvent.click(screen.getByRole("button", { name: /Dark mode/i }));
    expect(document.documentElement.dataset.arenaTheme).toBe("dark");
    fireEvent.click(screen.getByRole("button", { name: /Light mode/i }));
    expect(document.documentElement.dataset.arenaTheme).toBe("light");
  });

  it("formats 12-digit Account ID with hyphens in Account menu", () => {
    renderHeader();
    expect(screen.getByText(/ArenaAdmin @ 1111-2222-3333/)).toBeInTheDocument();
  });
});
