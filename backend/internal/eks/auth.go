package eks

import (
	"crypto/hmac"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
)

// canonicalIAMPrincipal normalizes an STS assumed-role ARN to its base IAM role ARN
// so EKS Access Entries match `aws sts assume-role` callers identically to real AWS.
func canonicalIAMPrincipal(arn string) string {
	// arn:aws:sts::<acct>:assumed-role/<roleName>/<sessionName> -> arn:aws:iam::<acct>:role/<roleName>
	parts := strings.Split(arn, ":")
	if len(parts) >= 6 && parts[2] == "sts" && strings.HasPrefix(parts[5], "assumed-role/") {
		rest := strings.TrimPrefix(parts[5], "assumed-role/")
		roleName, _, ok := strings.Cut(rest, "/")
		if ok && roleName != "" {
			return "arn:aws:iam::" + parts[4] + ":role/" + roleName
		}
	}
	return arn
}

type tokenReviewReq struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Spec       struct {
		Token string `json:"token"`
	} `json:"spec"`
}

func writeTokenReview(w http.ResponseWriter, apiVersion string, authenticated bool, username string, groups []string, errMsg string) {
	if apiVersion == "" {
		apiVersion = "authentication.k8s.io/v1"
	}
	status := map[string]any{"authenticated": authenticated}
	if authenticated {
		status["user"] = map[string]any{
			"username": username,
			"groups":   groups,
		}
	} else if errMsg != "" {
		status["error"] = errMsg
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"apiVersion": apiVersion,
		"kind":       "TokenReview",
		"status":     status,
	})
}

