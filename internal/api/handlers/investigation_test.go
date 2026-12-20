package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fvmoraes/kubepeep/internal/services/dashboard"
	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	resourcecore "github.com/fvmoraes/kubepeep/internal/services/resources"
)

type investigationServiceStub struct {
	index resourcecore.LocalIndexSnapshot
}

func (stub investigationServiceStub) Investigation(generation, kind, namespace, name string, _ []string) resourcecore.Investigation {
	return stub.index.Investigate(kind, namespace, name)
}

func (stub investigationServiceStub) LocalIndex(generation string, _ []string) resourcecore.LocalIndexSnapshot {
	value := stub.index
	value.Generation = generation
	return value
}

type diagnosticsServiceStub struct{}

func (diagnosticsServiceStub) Diagnostics(_ context.Context, binding namespaces.SelectionBinding, _ namespaces.ScopeResolution) dashboard.DiagnosticsDTO {
	return dashboard.DiagnosticsDTO{Generation: binding.Generation, Complete: true, Errors: []dashboard.PartialError{}}
}

func phaseFiveSelection() *dashboardSelectionStub {
	return &dashboardSelectionStub{
		binding:    namespaces.SelectionBinding{ClusterProfileID: 1, Context: "dev", Generation: "gen-5"},
		resolution: namespaces.ScopeResolution{ScopeName: "portal", ScopeSource: "saved", Namespaces: []string{"portal"}},
	}
}

func TestInvestigationHandlersFenceGenerationAndScope(t *testing.T) {
	t.Parallel()
	selection := phaseFiveSelection()
	service := investigationServiceStub{index: resourcecore.LocalIndexSnapshot{Resources: []resourcecore.IndexedResource{{Kind: "Pod", Namespace: "portal", Name: "portal-api"}}}}
	handler := NewInvestigation(service, selection)

	indexResponse := httptest.NewRecorder()
	handler.Index(indexResponse, httptest.NewRequest(http.MethodGet, "/api/v1/local-index", nil))
	if indexResponse.Code != http.StatusOK || indexResponse.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("index status=%d headers=%v body=%s", indexResponse.Code, indexResponse.Header(), indexResponse.Body.String())
	}
	var index resourcecore.LocalIndexSnapshot
	if err := json.Unmarshal(indexResponse.Body.Bytes(), &index); err != nil || index.Generation != "gen-5" {
		t.Fatalf("index=%#v err=%v", index, err)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/v1/investigation/Pod/portal/portal-api", nil)
	request.SetPathValue("kind", "Pod")
	request.SetPathValue("namespace", "portal")
	request.SetPathValue("name", "portal-api")
	response := httptest.NewRecorder()
	handler.Get(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("investigation status=%d body=%s", response.Code, response.Body.String())
	}

	outside := httptest.NewRequest(http.MethodGet, "/api/v1/investigation/Pod/other/api", nil)
	outside.SetPathValue("kind", "Pod")
	outside.SetPathValue("namespace", "other")
	outside.SetPathValue("name", "api")
	outsideResponse := httptest.NewRecorder()
	handler.Get(outsideResponse, outside)
	if outsideResponse.Code != http.StatusBadRequest {
		t.Fatalf("out-of-scope status=%d body=%s", outsideResponse.Code, outsideResponse.Body.String())
	}

	selection.rejectFence = true
	fenced := httptest.NewRecorder()
	handler.Index(fenced, httptest.NewRequest(http.MethodGet, "/api/v1/local-index", nil))
	if fenced.Code != http.StatusConflict {
		t.Fatalf("fenced status=%d body=%s", fenced.Code, fenced.Body.String())
	}
}

