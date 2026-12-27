import { useMemo, type ReactNode } from "react";
import Board, { type BoardProps } from "@cloudscape-design/board-components/board";
import BoardItem from "@cloudscape-design/board-components/board-item";
import ItemsPalette, { type ItemsPaletteProps } from "@cloudscape-design/board-components/items-palette";
import BarChart from "@cloudscape-design/components/bar-chart";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
import ExpandableSection from "@cloudscape-design/components/expandable-section";
import Header from "@cloudscape-design/components/header";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import ProgressBar from "@cloudscape-design/components/progress-bar";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import { formatAuditAction, type HomeCounts, type HomeWidgetLayout, type HomeWidgetsResponse, type SessionInfo } from "../api";
import { formatAccountId } from "../awsClient";
import { ServiceTile } from "./AwsTopHeader";
import { ResourceIcon, type ResourceIconType } from "../icons/ResourceIcons";
import { findService } from "../serviceCatalog";

export interface HomeWidgetDef {
  id: string;
  title: string;
  description: string;
  defaultColumnSpan: number;
  defaultRowSpan: number;
  minColumnSpan: number;
  minRowSpan: number;
  defaultVisible: boolean;
}

export interface HomeWidgetData {
  title: string;
  description: string;
}

export const HOME_WIDGET_CATALOG: HomeWidgetDef[] = [
  {
    id: "recently-visited",
    title: "Recently visited",
    description: "Shortcuts to services you opened recently",
    defaultColumnSpan: 2,
    defaultRowSpan: 3,
    minColumnSpan: 1,
    minRowSpan: 2,
    defaultVisible: true,
  },
  {
    id: "aws-health",
    title: "AWS Health",
    description: "Open issues, scheduled changes, and notifications",
    defaultColumnSpan: 2,
    defaultRowSpan: 3,
    minColumnSpan: 1,
    minRowSpan: 2,
    defaultVisible: true,
  },
  {
    id: "cost-and-usage",
    title: "Cost and usage",
    description: "Estimated month-to-date and forecasted spend",
    defaultColumnSpan: 2,
    defaultRowSpan: 3,
    minColumnSpan: 2,
    minRowSpan: 2,
    defaultVisible: true,
  },
  {
    id: "security",
    title: "Security",
    description: "Control Tower posture score and high/critical findings",
    defaultColumnSpan: 2,
    defaultRowSpan: 3,
    minColumnSpan: 1,
    minRowSpan: 2,
    defaultVisible: true,
  },
  {
    id: "resource-summary",
    title: "Resource summary",
    description: "Live counts for the active account and region",
    defaultColumnSpan: 2,
    defaultRowSpan: 3,
    minColumnSpan: 2,
    minRowSpan: 2,
    defaultVisible: true,
  },
  {
    id: "explore-aws",
    title: "Explore AWS",
    description: "Quick solutions and common workflows",
    defaultColumnSpan: 2,
    defaultRowSpan: 3,
    minColumnSpan: 1,
    minRowSpan: 2,
    defaultVisible: true,
  },
  {
    id: "session-account",
    title: "Session & account health",
    description: "Active account ID, session status, and CLI exports",
    defaultColumnSpan: 2,
    defaultRowSpan: 2,
    minColumnSpan: 1,
    minRowSpan: 2,
    defaultVisible: false,
  },
  {
    id: "favorites",
    title: "Favorites",
    description: "Pinned services from your top navigation bar",
    defaultColumnSpan: 2,
    defaultRowSpan: 2,
    minColumnSpan: 1,
    minRowSpan: 2,
    defaultVisible: false,
  },
  {
    id: "denied-events",
    title: "Recent denied API calls",
    description: "Latest AccessDenied and blocked events from CloudTrail",
    defaultColumnSpan: 2,
    defaultRowSpan: 2,
    minColumnSpan: 1,
    minRowSpan: 2,
    defaultVisible: false,
  },
  {
    id: "cloudwatch-alarms",
    title: "CloudWatch alarms",
    description: "Current alarm state counts in this region",
    defaultColumnSpan: 2,
    defaultRowSpan: 2,
    minColumnSpan: 1,
    minRowSpan: 2,
    defaultVisible: false,
  },
];

