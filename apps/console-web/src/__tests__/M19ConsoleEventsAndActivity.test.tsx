import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { SessionInfo } from "../api";
import { AwsTopHeader } from "../components/AwsTopHeader";
import { CloudTrailActivityDrawer } from "../components/CloudTrailActivityDrawer";
import { ConsoleProvider } from "../context/ConsoleContext";
import {
  ConsoleEventsProvider,
  isWriteAction,
  useConsoleEvents,
  type AuditEvent,
} from "../hooks/useConsoleEvents";
import { CloudFormationPage } from "../pages/CloudFormationPage";
import { ECSPage } from "../pages/ECSPage";

class MockEventSource {
  static instances: MockEventSource[] = [];
  url: string;
  closed = false;
  onerror: ((ev: Event) => void) | null = null;
  private listeners = new Map<string, Set<(ev: Event) => void>>();

  constructor(url: string) {
    this.url = url;
    MockEventSource.instances.push(this);
  }

  addEventListener(type: string, listener: (ev: Event) => void) {
    let set = this.listeners.get(type);
    if (!set) {
      set = new Set();
      this.listeners.set(type, set);
    }
    set.add(listener);
  }

  removeEventListener(type: string, listener: (ev: Event) => void) {
    this.listeners.get(type)?.delete(listener);
  }

  close() {
    this.closed = true;
  }

  emit(type: string, payload?: unknown) {
    const set = this.listeners.get(type);
    if (!set) return;
    const ev =
      payload === undefined
        ? new Event(type)
        : new MessageEvent(type, { data: typeof payload === "string" ? payload : JSON.stringify(payload) });
    for (const fn of Array.from(set)) {
      fn(ev);
    }
  }

  triggerError() {
    this.onerror?.(new Event("error"));
  }
}

function makeSession(overrides: Partial<SessionInfo> = {}): SessionInfo {
  return {
    session_id: "sess-1",
    account_id: "111111111111",
    management_account_id: "111111111111",
    accounts: [],
    regions: ["us-east-1"],
    air_gapped: false,
    principal_arn: "arn:aws:iam::111111111111:role/Admin",
    expires_at: "2028-01-01T00:00:00Z",
    cli_env: "",
    ...overrides,
  };
}

function makeAudit(overrides: Partial<AuditEvent> = {}): AuditEvent {
  return {
    id: 1,
    session_id: "sess-1",
    account_id: "111111111111",
    region: "us-east-1",
    service: "s3",
    action: "PutObject",
    principal_arn: "arn:aws:iam::111111111111:role/DevRole",
    source_ip: "10.0.0.1",
    allowed: true,
    timestamp: new Date().toISOString(),
    ...overrides,
  };
}

function EventsProbe() {
  const ctx = useConsoleEvents();
  return (
    <div>
      <span data-testid="sse-status">{ctx.status}</span>
      <span data-testid="event-count">{ctx.events.length}</span>
      <span data-testid="unread-denied">{ctx.unreadDeniedCount}</span>
      <span data-testid="first-id">{ctx.events[0]?.id ?? ""}</span>
      <button type="button" onClick={() => ctx.setDrawerOpen(true)}>
        open-drawer
      </button>
      <button type="button" onClick={() => ctx.setDrawerOpen(false)}>
        close-drawer
      </button>
      <button type="button" onClick={() => ctx.setPaused(!ctx.paused)}>
        toggle-pause
      </button>
      <button type="button" onClick={() => ctx.clearEvents()}>
        clear-events
      </button>
    </div>
  );
}