func TestDiagnosticsPublishesGenerationAndRejectsQueries(t *testing.T) {
	t.Parallel()
	handler := NewDiagnostics(diagnosticsServiceStub{}, phaseFiveSelection())
	response := httptest.NewRecorder()
	handler.Get(response, httptest.NewRequest(http.MethodGet, "/api/v1/diagnostics", nil))
	if response.Code != http.StatusOK || !json.Valid(response.Body.Bytes()) {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	var value dashboard.DiagnosticsDTO
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil || value.Generation != "gen-5" {
		t.Fatalf("diagnostics=%#v err=%v", value, err)
	}

	invalid := httptest.NewRecorder()
	handler.Get(invalid, httptest.NewRequest(http.MethodGet, "/api/v1/diagnostics?namespace=portal", nil))
	if invalid.Code != http.StatusBadRequest {
		t.Fatalf("query status=%d body=%s", invalid.Code, invalid.Body.String())
	}
}

func TestNilPhaseFiveHandlersReturnUnavailable(t *testing.T) {
	t.Parallel()
	for _, invoke := range []func(http.ResponseWriter, *http.Request){
		(*InvestigationHandler)(nil).Get,
		(*InvestigationHandler)(nil).Index,
		(*DiagnosticsHandler)(nil).Get,
	} {
		response := httptest.NewRecorder()
		invoke(response, httptest.NewRequest(http.MethodGet, "/api/v1/phase-five", nil))
		if response.Code != http.StatusServiceUnavailable {
			t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
		}
	}
}

type countingInvestigationService struct {
	index              resourcecore.LocalIndexSnapshot
	localIndexCalls    int
	investigationCalls int
}

func (stub *countingInvestigationService) Investigation(generation, kind, namespace, name string, _ []string) resourcecore.Investigation {
	stub.investigationCalls++
	return stub.index.Investigate(kind, namespace, name)
}

func (stub *countingInvestigationService) LocalIndex(generation string, _ []string) resourcecore.LocalIndexSnapshot {
	stub.localIndexCalls++
	value := stub.index
	value.Generation = generation
	return value
}

func diagnosePOST(body string) *http.Request {
	return httptest.NewRequest(http.MethodPost, "/api/v1/investigations", strings.NewReader(body))
}

func TestDiagnoseReturnsGroupsAndFindingsFromCachedIndexWithoutExtraReads(t *testing.T) {
	t.Parallel()
	desired, available := int64(3), int64(0)
	service := &countingInvestigationService{index: resourcecore.LocalIndexSnapshot{
		Coverage: []resourcecore.IndexCoverage{
			{Topic: resourcecore.TopicWorkloads, State: resourcecore.CacheStateFresh, Complete: true},
			{Topic: resourcecore.TopicPods, State: resourcecore.CacheStateFresh, Complete: true},
		},
		Resources:  []resourcecore.IndexedResource{{Kind: "Deployment", Namespace: "portal", Name: "api", UID: "uid-api"}},
		Workloads:  []resourcecore.WorkloadDTO{{Namespace: "portal", Kind: "Deployment", Name: "api", UID: "uid-api", Desired: &desired, Available: &available}},
		ConfigMaps: []resourcecore.ConfigMapListDTO{{Namespace: "portal", Name: "unused", UID: "uid-cm"}},
	}}
	handler := NewInvestigation(service, phaseFiveSelection())
	response := httptest.NewRecorder()
	handler.Diagnose(response, diagnosePOST(`{"kind":"Deployment","namespace":"portal","name":"api"}`))
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status=%d headers=%v body=%s", response.Code, response.Header(), response.Body.String())
	}
	var value diagnoseResponse
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
		t.Fatalf("decode: %v body=%s", err, response.Body.String())
	}
	if value.Investigation.Target.UID != "uid-api" {
		t.Fatalf("target must carry UID: %#v", value.Investigation.Target)
	}
	if value.Run.State != "complete" || value.Run.ID == "" || value.Run.Generation != "gen-5" {
		t.Fatalf("run must complete with an opaque id and binding: %#v", value.Run)
	}
	// Neighborhood scoping keeps the target's W2 finding; the unreferenced
	// ConfigMap orphan is outside the two hops and excluded.
	if len(value.Run.Findings) != 1 || value.Run.Findings[0].Subject.Name != "api" || value.Run.Findings[0].Rule != "W2" {
		t.Fatalf("expected the neighborhood-scoped W2 finding: %#v", value.Run.Findings)
	}
	for _, finding := range value.Run.Findings {
		if finding.Subject.Namespace != "portal" {
			t.Fatalf("finding outside target namespace: %#v", finding)
		}
	}
	// Cost parity: a single cached index build, no extra Kubernetes read and no
	// second investigation pass through the service.
	if service.localIndexCalls != 1 || service.investigationCalls != 0 {
		t.Fatalf("localIndex=%d investigation=%d, want 1 and 0", service.localIndexCalls, service.investigationCalls)
	}
}

func TestDiagnoseValidatesTargetScopeAndGeneration(t *testing.T) {
	t.Parallel()
	service := investigationServiceStub{index: resourcecore.LocalIndexSnapshot{Resources: []resourcecore.IndexedResource{{Kind: "Pod", Namespace: "portal", Name: "portal-api"}}}}
	selection := phaseFiveSelection()
	handler := NewInvestigation(service, selection)

	for _, body := range []string{
		`{"kind":"Pod","namespace":"other","name":"api"}`,
		`{"kind":"Secret","namespace":"portal","name":"api"}`,
		`{"kind":"Pod","namespace":"portal","name":"api","extra":true}`,
	} {
		response := httptest.NewRecorder()
		handler.Diagnose(response, diagnosePOST(body))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("body=%s status=%d, want 400", body, response.Code)
		}
	}

	selection.rejectFence = true
	fenced := httptest.NewRecorder()
	handler.Diagnose(fenced, diagnosePOST(`{"kind":"Pod","namespace":"portal","name":"portal-api"}`))
	if fenced.Code != http.StatusConflict {
		t.Fatalf("fenced status=%d body=%s", fenced.Code, fenced.Body.String())
	}
}

