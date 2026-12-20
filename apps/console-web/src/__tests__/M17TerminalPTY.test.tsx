import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { SessionInfo } from "../api";
import type { CapabilityManifest } from "../capabilities";
import { CloudShellDrawer } from "../components/CloudShellDrawer";
import { ConsoleShell } from "../components/ConsoleShell";
import { ConsoleProvider, useConsole } from "../context/ConsoleContext";

interface FakeTerminalInstance {
  cols: number;
  rows: number;
  writes: Array<string | Uint8Array>;
  dataHandlers: Array<(data: string) => void>;
  open: ReturnType<typeof vi.fn>;
  loadAddon: ReturnType<typeof vi.fn>;
  write: ReturnType<typeof vi.fn>;
  onData: ReturnType<typeof vi.fn>;
  dispose: ReturnType<typeof vi.fn>;
  emitData: (data: string) => void;
}

const fakeTerminals: FakeTerminalInstance[] = [];
const fakeFitCalls: Array<ReturnType<typeof vi.fn>> = [];

vi.mock("@xterm/xterm", () => ({
  Terminal: class MockTerminal {
    cols = 80;
    rows = 12;
    writes: Array<string | Uint8Array> = [];
    dataHandlers: Array<(data: string) => void> = [];
    open = vi.fn();
    loadAddon = vi.fn();
    write = vi.fn((data: string | Uint8Array) => {
      this.writes.push(data);
    });
    onData = vi.fn((cb: (data: string) => void) => {
      this.dataHandlers.push(cb);
      return { dispose: vi.fn() };
    });
    dispose = vi.fn();

    constructor(opts?: { cols?: number; rows?: number }) {
      if (opts?.cols) this.cols = opts.cols;
      if (opts?.rows) this.rows = opts.rows;
      fakeTerminals.push(this);
    }

    emitData(data: string) {
      for (const cb of this.dataHandlers) {
        cb(data);
      }
    }
  },
}));

vi.mock("@xterm/addon-fit", () => ({
  FitAddon: class MockFitAddon {
    fit = vi.fn();
    constructor() {
      fakeFitCalls.push(this.fit);
    }
  },
}));

class MockWebSocket {
  static CONNECTING = 0;
  static OPEN = 1;
  static CLOSING = 2;
  static CLOSED = 3;
  static instances: MockWebSocket[] = [];

  url: string;
  binaryType = "blob";
  readyState = MockWebSocket.CONNECTING;
  sent: Array<string | Uint8Array | ArrayBuffer> = [];
  close = vi.fn((_code?: number) => {
    this.readyState = MockWebSocket.CLOSED;
  });
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: unknown }) => void) | null = null;
  onerror: (() => void) | null = null;
  onclose: ((ev: { code: number }) => void) | null = null;

  constructor(url: string) {
    this.url = url;
    MockWebSocket.instances.push(this);
  }

  send(data: string | Uint8Array | ArrayBuffer) {
    this.sent.push(data);
  }

  simulateOpen() {
    this.readyState = MockWebSocket.OPEN;
  }

  simulateMessage(data: unknown) {
    this.onmessage?.({ data });
  }
}

class MockResizeObserver {
  static instances: MockResizeObserver[] = [];
  cb: ResizeObserverCallback;
  observe = vi.fn();
  unobserve = vi.fn();
  disconnect = vi.fn();

  constructor(cb: ResizeObserverCallback) {
    this.cb = cb;
    MockResizeObserver.instances.push(this);
  }

  trigger() {
    this.cb([], this as unknown as ResizeObserver);
  }
}

const SESSION: SessionInfo = {
  session_id: "s-m17",
  account_id: "111122223333",
  management_account_id: "111122223333",
  regions: ["us-east-1", "eu-west-1"],
  air_gapped: false,
  principal_arn: "arn:aws:iam::111122223333:role/ArenaAdmin",
  expires_at: "2027-01-01T00:00:00Z",
  cli_env: "export AWS_ENDPOINT_URL=http://localhost:8080",
};

const MANIFEST: CapabilityManifest = {
  version: 1,
  services: [],
};

