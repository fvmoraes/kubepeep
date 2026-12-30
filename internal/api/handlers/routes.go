package handlers

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/fvmoraes/ginger/pkg/router"

	"github.com/fvmoraes/kubepeep/internal/api"
	"github.com/fvmoraes/kubepeep/internal/releases"
	actionservice "github.com/fvmoraes/kubepeep/internal/services/actions"
	"github.com/fvmoraes/kubepeep/internal/services/diagnostic"
	"github.com/fvmoraes/kubepeep/internal/services/resourcecatalog"
)

type Dependencies struct {
	Snapshots     api.SnapshotProvider
	Sessions      *api.SessionStore
	Generation    api.GenerationSource
	Profiles      ClusterProfileService
	Scopes        NamespaceScopeService
	Namespaces    NamespaceCatalog
	Permissions   PermissionMatrixService
	Selection     SelectionReader
	Contexts      ContextService
	Dashboard     DashboardService
	Resources     ResourceService
	Investigation InvestigationService
	AISettings    AISettingsService
	AIAnalysis    AIAnalysisService
	Diagnostics   DiagnosticsService
	Preferences   PreferenceService
	Actions       actionservice.ActionService
	PortForwards  actionservice.PortForwardService
	Exec          actionservice.ExecService
	Cursors       *api.CursorCodec
	CursorStore   *api.CursorStore
	Origin        string
	Port          int
	Build         api.BuildInfo
	ExtraOrigins  []string
}

const (
	apiPrefix    = "/api/v1"
	statusPath   = apiPrefix + "/status"
	sessionPath  = apiPrefix + "/session"
	profilesPath = apiPrefix + "/cluster/profiles"
	profilePath  = apiPrefix + "/cluster/profile"
)

