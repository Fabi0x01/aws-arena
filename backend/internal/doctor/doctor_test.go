package doctor

import (
	"context"
	"testing"
)

func TestDoctorVerifyEmulatorReportsFailures(t *testing.T) {
	rep := RunChecks(context.Background(), []Check{
		{Name: "s3:CreateBucket", Fn: func(context.Context) error { return nil }},
		{Name: "kms:Encrypt", Fn: func(context.Context) error { return errStatus(501, "NotImplemented") }},
	})
	if rep.AllPassed {
		t.Fatalf("expected AllPassed=false when kms:Encrypt returns 501")
	}
	if len(rep.Results) != 2 || rep.Results[0].Status != "PASS" || rep.Results[1].Status != "FAIL" {
		t.Fatalf("unexpected report: %+v", rep)
	}
}