function RegionSwitcherButton({ region }: { region: string }) {
  const { setActiveRegion } = useConsole();
  return (
    <button type="button" onClick={() => setActiveRegion(region)}>
      Switch to {region}
    </button>
  );
}

describe("M17 CloudShellDrawer binary PTY & FitAddon", () => {
  beforeEach(() => {
    fakeTerminals.length = 0;
    fakeFitCalls.length = 0;
    MockWebSocket.instances.length = 0;
    MockResizeObserver.instances.length = 0;
    window.localStorage.clear();
    window.location.hash = "#home";
    vi.stubGlobal("WebSocket", MockWebSocket);
    vi.stubGlobal("ResizeObserver", MockResizeObserver);
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue({
        ok: true,
        status: 200,
        json: async () => ({}),
      }),
    );
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("streams Ctrl+C, Tab, and Up arrow immediately as binary Uint8Array frames without local echo", () => {
    render(
      <CloudShellDrawer
        open
        targetPath="/ws/terminal/cloudshell?region=eu-west-1"
        title="CloudShell"
        onClose={() => {}}
      />,
    );

    expect(MockWebSocket.instances).toHaveLength(1);
    const ws = MockWebSocket.instances[0];
    const term = fakeTerminals[0];

    expect(ws.binaryType).toBe("arraybuffer");
    expect(ws.url).toContain("/ws/terminal/cloudshell?");
    expect(ws.url).toContain("region=eu-west-1");
    expect(ws.url).toContain("rows=12");
    expect(ws.url).toContain("cols=80");
    expect(term.loadAddon).toHaveBeenCalledTimes(1);

    ws.simulateOpen();
    const decoder = new TextDecoder();

    act(() => {
      term.emitData("\x03");
      term.emitData("\t");
      term.emitData("\x1b[A");
    });

    expect(ws.sent).toHaveLength(3);
    for (const frame of ws.sent) {
      expect(ArrayBuffer.isView(frame)).toBe(true);
      expect(Object.prototype.toString.call(frame)).toBe("[object Uint8Array]");
    }
    expect(decoder.decode(ws.sent[0] as Uint8Array)).toBe("\x03");
    expect(decoder.decode(ws.sent[1] as Uint8Array)).toBe("\t");
    expect(decoder.decode(ws.sent[2] as Uint8Array)).toBe("\x1b[A");
    // Zero local echo
    expect(term.write).not.toHaveBeenCalled();
  });

  it("writes incoming binary ArrayBuffer frames directly to xterm", () => {
    render(
      <CloudShellDrawer
        open
        targetPath="/ws/terminal/cloudshell"
        title="CloudShell"
        onClose={() => {}}
      />,
    );

    const ws = MockWebSocket.instances[0];
    const term = fakeTerminals[0];
    const payload = new TextEncoder().encode("aws-cli/2.19.0\r\n");

    act(() => {
      ws.simulateMessage(payload.buffer);
    });

    expect(term.writes).toHaveLength(1);
    expect(ArrayBuffer.isView(term.writes[0])).toBe(true);
    expect(Object.prototype.toString.call(term.writes[0])).toBe("[object Uint8Array]");
    expect(new TextDecoder().decode(term.writes[0] as Uint8Array)).toBe("aws-cli/2.19.0\r\n");
  });

  it("sends JSON resize control frame on Maximize toggle and ResizeObserver trigger", () => {
    render(
      <CloudShellDrawer
        open
        targetPath="/ws/terminal/cloudshell"
        title="CloudShell"
        onClose={() => {}}
      />,
    );

    const ws = MockWebSocket.instances[0];
    const term = fakeTerminals[0];
    const ro = MockResizeObserver.instances[0];
    ws.simulateOpen();

    term.cols = 132;
    term.rows = 30;
    fireEvent.click(screen.getByRole("button", { name: /maximize/i }));

    expect(ws.sent).toContainEqual(JSON.stringify({ type: "resize", cols: 132, rows: 30 }));
    expect(fakeFitCalls[0].mock.calls.length).toBeGreaterThanOrEqual(2);

    term.cols = 160;
    term.rows = 44;
    act(() => {
      ro.trigger();
    });

    expect(ws.sent).toContainEqual(JSON.stringify({ type: "resize", cols: 160, rows: 44 }));
  });

  it("clears handlers, closes WebSocket with 1000, and disconnects ResizeObserver on unmount", () => {
    const { unmount } = render(
      <CloudShellDrawer
        open
        targetPath="/ws/terminal/cloudshell"
        title="CloudShell"
        onClose={() => {}}
      />,
    );

    const ws = MockWebSocket.instances[0];
    const ro = MockResizeObserver.instances[0];
    const term = fakeTerminals[0];
    ws.onopen = () => {};

    unmount();

    expect(ws.onopen).toBeNull();
    expect(ws.onmessage).toBeNull();
    expect(ws.onerror).toBeNull();
    expect(ws.onclose).toBeNull();
    expect(ws.close).toHaveBeenCalledTimes(1);
    expect(ws.close).toHaveBeenCalledWith(1000);
    expect(ro.disconnect).toHaveBeenCalledTimes(1);
    expect(term.dispose).toHaveBeenCalledTimes(1);
  });

  it("does not crash when fitAddon.fit() throws during mount, resize, or maximize", () => {
    const { unmount } = render(
      <CloudShellDrawer
        open
        targetPath="/ws/terminal/cloudshell"
        title="CloudShell"
        onClose={() => {}}
      />,
    );

    const fitMock = fakeFitCalls[0];
    fitMock.mockImplementation(() => {
      throw new Error("layout unavailable");
    });

    const ro = MockResizeObserver.instances[0];
    expect(() => {
      act(() => {
        ro.trigger();
      });
    }).not.toThrow();
    expect(() => {
      fireEvent.click(screen.getByRole("button", { name: /maximize/i }));
    }).not.toThrow();
    unmount();
  });

  it("ConsoleShell passes ?region=<activeRegion> and reconnects on region or role change", () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const shellTarget = { path: "/ws/terminal/cloudshell", title: "CloudShell" };

    const { rerender } = render(
      <QueryClientProvider client={qc}>
        <ConsoleProvider regions={SESSION.regions}>
          <ConsoleShell
            session={SESSION}
            manifest={MANIFEST}
            onRoleChanged={() => {}}
            shellTarget={shellTarget}
            onOpenShell={() => {}}
          >
            <RegionSwitcherButton region="eu-west-1" />
          </ConsoleShell>
        </ConsoleProvider>
      </QueryClientProvider>,
    );

    expect(MockWebSocket.instances).toHaveLength(1);
    expect(MockWebSocket.instances[0].url).toContain("/ws/terminal/cloudshell?");
    expect(MockWebSocket.instances[0].url).toContain("region=us-east-1");

    // Region change -> old WS closed, new WS opened with eu-west-1
    fireEvent.click(screen.getByRole("button", { name: "Switch to eu-west-1" }));
    expect(MockWebSocket.instances).toHaveLength(2);
    expect(MockWebSocket.instances[0].close).toHaveBeenCalled();
    expect(MockWebSocket.instances[1].url).toContain("region=eu-west-1");

    // Role change -> old WS closed, new WS opened
    const switchedSession: SessionInfo = {
      ...SESSION,
      principal_arn: "arn:aws:iam::111122223333:assumed-role/ReadOnly/test",
    };
    rerender(
      <QueryClientProvider client={qc}>
        <ConsoleProvider regions={SESSION.regions}>
          <ConsoleShell
            session={switchedSession}
            manifest={MANIFEST}
            onRoleChanged={() => {}}
            shellTarget={shellTarget}
            onOpenShell={() => {}}
          >
            <RegionSwitcherButton region="eu-west-1" />
          </ConsoleShell>
        </ConsoleProvider>
      </QueryClientProvider>,
    );

    expect(MockWebSocket.instances).toHaveLength(3);
    expect(MockWebSocket.instances[1].close).toHaveBeenCalled();
    expect(MockWebSocket.instances[2].url).toContain("region=eu-west-1");
  });
});
