import { useEffect, useRef } from "react";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Header from "@cloudscape-design/components/header";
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

  useEffect(() => {
    if (!open || !containerRef.current) return;
    const term = new Terminal({ cursorBlink: true, fontSize: 13, rows: 14 });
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
    };
  }, [open, targetPath]);

  if (!open) return null;
  return (
    <Box padding="s">
      <Header actions={<Button onClick={onClose}>Close</Button>}>{title}</Header>
      <div ref={containerRef} style={{ height: 240, background: "#0f1b2a" }} />
    </Box>
  );
}