func TestNilDiagnoseReturnsUnavailable(t *testing.T) {
	t.Parallel()
	response := httptest.NewRecorder()
	(*InvestigationHandler)(nil).Diagnose(response, diagnosePOST(`{"kind":"Pod","namespace":"portal","name":"api"}`))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestCancelTerminalOrUnknownRunConflicts(t *testing.T) {
	t.Parallel()
	desired, available := int64(3), int64(0)
	service := investigationServiceStub{index: resourcecore.LocalIndexSnapshot{
		Coverage:  []resourcecore.IndexCoverage{{Topic: resourcecore.TopicWorkloads, State: resourcecore.CacheStateFresh, Complete: true}},
		Resources: []resourcecore.IndexedResource{{Kind: "Deployment", Namespace: "portal", Name: "api", UID: "uid-api"}},
		Workloads: []resourcecore.WorkloadDTO{{Namespace: "portal", Kind: "Deployment", Name: "api", UID: "uid-api", Desired: &desired, Available: &available}},
	}}
	handler := NewInvestigation(service, phaseFiveSelection())
	started := httptest.NewRecorder()
	handler.Diagnose(started, diagnosePOST(`{"kind":"Deployment","namespace":"portal","name":"api"}`))
	var value diagnoseResponse
	if err := json.Unmarshal(started.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}

	cancel := func(id string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/investigations/"+id+"/cancel", nil)
		request.SetPathValue("id", id)
		response := httptest.NewRecorder()
		handler.Cancel(response, request)
		return response
	}
	// A synchronously completed local run is terminal: cancel conflicts.
	if response := cancel(value.Run.ID); response.Code != http.StatusConflict {
		t.Fatalf("terminal cancel status=%d body=%s", response.Code, response.Body.String())
	}
	if response := cancel("run_unknown"); response.Code != http.StatusConflict {
		t.Fatalf("unknown cancel status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestNilCancelReturnsUnavailable(t *testing.T) {
	t.Parallel()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/investigations/run_x/cancel", nil)
	request.SetPathValue("id", "run_x")
	response := httptest.NewRecorder()
	(*InvestigationHandler)(nil).Cancel(response, request)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestEnvironmentAggregatesFromCachedIndexWithoutExtraReads(t *testing.T) {
	t.Parallel()
	desired, available := int64(3), int64(0)
	service := &countingInvestigationService{index: resourcecore.LocalIndexSnapshot{
		Coverage: []resourcecore.IndexCoverage{
			{Topic: resourcecore.TopicWorkloads, State: resourcecore.CacheStateFresh, Complete: true},
			{Topic: resourcecore.TopicPods, State: resourcecore.CacheStateFresh, Complete: true},
		},
		Workloads: []resourcecore.WorkloadDTO{
			{Namespace: "portal", Kind: "Deployment", Name: "api", UID: "uid-api", Desired: &desired, Available: &available},
			{Namespace: "other", Kind: "Deployment", Name: "beta", UID: "uid-beta", Desired: &desired, Available: &available},
		},
	}}
	handler := NewInvestigation(service, phaseFiveSelection())
	response := httptest.NewRecorder()
	handler.Environment(response, httptest.NewRequest(http.MethodPost, "/api/v1/investigations/environment", nil))
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status=%d headers=%v body=%s", response.Code, response.Header(), response.Body.String())
	}
	var run map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &run); err != nil {
		t.Fatalf("decode: %v body=%s", err, response.Body.String())
	}
	if run["mode"] != "Environment" || run["state"] != "complete" {
		t.Fatalf("environment run wrong: %#v", run)
	}
	if service.localIndexCalls != 1 || service.investigationCalls != 0 {
		t.Fatalf("localIndex=%d investigation=%d, want 1 and 0", service.localIndexCalls, service.investigationCalls)
	}
}

func TestNilEnvironmentReturnsUnavailable(t *testing.T) {
	t.Parallel()
	response := httptest.NewRecorder()
	(*InvestigationHandler)(nil).Environment(response, httptest.NewRequest(http.MethodPost, "/api/v1/investigations/environment", nil))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}
