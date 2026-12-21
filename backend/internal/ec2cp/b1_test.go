package ec2cp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestEC2CPB1CopySnapshotHookAndDefaultNACLAutoAssoc(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	store := NewStore(d)
	svc := NewService(store, nil, nil, nil)

	var copiedSrc, copiedDst string
	svc.SetSnapshotCopyHook(func(_ context.Context, _ string, srcSnapID, dstSnapID string) error {
		copiedSrc, copiedDst = srcSnapID, dstSnapID
		return nil
	})

	sid, acct, reg := "sess-ec2-b1", "111111111111", "us-east-1"
	call := func(params url.Values) (int, string) {
		body := params.Encode()
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Arena-Session", sid)
		rec := httptest.NewRecorder()
		parsed := &gateway.ParsedRequest{Service: "ec2", Operation: params.Get("Action"), Region: reg, RawBody: []byte(body)}
		svc.HandleAWS(rec, req, parsed, &sts.CallerIdentity{SessionID: sid, AccountID: acct, PrincipalARN: "arn:aws:iam::" + acct + ":root"})
		return rec.Code, rec.Body.String()
	}

	// Create VPC + Subnet -> subnet must be auto-associated with default NACL.
	code, body := call(url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.10.0.0/16"}})
	if code != 200 {
		t.Fatalf("CreateVpc: %d %s", code, body)
	}
	vpcID := xmlTag(body, "vpcId")
	code, body = call(url.Values{"Action": {"CreateSubnet"}, "VpcId": {vpcID}, "CidrBlock": {"10.10.1.0/24"}})
	if code != 200 {
		t.Fatalf("CreateSubnet: %d %s", code, body)
	}
	subID := xmlTag(body, "subnetId")

	acls, _ := ListTypedByAccount[NetworkAcl](ctx, store, sid, acct, "nacl")
	foundAssoc := false
	for _, a := range acls {
		if a.VpcID == vpcID && a.IsDefault && slices.Contains(a.SubnetIDs, subID) {
			foundAssoc = true
		}
	}
	if !foundAssoc {
		t.Fatalf("expected new subnet %s to be auto-associated with default NACL, got %+v", subID, acls)
	}

	// DeleteSubnet removes it from default NACL.
	code, body = call(url.Values{"Action": {"DeleteSubnet"}, "SubnetId": {subID}})
	if code != 200 {
		t.Fatalf("DeleteSubnet: %d %s", code, body)
	}
	acls, _ = ListTypedByAccount[NetworkAcl](ctx, store, sid, acct, "nacl")
	for _, a := range acls {
		if slices.Contains(a.SubnetIDs, subID) {
			t.Fatalf("expected deleted subnet %s removed from NACL %s", subID, a.ID)
		}
	}

	// CopySnapshot must invoke snapshotCopyHook.
	_ = store.Put(ctx, sid, acct, reg, "snapshot", "snap-src", Snapshot{
		ID: "snap-src", VolumeID: "vol-1", AccountID: acct, Region: reg, SizeGB: 10, State: "completed",
	})
	code, body = call(url.Values{"Action": {"CopySnapshot"}, "SourceSnapshotId": {"snap-src"}, "SourceRegion": {reg}})
	if code != 200 {
		t.Fatalf("CopySnapshot: %d %s", code, body)
	}
	dstSnap := xmlTag(body, "snapshotId")
	if copiedSrc != "snap-src" || copiedDst != dstSnap {
		t.Fatalf("expected copy hook called with (snap-src, %s), got (%s, %s)", dstSnap, copiedSrc, copiedDst)
	}
}

func xmlTag(xmlStr, tag string) string {
	o, c := "<"+tag+">", "</"+tag+">"
	i := strings.Index(xmlStr, o)
	if i < 0 {
		return ""
	}
	r := xmlStr[i+len(o):]
	j := strings.Index(r, c)
	if j < 0 {
		return ""
	}
	return r[:j]
}
