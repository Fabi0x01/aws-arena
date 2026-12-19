import { useEffect, useRef, useState } from "react";
import Button from "@cloudscape-design/components/button";
import SpaceBetween from "@cloudscape-design/components/space-between";
import { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";

interface CloudShellDrawerProps {
  open: boolean;
  targetPath: string;
  title: string;
  onClose: () => void;
}

export function CloudShellDrawer({ open, targetPath, title, onClose }: CloudShellDrawerProps) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const termRef = useRef<Terminal | null>(null);
  const [expanded, setExpanded] = useState(false);

  useEffect(() => {
    if (!open || !containerRef.current) return;
    const term = new Terminal({
      cursorBlink: true,
      fontSize: 13,
      rows: 12,
      theme: { background: "#0f141a", foreground: "#e9ebed" },
    });
    termRef.current = term;
    term.open(containerRef.current);

    const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
    const ws = new WebSocket(`${proto}//${window.location.host}${targetPath}`);
    let buf = "";
    ws.onmessage = (ev) => term.write(String(ev.data));
    ws.onerror = () => term.write("\r\n[connection error]\r\n");
    ws.onclose = (ev) => {
      if (ev.code !== 1000) {
        term.write(`\r\n[disconnected: code ${ev.code}]\r\n`);
      }
    };
    term.onData((data) => {
      if (data === "\r") {
        if (ws.readyState === WebSocket.OPEN) {
          ws.send(buf);
        } else {
          term.write("\r\n[shell not connected]\r\n");
        }
        buf = "";
      } else if (data === "\u007f") {
        if (buf.length > 0) {
          buf = buf.slice(0, -1);
          term.write("\b \b");
        }
      } else {
        buf += data;
        term.write(data);
      }
    });

    return () => {
      ws.close();
      term.dispose();
      termRef.current = null;
    };
  }, [open, targetPath]);

  useEffect(() => {
    if (termRef.current) {
      termRef.current.resize(termRef.current.cols || 80, expanded ? 22 : 12);
    }
  }, [expanded]);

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
