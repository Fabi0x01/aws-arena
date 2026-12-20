import { useEffect, useRef, useState } from "react";
import Button from "@cloudscape-design/components/button";
import SpaceBetween from "@cloudscape-design/components/space-between";
import { FitAddon } from "@xterm/addon-fit";
import { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";

interface CloudShellDrawerProps {
  open: boolean;
  targetPath: string;
  title: string;
  onClose: () => void;
}

export function buildTerminalWsPath(targetPath: string, rows: number, cols: number): string {
  const qIdx = targetPath.indexOf("?");
  const basePath = qIdx === -1 ? targetPath : targetPath.slice(0, qIdx);
  const params = new URLSearchParams(qIdx === -1 ? "" : targetPath.slice(qIdx + 1));
  if (rows > 0) params.set("rows", String(Math.round(rows)));
  if (cols > 0) params.set("cols", String(Math.round(cols)));
  const qs = params.toString();
  return qs ? `${basePath}?${qs}` : basePath;
}

function sendResizeFrame(ws: WebSocket | null, term: Terminal | null): void {
  if (!ws || !term || ws.readyState !== WebSocket.OPEN) return;
  const cols = term.cols;
  const rows = term.rows;
  if (cols > 0 && rows > 0) {
    ws.send(JSON.stringify({ type: "resize", cols, rows }));
  }
}

export function CloudShellDrawer({ open, targetPath, title, onClose }: CloudShellDrawerProps) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const termRef = useRef<Terminal | null>(null);
  const fitAddonRef = useRef<FitAddon | null>(null);
  const wsRef = useRef<WebSocket | null>(null);
  const [expanded, setExpanded] = useState(false);

  useEffect(() => {
    if (!open || !containerRef.current || !targetPath) return;
    const container = containerRef.current;

    const term = new Terminal({
      cursorBlink: true,
      fontSize: 13,
      rows: 12,
      cols: 80,
      theme: { background: "#0f141a", foreground: "#e9ebed" },
    });
    const fitAddon = new FitAddon();
    term.loadAddon(fitAddon);
    termRef.current = term;
    fitAddonRef.current = fitAddon;

    term.open(container);
    try {
      fitAddon.fit();
    } catch {
      // Ignore zero-sized container or jsdom layout errors.
    }

    const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
    const wsPath = buildTerminalWsPath(targetPath, term.rows, term.cols);
    const ws = new WebSocket(`${proto}//${window.location.host}${wsPath}`);
    ws.binaryType = "arraybuffer";
    wsRef.current = ws;

    const encoder = new TextEncoder();

    ws.onmessage = (ev) => {
      const data = ev.data;
      if (data instanceof ArrayBuffer || Object.prototype.toString.call(data) === "[object ArrayBuffer]") {
        term.write(new Uint8Array(data as ArrayBuffer));
      } else if (ArrayBuffer.isView(data)) {
        term.write(new Uint8Array(data.buffer, data.byteOffset, data.byteLength));
      } else if (typeof data === "string") {
        term.write(data);
      }
    };
    ws.onerror = () => term.write("\r\n[connection error]\r\n");
    ws.onclose = (ev) => {
      if (ev.code !== 1000) {
        term.write(`\r\n[disconnected: code ${ev.code}]\r\n`);
      }
    };

    const dataDisposable = term.onData((data) => {
      if (ws.readyState === WebSocket.OPEN) {
        ws.send(encoder.encode(data));
      }
    });

    let ro: ResizeObserver | null = null;
    if (typeof ResizeObserver !== "undefined") {
      ro = new ResizeObserver(() => {
        try {
          fitAddon.fit();
        } catch {
          // Ignore zero-sized container or jsdom layout errors.
        }
        sendResizeFrame(ws, term);
      });
      ro.observe(container);
    }

    return () => {
      ro?.disconnect();
      dataDisposable.dispose();
      ws.onopen = null;
      ws.onmessage = null;
      ws.onerror = null;
      ws.onclose = null;
      if (ws.readyState === WebSocket.CONNECTING || ws.readyState === WebSocket.OPEN) {
        ws.close(1000);
      }
      wsRef.current = null;
      fitAddonRef.current = null;
      term.dispose();
      termRef.current = null;
    };
  }, [open, targetPath]);

  useEffect(() => {
    if (!open || !termRef.current) return;
    if (fitAddonRef.current) {
      try {
        fitAddonRef.current.fit();
      } catch {
        // Ignore zero-sized container or jsdom layout errors.
      }
    }
    sendResizeFrame(wsRef.current, termRef.current);
  }, [open, expanded]);

  if (!open) return null;
  return (
    <div className="aws-cloudshell-overlay" role="region" aria-label={title}>
      <div className="aws-cloudshell-header">
        <span>
          <span className="aws-mono" style={{ color: "#539fe5", marginRight: 8 }}>&gt;_</span>
          {title}
        </span>
        <SpaceBetween direction="horizontal" size="xs">
          <Button variant="inline-link" onClick={() => setExpanded((v) => !v)}>
            {expanded ? "Restore" : "Maximize"}
          </Button>
          <Button variant="inline-link" onClick={onClose}>
            Close
          </Button>
        </SpaceBetween>
      </div>
      <div ref={containerRef} style={{ height: expanded ? 420 : 230, background: "#0f141a", padding: 4 }} />
    </div>
  );
}