func Register(applicationRouter *router.Router, dependencies Dependencies) {
	apiRouter := applicationRouter.Group(apiPrefix)
	status := NewStatus(dependencies.Snapshots, dependencies.Build, dependencies.Port, dependencies.Generation)
	session := NewSession(dependencies.Sessions, dependencies.Generation, dependencies.Origin)
	apiRouter.GET("/status", status.ServeHTTP)
	apiRouter.GET("/releases/latest", releaseCheck(releases.New(dependencies.Build.Version)))
	apiRouter.GET("/session", session.ServeHTTP)
	if dependencies.Profiles != nil {
		profiles := NewClusterProfiles(dependencies.Profiles)
		apiRouter.GET("/cluster/profiles", profiles.List)
		apiRouter.POST("/cluster/profiles/import", profiles.Import)
		apiRouter.DELETE("/cluster/profiles/{id}", profiles.Remove)
		apiRouter.GET("/cluster/profile", profiles.Active)
	}
	if dependencies.Contexts != nil {
		contexts := NewContexts(dependencies.Contexts)
		apiRouter.GET("/contexts", contexts.List)
		apiRouter.POST("/contexts/select", contexts.Select)
	}
	if dependencies.Scopes != nil && dependencies.Selection != nil {
		scopes := NewNamespaceScopes(dependencies.Scopes, dependencies.Selection, dependencies.Namespaces, dependencies.Snapshots).WithCursors(dependencies.Cursors)
		apiRouter.GET("/namespaces", scopes.ListNamespaces)
		apiRouter.GET("/namespace-scopes", scopes.List)
		apiRouter.POST("/namespace-scopes", scopes.Create)
		apiRouter.POST("/namespace-scopes/validate", scopes.Validate)
		apiRouter.GET("/namespace-scopes/{id}", scopes.Get)
		apiRouter.PUT("/namespace-scopes/{id}", scopes.Update)
		apiRouter.DELETE("/namespace-scopes/{id}", scopes.Delete)
		apiRouter.POST("/namespace-scopes/{id}/select", scopes.Select)
		apiRouter.PUT("/namespace-scopes/{id}/default", scopes.SetDefault)
	}
	if dependencies.Permissions != nil && dependencies.Selection != nil {
		apiRouter.GET("/permissions", NewPermissions(dependencies.Permissions, dependencies.Selection).ServeHTTP)
	}
	if dependencies.Dashboard != nil && dependencies.Selection != nil {
		dashboard := NewDashboard(dependencies.Dashboard, dependencies.Selection, dependencies.Cursors)
		apiRouter.GET("/dashboard/summary", dashboard.Summary)
		apiRouter.GET("/dashboard/namespace-health", dashboard.NamespaceHealth)
		apiRouter.GET("/dashboard/problems", dashboard.Problems)
		apiRouter.GET("/dashboard/restarts", dashboard.Restarts)
		apiRouter.GET("/dashboard/events", dashboard.Events)
		apiRouter.POST("/dashboard/log-scan", dashboard.LogScan)
		apiRouter.GET("/metrics", dashboard.Metrics)
	}
	if dependencies.Diagnostics != nil && dependencies.Selection != nil {
		apiRouter.GET("/diagnostics", NewDiagnostics(dependencies.Diagnostics, dependencies.Selection).Get)
	}
	if dependencies.Resources != nil && dependencies.Selection != nil {
		resourceHandler := NewResources(dependencies.Resources, dependencies.Preferences, dependencies.Selection, dependencies.Cursors).WithCursorStore(dependencies.CursorStore)
		apiRouter.GET("/resource-discovery", resourceHandler.ResourceDiscovery)
		apiRouter.GET("/dynamic-resources/{group}/{version}/{resource}/{scope}", resourceHandler.DynamicList)
		apiRouter.GET("/dynamic-resources/{group}/{version}/{resource}/{scope}/{namespace}/{name}", resourceHandler.DynamicDetail)
		apiRouter.GET("/dynamic-resources/{group}/{version}/{resource}/{scope}/{namespace}/{name}/yaml", resourceHandler.DynamicYAML)
		apiRouter.GET("/helm/releases/{driver}", resourceHandler.HelmList)
		apiRouter.GET("/helm/releases/{driver}/{namespace}/{name}", resourceHandler.HelmDetail)
		apiRouter.GET("/helm/releases/{driver}/{namespace}/{name}/{format}", resourceHandler.HelmDocument)
		apiRouter.POST("/helm/releases/{driver}/{namespace}/{name}", resourceHandler.HelmApply)
		for _, resource := range resourcecatalog.GatewayResources() {
			apiRouter.GET("/"+resource.Collection, resourceHandler.GatewayList(resource.Collection))
			path := "/" + resource.Collection + "/{name}"
			if resource.Namespaced {
				path = "/" + resource.Collection + "/{namespace}/{name}"
			}
			apiRouter.GET(path, resourceHandler.GatewayDetail(resource.Collection))
		}
		apiRouter.GET("/workloads", resourceHandler.Workloads)
		apiRouter.GET("/workloads/{kind}/{namespace}/{name}", resourceHandler.WorkloadDetail)
		apiRouter.GET("/workloads/deployments/{namespace}/{name}/history", resourceHandler.DeploymentHistory)
		apiRouter.GET("/workloads/{kind}/{namespace}/{name}/yaml", resourceHandler.WorkloadYAML)
		apiRouter.GET("/pods", resourceHandler.Pods)
		apiRouter.GET("/pods/{namespace}/{name}", resourceHandler.PodDetail)
		apiRouter.GET("/pods/{namespace}/{name}/history", resourceHandler.PodHistory)
		apiRouter.GET("/pods/{namespace}/{name}/yaml", resourceHandler.PodYAML)
		apiRouter.GET("/pods/{namespace}/{name}/logs", resourceHandler.PodLogs)
		apiRouter.GET("/image-vulnerabilities", resourceHandler.ImageVulnerabilities)
		apiRouter.GET("/events", resourceHandler.Events)
		apiRouter.GET("/services", resourceHandler.Services)
		apiRouter.GET("/services/{namespace}/{name}", resourceHandler.ServiceDetail)
		apiRouter.GET("/services/{namespace}/{name}/yaml", resourceHandler.ServiceYAML)
		apiRouter.GET("/ingresses", resourceHandler.Ingresses)
		apiRouter.GET("/ingresses/{namespace}/{name}", resourceHandler.IngressDetail)
		apiRouter.GET("/ingresses/{namespace}/{name}/yaml", resourceHandler.IngressYAML)
		apiRouter.GET("/endpoint-slices", resourceHandler.EndpointSlices)
		apiRouter.GET("/endpoint-slices/{namespace}/{name}", resourceHandler.EndpointSliceDetail)
		apiRouter.GET("/endpoint-slices/{namespace}/{name}/yaml", resourceHandler.EndpointSliceYAML)
		apiRouter.GET("/configmaps", resourceHandler.ConfigMaps)
		apiRouter.GET("/configmaps/{namespace}/{name}", resourceHandler.ConfigMapDetail)
		apiRouter.GET("/configmaps/{namespace}/{name}/yaml", resourceHandler.ConfigMapYAML)
		apiRouter.GET("/resources/{collection}/{namespace}/{name}/yaml-diff", resourceHandler.ResourceYAMLDiff)
		apiRouter.GET("/secrets", resourceHandler.Secrets)
		apiRouter.GET("/secrets/{namespace}/{name}", resourceHandler.SecretDetail)
		apiRouter.GET("/secrets/{namespace}/{name}/data", resourceHandler.SecretData)
		apiRouter.GET("/nodes", resourceHandler.Nodes)
		apiRouter.GET("/nodes/{name}", resourceHandler.NodeDetail)
		apiRouter.GET("/nodes/{name}/yaml", resourceHandler.NodeYAML)
		apiRouter.GET("/leases", resourceHandler.Leases)
		apiRouter.GET("/leases/{namespace}/{name}", resourceHandler.LeaseDetail)
		apiRouter.GET("/leases/{namespace}/{name}/yaml", resourceHandler.LeaseYAML)
		apiRouter.GET("/persistent-volumes", resourceHandler.PersistentVolumes)
		apiRouter.GET("/persistent-volumes/{name}", resourceHandler.PersistentVolumeDetail)
		apiRouter.GET("/persistent-volumes/{name}/yaml", resourceHandler.PersistentVolumeYAML)
		apiRouter.GET("/persistent-volume-claims", resourceHandler.PersistentVolumeClaims)
		apiRouter.GET("/persistent-volume-claims/{namespace}/{name}", resourceHandler.PersistentVolumeClaimDetail)
		apiRouter.GET("/persistent-volume-claims/{namespace}/{name}/yaml", resourceHandler.PersistentVolumeClaimYAML)
		apiRouter.GET("/storage-classes", resourceHandler.StorageClasses)
		apiRouter.GET("/storage-classes/{name}", resourceHandler.StorageClassDetail)
		apiRouter.GET("/storage-classes/{name}/yaml", resourceHandler.StorageClassYAML)
		apiRouter.GET("/csi-drivers", resourceHandler.CSIDrivers)
		apiRouter.GET("/csi-drivers/{name}", resourceHandler.CSIDriverDetail)
		apiRouter.GET("/csi-nodes", resourceHandler.CSINodes)
		apiRouter.GET("/csi-nodes/{name}", resourceHandler.CSINodeDetail)
		apiRouter.GET("/volume-attachments", resourceHandler.VolumeAttachments)
		apiRouter.GET("/volume-attachments/{name}", resourceHandler.VolumeAttachmentDetail)
		apiRouter.GET("/namespaces/{name}", resourceHandler.NamespaceDetail)
		apiRouter.GET("/service-accounts", resourceHandler.ServiceAccounts)
		apiRouter.GET("/service-accounts/{namespace}/{name}", resourceHandler.ServiceAccountDetail)
		apiRouter.GET("/resource-quotas", resourceHandler.ResourceQuotas)
		apiRouter.GET("/resource-quotas/{namespace}/{name}", resourceHandler.ResourceQuotaDetail)
		apiRouter.GET("/limit-ranges", resourceHandler.LimitRanges)
		apiRouter.GET("/limit-ranges/{namespace}/{name}", resourceHandler.LimitRangeDetail)
		apiRouter.GET("/hpas", resourceHandler.HPAs)
		apiRouter.GET("/hpas/{namespace}/{name}", resourceHandler.HPADetail)
		apiRouter.GET("/pdbs", resourceHandler.PDBs)
		apiRouter.GET("/pdbs/{namespace}/{name}", resourceHandler.PDBDetail)
		apiRouter.GET("/roles", resourceHandler.Roles)
		apiRouter.GET("/roles/{namespace}/{name}", resourceHandler.RoleDetail)
		apiRouter.GET("/role-bindings", resourceHandler.RoleBindings)
		apiRouter.GET("/role-bindings/{namespace}/{name}", resourceHandler.RoleBindingDetail)
		apiRouter.GET("/network-policies", resourceHandler.NetworkPolicies)
		apiRouter.GET("/network-policies/{namespace}/{name}", resourceHandler.NetworkPolicyDetail)
		apiRouter.GET("/endpoints", resourceHandler.Endpoints)
		apiRouter.GET("/endpoints/{namespace}/{name}", resourceHandler.EndpointsDetail)
		apiRouter.GET("/cluster-roles", resourceHandler.ClusterRoles)
		apiRouter.GET("/cluster-roles/{name}", resourceHandler.ClusterRoleDetail)
		apiRouter.GET("/cluster-role-bindings", resourceHandler.ClusterRoleBindings)
		apiRouter.GET("/cluster-role-bindings/{name}", resourceHandler.ClusterRoleBindingDetail)
		apiRouter.GET("/customresourcedefinitions", resourceHandler.CustomResourceDefinitions)
		apiRouter.GET("/customresourcedefinitions/{name}", resourceHandler.CustomResourceDefinitionDetail)
		apiRouter.GET("/priority-classes", resourceHandler.PriorityClasses)
		apiRouter.GET("/priority-classes/{name}", resourceHandler.PriorityClassDetail)
		apiRouter.GET("/runtime-classes", resourceHandler.RuntimeClasses)
		apiRouter.GET("/runtime-classes/{name}", resourceHandler.RuntimeClassDetail)
		apiRouter.GET("/mutating-webhook-configurations", resourceHandler.MutatingWebhookConfigurations)
		apiRouter.GET("/mutating-webhook-configurations/{name}", resourceHandler.MutatingWebhookConfigurationDetail)
		apiRouter.GET("/validating-webhook-configurations", resourceHandler.ValidatingWebhookConfigurations)
		apiRouter.GET("/validating-webhook-configurations/{name}", resourceHandler.ValidatingWebhookConfigurationDetail)
		apiRouter.GET("/ingress-classes", resourceHandler.IngressClasses)
		apiRouter.GET("/ingress-classes/{name}", resourceHandler.IngressClassDetail)
	}
	if dependencies.Investigation != nil && dependencies.Selection != nil {
		coordinator := diagnostic.NewCoordinator("", time.Now, nil)
		investigation := NewInvestigationWithCoordinator(dependencies.Investigation, dependencies.Selection, coordinator)
		apiRouter.GET("/local-index", investigation.Index)
		apiRouter.GET("/investigation/{kind}/{namespace}/{name}", investigation.Get)
		apiRouter.POST("/investigations", investigation.Diagnose)
		apiRouter.POST("/investigations/environment", investigation.Environment)
		apiRouter.POST("/investigations/environment/start", investigation.EnvironmentStart)
		apiRouter.GET("/investigations/{id}", investigation.RunProgress)
		apiRouter.POST("/investigations/{id}/cancel", investigation.Cancel)
		if dependencies.AIAnalysis != nil {
			aiAnalysis := NewAIAnalysis(coordinator, dependencies.AIAnalysis)
			apiRouter.GET("/investigations/{id}/ai-preview", aiAnalysis.Preview)
			apiRouter.POST("/investigations/{id}/ai-analyze", aiAnalysis.Analyze)
		}
	}
	if dependencies.AISettings != nil {
		aiSettings := NewAISettings(dependencies.AISettings)
		apiRouter.GET("/ai-settings", aiSettings.Status)
		apiRouter.POST("/ai-settings/enable", aiSettings.Enable)
		apiRouter.POST("/ai-settings/disable", aiSettings.Disable)
		apiRouter.POST("/ai-settings/memory-consent", aiSettings.MemoryConsent)
		apiRouter.POST("/ai-settings/credential", aiSettings.StoreCredential)
		apiRouter.POST("/ai-settings/credential/rotate", aiSettings.RotateCredential)
		apiRouter.POST("/ai-settings/credential/remove", aiSettings.RemoveCredentials)
		apiRouter.POST("/ai-settings/reconcile", aiSettings.Reconcile)
	}
	if dependencies.Preferences != nil {
		preferenceHandler := NewResources(nil, dependencies.Preferences, dependencies.Selection, dependencies.Cursors)
		apiRouter.GET("/preferences", preferenceHandler.PreferencesGet)
		apiRouter.PUT("/preferences", preferenceHandler.PreferencesPut)
	}
	if dependencies.Selection != nil && (dependencies.Actions != nil || dependencies.PortForwards != nil || dependencies.Exec != nil) {
		actions := NewActionHandlers(dependencies.Actions, dependencies.PortForwards, dependencies.Exec, dependencies.Selection)
		if dependencies.Actions != nil {
			apiRouter.GET("/resources/{collection}/{namespace}/{name}/yaml", actions.ResourceYAML)
			apiRouter.PUT("/resources/{collection}/{namespace}/{name}/yaml", actions.ResourceYAML)
			apiRouter.DELETE("/resources/{collection}/{namespace}/{name}", actions.ResourceDelete)
			apiRouter.GET("/resources/{collection}/{name}/yaml", actions.ResourceYAML)
			apiRouter.PUT("/resources/{collection}/{name}/yaml", actions.ResourceYAML)
			apiRouter.POST("/workloads/{kind}/{namespace}/{name}/restart", actions.Restart)
			apiRouter.PUT("/workloads/{kind}/{namespace}/{name}/scale", actions.Scale)
			apiRouter.PUT("/workloads/{kind}/{namespace}/{name}/yaml", actions.UpdateDeploymentYAML)
			apiRouter.GET("/workloads/deployments/{namespace}/{name}/rollback", actions.DeploymentRollback)
			apiRouter.POST("/workloads/deployments/{namespace}/{name}/rollback", actions.DeploymentRollback)
			apiRouter.PUT("/workloads/{kind}/{namespace}/{name}/suspend", actions.UpdateCronJobSuspend)
			apiRouter.POST("/workloads/{kind}/{namespace}/{name}/trigger", actions.TriggerCronJob)
			apiRouter.DELETE("/workloads/{kind}/{namespace}/{name}", actions.DeleteWorkload)
			apiRouter.DELETE("/pods/{namespace}/{name}", actions.DeletePod)
			apiRouter.POST("/bulk-delete/preview", actions.BulkDeletePreview)
			apiRouter.POST("/bulk-delete", actions.BulkDeleteStart)
			apiRouter.GET("/bulk-delete/{id}", actions.BulkDeleteStatus)
			apiRouter.POST("/bulk-delete/{id}/cancel", actions.BulkDeleteCancel)
		}
		if dependencies.PortForwards != nil {
			apiRouter.POST("/pods/{namespace}/{name}/port-forward", actions.CreatePortForward)
			apiRouter.POST("/services/{namespace}/{name}/port-forward", actions.CreateServicePortForward)
			apiRouter.GET("/port-forwards", actions.ListPortForwards)
			apiRouter.DELETE("/port-forwards/{id}", actions.ClosePortForward)
		}
		if dependencies.Exec != nil {
			apiRouter.POST("/pods/{namespace}/{name}/exec", actions.CreateExecTicket)
		}
	}
}

