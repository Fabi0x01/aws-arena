import { useId, useState } from "react";
import {
  colorBackgroundContainerContent,
  colorBorderControlDefault,
  colorBorderDividerDefault,
  colorChartsBlue2800,
  colorChartsLineGrid,
  colorChartsThresholdInfo,
  colorChartsThresholdNegative,
  colorTextBodyDefault,
  colorTextBodySecondary,
} from "@cloudscape-design/design-tokens";
import type { CWDatapoint } from "../api";

interface MetricLineChartProps {
  datapoints: CWDatapoint[];
  stat?: string;
  title?: string;
  threshold?: number;
  height?: number;
}

function parseTs(ts: string | number | undefined): number {
  if (typeof ts === "number") {
    if (!Number.isFinite(ts)) return NaN;
    return ts < 1e12 ? ts * 1000 : ts;
  }
  if (typeof ts === "string") {
    const parsed = Date.parse(ts);
    return Number.isNaN(parsed) ? NaN : parsed;
  }
  return NaN;
}

function fmtTime(ms: number): string {
  if (!ms) return "";
  const d = new Date(ms);
  return `${String(d.getUTCHours()).padStart(2, "0")}:${String(d.getUTCMinutes()).padStart(2, "0")}`;
}

export function MetricLineChart({
  datapoints,
  stat = "Average",
  title,
  threshold,
  height = 220,
}: MetricLineChartProps) {
  const gradId = useId().replace(/:/g, "");
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);

  const pts = (datapoints ?? [])
    .map((dp) => {
      const rec = dp as Record<string, unknown>;
      const raw = Object.prototype.hasOwnProperty.call(dp, stat)
        ? rec[stat]
        : dp.Average ?? dp.Maximum ?? dp.Sum ?? dp.Minimum ?? dp.SampleCount;
      const val = typeof raw === "number" && Number.isFinite(raw) ? raw : NaN;
      return { ts: parseTs(dp.Timestamp), val, unit: dp.Unit || "" };
    })
    .filter((p) => Number.isFinite(p.val) && Number.isFinite(p.ts))
    .sort((a, b) => a.ts - b.ts);

  if (pts.length === 0) {
    return (
      <div
        role="img"
        aria-label={title ? `${title} (no datapoints)` : "Metric chart (no datapoints)"}
        style={{
          height,
          display: "flex",
          alignItems: "center",
          justifyContent: "center",
          border: `1px dashed ${colorBorderControlDefault}`,
          borderRadius: 6,
          color: colorTextBodySecondary,
          fontSize: 13,
        }}
      >
        No metric datapoints in the selected time range.
      </div>
    );
  }

  const width = 640;
  const padL = 52;
  const padR = 20;
  const padT = 20;
  const padB = 30;
  const innerW = width - padL - padR;
  const innerH = height - padT - padB;

  let minV = Math.min(...pts.map((p) => p.val));
  let maxV = Math.max(...pts.map((p) => p.val));
  if (typeof threshold === "number" && Number.isFinite(threshold)) {
    minV = Math.min(minV, threshold);
    maxV = Math.max(maxV, threshold);
  }
  const origMin = minV;
  if (minV === maxV) {
    minV = origMin >= 0 ? Math.max(0, minV - 1) : minV - 1;
    maxV = maxV + 1;
  } else {
    const pad = (maxV - minV) * 0.1;
    minV = origMin >= 0 ? Math.max(0, minV - pad) : minV - pad;
    maxV = maxV + pad;
  }

  const minT = pts[0].ts;
  const maxT = pts[pts.length - 1].ts;
  const spanT = maxT - minT || 1;
  const spanV = maxV - minV || 1;

  const xOf = (i: number) =>
    pts.length === 1 ? padL + innerW / 2 : padL + ((pts[i].ts - minT) / spanT) * innerW;
  const yOf = (v: number) => padT + innerH - ((v - minV) / spanV) * innerH;

  const linePath = pts
    .map((p, i) => `${i === 0 ? "M" : "L"}${xOf(i).toFixed(1)},${yOf(p.val).toFixed(1)}`)
    .join(" ");
  const areaPath =
    pts.length > 1
      ? `${linePath} L${xOf(pts.length - 1).toFixed(1)},${(padT + innerH).toFixed(1)} L${xOf(0).toFixed(1)},${(padT + innerH).toFixed(1)} Z`
      : "";

  const ticks = [0, 0.25, 0.5, 0.75, 1].map((f) => ({
    y: padT + innerH * (1 - f),
    label: (minV + spanV * f).toFixed(spanV < 10 ? 1 : 0),
  }));

  const hovered = hoverIdx !== null && pts[hoverIdx] ? pts[hoverIdx] : null;

  return (
    <div style={{ position: "relative", width: "100%" }}>
      {title && (
        <div style={{ fontSize: 13, fontWeight: 600, marginBottom: 4 }}>
          {title} ({stat})
        </div>
      )}
      <svg
        role="img"
        aria-label={title ? `${title} line chart` : "CloudWatch metric line chart"}
        viewBox={`0 0 ${width} ${height}`}
        style={{ width: "100%", height: "auto", maxHeight: height, display: "block" }}
        onMouseLeave={() => setHoverIdx(null)}
      >
        <defs>
          <linearGradient id={`area-${gradId}`} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor={colorChartsThresholdInfo} stopOpacity="0.28" />
            <stop offset="100%" stopColor={colorChartsThresholdInfo} stopOpacity="0.02" />
          </linearGradient>
        </defs>
        {ticks.map((t, i) => (
          <g key={i}>
            <line x1={padL} y1={t.y} x2={width - padR} y2={t.y} stroke={colorChartsLineGrid} strokeWidth="1" />
            <text x={padL - 6} y={t.y + 4} textAnchor="end" fontSize="10" fill={colorTextBodySecondary}>
              {t.label}
            </text>
          </g>
        ))}
        {typeof threshold === "number" && Number.isFinite(threshold) && (
          <g>
            <line
              x1={padL}
              y1={yOf(threshold)}
              x2={width - padR}
              y2={yOf(threshold)}
              stroke={colorChartsThresholdNegative}
              strokeWidth="1.5"
              strokeDasharray="5 4"
            />
            <text x={width - padR} y={yOf(threshold) - 4} textAnchor="end" fontSize="10" fill={colorChartsThresholdNegative}>
              Threshold: {threshold}
            </text>
          </g>
        )}
        {areaPath && <path d={areaPath} fill={`url(#area-${gradId})`} />}
        <path d={linePath} fill="none" stroke={colorChartsThresholdInfo} strokeWidth="2.2" strokeLinejoin="round" />
        {pts.map((p, i) => (
          <circle
            key={i}
            cx={xOf(i)}
            cy={yOf(p.val)}
            r={hoverIdx === i ? 5 : 3.2}
            fill={hoverIdx === i ? colorChartsBlue2800 : colorChartsThresholdInfo}
            stroke={colorBackgroundContainerContent}
            strokeWidth="1.2"
            onMouseEnter={() => setHoverIdx(i)}
            style={{ cursor: "pointer" }}
          />
        ))}
        <text x={padL} y={height - 8} fontSize="10" fill={colorTextBodySecondary} textAnchor="start">
          {fmtTime(pts[0].ts)}
        </text>
        {pts.length > 1 && (
          <text x={width - padR} y={height - 8} fontSize="10" fill={colorTextBodySecondary} textAnchor="end">
            {fmtTime(pts[pts.length - 1].ts)}
          </text>
        )}
      </svg>
      {hovered && (
        <div
          style={{
            position: "absolute",
            top: 8,
            right: 12,
            background: colorBackgroundContainerContent,
            color: colorTextBodyDefault,
            border: `1px solid ${colorBorderDividerDefault}`,
            fontSize: 11,
            padding: "4px 8px",
            borderRadius: 4,
            pointerEvents: "none",
          }}
        >
          {fmtTime(hovered.ts)} UTC · {hovered.val.toFixed(2)} {hovered.unit}
        </div>
      )}
    </div>
  );
}
