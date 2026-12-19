package ec2cp

import "testing"

func TestCIDROverlapDetection(t *testing.T) {
	if !Overlaps("172.17.0.0/16", "172.17.1.0/24") {
		t.Fatalf("expected overlap")
	}
	if !Overlaps("10.0.0.0/16", "10.0.0.0/16") {
		t.Fatalf("expected identical CIDR overlap")
	}
	if Overlaps("10.0.0.0/16", "10.1.0.0/16") {
		t.Fatalf("expected disjoint CIDRs")
	}
	ip, err := AllocateNextIP("10.0.1.0/24", map[string]bool{"10.0.1.10": true})
	if err != nil || ip != "10.0.1.11" {
		t.Fatalf("expected 10.0.1.11, got %q err=%v", ip, err)
	}
}