// NewAPIFallback keeps reserved API paths out of the SPA while preserving the
// public JSON error contract. It is registered as a method-agnostic fallback,
// after which the ServeMux still gives the concrete method routes precedence.
func NewAPIFallback() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if allow, known := allowedMethods(r.URL.Path); known {
			w.Header().Set("Allow", allow)
			api.WriteError(w, r, api.NewHTTPError(
				http.StatusMethodNotAllowed,
				api.CodeMethodNotAllowed,
				"The HTTP method is not allowed for this API route.",
				nil,
				nil,
			))
			return
		}
		api.WriteError(w, r, api.NewHTTPError(
			http.StatusNotFound,
			api.CodeNotFound,
			"The requested API route was not found.",
			nil,
			nil,
		))
	})
}

func allowedMethods(path string) (string, bool) {
	if path == apiPrefix+"/resource-discovery" {
		return "GET, HEAD", true
	}
	if strings.HasPrefix(path, apiPrefix+"/dynamic-resources/") {
		parts := strings.Split(strings.TrimPrefix(path, apiPrefix+"/dynamic-resources/"), "/")
		return "GET, HEAD", len(parts) == 4 || len(parts) == 6 || len(parts) == 7 && parts[6] == "yaml"
	}
	if strings.HasPrefix(path, apiPrefix+"/helm/releases/") {
		parts := strings.Split(strings.TrimPrefix(path, apiPrefix+"/"), "/")
		if len(parts) == 3 {
			return "GET, HEAD", true
		}
		if len(parts) == 5 {
			return "GET, HEAD, POST", true
		}
		if len(parts) == 6 {
			return "GET, HEAD", true
		}
	}
	for _, resource := range resourcecatalog.GatewayResources() {
		if path == apiPrefix+"/"+resource.Collection {
			return "GET, HEAD", true
		}
	}
	switch path {
	case statusPath, sessionPath, profilesPath, profilePath, apiPrefix + "/releases/latest",
		apiPrefix + "/contexts", apiPrefix + "/namespaces", apiPrefix + "/permissions",
		apiPrefix + "/dashboard/summary", apiPrefix + "/dashboard/namespace-health",
		apiPrefix + "/dashboard/problems",
		apiPrefix + "/dashboard/restarts", apiPrefix + "/dashboard/events", apiPrefix + "/metrics",
		apiPrefix + "/diagnostics", apiPrefix + "/local-index", apiPrefix + "/image-vulnerabilities",
		apiPrefix + "/port-forwards", apiPrefix + "/workloads", apiPrefix + "/pods",
		apiPrefix + "/events", apiPrefix + "/services", apiPrefix + "/ingresses",
		apiPrefix + "/endpoint-slices", apiPrefix + "/configmaps", apiPrefix + "/secrets",
		apiPrefix + "/nodes", apiPrefix + "/leases",
		apiPrefix + "/persistent-volumes", apiPrefix + "/persistent-volume-claims",
		apiPrefix + "/storage-classes", apiPrefix + "/csi-drivers", apiPrefix + "/csi-nodes",
		apiPrefix + "/volume-attachments", apiPrefix + "/service-accounts",
		apiPrefix + "/resource-quotas", apiPrefix + "/limit-ranges", apiPrefix + "/hpas", apiPrefix + "/pdbs",
		apiPrefix + "/roles", apiPrefix + "/role-bindings", apiPrefix + "/network-policies", apiPrefix + "/endpoints",
		apiPrefix + "/cluster-roles", apiPrefix + "/cluster-role-bindings",
		apiPrefix + "/customresourcedefinitions", apiPrefix + "/priority-classes", apiPrefix + "/runtime-classes",
		apiPrefix + "/mutating-webhook-configurations", apiPrefix + "/validating-webhook-configurations",
		apiPrefix + "/ingress-classes":
		return "GET, HEAD", true
	case apiPrefix + "/preferences":
		return "GET, HEAD, PUT", true
	case apiPrefix + "/stream":
		return "GET", true
	case apiPrefix + "/cluster/profiles/import", apiPrefix + "/contexts/select", apiPrefix + "/namespace-scopes/validate", apiPrefix + "/dashboard/log-scan":
		return "POST", true
	case apiPrefix + "/ai-settings":
		return "GET, HEAD", true
	case apiPrefix + "/ai-settings/enable", apiPrefix + "/ai-settings/disable", apiPrefix + "/ai-settings/memory-consent",
		apiPrefix + "/ai-settings/credential", apiPrefix + "/ai-settings/credential/rotate",
		apiPrefix + "/ai-settings/credential/remove", apiPrefix + "/ai-settings/reconcile":
		return "POST", true
	case apiPrefix + "/namespace-scopes":
		return "GET, HEAD, POST", true
	case apiPrefix + "/bulk-delete", apiPrefix + "/bulk-delete/preview":
		return "POST", true
	}
	if rest, ok := strings.CutPrefix(path, apiPrefix+"/bulk-delete/"); ok {
		parts := strings.Split(rest, "/")
		switch {
		case len(parts) == 1 && parts[0] != "":
			return "GET, HEAD", true
		case len(parts) == 2 && parts[0] != "" && parts[1] == "cancel":
			return "POST", true
		}
		return "", false
	}
	if id, ok := strings.CutPrefix(path, profilesPath+"/"); ok {
		return "DELETE", id != "" && !strings.Contains(id, "/")
	}
	if actionAllow, actionKnown := actionAllowedMethods(path); actionKnown {
		if resourceAllow, resourceKnown := resourceAllowedMethods(path); resourceKnown {
			return mergeAllowMethods(actionAllow, resourceAllow), true
		}
		return actionAllow, true
	}
	if allow, known := resourceAllowedMethods(path); known {
		return allow, true
	}
	investigationPrefix := apiPrefix + "/investigation/"
	if strings.HasPrefix(path, investigationPrefix) {
		parts := strings.Split(strings.TrimPrefix(path, investigationPrefix), "/")
		return "GET, HEAD", len(parts) == 3 && parts[0] != "" && parts[1] != "" && parts[2] != ""
	}
	investigationsPrefix := apiPrefix + "/investigations/"
	if strings.HasPrefix(path, investigationsPrefix) {
		parts := strings.Split(strings.TrimPrefix(path, investigationsPrefix), "/")
		if len(parts) == 2 && parts[0] != "" {
			switch parts[1] {
			case "ai-preview":
				return "GET, HEAD", true
			case "ai-analyze", "cancel":
				return "POST", true
			}
		}
		return "", false
	}
	prefix := apiPrefix + "/namespace-scopes/"
	if !strings.HasPrefix(path, prefix) {
		return "", false
	}
	remainder := strings.TrimPrefix(path, prefix)
	if remainder == "" || strings.Contains(remainder, "/") && !strings.HasSuffix(remainder, "/select") {
		return "", false
	}
	if strings.HasSuffix(remainder, "/select") {
		id := strings.TrimSuffix(remainder, "/select")
		return "POST", id != "" && !strings.Contains(id, "/")
	}
	return "GET, HEAD, PUT, DELETE", true
}

