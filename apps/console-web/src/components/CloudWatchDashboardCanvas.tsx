import { type ReactNode, useEffect, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import Header from "@cloudscape-design/components/header";
import LineChart from "@cloudscape-design/components/line-chart";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Textarea from "@cloudscape-design/components/textarea";
import { fetchCWMetricStats, type CWDatapoint } from "../api";

export interface CloudWatchDashboardCanvasProps {
  dashboardName: string;
  bodyJson: string;
  region: string;
  onSaveBody?: (nextBodyJson: string) => Promise<void> | void;
}

interface RawDashboardWidget {
  type?: unknown;
  x?: unknown;
  y?: unknown;
  width?: unknown;
  height?: unknown;
  properties?: unknown;
}

interface ParsedMetricSeries {
  key: string;
  namespace: string;
  metricName: string;
  label: string;
  stat: string;
  period: number;
  region: string;
}

function clamp(n: number, min: number, max: number): number {
  return Math.max(min, Math.min(max, n));
}

function parseTimestampMs(ts: string | number | undefined): number {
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

function formatShortTime(d: Date): string {
  const hh = String(d.getUTCHours()).padStart(2, "0");
  const mm = String(d.getUTCMinutes()).padStart(2, "0");
  return `${hh}:${mm}`;
}

function safeHref(url: string): string | null {
  const trimmed = url.trim();
  if (trimmed.startsWith("#")) return trimmed;
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol === "http:" || parsed.protocol === "https:") {
      return parsed.toString();
    }
  } catch {
    return null;
  }
  return null;
}

