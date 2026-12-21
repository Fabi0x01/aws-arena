import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import App from "../App";
import { ActiveSessionView } from "../components/ActiveSessionView";
import type { SnapshotMeta } from "../api";

function stubEventSource() {
  vi.stubGlobal("EventSource", class {
    addEventListener() {}
    close() {}
  });
}

describe("M19 Persistent Sandboxes & State Snapshots", () => {
  it("launches a persistent Free Sandbox with a custom name", async () => {
    let startBody: Record<string, unknown> | null = null;
    const fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
      if (url === "/api/arena/scenarios") {
        return { ok: true, json: async () => ({ scenarios: [], solved_ids: [] }) };
      }
      if (url === "/api/arena/sessions/current") {
        return { ok: true, json: async () => ({ session: null }) };
      }
      if (url === "/api/arena/sessions/persistent") {
        return { ok: true, json: async () => ({ sessions: [] }) };
      }
      if (url === "/api/arena/sessions" && init?.method === "POST") {
        startBody = JSON.parse(String(init.body));
        return {
          ok: true,
          json: async () => ({
            session: {
              id: "s-persist-1",
              name: "multi-vpc-lab",
              scenario_id: "",
              status: "ready",
              persistent: true,
              console_url: "http://s-persist-1.console.localhost:8080",
              gateway_url: "http://127.0.0.1:4566",
              regions: ["us-east-1"],
            },
            cli_env: "export AWS_ENDPOINT_URL=http://127.0.0.1:4566",
          }),
        };
      }
      if (url === "/api/arena/sessions/s-persist-1/snapshots") {
        return { ok: true, json: async () => ({ snapshots: [] }) };
      }
      return { ok: true, json: async () => ({}) };
    });
    vi.stubGlobal("fetch", fetchMock);
    stubEventSource();

    render(<App />);
    await waitFor(() => expect(screen.getByRole("button", { name: /launch free sandbox/i })).toBeInTheDocument());

    fireEvent.click(screen.getByLabelText(/persistent sandbox/i));
    const nameInput = await screen.findByLabelText(/sandbox name/i);
    fireEvent.change(nameInput, { target: { value: "multi-vpc-lab" } });

    fireEvent.click(screen.getByRole("button", { name: /launch free sandbox/i }));

    await waitFor(() => {
      expect(startBody).toEqual({
        scenario_id: "",
        air_gapped: false,
        replace: true,
        persistent: true,
        name: "multi-vpc-lab",
        bootstrap_org: true,
      });
    });

    await waitFor(() => {
      expect(screen.getByText("Persistent")).toBeInTheDocument();
      expect(screen.getByRole("button", { name: /pause sandbox/i })).toBeInTheDocument();
    });
  });

  it("lists saved sandboxes, resumes with warnings, and requires modal confirmation to delete", async () => {
    const calls: { url: string; method?: string; body?: string }[] = [];
    let saved = [
      {
        id: "s-saved-1",
        name: "networking-deep-dive",
        scenario_id: "",
        status: "paused",
        persistent: true,
        console_url: "http://s-saved-1.console.localhost:8080",
        gateway_url: "http://127.0.0.1:4566",
        regions: ["us-east-1", "eu-west-1"],
        snapshot_count: 3,
      },
    ];

    const fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
      calls.push({ url, method: init?.method, body: init?.body ? String(init.body) : undefined });
      if (url === "/api/arena/scenarios") {
        return { ok: true, json: async () => ({ scenarios: [], solved_ids: [] }) };
      }
      if (url === "/api/arena/sessions/current") {
        return { ok: true, json: async () => ({ session: null }) };
      }
      if (url === "/api/arena/sessions/persistent") {
        return { ok: true, json: async () => ({ sessions: saved }) };
      }
      if (url === "/api/arena/sessions/s-saved-1/resume" && init?.method === "POST") {
        return {
          ok: true,
          json: async () => ({
            session: {
              ...saved[0],
              status: "ready",
            },
            cli_env: "export AWS_ENDPOINT_URL=http://127.0.0.1:4566",
            warnings: ["Container s-saved-1-web restarted with fresh rootfs"],
          }),
        };
      }
      if (url === "/api/arena/sessions/s-saved-1/snapshots") {
        return { ok: true, json: async () => ({ snapshots: [] }) };
      }
      if (url === "/api/arena/sessions/current/pause" && init?.method === "POST") {
        return { ok: true, json: async () => ({ session: { ...saved[0], status: "paused" } }) };
      }
      if (url === "/api/arena/sessions/s-saved-1" && init?.method === "DELETE") {
        saved = [];
        return { ok: true, json: async () => ({ status: "destroyed" }) };
      }
      return { ok: true, json: async () => ({}) };
    });
    vi.stubGlobal("fetch", fetchMock);
    stubEventSource();

    render(<App />);
    await waitFor(() => expect(screen.getByText("networking-deep-dive")).toBeInTheDocument());
    expect(screen.getByText("Paused")).toBeInTheDocument();
    expect(screen.getByText("us-east-1, eu-west-1")).toBeInTheDocument();
    expect(screen.getByText("3")).toBeInTheDocument();

    // Resume and verify warnings surface in ActiveSessionView.
    fireEvent.click(screen.getByRole("button", { name: /^resume$/i }));
    await waitFor(() => {
      expect(screen.getByText(/Container s-saved-1-web restarted with fresh rootfs/i)).toBeInTheDocument();
    });
    const resumeCall = calls.find((c) => c.url === "/api/arena/sessions/s-saved-1/resume" && c.method === "POST");
    expect(resumeCall).toBeTruthy();
    expect(JSON.parse(resumeCall!.body!)).toEqual({ replace: true });

    // Pause back to portal and test modal-confirmed deletion.
    fireEvent.click(screen.getByRole("button", { name: /pause sandbox/i }));
    await waitFor(() => expect(screen.getByText("networking-deep-dive")).toBeInTheDocument());

    fireEvent.click(screen.getByRole("button", { name: /^delete$/i }));
    const dialog = await screen.findByRole("dialog");
    expect(calls.some((c) => c.method === "DELETE" && c.url === "/api/arena/sessions/s-saved-1")).toBe(false);

    fireEvent.click(within(dialog).getByRole("button", { name: /delete sandbox/i }));
    await waitFor(() => {
      expect(calls.some((c) => c.method === "DELETE" && c.url === "/api/arena/sessions/s-saved-1")).toBe(true);
    });
    expect(calls.some((c) => c.method === "DELETE" && c.url === "/api/arena/sessions/current")).toBe(false);
    await waitFor(() => {
      expect(screen.queryByText("networking-deep-dive")).not.toBeInTheDocument();
    });
  });

  it("manages persistent session Destroy modal, honest scope alert, and snapshots create/list/restore/delete", async () => {
    const calls: { url: string; method?: string; body?: string }[] = [];
    let snapshots: SnapshotMeta[] = [
      {
        id: "snap-1",
        session_id: "s-p-9",
        name: "before-migration",
        description: "Baseline IAM + VPC",
        created_at: "2026-12-20T12:00:00Z",
        schema_version: 2,
        scope: "control-plane-sqlite",
        excluded: ["Floci emulator state (S3/DynamoDB/SQS/KMS/etc.; persisted on disk for persistent sandboxes)"],
        resource_counts: { iam_principals: 4, ec2_resources: 7 },
        size_bytes: 2048,
      },
    ];

    const fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
      calls.push({ url, method: init?.method, body: init?.body ? String(init.body) : undefined });
      if (url === "/api/arena/sessions/s-p-9/snapshots" && (!init?.method || init.method === "GET")) {
        return { ok: true, json: async () => ({ snapshots }) };
      }
      if (url === "/api/arena/sessions/s-p-9/snapshots" && init?.method === "POST") {
        const body = JSON.parse(String(init.body));
        const created: SnapshotMeta = {
          id: "snap-2",
          session_id: "s-p-9",
          name: body.name,
          description: body.description,
          created_at: "2026-12-20T13:00:00Z",
          schema_version: 2,
          scope: "control-plane-sqlite",
          excluded: [],
          resource_counts: { iam_principals: 5 },
          size_bytes: 512,
        };
        snapshots = [created, ...snapshots];
        return { ok: true, json: async () => ({ snapshot: created }) };
      }
      if (url === "/api/arena/sessions/s-p-9/snapshots/snap-1/restore" && init?.method === "POST") {
        return {
          ok: true,
          json: async () => ({
            snapshot: snapshots.find((s) => s.id === "snap-1"),
            session_id: "s-p-9",
            restored_tables: 2,
            restored_rows: 11,
            warnings: ["S3 in-memory state was not restored."],
          }),
        };
      }
      if (url === "/api/arena/sessions/s-p-9/snapshots/snap-2" && init?.method === "DELETE") {
        snapshots = snapshots.filter((s) => s.id !== "snap-2");
        return { ok: true, json: async () => ({ status: "deleted" }) };
      }
      return { ok: true, json: async () => ({}) };
    });
    vi.stubGlobal("fetch", fetchMock);

    const onDestroy = vi.fn(async () => {});
    const onPause = vi.fn(async () => {});
    const onStop = vi.fn();

    render(
      <ActiveSessionView
        session={{
          id: "s-p-9",
          name: "prod-rehearsal",
          scenario_id: "",
          status: "ready",
          persistent: true,
          console_url: "http://s-p-9.console.localhost:8080",
          gateway_url: "http://127.0.0.1:4566",
          regions: ["us-east-1"],
        }}
        cliEnv="export AWS_ENDPOINT_URL=http://127.0.0.1:4566"
        results={[]}
        allPassed={null}
        onCheck={vi.fn()}
        onStop={onStop}
        onPause={onPause}
        onDestroy={onDestroy}
        onRevealHint={async () => ""}
      />,
    );

    // Persistent header badges and honest control-plane-sqlite scope alert.
    expect(screen.getByText("Persistent")).toBeInTheDocument();
    expect(screen.getAllByText("prod-rehearsal").length).toBeGreaterThanOrEqual(1);
    expect(screen.queryByRole("button", { name: /stop session/i })).not.toBeInTheDocument();
    expect(screen.getByText(/Snapshot Scope: control-plane-sqlite/i)).toBeInTheDocument();
    const scopeAlert = screen.getByText(/Snapshot Scope: control-plane-sqlite/i).closest<HTMLElement>('[role="alert"]') ?? document.body;
    expect(within(scopeAlert).getByText(/Floci/i)).toBeInTheDocument();
    expect(scopeAlert.textContent).toMatch(/rootfs/i);
    expect(scopeAlert.textContent).toMatch(/etcd/i);
    expect(screen.getByText(/captured in SQLite snapshots/i)).toBeInTheDocument();
    expect(screen.getByText(/preserved while paused via Docker pause\/unpause/i)).toBeInTheDocument();

    // Existing snapshot row rendered.
    await waitFor(() => expect(screen.getByText("before-migration")).toBeInTheDocument());
    expect(screen.getByText("Baseline IAM + VPC")).toBeInTheDocument();
    expect(screen.getByText("2.0 KB")).toBeInTheDocument();
    expect(screen.getByText("ec2_resources: 7, iam_principals: 4")).toBeInTheDocument();

    // Create snapshot.
    fireEvent.click(screen.getByRole("button", { name: /create snapshot/i }));
    const createDialog = await screen.findByRole("dialog");
    fireEvent.change(within(createDialog).getByLabelText(/snapshot name/i), { target: { value: "post-apply" } });
    fireEvent.change(within(createDialog).getByLabelText(/description/i), { target: { value: "After TF apply" } });
    fireEvent.click(within(createDialog).getByRole("button", { name: /save snapshot/i }));

    await waitFor(() => expect(screen.getByText("post-apply")).toBeInTheDocument());
    const createCall = calls.find((c) => c.url === "/api/arena/sessions/s-p-9/snapshots" && c.method === "POST");
    expect(JSON.parse(createCall!.body!)).toEqual({ name: "post-apply", description: "After TF apply" });

    // Restore snapshot with confirmation.
    const beforeRow = screen.getByText("before-migration").closest("tr")!;
    fireEvent.click(within(beforeRow).getByRole("button", { name: /^restore$/i }));
    const restoreDialog = await screen.findByRole("dialog");
    expect(calls.some((c) => c.url.endsWith("/restore"))).toBe(false);
    fireEvent.click(within(restoreDialog).getByRole("button", { name: /restore snapshot/i }));

    await waitFor(() => {
      expect(screen.getByText(/Restored 11 rows across 2 tables/i)).toBeInTheDocument();
      expect(screen.getByText(/S3 in-memory state was not restored/i)).toBeInTheDocument();
    });

    // Delete snapshot with confirmation.
    const postRow = screen.getByText("post-apply").closest("tr")!;
    fireEvent.click(within(postRow).getByRole("button", { name: /^delete$/i }));
    const deleteDialog = await screen.findByRole("dialog");
    expect(
      calls.some((c) => c.method === "DELETE" && c.url === "/api/arena/sessions/s-p-9/snapshots/snap-2"),
    ).toBe(false);
    fireEvent.click(within(deleteDialog).getByRole("button", { name: /delete snapshot/i }));

    await waitFor(() => expect(screen.queryByText("post-apply")).not.toBeInTheDocument());
    expect(calls.some((c) => c.method === "DELETE" && c.url === "/api/arena/sessions/s-p-9/snapshots/snap-2")).toBe(true);

    // Destroy Sandbox uses confirmation modal and calls onDestroy(session.id), not onStop.
    fireEvent.click(screen.getByRole("button", { name: /destroy sandbox/i }));
    const destroyDialog = await screen.findByRole("dialog");
    expect(onDestroy).not.toHaveBeenCalled();
    fireEvent.click(within(destroyDialog).getByRole("button", { name: /destroy sandbox/i }));
    await waitFor(() => expect(onDestroy).toHaveBeenCalledWith("s-p-9"));
    expect(onStop).not.toHaveBeenCalled();
  });

  it("keeps ephemeral sessions clean without Pause Sandbox or State Snapshots", () => {
    render(
      <ActiveSessionView
        session={{
          id: "s-eph-1",
          scenario_id: "m1-demo",
          status: "ready",
          persistent: false,
          console_url: "http://s-eph-1.console.localhost:8080",
          gateway_url: "http://127.0.0.1:4566",
          regions: ["us-east-1"],
        }}
        cliEnv="export AWS_ENDPOINT_URL=http://127.0.0.1:4566"
        results={[]}
        allPassed={null}
        onCheck={vi.fn()}
        onStop={vi.fn()}
        onRevealHint={async () => ""}
      />,
    );

    expect(screen.getByRole("button", { name: /stop session/i })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /pause sandbox/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /destroy sandbox/i })).not.toBeInTheDocument();
    expect(screen.queryByText(/State Snapshots/i)).not.toBeInTheDocument();
    expect(screen.queryByText("Persistent")).not.toBeInTheDocument();
  });

  it("shows modal errors without dismissing and validates snapshot name length", async () => {
    const snapshots: SnapshotMeta[] = [
      {
        id: "snap-err-1",
        session_id: "s-err",
        name: "checkpoint-alpha",
        description: "desc",
        created_at: "2026-12-20T12:00:00Z",
        schema_version: 2,
        scope: "control-plane-sqlite",
        excluded: [],
        resource_counts: { iam_principals: 1 },
        size_bytes: 1024,
      },
    ];

    const fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
      if (url === "/api/arena/sessions/s-err/snapshots" && (!init?.method || init.method === "GET")) {
        return { ok: true, json: async () => ({ snapshots }) };
      }
      if (url === "/api/arena/sessions/s-err/snapshots" && init?.method === "POST") {
        return { ok: false, status: 500, text: async () => "disk full", json: async () => ({ error: "disk full" }) };
      }
      if (url === "/api/arena/sessions/s-err/snapshots/snap-err-1/restore" && init?.method === "POST") {
        return { ok: false, status: 500, text: async () => "corrupt db", json: async () => ({ error: "corrupt db" }) };
      }
      if (url === "/api/arena/sessions/s-err/snapshots/snap-err-1" && init?.method === "DELETE") {
        return { ok: false, status: 500, text: async () => "permission denied", json: async () => ({ error: "permission denied" }) };
      }
      return { ok: true, json: async () => ({}) };
    });
    vi.stubGlobal("fetch", fetchMock);

    render(
      <ActiveSessionView
        session={{
          id: "s-err",
          name: "err-lab",
          scenario_id: "",
          status: "ready",
          persistent: true,
          console_url: "http://s-err.console.localhost:8080",
          gateway_url: "http://127.0.0.1:4566",
          regions: ["us-east-1"],
        }}
        cliEnv="export AWS_ENDPOINT_URL=http://127.0.0.1:4566"
        results={[]}
        allPassed={true}
        onCheck={vi.fn()}
        onStop={vi.fn()}
        onPause={vi.fn()}
        onDestroy={vi.fn()}
        onRevealHint={async () => ""}
      />,
    );

    // Persistent solved banner uses pause/destroy wording.
    expect(screen.getByText(/Pause or destroy this persistent sandbox when ready\./i)).toBeInTheDocument();

    await waitFor(() => expect(screen.getByText("checkpoint-alpha")).toBeInTheDocument());

    // Create modal validation (>128 chars) + failed create keeps modal open & form populated.
    fireEvent.click(screen.getByRole("button", { name: /create snapshot/i }));
    const createDialog = await screen.findByRole("dialog");
    const nameInput = within(createDialog).getByLabelText(/snapshot name/i);
    const descInput = within(createDialog).getByLabelText(/description/i);
    const saveBtn = within(createDialog).getByRole("button", { name: /save snapshot/i });

    expect(saveBtn).toBeDisabled();
    fireEvent.change(nameInput, { target: { value: "a".repeat(129) } });
    expect(saveBtn).toBeDisabled();
    expect(within(createDialog).getByText(/128 characters or fewer/i)).toBeInTheDocument();

    fireEvent.change(nameInput, { target: { value: "my-failed-snap" } });
    fireEvent.change(descInput, { target: { value: "keep this note" } });
    expect(saveBtn).not.toBeDisabled();
    fireEvent.click(saveBtn);

    await waitFor(() => {
      expect(within(createDialog).getByText(/Failed to create snapshot/i)).toBeInTheDocument();
    });
    expect(within(createDialog).getByDisplayValue("my-failed-snap")).toBeInTheDocument();
    expect(within(createDialog).getByDisplayValue("keep this note")).toBeInTheDocument();

    // Cancelling resets the form fields.
    fireEvent.click(within(createDialog).getByRole("button", { name: /^cancel$/i }));
    fireEvent.click(screen.getByRole("button", { name: /create snapshot/i }));
    const reopenedDialog = await screen.findByRole("dialog");
    expect(within(reopenedDialog).getByLabelText(/snapshot name/i)).toHaveValue("");
    expect(within(reopenedDialog).getByLabelText(/description/i)).toHaveValue("");
    fireEvent.click(within(reopenedDialog).getByRole("button", { name: /^cancel$/i }));

    // Failed restore shows error inside the Restore modal.
    const row = screen.getByText("checkpoint-alpha").closest("tr")!;
    fireEvent.click(within(row).getByRole("button", { name: /^restore$/i }));
    const restoreDialog = await screen.findByRole("dialog");
    fireEvent.click(within(restoreDialog).getByRole("button", { name: /restore snapshot/i }));
    await waitFor(() => {
      expect(within(restoreDialog).getByText(/Failed to restore snapshot/i)).toBeInTheDocument();
    });
    fireEvent.click(within(restoreDialog).getByRole("button", { name: /^cancel$/i }));

    // Failed delete shows error inside the Delete modal.
    fireEvent.click(within(row).getByRole("button", { name: /^delete$/i }));
    const deleteDialog = await screen.findByRole("dialog");
    fireEvent.click(within(deleteDialog).getByRole("button", { name: /delete snapshot/i }));
    await waitFor(() => {
      expect(within(deleteDialog).getByText(/Failed to delete snapshot/i)).toBeInTheDocument();
    });
    fireEvent.click(within(deleteDialog).getByRole("button", { name: /^cancel$/i }));
  });

  it("surfaces listPersistentSessions failure and destroys active persistent sandbox via App", async () => {
    const calls: { url: string; method?: string }[] = [];
    const fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
      calls.push({ url, method: init?.method });
      if (url === "/api/arena/scenarios") {
        return { ok: true, json: async () => ({ scenarios: [], solved_ids: [] }) };
      }
      if (url === "/api/arena/sessions/persistent") {
        return { ok: false, status: 500, text: async () => "backend down", json: async () => ({ error: "backend down" }) };
      }
      if (url === "/api/arena/sessions/current") {
        return {
          ok: true,
          json: async () => ({
            session: {
              id: "s-app-destroy-1",
              name: "ephemeral-proof",
              scenario_id: "",
              status: "ready",
              persistent: true,
              console_url: "http://s-app-destroy-1.console.localhost:8080",
              gateway_url: "http://127.0.0.1:4566",
              regions: ["us-east-1"],
            },
            cli_env: "export AWS_ENDPOINT_URL=http://127.0.0.1:4566",
          }),
        };
      }
      if (url === "/api/arena/sessions/s-app-destroy-1/snapshots") {
        return { ok: true, json: async () => ({ snapshots: [] }) };
      }
      if (url === "/api/arena/sessions/s-app-destroy-1" && init?.method === "DELETE") {
        return { ok: true, json: async () => ({ status: "destroyed" }) };
      }
      return { ok: true, json: async () => ({}) };
    });
    vi.stubGlobal("fetch", fetchMock);
    stubEventSource();

    render(<App />);

    // Failed listPersistentSessions surfaces an error alert instead of swallowing silently.
    await waitFor(() => {
      expect(screen.getByText(/Failed to load saved sandboxes/i)).toBeInTheDocument();
    });

    // Wait for active persistent session to load and destroy it via App.
    await waitFor(() => {
      expect(screen.getByRole("button", { name: /destroy sandbox/i })).toBeInTheDocument();
    });
    fireEvent.click(screen.getByRole("button", { name: /destroy sandbox/i }));
    const dialog = await screen.findByRole("dialog");
    expect(calls.some((c) => c.method === "DELETE" && c.url === "/api/arena/sessions/s-app-destroy-1")).toBe(false);

    fireEvent.click(within(dialog).getByRole("button", { name: /destroy sandbox/i }));
    await waitFor(() => {
      expect(calls.some((c) => c.method === "DELETE" && c.url === "/api/arena/sessions/s-app-destroy-1")).toBe(true);
    });
    expect(calls.some((c) => c.method === "DELETE" && c.url === "/api/arena/sessions/current")).toBe(false);
    await waitFor(() => {
      expect(screen.getByRole("button", { name: /launch free sandbox/i })).toBeInTheDocument();
    });
  });
});