func resourceAllowedMethods(path string) (string, bool) {
	for _, resource := range resourcecatalog.GatewayResources() {
		parts := strings.Split(strings.TrimPrefix(path, apiPrefix+"/"), "/")
		count := 2
		if resource.Namespaced {
			count = 3
		}
		if len(parts) == count && parts[0] == resource.Collection {
			return "GET, HEAD", true
		}
	}
	if !strings.HasPrefix(path, apiPrefix+"/") {
		return "", false
	}
	parts := strings.Split(strings.TrimPrefix(path, apiPrefix+"/"), "/")
	for _, part := range parts {
		if part == "" {
			return "", false
		}
	}
	switch {
	case (len(parts) == 4 || len(parts) == 5) && parts[0] == "resources" && parts[len(parts)-1] == "yaml":
		return "GET, HEAD", true
	case len(parts) == 4 && parts[0] == "resources" && parts[3] != "yaml":
		return "DELETE", true
	case len(parts) == 4 && parts[0] == "workloads":
		return "GET, HEAD", true
	case len(parts) == 5 && parts[0] == "workloads" && parts[1] == "deployments" && parts[4] == "history":
		return "GET, HEAD", true
	case len(parts) == 5 && parts[0] == "workloads" && parts[4] == "yaml":
		if parts[1] == "deployments" {
			return "GET, HEAD, PUT", true
		}
		return "GET, HEAD", true
	case len(parts) == 4 && parts[0] == "secrets" && parts[3] == "data":
		return "GET, HEAD", true
	case len(parts) == 3 && parts[0] == "pods":
		return "GET, HEAD", true
	case len(parts) == 4 && parts[0] == "pods" && (parts[3] == "yaml" || parts[3] == "logs" || parts[3] == "history"):
		return "GET, HEAD", true
	case len(parts) == 5 && parts[0] == "pods" && parts[3] == "logs" && parts[4] == "stream":
		return "GET", true
	case len(parts) == 3 && (parts[0] == "services" || parts[0] == "ingresses" || parts[0] == "endpoint-slices" || parts[0] == "configmaps" || parts[0] == "secrets" || parts[0] == "leases" || parts[0] == "persistent-volume-claims" || parts[0] == "service-accounts" || parts[0] == "resource-quotas" || parts[0] == "limit-ranges" || parts[0] == "hpas" || parts[0] == "pdbs" || parts[0] == "roles" || parts[0] == "role-bindings" || parts[0] == "network-policies" || parts[0] == "endpoints"):
		return "GET, HEAD", true
	case len(parts) == 4 && parts[3] == "yaml" && (parts[0] == "services" || parts[0] == "ingresses" || parts[0] == "endpoint-slices" || parts[0] == "configmaps"):
		return "GET, HEAD", true
	case len(parts) == 2 && parts[0] == "nodes":
		return "GET, HEAD", true
	case len(parts) == 3 && parts[0] == "nodes" && parts[2] == "yaml":
		return "GET, HEAD", true
	case len(parts) == 2 && clusterNameRoutes[parts[0]]:
		return "GET, HEAD", true
	case len(parts) == 3 && parts[2] == "yaml" && clusterYAMLRoutes[parts[0]]:
		return "GET, HEAD", true
	case len(parts) == 4 && parts[3] == "yaml" && (parts[0] == "leases" || parts[0] == "persistent-volume-claims"):
		return "GET, HEAD", true
	default:
		return "", false
	}
}

