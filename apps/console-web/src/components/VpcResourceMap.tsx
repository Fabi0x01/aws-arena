import { useMemo, useState } from "react";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import type { TGWAttachment, TGWSummary } from "../api";
import { ResourceIcon } from "../icons/ResourceIcons";
import type {
  IGWItem,
  NATItem,
  PeeringItem,
  RouteTableItem,
  SubnetItem,
  VPCEItem,
  VPCItem,
} from "../pages/VPCPage";

export interface VpcResourceMapProps {
  vpc: VPCItem;
  subnets: SubnetItem[];
  routeTables: RouteTableItem[];
  igws: IGWItem[];
  nats: NATItem[];
  vpces: VPCEItem[];
  peerings: PeeringItem[];
  transitGateways?: TGWSummary[];
  tgwAttachments?: TGWAttachment[];
  onNavigate?: (view: string, id?: string) => void;
}

interface NetConn {
  id: string;
  label: string;
  kind: "igw" | "nat" | "vpce" | "peering" | "tgw";
  subtext: string;
  view: string;
}

export function VpcResourceMap({
  vpc,
  subnets,
  routeTables,
  igws,
  nats,
  vpces,
  peerings,
  transitGateways = [],
  tgwAttachments = [],
  onNavigate,
}: VpcResourceMapProps) {
  const [hovered, setHovered] = useState<{ kind: string; id: string } | null>(null);

  const vpcSubnets = useMemo(
    () => subnets.filter((s) => s.vpc_id === vpc.id),
    [subnets, vpc.id],
  );
  const vpcRtbs = useMemo(
    () => routeTables.filter((r) => r.vpc_id === vpc.id),
    [routeTables, vpc.id],
  );
  const mainRtb = useMemo(() => vpcRtbs.find((r) => r.is_main), [vpcRtbs]);

  const subnetsByAz = useMemo(() => {
    const map = new Map<string, SubnetItem[]>();
    for (const s of vpcSubnets) {
      const az = s.availability_zone || "unknown-az";
      const list = map.get(az) ?? [];
      list.push(s);
      map.set(az, list);
    }
    return Array.from(map.entries()).sort(([a], [b]) => a.localeCompare(b));
  }, [vpcSubnets]);

  const connections: NetConn[] = useMemo(() => {
    const out: NetConn[] = [];
    for (const g of igws) {
      if (g.vpc_id === vpc.id) {
        out.push({ id: g.id, label: g.id, kind: "igw", subtext: "Internet gateway", view: "igws" });
      }
    }
    for (const n of nats) {
      if (n.vpc_id === vpc.id) {
        out.push({ id: n.id, label: n.id, kind: "nat", subtext: `NAT · ${n.subnet_id}`, view: "nats" });
      }
    }
    for (const ep of vpces) {
      if (ep.vpc_id === vpc.id) {
        out.push({
          id: ep.id,
          label: ep.id,
          kind: "vpce",
          subtext: `${ep.type} · ${ep.service_name.split(".").pop() || ep.service_name}`,
          view: "endpoints",
        });
      }
    }
    for (const p of peerings) {
      if (p.requester_vpc_id === vpc.id || p.accepter_vpc_id === vpc.id) {
        const peer = p.requester_vpc_id === vpc.id ? p.accepter_vpc_id : p.requester_vpc_id;
        out.push({ id: p.id, label: p.id, kind: "peering", subtext: `Peer · ${peer} (${p.status})`, view: "peerings" });
      }
    }
    const seenTgw = new Set<string>();
    for (const att of tgwAttachments) {
      if (att.vpcId === vpc.id && !seenTgw.has(att.transitGatewayId)) {
        seenTgw.add(att.transitGatewayId);
        const tgw = transitGateways.find((t) => t.id === att.transitGatewayId);
        out.push({
          id: att.transitGatewayId,
          label: att.transitGatewayId,
          kind: "tgw",
          subtext: `TGW · ${tgw?.description || att.id} (${att.state})`,
          view: "gateways",
        });
      }
    }
    return out;
  }, [vpc.id, igws, nats, vpces, peerings, transitGateways, tgwAttachments]);

  // Determine route table associated with each subnet (explicit else main).
  const rtbForSubnet = (subnetId: string): RouteTableItem | undefined =>
    vpcRtbs.find((r) => (r.subnet_ids ?? []).includes(subnetId)) || mainRtb;

  const isSubnetPublic = (subnetId: string): boolean => {
    const rt = rtbForSubnet(subnetId);
    if (!rt) return false;
    return (rt.routes ?? []).some(
      (r) =>
        (r.destination_cidr_block === "0.0.0.0/0" || r.destination_cidr_block === "::/0") &&
        Boolean(r.gateway_id && r.gateway_id.startsWith("igw-")),
    );
  };

  // Compute highlighted path set based on hovered node.
  const highlight = useMemo(() => {
    const subSet = new Set<string>();
    const rtbSet = new Set<string>();
    const connSet = new Set<string>();
    if (!hovered) return { subSet, rtbSet, connSet, active: false };

    if (hovered.kind === "vpc") {
      vpcSubnets.forEach((s) => subSet.add(s.id));
      vpcRtbs.forEach((r) => rtbSet.add(r.id));
      connections.forEach((c) => connSet.add(c.id));
    } else if (hovered.kind === "subnet") {
      subSet.add(hovered.id);
      const rt = rtbForSubnet(hovered.id);
      if (rt) {
        rtbSet.add(rt.id);
        for (const r of rt.routes ?? []) {
          if (r.gateway_id && r.gateway_id !== "local") connSet.add(r.gateway_id);
          if (r.nat_gateway_id) connSet.add(r.nat_gateway_id);
          if (r.vpc_endpoint_id) connSet.add(r.vpc_endpoint_id);
          if (r.vpc_peering_connection_id) connSet.add(r.vpc_peering_connection_id);
          if (r.transit_gateway_id) connSet.add(r.transit_gateway_id);
        }
      }
    } else if (hovered.kind === "rtb") {
      rtbSet.add(hovered.id);
      const rt = vpcRtbs.find((x) => x.id === hovered.id);
      for (const s of vpcSubnets) {
        if (rtbForSubnet(s.id)?.id === hovered.id) subSet.add(s.id);
      }
      if (rt) {
        for (const r of rt.routes ?? []) {
          if (r.gateway_id && r.gateway_id !== "local") connSet.add(r.gateway_id);
          if (r.nat_gateway_id) connSet.add(r.nat_gateway_id);
          if (r.vpc_endpoint_id) connSet.add(r.vpc_endpoint_id);
          if (r.vpc_peering_connection_id) connSet.add(r.vpc_peering_connection_id);
          if (r.transit_gateway_id) connSet.add(r.transit_gateway_id);
        }
      }
    } else {
      connSet.add(hovered.id);
      for (const rt of vpcRtbs) {
        const hits = (rt.routes ?? []).some(
          (r) =>
            r.gateway_id === hovered.id ||
            r.nat_gateway_id === hovered.id ||
            r.vpc_endpoint_id === hovered.id ||
            r.vpc_peering_connection_id === hovered.id ||
            r.transit_gateway_id === hovered.id,
        );
        if (hits) {
          rtbSet.add(rt.id);
          for (const s of vpcSubnets) {
            if (rtbForSubnet(s.id)?.id === rt.id) subSet.add(s.id);
          }
        }
      }
    }
    return { subSet, rtbSet, connSet, active: true };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hovered, vpcSubnets, vpcRtbs, connections, mainRtb]);

  const orderedSubnets = useMemo(() => subnetsByAz.flatMap(([, list]) => list), [subnetsByAz]);

  // Compute SVG bezier connectors using normalized row coordinates matching rendered AZ order.
  const subOrder = orderedSubnets.map((s) => s.id);
  const rtbOrder = vpcRtbs.map((r) => r.id);
  const connOrder = connections.map((c) => c.id);
  const yPct = (idx: number, total: number) =>
    total <= 1 ? 50 : 12 + (idx / (total - 1)) * 76;

  const vpcToSubEdges: Array<{ d: string; hot: boolean }> = [];
  orderedSubnets.forEach((s, si) => {
    const y2 = yPct(si, subOrder.length);
    const hot = highlight.active && highlight.subSet.has(s.id);
    vpcToSubEdges.push({
      d: `M 0 50 C 50 50, 50 ${y2}, 100 ${y2}`,
      hot,
    });
  });

  const subToRtbEdges: Array<{ d: string; hot: boolean }> = [];
  orderedSubnets.forEach((s, si) => {
    const rt = rtbForSubnet(s.id);
    if (!rt) return;
    const ri = rtbOrder.indexOf(rt.id);
    if (ri < 0) return;
    const y1 = yPct(si, subOrder.length);
    const y2 = yPct(ri, rtbOrder.length);
    const hot = highlight.active && highlight.subSet.has(s.id) && highlight.rtbSet.has(rt.id);
    subToRtbEdges.push({
      d: `M 0 ${y1} C 50 ${y1}, 50 ${y2}, 100 ${y2}`,
      hot,
    });
  });

  const rtbToConnEdges: Array<{ d: string; hot: boolean }> = [];
  const seenRtbConn = new Set<string>();
  vpcRtbs.forEach((rt, ri) => {
    for (const r of rt.routes ?? []) {
      const target =
        (r.gateway_id && r.gateway_id !== "local" ? r.gateway_id : "") ||
        r.nat_gateway_id ||
        r.vpc_endpoint_id ||
        r.vpc_peering_connection_id ||
        r.transit_gateway_id ||
        "";
      if (!target) continue;
      const edgeKey = `${rt.id}->${target}`;
      if (seenRtbConn.has(edgeKey)) continue;
      seenRtbConn.add(edgeKey);
      const ci = connOrder.indexOf(target);
      if (ci < 0) continue;
      const y1 = yPct(ri, rtbOrder.length);
      const y2 = yPct(ci, connOrder.length);
      const hot = highlight.active && highlight.rtbSet.has(rt.id) && highlight.connSet.has(target);
      rtbToConnEdges.push({
        d: `M 0 ${y1} C 50 ${y1}, 50 ${y2}, 100 ${y2}`,
        hot,
      });
    }
  });

  const cardClass = (kind: string, id: string, isHot: boolean, extra?: string) => {
    const base = extra ? `vpc-map-node ${extra}` : "vpc-map-node";
    if (!highlight.active) return base;
    if (isHot || (hovered?.kind === kind && hovered?.id === id)) return `${base} hot`;
    return `${base} dim`;
  };

  return (
    <div className="vpc-map-wrap" aria-label={`VPC resource map for ${vpc.id}`}>
      <div className="vpc-map-header">
        <div style={{ display: "flex", flexDirection: "column", gap: 2 }}>
          <Box variant="strong">Resource map</Box>
          <Box variant="small" color="text-body-secondary">
            Hover any node to trace routing paths; click a resource to navigate.
          </Box>
        </div>
        <Box variant="small" color="text-body-secondary">
          {vpcSubnets.length} subnets · {vpcRtbs.length} route tables · {connections.length} network connections
        </Box>
      </div>

      <div className="vpc-map-grid">
        {/* Column 1: VPC */}
        <div className="vpc-map-col">
          <div className="vpc-map-col-title">VPC</div>
          <button
            type="button"
            className={cardClass("vpc", vpc.id, highlight.active && hovered?.kind === "vpc")}
            onMouseEnter={() => setHovered({ kind: "vpc", id: vpc.id })}
            onMouseLeave={() => setHovered(null)}
            onFocus={() => setHovered({ kind: "vpc", id: vpc.id })}
            onBlur={() => setHovered(null)}
            onClick={() => onNavigate?.("vpcs", vpc.id)}
          >
            <ResourceIcon type="vpc" size={18} />
            <div className="vpc-map-node-body">
              <div className="vpc-map-node-title">{vpc.tags?.Name || vpc.id}</div>
              <div className="vpc-map-node-sub aws-mono">{vpc.id}</div>
              <div className="vpc-map-node-sub aws-mono">{vpc.cidr_block}</div>
            </div>
          </button>
        </div>

        {/* SVG Connectors: VPC -> Subnets */}
        <div className="vpc-map-connectors" aria-hidden="true">
          <svg viewBox="0 0 100 100" preserveAspectRatio="none">
            {vpcToSubEdges.map((e, i) => (
              <path
                key={i}
                d={e.d}
                className={e.hot ? "vpc-map-edge vpc-map-edge-solid hot" : highlight.active ? "vpc-map-edge vpc-map-edge-solid dim" : "vpc-map-edge vpc-map-edge-solid"}
                vectorEffect="non-scaling-stroke"
              />
            ))}
          </svg>
        </div>

        {/* Column 2: Subnets grouped by AZ */}
        <div className="vpc-map-col">
          <div className="vpc-map-col-title">Subnets ({vpcSubnets.length})</div>
          {subnetsByAz.length === 0 ? (
            <div className="vpc-map-empty">No subnets</div>
          ) : (
            subnetsByAz.map(([az, list]) => (
              <div key={az} className="vpc-map-az-group">
                <div className="vpc-map-az-label aws-mono">{az}</div>
                {list.map((s) => {
                  const pub = isSubnetPublic(s.id);
                  return (
                    <button
                      key={s.id}
                      type="button"
                      className={cardClass(
                        "subnet",
                        s.id,
                        highlight.subSet.has(s.id),
                        pub ? "vpc-map-subnet-public" : "vpc-map-subnet-private",
                      )}
                      onMouseEnter={() => setHovered({ kind: "subnet", id: s.id })}
                      onMouseLeave={() => setHovered(null)}
                      onFocus={() => setHovered({ kind: "subnet", id: s.id })}
                      onBlur={() => setHovered(null)}
                      onClick={() => onNavigate?.("subnets", s.id)}
                    >
                      <ResourceIcon type="subnet" size={16} />
                      <div className="vpc-map-node-body">
                        <div className="vpc-map-node-title">
                          {s.tags?.Name || s.id}{" "}
                          <Badge color={pub ? "green" : "blue"}>{pub ? "Public" : "Private"}</Badge>
                        </div>
                        <div className="vpc-map-node-sub aws-mono">{s.cidr_block}</div>
                      </div>
                    </button>
                  );
                })}
              </div>
            ))
          )}
        </div>

        {/* SVG Connectors: Subnets -> Route Tables */}
        <div className="vpc-map-connectors" aria-hidden="true">
          <svg viewBox="0 0 100 100" preserveAspectRatio="none">
            {subToRtbEdges.map((e, i) => (
              <path
                key={i}
                d={e.d}
                className={e.hot ? "vpc-map-edge vpc-map-edge-solid hot" : highlight.active ? "vpc-map-edge vpc-map-edge-solid dim" : "vpc-map-edge vpc-map-edge-solid"}
                vectorEffect="non-scaling-stroke"
              />
            ))}
          </svg>
        </div>

        {/* Column 3: Route Tables */}
        <div className="vpc-map-col">
          <div className="vpc-map-col-title">Route tables ({vpcRtbs.length})</div>
          {vpcRtbs.length === 0 ? (
            <div className="vpc-map-empty">No route tables</div>
          ) : (
            vpcRtbs.map((rt) => (
              <button
                key={rt.id}
                type="button"
                className={cardClass("rtb", rt.id, highlight.rtbSet.has(rt.id))}
                onMouseEnter={() => setHovered({ kind: "rtb", id: rt.id })}
                onMouseLeave={() => setHovered(null)}
                onFocus={() => setHovered({ kind: "rtb", id: rt.id })}
                onBlur={() => setHovered(null)}
                onClick={() => onNavigate?.("route-tables", rt.id)}
              >
                <ResourceIcon type="route-table" size={16} />
                <div className="vpc-map-node-body">
                  <div className="vpc-map-node-title">
                    {rt.tags?.Name || rt.id} {rt.is_main && <Badge color="grey">Main</Badge>}
                  </div>
                  <div className="vpc-map-node-sub aws-mono" style={{ whiteSpace: "nowrap" }}>
                    {rt.routes?.length || 0} routes · {rt.subnet_ids?.length || 0} assoc
                  </div>
                </div>
              </button>
            ))
          )}
        </div>

        {/* SVG Connectors: Route Tables -> Network Connections */}
        <div className="vpc-map-connectors" aria-hidden="true">
          <svg viewBox="0 0 100 100" preserveAspectRatio="none">
            {rtbToConnEdges.map((e, i) => (
              <path
                key={i}
                d={e.d}
                strokeDasharray="5 4"
                className={e.hot ? "vpc-map-edge vpc-map-edge-dotted hot" : highlight.active ? "vpc-map-edge vpc-map-edge-dotted dim" : "vpc-map-edge vpc-map-edge-dotted"}
                vectorEffect="non-scaling-stroke"
              />
            ))}
          </svg>
        </div>

        {/* Column 4: Network Connections */}
        <div className="vpc-map-col">
          <div className="vpc-map-col-title">Network connections ({connections.length})</div>
          {connections.length === 0 ? (
            <div className="vpc-map-empty">No gateways or endpoints</div>
          ) : (
            connections.map((c) => (
              <button
                key={c.id}
                type="button"
                className={cardClass(c.kind, c.id, highlight.connSet.has(c.id))}
                onMouseEnter={() => setHovered({ kind: c.kind, id: c.id })}
                onMouseLeave={() => setHovered(null)}
                onFocus={() => setHovered({ kind: c.kind, id: c.id })}
                onBlur={() => setHovered(null)}
                onClick={() => onNavigate?.(c.view, c.id)}
              >
                <ResourceIcon type={c.kind} size={16} />
                <div className="vpc-map-node-body">
                  <div className="vpc-map-node-title aws-mono">{c.label}</div>
                  <div className="vpc-map-node-sub">{c.subtext}</div>
                </div>
              </button>
            ))
          )}
        </div>
      </div>

      <div className="vpc-map-legend" aria-label="Resource map legend">
        <span className="vpc-map-legend-item">
          <span className="vpc-map-legend-swatch vpc-map-legend-swatch-public" aria-hidden="true" />
          Public subnet (route to IGW)
        </span>
        <span className="vpc-map-legend-item">
          <span className="vpc-map-legend-swatch vpc-map-legend-swatch-private" aria-hidden="true" />
          Private subnet
        </span>
        <span className="vpc-map-legend-item">
          <span className="vpc-map-legend-line" aria-hidden="true" />
          Association
        </span>
        <span className="vpc-map-legend-item">
          <span className="vpc-map-legend-line vpc-map-legend-line-dotted" aria-hidden="true" />
          Traffic route
        </span>
      </div>
    </div>
  );
}
