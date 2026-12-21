package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/fvmoraes/kubepeep/internal/api"
	"github.com/fvmoraes/kubepeep/internal/services/diagnostic"
	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	resourcecore "github.com/fvmoraes/kubepeep/internal/services/resources"
	"k8s.io/apimachinery/pkg/util/validation"
)

type InvestigationService interface {
	Investigation(generation, kind, namespace, name string, expectedNamespaces []string) resourcecore.Investigation
	LocalIndex(generation string, expectedNamespaces []string) resourcecore.LocalIndexSnapshot
}

type InvestigationHandler struct {
	service     InvestigationService
	selection   SelectionReader
	coordinator *diagnostic.Coordinator
}

func NewInvestigation(service InvestigationService, selection SelectionReader) *InvestigationHandler {
	return NewInvestigationWithCoordinator(service, selection, diagnostic.NewCoordinator("", time.Now, nil))
}

// NewInvestigationWithCoordinator builds the handler over a shared coordinator so
// the AI analysis flow can read the same local runs.
func NewInvestigationWithCoordinator(service InvestigationService, selection SelectionReader, coordinator *diagnostic.Coordinator) *InvestigationHandler {
	return &InvestigationHandler{service: service, selection: selection, coordinator: coordinator}
}

func (handler *InvestigationHandler) Get(w http.ResponseWriter, r *http.Request) {
	if handler == nil || handler.service == nil || handler.selection == nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "The local investigation index is unavailable.", nil, nil))
		return
	}
	if r.URL.RawQuery != "" {
		api.WriteError(w, r, api.NewHTTPError(http.StatusBadRequest, api.CodeValidationFailed, "The investigation endpoint does not accept query parameters.", nil, nil))
		return
	}
	binding, resolution := handler.selection.Snapshot()
	if binding.Generation == "" {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "The local investigation index is unavailable.", nil, nil))
		return
	}
	kind, namespace, name := strings.TrimSpace(r.PathValue("kind")), strings.TrimSpace(r.PathValue("namespace")), strings.TrimSpace(r.PathValue("name"))
	if !investigationKind(kind) || len(validation.IsDNS1123Subdomain(namespace)) > 0 || len(validation.IsDNS1123Subdomain(name)) > 0 || !investigationInScope(resolution.Namespaces, namespace) {
		api.WriteError(w, r, api.NewHTTPError(http.StatusBadRequest, api.CodeValidationFailed, "The investigation target is invalid or outside the active namespace scope.", nil, nil))
		return
	}
	value := handler.service.Investigation(binding.Generation, kind, namespace, name, resolution.Namespaces)
	handler.writeCurrent(w, r, binding, value)
}

func (handler *InvestigationHandler) Index(w http.ResponseWriter, r *http.Request) {
	if handler == nil || handler.service == nil || handler.selection == nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "The local resource index is unavailable.", nil, nil))
		return
	}
	binding, resolution := handler.selection.Snapshot()
	if binding.Generation == "" {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "The local resource index is unavailable.", nil, nil))
		return
	}
	if r.URL.RawQuery != "" {
		api.WriteError(w, r, api.NewHTTPError(http.StatusBadRequest, api.CodeValidationFailed, "The local index endpoint does not accept query parameters.", nil, nil))
		return
	}
	handler.writeCurrent(w, r, binding, handler.service.LocalIndex(binding.Generation, resolution.Namespaces))
}

// investigationBodyLimit bounds the local investigation control body. The
// payload is only a validated target; no free text or provider arguments.
const investigationBodyLimit int64 = 4 << 10

type diagnoseRequest struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// diagnoseResponse preserves the seven investigation groups and adds the local
// run (state, opaque id, revision and the six-state findings scoped to the
// target neighborhood). Both come from the cached local index, so opening the
// expanded investigation performs no extra Kubernetes read.
type diagnoseResponse struct {
	Investigation resourcecore.Investigation `json:"investigation"`
	Run           diagnostic.Run             `json:"run"`
}

