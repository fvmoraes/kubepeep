package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fvmoraes/kubepeep/internal/services/actions"
	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
)

type bulkSelectionStub struct{ binding namespaces.SelectionBinding }

func (s bulkSelectionStub) Snapshot() (namespaces.SelectionBinding, namespaces.ScopeResolution) {
	return s.binding, namespaces.ScopeResolution{Namespaces: []string{"payments"}}
}

// bulkServiceStub is an ActionService that also implements BulkDeleteService.
type bulkServiceStub struct {
	actions.ActionService
	previewErr, startErr error
	started              actions.BulkDeleteRequest
	startResult          actions.BulkDeleteOperationDTO
	calls                int
}

func (s *bulkServiceStub) PreviewBulkDelete(_ context.Context, _ namespaces.SelectionBinding, _ namespaces.ScopeResolution, request actions.BulkDeletePreviewRequest) (actions.BulkDeletePreviewDTO, error) {
	s.calls++
	if s.previewErr != nil {
		return actions.BulkDeletePreviewDTO{}, s.previewErr
	}
	return actions.BulkDeletePreviewDTO{Generation: request.ExpectedGeneration, Level: actions.RiskReinforced, ConfirmWord: "DELETE", Items: []actions.BulkDeletePreviewItem{}, Namespaces: []string{}, Kinds: []string{}, Warnings: []actions.BulkDeleteWarning{}}, nil
}

func (s *bulkServiceStub) StartBulkDelete(_ context.Context, _ namespaces.SelectionBinding, _ namespaces.ScopeResolution, request actions.BulkDeleteRequest) (actions.BulkDeleteOperationDTO, error) {
	s.calls++
	s.started = request
	if s.startErr != nil {
		return actions.BulkDeleteOperationDTO{}, s.startErr
	}
	return s.startResult, nil
}

func (s *bulkServiceStub) GetBulkDelete(binding namespaces.SelectionBinding, id string) (actions.BulkDeleteOperationDTO, error) {
	s.calls++
	if id != "bulk_known" {
		return actions.BulkDeleteOperationDTO{}, &actions.Error{Code: actions.CodeNotFound, Message: "The requested target was not found.", HTTPStatus: http.StatusNotFound}
	}
	return actions.BulkDeleteOperationDTO{ID: id, State: actions.BulkRunning, Generation: binding.Generation, Results: []actions.BulkDeleteResult{}}, nil
}

func (s *bulkServiceStub) CancelBulkDelete(binding namespaces.SelectionBinding, id string) (actions.BulkDeleteOperationDTO, error) {
	s.calls++
	return actions.BulkDeleteOperationDTO{ID: id, State: actions.BulkCanceled, Generation: binding.Generation, Results: []actions.BulkDeleteResult{}}, nil
}

func newBulkHandlers(service actions.ActionService) *ActionHandlers {
	return NewActionHandlers(service, nil, nil, bulkSelectionStub{binding: namespaces.SelectionBinding{ClusterProfileID: 7, Context: "dev", Generation: "gen_1"}})
}

func post(handler http.HandlerFunc, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/api/v1/bulk-delete", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler(w, r)
	return w
}

