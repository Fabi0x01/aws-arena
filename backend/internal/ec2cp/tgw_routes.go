package ec2cp

import (
	"context"
	"sort"
)

// ResolveTGWRoutes computes the effective routes for a Transit Gateway route table:
// propagated VPC CIDRs overlaid with static routes (static wins, blackhole overrides).
func ResolveTGWRoutes(ctx context.Context, store *Store, sessionID string, rt TransitGatewayRouteTable) []TransitGatewayRoute {
	byCIDR := make(map[string]TransitGatewayRoute)
	if store != nil {
		for _, aid := range rt.PropagatedAttachmentIDs {
			var att TransitGatewayVpcAttachment
			if ok, _ := store.Get(ctx, sessionID, "tgw_attach", aid, &att); !ok || att.State != "available" {
				continue
			}
			var v VPC
			if ok, _ := store.Get(ctx, sessionID, "vpc", att.VpcID, &v); !ok || v.CidrBlock == "" {
				continue
			}
			byCIDR[v.CidrBlock] = TransitGatewayRoute{
				DestinationCidrBlock: v.CidrBlock,
				AttachmentID:         att.ID,
				Type:                 "propagated",
				State:                "active",
			}
		}
	}
	for _, sr := range rt.StaticRoutes {
		byCIDR[sr.DestinationCidrBlock] = sr
	}
	out := make([]TransitGatewayRoute, 0, len(byCIDR))
	for _, r := range byCIDR {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DestinationCidrBlock < out[j].DestinationCidrBlock })
	return out
}