// Diagnose runs the local Resource investigation: the existing seven groups
// plus a deterministic run whose findings are scoped to the target's two-hop
// neighborhood. It is a local control (POST) protected by the shared browser
// security chain; it never mutates Kubernetes and never reads beyond the cache.
func (handler *InvestigationHandler) Diagnose(w http.ResponseWriter, r *http.Request) {
	if handler == nil || handler.service == nil || handler.selection == nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "The local investigation index is unavailable.", nil, nil))
		return
	}
	var request diagnoseRequest
	if err := api.DecodeStrict(w, r, &request, investigationBodyLimit); err != nil {
		api.WriteError(w, r, err)
		return
	}
	binding, resolution := handler.selection.Snapshot()
	if binding.Generation == "" {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "The local investigation index is unavailable.", nil, nil))
		return
	}
	kind, namespace, name := strings.TrimSpace(request.Kind), strings.TrimSpace(request.Namespace), strings.TrimSpace(request.Name)
	if !investigationKind(kind) || len(validation.IsDNS1123Subdomain(namespace)) > 0 || len(validation.IsDNS1123Subdomain(name)) > 0 || !investigationInScope(resolution.Namespaces, namespace) {
		api.WriteError(w, r, api.NewHTTPError(http.StatusBadRequest, api.CodeValidationFailed, "The investigation target is invalid or outside the active namespace scope.", nil, nil))
		return
	}
	index := handler.service.LocalIndex(binding.Generation, resolution.Namespaces)
	investigation := index.Investigate(kind, namespace, name)
	handler.coordinator.DiscardGeneration(binding.Generation)
	run, err := handler.coordinator.Start(diagnostic.RunTarget{Kind: kind, Namespace: namespace, Name: name}, binding.Context, binding.ClusterProfileID, index, investigation, diagnostic.Budget{})
	if err != nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusBadRequest, api.CodeValidationFailed, "The investigation run could not be started.", nil, nil))
		return
	}
	handler.writeCurrent(w, r, binding, diagnoseResponse{Investigation: investigation, Run: *run})
}

// Cancel idempotently cancels a local run. A terminal or unknown run yields 409
// so the caller knows nothing changed; cancellation never recovers sent bytes.
func (handler *InvestigationHandler) Cancel(w http.ResponseWriter, r *http.Request) {
	if handler == nil || handler.selection == nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "The local investigation index is unavailable.", nil, nil))
		return
	}
	binding, _ := handler.selection.Snapshot()
	if binding.Generation == "" {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "The local investigation index is unavailable.", nil, nil))
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		api.WriteError(w, r, api.NewHTTPError(http.StatusBadRequest, api.CodeValidationFailed, "The investigation run id is required.", nil, nil))
		return
	}
	handler.coordinator.DiscardGeneration(binding.Generation)
	if !handler.coordinator.Cancel(id) {
		api.WriteError(w, r, api.NewHTTPError(http.StatusConflict, api.CodeGenerationChanged, "The investigation run is already terminal or unknown.", nil, nil))
		return
	}
	run, _ := handler.coordinator.Get(id)
	handler.writeCurrent(w, r, binding, run)
}

// Environment starts a domain-aggregated local investigation over the cached
// index. It is a local control (POST) protected by the shared browser security
// chain; this increment reads only the cache, never extra Kubernetes objects.
func (handler *InvestigationHandler) Environment(w http.ResponseWriter, r *http.Request) {
	if handler == nil || handler.service == nil || handler.selection == nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "The local investigation index is unavailable.", nil, nil))
		return
	}
	binding, resolution := handler.selection.Snapshot()
	if binding.Generation == "" {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "The local investigation index is unavailable.", nil, nil))
		return
	}
	index := handler.service.LocalIndex(binding.Generation, resolution.Namespaces)
	handler.coordinator.DiscardGeneration(binding.Generation)
	run, err := handler.coordinator.StartEnvironment(binding.Context, binding.ClusterProfileID, index, diagnostic.Budget{})
	if err != nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusInternalServerError, api.CodeInternal, "The environment investigation could not be started.", nil, nil))
		return
	}
	handler.writeCurrent(w, r, binding, *run)
}

// collectorProvider is an optional capability of the investigation service: it
// supplies the authorized async Environment collector bound to a fixed selection.
// Services without it keep the synchronous local Environment behavior.
type collectorProvider interface {
	EnvironmentCollector(binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution) diagnostic.Collector
}