// clusterNameRoutes are cluster-scoped detail collections ({collection}/{name}).
var clusterNameRoutes = map[string]bool{
	"nodes": true, "persistent-volumes": true, "storage-classes": true,
	"csi-drivers": true, "csi-nodes": true, "volume-attachments": true,
	"namespaces": true, "cluster-roles": true, "cluster-role-bindings": true,
	"customresourcedefinitions": true, "priority-classes": true,
	"runtime-classes": true, "mutating-webhook-configurations": true,
	"validating-webhook-configurations": true, "ingress-classes": true,
}

// clusterYAMLRoutes are the cluster-scoped collections with a YAML action.
var clusterYAMLRoutes = map[string]bool{
	"nodes": true, "persistent-volumes": true, "storage-classes": true,
}

func mergeAllowMethods(left, right string) string {
	seen := map[string]bool{}
	result := []string{}
	for _, group := range []string{left, right} {
		for _, method := range strings.Split(group, ", ") {
			if method != "" && !seen[method] {
				seen[method] = true
				result = append(result, method)
			}
		}
	}
	return strings.Join(result, ", ")
}

func actionAllowedMethods(path string) (string, bool) {
	if !strings.HasPrefix(path, apiPrefix+"/") {
		return "", false
	}
	parts := strings.Split(strings.TrimPrefix(path, apiPrefix+"/"), "/")
	for _, part := range parts {
		if part == "" {
			return "", false
		}
	}
	switch {
	case len(parts) == 5 && parts[0] == "workloads" && parts[4] == "restart":
		return "POST", true
	case len(parts) == 5 && parts[0] == "workloads" && parts[1] == "deployments" && parts[4] == "rollback":
		return "GET, HEAD, POST", true
	case len(parts) == 5 && parts[0] == "workloads" && parts[4] == "scale":
		return "PUT", true
	case len(parts) == 5 && parts[0] == "workloads" && parts[4] == "suspend":
		return "PUT", true
	case len(parts) == 5 && parts[0] == "workloads" && parts[4] == "trigger":
		return "POST", true
	case (len(parts) == 4 || len(parts) == 5) && parts[0] == "resources" && parts[len(parts)-1] == "yaml":
		return "PUT", true
	case len(parts) == 4 && parts[0] == "workloads":
		return "DELETE", true
	case len(parts) == 3 && parts[0] == "pods":
		return "DELETE", true
	case len(parts) == 4 && parts[0] == "pods" && parts[3] == "port-forward":
		return "POST", true
	case len(parts) == 4 && parts[0] == "services" && parts[3] == "port-forward":
		return "POST", true
	case len(parts) == 4 && parts[0] == "pods" && parts[3] == "exec":
		return "POST", true
	case len(parts) == 2 && parts[0] == "port-forwards":
		return "DELETE", true
	case len(parts) == 3 && parts[0] == "exec" && parts[2] == "stream":
		return "GET", true
	default:
		return "", false
	}
}

func writeEnvelope(w http.ResponseWriter, value any) error {
	return json.NewEncoder(w).Encode(value)
}