export const DEFAULT_HOME_LAYOUT: HomeWidgetLayout[] = HOME_WIDGET_CATALOG.filter((w) => w.defaultVisible).map(
  (w) => ({
    id: w.id,
    columnSpan: w.defaultColumnSpan,
    rowSpan: w.defaultRowSpan,
  }),
);

const WIDGET_MAP = new Map(HOME_WIDGET_CATALOG.map((w) => [w.id, w]));

const RESOURCE_TILES: Array<{ key: string; label: string; service: string; view: string; resType: ResourceIconType }> = [
  { key: "ec2", label: "EC2 Instances", service: "ec2", view: "instances", resType: "instance" },
  { key: "ebs", label: "EBS Volumes", service: "ec2", view: "volumes", resType: "volume" },
  { key: "vpc", label: "VPCs", service: "vpc", view: "vpcs", resType: "vpc" },
  { key: "s3", label: "S3 Buckets", service: "s3", view: "buckets", resType: "bucket" },
  { key: "iam", label: "IAM Principals", service: "iam", view: "users", resType: "user" },
  { key: "kms", label: "KMS Keys", service: "kms", view: "keys", resType: "key" },
  { key: "lambda_functions", label: "Lambda Functions", service: "lambda", view: "functions", resType: "function" },
  { key: "load_balancers", label: "Load Balancers", service: "elbv2", view: "load-balancers", resType: "alb" },
  { key: "target_groups", label: "Target Groups", service: "elbv2", view: "target-groups", resType: "target-group" },
  { key: "ecr_repositories", label: "ECR Repositories", service: "ecr", view: "repositories", resType: "repository" },
  { key: "ecs_clusters", label: "ECS Clusters", service: "ecs", view: "clusters", resType: "cluster" },
  { key: "eks_clusters", label: "EKS Clusters", service: "eks", view: "clusters", resType: "nodegroup" },
  { key: "audit_events", label: "CloudTrail Events", service: "cloudtrail", view: "events", resType: "trail" },
];

const QUICK_SOLUTIONS = [
  { title: "Launch a virtual machine", desc: "Start an EC2 instance inside a VPC subnet with security groups.", service: "ec2", view: "launch" },
  { title: "Create an S3 bucket", desc: "Store objects and author IAM bucket policies.", service: "s3", view: "buckets" },
  { title: "Build a Lambda function", desc: "Deploy Python/Node.js serverless code with triggers.", service: "lambda", view: "functions" },
  { title: "Configure VPC & Endpoints", desc: "Manage subnets, routes, NACLs, SGs, and VPCE policies.", service: "vpc", view: "vpcs" },
  { title: "Simulate IAM policies", desc: "Test effective allow, implicitDeny, and explicitDeny.", service: "iam", view: "simulator" },
  { title: "Inspect CloudTrail events", desc: "Review allowed and denied API calls across this session.", service: "cloudtrail", view: "events" },
];

function formatUSD(v: number): string {
  return `$${(Number.isFinite(v) ? v : 0).toFixed(2)}`;
}

export const BOARD_ITEM_I18N = {
  dragHandleAriaLabel: "Drag handle",
  dragHandleAriaDescription: "Use Space or Enter to activate drag, arrow keys to move, Space or Enter to submit, or Escape to discard.",
  dragHandleTooltipText: "Drag to reorder",
  resizeHandleAriaLabel: "Resize handle",
  resizeHandleAriaDescription: "Use Space or Enter to activate resize, arrow keys to resize, Space or Enter to submit, or Escape to discard.",
  resizeHandleTooltipText: "Drag to resize",
};

