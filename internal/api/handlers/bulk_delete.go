package handlers

import (
	"net/http"

	"github.com/fvmoraes/ginger/pkg/response"
	"github.com/fvmoraes/kubepeep/internal/api"
	"github.com/fvmoraes/kubepeep/internal/services/actions"
)

// bulkDeleteBodyLimit bounds a request: 500 items of a few hundred bytes each.
const bulkDeleteBodyLimit int64 = 512 << 10

func (handler *ActionHandlers) bulkDeleteService(w http.ResponseWriter, r *http.Request) (actions.BulkDeleteService, bool) {
	service, ok := handler.actions.(actions.BulkDeleteService)
	if !ok {
		api.WriteError(w, r, api.NewHTTPError(http.StatusNotImplemented, api.CodeInternal, "Bulk delete is unavailable.", nil, nil))
	}
	return service, ok
}

// BulkDeletePreview is a dry run: it reads metadata and classifies risk, and
// changes nothing.
func (handler *ActionHandlers) BulkDeletePreview(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	service, ok := handler.bulkDeleteService(w, r)
	if !ok {
		return
	}
	var request actions.BulkDeletePreviewRequest
	if err := api.DecodeStrict(w, r, &request, bulkDeleteBodyLimit); err != nil {
		api.WriteError(w, r, err)
		return
	}
	binding, resolution := handler.selection.Snapshot()
	result, err := service.PreviewBulkDelete(r.Context(), binding, resolution, request)
	if err != nil {
		api.WriteError(w, r, actionHTTPError(err))
		return
	}
	response.OK(w, result)
}

// BulkDeleteStart validates the confirmation the server requires and starts the
// delete in the background. It answers 202 with the operation to poll.
func (handler *ActionHandlers) BulkDeleteStart(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	service, ok := handler.bulkDeleteService(w, r)
	if !ok {
		return
	}
	var request actions.BulkDeleteRequest
	if err := api.DecodeStrict(w, r, &request, bulkDeleteBodyLimit); err != nil {
		api.WriteError(w, r, err)
		return
	}
	binding, resolution := handler.selection.Snapshot()
	result, err := service.StartBulkDelete(r.Context(), binding, resolution, request)
	if err != nil {
		api.WriteError(w, r, actionHTTPError(err))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if result.Replayed {
		// An identical operation is already running; this request joined it.
		w.Header().Set("Idempotency-Replayed", "true")
	}
	w.WriteHeader(http.StatusAccepted)
	_ = writeEnvelope(w, response.Envelope[actions.BulkDeleteOperationDTO]{Data: result})
}

// BulkDeleteStatus reports the progress and per-object results of an operation.
func (handler *ActionHandlers) BulkDeleteStatus(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	if err := validateDetailRequest(r); err != nil {
		api.WriteError(w, r, err)
		return
	}
	service, ok := handler.bulkDeleteService(w, r)
	if !ok {
		return
	}
	binding, _ := handler.selection.Snapshot()
	result, err := service.GetBulkDelete(binding, r.PathValue("id"))
	if err != nil {
		api.WriteError(w, r, actionHTTPError(err))
		return
	}
	response.OK(w, result)
}

// BulkDeleteCancel stops an operation from starting further deletes.
func (handler *ActionHandlers) BulkDeleteCancel(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	if err := validateDetailRequest(r); err != nil {
		api.WriteError(w, r, err)
		return
	}
	service, ok := handler.bulkDeleteService(w, r)
	if !ok {
		return
	}
	binding, _ := handler.selection.Snapshot()
	result, err := service.CancelBulkDelete(binding, r.PathValue("id"))
	if err != nil {
		api.WriteError(w, r, actionHTTPError(err))
		return
	}
	response.OK(w, result)
}
