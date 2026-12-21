package extraservices

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindIdPool       = "cognito_idpool"
	kindAppConfigSes = "appconfigdata_session"
	kindAnalyzer     = "accessanalyzer"
	kindVPNGW        = "vpn_gw"
	kindCGW          = "customer_gw"
	kindVPNConn      = "vpn_conn"
	kindNFWFirewall  = "nfw_firewall"
	kindNFWPolicy    = "nfw_policy"
	kindACMPCA       = "acmpca_ca"
	kindACMPCACert   = "acmpca_cert"
	kindDMSInst      = "dms_instance"
	kindDMSEndpoint  = "dms_endpoint"
	kindDMSTask      = "dms_task"
)

type Service struct {
	store *Store
}

func NewService(store *Store) *Service { return &Service{store: store} }

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.store == nil {
		return false
	}
	switch p.Service {
	case "cognito-identity":
		return s.handleCognitoIdentity(w, r, p, caller)
	case "appconfigdata":
		return s.handleAppConfigData(w, r, p, caller)
	case "accessanalyzer":
		return s.handleAccessAnalyzer(w, r, p, caller)
	case "network-firewall":
		return s.handleNetworkFirewall(w, r, p, caller)
	case "acm-pca":
		return s.handleACMPCA(w, r, p, caller)
	case "dms":
		return s.handleDMS(w, r, p, caller)
	}
	return false
}

func (s *Service) handleCognitoIdentity(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, c *sts.CallerIdentity) bool {
	ctx, sid, acct, reg := r.Context(), c.SessionID, c.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	switch p.Operation {
	case "CreateIdentityPool":
		var req map[string]any
		_ = json.Unmarshal(p.RawBody, &req)
		id := reg + ":" + randHex(8)
		req["IdentityPoolId"] = id
		_ = s.store.Put(ctx, sid, acct, reg, kindIdPool, id, req)
		writeJSON11(w, http.StatusOK, req)
		return true
	case "DescribeIdentityPool":
		var req struct{ IdentityPoolId string }
		_ = json.Unmarshal(p.RawBody, &req)
		var out map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindIdPool, req.IdentityPoolId, &out); !ok {
			writeErr(w, http.StatusBadRequest, "ResourceNotFoundException", "Identity pool not found")
			return true
		}
		writeJSON11(w, http.StatusOK, out)
		return true
	case "ListIdentityPools":
		list, _ := ListTyped[map[string]any](ctx, s.store, sid, acct, reg, kindIdPool)
		writeJSON11(w, http.StatusOK, map[string]any{"IdentityPools": list})
		return true
	case "DeleteIdentityPool":
		var req struct{ IdentityPoolId string }
		_ = json.Unmarshal(p.RawBody, &req)
		_ = s.store.Delete(ctx, sid, acct, reg, kindIdPool, req.IdentityPoolId)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true
	case "GetId":
		writeJSON11(w, http.StatusOK, map[string]any{"IdentityId": reg + ":" + randHex(8)})
		return true
	case "GetCredentialsForIdentity":
		writeJSON11(w, http.StatusOK, map[string]any{
			"Credentials": map[string]any{
				"AccessKeyId":  "ASIA" + randHex(8),
				"SecretKey":    randHex(20),
				"SessionToken": "cog-" + randHex(12),
				"Expiration":   float64(time.Now().UTC().Add(time.Hour).Unix()),
			},
		})
		return true
	case "SetIdentityPoolRoles":
		var req struct {
			IdentityPoolId string
			Roles          map[string]string
		}
		_ = json.Unmarshal(p.RawBody, &req)
		_ = s.store.Put(ctx, sid, acct, reg, kindIdPool+"_roles", req.IdentityPoolId, req.Roles)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true
	case "GetIdentityPoolRoles":
		var req struct{ IdentityPoolId string }
		_ = json.Unmarshal(p.RawBody, &req)
		roles := map[string]string{}
		_, _ = s.store.Get(ctx, sid, acct, reg, kindIdPool+"_roles", req.IdentityPoolId, &roles)
		writeJSON11(w, http.StatusOK, map[string]any{"IdentityPoolId": req.IdentityPoolId, "Roles": roles})
		return true
	}
	return false
}

