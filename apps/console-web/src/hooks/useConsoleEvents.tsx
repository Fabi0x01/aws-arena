import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { useQueryClient } from "@tanstack/react-query";
import type { SessionInfo } from "../api";

export type SSEStatus = "connecting" | "connected" | "reconnecting";

export interface AuditEvent {
  id?: number;
  session_id: string;
  account_id: string;
  region: string;
  service: string;
  action: string;
  principal_arn: string;
  source_ip: string;
  source_vpce?: string;
  allowed: boolean;
  error_code?: string;
  deny_reason?: string;
  matched_source?: string;
  resource_arns?: string[];
  timestamp: string;
}

export interface ResourceChangedEvent {
  session_id: string;
  account_id?: string;
  region?: string;
  service: string;
  operation: string;
  resource_id?: string;
  timestamp: string;
}

export interface ConsoleEventsContextValue {
  status: SSEStatus;
  events: AuditEvent[];
  unreadDeniedCount: number;
  paused: boolean;
  setPaused: (paused: boolean) => void;
  clearEvents: () => void;
  resetUnreadDenied: () => void;
  drawerOpen: boolean;
  setDrawerOpen: (open: boolean) => void;
}

const MAX_AUDIT_EVENTS = 200;
const INVALIDATE_DEBOUNCE_MS = 300;
const INITIAL_BACKOFF_MS = 1000;
const MAX_BACKOFF_MS = 15000;

const READ_ONLY_PREFIXES = [
  "Get",
  "List",
  "Describe",
  "Head",
  "Lookup",
  "Search",
  "BatchGet",
  "Check",
  "Simulate",
  "Validate",
  "Test",
  "Query",
  "Scan",
  "SelectObjectContent",
];

/** Returns true if an AWS action name is considered a mutating/write operation. */
export function isWriteAction(action: string): boolean {
  const op = action.includes(":") ? action.split(":").pop() ?? action : action;
  if (!op) return false;
  return !READ_ONLY_PREFIXES.some((prefix) => op.startsWith(prefix));
}

