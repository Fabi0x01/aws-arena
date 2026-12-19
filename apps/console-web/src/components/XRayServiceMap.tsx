import { useId } from "react";
import type { XRayServiceNode } from "../api";

interface XRayServiceMapProps {
  services: XRayServiceNode[];
  selectedId?: number | null;
  onSelect?: (node: XRayServiceNode) => void;
}

function ringColor(node: XRayServiceNode): string {
  const s = node.SummaryStatistics;
  if (!s) return "#0972d3";
  if ((s.FaultStatistics?.TotalCount ?? 0) > 0) return "#d91515";
  if ((s.ErrorStatistics?.TotalCount ?? 0) > 0 || (s.ErrorStatistics?.ThrottleCount ?? 0) > 0) return "#ec7211";
  return "#037f0c";
}

function avgLatencyMs(node: XRayServiceNode): string {
  const s = node.SummaryStatistics;
  if (!s || typeof s.TotalCount !== "number" || s.TotalCount <= 0 || !Number.isFinite(s.TotalResponseTime ?? 0)) return "—";
  const ms = ((s.TotalResponseTime ?? 0) / s.TotalCount) * 1000;
  return `${ms.toFixed(ms < 10 ? 1 : 0)}ms`;
}

export function XRayServiceMap({ services, selectedId, onSelect }: XRayServiceMapProps) {
  const markerId = useId().replace(/:/g, "");
  const nodes = (services ?? []).filter((s) => s && typeof s.ReferenceId === "number");

  if (nodes.length === 0) {
    return (
      <div
        role="img"
        aria-label="X-Ray Service Map (empty)"
        style={{
          height: 200,
          display: "flex",
          alignItems: "center",
          justifyContent: "center",
          border: "1px dashed #aab7b8",
          borderRadius: 6,
          color: "#5f6b7a",
          fontSize: 13,
        }}
      >
        No trace segments recorded in this time window. Push a sample trace to populate the service map.
      </div>
    );
  }

  // Cycle-safe BFS layering from root/client nodes.
  const byId = new Map<number, XRayServiceNode>(nodes.map((n) => [n.ReferenceId, n]));
  const inDeg = new Map<number, number>(nodes.map((n) => [n.ReferenceId, 0]));
  for (const n of nodes) {
    for (const e of n.Edges ?? []) {
      if (byId.has(e.ReferenceId)) {
        inDeg.set(e.ReferenceId, (inDeg.get(e.ReferenceId) ?? 0) + 1);
      }
    }
  }
  const layer = new Map<number, number>();
  const queue: number[] = [];
  for (const n of nodes) {
    if ((inDeg.get(n.ReferenceId) ?? 0) === 0) {
      layer.set(n.ReferenceId, 0);
      queue.push(n.ReferenceId);
    }
  }
  if (queue.length === 0) {
    for (const n of nodes) {
      if (n.Root) {
        layer.set(n.ReferenceId, 0);
        queue.push(n.ReferenceId);
      }
    }
  }
  if (queue.length === 0 && nodes.length > 0) {
    layer.set(nodes[0].ReferenceId, 0);
    queue.push(nodes[0].ReferenceId);
  }
  const visited = new Set<number>(queue);
  let guard = 0;
  while (queue.length > 0 && guard++ < 500) {
    const id = queue.shift()!;
    const curL = layer.get(id) ?? 0;
    const node = byId.get(id);
    for (const e of node?.Edges ?? []) {
      if (!byId.has(e.ReferenceId)) continue;
      if (!visited.has(e.ReferenceId)) {
        visited.add(e.ReferenceId);
        layer.set(e.ReferenceId, Math.min(curL + 1, 6));
        queue.push(e.ReferenceId);
      }
    }
  }
  for (const n of nodes) {
    if (!layer.has(n.ReferenceId)) layer.set(n.ReferenceId, 0);
  }

  const cols = new Map<number, XRayServiceNode[]>();
  for (const n of nodes) {
    const l = layer.get(n.ReferenceId) ?? 0;
    const arr = cols.get(l) ?? [];
    arr.push(n);
    cols.set(l, arr);
  }
  const sortedLayers = Array.from(cols.keys()).sort((a, b) => a - b);
  const maxRows = Math.max(1, ...Array.from(cols.values()).map((c) => c.length));

  const colW = 230;
  const rowH = 140;
  const svgW = Math.max(520, sortedLayers.length * colW + 80);
  const svgH = Math.max(240, maxRows * rowH + 60);
  const pos = new Map<number, { x: number; y: number }>();
  sortedLayers.forEach((l, ci) => {
    const group = cols.get(l) ?? [];
    const totalH = (group.length - 1) * rowH;
    const startY = svgH / 2 - totalH / 2;
    group.forEach((n, ri) => {
      pos.set(n.ReferenceId, { x: 100 + ci * colW, y: startY + ri * rowH });
    });
  });

  const radius = 34;

  return (
    <div style={{ width: "100%", overflowX: "auto" }}>
      <svg
        role="img"
        aria-label="X-Ray distributed service map"
        viewBox={`0 0 ${svgW} ${svgH}`}
        style={{ width: "100%", minWidth: 460, height: "auto", maxHeight: 420, display: "block" }}
      >
        <defs>
          <marker
            id={`arrow-${markerId}`}
            viewBox="0 0 10 10"
            refX="9"
            refY="5"
            markerWidth="6"
            markerHeight="6"
            orient="auto-start-reverse"
          >
            <path d="M 0 0 L 10 5 L 0 10 z" fill="#687078" />
          </marker>
        </defs>
        {nodes.map((src) =>
          (src.Edges ?? []).map((edge, edgeIdx) => {
            const p1 = pos.get(src.ReferenceId);
            const p2 = pos.get(edge.ReferenceId);
            if (!p1 || !p2) return null;
            const dx = p2.x - p1.x;
            const dy = p2.y - p1.y;
            const dist = Math.hypot(dx, dy) || 1;
            const x1 = p1.x + (dx / dist) * radius;
            const y1 = p1.y + (dy / dist) * radius;
            const x2 = p2.x - (dx / dist) * (radius + 6);
            const y2 = p2.y - (dy / dist) * (radius + 6);
            const midX = (x1 + x2) / 2;
            const midY = (y1 + y2) / 2 - 8;
            const eCnt = edge.SummaryStatistics?.TotalCount ?? 0;
            const eMs = eCnt > 0 ? `${(((edge.SummaryStatistics?.TotalResponseTime ?? 0) / eCnt) * 1000).toFixed(0)}ms` : "";
            return (
              <g key={`${src.ReferenceId}-${edge.ReferenceId}-${edgeIdx}`}>
                <line
                  x1={x1}
                  y1={y1}
                  x2={x2}
                  y2={y2}
                  stroke="#687078"
                  strokeWidth="1.8"
                  markerEnd={`url(#arrow-${markerId})`}
                />
                {eMs && (
                  <>
                    <rect x={midX - 34} y={midY - 10} width="68" height="14" rx="4" fill="rgba(255,255,255,0.9)" />
                    <text x={midX} y={midY} fontSize="10" fill="#414d5c" textAnchor="middle">
                      {eMs} ({eCnt})
                    </text>
                  </>
                )}
              </g>
            );
          }),
        )}
        {nodes.map((node) => {
          const p = pos.get(node.ReferenceId);
          if (!p) return null;
          const isSel = selectedId === node.ReferenceId;
          const stroke = ringColor(node);
          const count = node.SummaryStatistics?.TotalCount ?? 0;
          const label = node.Type === "client" ? "Client" : String(node.Name ?? node.ReferenceId);
          return (
            <g
              key={node.ReferenceId}
              transform={`translate(${p.x},${p.y})`}
              onClick={() => onSelect?.(node)}
              style={{ cursor: onSelect ? "pointer" : "default" }}
            >
              <circle r={radius + (isSel ? 5 : 0)} fill={isSel ? "rgba(9,114,211,0.12)" : "none"} />
              <circle r={radius} fill="#ffffff" stroke={stroke} strokeWidth="4" />
              <text y="-2" fontSize="11" fontWeight="700" fill="#0f141a" textAnchor="middle">
                {avgLatencyMs(node)}
              </text>
              <text y="12" fontSize="9.5" fill="#5f6b7a" textAnchor="middle">
                {count} req
              </text>
              <text y={radius + 16} fontSize="11.5" fontWeight="600" fill="#16191f" textAnchor="middle">
                {label.length > 20 ? label.slice(0, 18) + "…" : label}
              </text>
              {node.Type && node.Type !== "client" && (
                <text y={radius + 29} fontSize="9.5" fill="#5f6b7a" textAnchor="middle">
                  ({node.Type})
                </text>
              )}
            </g>
          );
        })}
      </svg>
    </div>
  );
}