func (s *Service) handleAppConfigData(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, c *sts.CallerIdentity) bool {
	ctx, sid, acct, reg := r.Context(), c.SessionID, c.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	switch p.Operation {
	case "StartConfigurationSession":
		tok := "acd-" + randHex(12)
		_ = s.store.Put(ctx, sid, acct, reg, kindAppConfigSes, tok, map[string]any{"token": tok})
		writeRESTJSON(w, http.StatusCreated, map[string]any{"InitialConfigurationToken": tok})
		return true
	case "GetLatestConfiguration":
		tok := r.URL.Query().Get("configuration_token")
		w.Header().Set("Next-Poll-Configuration-Token", tok)
		w.Header().Set("Next-Poll-Interval-In-Seconds", "60")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
		return true
	}
	return false
}

func (s *Service) handleAccessAnalyzer(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, c *sts.CallerIdentity) bool {
	ctx, sid, acct, reg := r.Context(), c.SessionID, c.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	switch p.Operation {
	case "CreateAnalyzer":
		var req struct {
			AnalyzerName string `json:"analyzerName"`
			Type         string `json:"type"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		arn := fmt.Sprintf("arn:aws:access-analyzer:%s:%s:analyzer/%s", reg, acct, req.AnalyzerName)
		a := map[string]any{"arn": arn, "name": req.AnalyzerName, "type": req.Type, "status": "ACTIVE", "createdAt": time.Now().UTC().Format(time.RFC3339)}
		_ = s.store.Put(ctx, sid, acct, reg, kindAnalyzer, req.AnalyzerName, a)
		writeRESTJSON(w, http.StatusOK, map[string]any{"arn": arn})
		return true
	case "ListAnalyzers":
		list, _ := ListTyped[map[string]any](ctx, s.store, sid, acct, reg, kindAnalyzer)
		writeRESTJSON(w, http.StatusOK, map[string]any{"analyzers": list})
		return true
	case "ValidatePolicy":
		var req struct {
			PolicyDocument string `json:"policyDocument"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		findings := []map[string]any{}
		if strings.Contains(req.PolicyDocument, `"Action":"*"`) || strings.Contains(req.PolicyDocument, `"Action": "*"`) {
			findings = append(findings, map[string]any{"findingType": "SECURITY_WARNING", "issueCode": "OVERLY_PERMISSIVE_ACTION", "findingDetails": "Policy grants wildcard Action *"})
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{"findings": findings})
		return true
	case "ListFindings":
		writeRESTJSON(w, http.StatusOK, map[string]any{"findings": []any{}})
		return true
	}
	return false
}

func (s *Service) handleNetworkFirewall(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, c *sts.CallerIdentity) bool {
	ctx, sid, acct, reg := r.Context(), c.SessionID, c.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	switch p.Operation {
	case "CreateFirewall":
		var req struct {
			FirewallName      string `json:"FirewallName"`
			VpcId             string `json:"VpcId"`
			FirewallPolicyArn string `json:"FirewallPolicyArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		arn := fmt.Sprintf("arn:aws:network-firewall:%s:%s:firewall/%s", reg, acct, req.FirewallName)
		fw := map[string]any{"FirewallName": req.FirewallName, "FirewallArn": arn, "VpcId": req.VpcId, "FirewallPolicyArn": req.FirewallPolicyArn}
		_ = s.store.Put(ctx, sid, acct, reg, kindNFWFirewall, req.FirewallName, fw)
		writeJSON11(w, http.StatusOK, map[string]any{"Firewall": fw, "FirewallStatus": map[string]any{"Status": "READY"}})
		return true
	case "ListFirewalls":
		list, _ := ListTyped[map[string]any](ctx, s.store, sid, acct, reg, kindNFWFirewall)
		writeJSON11(w, http.StatusOK, map[string]any{"Firewalls": list})
		return true
	case "DescribeFirewall":
		var req struct{ FirewallName string }
		_ = json.Unmarshal(p.RawBody, &req)
		var fw map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindNFWFirewall, req.FirewallName, &fw); !ok {
			writeErr(w, http.StatusBadRequest, "ResourceNotFoundException", "Firewall not found")
			return true
		}
		writeJSON11(w, http.StatusOK, map[string]any{"Firewall": fw, "FirewallStatus": map[string]any{"Status": "READY"}})
		return true
	case "DeleteFirewall":
		var req struct{ FirewallName string }
		_ = json.Unmarshal(p.RawBody, &req)
		_ = s.store.Delete(ctx, sid, acct, reg, kindNFWFirewall, req.FirewallName)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true
	case "CreateFirewallPolicy":
		var req struct{ FirewallPolicyName string }
		_ = json.Unmarshal(p.RawBody, &req)
		arn := fmt.Sprintf("arn:aws:network-firewall:%s:%s:firewall-policy/%s", reg, acct, req.FirewallPolicyName)
		rec := map[string]any{"FirewallPolicyName": req.FirewallPolicyName, "FirewallPolicyArn": arn}
		_ = s.store.Put(ctx, sid, acct, reg, kindNFWPolicy, req.FirewallPolicyName, rec)
		writeJSON11(w, http.StatusOK, map[string]any{"FirewallPolicyResponse": rec})
		return true
	}
	return false
}

func (s *Service) handleACMPCA(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, c *sts.CallerIdentity) bool {
	ctx, sid, acct, reg := r.Context(), c.SessionID, c.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	switch p.Operation {
	case "CreateCertificateAuthority":
		var req struct {
			CertificateAuthorityType string `json:"CertificateAuthorityType"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		id := randHex(12)
		arn := fmt.Sprintf("arn:aws:acm-pca:%s:%s:certificate-authority/%s", reg, acct, id)
		// Generate real self-signed ECDSA P-256 CA certificate.
		key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		tmpl := &x509.Certificate{
			SerialNumber:          big.NewInt(1),
			Subject:               pkix.Name{CommonName: "AWS Arena Private CA " + id[:6]},
			NotBefore:             time.Now().Add(-time.Hour),
			NotAfter:              time.Now().Add(365 * 24 * time.Hour),
			IsCA:                  true,
			BasicConstraintsValid: true,
			KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		}
		der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
		rec := map[string]any{"Arn": arn, "Type": req.CertificateAuthorityType, "Status": "ACTIVE", "_caPem": caPEM}
		_ = s.store.Put(ctx, sid, acct, reg, kindACMPCA, arn, rec)
		writeJSON11(w, http.StatusOK, map[string]any{"CertificateAuthorityArn": arn})
		return true
	case "ListCertificateAuthorities":
		list, _ := ListTyped[map[string]any](ctx, s.store, sid, acct, reg, kindACMPCA)
		writeJSON11(w, http.StatusOK, map[string]any{"CertificateAuthorities": list})
		return true
	case "DescribeCertificateAuthority":
		var req struct{ CertificateAuthorityArn string }
		_ = json.Unmarshal(p.RawBody, &req)
		var rec map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindACMPCA, req.CertificateAuthorityArn, &rec); !ok {
			writeErr(w, http.StatusBadRequest, "ResourceNotFoundException", "CA not found")
			return true
		}
		writeJSON11(w, http.StatusOK, map[string]any{"CertificateAuthority": rec})
		return true
	case "IssueCertificate":
		var req struct{ CertificateAuthorityArn string }
		_ = json.Unmarshal(p.RawBody, &req)
		var ca map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindACMPCA, req.CertificateAuthorityArn, &ca); !ok {
			writeErr(w, http.StatusBadRequest, "ResourceNotFoundException", "CA not found")
			return true
		}
		certARN := req.CertificateAuthorityArn + "/certificate/" + randHex(12)
		_ = s.store.Put(ctx, sid, acct, reg, kindACMPCACert, certARN, map[string]any{"Certificate": ca["_caPem"], "CertificateChain": ca["_caPem"]})
		writeJSON11(w, http.StatusOK, map[string]any{"CertificateArn": certARN})
		return true
	case "GetCertificate":
		var req struct{ CertificateArn string }
		_ = json.Unmarshal(p.RawBody, &req)
		var cert map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindACMPCACert, req.CertificateArn, &cert); !ok {
			writeErr(w, http.StatusBadRequest, "ResourceNotFoundException", "Cert not found")
			return true
		}
		writeJSON11(w, http.StatusOK, cert)
		return true
	case "DeleteCertificateAuthority":
		var req struct{ CertificateAuthorityArn string }
		_ = json.Unmarshal(p.RawBody, &req)
		_ = s.store.Delete(ctx, sid, acct, reg, kindACMPCA, req.CertificateAuthorityArn)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true
	}
	return false
}