func TestBulkDeleteStartReturns202AndPassesTheConfirmationThroughUnchanged(t *testing.T) {
	t.Parallel()
	service := &bulkServiceStub{startResult: actions.BulkDeleteOperationDTO{ID: "bulk_1", State: actions.BulkRunning, Results: []actions.BulkDeleteResult{}}}
	w := post(newBulkHandlers(service).BulkDeleteStart, `{"expectedGeneration":"gen_1","action":"bulkDelete","confirmed":true,"acknowledged":true,"typedConfirmation":"DELETE","target":{"clusterProfileId":7,"context":"dev"},"items":[{"collection":"pods","namespace":"payments","name":"api","uid":"u"}]}`)
	if w.Code != http.StatusAccepted || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status=%d headers=%v body=%s", w.Code, w.Header(), w.Body)
	}
	if !service.started.Confirmed || !service.started.Acknowledged || service.started.TypedConfirmation != "DELETE" || len(service.started.Items) != 1 || service.started.Items[0].UID != "u" {
		t.Fatalf("the handler must not interpret or alter the confirmation: %+v", service.started)
	}
	var envelope struct {
		Data actions.BulkDeleteOperationDTO `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil || envelope.Data.ID != "bulk_1" {
		t.Fatalf("body = %s / %v", w.Body, err)
	}
	if w.Header().Get("Idempotency-Replayed") != "" {
		t.Fatal("a new operation is not a replay")
	}
}

func TestBulkDeleteStartMarksAJoinedOperationAsReplayed(t *testing.T) {
	t.Parallel()
	service := &bulkServiceStub{startResult: actions.BulkDeleteOperationDTO{ID: "bulk_1", Replayed: true, Results: []actions.BulkDeleteResult{}}}
	w := post(newBulkHandlers(service).BulkDeleteStart, `{"expectedGeneration":"gen_1","action":"bulkDelete","confirmed":true,"target":{"clusterProfileId":7,"context":"dev"},"items":[{"collection":"pods","namespace":"payments","name":"api","uid":"u"}]}`)
	if w.Code != http.StatusAccepted || w.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("status=%d headers=%v", w.Code, w.Header())
	}
}

func TestBulkDeleteMapsServiceErrorsToTheirHTTPStatus(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"confirmation required", &actions.Error{Code: actions.CodeConfirmationRequired, Message: "m", HTTPStatus: http.StatusPreconditionRequired, Details: []actions.FieldViolation{{Field: "typedConfirmation", Rule: "must_equal_DELETE"}}}, 428, "CONFIRMATION_REQUIRED"},
		{"busy", &actions.Error{Code: actions.CodeBusy, Message: "m", HTTPStatus: http.StatusTooManyRequests, Retryable: true}, 429, "BUSY"},
		{"generation changed", &actions.Error{Code: actions.CodeGenerationChanged, Message: "m", HTTPStatus: http.StatusConflict}, 409, "GENERATION_CHANGED"},
		{"forbidden", &actions.Error{Code: actions.CodeForbidden, Message: "m", HTTPStatus: http.StatusForbidden}, 403, "FORBIDDEN"},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := post(newBulkHandlers(&bulkServiceStub{startErr: test.err}).BulkDeleteStart, `{"expectedGeneration":"gen_1","action":"bulkDelete","confirmed":true,"target":{"clusterProfileId":7,"context":"dev"},"items":[{"collection":"pods","namespace":"payments","name":"api","uid":"u"}]}`)
			if w.Code != test.status || !strings.Contains(w.Body.String(), test.code) {
				t.Fatalf("status=%d body=%s", w.Code, w.Body)
			}
		})
	}
	w := post(newBulkHandlers(&bulkServiceStub{startErr: &actions.Error{Code: actions.CodeConfirmationRequired, Message: "m", HTTPStatus: 428, Details: []actions.FieldViolation{{Field: "typedConfirmation", Rule: "must_equal_DELETE"}}}}).BulkDeleteStart, `{"expectedGeneration":"gen_1","action":"bulkDelete","confirmed":true,"target":{"clusterProfileId":7,"context":"dev"},"items":[{"collection":"pods","namespace":"payments","name":"api","uid":"u"}]}`)
	if !strings.Contains(w.Body.String(), "typedConfirmation") {
		t.Fatalf("the failed requirement must be reported so the interface can say what is missing: %s", w.Body)
	}
}

func TestBulkDeleteRejectsUnknownFieldsAndOversizedBodies(t *testing.T) {
	t.Parallel()
	service := &bulkServiceStub{}
	handler := newBulkHandlers(service)
	if w := post(handler.BulkDeleteStart, `{"expectedGeneration":"gen_1","force":true,"items":[]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("an unknown field such as force must be refused, got %d", w.Code)
	}
	if w := post(handler.BulkDeleteStart, `{"items":`+strings.Repeat("[", 10)+`}`); w.Code != http.StatusBadRequest {
		t.Fatalf("malformed body: %d", w.Code)
	}
	huge := `{"expectedGeneration":"g","items":[` + strings.Repeat(`{"collection":"pods","name":"`+strings.Repeat("a", 200)+`"},`, 5000) + `{}]}`
	if w := post(handler.BulkDeletePreview, huge); w.Code < 400 {
		t.Fatalf("an oversized body must be refused, got %d", w.Code)
	}
	if service.calls != 0 {
		t.Fatal("a rejected body must never reach the service")
	}
}