const BOARD_I18N: BoardProps.I18nStrings<HomeWidgetData> = {
  liveAnnouncementDndStarted: (op) => (op === "resize" ? "Resizing started" : op === "reorder" ? "Dragging started" : "Inserting started"),
  liveAnnouncementDndItemReordered: (op) => `Item ${op.item.data.title} moved to row ${op.placement.y + 1}, column ${op.placement.x + 1}.`,
  liveAnnouncementDndItemResized: (op) => `Item ${op.item.data.title} resized to ${op.placement.width} columns by ${op.placement.height} rows.`,
  liveAnnouncementDndItemInserted: (op) => `Item ${op.item.data.title} inserted at row ${op.placement.y + 1}, column ${op.placement.x + 1}.`,
  liveAnnouncementDndCommitted: () => "Layout update committed.",
  liveAnnouncementDndDiscarded: () => "Layout update discarded.",
  liveAnnouncementItemRemoved: (op) => `Removed widget ${op.item.data.title}.`,
  navigationAriaLabel: "Board navigation",
  navigationAriaDescription: "Click on non-empty item to move focus over",
  navigationItemAriaLabel: (item) => (item ? item.data.title : "Empty"),
};

const PALETTE_I18N: ItemsPaletteProps.I18nStrings<HomeWidgetData> = {
  liveAnnouncementDndStarted: "Dragging widget from palette.",
  liveAnnouncementDndDiscarded: "Widget insertion cancelled.",
  navigationAriaLabel: "Widget palette navigation",
  navigationItemAriaLabel: (item) => item.data.title,
};

export interface HomeBoardWidgetsProps {
  layout: HomeWidgetLayout[];
  session: SessionInfo;
  counts?: HomeCounts;
  widgets?: HomeWidgetsResponse;
  recentlyVisited: string[];
  favorites: string[];
  onNavigate: (service: string, view: string) => void;
  onLayoutChange: (next: HomeWidgetLayout[]) => void;
  onOpenAddWidgets: () => void;
}