func (s *Service) handleDMS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, c *sts.CallerIdentity) bool {
	ctx, sid, acct, reg := r.Context(), c.SessionID, c.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	switch p.Operation {
	case "CreateReplicationInstance":
		var req struct{ ReplicationInstanceIdentifier string }
		_ = json.Unmarshal(p.RawBody, &req)
		arn := fmt.Sprintf("arn:aws:dms:%s:%s:rep:%s", reg, acct, req.ReplicationInstanceIdentifier)
		ri := map[string]any{"ReplicationInstanceIdentifier": req.ReplicationInstanceIdentifier, "ReplicationInstanceArn": arn, "ReplicationInstanceStatus": "available"}
		_ = s.store.Put(ctx, sid, acct, reg, kindDMSInst, arn, ri)
		writeJSON11(w, http.StatusOK, map[string]any{"ReplicationInstance": ri})
		return true
	case "DescribeReplicationInstances":
		list, _ := ListTyped[map[string]any](ctx, s.store, sid, acct, reg, kindDMSInst)
		writeJSON11(w, http.StatusOK, map[string]any{"ReplicationInstances": list})
		return true
	case "CreateEndpoint":
		var req map[string]any
		_ = json.Unmarshal(p.RawBody, &req)
		id, _ := req["EndpointIdentifier"].(string)
		arn := fmt.Sprintf("arn:aws:dms:%s:%s:endpoint:%s", reg, acct, id)
		req["EndpointArn"] = arn
		req["Status"] = "active"
		_ = s.store.Put(ctx, sid, acct, reg, kindDMSEndpoint, arn, req)
		writeJSON11(w, http.StatusOK, map[string]any{"Endpoint": req})
		return true
	case "DescribeEndpoints":
		list, _ := ListTyped[map[string]any](ctx, s.store, sid, acct, reg, kindDMSEndpoint)
		writeJSON11(w, http.StatusOK, map[string]any{"Endpoints": list})
		return true
	case "CreateReplicationTask":
		var req map[string]any
		_ = json.Unmarshal(p.RawBody, &req)
		id, _ := req["ReplicationTaskIdentifier"].(string)
		arn := fmt.Sprintf("arn:aws:dms:%s:%s:task:%s", reg, acct, id)
		req["ReplicationTaskArn"] = arn
		req["Status"] = "ready"
		_ = s.store.Put(ctx, sid, acct, reg, kindDMSTask, arn, req)
		writeJSON11(w, http.StatusOK, map[string]any{"ReplicationTask": req})
		return true
	case "StartReplicationTask":
		var req struct{ ReplicationTaskArn string }
		_ = json.Unmarshal(p.RawBody, &req)
		var task map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindDMSTask, req.ReplicationTaskArn, &task); ok {
			task["Status"] = "running"
			_ = s.store.Put(ctx, sid, acct, reg, kindDMSTask, req.ReplicationTaskArn, task)
		}
		writeJSON11(w, http.StatusOK, map[string]any{"ReplicationTask": task})
		return true
	case "DescribeReplicationTasks":
		list, _ := ListTyped[map[string]any](ctx, s.store, sid, acct, reg, kindDMSTask)
		writeJSON11(w, http.StatusOK, map[string]any{"ReplicationTasks": list})
		return true
	case "DeleteReplicationTask":
		var req struct{ ReplicationTaskArn string }
		_ = json.Unmarshal(p.RawBody, &req)
		_ = s.store.Delete(ctx, sid, acct, reg, kindDMSTask, req.ReplicationTaskArn)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true
	}
	return false
}

// EvaluateRCP checks whether a Resource Control Policy JSON denies an action on a resource.
func EvaluateRCP(rcpJSON, action string) bool {
	if strings.TrimSpace(rcpJSON) == "" {
		return true
	}
	var doc struct {
		Statement []struct {
			Effect string `json:"Effect"`
			Action any    `json:"Action"`
		} `json:"Statement"`
	}
	if json.Unmarshal([]byte(rcpJSON), &doc) != nil {
		return true
	}
	for _, st := range doc.Statement {
		if !strings.EqualFold(st.Effect, "Deny") {
			continue
		}
		switch v := st.Action.(type) {
		case string:
			if v == "*" || strings.EqualFold(v, action) {
				return false
			}
		case []any:
			for _, item := range v {
				if s, ok := item.(string); ok && (s == "*" || strings.EqualFold(s, action)) {
					return false
				}
			}
		}
	}
	return true
}