export const SERVICE_QUERY_KEYS: Record<string, string[]> = {
  ec2: ["ec2-instances", "ec2-launch-templates", "ec2-volumes", "vpc", "tgw-overview", "home-counts", "home-widgets"],
  vpc: ["vpc", "tgw-overview", "home-counts", "home-widgets"],
  iam: ["iam", "iam-policy-detail", "iam-roles", "home-counts", "home-widgets", "console/access-portal"],
  sts: ["session", "iam", "home-widgets"],
  ecs: ["ecs-overview", "home-counts", "home-widgets"],
  eks: ["eks-overview", "eks-workloads", "home-counts", "home-widgets"],
  ecr: ["ecr-overview", "home-counts", "home-widgets"],
  elbv2: ["elbv2", "elbv2-overview", "home-counts", "home-widgets"],
  elasticloadbalancing: ["elbv2", "elbv2-overview", "home-counts", "home-widgets"],
  lambda: [
    "lambda",
    "lambda-detail",
    "lambda-layers",
    "lambda-layer-versions",
    "lambda-logs",
    "lambda-metrics",
    "home-counts",
    "home-widgets",
  ],
  autoscaling: ["autoscaling-overview", "home-counts", "home-widgets"],
  cloudformation: ["cfn-overview", "cfn-stack", "home-counts", "home-widgets"],
  s3: ["s3-buckets", "s3-config", "s3-obj-meta", "s3-objects", "s3-policy", "s3-versions", "home-counts", "home-widgets"],
  monitoring: [
    "cw-overview",
    "cw-alarm-stats",
    "cw-dash-detail",
    "cw-dash-widget-stats",
    "cw-events",
    "cw-mf",
    "cw-stats",
    "cw-streams",
    "home-widgets",
  ],
  cloudwatch: [
    "cw-overview",
    "cw-alarm-stats",
    "cw-dash-detail",
    "cw-dash-widget-stats",
    "cw-events",
    "cw-mf",
    "cw-stats",
    "cw-streams",
    "home-widgets",
  ],
  logs: ["cw-overview", "cw-events", "cw-mf", "cw-streams", "lambda-logs"],
  cloudtrail: ["cloudtrail-trails", "cloudtrail-detail", "cloudtrail-events"],
  organizations: ["organizations", "home-counts", "home-widgets", "console/access-portal"],
  controltower: ["controltower", "organizations", "home-widgets", "console/access-portal"],
  sso: ["sso", "console/access-portal", "iam-roles"],
  "sso-admin": ["sso", "console/access-portal", "iam-roles"],
  identitystore: ["sso", "console/access-portal"],
  rds: ["data", "rds-extras", "home-counts", "home-widgets"],
  elasticache: ["data", "elasticache-extras", "home-counts", "home-widgets"],
  dynamodb: ["data", "ddb-detail", "ddb-backups", "home-counts", "home-widgets"],
  sqs: ["data", "sqs-detail", "home-counts", "home-widgets"],
  sns: ["data", "sns-detail", "home-counts", "home-widgets"],
  events: ["data", "eventbridge-rules", "eventbridge-targets", "scheduler-overview", "home-counts", "home-widgets"],
  eventbridge: ["data", "eventbridge-rules", "eventbridge-targets", "scheduler-overview", "home-counts", "home-widgets"],
  scheduler: ["scheduler-overview", "data"],
  states: ["data", "sfn-detail", "sfn-exec-history", "home-counts", "home-widgets"],
  stepfunctions: ["data", "sfn-detail", "sfn-exec-history", "home-counts", "home-widgets"],
  kinesis: ["data", "kinesis-detail", "home-counts", "home-widgets"],
  firehose: ["data", "firehose", "home-counts", "home-widgets"],
  route53: ["route53-overview", "route53-records", "home-counts", "home-widgets"],
  acm: ["acm-overview", "home-counts", "home-widgets"],
  wafv2: ["wafv2-overview", "home-counts", "home-widgets"],
  apigateway: ["edge", "apigw-rest-detail", "apigw-http-detail", "apigw-keys", "apigw-plans", "home-counts", "home-widgets"],
  apigatewayv2: ["edge", "apigw-http-detail", "home-counts", "home-widgets"],
  cloudfront: ["edge", "cf-detail", "cf-oac", "home-counts", "home-widgets"],
  cognito: ["edge", "cognito-pool-detail", "home-counts", "home-widgets"],
  "cognito-idp": ["edge", "cognito-pool-detail", "home-counts", "home-widgets"],
  glue: ["glue-overview", "home-counts", "home-widgets"],
  athena: ["athena-overview", "home-counts", "home-widgets"],
  opensearch: ["opensearch-overview", "home-counts", "home-widgets"],
  es: ["opensearch-overview", "home-counts", "home-widgets"],
  codecommit: ["codecommit-overview", "codecommit-repo", "codecommit-file", "home-counts", "home-widgets"],
  codebuild: ["codebuild-overview", "home-counts", "home-widgets"],
  codepipeline: ["codepipeline-overview", "home-counts", "home-widgets"],
  backup: ["backup-overview", "home-counts", "home-widgets"],
  efs: ["efs-overview", "home-counts", "home-widgets"],
  config: ["config-overview", "home-counts", "home-widgets"],
  guardduty: ["guardduty-overview", "home-counts", "home-widgets"],
  xray: ["xray-overview", "xray-trace", "home-counts", "home-widgets"],
  ssm: ["ops", "ssm-commands", "ssm-param-hist", "home-counts", "home-widgets"],
  secretsmanager: ["ops", "secret-detail", "home-counts", "home-widgets"],
  kms: ["kms-keys", "kms-key", "home-counts", "home-widgets"],
  // M20 services & aliases
  appsync: ["appsync", "home-counts", "home-widgets"],
  pipes: ["eventbridge-pipes", "eventbridge-rules", "home-widgets"],
  ses: ["ses", "home-counts", "home-widgets"],
  sesv2: ["ses", "home-counts", "home-widgets"],
  kafka: ["msk", "home-counts", "home-widgets"],
  msk: ["msk", "home-counts", "home-widgets"],
  mq: ["mq", "home-counts", "home-widgets"],
  route53resolver: ["route53-resolver", "route53-overview", "home-widgets"],
  codedeploy: ["codedeploy", "home-counts", "home-widgets"],
  batch: ["batch", "home-counts", "home-widgets"],
  redshift: ["redshift", "home-counts", "home-widgets"],
  appconfig: ["appconfig", "home-counts", "home-widgets"],
  identitycenter: ["sso", "console/access-portal", "iam-roles"],
  ce: ["billing", "home-widgets"],
  budgets: ["billing", "home-widgets"],
  billing: ["billing", "home-widgets"],
  freetier: ["billing", "home-widgets"],
  tagging: ["resource-groups", "home-widgets"],
  resourcegroupstaggingapi: ["resource-groups", "home-widgets"],
  "resource-groups": ["resource-groups", "home-widgets"],
  ram: ["ram", "vpc", "tgw-overview", "home-widgets"],
  securityhub: ["securityhub", "home-widgets"],
};