// EnvironmentStart starts an async Environment collection beyond the cache. It
// returns the queued run immediately (opaque ID); the collection runs in the
// background bounded by the operation budget and deadline, cancellable and fenced
// by the selection generation. It is a local control (POST) protected by the
// shared browser security chain; it never mutates Kubernetes. The collection
// outlives the request, so it is never bound to the request context.
func (handler *InvestigationHandler) EnvironmentStart(w http.ResponseWriter, r *http.Request) {
	if handler == nil || handler.service == nil || handler.selection == nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "The local investigation index is unavailable.", nil, nil))
		return
	}
	provider, ok := handler.service.(collectorProvider)
	if !ok {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "The environment collector is unavailable.", nil, nil))
		return
	}
	binding, resolution := handler.selection.Snapshot()
	if binding.Generation == "" {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "The local investigation index is unavailable.", nil, nil))
		return
	}
	index := handler.service.LocalIndex(binding.Generation, resolution.Namespaces)
	handler.coordinator.DiscardGeneration(binding.Generation)
	collector := provider.EnvironmentCollector(binding, resolution)
	run, err := handler.coordinator.StartEnvironmentAsync(context.Background(), binding.Context, binding.ClusterProfileID, index, collector, diagnostic.Budget{})
	if err != nil {
		if errors.Is(err, diagnostic.ErrCollectionBusy) {
			api.WriteError(w, r, api.NewHTTPError(http.StatusTooManyRequests, api.CodeRateLimited, "An investigation collection is already active; cancel it or narrow the scope.", nil, nil))
			return
		}
		api.WriteError(w, r, api.NewHTTPError(http.StatusInternalServerError, api.CodeInternal, "The environment collection could not be started.", nil, nil))
		return
	}
	handler.writeCurrentStatus(w, r, binding, run, http.StatusAccepted)
}

// RunProgress returns a snapshot of an async run (state, revision, progress and
// findings) for bounded local polling. The revision lets the client detect delta;
// no cluster polling happens here. An expired or discarded run yields 410.
func (handler *InvestigationHandler) RunProgress(w http.ResponseWriter, r *http.Request) {
	if handler == nil || handler.selection == nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "The local investigation index is unavailable.", nil, nil))
		return
	}
	if r.URL.RawQuery != "" {
		api.WriteError(w, r, api.NewHTTPError(http.StatusBadRequest, api.CodeValidationFailed, "The investigation progress endpoint does not accept query parameters.", nil, nil))
		return
	}
	binding, _ := handler.selection.Snapshot()
	if binding.Generation == "" {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "The local investigation index is unavailable.", nil, nil))
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		api.WriteError(w, r, api.NewHTTPError(http.StatusBadRequest, api.CodeValidationFailed, "The investigation run id is required.", nil, nil))
		return
	}
	handler.coordinator.DiscardGeneration(binding.Generation)
	run, ok := handler.coordinator.Get(id)
	if !ok {
		api.WriteError(w, r, api.NewHTTPError(http.StatusGone, api.CodeGenerationChanged, "The investigation run expired or was discarded.", nil, nil))
		return
	}
	handler.writeCurrent(w, r, binding, run)
}

func (handler *InvestigationHandler) writeCurrent(w http.ResponseWriter, r *http.Request, binding namespaces.SelectionBinding, value any) {
	handler.writeCurrentStatus(w, r, binding, value, http.StatusOK)
}

func (handler *InvestigationHandler) writeCurrentStatus(w http.ResponseWriter, r *http.Request, binding namespaces.SelectionBinding, value any, status int) {
	payload, err := json.Marshal(value)
	if err != nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusInternalServerError, api.CodeInternal, "The investigation response could not be encoded.", nil, err))
		return
	}
	write := func() {
		noStore(w)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(status)
		_, _ = w.Write(payload)
	}
	if fenced, ok := handler.selection.(interface {
		IfCurrent(namespaces.SelectionBinding, func()) bool
	}); ok {
		if !fenced.IfCurrent(binding, write) {
			api.WriteError(w, r, api.NewHTTPError(http.StatusConflict, api.CodeGenerationChanged, "The active selection changed before the investigation was published.", nil, nil))
		}
		return
	}
	current, _ := handler.selection.Snapshot()
	if !sameSelectionBinding(current, binding) {
		api.WriteError(w, r, api.NewHTTPError(http.StatusConflict, api.CodeGenerationChanged, "The active selection changed before the investigation was published.", nil, nil))
		return
	}
	write()
}

func investigationKind(value string) bool {
	switch strings.ToLower(value) {
	case "pod", "deployment", "replicaset", "statefulset", "daemonset", "job", "cronjob":
		return true
	default:
		return false
	}
}

func investigationInScope(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