export function HomeBoardWidgets({
  layout,
  session,
  counts,
  widgets,
  recentlyVisited,
  favorites,
  onNavigate,
  onLayoutChange,
  onOpenAddWidgets,
}: HomeBoardWidgetsProps) {
  const boardItems = useMemo<BoardProps.Item<HomeWidgetData>[]>(() => {
    return layout
      .map((entry) => {
        const def = WIDGET_MAP.get(entry.id);
        if (!def) return null;
        return {
          id: def.id,
          columnSpan: Math.max(def.minColumnSpan, Math.min(4, entry.columnSpan || def.defaultColumnSpan)),
          rowSpan: Math.max(def.minRowSpan, entry.rowSpan || def.defaultRowSpan),
          definition: {
            minColumnSpan: def.minColumnSpan,
            minRowSpan: def.minRowSpan,
            defaultColumnSpan: def.defaultColumnSpan,
            defaultRowSpan: def.defaultRowSpan,
          },
          data: { title: def.title, description: def.description },
        } as BoardProps.Item<HomeWidgetData>;
      })
      .filter((x): x is BoardProps.Item<HomeWidgetData> => x !== null);
  }, [layout]);

  const recentServices = useMemo(
    () => recentlyVisited.map((id) => findService(id)).filter((s): s is NonNullable<typeof s> => Boolean(s)),
    [recentlyVisited],
  );
  const favServices = useMemo(
    () => favorites.map((id) => findService(id)).filter((s): s is NonNullable<typeof s> => Boolean(s)),
    [favorites],
  );

  const renderWidgetBody = (id: string): ReactNode => {
    switch (id) {
      case "recently-visited":
        return recentServices.length === 0 ? (
          <Box color="text-body-secondary">Services you open will appear here.</Box>
        ) : (
          <ColumnLayout columns={2}>
            {recentServices.map((s) => (
              <div key={s.id} style={{ display: "flex", alignItems: "center", gap: 8, padding: "4px 0" }}>
                <ServiceTile id={s.id} size="sm" />
                <Link
                  href={`#${s.id}/${s.defaultView}`}
                  onFollow={(e) => {
                    e.preventDefault();
                    onNavigate(s.id, s.defaultView);
                  }}
                >
                  {s.name}
                </Link>
              </div>
            ))}
          </ColumnLayout>
        );

      case "aws-health": {
        const health = widgets?.health;
        return (
          <SpaceBetween size="m">
            <KeyValuePairs
              columns={3}
              items={[
                {
                  label: "Open issues",
                  value: (
                    <StatusIndicator type={(health?.open_issues ?? 0) > 0 ? "error" : "success"}>
                      {health?.open_issues ?? 0}
                    </StatusIndicator>
                  ),
                },
                {
                  label: "Scheduled changes",
                  value: <Box fontWeight="bold">{health?.scheduled_changes ?? 0}</Box>,
                },
                {
                  label: "Other notifications",
                  value: <Box fontWeight="bold">{health?.other_notifications ?? 0}</Box>,
                },
              ]}
            />
            {health && health.items.length > 0 ? (
              <SpaceBetween size="xs">
                {health.items.slice(0, 4).map((item, idx) => (
                  <div key={item.id || `${idx}`} className="aws-home-health-item">
                    <StatusIndicator type={item.status === "ALARM" ? "error" : "info"}>
                      {item.title || item.id || "Notification"}
                    </StatusIndicator>
                    {item.detail ? (
                      <Box variant="small" color="text-body-secondary">
                        {item.detail}
                      </Box>
                    ) : null}
                  </div>
                ))}
              </SpaceBetween>
            ) : (
              <Box variant="small" color="text-body-secondary">
                No active health events reported for this region.
              </Box>
            )}
          </SpaceBetween>
        );
      }

      case "cost-and-usage": {
        const cost = widgets?.cost;
        const currentUsd = cost?.current_month_usd ?? 0;
        const forecastUsd = cost?.forecasted_usd ?? 0;
        const byService = cost?.by_service ?? [];
        const chartData =
          byService.length > 0
            ? byService.map((s) => ({ x: s.service, y: s.usd }))
            : [
                { x: "Current", y: currentUsd },
                { x: "Forecast", y: forecastUsd },
              ];
        return (
          <SpaceBetween size="s">
            <KeyValuePairs
              columns={2}
              items={[
                { label: "Current month", value: <Box variant="awsui-value-large">{formatUSD(currentUsd)}</Box> },
                { label: "Forecasted month-end", value: <Box variant="awsui-value-large">{formatUSD(forecastUsd)}</Box> },
              ]}
            />
            <BarChart
              height={170}
              hideFilter
              hideLegend
              xTitle={byService.length > 0 ? "Service" : "Period"}
              yTitle="USD"
              series={[
                {
                  title: "Estimated USD",
                  type: "bar",
                  data: chartData,
                  valueFormatter: (val: number) => formatUSD(val),
                },
              ]}
              empty={
                <Box textAlign="center" color="text-body-secondary">
                  No billable resources running in this region.
                </Box>
              }
            />
            <SpaceBetween direction="horizontal" size="m">
              <Link onFollow={(e) => { e.preventDefault(); onNavigate("billing", "cost-explorer"); }}>
                Cost Explorer
              </Link>
              <Link onFollow={(e) => { e.preventDefault(); onNavigate("billing", "budgets"); }}>
                Budgets
              </Link>
            </SpaceBetween>
          </SpaceBetween>
        );
      }

      case "security": {
        const sec = widgets?.security;
        const score = sec?.score_percent ?? 100;
        return (
          <SpaceBetween size="m">
            <ProgressBar
              value={score}
              label="Security posture score"
              description={`${sec?.failed_controls ?? 0} failed of ${sec?.total_controls ?? 0} controls`}
              status={score < 70 ? "error" : "in-progress"}
            />
            <KeyValuePairs
              columns={3}
              items={[
                { label: "Failed controls", value: <Box fontWeight="bold">{sec?.failed_controls ?? 0}</Box> },
                { label: "High findings", value: <Box fontWeight="bold">{sec?.high_findings ?? 0}</Box> },
                { label: "Critical findings", value: <Box fontWeight="bold">{sec?.critical_findings ?? 0}</Box> },
              ]}
            />
            <Link onFollow={(e) => { e.preventDefault(); onNavigate("securityhub", "findings"); }}>
              Go to Security Hub
            </Link>
          </SpaceBetween>
        );
      }

      case "resource-summary":
        return (
          <div className="aws-home-grid">
            {RESOURCE_TILES.map((t) => (
              <button
                key={t.key}
                type="button"
                className="aws-home-metric"
                onClick={() => onNavigate(t.service, t.view)}
              >
                <div className="aws-home-metric-head">
                  <Box variant="awsui-key-label">{t.label}</Box>
                  <ResourceIcon type={t.resType} size={17} />
                </div>
                <Box variant="awsui-value-large">{(() => { const v = counts?.[t.key]; return typeof v === "number" ? v : 0; })()}</Box>
              </button>
            ))}
          </div>
        );

      case "explore-aws":
        return (
          <ColumnLayout columns={2} variant="text-grid">
            {QUICK_SOLUTIONS.map((q) => (
              <div key={q.title} style={{ display: "flex", alignItems: "flex-start", gap: 10 }}>
                <ServiceTile id={q.service} />
                <div>
                  <div>
                    <Link
                      href={`#${q.service}/${q.view}`}
                      onFollow={(e) => {
                        e.preventDefault();
                        onNavigate(q.service, q.view);
                      }}
                    >
                      <strong>{q.title}</strong>
                    </Link>
                  </div>
                  <Box variant="small" color="text-body-secondary">
                    {q.desc}
                  </Box>
                </div>
              </div>
            ))}
          </ColumnLayout>
        );

      case "session-account":
        return (
          <SpaceBetween size="m">
            <KeyValuePairs
              columns={2}
              items={[
                {
                  label: "Status",
                  value: <StatusIndicator type="success">Running</StatusIndicator>,
                },
                {
                  label: "Account ID",
                  value: (
                    <CopyToClipboard
                      textToCopy={session.account_id}
                      copyButtonText={formatAccountId(session.account_id)}
                      copySuccessText="Copied"
                      copyErrorText="Failed"
                      variant="inline"
                    />
                  ),
                },
                { label: "Session ID", value: <span className="aws-mono">{session.session_id}</span> },
                {
                  label: "Network isolation",
                  value: session.air_gapped ? (
                    <StatusIndicator type="info">Air-gapped (VPCE)</StatusIndicator>
                  ) : (
                    <StatusIndicator type="success">Standard</StatusIndicator>
                  ),
                },
              ]}
            />
            <Box variant="small" color="text-body-secondary">
              Active principal: <span className="aws-mono">{session.principal_arn}</span>
            </Box>
            <ExpandableSection headerText="CLI credentials (export AWS_...)">
              <SpaceBetween size="xs">
                <pre className="aws-mono aws-home-cli-pre">
                  {session.cli_env}
                </pre>
                <CopyToClipboard
                  textToCopy={session.cli_env}
                  copyButtonText="Copy CLI exports"
                  copySuccessText="Copied CLI exports"
                  copyErrorText="Copy failed"
                />
              </SpaceBetween>
            </ExpandableSection>
          </SpaceBetween>
        );

      case "favorites":
        return favServices.length === 0 ? (
          <Box color="text-body-secondary">Open Services and click the star icon to pin favorites.</Box>
        ) : (
          <SpaceBetween size="xs">
            {favServices.map((s) => (
              <div key={s.id} style={{ display: "flex", alignItems: "center", gap: 10 }}>
                <ServiceTile id={s.id} size="sm" />
                <Link
                  href={`#${s.id}/${s.defaultView}`}
                  onFollow={(e) => {
                    e.preventDefault();
                    onNavigate(s.id, s.defaultView);
                  }}
                >
                  {s.name}
                </Link>
                <Box variant="small" color="text-body-secondary">
                  — {s.description}
                </Box>
              </div>
            ))}
          </SpaceBetween>
        );

      case "denied-events": {
        const denied = widgets?.denied_events ?? [];
        if (denied.length === 0) {
          return <Box color="text-body-secondary">No denied API calls recorded for this session.</Box>;
        }
        return (
          <SpaceBetween size="xs">
            {denied.slice(0, 6).map((ev, idx) => (
              <div key={ev.id ?? idx} style={{ display: "flex", justifyContent: "space-between", gap: 8 }}>
                <span className="aws-mono">
                  {formatAuditAction(ev)}
                </span>
                <StatusIndicator type="error">{ev.error_code || "Denied"}</StatusIndicator>
              </div>
            ))}
          </SpaceBetween>
        );
      }

      case "cloudwatch-alarms": {
        const alarms = widgets?.alarms;
        return (
          <KeyValuePairs
            columns={3}
            items={[
              {
                label: "In alarm",
                value: (
                  <StatusIndicator type={(alarms?.alarm ?? 0) > 0 ? "error" : "success"}>
                    {alarms?.alarm ?? 0}
                  </StatusIndicator>
                ),
              },
              {
                label: "OK",
                value: <StatusIndicator type="success">{alarms?.ok ?? 0}</StatusIndicator>,
              },
              {
                label: "Insufficient data",
                value: <StatusIndicator type="pending">{alarms?.insufficient_data ?? 0}</StatusIndicator>,
              },
            ]}
          />
        );
      }

      default:
        return <Box color="text-body-secondary">Widget unavailable.</Box>;
    }
  };

  return (
    <Board<HomeWidgetData>
      items={boardItems}
      i18nStrings={BOARD_I18N}
      empty={
        <Box textAlign="center" color="text-body-secondary" padding="l">
          <SpaceBetween size="s">
            <Box variant="strong">No widgets on Console Home</Box>
            <Button onClick={onOpenAddWidgets}>Add widgets</Button>
          </SpaceBetween>
        </Box>
      }
      onItemsChange={({ detail }) => {
        onLayoutChange(
          detail.items.map((item) => ({
            id: item.id,
            columnSpan: item.columnSpan ?? item.definition?.defaultColumnSpan ?? 2,
            rowSpan: item.rowSpan ?? item.definition?.defaultRowSpan ?? 2,
          })),
        );
      }}
      renderItem={(item, actions) => (
        <BoardItem
          header={
            <Header variant="h2" description={item.data.description}>
              {item.data.title}
            </Header>
          }
          settings={
            <ButtonDropdown
              variant="icon"
              ariaLabel={`Widget actions for ${item.data.title}`}
              items={[{ id: "remove", text: "Remove" }]}
              onItemClick={({ detail }) => {
                if (detail.id === "remove") {
                  actions.removeItem();
                }
              }}
            />
          }
          i18nStrings={BOARD_ITEM_I18N}
        >
          {renderWidgetBody(item.id)}
        </BoardItem>
      )}
    />
  );
}