const DEFAULT_CONTEXT: ConsoleEventsContextValue = {
  status: "connecting",
  events: [],
  unreadDeniedCount: 0,
  paused: false,
  setPaused: () => {},
  clearEvents: () => {},
  resetUnreadDenied: () => {},
  drawerOpen: false,
  setDrawerOpen: () => {},
};

const ConsoleEventsContext = createContext<ConsoleEventsContextValue>(DEFAULT_CONTEXT);

export interface ConsoleEventsProviderProps {
  session: SessionInfo | null | undefined;
  onSessionExpired?: () => void;
  children: ReactNode;
}

export function ConsoleEventsProvider({
  session,
  onSessionExpired,
  children,
}: ConsoleEventsProviderProps) {
  const qc = useQueryClient();
  const [status, setStatus] = useState<SSEStatus>("connecting");
  const [events, setEvents] = useState<AuditEvent[]>([]);
  const [unreadDeniedCount, setUnreadDeniedCount] = useState(0);
  const [paused, setPausedState] = useState(false);
  const [drawerOpen, setDrawerOpenState] = useState(false);

  const pausedRef = useRef(paused);
  pausedRef.current = paused;
  const drawerOpenRef = useRef(drawerOpen);
  drawerOpenRef.current = drawerOpen;
  const onSessionExpiredRef = useRef(onSessionExpired);
  onSessionExpiredRef.current = onSessionExpired;

  const eventsRef = useRef<AuditEvent[]>([]);
  eventsRef.current = events;
  const seenIdsRef = useRef<Set<number>>(new Set());

  const setPaused = useCallback((next: boolean) => {
    pausedRef.current = next;
    setPausedState(next);
  }, []);

  const resetUnreadDenied = useCallback(() => {
    setUnreadDeniedCount(0);
  }, []);

  const setDrawerOpen = useCallback((next: boolean) => {
    drawerOpenRef.current = next;
    setDrawerOpenState(next);
    if (next) {
      setUnreadDeniedCount(0);
    }
  }, []);

  const clearEvents = useCallback(() => {
    seenIdsRef.current.clear();
    eventsRef.current = [];
    setEvents([]);
    setUnreadDeniedCount(0);
  }, []);

  const sessionKey = session
    ? `${session.session_id}:${session.account_id}:${session.principal_arn}`
    : "";

  useEffect(() => {
    seenIdsRef.current.clear();
    eventsRef.current = [];
    setEvents([]);
    setUnreadDeniedCount(0);
    if (!sessionKey || typeof EventSource === "undefined") {
      setStatus("connecting");
      return;
    }

    let closedByCleanup = false;
    let expired = false;
    let backoffMs = INITIAL_BACKOFF_MS;
    let es: EventSource | null = null;
    let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
    let invalidateTimer: ReturnType<typeof setTimeout> | null = null;
    const pendingPrefixes = new Set<string>();

    const clearTimers = () => {
      if (reconnectTimer !== null) {
        clearTimeout(reconnectTimer);
        reconnectTimer = null;
      }
      if (invalidateTimer !== null) {
        clearTimeout(invalidateTimer);
        invalidateTimer = null;
      }
      pendingPrefixes.clear();
    };

    const scheduleInvalidation = (prefixes: string[]) => {
      for (const prefix of prefixes) {
        pendingPrefixes.add(prefix);
      }
      if (invalidateTimer !== null) {
        clearTimeout(invalidateTimer);
      }
      invalidateTimer = setTimeout(() => {
        invalidateTimer = null;
        const toInvalidate = Array.from(pendingPrefixes);
        pendingPrefixes.clear();
        for (const prefix of toInvalidate) {
          qc.invalidateQueries({ queryKey: prefix.includes("/") ? prefix.split("/") : [prefix] });
        }
      }, INVALIDATE_DEBOUNCE_MS);
    };

    const connect = () => {
      if (closedByCleanup || expired) return;
      const stream = new EventSource("/api/console/events");
      es = stream;

      stream.addEventListener("connected", () => {
        if (closedByCleanup || expired || es !== stream) return;
        backoffMs = INITIAL_BACKOFF_MS;
        setStatus("connected");
      });

      stream.addEventListener("audit", (msg) => {
        if (closedByCleanup || expired || es !== stream) return;
        if (pausedRef.current) return;
        let ev: AuditEvent;
        try {
          ev = JSON.parse((msg as MessageEvent<string>).data) as AuditEvent;
        } catch {
          return;
        }
        if (!ev || typeof ev !== "object") return;
        if (typeof ev.id === "number") {
          if (seenIdsRef.current.has(ev.id)) return;
          seenIdsRef.current.add(ev.id);
        }
        const prev = eventsRef.current;
        const combined = [ev, ...prev];
        let next = combined;
        if (combined.length > MAX_AUDIT_EVENTS) {
          const evicted = combined.slice(MAX_AUDIT_EVENTS);
          for (const old of evicted) {
            if (typeof old.id === "number") {
              seenIdsRef.current.delete(old.id);
            }
          }
          next = combined.slice(0, MAX_AUDIT_EVENTS);
        }
        eventsRef.current = next;
        setEvents(next);
        if (!ev.allowed && !drawerOpenRef.current) {
          setUnreadDeniedCount((c) => c + 1);
        }
      });

      stream.addEventListener("resource_changed", (msg) => {
        if (closedByCleanup || expired || es !== stream) return;
        let ev: ResourceChangedEvent;
        try {
          ev = JSON.parse((msg as MessageEvent<string>).data) as ResourceChangedEvent;
        } catch {
          return;
        }
        const svc = (ev.service || "").toLowerCase();
        const op = ev.operation || "";
        if (svc === "cloudtrail" && op === "LookupEvents") return;
        const prefixes = SERVICE_QUERY_KEYS[svc];
        if (!prefixes || prefixes.length === 0) return;
        scheduleInvalidation(prefixes);
      });

      stream.addEventListener("resync", () => {
        if (closedByCleanup || expired || es !== stream) return;
        qc.invalidateQueries({ refetchType: "active" });
      });

      stream.addEventListener("session_expired", () => {
        if (closedByCleanup || es !== stream) return;
        expired = true;
        clearTimers();
        stream.close();
        es = null;
        onSessionExpiredRef.current?.();
      });

      stream.onerror = () => {
        if (closedByCleanup || expired || es !== stream) return;
        stream.close();
        es = null;
        setStatus("reconnecting");
        const baseDelay = Math.min(backoffMs, MAX_BACKOFF_MS);
        const jitter = Math.random() * Math.min(250, baseDelay * 0.1);
        backoffMs = Math.min(backoffMs * 2, MAX_BACKOFF_MS);
        reconnectTimer = setTimeout(() => {
          reconnectTimer = null;
          connect();
        }, baseDelay + jitter);
      };
    };

    setStatus("connecting");
    connect();

    return () => {
      closedByCleanup = true;
      clearTimers();
      if (es) {
        es.close();
        es = null;
      }
    };
  }, [sessionKey, qc]);

  const value = useMemo<ConsoleEventsContextValue>(
    () => ({
      status,
      events,
      unreadDeniedCount,
      paused,
      setPaused,
      clearEvents,
      resetUnreadDenied,
      drawerOpen,
      setDrawerOpen,
    }),
    [status, events, unreadDeniedCount, paused, setPaused, clearEvents, resetUnreadDenied, drawerOpen, setDrawerOpen],
  );

  return <ConsoleEventsContext.Provider value={value}>{children}</ConsoleEventsContext.Provider>;
}

export function useConsoleEvents(): ConsoleEventsContextValue {
  return useContext(ConsoleEventsContext);
}