func TestBulkDeletePreviewAndStatusAreNoStore(t *testing.T) {
	t.Parallel()
	handler := newBulkHandlers(&bulkServiceStub{})
	w := post(handler.BulkDeletePreview, `{"expectedGeneration":"gen_1","target":{"clusterProfileId":7,"context":"dev"},"items":[{"collection":"pods","namespace":"payments","name":"api"}]}`)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), `"confirmWord":"DELETE"`) {
		t.Fatalf("preview: %d %v %s", w.Code, w.Header(), w.Body)
	}
	r := httptest.NewRequest(http.MethodGet, "/api/v1/bulk-delete/bulk_known", nil)
	r.SetPathValue("id", "bulk_known")
	w = httptest.NewRecorder()
	handler.BulkDeleteStatus(w, r)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status: %d %v", w.Code, w.Header())
	}
	r = httptest.NewRequest(http.MethodGet, "/api/v1/bulk-delete/missing", nil)
	r.SetPathValue("id", "missing")
	w = httptest.NewRecorder()
	handler.BulkDeleteStatus(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("an unknown operation must be 404, got %d", w.Code)
	}
	r = httptest.NewRequest(http.MethodGet, "/api/v1/bulk-delete/bulk_known?x=1", nil)
	r.SetPathValue("id", "bulk_known")
	w = httptest.NewRecorder()
	handler.BulkDeleteStatus(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status takes no query parameters, got %d", w.Code)
	}
}

func TestBulkDeleteCancel(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/bulk-delete/bulk_known/cancel", nil)
	r.SetPathValue("id", "bulk_known")
	w := httptest.NewRecorder()
	newBulkHandlers(&bulkServiceStub{}).BulkDeleteCancel(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"canceled"`) {
		t.Fatalf("cancel: %d %s", w.Code, w.Body)
	}
}

func TestBulkDeleteIsUnavailableNotACrashWhenTheServiceLacksIt(t *testing.T) {
	t.Parallel()
	plain := newBulkHandlers(struct{ actions.ActionService }{})
	for name, call := range map[string]func() *httptest.ResponseRecorder{
		"preview": func() *httptest.ResponseRecorder { return post(plain.BulkDeletePreview, `{}`) },
		"start":   func() *httptest.ResponseRecorder { return post(plain.BulkDeleteStart, `{}`) },
	} {
		if w := call(); w.Code != http.StatusNotImplemented {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
}

func TestBulkDeleteRoutesDeclareTheirMethods(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]string{
		"/api/v1/bulk-delete":                 "POST",
		"/api/v1/bulk-delete/preview":         "POST",
		"/api/v1/bulk-delete/bulk_abc":        "GET, HEAD",
		"/api/v1/bulk-delete/bulk_abc/cancel": "POST",
	} {
		if got, known := allowedMethods(path); !known || got != want {
			t.Errorf("allowedMethods(%q) = %q, %v; want %q", path, got, known, want)
		}
	}
	for _, path := range []string{"/api/v1/bulk-delete/a/b/c", "/api/v1/bulk-delete/a/other"} {
		if _, known := allowedMethods(path); known {
			t.Errorf("%q must not be a known route", path)
		}
	}
	if got, known := allowedMethods("/api/v1/resources/services/payments/api"); !known || got != "DELETE" {
		t.Errorf("the generic delete route must accept DELETE for every registered collection: %q %v", got, known)
	}
}
