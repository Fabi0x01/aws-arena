package bff

import (
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/ecr"
	"github.com/Fabi0x01/aws-arena/backend/internal/ecs"
	"github.com/Fabi0x01/aws-arena/backend/internal/eks"
)

func (h *Handler) registerM4Routes() {
	// --- ECR ---
	h.mux.HandleFunc("GET /api/console/ecr/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		reg := h.resolveRegion(r, sess)
		endpoint := "127.0.0.1:5000"
		if h.deps.ECR != nil && h.deps.ECR.Endpoint() != "" {
			endpoint = h.deps.ECR.Endpoint()
		}
		errs := map[string]string{}
		repos := []ecr.Repository{}
		images := map[string][]ecr.ImageRecord{}
		policies := map[string]string{}
		lifecyclePolicies := map[string]string{}
		tags := map[string]map[string]string{}
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"registry_endpoint":  endpoint,
				"repositories":       repos,
				"images":             images,
				"policies":           policies,
				"lifecycle_policies": lifecyclePolicies,
				"tags":               tags,
				"errors":             errs,
			})
			return
		}
		ctx := r.Context()
		if code, body := h.ecrCall(ctx, caller, reg, "DescribeRepositories", map[string]any{}); code < 400 {
			var parsed struct {
				Repositories []ecr.Repository `json:"repositories"`
			}
			if json.Unmarshal([]byte(body), &parsed) == nil && parsed.Repositories != nil {
				repos = parsed.Repositories
			}
		} else {
			errs["repositories"] = body
		}
		for _, repo := range repos {
			imgs := []ecr.ImageRecord{}
			if code, body := h.ecrCall(ctx, caller, reg, "DescribeImages", map[string]any{"repositoryName": repo.RepositoryName}); code < 400 {
				var parsed struct {
					ImageDetails []ecr.ImageRecord `json:"imageDetails"`
				}
				if json.Unmarshal([]byte(body), &parsed) == nil && parsed.ImageDetails != nil {
					imgs = parsed.ImageDetails
				}
			} else if _, exists := errs["images"]; !exists {
				errs["images"] = body
			}
			images[repo.RepositoryName] = imgs

			if code, body := h.ecrCall(ctx, caller, reg, "GetRepositoryPolicy", map[string]any{"repositoryName": repo.RepositoryName}); code < 400 {
				var parsed struct {
					PolicyText string `json:"policyText"`
				}
				if json.Unmarshal([]byte(body), &parsed) == nil && parsed.PolicyText != "" {
					policies[repo.RepositoryName] = parsed.PolicyText
				}
			} else if !isAWSErrorCode(body, "RepositoryPolicyNotFoundException") {
				if _, exists := errs["policies"]; !exists {
					errs["policies"] = body
				}
			}

			if code, body := h.ecrCall(ctx, caller, reg, "GetLifecyclePolicy", map[string]any{"repositoryName": repo.RepositoryName}); code < 400 {
				var parsed struct {
					LifecyclePolicyText string `json:"lifecyclePolicyText"`
				}
				if json.Unmarshal([]byte(body), &parsed) == nil && parsed.LifecyclePolicyText != "" {
					lifecyclePolicies[repo.RepositoryName] = parsed.LifecyclePolicyText
				}
			} else if !isAWSErrorCode(body, "LifecyclePolicyNotFoundException") {
				if _, exists := errs["lifecycle_policies"]; !exists {
					errs["lifecycle_policies"] = body
				}
			}

			if repo.RepositoryArn != "" {
				if code, body := h.ecrCall(ctx, caller, reg, "ListTagsForResource", map[string]any{"resourceArn": repo.RepositoryArn}); code < 400 {
					var parsed struct {
						Tags []ecr.Tag `json:"tags"`
					}
					if json.Unmarshal([]byte(body), &parsed) == nil && len(parsed.Tags) > 0 {
						tm := make(map[string]string, len(parsed.Tags))
						for _, t := range parsed.Tags {
							if t.Key != "" {
								tm[t.Key] = t.Value
							}
						}
						if len(tm) > 0 {
							tags[repo.RepositoryName] = tm
						}
					}
				} else if _, exists := errs["tags"]; !exists {
					errs["tags"] = body
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"registry_endpoint":  endpoint,
			"repositories":       repos,
			"images":             images,
			"policies":           policies,
			"lifecycle_policies": lifecyclePolicies,
			"tags":               tags,
			"errors":             errs,
		})
	})

	// --- ECS ---
	h.mux.HandleFunc("GET /api/console/ecs/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		reg := h.resolveRegion(r, sess)
		errs := map[string]string{}
		type taskView struct {
			ecs.Task
			PrivateIP string `json:"privateIp,omitempty"`
		}
		clusters := []ecs.Cluster{}
		services := []ecs.ServiceDef{}
		tViews := []taskView{}
		taskDefs := []ecs.TaskDefinition{}
		families := []string{}
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"clusters":         clusters,
				"services":         services,
				"tasks":            tViews,
				"task_definitions": taskDefs,
				"families":         families,
				"errors":           errs,
			})
			return
		}
		ctx := r.Context()
		if code, body := h.ecsCall(ctx, caller, reg, "ListClusters", map[string]any{}); code < 400 {
			var listResp struct {
				ClusterArns []string `json:"clusterArns"`
			}
			if json.Unmarshal([]byte(body), &listResp) == nil && len(listResp.ClusterArns) > 0 {
				for _, batch := range chunkStrings(listResp.ClusterArns, 100) {
					if dCode, dBody := h.ecsCall(ctx, caller, reg, "DescribeClusters", map[string]any{"clusters": batch}); dCode < 400 {
						var descResp struct {
							Clusters []ecs.Cluster `json:"clusters"`
						}
						if json.Unmarshal([]byte(dBody), &descResp) == nil && descResp.Clusters != nil {
							clusters = append(clusters, descResp.Clusters...)
						}
					} else if _, exists := errs["clusters"]; !exists {
						errs["clusters"] = dBody
					}
				}
			}
		} else {
			errs["clusters"] = body
		}

		for _, cl := range clusters {
			if sCode, sBody := h.ecsCall(ctx, caller, reg, "ListServices", map[string]any{"cluster": cl.ClusterArn}); sCode < 400 {
				var listResp struct {
					ServiceArns []string `json:"serviceArns"`
				}
				if json.Unmarshal([]byte(sBody), &listResp) == nil && len(listResp.ServiceArns) > 0 {
					for _, batch := range chunkStrings(listResp.ServiceArns, 10) {
						if dCode, dBody := h.ecsCall(ctx, caller, reg, "DescribeServices", map[string]any{"cluster": cl.ClusterArn, "services": batch}); dCode < 400 {
							var descResp struct {
								Services []ecs.ServiceDef `json:"services"`
							}
							if json.Unmarshal([]byte(dBody), &descResp) == nil {
								services = append(services, descResp.Services...)
							}
						} else if _, exists := errs["services"]; !exists {
							errs["services"] = dBody
						}
					}
				}
			} else if _, exists := errs["services"]; !exists {
				errs["services"] = sBody
			}

			if tCode, tBody := h.ecsCall(ctx, caller, reg, "ListTasks", map[string]any{"cluster": cl.ClusterArn}); tCode < 400 {
				var listResp struct {
					TaskArns []string `json:"taskArns"`
				}
				if json.Unmarshal([]byte(tBody), &listResp) == nil && len(listResp.TaskArns) > 0 {
					for _, batch := range chunkStrings(listResp.TaskArns, 100) {
						if dCode, dBody := h.ecsCall(ctx, caller, reg, "DescribeTasks", map[string]any{"cluster": cl.ClusterArn, "tasks": batch}); dCode < 400 {
							var descResp struct {
								Tasks []ecs.Task `json:"tasks"`
							}
							if json.Unmarshal([]byte(dBody), &descResp) == nil {
								for _, t := range descResp.Tasks {
									tViews = append(tViews, taskView{Task: t, PrivateIP: deriveECSTaskPrivateIP(t)})
								}
							}
						} else if _, exists := errs["tasks"]; !exists {
							errs["tasks"] = dBody
						}
					}
				}
			} else if _, exists := errs["tasks"]; !exists {
				errs["tasks"] = tBody
			}
		}

		if tdCode, tdBody := h.ecsCall(ctx, caller, reg, "ListTaskDefinitions", map[string]any{}); tdCode < 400 {
			var listResp struct {
				TaskDefinitionArns []string `json:"taskDefinitionArns"`
			}
			if json.Unmarshal([]byte(tdBody), &listResp) == nil {
				for _, arn := range listResp.TaskDefinitionArns {
					if dCode, dBody := h.ecsCall(ctx, caller, reg, "DescribeTaskDefinition", map[string]any{"taskDefinition": arn}); dCode < 400 {
						var descResp struct {
							TaskDefinition ecs.TaskDefinition `json:"taskDefinition"`
						}
						if json.Unmarshal([]byte(dBody), &descResp) == nil && descResp.TaskDefinition.TaskDefinitionArn != "" {
							taskDefs = append(taskDefs, descResp.TaskDefinition)
						}
					} else if _, exists := errs["task_definitions"]; !exists {
						errs["task_definitions"] = dBody
					}
				}
			}
		} else {
			errs["task_definitions"] = tdBody
		}

		if fCode, fBody := h.ecsCall(ctx, caller, reg, "ListTaskDefinitionFamilies", map[string]any{}); fCode < 400 {
			var famResp struct {
				Families []string `json:"families"`
			}
			if json.Unmarshal([]byte(fBody), &famResp) == nil && famResp.Families != nil {
				families = famResp.Families
			}
		} else {
			errs["families"] = fBody
		}
		if _, famErr := errs["families"]; !famErr && len(families) == 0 && len(taskDefs) > 0 {
			famSet := map[string]bool{}
			for _, td := range taskDefs {
				if td.Family != "" && !famSet[td.Family] {
					famSet[td.Family] = true
					families = append(families, td.Family)
				}
			}
			sort.Strings(families)
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"clusters":         clusters,
			"services":         services,
			"tasks":            tViews,
			"task_definitions": taskDefs,
			"families":         families,
			"errors":           errs,
		})
	})

	h.mux.HandleFunc("GET /api/console/ecs/tasks/{id}/logs", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		acct := h.activeAccountID(r, sess)
		reg := h.resolveRegion(r, sess)
		id := r.PathValue("id")
		if h.deps.Gateway != nil {
			caller := h.resolveCaller(r, sess.ID)
			if caller == nil {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "no active caller identity"})
				return
			}
			descPayload := map[string]any{"tasks": []string{id}}
			if cluster := strings.TrimSpace(r.URL.Query().Get("cluster")); cluster != "" {
				descPayload["cluster"] = cluster
			}
			if code, respBody := h.ecsCall(r.Context(), caller, reg, "DescribeTasks", descPayload); code >= 400 {
				writeJSON(w, code, map[string]string{"error": respBody})
				return
			}
		}
		if h.deps.ECS == nil {
			writeJSON(w, http.StatusOK, map[string]string{"logs": ""})
			return
		}
		t, err := h.deps.ECS.ResolveTaskForExec(r.Context(), sess.ID, acct, id)
		if err != nil || (reg != "" && t.Region != "" && t.Region != reg) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "task not found"})
			return
		}
		logs, err := h.deps.ECS.GetTaskLogs(r.Context(), sess.ID, acct, id, 200)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"logs": logs})
	})

	// --- EKS ---
	h.mux.HandleFunc("GET /api/console/eks/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		reg := h.resolveRegion(r, sess)
		errs := map[string]string{}
		clusters := []eks.Cluster{}
		nodegroups := []eks.Nodegroup{}
		entries := []eks.AccessEntry{}
		policies := []eks.AssociatedAccessPolicy{}
		addons := []eks.Addon{}
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"clusters":       clusters,
				"nodegroups":     nodegroups,
				"access_entries": entries,
				"policies":       policies,
				"addons":         addons,
				"errors":         errs,
			})
			return
		}
		ctx := r.Context()
		var clusterNames []string
		if code, body := h.callGateway(ctx, caller, reg, "eks", http.MethodGet, "/clusters", nil, nil); code < 400 {
			var listResp struct {
				Clusters []string `json:"clusters"`
			}
			if json.Unmarshal([]byte(body), &listResp) == nil {
				clusterNames = listResp.Clusters
			}
		} else {
			errs["clusters"] = body
		}
		for _, name := range clusterNames {
			escName := url.PathEscape(name)
			if code, body := h.callGateway(ctx, caller, reg, "eks", http.MethodGet, "/clusters/"+escName, nil, nil); code < 400 {
				var descResp struct {
					Cluster eks.Cluster `json:"cluster"`
				}
				if json.Unmarshal([]byte(body), &descResp) == nil && descResp.Cluster.Name != "" {
					clusters = append(clusters, descResp.Cluster)
				}
			} else if _, exists := errs["clusters"]; !exists {
				errs["clusters"] = body
			}

			if code, body := h.callGateway(ctx, caller, reg, "eks", http.MethodGet, "/clusters/"+escName+"/node-groups", nil, nil); code < 400 {
				var listResp struct {
					Nodegroups []string `json:"nodegroups"`
				}
				if json.Unmarshal([]byte(body), &listResp) == nil {
					for _, ngName := range listResp.Nodegroups {
						if dCode, dBody := h.callGateway(ctx, caller, reg, "eks", http.MethodGet, "/clusters/"+escName+"/node-groups/"+url.PathEscape(ngName), nil, nil); dCode < 400 {
							var descResp struct {
								Nodegroup eks.Nodegroup `json:"nodegroup"`
							}
							if json.Unmarshal([]byte(dBody), &descResp) == nil && descResp.Nodegroup.NodegroupName != "" {
								nodegroups = append(nodegroups, descResp.Nodegroup)
							}
						} else if _, exists := errs["nodegroups"]; !exists {
							errs["nodegroups"] = dBody
						}
					}
				}
			} else if _, exists := errs["nodegroups"]; !exists {
				errs["nodegroups"] = body
			}

			if code, body := h.callGateway(ctx, caller, reg, "eks", http.MethodGet, "/clusters/"+escName+"/access-entries", nil, nil); code < 400 {
				var listResp struct {
					AccessEntries []string `json:"accessEntries"`
				}
				if json.Unmarshal([]byte(body), &listResp) == nil {
					for _, pARN := range listResp.AccessEntries {
						escARN := url.PathEscape(pARN)
						if dCode, dBody := h.callGateway(ctx, caller, reg, "eks", http.MethodGet, "/clusters/"+escName+"/access-entries/"+escARN, nil, nil); dCode < 400 {
							var descResp struct {
								AccessEntry eks.AccessEntry `json:"accessEntry"`
							}
							if json.Unmarshal([]byte(dBody), &descResp) == nil && descResp.AccessEntry.PrincipalArn != "" {
								entries = append(entries, descResp.AccessEntry)
							}
						} else if _, exists := errs["access_entries"]; !exists {
							errs["access_entries"] = dBody
						}
						if pCode, pBody := h.callGateway(ctx, caller, reg, "eks", http.MethodGet, "/clusters/"+escName+"/access-entries/"+escARN+"/access-policies", nil, nil); pCode < 400 {
							var polResp struct {
								AssociatedAccessPolicies []eks.AssociatedAccessPolicy `json:"associatedAccessPolicies"`
							}
							if json.Unmarshal([]byte(pBody), &polResp) == nil {
								policies = append(policies, polResp.AssociatedAccessPolicies...)
							}
						} else if _, exists := errs["policies"]; !exists {
							errs["policies"] = pBody
						}
					}
				}
			} else if _, exists := errs["access_entries"]; !exists {
				errs["access_entries"] = body
			}

			if code, body := h.callGateway(ctx, caller, reg, "eks", http.MethodGet, "/clusters/"+escName+"/addons", nil, nil); code < 400 {
				var listResp struct {
					Addons []string `json:"addons"`
				}
				if json.Unmarshal([]byte(body), &listResp) == nil {
					for _, adName := range listResp.Addons {
						if dCode, dBody := h.callGateway(ctx, caller, reg, "eks", http.MethodGet, "/clusters/"+escName+"/addons/"+url.PathEscape(adName), nil, nil); dCode < 400 {
							var descResp struct {
								Addon eks.Addon `json:"addon"`
							}
							if json.Unmarshal([]byte(dBody), &descResp) == nil && descResp.Addon.AddonName != "" {
								addons = append(addons, descResp.Addon)
							}
						} else if _, exists := errs["addons"]; !exists {
							errs["addons"] = dBody
						}
					}
				}
			} else if _, exists := errs["addons"]; !exists {
				errs["addons"] = body
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"clusters":       clusters,
			"nodegroups":     nodegroups,
			"access_entries": entries,
			"policies":       policies,
			"addons":         addons,
			"errors":         errs,
		})
	})

	h.mux.HandleFunc("GET /api/console/eks/clusters/{name}/kubeconfig", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		acct := h.activeAccountID(r, sess)
		name := strings.TrimSpace(r.PathValue("name"))
		reg := h.resolveRegion(r, sess)
		if h.deps.Gateway != nil {
			caller := h.resolveCaller(r, sess.ID)
			if caller == nil {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "no active caller identity"})
				return
			}
			if code, body := h.callGateway(r.Context(), caller, reg, "eks", http.MethodGet, "/clusters/"+url.PathEscape(name), nil, nil); code >= 400 {
				writeJSON(w, code, map[string]string{"error": body})
				return
			}
		}
		if h.deps.EKS == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "EKS unavailable"})
			return
		}
		kc, ep, cmd, err := h.deps.EKS.GetClusterKubeconfigInRegion(r.Context(), sess.ID, acct, reg, name)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{
			"kubeconfig_yaml":       kc,
			"endpoint":              ep,
			"update_kubeconfig_cmd": cmd,
		})
	})

	h.mux.HandleFunc("GET /api/console/eks/clusters/{name}/workloads", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		acct := h.activeAccountID(r, sess)
		name := strings.TrimSpace(r.PathValue("name"))
		reg := h.resolveRegion(r, sess)
		if h.deps.Gateway != nil {
			caller := h.resolveCaller(r, sess.ID)
			if caller == nil {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "no active caller identity"})
				return
			}
			if code, body := h.callGateway(r.Context(), caller, reg, "eks", http.MethodGet, "/clusters/"+url.PathEscape(name), nil, nil); code >= 400 {
				writeJSON(w, code, map[string]string{"error": body})
				return
			}
		}
		if h.deps.EKS == nil {
			writeJSON(w, http.StatusOK, eks.WorkloadsSnapshot{Nodes: []eks.K8sNodeSummary{}, Pods: []eks.K8sPodSummary{}, Services: []eks.K8sServiceSummary{}})
			return
		}
		snap, err := h.deps.EKS.GetClusterWorkloadsInRegion(r.Context(), sess.ID, acct, reg, name)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, snap)
	})

	h.mux.HandleFunc("GET /api/console/eks/clusters/{name}/pods/{namespace}/{pod}/logs", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		acct := h.activeAccountID(r, sess)
		name := strings.TrimSpace(r.PathValue("name"))
		ns := strings.TrimSpace(r.PathValue("namespace"))
		pod := strings.TrimSpace(r.PathValue("pod"))
		tail := 200
		if raw := r.URL.Query().Get("tail"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil {
				tail = n
			}
		}
		if tail < 1 {
			tail = 1
		}
		if tail > 1000 {
			tail = 1000
		}
		reg := h.resolveRegion(r, sess)
		if h.deps.Gateway != nil {
			caller := h.resolveCaller(r, sess.ID)
			if caller == nil {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "no active caller identity"})
				return
			}
			if code, body := h.callGateway(r.Context(), caller, reg, "eks", http.MethodGet, "/clusters/"+url.PathEscape(name), nil, nil); code >= 400 {
				writeJSON(w, code, map[string]string{"error": body})
				return
			}
		}
		if h.deps.EKS == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "EKS unavailable"})
			return
		}
		logs, err := h.deps.EKS.GetPodLogsInRegion(r.Context(), sess.ID, acct, reg, name, ns, pod, tail)
		if err != nil {
			status := http.StatusBadRequest
			errLow := strings.ToLower(err.Error())
			if strings.Contains(errLow, "not found") || strings.Contains(errLow, "notfound") {
				status = http.StatusNotFound
			}
			writeJSON(w, status, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"cluster":   name,
			"namespace": ns,
			"pod":       pod,
			"tail":      tail,
			"logs":      logs,
		})
	})
}

func chunkStrings(in []string, size int) [][]string {
	if size <= 0 || len(in) == 0 {
		return nil
	}
	out := make([][]string, 0, (len(in)+size-1)/size)
	for i := 0; i < len(in); i += size {
		end := i + size
		if end > len(in) {
			end = len(in)
		}
		out = append(out, in[i:end])
	}
	return out
}

func deriveECSTaskPrivateIP(t ecs.Task) string {
	for _, c := range t.Containers {
		for _, ni := range c.NetworkInterfaces {
			if ip := strings.TrimSpace(ni.PrivateIpv4Address); ip != "" {
				return ip
			}
		}
	}
	for _, att := range t.Attachments {
		for _, d := range att.Details {
			if d.Name == "privateIPv4Address" {
				if ip := strings.TrimSpace(d.Value); ip != "" {
					return ip
				}
			}
		}
	}
	return ""
}
