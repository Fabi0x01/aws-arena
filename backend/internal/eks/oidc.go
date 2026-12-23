package eks

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"net/http"
	"strings"
	"sync"
)

type oidcKeyEntry struct {
	kid string
	key *rsa.PrivateKey
}

type oidcCache struct {
	mu   sync.Mutex
	keys map[string]*oidcKeyEntry
}

var globalOIDCCache = &oidcCache{
	keys: make(map[string]*oidcKeyEntry),
}

func getOrCreateOIDCKey(clusterKey string) (*oidcKeyEntry, error) {
	globalOIDCCache.mu.Lock()
	defer globalOIDCCache.mu.Unlock()
	if e, ok := globalOIDCCache.keys[clusterKey]; ok {
		return e, nil
	}
	pk, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(pk.N.Bytes())
	e := &oidcKeyEntry{
		kid: hex.EncodeToString(sum[:8]),
		key: pk,
	}
	globalOIDCCache.keys[clusterKey] = e
	return e, nil
}

// OIDCHandler serves OIDC discovery and JWKS endpoints under /eks-oidc/{cluster}/...
func (s *Service) OIDCHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/eks-oidc/")
		rest = strings.TrimPrefix(rest, "/")
		cluster, sub, found := strings.Cut(rest, "/")
		if !found || cluster == "" {
			http.NotFound(w, r)
			return
		}
		if strings.Contains(cluster, "..") || strings.Contains(cluster, "/") {
			http.Error(w, "invalid cluster", http.StatusBadRequest)
			return
		}
		key, err := getOrCreateOIDCKey(cluster)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		scheme := "http"
		if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			scheme = "https"
		}
		host := r.Host
		if host == "" {
			host = "localhost:4566"
		}
		issuer := scheme + "://" + host + "/eks-oidc/" + cluster
		w.Header().Set("Content-Type", "application/json")
		switch sub {
		case ".well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                                issuer,
				"jwks_uri":                              issuer + "/keys.json",
				"response_types_supported":              []string{"id_token"},
				"subject_types_supported":               []string{"public"},
				"id_token_signing_alg_values_supported": []string{"RS256"},
				"claims_supported":                      []string{"sub", "iss", "aud", "exp", "iat"},
			})
		case "keys.json":
			eBytes := big.NewInt(int64(key.key.E)).Bytes()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []map[string]any{
					{
						"kty": "RSA",
						"use": "sig",
						"alg": "RS256",
						"kid": key.kid,
						"n":   base64.RawURLEncoding.EncodeToString(key.key.N.Bytes()),
						"e":   base64.RawURLEncoding.EncodeToString(eBytes),
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	})
}

// PauseSession pauses all Docker containers belonging to EKS clusters for the given session.
func (s *Service) PauseSession(ctx context.Context, sid string) error {
	if s.docker == nil {
		return nil
	}
	clusters, err := s.store.ListClusters(ctx, sid, "")
	if err != nil {
		return err
	}
	var firstErr error
	for _, cl := range clusters {
		for _, cid := range cl.NodeContainerIDs {
			info, iErr := s.docker.InspectContainer(ctx, cid)
			if iErr != nil || info == nil || !info.Running || info.Paused {
				continue
			}
			if pErr := s.docker.PauseContainer(ctx, cid); pErr != nil && firstErr == nil {
				firstErr = pErr
			}
		}
	}
	return firstErr
}

// ResumeSession unpauses all Docker containers belonging to EKS clusters for the given session.
func (s *Service) ResumeSession(ctx context.Context, sid string) error {
	if s.docker == nil {
		return nil
	}
	clusters, err := s.store.ListClusters(ctx, sid, "")
	if err != nil {
		return err
	}
	var firstErr error
	for _, cl := range clusters {
		for _, cid := range cl.NodeContainerIDs {
			info, iErr := s.docker.InspectContainer(ctx, cid)
			if iErr != nil || info == nil || !info.Paused {
				continue
			}
			if uErr := s.docker.UnpauseContainer(ctx, cid); uErr != nil && firstErr == nil {
				firstErr = uErr
			}
		}
	}
	return firstErr
}

// UsedSubnetIPs returns private IPs allocated to EKS cluster nodes in subnetID so ec2cp IPAM avoids collisions.
func (s *Service) UsedSubnetIPs(ctx context.Context, sid, subnetID string) []string {
	if s.store == nil || subnetID == "" {
		return nil
	}
	clusters, err := s.store.ListClusters(ctx, sid, "")
	if err != nil {
		return nil
	}
	var out []string
	for _, cl := range clusters {
		if len(cl.NodeVPCIPs) == 0 {
			continue
		}
		matched := false
		for _, sid2 := range cl.ResourcesVpcConfig.SubnetIds {
			if sid2 == subnetID {
				matched = true
				break
			}
		}
		if matched {
			for _, ip := range cl.NodeVPCIPs {
				if ip != "" {
					out = append(out, ip)
				}
			}
		}
	}
	return out
}