describe("M19 useConsoleEvents SSE hook & CloudTrail Activity Drawer", () => {
  beforeEach(() => {
    MockEventSource.instances = [];
    vi.stubGlobal("EventSource", MockEventSource);
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        const u = String(url);
        if (u.includes("/api/console/ecs/overview")) {
          return new Response(
            JSON.stringify({ clusters: [], services: [], tasks: [], task_definitions: [] }),
            { status: 200 },
          );
        }
        if (u.includes("/api/console/cloudformation/overview")) {
          return new Response(
            JSON.stringify({
              stacks: [
                {
                  StackId: "arn:aws:cloudformation:us-east-1:111111111111:stack/demo/1",
                  StackName: "demo",
                  StackStatus: "CREATE_IN_PROGRESS",
                },
              ],
            }),
            { status: 200 },
          );
        }
        if (u.includes("/api/console/iam/overview")) {
          return new Response(JSON.stringify({ roles: [] }), { status: 200 });
        }
        if (u.includes("/api/console/home-widgets")) {
          return new Response(JSON.stringify({}), { status: 200 });
        }
        return new Response(JSON.stringify({}), { status: 200 });
      }),
    );
    window.location.hash = "#home";
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("connects to /api/console/events, updates status on connected, and backs off on error", () => {
    vi.useFakeTimers();
    const qc = new QueryClient();
    render(
      <QueryClientProvider client={qc}>
        <ConsoleEventsProvider session={makeSession()}>
          <EventsProbe />
        </ConsoleEventsProvider>
      </QueryClientProvider>,
    );

    expect(MockEventSource.instances).toHaveLength(1);
    expect(MockEventSource.instances[0].url).toBe("/api/console/events");
    expect(screen.getByTestId("sse-status").textContent).toBe("connecting");

    act(() => {
      MockEventSource.instances[0].emit("connected", { session_id: "sess-1" });
    });
    expect(screen.getByTestId("sse-status").textContent).toBe("connected");

    act(() => {
      MockEventSource.instances[0].triggerError();
    });
    expect(MockEventSource.instances[0].closed).toBe(true);
    expect(screen.getByTestId("sse-status").textContent).toBe("reconnecting");

    act(() => {
      vi.advanceTimersByTime(1250);
    });
    expect(MockEventSource.instances).toHaveLength(2);
    act(() => {
      MockEventSource.instances[1].emit("connected", { session_id: "sess-1" });
    });
    expect(screen.getByTestId("sse-status").textContent).toBe("connected");
  });

  it("deduplicates audit events by id, caps ring buffer at 200, and tracks unread denied count", () => {
    const qc = new QueryClient();
    render(
      <QueryClientProvider client={qc}>
        <ConsoleEventsProvider session={makeSession()}>
          <EventsProbe />
        </ConsoleEventsProvider>
      </QueryClientProvider>,
    );
    const es = MockEventSource.instances[0];

    act(() => {
      es.emit("audit", makeAudit({ id: 10, allowed: false, error_code: "AccessDenied" }));
      es.emit("audit", makeAudit({ id: 10, allowed: false, error_code: "AccessDenied" }));
      es.emit("audit", makeAudit({ id: 11, allowed: true }));
    });
    expect(screen.getByTestId("event-count").textContent).toBe("2");
    expect(screen.getByTestId("unread-denied").textContent).toBe("1");
    expect(screen.getByTestId("first-id").textContent).toBe("11");

    // Push past 200 entries
    act(() => {
      for (let i = 100; i < 310; i += 1) {
        es.emit("audit", makeAudit({ id: i, allowed: true }));
      }
    });
    expect(screen.getByTestId("event-count").textContent).toBe("200");
    expect(screen.getByTestId("first-id").textContent).toBe("309");

    // Opening drawer resets unread denied count and suppresses future increments
    fireEvent.click(screen.getByText("open-drawer"));
    expect(screen.getByTestId("unread-denied").textContent).toBe("0");
    act(() => {
      es.emit("audit", makeAudit({ id: 400, allowed: false }));
    });
    expect(screen.getByTestId("unread-denied").textContent).toBe("0");

    // Closing drawer re-enables increments
    fireEvent.click(screen.getByText("close-drawer"));
    act(() => {
      es.emit("audit", makeAudit({ id: 401, allowed: false }));
    });
    expect(screen.getByTestId("unread-denied").textContent).toBe("1");
  });

  it("debounces resource_changed invalidations, skips cloudtrail LookupEvents, and handles resync", () => {
    vi.useFakeTimers();
    const qc = new QueryClient();
    const spy = vi.spyOn(qc, "invalidateQueries");

    render(
      <QueryClientProvider client={qc}>
        <ConsoleEventsProvider session={makeSession()}>
          <EventsProbe />
        </ConsoleEventsProvider>
      </QueryClientProvider>,
    );
    const es = MockEventSource.instances[0];

    act(() => {
      es.emit("resource_changed", {
        session_id: "sess-1",
        service: "cloudtrail",
        operation: "LookupEvents",
        timestamp: new Date().toISOString(),
      });
      vi.advanceTimersByTime(500);
    });
    expect(spy).not.toHaveBeenCalled();

    act(() => {
      es.emit("resource_changed", {
        session_id: "sess-1",
        service: "ecs",
        operation: "CreateCluster",
        timestamp: new Date().toISOString(),
      });
      es.emit("resource_changed", {
        session_id: "sess-1",
        service: "ecs",
        operation: "CreateService",
        timestamp: new Date().toISOString(),
      });
      vi.advanceTimersByTime(200);
    });
    expect(spy).not.toHaveBeenCalled();

    act(() => {
      vi.advanceTimersByTime(150);
    });
    expect(spy).toHaveBeenCalledWith({ queryKey: ["ecs-overview"] });
    const ecsCalls = spy.mock.calls.filter((c) => c[0]?.queryKey?.[0] === "ecs-overview");
    expect(ecsCalls).toHaveLength(1);

    act(() => {
      es.emit("resync", { session_id: "sess-1" });
    });
    expect(spy).toHaveBeenCalledWith({ refetchType: "active" });
  });

  it("closes stream and calls onSessionExpired on session_expired event", () => {
    const qc = new QueryClient();
    const onExpired = vi.fn();
    render(
      <QueryClientProvider client={qc}>
        <ConsoleEventsProvider session={makeSession()} onSessionExpired={onExpired}>
          <EventsProbe />
        </ConsoleEventsProvider>
      </QueryClientProvider>,
    );

    const es = MockEventSource.instances[0];
    act(() => {
      es.emit("session_expired", { session_id: "sess-1", reason: "stopped" });
    });
    expect(es.closed).toBe(true);
    expect(onExpired).toHaveBeenCalledTimes(1);
  });

  it("reopens EventSource when principal_arn or account_id changes on SwitchRole", () => {
    const qc = new QueryClient();
    const { rerender } = render(
      <QueryClientProvider client={qc}>
        <ConsoleEventsProvider session={makeSession()}>
          <EventsProbe />
        </ConsoleEventsProvider>
      </QueryClientProvider>,
    );
    expect(MockEventSource.instances).toHaveLength(1);

    rerender(
      <QueryClientProvider client={qc}>
        <ConsoleEventsProvider
          session={makeSession({
            account_id: "222222222222",
            principal_arn: "arn:aws:iam::222222222222:role/MemberAdmin",
          })}
        >
          <EventsProbe />
        </ConsoleEventsProvider>
      </QueryClientProvider>,
    );
    expect(MockEventSource.instances[0].closed).toBe(true);
    expect(MockEventSource.instances).toHaveLength(2);
    expect(MockEventSource.instances[1].closed).toBe(false);
  });

  it("supports Activity Drawer filters, pause/resume, clear, expand details, and quick navigation links", () => {
    expect(isWriteAction("GetObject")).toBe(false);
    expect(isWriteAction("s3:ListBuckets")).toBe(false);
    expect(isWriteAction("LookupEvents")).toBe(false);
    expect(isWriteAction("Query")).toBe(false);
    expect(isWriteAction("Scan")).toBe(false);
    expect(isWriteAction("SelectObjectContent")).toBe(false);
    expect(isWriteAction("PutObject")).toBe(true);
    expect(isWriteAction("ecs:CreateCluster")).toBe(true);

    const qc = new QueryClient();
    render(
      <QueryClientProvider client={qc}>
        <ConsoleProvider regions={["us-east-1"]}>
          <ConsoleEventsProvider session={makeSession()}>
            <AwsTopHeader
              session={makeSession()}
              manifest={{ version: 1, services: [] }}
              onRoleChanged={() => {}}
              onOpenSwitchRole={() => {}}
              onOpenCloudShell={() => {}}
            />
            <CloudTrailActivityDrawer />
          </ConsoleEventsProvider>
        </ConsoleProvider>
      </QueryClientProvider>,
    );

    const es = MockEventSource.instances[0];
    act(() => {
      es.emit("connected", { session_id: "sess-1" });
      es.emit("audit", makeAudit({ id: 1, service: "s3", action: "ListBuckets", allowed: true }));
      es.emit(
        "audit",
        makeAudit({
          id: 2,
          service: "ecs",
          action: "CreateCluster",
          allowed: false,
          error_code: "AccessDenied",
          deny_reason: "Blocked by Organizations SCP",
          matched_source: "SCP:p-restrict-ecs",
          resource_arns: ["arn:aws:ecs:us-east-1:111111111111:cluster/prod"],
          source_vpce: "vpce-0abc123",
        }),
      );
      es.emit("audit", makeAudit({ id: 3, service: "ec2", action: "RunInstances", allowed: true }));
    });

    // Denied badge visible before opening drawer
    expect(screen.getByTestId("activity-denied-badge").textContent).toBe("1");
    expect(screen.getByTestId("activity-sse-dot").className).toContain("connected");

    // Open drawer via top header Activity button
    fireEvent.click(screen.getByRole("button", { name: "Activity" }));
    expect(screen.queryByTestId("activity-denied-badge")).toBeNull();
    expect(screen.getByRole("region", { name: "CloudTrail Activity" })).toBeInTheDocument();

    expect(screen.getAllByRole("listitem")).toHaveLength(3);

    // Filter: Denied only
    fireEvent.click(screen.getByRole("button", { name: "Denied only" }));
    expect(screen.getAllByRole("listitem")).toHaveLength(1);
    expect(screen.getByText("ecs:CreateCluster")).toBeInTheDocument();

    // Filter: Writes only
    fireEvent.click(screen.getByRole("button", { name: "Writes only" }));
    expect(screen.getAllByRole("listitem")).toHaveLength(2);

    // Filter: All + search
    fireEvent.click(screen.getByRole("button", { name: "All" }));
    fireEvent.change(screen.getByLabelText("Filter activity events"), { target: { value: "cluster/prod" } });
    expect(screen.getAllByRole("listitem")).toHaveLength(1);

    // Expand row to inspect decoded deny details & quick links
    fireEvent.click(screen.getByRole("button", { name: /ecs:CreateCluster/i }));
    expect(screen.getByText("Blocked by Organizations SCP")).toBeInTheDocument();
    expect(screen.getByText("SCP:p-restrict-ecs")).toBeInTheDocument();
    expect(screen.getByText("vpce-0abc123")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "IAM Policy Simulator" }));
    expect(window.location.hash).toBe("#iam/simulator");
    fireEvent.click(screen.getByRole("button", { name: "STS Decoder" }));
    expect(window.location.hash).toBe("#iam/sts");
    fireEvent.click(screen.getByRole("button", { name: "CloudTrail Event History" }));
    expect(window.location.hash).toBe("#cloudtrail/events");

    // Clear search and test Pause/Resume
    fireEvent.change(screen.getByLabelText("Filter activity events"), { target: { value: "" } });
    expect(screen.getAllByRole("listitem")).toHaveLength(3);

    fireEvent.click(screen.getByRole("button", { name: "Pause activity stream" }));
    act(() => {
      es.emit("audit", makeAudit({ id: 4, service: "iam", action: "CreateRole", allowed: true }));
    });
    expect(screen.getAllByRole("listitem")).toHaveLength(3);

    fireEvent.click(screen.getByRole("button", { name: "Resume activity stream" }));
    act(() => {
      es.emit("audit", makeAudit({ id: 5, service: "iam", action: "CreateRole", allowed: true }));
    });
    expect(screen.getAllByRole("listitem")).toHaveLength(4);

    // Clear events
    fireEvent.click(screen.getByRole("button", { name: "Clear activity events" }));
    expect(screen.queryAllByRole("listitem")).toHaveLength(0);
  });

  it("disables ECSPage polling when SSE is connected and falls back to 8000ms when disconnected", () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <ConsoleProvider regions={["us-east-1"]}>
          <ConsoleEventsProvider session={makeSession()}>
            <ECSPage />
          </ConsoleEventsProvider>
        </ConsoleProvider>
      </QueryClientProvider>,
    );

    const getEcsRefetchInterval = () => {
      const q = qc.getQueryCache().getAll().find((x) => x.queryKey[0] === "ecs-overview");
      const obs = (q as unknown as { observers?: Array<{ options?: { refetchInterval?: number | false } }> } | undefined)?.observers;
      return obs?.[0]?.options?.refetchInterval;
    };

    expect(getEcsRefetchInterval()).toBe(8000);

    act(() => {
      MockEventSource.instances[0].emit("connected", { session_id: "sess-1" });
    });
    expect(getEcsRefetchInterval()).toBe(false);
  });

  it("polls CloudFormationPage at 2000ms only while a stack is *_IN_PROGRESS", () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <ConsoleProvider regions={["us-east-1"]}>
          <CloudFormationPage />
        </ConsoleProvider>
      </QueryClientProvider>,
    );

    const q = qc.getQueryCache().getAll().find((x) => x.queryKey[0] === "cfn-overview");
    const opts = (q as unknown as { observers?: Array<{ options?: { refetchInterval?: (query: unknown) => number | false } }> } | undefined)
      ?.observers?.[0]?.options;
    expect(typeof opts?.refetchInterval).toBe("function");

    const intervalFn = opts!.refetchInterval!;
    expect(
      intervalFn({ state: { data: { stacks: [{ StackStatus: "CREATE_IN_PROGRESS" }] } } }),
    ).toBe(2000);
    expect(
      intervalFn({ state: { data: { stacks: [{ StackStatus: "CREATE_COMPLETE" }] } } }),
    ).toBe(false);
    expect(
      intervalFn({ state: { data: { stacks: [{ StackStatus: "ROLLBACK_FAILED" }] } } }),
    ).toBe(false);
  });
});
