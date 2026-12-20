import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { HttpError, SessionExpiredError, shouldRetryQuery } from "../api";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { ConsoleProvider } from "../context/ConsoleContext";

function encodeAuthFailure(payload: Record<string, unknown>): string {
  const b64 = btoa(JSON.stringify(payload));
  return `AccessDenied: Encoded authorization failure message: ${b64}`;
}

describe("M19 403 UX and QueryClient retry policy", () => {
  beforeEach(() => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        if (String(url).includes("/api/console/preferences")) {
          return new Response(JSON.stringify({}), { status: 200 });
        }
        return new Response(JSON.stringify({}), { status: 200 });
      }),
    );
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("never retries 401, 403, 404, or 410 errors, and retries transient errors once", () => {
    expect(shouldRetryQuery(0, new SessionExpiredError())).toBe(false);
    expect(shouldRetryQuery(0, new HttpError(401, "Unauthorized"))).toBe(false);
    expect(shouldRetryQuery(0, new HttpError(403, "Forbidden"))).toBe(false);
    expect(shouldRetryQuery(0, new HttpError(404, "Not Found"))).toBe(false);
    expect(shouldRetryQuery(0, new HttpError(410, "Gone"))).toBe(false);
    expect(shouldRetryQuery(0, new Error("API 403: AccessDenied"))).toBe(false);
    expect(shouldRetryQuery(0, new Error("HTTP 404: missing"))).toBe(false);

    expect(shouldRetryQuery(0, new HttpError(500, "Internal error"))).toBe(true);
    expect(shouldRetryQuery(1, new HttpError(500, "Internal error"))).toBe(false);
    expect(shouldRetryQuery(0, new TypeError("Failed to fetch"))).toBe(true);
    expect(shouldRetryQuery(1, new TypeError("Failed to fetch"))).toBe(false);
  });

  it("renders structured decoded IAM deny alert with STS Decoder action", () => {
    const encoded = encodeAuthFailure({
      allowed: false,
      account: "111111111111",
      principal: "arn:aws:iam::111111111111:role/Restricted",
      action: "ecs:ListClusters",
      resource: "*",
      source: "IdentityPolicy",
      reason: "Explicit deny in policy",
      region: "us-east-1",
    });
    const qc = new QueryClient({ defaultOptions: { queries: { retry: shouldRetryQuery } } });
    window.location.hash = "#ecs/clusters";
    render(
      <QueryClientProvider client={qc}>
        <ConsoleProvider regions={["us-east-1"]}>
          <AccessDeniedAlert errors={{ clusters: encoded }} />
        </ConsoleProvider>
      </QueryClientProvider>,
    );

    expect(screen.getByText("Access denied")).toBeTruthy();
    expect(screen.getByText(/ecs:ListClusters/)).toBeTruthy();
    expect(screen.getByText(/Explicit deny in policy/)).toBeTruthy();
    expect(screen.getByText(/IdentityPolicy/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Decode in STS Decoder" }));
    expect(window.location.hash).toBe("#iam/sts");
  });

  it("returns null when there are no errors", () => {
    const qc = new QueryClient();
    const { container } = render(
      <QueryClientProvider client={qc}>
        <ConsoleProvider regions={["us-east-1"]}>
          <AccessDeniedAlert errors={{}} />
        </ConsoleProvider>
      </QueryClientProvider>,
    );
    expect(container.textContent).toBe("");
  });
});
