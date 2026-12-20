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
		acct := h.activeAccountID(r, sess)
		reg := h.resolveRegion(r, sess)
		if h.deps.ECR == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"registry_endpoint":  "127.0.0.1:5000",
				"repositories":       []any{},
				"images":             map[string]any{},
				"policies":           map[string]string{},
				"lifecycle_policies": map[string]string{},
				"tags":               map[string]map[string]string{},
			})
			return
		}
		repos, _ := h.deps.ECR.Store().ListRepos(r.Context(), sess.ID, acct, reg)
		if repos == nil {
			repos = []ecr.Repository{}
		}
		images := make(map[string][]ecr.ImageRecord, len(repos))
		policies := make(map[string]string, len(repos))
		lifecyclePolicies := make(map[string]string, len(repos))
		tags := make(map[string]map[string]string, len(repos))
		for _, repo := range repos {
			imgs, _ := h.deps.ECR.Store().ListImagesGrouped(r.Context(), sess.ID, acct, reg, repo.RepositoryName)
			if imgs == nil {
				imgs = []ecr.ImageRecord{}
			}
			images[repo.RepositoryName] = imgs
			if p := h.deps.ECR.GetRepositoryPolicyText(r.Context(), sess.ID, repo.RepositoryArn); p != "" {
				policies[repo.RepositoryName] = p
			}
			if repo.LifecyclePolicyText != "" {
				lifecyclePolicies[repo.RepositoryName] = repo.LifecyclePolicyText
			}
			if len(repo.Tags) > 0 {
				tags[repo.RepositoryName] = repo.Tags
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"registry_endpoint":  h.deps.ECR.Endpoint(),
			"repositories":       repos,
			"images":             images,
			"policies":           policies,
			"lifecycle_policies": lifecyclePolicies,
			"tags":               tags,
		})
	})

	// --- ECS ---
	h.mux.HandleFunc("GET /api/console/ecs/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		acct := h.activeAccountID(r, sess)
		reg := h.resolveRegion(r, sess)
		if h.deps.ECS == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"clusters":         []any{},
				"services":         []any{},
				"tasks":            []any{},
				"task_definitions": []any{},
				"families":         []string{},
			})
			return
		}
		ctx := r.Context()
		clusters, _ := ecs.ListTyped[ecs.Cluster](ctx, h.deps.ECS.Store(), sess.ID, acct, "cluster")
		services, _ := ecs.ListTyped[ecs.ServiceDef](ctx, h.deps.ECS.Store(), sess.ID, acct, "service")
		tasks, _ := h.deps.ECS.Store().ListTasks(ctx, sess.ID, acct)
		taskDefs, _ := ecs.ListTyped[ecs.TaskDefinition](ctx, h.deps.ECS.Store(), sess.ID, acct, "taskdef")
		clusters = filterRegionSlice(clusters, reg, func(x ecs.Cluster) string { return x.Region })
		services = filterRegionSlice(services, reg, func(x ecs.ServiceDef) string { return x.Region })
		tasks = filterRegionSlice(tasks, reg, func(x ecs.Task) string { return x.Region })
		taskDefs = filterRegionSlice(taskDefs, reg, func(x ecs.TaskDefinition) string { return x.Region })
		if clusters == nil {
			clusters = []ecs.Cluster{}
		}
		if services == nil {
			services = []ecs.ServiceDef{}
		}
		if tasks == nil {
			tasks = []ecs.Task{}
		}
		if taskDefs == nil {
			taskDefs = []ecs.TaskDefinition{}
		}
		famSet := map[string]bool{}
		families := make([]string, 0)
		for _, td := range taskDefs {
			if td.Family != "" && !famSet[td.Family] {
				famSet[td.Family] = true
				families = append(families, td.Family)
			}
		}
		sort.Strings(families)
		type taskView struct {
			ecs.Task
			PrivateIP string `json:"privateIp,omitempty"`
		}
		tViews := make([]taskView, 0, len(tasks))
		for _, t := range tasks {
			tViews = append(tViews, taskView{Task: t, PrivateIP: t.PrivateIP})
		}
		for i := range clusters {
			for _, sv := range services {
				if sv.ClusterArn == clusters[i].ClusterArn && sv.Status == "ACTIVE" {
					clusters[i].ActiveServicesCount++
				}
			}
			for _, t := range tasks {
				if t.ClusterArn == clusters[i].ClusterArn {
					if t.LastStatus == "RUNNING" {
						clusters[i].RunningTasksCount++
					} else if t.LastStatus == "PENDING" || t.LastStatus == "PROVISIONING" {
						clusters[i].PendingTasksCount++
					}
				}
			}
		}
		for i := range services {
			for _, t := range tasks {
				if t.ClusterArn == services[i].ClusterArn && t.ServiceName == services[i].ServiceName {
					if t.LastStatus == "RUNNING" {
						services[i].RunningCount++
					} else if t.LastStatus == "PENDING" || t.LastStatus == "PROVISIONING" {
						services[i].PendingCount++
					}
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"clusters":         clusters,
			"services":         services,
			"tasks":            tViews,
			"task_definitions": taskDefs,
			"families":         families,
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
		if h.deps.ECS == nil {
			writeJSON(w, http.StatusOK, map[string]string{"logs": ""})
			return
		}
		t, err := h.deps.ECS.ResolveTaskForExec(r.Context(), sess.ID, acct, id)
		if err != nil || (reg != "" && t.Region != "" && t.Region != reg) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "task not found"})
			return
		}
		if h.deps.Gateway != nil {
			caller := h.resolveCaller(r, sess.ID)
			if caller == nil {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "no active caller identity"})
				return
			}
			body, _ := json.Marshal(map[string]any{"cluster": t.ClusterArn, "tasks": []string{t.TaskArn}})
			hdrs := map[string]string{
				"Content-Type": "application/x-amz-json-1.1",
				"X-Amz-Target": "AmazonEC2ContainerServiceV20141113.DescribeTasks",
			}
			if code, respBody := h.callGateway(r.Context(), caller, reg, "ecs", http.MethodPost, "/", hdrs, body); code >= 400 {
				writeJSON(w, code, map[string]string{"error": respBody})
				return
			}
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
		acct := h.activeAccountID(r, sess)
		reg := h.resolveRegion(r, sess)
		if h.deps.EKS == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"clusters":       []any{},
				"nodegroups":     []any{},
				"access_entries": []any{},
				"policies":       []any{},
				"addons":         []any{},
			})
			return
		}
		ctx := r.Context()
		clusters, _ := h.deps.EKS.Store().ListClusters(ctx, sess.ID, acct)
		nodegroups, _ := eks.ListTyped[eks.Nodegroup](ctx, h.deps.EKS.Store(), sess.ID, acct, "nodegroup")
		entries, _ := eks.ListTyped[eks.AccessEntry](ctx, h.deps.EKS.Store(), sess.ID, acct, "access_entry")
		policies, _ := eks.ListTyped[eks.AssociatedAccessPolicy](ctx, h.deps.EKS.Store(), sess.ID, acct, "access_policy")
		addons, _ := eks.ListTyped[eks.Addon](ctx, h.deps.EKS.Store(), sess.ID, acct, "addon")
		clusters = filterRegionSlice(clusters, reg, func(x eks.Cluster) string { return x.Region })
		nodegroups = filterRegionSlice(nodegroups, reg, func(x eks.Nodegroup) string { return x.Region })
		entries = filterRegionSlice(entries, reg, func(x eks.AccessEntry) string { return x.Region })
		policies = filterRegionSlice(policies, reg, func(x eks.AssociatedAccessPolicy) string { return x.Region })
		addons = filterRegionSlice(addons, reg, func(x eks.Addon) string { return x.Region })
		if clusters == nil {
			clusters = []eks.Cluster{}
		}
		if nodegroups == nil {
			nodegroups = []eks.Nodegroup{}
		}
		if entries == nil {
			entries = []eks.AccessEntry{}
		}
		if policies == nil {
			policies = []eks.AssociatedAccessPolicy{}
		}
		if addons == nil {
			addons = []eks.Addon{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"clusters":       clusters,
			"nodegroups":     nodegroups,
			"access_entries": entries,
			"policies":       policies,
			"addons":         addons,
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
