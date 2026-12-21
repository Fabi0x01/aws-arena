package iam

import (
	"encoding/base64"
	"encoding/xml"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

func TestIAMCredentialReportAndPasswordPolicy(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "iam-b11.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	st := NewStore(d)
	ev := NewEvaluator(st)
	svc := NewService(st, ev)
	sid, acct := "s-b11", "111111111111"
	prin := "arn:aws:iam::111111111111:role/ArenaAdmin"

	// Report does not exist yet -> 410 ReportNotPresent.
	if r := callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"GetCredentialReport"}}); r.Code != http.StatusGone {
		t.Fatalf("expected 410 ReportNotPresent, got %d %s", r.Code, r.Body.String())
	}
	_ = callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"CreateUser"}, "UserName": {"alice"}})
	_ = callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"CreateAccessKey"}, "UserName": {"alice"}})

	gen := callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"GenerateCredentialReport"}})
	if gen.Code != http.StatusOK || !strings.Contains(gen.Body.String(), "COMPLETE") {
		t.Fatalf("GenerateCredentialReport failed: %d %s", gen.Code, gen.Body.String())
	}
	getRep := callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"GetCredentialReport"}})
	if getRep.Code != http.StatusOK {
		t.Fatalf("GetCredentialReport failed: %d %s", getRep.Code, getRep.Body.String())
	}
	var repXML struct {
		Result struct {
			Content string `xml:"Content"`
		} `xml:"GetCredentialReportResult"`
	}
	if err := xml.Unmarshal(getRep.Body.Bytes(), &repXML); err != nil {
		t.Fatalf("unmarshal report: %v", err)
	}
	rawCSV, err := base64.StdEncoding.DecodeString(repXML.Result.Content)
	if err != nil {
		t.Fatalf("decode csv: %v", err)
	}
	if !strings.Contains(string(rawCSV), "<root_account>") || !strings.Contains(string(rawCSV), "alice") || !strings.Contains(string(rawCSV), "true") {
		t.Fatalf("unexpected credential report CSV:\n%s", string(rawCSV))
	}

	// Password policy absent -> 404 NoSuchEntity.
	if r := callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"GetAccountPasswordPolicy"}}); r.Code != http.StatusNotFound {
		t.Fatalf("expected 404 NoSuchEntity, got %d %s", r.Code, r.Body.String())
	}
	upd := callIAM(t, svc, sid, acct, prin, url.Values{
		"Action":                     {"UpdateAccountPasswordPolicy"},
		"MinimumPasswordLength":      {"14"},
		"RequireSymbols":             {"true"},
		"RequireNumbers":             {"true"},
		"RequireUppercaseCharacters": {"true"},
		"MaxPasswordAge":             {"90"},
	})
	if upd.Code != http.StatusOK {
		t.Fatalf("UpdateAccountPasswordPolicy failed: %d %s", upd.Code, upd.Body.String())
	}
	gotPol := callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"GetAccountPasswordPolicy"}})
	if gotPol.Code != http.StatusOK || !strings.Contains(gotPol.Body.String(), "<MinimumPasswordLength>14</MinimumPasswordLength>") || !strings.Contains(gotPol.Body.String(), "<MaxPasswordAge>90</MaxPasswordAge>") {
		t.Fatalf("GetAccountPasswordPolicy mismatch: %d %s", gotPol.Code, gotPol.Body.String())
	}
	delPol := callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"DeleteAccountPasswordPolicy"}})
	if delPol.Code != http.StatusOK {
		t.Fatalf("DeleteAccountPasswordPolicy failed: %d %s", delPol.Code, delPol.Body.String())
	}
	if r := callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"GetAccountPasswordPolicy"}}); r.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after delete, got %d", r.Code)
	}
}
