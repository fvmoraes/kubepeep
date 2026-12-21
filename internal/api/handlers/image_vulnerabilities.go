package handlers

import (
	"context"
	"net/http"

	"github.com/fvmoraes/kubepeep/internal/api"
	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	resourcecore "github.com/fvmoraes/kubepeep/internal/services/resources"
)

// ImageVulnerabilityService is the optional read-side contract for trivy-operator
// image vulnerability reports. It is asserted on the resource service so the
// large ResourceService interface stays untouched.
type ImageVulnerabilityService interface {
	ImageVulnerabilities(context.Context, namespaces.SelectionBinding, namespaces.ScopeResolution) (resourcecore.ImageVulnerabilityResult, error)
}

// ImageVulnerabilities returns the scope's fixable HIGH/CRITICAL image CVEs from
// trivy-operator VulnerabilityReports. It is read-only and no-store; an absent
// trivy-operator CRD is reported as "not collected", never as zero vulnerabilities.
func (handler *Resources) ImageVulnerabilities(w http.ResponseWriter, r *http.Request) {
	if handler == nil || handler.service == nil || handler.selection == nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "Image vulnerability scanning is unavailable.", nil, nil))
		return
	}
	service, ok := handler.service.(ImageVulnerabilityService)
	if !ok {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "Image vulnerability scanning is unavailable.", nil, nil))
		return
	}
	if r.URL.RawQuery != "" {
		api.WriteError(w, r, api.NewHTTPError(http.StatusBadRequest, api.CodeValidationFailed, "The image vulnerabilities endpoint does not accept query parameters.", nil, nil))
		return
	}
	binding, resolution := handler.selection.Snapshot()
	if binding.Generation == "" {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "The local resource index is unavailable.", nil, nil))
		return
	}
	result, err := service.ImageVulnerabilities(r.Context(), binding, resolution)
	if err != nil {
		api.WriteError(w, r, resourceHTTPError(err))
		return
	}
	handler.writeJSONIfCurrent(w, r, binding, map[string]any{"data": result, "meta": map[string]any{"generation": binding.Generation}})
}
