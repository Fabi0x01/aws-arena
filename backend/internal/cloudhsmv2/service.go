package cloudhsmv2

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindCluster = "hsm_cluster"
	kindBackup  = "hsm_backup"
)

type Hsm struct {
	AvailabilityZone string `json:"AvailabilityZone"`
	ClusterId        string `json:"ClusterId"`
	EniId            string `json:"EniId"`
	EniIp            string `json:"EniIp"`
	HsmId            string `json:"HsmId"`
	State            string `json:"State"`
	StateMessage     string `json:"StateMessage,omitempty"`
	SubnetId         string `json:"SubnetId"`
	ContainerID      string `json:"_containerId,omitempty"`
}

type Certificates struct {
	ClusterCsr                      string `json:"ClusterCsr,omitempty"`
	HsmCertificate                  string `json:"HsmCertificate,omitempty"`
	AwsHardwareCertificate          string `json:"AwsHardwareCertificate,omitempty"`
	ManufacturerHardwareCertificate string `json:"ManufacturerHardwareCertificate,omitempty"`
	ClusterCertificate              string `json:"ClusterCertificate,omitempty"`
}

type Cluster struct {
	BackupPolicy          string            `json:"BackupPolicy"`
	BackupRetentionPolicy map[string]any    `json:"BackupRetentionPolicy,omitempty"`
	Certificates          Certificates      `json:"Certificates"`
	ClusterId             string            `json:"ClusterId"`
	CreateTimestamp       float64           `json:"CreateTimestamp"`
	HsmType               string            `json:"HsmType"`
	Hsms                  []Hsm             `json:"Hsms"`
	SecurityGroup         string            `json:"SecurityGroup"`
	SourceBackupId        string            `json:"SourceBackupId,omitempty"`
	State                 string            `json:"State"`
	StateMessage          string            `json:"StateMessage,omitempty"`
	SubnetMapping         map[string]string `json:"SubnetMapping"`
	VpcId                 string            `json:"VpcId"`
	TagList               []Tag             `json:"TagList,omitempty"`
}

type Backup struct {
	BackupId        string  `json:"BackupId"`
	BackupState     string  `json:"BackupState"`
	ClusterId       string  `json:"ClusterId"`
	CreateTimestamp float64 `json:"CreateTimestamp"`
	HsmType         string  `json:"HsmType"`
	NeverExpires    bool    `json:"NeverExpires"`
	TagList         []Tag   `json:"TagList,omitempty"`
}

type Tag struct {
	Key   string `json:"Key"`
	Value string `json:"Value"`
}

type fakeClientMarker interface {
	IsFakeClient() bool
}

func isFakeDocker(d dockerctl.Client) bool {
	if d == nil {
		return false
	}
	fc, ok := d.(fakeClientMarker)
	return ok && fc.IsFakeClient()
}

type Service struct {
	db       *db.Store
	ec2Store *ec2cp.Store
	docker   dockerctl.Client
}

func NewService(d *db.Store, ec2Store *ec2cp.Store) *Service {
	return &Service{db: d, ec2Store: ec2Store}
}

func (s *Service) SetDocker(d dockerctl.Client) {
	s.docker = d
}

// StopSession removes any optional SoftHSM2 containers belonging to sid.
func (s *Service) StopSession(ctx context.Context, sid string) {
	if s.docker == nil || s.db == nil {
		return
	}
	rows, err := s.db.ReadDB().QueryContext(ctx, `SELECT data_json FROM dataplane_resources WHERE session_id=? AND kind=?`, sid, kindCluster)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) != nil {
			continue
		}
		var c Cluster
		if json.Unmarshal([]byte(raw), &c) == nil {
			for _, h := range c.Hsms {
				if h.ContainerID != "" {
					_ = s.docker.StopRemoveContainer(ctx, h.ContainerID)
				}
			}
		}
	}
}

