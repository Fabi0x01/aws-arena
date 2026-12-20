import { useEffect, useMemo, useState } from "react";
import Button from "@cloudscape-design/components/button";
import { formatAuditAction } from "../api";
import { useConsole } from "../context/ConsoleContext";
import { isWriteAction, useConsoleEvents, type AuditEvent } from "../hooks/useConsoleEvents";

type FilterMode = "all" | "denied" | "writes";

function compactPrincipal(arn: string): string {
  if (!arn) return "—";
  const parts = arn.split("/");
  return parts[parts.length - 1] || arn;
}

function formatShortTime(ts: string): string {
  if (!ts) return "—";
  const ms = Date.parse(ts);
  if (!Number.isFinite(ms)) return ts;
  const diffSec = Math.floor((Date.now() - ms) / 1000);
  if (diffSec >= 0 && diffSec < 5) return "just now";
  if (diffSec >= 5 && diffSec < 60) return `${diffSec}s ago`;
  return new Date(ms).toLocaleTimeString([], { hour12: false, hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

function eventRowKey(ev: AuditEvent, idx: number): string {
  if (typeof ev.id === "number") return `id-${ev.id}`;
  return `idx-${idx}-${ev.timestamp}-${ev.action}`;
}

function matchesSearch(ev: AuditEvent, query: string): boolean {
  if (!query) return true;
  const q = query.toLowerCase();
  const formatted = formatAuditAction(ev).toLowerCase();
  if (formatted.includes(q)) return true;
  if ((ev.action || "").toLowerCase().includes(q)) return true;
  if ((ev.service || "").toLowerCase().includes(q)) return true;
  if ((ev.principal_arn || "").toLowerCase().includes(q)) return true;
  if ((ev.error_code || "").toLowerCase().includes(q)) return true;
  if (ev.resource_arns?.some((r) => r.toLowerCase().includes(q))) return true;
  return false;
}

export function CloudTrailActivityDrawer() {
  const { navigate } = useConsole();
  const {
    status,
    events,
    paused,
    setPaused,
    clearEvents,
    drawerOpen,
    setDrawerOpen,
  } = useConsoleEvents();

  const [filterMode, setFilterMode] = useState<FilterMode>("all");
  const [searchTerm, setSearchTerm] = useState("");
  const [expandedKey, setExpandedKey] = useState<string | null>(null);

  useEffect(() => {
    if (typeof document === "undefined") return;
    if (!drawerOpen) {
      document.body.classList.remove("aws-activity-drawer-open");
      return;
    }
    const headerEl = document.getElementById("aws-arena-top-chrome");
    const height = headerEl?.getBoundingClientRect().height || 80;
    document.documentElement.style.setProperty("--aws-top-chrome-height", `${Math.max(48, Math.round(height))}px`);
    document.body.classList.add("aws-activity-drawer-open");

    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setDrawerOpen(false);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => {
      window.removeEventListener("keydown", onKeyDown);
      document.body.classList.remove("aws-activity-drawer-open");
    };
  }, [drawerOpen, setDrawerOpen]);

  const filteredEvents = useMemo(() => {
    const q = searchTerm.trim();
    return events.filter((ev) => {
      if (filterMode === "denied" && ev.allowed) return false;
      if (filterMode === "writes" && !isWriteAction(ev.action)) return false;
      return matchesSearch(ev, q);
    });
  }, [events, filterMode, searchTerm]);

  if (!drawerOpen) return null;

  const statusLabel =
    status === "connected" ? "Live" : status === "reconnecting" ? "Reconnecting..." : "Connecting...";

  return (
    <aside
      className="aws-activity-drawer"
      role="region"
      aria-label="CloudTrail Activity"
    >
      <div className="aws-activity-header">
        <div className="aws-activity-title-group">
          <span className={`aws-sse-dot inline ${status}`} aria-hidden="true" />
          <span className="aws-activity-title">CloudTrail Activity</span>
          <span className="aws-activity-status">{statusLabel}</span>
        </div>
        <div className="aws-activity-header-actions">
          <Button
            variant="inline-link"
            onClick={() => setPaused(!paused)}
            ariaLabel={paused ? "Resume activity stream" : "Pause activity stream"}
          >
            {paused ? "Resume" : "Pause"}
          </Button>
          <Button
            variant="inline-link"
            onClick={() => {
              setExpandedKey(null);
              clearEvents();
            }}
            ariaLabel="Clear activity events"
          >
            Clear
          </Button>
          <Button
            variant="inline-link"
            onClick={() => setDrawerOpen(false)}
            ariaLabel="Close activity drawer"
          >
            Close
          </Button>
        </div>
      </div>

      <div className="aws-activity-filters">
        <div className="aws-activity-segmented" role="group" aria-label="Activity event filter">
          {(
            [
              { id: "all", label: "All" },
              { id: "denied", label: "Denied only" },
              { id: "writes", label: "Writes only" },
            ] as const
          ).map((opt) => (
            <button
              key={opt.id}
              type="button"
              className={`aws-activity-seg-btn ${filterMode === opt.id ? "active" : ""}`}
              aria-pressed={filterMode === opt.id}
              onClick={() => setFilterMode(opt.id)}
            >
              {opt.label}
            </button>
          ))}
        </div>
        <input
          type="text"
          className="aws-activity-search"
          aria-label="Filter activity events"
          placeholder="Filter action, service, principal, error, ARN..."
          value={searchTerm}
          onChange={(e) => setSearchTerm(e.target.value)}
        />
      </div>

      <div className="aws-activity-list" role="list" aria-label="Live audit events">
        {paused && (
          <div className="aws-activity-banner">
            Stream paused — new events are not being appended.
          </div>
        )}
        {filteredEvents.length === 0 ? (
          <div className="aws-activity-empty">
            {events.length === 0
              ? "Waiting for live AWS API activity..."
              : "No events match the current filters."}
          </div>
        ) : (
          filteredEvents.map((ev, idx) => {
            const key = eventRowKey(ev, idx);
            const isExpanded = expandedKey === key;
            const actionLabel = formatAuditAction(ev);
            return (
              <div
                key={key}
                role="listitem"
                className={`aws-activity-item ${ev.allowed ? "allow" : "deny"}`}
              >
                <button
                  type="button"
                  className="aws-activity-row"
                  aria-expanded={isExpanded}
                  onClick={() => setExpandedKey((curr) => (curr === key ? null : key))}
                >
                  <div className="aws-activity-row-top">
                    <span className={`aws-activity-badge ${ev.allowed ? "allow" : "deny"}`}>
                      {ev.allowed ? "Allow" : "Deny"}
                    </span>
                    <span className="aws-mono aws-activity-action">{actionLabel}</span>
                    <span className="aws-activity-time">{formatShortTime(ev.timestamp)}</span>
                  </div>
                  <div className="aws-activity-row-meta">
                    <span>{ev.region || "global"}</span>
                    <span>·</span>
                    <span className="aws-activity-principal" title={ev.principal_arn}>
                      {compactPrincipal(ev.principal_arn)}
                    </span>
                    {ev.error_code && (
                      <>
                        <span>·</span>
                        <span className="aws-activity-err-code">{ev.error_code}</span>
                      </>
                    )}
                  </div>
                </button>
                {isExpanded && (
                  <div className="aws-activity-detail">
                    <dl className="aws-activity-dl">
                      <dt>Action</dt>
                      <dd className="aws-mono">{actionLabel}</dd>
                      <dt>Decision</dt>
                      <dd>{ev.allowed ? "Allow" : "Deny"}</dd>
                      <dt>Principal ARN</dt>
                      <dd className="aws-mono">{ev.principal_arn || "—"}</dd>
                      <dt>Account ID</dt>
                      <dd className="aws-mono">{ev.account_id || "—"}</dd>
                      <dt>Region</dt>
                      <dd className="aws-mono">{ev.region || "global"}</dd>
                      <dt>Source IP</dt>
                      <dd className="aws-mono">{ev.source_ip || "—"}</dd>
                      {ev.source_vpce && (
                        <>
                          <dt>Source VPCE</dt>
                          <dd className="aws-mono">{ev.source_vpce}</dd>
                        </>
                      )}
                      {ev.resource_arns && ev.resource_arns.length > 0 && (
                        <>
                          <dt>Resources</dt>
                          <dd className="aws-mono">{ev.resource_arns.join(", ")}</dd>
                        </>
                      )}
                      {ev.error_code && (
                        <>
                          <dt>Error Code</dt>
                          <dd className="aws-mono">{ev.error_code}</dd>
                        </>
                      )}
                      {ev.deny_reason && (
                        <>
                          <dt>Deny Reason</dt>
                          <dd>{ev.deny_reason}</dd>
                        </>
                      )}
                      {ev.matched_source && (
                        <>
                          <dt>Matched Source</dt>
                          <dd className="aws-mono">{ev.matched_source}</dd>
                        </>
                      )}
                    </dl>
                    <div className="aws-activity-links">
                      <Button onClick={() => navigate("iam", "simulator")}>
                        IAM Policy Simulator
                      </Button>
                      <Button onClick={() => navigate("iam", "sts")}>
                        STS Decoder
                      </Button>
                      <Button onClick={() => navigate("cloudtrail", "events")}>
                        CloudTrail Event History
                      </Button>
                    </div>
                  </div>
                )}
              </div>
            );
          })
        )}
      </div>
    </aside>
  );
}