export function HomeWidgetPalette({
  activeIds,
  onToggleWidget,
}: {
  activeIds: Set<string>;
  onToggleWidget: (widget: HomeWidgetDef, active: boolean) => void;
}) {
  const paletteItems = useMemo<ItemsPaletteProps.Item<HomeWidgetData>[]>(
    () =>
      HOME_WIDGET_CATALOG.filter((w) => !activeIds.has(w.id)).map((w) => ({
        id: w.id,
        definition: {
          minColumnSpan: w.minColumnSpan,
          minRowSpan: w.minRowSpan,
          defaultColumnSpan: w.defaultColumnSpan,
          defaultRowSpan: w.defaultRowSpan,
        },
        data: { title: w.title, description: w.description },
      })),
    [activeIds],
  );

  return (
    <SpaceBetween size="m">
      <div className="aws-home-palette-list">
        {HOME_WIDGET_CATALOG.map((w) => {
          const isAdded = activeIds.has(w.id);
          return (
            <div key={w.id} className="aws-home-palette-row">
              <div className="aws-home-palette-info">
                <Box variant="strong">{w.title}</Box>
                <Box variant="small" color="text-body-secondary">
                  {w.description}
                </Box>
              </div>
              <div className="aws-home-palette-action">
                <Button
                  ariaLabel={isAdded ? `Remove ${w.title}` : `Add ${w.title}`}
                  onClick={() => onToggleWidget(w, !isAdded)}
                >
                  {isAdded ? "Remove" : "Add"}
                </Button>
              </div>
            </div>
          );
        })}
      </div>
      {paletteItems.length > 0 ? (
        <ItemsPalette<HomeWidgetData>
          items={paletteItems}
          i18nStrings={PALETTE_I18N}
          renderItem={(item) => (
            <BoardItem
              header={<Header variant="h2">{item.data.title}</Header>}
              i18nStrings={BOARD_ITEM_I18N}
            >
              <Box variant="small" color="text-body-secondary">
                {item.data.description}
              </Box>
            </BoardItem>
          )}
        />
      ) : null}
    </SpaceBetween>
  );
}
