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
	for _, okSvc := range []string{
		"com.amazonaws.us-east-1.s3",
		"com.amazonaws.us-east-1.dynamodb",
		"com.amazonaws.us-east-1.kinesis-streams",
		"com.amazonaws.us-east-1.ssmmessages",
		"com.amazonaws.us-east-1.ecr.api",
		"com.amazonaws.us-east-1.ecr.dkr",
	} {
		if err := ValidateVPCEServiceName(okSvc); err != nil {
			t.Errorf("expected valid VPCE service %q, got %v", okSvc, err)
		}
	}
	for _, badSvc := range []string{
		"com.amazonaws.us-east-1..s3",
		"com.amazonaws.us-east-1.s3.",
		"com.amazonaws.us-east-1.s3;id",
	} {
		if err := ValidateVPCEServiceName(badSvc); err == nil {
			t.Errorf("expected invalid VPCE service %q rejected", badSvc)
		}
	}
}