// HandleTokenReview implements the Kubernetes authentication-token-webhook endpoint
// verifying `aws eks get-token` (`k8s-aws-v1.<base64url>`) tokens against Go STS & EKS Access Entries.
func (s *Service) HandleTokenReview(w http.ResponseWriter, r *http.Request) {
	sid := r.PathValue("session")
	clusterName := r.PathValue("cluster")
	hookSecret := r.PathValue("secret")
	if sid == "" || clusterName == "" {
		if rest, ok := strings.CutPrefix(r.URL.EscapedPath(), "/internal/eks/authenticate/"); ok && rest != "" {
			segs := strings.Split(strings.Trim(rest, "/"), "/")
			if len(segs) >= 2 {
				if sid == "" {
					if u, err := url.PathUnescape(segs[0]); err == nil {
						sid = u
					} else {
						sid = segs[0]
					}
				}
				if clusterName == "" {
					if u, err := url.PathUnescape(segs[1]); err == nil {
						clusterName = u
					} else {
						clusterName = segs[1]
					}
				}
				if len(segs) >= 3 && hookSecret == "" {
					if u, err := url.PathUnescape(segs[2]); err == nil {
						hookSecret = u
					} else {
						hookSecret = segs[2]
					}
				}
			}
		}
	}
	if sid == "" {
		sid = r.URL.Query().Get("session")
	}
	if clusterName == "" {
		clusterName = r.URL.Query().Get("cluster")
	}
	if sid == "" || clusterName == "" {
		writeTokenReview(w, "", false, "", nil, "missing session or cluster parameter")
		return
	}
	if s.activeSession != nil {
		if active := s.activeSession(); active == "" || active != sid {
			writeTokenReview(w, "", false, "", nil, "session inactive")
			return
		}
	}
	var tr tokenReviewReq
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&tr); err != nil {
		writeTokenReview(w, "", false, "", nil, "invalid TokenReview JSON")
		return
	}
	apiVer := tr.APIVersion
	const prefix = "k8s-aws-v1."
	if !strings.HasPrefix(tr.Spec.Token, prefix) {
		writeTokenReview(w, apiVer, false, "", nil, "unsupported bearer token prefix")
		return
	}
	rawURLBytes, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(tr.Spec.Token, prefix))
	if err != nil {
		// Retry padded standard URL base64 in case a client emitted padding.
		rawURLBytes, err = base64.URLEncoding.DecodeString(strings.TrimPrefix(tr.Spec.Token, prefix))
		if err != nil {
			writeTokenReview(w, apiVer, false, "", nil, "invalid base64url EKS token")
			return
		}
	}
	rawURL := string(rawURLBytes)
	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		writeTokenReview(w, apiVer, false, "", nil, "invalid presigned STS URL")
		return
	}
	cred := parsedURL.Query().Get("X-Amz-Credential")
	credParts := strings.Split(cred, "/")
	if len(credParts) < 5 || s.stsSvc == nil {
		writeTokenReview(w, apiVer, false, "", nil, "missing X-Amz-Credential")
		return
	}
	caller, ok := s.stsSvc.ResolveAccessKey(credParts[0])
	if !ok || caller.SessionID != sid {
		writeTokenReview(w, apiVer, false, "", nil, "invalid or cross-session AWS access key")
		return
	}
	if err := gateway.VerifyPresignedSTSURL(rawURL, clusterName, caller, time.Now().UTC()); err != nil {
		writeTokenReview(w, apiVer, false, "", nil, err.Error())
		return
	}

	ctx := r.Context()
	credReg := credParts[2]
	var cl Cluster
	exists := false
	if credReg != "" {
		cl, exists, _ = s.store.GetCluster(ctx, sid, caller.AccountID, credReg, clusterName)
	}
	if !exists {
		all, _ := s.store.ListClusters(ctx, sid, caller.AccountID)
		for _, c := range all {
			if c.Name != clusterName {
				continue
			}
			if hookSecret != "" && c.WebhookSecret != "" && hmac.Equal([]byte(hookSecret), []byte(c.WebhookSecret)) {
				cl = c
				exists = true
				break
			}
			if !exists {
				cl = c
				exists = true
			}
		}
	}
	if !exists || cl.AccountID != caller.AccountID {
		writeTokenReview(w, apiVer, false, "", nil, "cluster not found or account mismatch")
		return
	}
	if cl.WebhookSecret != "" && !hmac.Equal([]byte(hookSecret), []byte(cl.WebhookSecret)) {
		writeTokenReview(w, apiVer, false, "", nil, "invalid webhook secret")
		return
	}

	canonARN := canonicalIAMPrincipal(caller.PrincipalARN)
	entryID := accessEntryID(clusterName, canonARN)
	var entry AccessEntry
	_, _, foundEntry, _ := s.store.GetJSON(ctx, sid, cl.AccountID, cl.Region, "access_entry", entryID, &entry)
	if !foundEntry {
		// Also check exact ARN in case an entry was registered with a specific assumed-role ARN.
		_, _, foundEntry, _ = s.store.GetJSON(ctx, sid, cl.AccountID, cl.Region, "access_entry", accessEntryID(clusterName, caller.PrincipalARN), &entry)
		if !foundEntry {
			writeTokenReview(w, apiVer, false, "", nil, "no EKS access entry for principal "+canonARN)
			return
		}
	}

	groups := []string{"system:authenticated"}
	seen := map[string]bool{"system:authenticated": true}
	addGroup := func(g string) {
		if g != "" && !seen[g] {
			seen[g] = true
			groups = append(groups, g)
		}
	}
	for _, g := range entry.KubernetesGroups {
		if strings.HasPrefix(g, "system:") || strings.HasPrefix(g, "aws:") || strings.HasPrefix(g, "eks:") {
			continue
		}
		addGroup(g)
	}

	policies, _ := ListTyped[AssociatedAccessPolicy](ctx, s.store, sid, cl.AccountID, "access_policy")
	for _, pol := range policies {
		if pol.ClusterName != clusterName || (cl.Region != "" && pol.Region != "" && pol.Region != cl.Region) || canonicalIAMPrincipal(pol.PrincipalArn) != canonicalIAMPrincipal(entry.PrincipalArn) {
			continue
		}
		if pol.PolicyArn == "arn:aws:eks::aws:cluster-access-policy/AmazonEKSClusterAdminPolicy" && pol.AccessScope.Type == "cluster" {
			addGroup("system:masters")
		}
	}

	username := entry.Username
	if username == "" {
		username = canonARN
	}
	writeTokenReview(w, apiVer, true, username, groups, "")
}