func (s *Service) put(ctx context.Context, sid, acct, reg, kind, id string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = s.db.DB().ExecContext(ctx, `
		INSERT INTO dataplane_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, account_id, region, kind, id) DO UPDATE SET data_json=excluded.data_json, updated_at=excluded.updated_at`,
		sid, acct, reg, kind, id, string(raw), time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func (s *Service) get(ctx context.Context, sid, acct, reg, kind, id string, out any) bool {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx, `
		SELECT data_json FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id).Scan(&raw)
	if err != nil || errors.Is(err, sql.ErrNoRows) {
		return false
	}
	return json.Unmarshal([]byte(raw), out) == nil
}

func (s *Service) del(ctx context.Context, sid, acct, reg, kind, id string) {
	_, _ = s.db.DB().ExecContext(ctx, `
		DELETE FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id)
}

func listTyped[T any](ctx context.Context, s *Service, sid, acct, reg, kind string) []T {
	rows, err := s.db.ReadDB().QueryContext(ctx, `
		SELECT data_json FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? ORDER BY id`,
		sid, acct, reg, kind)
	if err != nil {
		return []T{}
	}
	defer rows.Close()
	out := make([]T, 0)
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			var v T
			if json.Unmarshal([]byte(raw), &v) == nil {
				out = append(out, v)
			}
		}
	}
	return out
}

func generateClusterCSR(clusterID string) (string, error) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", err
	}
	tmpl := &x509.CertificateRequest{
		Subject: pkix.Name{
			CommonName:   clusterID,
			Organization: []string{"AWS CloudHSM"},
		},
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, tmpl, priv)
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER})), nil
}