function renderInlineMarkdown(text: string, keyPrefix: string): ReactNode[] {
  const nodes: ReactNode[] = [];
  const tokenRe = /(\*\*[^*]+\*\*|`[^`]+`|\[[^\]]+\]\([^)]+\))/g;
  let lastIndex = 0;
  let match: RegExpExecArray | null;
  let idx = 0;

  while ((match = tokenRe.exec(text)) !== null) {
    if (match.index > lastIndex) {
      nodes.push(text.slice(lastIndex, match.index));
    }
    const token = match[0];
    if (token.startsWith("**") && token.endsWith("**")) {
      nodes.push(<strong key={`${keyPrefix}-b-${idx++}`}>{token.slice(2, -2)}</strong>);
    } else if (token.startsWith("`") && token.endsWith("`")) {
      nodes.push(
        <code key={`${keyPrefix}-c-${idx++}`} className="aws-mono cw-dash-inline-code">
          {token.slice(1, -1)}
        </code>,
      );
    } else if (token.startsWith("[")) {
      const m = token.match(/^\[([^\]]+)\]\(([^)]+)\)$/);
      const href = m ? safeHref(m[2]) : null;
      if (m && href) {
        const isAnchor = href.startsWith("#");
        nodes.push(
          isAnchor ? (
            <a key={`${keyPrefix}-a-${idx++}`} href={href}>
              {m[1]}
            </a>
          ) : (
            <a key={`${keyPrefix}-a-${idx++}`} href={href} target="_blank" rel="noreferrer noopener">
              {m[1]}
            </a>
          ),
        );
      } else {
        nodes.push(token);
      }
    }
    lastIndex = match.index + token.length;
  }
  if (lastIndex < text.length) {
    nodes.push(text.slice(lastIndex));
  }
  return nodes;
}

function SimpleMarkdown({ markdown }: { markdown: string }) {
  const lines = markdown.replace(/\r\n/g, "\n").split("\n");
  const blocks: ReactNode[] = [];
  let listItems: string[] = [];

  const flushList = (keyIdx: number) => {
    if (listItems.length === 0) return;
    blocks.push(
      <ul key={`ul-${keyIdx}`} style={{ margin: "4px 0", paddingLeft: 20 }}>
        {listItems.map((item, i) => (
          <li key={i}>{renderInlineMarkdown(item, `li-${keyIdx}-${i}`)}</li>
        ))}
      </ul>,
    );
    listItems = [];
  };

  lines.forEach((rawLine, i) => {
    const line = rawLine.trim();
    if (!line) {
      flushList(i);
      return;
    }
    if (line.startsWith("- ") || line.startsWith("* ")) {
      listItems.push(line.slice(2));
      return;
    }
    flushList(i);
    if (line.startsWith("### ")) {
      blocks.push(<h4 key={`h4-${i}`} className="cw-dash-md-h">{renderInlineMarkdown(line.slice(4), `h4-${i}`)}</h4>);
    } else if (line.startsWith("## ")) {
      blocks.push(<h3 key={`h3-${i}`} className="cw-dash-md-h">{renderInlineMarkdown(line.slice(3), `h3-${i}`)}</h3>);
    } else if (line.startsWith("# ")) {
      blocks.push(<h2 key={`h2-${i}`} className="cw-dash-md-h">{renderInlineMarkdown(line.slice(2), `h2-${i}`)}</h2>);
    } else {
      blocks.push(<p key={`p-${i}`} style={{ margin: "4px 0" }}>{renderInlineMarkdown(line, `p-${i}`)}</p>);
    }
  });
  flushList(lines.length);

  return <div className="cw-dash-markdown">{blocks}</div>;
}

function parseMetricDefinitions(
  metrics: unknown[],
  defaultStat: string,
  defaultPeriod: number,
  defaultRegion: string,
): { series: ParsedMetricSeries[]; error?: string } {
  const series: ParsedMetricSeries[] = [];
  for (let i = 0; i < metrics.length; i++) {
    const entry = metrics[i];
    if (!Array.isArray(entry) || entry.length < 2) {
      continue;
    }
    const namespace = entry[0];
    const metricName = entry[1];
    if (typeof namespace !== "string" || !namespace.trim() || typeof metricName !== "string" || !metricName.trim()) {
      continue;
    }
    const maybeOpts = entry[entry.length - 1];
    const opts =
      maybeOpts && typeof maybeOpts === "object" && !Array.isArray(maybeOpts)
        ? (maybeOpts as Record<string, unknown>)
        : {};
    const stat = typeof opts.stat === "string" && opts.stat ? opts.stat : defaultStat;
    const period = typeof opts.period === "number" && Number.isFinite(opts.period) && opts.period > 0 ? opts.period : defaultPeriod;
    const region = typeof opts.region === "string" && opts.region ? opts.region : defaultRegion;
    const label = typeof opts.label === "string" && opts.label ? opts.label : `${namespace} / ${metricName}`;
    series.push({
      key: `${i}:${region}:${namespace}:${metricName}:${stat}:${period}`,
      namespace,
      metricName,
      label,
      stat,
      period,
      region,
    });
  }
  if (series.length === 0) {
    return { series: [], error: "No valid [namespace, metricName] entries found in properties.metrics." };
  }
  return { series };
}

function MetricWidgetCard({
  index,
  title,
  heightPx,
  properties,
  defaultRegion,
}: {
  index: number;
  title: string;
  heightPx: number;
  properties: Record<string, unknown>;
  defaultRegion: string;
}) {
  const rawMetrics = properties.metrics;
  const widgetRegion = typeof properties.region === "string" && properties.region ? properties.region : defaultRegion;
  const defaultStat = typeof properties.stat === "string" && properties.stat ? properties.stat : "Average";
  const defaultPeriod =
    typeof properties.period === "number" && Number.isFinite(properties.period) && properties.period > 0
      ? properties.period
      : 60;

  const parsed = useMemo(() => {
    if (!Array.isArray(rawMetrics) || rawMetrics.length === 0) {
      return { series: [] as ParsedMetricSeries[], error: "Metric widget is missing properties.metrics." };
    }
    return parseMetricDefinitions(rawMetrics, defaultStat, defaultPeriod, widgetRegion);
  }, [rawMetrics, defaultStat, defaultPeriod, widgetRegion]);

  const queryKeySig = parsed.series.map((s) => s.key).join("|");
  const statsQ = useQuery({
    queryKey: ["cw-dash-widget-stats", index, queryKeySig],
    queryFn: async () => {
      const results = await Promise.all(
        parsed.series.map(async (s) => {
          const res = await fetchCWMetricStats(s.namespace, s.metricName, s.stat, s.period, 60, s.region);
          return { def: s, datapoints: res.datapoints ?? [] };
        }),
      );
      return results;
    },
    enabled: parsed.series.length > 0 && !parsed.error,
  });

  if (parsed.error) {
    return (
      <Container header={<Header variant="h3">{title}</Header>}>
        <Alert type="error" header="Invalid metric widget">
          {parsed.error}
        </Alert>
      </Container>
    );
  }

  const chartSeries = (statsQ.data ?? []).map(({ def, datapoints }) => {
    const data = (datapoints as CWDatapoint[])
      .map((dp) => {
        const rec = dp as Record<string, unknown>;
        const rawVal = Object.prototype.hasOwnProperty.call(dp, def.stat)
          ? rec[def.stat]
          : dp.Average ?? dp.Maximum ?? dp.Sum ?? dp.Minimum ?? dp.SampleCount;
        const y = typeof rawVal === "number" && Number.isFinite(rawVal) ? rawVal : NaN;
        const ms = parseTimestampMs(dp.Timestamp);
        return { x: new Date(ms), y, ms };
      })
      .filter((pt) => Number.isFinite(pt.ms) && Number.isFinite(pt.y))
      .sort((a, b) => a.ms - b.ms)
      .map(({ x, y }) => ({ x, y }));

    return {
      title: def.label,
      type: "line" as const,
      data,
    };
  });

  const hasData = chartSeries.some((s) => s.data.length > 0);
  const statusType = statsQ.isLoading ? "loading" : statsQ.isError ? "error" : "finished";

  return (
    <Container
      header={
        <Header
          variant="h3"
          description={`${widgetRegion} · ${defaultStat}`}
        >
          {title}
        </Header>
      }
    >
      {statsQ.isError ? (
        <Alert type="error" header="Failed to load metric statistics">
          {statsQ.error instanceof Error ? statsQ.error.message : String(statsQ.error)}
        </Alert>
      ) : (
        <LineChart
          series={chartSeries}
          statusType={statusType}
          loadingText="Loading metrics…"
          errorText="Error loading metric data."
          xScaleType="time"
          xTitle="Time (UTC)"
          yTitle={defaultStat}
          height={Math.max(160, heightPx)}
          hideFilter
          i18nStrings={{
            filterLabel: "Filter displayed data",
            filterPlaceholder: "Filter data",
            filterSelectedAriaLabel: "selected",
            legendAriaLabel: "Legend",
            chartAriaRoleDescription: "line chart",
            xTickFormatter: (d) => (d instanceof Date ? formatShortTime(d) : String(d)),
            yTickFormatter: (n) => (Number.isFinite(n) ? (Math.abs(n) >= 100 ? n.toFixed(0) : n.toFixed(1)) : ""),
          }}
          empty={
            <Box textAlign="center" color="text-body-secondary">
              {hasData ? "No matching datapoints." : "No metric datapoints in the selected time range."}
            </Box>
          }
          noMatch={<Box textAlign="center" color="text-body-secondary">No matching series.</Box>}
        />
      )}
    </Container>
  );
}

export function CloudWatchDashboardCanvas({
  dashboardName,
  bodyJson,
  region,
  onSaveBody,
}: CloudWatchDashboardCanvasProps) {
  const [editMode, setEditMode] = useState(false);
  const [draft, setDraft] = useState(bodyJson);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    setDraft(bodyJson);
    setEditMode(false);
  }, [dashboardName, bodyJson]);

  const parsed = useMemo(() => {
    if (!bodyJson || !bodyJson.trim()) {
      return { kind: "empty" as const };
    }
    let raw: unknown;
    try {
      raw = JSON.parse(bodyJson);
    } catch (e) {
      return {
        kind: "error" as const,
        header: "Invalid dashboard JSON",
        message: e instanceof Error ? e.message : String(e),
      };
    }
    if (!raw || typeof raw !== "object" || Array.isArray(raw)) {
      return {
        kind: "error" as const,
        header: "Invalid dashboard body",
        message: "Dashboard body must be a JSON object containing a widgets array.",
      };
    }
    const obj = raw as Record<string, unknown>;
    if (!Array.isArray(obj.widgets)) {
      return {
        kind: "error" as const,
        header: "Invalid dashboard body",
        message: 'Dashboard body is missing a valid "widgets" array.',
      };
    }
    return { kind: "ok" as const, widgets: obj.widgets as RawDashboardWidget[] };
  }, [bodyJson]);

  const handleSave = async () => {
    if (!onSaveBody) return;
    setSaving(true);
    try {
      await onSaveBody(draft);
      setEditMode(false);
    } catch {
      // Keep edit mode open with the user's draft intact; caller reports the error.
    } finally {
      setSaving(false);
    }
  };

  return (
    <SpaceBetween size="m">
      <div className="cw-dash-toolbar">
        <Box variant="small" color="text-body-secondary">
          {dashboardName} · {region}
        </Box>
        <SpaceBetween direction="horizontal" size="xs">
          <Button onClick={() => { setDraft(bodyJson); setEditMode((v) => !v); }}>
            {editMode ? "Visual view" : "Edit JSON"}
          </Button>
          {editMode && onSaveBody && (
            <Button variant="primary" loading={saving} onClick={() => void handleSave()}>
              Save JSON
            </Button>
          )}
        </SpaceBetween>
      </div>

      {editMode ? (
        <Textarea
          ariaLabel="Dashboard body JSON editor"
          className="aws-code-editor"
          rows={14}
          value={draft}
          onChange={({ detail }) => setDraft(detail.value)}
        />
      ) : parsed.kind === "empty" ? (
        <Alert type="info" header="Empty dashboard body">
          No dashboard JSON has been saved yet. Use Edit JSON to add widgets.
        </Alert>
      ) : parsed.kind === "error" ? (
        <Alert type="error" header={parsed.header}>
          {parsed.message}
        </Alert>
      ) : parsed.widgets.length === 0 ? (
        <Box textAlign="center" color="text-body-secondary" padding="l">
          No widgets defined in this dashboard.
        </Box>
      ) : (
        <div className="cw-dash-grid" aria-label={`CloudWatch dashboard ${dashboardName}`}>
          {parsed.widgets.map((w, i) => {
            if (!w || typeof w !== "object" || Array.isArray(w)) {
              return (
                <div key={i} className="cw-dash-widget" style={{ gridColumn: "span 12" }}>
                  <Alert type="warning" header={`Widget #${i + 1}`}>
                    Unsupported widget definition (expected an object).
                  </Alert>
                </div>
              );
            }
            const width = typeof w.width === "number" && Number.isFinite(w.width) ? clamp(Math.round(w.width), 1, 24) : 12;
            const heightUnits = typeof w.height === "number" && Number.isFinite(w.height) ? clamp(Math.round(w.height), 2, 18) : 6;
            const heightPx = heightUnits * 34;
            const props =
              w.properties && typeof w.properties === "object" && !Array.isArray(w.properties)
                ? (w.properties as Record<string, unknown>)
                : null;
            const widgetType = typeof w.type === "string" ? w.type : "";
            const title =
              (props && typeof props.title === "string" && props.title) ||
              (widgetType === "text" ? "Notes" : `Widget #${i + 1}`);

            if (widgetType === "metric") {
              return (
                <div key={i} className="cw-dash-widget" style={{ gridColumn: `span ${width}` }}>
                  {props ? (
                    <MetricWidgetCard
                      index={i}
                      title={title}
                      heightPx={heightPx}
                      properties={props}
                      defaultRegion={region}
                    />
                  ) : (
                    <Container header={<Header variant="h3">{title}</Header>}>
                      <Alert type="error" header="Invalid metric widget">
                        Metric widget is missing properties.metrics.
                      </Alert>
                    </Container>
                  )}
                </div>
              );
            }

            if (widgetType === "text") {
              const md = props && typeof props.markdown === "string" ? props.markdown : "";
              return (
                <div key={i} className="cw-dash-widget" style={{ gridColumn: `span ${width}` }}>
                  <Container header={<Header variant="h3">{title}</Header>}>
                    {md ? (
                      <SimpleMarkdown markdown={md} />
                    ) : (
                      <Alert type="warning" header="Empty text widget">
                        Text widget is missing properties.markdown.
                      </Alert>
                    )}
                  </Container>
                </div>
              );
            }

            return (
              <div key={i} className="cw-dash-widget" style={{ gridColumn: `span ${width}` }}>
                <Alert type="warning" header={`Unsupported widget type: ${widgetType || "unknown"}`}>
                  CloudWatch dashboard canvas supports &quot;metric&quot; and &quot;text&quot; widgets.
                </Alert>
              </div>
            );
          })}
        </div>
      )}
    </SpaceBetween>
  );
}
