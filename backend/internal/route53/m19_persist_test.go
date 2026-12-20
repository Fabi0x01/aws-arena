package route53

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

func TestM19ACMOverlayPersistsAcrossReload(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "r53_m19.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	ec2Store := ec2cp.NewStore(d)
	sid := "s-r53-m19"
	acct := "111111111111"
	certARN := "arn:aws:acm:us-east-1:111111111111:certificate/abc-123"

	s1 := NewService(ec2Store)
	s1.recordCertExpected(sid, acct, certARN, []validationCNAME{{Name: "_val.example.com.", Value: "_tok.acm.example."}})
	s1.recordCertDomains(sid, acct, certARN, []string{"app.example.com", "www.example.com"}, true)

	// Fresh Service instance must load overlay entries from ec2Store.
	s2 := NewService(ec2Store)
	domains := s2.IssuedCertDomains(sid)
	if len(domains) != 2 {
		t.Fatalf("expected 2 issued cert domains after reload, got %v", domains)
	}
	s3 := NewService(ec2Store)
	if err := s3.LoadSession(ctx, sid); err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if len(s3.certExpected[sid+"|"+acct+"|"+certARN]) != 1 {
		t.Fatalf("expected validation CNAME persisted and reloaded")
	}
}
