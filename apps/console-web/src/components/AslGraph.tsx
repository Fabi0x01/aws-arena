import Box from "@cloudscape-design/components/box";

interface AslStateDef {
  Type?: string;
  Next?: string;
  Default?: string;
  End?: boolean;
  Choices?: Array<{ Next?: string }>;
  Catch?: Array<{ Next?: string }>;
}

interface AslDoc {
  StartAt?: string;
  States?: Record<string, AslStateDef>;
}

const NODE_W = 168;
const NODE_H = 54;
const GAP_X = 48;
const GAP_Y = 34;

export function AslGraph({
  definition,
  executedStates = [],
  failedStates = [],
}: {
  definition: string;
  executedStates?: string[];
  failedStates?: string[];
}) {
  let doc: AslDoc | null = null;
  try {
    const parsed = JSON.parse(definition) as AslDoc;
    if (parsed && typeof parsed === "object" && parsed.States && typeof parsed.States === "object") {
      doc = parsed;
    }
  } catch {
    doc = null;
  }

  if (!doc || !doc.States || Object.keys(doc.States).length === 0) {
    return <Box color="text-body-secondary">Provide valid Amazon States Language JSON to preview the workflow graph.</Box>;
  }

  const states = doc.States;
  const names = Object.keys(states);
  const start = doc.StartAt && states[doc.StartAt] ? doc.StartAt : names[0];

  // Collect directed edges
  const adj: Record<string, string[]> = {};
  const edges: Array<{ from: string; to: string; label?: string }> = [];
  for (const n of names) {
    const s = states[n];
    adj[n] = [];
    const add = (to?: string, label?: string) => {
      if (to && states[to] && !adj[n].includes(to)) {
        adj[n].push(to);
        edges.push({ from: n, to, label });
      }
    };
    add(s.Next);
    if (Array.isArray(s.Choices)) s.Choices.forEach((c) => add(c.Next, "choice"));
    add(s.Default, "default");
    if (Array.isArray(s.Catch)) s.Catch.forEach((c) => add(c.Next, "catch"));
  }

  // BFS layering from StartAt
  const level: Record<string, number> = { [start]: 0 };
  const queue: string[] = [start];
  while (queue.length > 0) {
    const cur = queue.shift()!;
    for (const nxt of adj[cur] || []) {
      if (level[nxt] === undefined) {
        level[nxt] = level[cur] + 1;
        queue.push(nxt);
      }
    }
  }
  let maxLevel = Math.max(0, ...Object.values(level));
  for (const n of names) {
    if (level[n] === undefined) {
      maxLevel += 1;
      level[n] = maxLevel;
    }
  }

  const layers: Record<number, string[]> = {};
  for (const n of names) {
    const lv = level[n];
    if (!layers[lv]) layers[lv] = [];
    layers[lv].push(n);
  }
  const layerKeys = Object.keys(layers).map(Number).sort((a, b) => a - b);
  const maxWidthCount = Math.max(1, ...layerKeys.map((k) => layers[k].length));
  const svgW = Math.max(360, maxWidthCount * (NODE_W + GAP_X) + GAP_X);
  const svgH = Math.max(160, layerKeys.length * (NODE_H + GAP_Y) + GAP_Y + 20);

  const pos: Record<string, { x: number; y: number }> = {};
  layerKeys.forEach((lv, rowIdx) => {
    const row = layers[lv];
    const totalRowW = row.length * NODE_W + (row.length - 1) * GAP_X;
    const startX = (svgW - totalRowW) / 2;
    row.forEach((n, colIdx) => {
      pos[n] = { x: startX + colIdx * (NODE_W + GAP_X), y: 18 + rowIdx * (NODE_H + GAP_Y) };
    });
  });

  const execSet = new Set(executedStates);
  const failSet = new Set(failedStates);

  return (
    <div style={{ overflowX: "auto", padding: "8px 0" }}>
      <svg
        role="img"
        aria-label="Step Functions workflow graph"
        width={svgW}
        height={svgH}
        viewBox={`0 0 ${svgW} ${svgH}`}
        style={{ background: "var(--color-background-container-content-6u2u8k, #fbfcfd)", border: "1px solid #d5dbdb", borderRadius: 6 }}
      >
        <defs>
          <marker id="asl-arrow" markerWidth="8" markerHeight="8" refX="7" refY="4" orient="auto">
            <path d="M0,1 L7,4 L0,7 Z" fill="#545b64" />
          </marker>
        </defs>
        {edges.map((e, idx) => {
          const a = pos[e.from];
          const b = pos[e.to];
          const x1 = a.x + NODE_W / 2;
          const y1 = a.y + NODE_H;
          const x2 = b.x + NODE_W / 2;
          const y2 = b.y;
          return (
            <path
              key={`${e.from}-${e.to}-${idx}`}
              d={`M ${x1} ${y1} C ${x1} ${(y1 + y2) / 2}, ${x2} ${(y1 + y2) / 2}, ${x2} ${y2}`}
              fill="none"
              stroke={e.label === "catch" ? "#d91515" : "#545b64"}
              strokeDasharray={e.label === "catch" ? "4 3" : undefined}
              strokeWidth={1.6}
              markerEnd="url(#asl-arrow)"
            />
          );
        })}
        {names.map((n) => {
          const p = pos[n];
          const st = states[n];
          const isFailed = failSet.has(n);
          const isExec = execSet.has(n);
          const border = isFailed ? "#d91515" : isExec ? "#037f0c" : n === start ? "#0972d3" : "#879596";
          const fill = isFailed ? "#fff5f5" : isExec ? "#f2fcf3" : "#ffffff";
          return (
            <g key={n} transform={`translate(${p.x},${p.y})`}>
              <rect width={NODE_W} height={NODE_H} rx={6} fill={fill} stroke={border} strokeWidth={n === start || isExec || isFailed ? 2.2 : 1.4} />
              <text x={NODE_W / 2} y={22} textAnchor="middle" fontSize={12} fontWeight={600} fill="#16191f">
                {n.length > 20 ? n.slice(0, 19) + "…" : n}
              </text>
              <text x={NODE_W / 2} y={40} textAnchor="middle" fontSize={10} fill="#5f6b7a">
                {st.Type || "Task"}{n === start ? " • Start" : ""}{st.End ? " • End" : ""}
              </text>
            </g>
          );
        })}
      </svg>
    </div>
  );
}
