import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import App from "../App";
import { SessionExpiredError } from "../api";

vi.mock("../api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api")>();
  return {
    ...actual,
    fetchSession: vi.fn(async () => ({
      session_id: "s-1",
      account_id: "111111111111",
      regions: ["us-east-1"],
      air_gapped: false,
      principal_arn: "arn:aws:iam::111111111111:role/ArenaAdmin",
      expires_at: "2027-01-01T00:00:00Z",
      cli_env: "",
    })),
    fetchCapabilities: vi.fn(async () => ({ version: "1", services: [] })),
    fetchHomeCounts: vi.fn(async () => ({ iam: 0, vpc: 0, ec2: 0, ebs: 0, s3: 0, kms: 0 })),
  };
});

describe("App mid-session expiry", () => {
  it("renders SessionExpired when any cached query fails with SessionExpiredError", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <App />
      </QueryClientProvider>
    );

    await screen.findByRole("heading", { name: /Console Home/i });

    await act(async () => {
      await qc.fetchQuery({
        queryKey: ["subpage-probe"],
        queryFn: async () => {
          throw new SessionExpiredError();
        },
      }).catch(() => {});
    });

    expect(await screen.findByRole("heading", { name: /session expired/i })).toBeInTheDocument();
  });
});