func parsePEMCert(pemStr string) (*x509.Certificate, error) {
	block, _ := pem.Decode([]byte(strings.TrimSpace(pemStr)))
	if block == nil {
		return nil, errors.New("invalid PEM certificate block")
	}
	return x509.ParseCertificate(block.Bytes)
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.db == nil {
		return false
	}
	ctx, sid, acct, reg := r.Context(), caller.SessionID, caller.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	now := float64(time.Now().UTC().Unix())

	switch p.Operation {
	case "CreateCluster":
		var req struct {
			HsmType               string         `json:"HsmType"`
			SubnetIds             []string       `json:"SubnetIds"`
			SourceBackupId        string         `json:"SourceBackupId"`
			BackupRetentionPolicy map[string]any `json:"BackupRetentionPolicy"`
			TagList               []Tag          `json:"TagList"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.HsmType == "" {
			req.HsmType = "hsm2m.medium"
		}
		if len(req.SubnetIds) == 0 {
			writeErr(w, 400, "CloudHsmInvalidRequestException", "At least one SubnetId is required")
			return true
		}
		vpcID := "vpc-default"
		subnetMap := map[string]string{}
		for i, snID := range req.SubnetIds {
			az := fmt.Sprintf("%s%c", reg, 'a'+rune(i%3))
			if s.ec2Store != nil {
				var sn ec2cp.Subnet
				ok, _ := s.ec2Store.Get(ctx, sid, "subnet", snID, &sn)
				if ok {
					if sn.VpcID != "" {
						vpcID = sn.VpcID
					}
					if sn.AvailabilityZone != "" {
						az = sn.AvailabilityZone
					}
				}
			}
			subnetMap[az] = snID
		}
		clusterID := "cluster-" + randID(6)
		csrPEM, err := generateClusterCSR(clusterID)
		if err != nil {
			writeErr(w, 500, "CloudHsmServiceException", "Failed to generate cluster CSR: "+err.Error())
			return true
		}
		state := "UNINITIALIZED"
		stateMsg := "Cluster is waiting to be initialized with a signed certificate."
		if req.SourceBackupId != "" {
			var bkp Backup
			if !s.get(ctx, sid, acct, reg, kindBackup, req.SourceBackupId, &bkp) {
				writeErr(w, 404, "CloudHsmResourceNotFoundException", "Source backup not found: "+req.SourceBackupId)
				return true
			}
			state = "ACTIVE"
			stateMsg = "Restored from backup " + req.SourceBackupId
		}
		c := Cluster{
			BackupPolicy:          "DEFAULT",
			BackupRetentionPolicy: req.BackupRetentionPolicy,
			Certificates:          Certificates{ClusterCsr: csrPEM},
			ClusterId:             clusterID,
			CreateTimestamp:       now,
			HsmType:               req.HsmType,
			Hsms:                  []Hsm{},
			SecurityGroup:         "sg-cloudhsm-" + clusterID[len(clusterID)-6:],
			SourceBackupId:        req.SourceBackupId,
			State:                 state,
			StateMessage:          stateMsg,
			SubnetMapping:         subnetMap,
			VpcId:                 vpcID,
			TagList:               req.TagList,
		}
		_ = s.put(ctx, sid, acct, reg, kindCluster, clusterID, c)
		writeJSON(w, 200, map[string]any{"Cluster": c})
		return true

	case "DescribeClusters":
		var req struct {
			Filters map[string][]string `json:"Filters"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all := listTyped[Cluster](ctx, s, sid, acct, reg, kindCluster)
		filterIDs := toSet(req.Filters["clusterIds"])
		out := make([]Cluster, 0, len(all))
		for _, c := range all {
			if len(filterIDs) > 0 && !filterIDs[c.ClusterId] {
				continue
			}
			out = append(out, c)
		}
		writeJSON(w, 200, map[string]any{"Clusters": out})
		return true

	case "CreateHsm":
		var req struct {
			ClusterId        string `json:"ClusterId"`
			AvailabilityZone string `json:"AvailabilityZone"`
			IpAddress        string `json:"IpAddress"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var c Cluster
		if !s.get(ctx, sid, acct, reg, kindCluster, req.ClusterId, &c) {
			writeErr(w, 404, "CloudHsmResourceNotFoundException", "Cluster not found: "+req.ClusterId)
			return true
		}
		snID := c.SubnetMapping[req.AvailabilityZone]
		if snID == "" {
			for az, id := range c.SubnetMapping {
				req.AvailabilityZone = az
				snID = id
				break
			}
		}
		ip := req.IpAddress
		if ip == "" {
			used := map[string]bool{}
			for _, h := range c.Hsms {
				used[h.EniIp] = true
			}
			if s.ec2Store != nil {
				for k, v := range s.ec2Store.UsedSubnetIPs(ctx, sid, snID) {
					used[k] = v
				}
				var sn ec2cp.Subnet
				if ok, _ := s.ec2Store.Get(ctx, sid, "subnet", snID, &sn); ok && sn.CidrBlock != "" {
					if alloc, err := ec2cp.AllocateNextIP(sn.CidrBlock, used); err == nil {
						ip = alloc
					}
				}
			}
			if ip == "" {
				ip = fmt.Sprintf("10.0.1.%d", 10+len(c.Hsms))
			}
		}
		hsm := Hsm{
			AvailabilityZone: req.AvailabilityZone,
			ClusterId:        c.ClusterId,
			EniId:            "eni-" + randID(6),
			EniIp:            ip,
			HsmId:            "hsm-" + randID(6),
			State:            "ACTIVE",
			SubnetId:         snID,
		}
		softHSMImg := strings.TrimSpace(os.Getenv("ARENA_SOFTHSM_IMAGE"))
		if softHSMImg == "" {
			softHSMImg = "aws-arena/softhsm2:local"
		}
		if s.docker != nil && !isFakeDocker(s.docker) && snID != "" && s.docker.ImageExists(ctx, softHSMImg) {
			if cid, runErr := s.docker.RunContainer(ctx, dockerctl.ContainerSpec{
				Name:    fmt.Sprintf("aws-arena-hsm-%s-%s", sid, hsm.HsmId),
				Image:   softHSMImg,
				Network: fmt.Sprintf("aws-arena-%s-%s", sid, snID),
				IP:      ip,
				Labels:  map[string]string{"aws-arena.session": sid, "aws-arena.role": "cloudhsm", "aws-arena.cluster": c.ClusterId},
			}); runErr == nil && cid != "" {
				hsm.ContainerID = cid
			}
		}
		c.Hsms = append(c.Hsms, hsm)
		_ = s.put(ctx, sid, acct, reg, kindCluster, c.ClusterId, c)
		writeJSON(w, 200, map[string]any{"Hsm": hsm})
		return true

	case "DeleteHsm":
		var req struct {
			ClusterId string `json:"ClusterId"`
			HsmId     string `json:"HsmId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var c Cluster
		if !s.get(ctx, sid, acct, reg, kindCluster, req.ClusterId, &c) {
			writeErr(w, 404, "CloudHsmResourceNotFoundException", "Cluster not found")
			return true
		}
		kept := make([]Hsm, 0, len(c.Hsms))
		for _, h := range c.Hsms {
			if h.HsmId != req.HsmId {
				kept = append(kept, h)
			} else if h.ContainerID != "" && s.docker != nil {
				_ = s.docker.StopRemoveContainer(ctx, h.ContainerID)
			}
		}
		c.Hsms = kept
		_ = s.put(ctx, sid, acct, reg, kindCluster, c.ClusterId, c)
		writeJSON(w, 200, map[string]any{"HsmId": req.HsmId})
		return true

	case "InitializeCluster":
		var req struct {
			ClusterId   string `json:"ClusterId"`
			SignedCert  string `json:"SignedCert"`
			TrustAnchor string `json:"TrustAnchor"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var c Cluster
		if !s.get(ctx, sid, acct, reg, kindCluster, req.ClusterId, &c) {
			writeErr(w, 404, "CloudHsmResourceNotFoundException", "Cluster not found")
			return true
		}
		signedCert, err := parsePEMCert(req.SignedCert)
		if err != nil {
			writeErr(w, 400, "CloudHsmInvalidRequestException", "Invalid SignedCert PEM: "+err.Error())
			return true
		}
		trustCert, err := parsePEMCert(req.TrustAnchor)
		if err != nil {
			writeErr(w, 400, "CloudHsmInvalidRequestException", "Invalid TrustAnchor PEM: "+err.Error())
			return true
		}
		nowT := time.Now().UTC()
		if nowT.Before(signedCert.NotBefore) || nowT.After(signedCert.NotAfter) {
			writeErr(w, 400, "CloudHsmInvalidRequestException", "SignedCert is expired or not yet valid")
			return true
		}
		if trustCert.IsCA {
			pool := x509.NewCertPool()
			pool.AddCert(trustCert)
			if _, vErr := signedCert.Verify(x509.VerifyOptions{
				Roots:     pool,
				KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
			}); vErr != nil {
				writeErr(w, 400, "CloudHsmInvalidRequestException", "SignedCert chain verification failed: "+vErr.Error())
				return true
			}
		} else if sigErr := signedCert.CheckSignatureFrom(trustCert); sigErr != nil {
			writeErr(w, 400, "CloudHsmInvalidRequestException", "SignedCert signature does not match TrustAnchor: "+sigErr.Error())
			return true
		}
		c.Certificates.ClusterCertificate = req.SignedCert
		c.Certificates.ManufacturerHardwareCertificate = req.TrustAnchor
		c.State = "ACTIVE"
		c.StateMessage = "Cluster initialized and active."
		_ = s.put(ctx, sid, acct, reg, kindCluster, c.ClusterId, c)

		bkpID := "backup-" + randID(6)
		_ = s.put(ctx, sid, acct, reg, kindBackup, bkpID, Backup{
			BackupId:        bkpID,
			BackupState:     "READY",
			ClusterId:       c.ClusterId,
			CreateTimestamp: now,
			HsmType:         c.HsmType,
		})
		writeJSON(w, 200, map[string]any{"State": c.State, "StateMessage": c.StateMessage})
		return true

	case "DeleteCluster":
		var req struct {
			ClusterId string `json:"ClusterId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var c Cluster
		if !s.get(ctx, sid, acct, reg, kindCluster, req.ClusterId, &c) {
			writeErr(w, 404, "CloudHsmResourceNotFoundException", "Cluster not found")
			return true
		}
		bkpID := "backup-" + randID(6)
		_ = s.put(ctx, sid, acct, reg, kindBackup, bkpID, Backup{
			BackupId:        bkpID,
			BackupState:     "READY",
			ClusterId:       c.ClusterId,
			CreateTimestamp: now,
			HsmType:         c.HsmType,
		})
		for _, h := range c.Hsms {
			if h.ContainerID != "" && s.docker != nil {
				_ = s.docker.StopRemoveContainer(ctx, h.ContainerID)
			}
		}
		c.State = "DELETED"
		s.del(ctx, sid, acct, reg, kindCluster, req.ClusterId)
		writeJSON(w, 200, map[string]any{"Cluster": c})
		return true

	case "DescribeBackups":
		var req struct {
			Filters map[string][]string `json:"Filters"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all := listTyped[Backup](ctx, s, sid, acct, reg, kindBackup)
		fIDs := toSet(req.Filters["backupIds"])
		cIDs := toSet(req.Filters["clusterIds"])
		out := make([]Backup, 0, len(all))
		for _, b := range all {
			if len(fIDs) > 0 && !fIDs[b.BackupId] {
				continue
			}
			if len(cIDs) > 0 && !cIDs[b.ClusterId] {
				continue
			}
			out = append(out, b)
		}
		writeJSON(w, 200, map[string]any{"Backups": out})
		return true

	case "RestoreBackup":
		var req struct {
			BackupId string `json:"BackupId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var b Backup
		if !s.get(ctx, sid, acct, reg, kindBackup, req.BackupId, &b) {
			writeErr(w, 404, "CloudHsmResourceNotFoundException", "Backup not found")
			return true
		}
		b.BackupState = "READY"
		_ = s.put(ctx, sid, acct, reg, kindBackup, b.BackupId, b)
		writeJSON(w, 200, map[string]any{"Backup": b})
		return true

	case "DeleteBackup":
		var req struct {
			BackupId string `json:"BackupId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var b Backup
		if !s.get(ctx, sid, acct, reg, kindBackup, req.BackupId, &b) {
			writeErr(w, 404, "CloudHsmResourceNotFoundException", "Backup not found")
			return true
		}
		b.BackupState = "DELETED"
		s.del(ctx, sid, acct, reg, kindBackup, req.BackupId)
		writeJSON(w, 200, map[string]any{"Backup": b})
		return true

	case "TagResource":
		var req struct {
			ResourceId string `json:"ResourceId"`
			TagList    []Tag  `json:"TagList"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var c Cluster
		if s.get(ctx, sid, acct, reg, kindCluster, req.ResourceId, &c) {
			c.TagList = append(c.TagList, req.TagList...)
			_ = s.put(ctx, sid, acct, reg, kindCluster, c.ClusterId, c)
		}
		writeJSON(w, 200, map[string]any{})
		return true

	case "ListTags":
		var req struct {
			ResourceId string `json:"ResourceId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var c Cluster
		if s.get(ctx, sid, acct, reg, kindCluster, req.ResourceId, &c) {
			writeJSON(w, 200, map[string]any{"TagList": c.TagList})
			return true
		}
		writeJSON(w, 200, map[string]any{"TagList": []Tag{}})
		return true
	}
	return false
}

func toSet(items []string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, s := range items {
		m[s] = true
	}
	return m
}

func randID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"__type": code, "message": msg})
}
