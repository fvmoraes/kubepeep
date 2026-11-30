package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/fvmoraes/ginger/pkg/response"

	"github.com/fvmoraes/kubepeep/internal/api"
	"github.com/fvmoraes/kubepeep/internal/services/clusterprofiles"
	"github.com/fvmoraes/kubepeep/internal/services/contexts"
)

type ClusterProfileService interface {
	List(context.Context) ([]clusterprofiles.DTO, error)
	Active(context.Context) (clusterprofiles.DTO, error)
}

type ClusterProfiles struct {
	service ClusterProfileService
}

func NewClusterProfiles(service ClusterProfileService) *ClusterProfiles {
	return &ClusterProfiles{service: service}
}

func (h *ClusterProfiles) List(w http.ResponseWriter, r *http.Request) {
	profiles, err := h.service.List(r.Context())
	if err != nil {
		api.WriteError(w, r, profileHTTPError(err))
		return
	}
	noStore(w)
	response.OK(w, profiles)
}

func (h *ClusterProfiles) Active(w http.ResponseWriter, r *http.Request) {
	profile, err := h.service.Active(r.Context())
	if err != nil {
		api.WriteError(w, r, profileHTTPError(err))
		return
	}
	noStore(w)
	response.OK(w, profile)
}

func (h *ClusterProfiles) Import(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	service, ok := h.service.(interface {
		Import(context.Context, clusterprofiles.ImportRequest) (clusterprofiles.DTO, error)
	})
	if !ok {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "Kubeconfig import is unavailable.", nil, nil))
		return
	}
	var request clusterprofiles.ImportRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		api.WriteError(w, r, validationHTTPError("Provide one kubeconfig file path or its contents (up to 1 MiB).", nil))
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		api.WriteError(w, r, validationHTTPError("The request contains trailing content.", nil))
		return
	}
	profile, err := service.Import(r.Context(), request)
	if err != nil {
		switch {
		case errors.Is(err, clusterprofiles.ErrImportRelativePaths):
			api.WriteError(w, r, validationHTTPError("This kubeconfig uses relative credential paths. Use its original local file path, or embed certificate data before importing.", nil))
		case errors.Is(err, clusterprofiles.ErrImportInvalid):
			api.WriteError(w, r, validationHTTPError("The kubeconfig must be a valid file up to 1 MiB with at least one complete context.", nil))
		case errors.Is(err, clusterprofiles.ErrImportConflict):
			api.WriteError(w, r, api.NewHTTPError(http.StatusConflict, "KUBECONFIG_CONFLICT", "An existing kubeconfig entry has different settings. Rename the imported entry or use its original file path. Existing entries were preserved.", nil, nil))
		default:
			api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "The kubeconfig could not be saved or opened. Check the local path and file permissions.", nil, nil))
		}
		return
	}
	response.OK(w, profile)
}

func (h *ClusterProfiles) Remove(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	service, ok := h.service.(interface {
		Remove(context.Context, int64, string) error
	})
	if !ok {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "Kubeconfig removal is unavailable.", nil, nil))
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var request struct {
		Confirmed          bool   `json:"confirmed"`
		ExpectedGeneration string `json:"expectedGeneration"`
		Position           *int   `json:"position,omitempty"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if err != nil || id <= 0 || decoder.Decode(&request) != nil || !request.Confirmed || request.ExpectedGeneration == "" || request.Position != nil && *request.Position < 0 {
		api.WriteError(w, r, validationHTTPError("Confirm which kubeconfig to remove and refresh the selection if needed.", nil))
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		api.WriteError(w, r, validationHTTPError("The request contains trailing content.", nil))
		return
	}
	if request.Position == nil {
		err = service.Remove(r.Context(), id, request.ExpectedGeneration)
	} else if remover, ok := h.service.(interface {
		RemoveFile(context.Context, int64, int, string) error
	}); ok {
		err = remover.RemoveFile(r.Context(), id, *request.Position, request.ExpectedGeneration)
	} else {
		err = clusterprofiles.ErrRemovalUnavailable
	}
	if err != nil {
		switch {
		case errors.Is(err, contexts.ErrGenerationChange):
			api.WriteError(w, r, api.NewHTTPError(http.StatusConflict, api.CodeGenerationChanged, "The active context changed. Review the source before removing it.", nil, nil))
		case errors.Is(err, clusterprofiles.ErrNotFound):
			api.WriteError(w, r, api.NewHTTPError(http.StatusNotFound, api.CodeNotFound, "This kubeconfig is no longer listed.", nil, nil))
		case errors.Is(err, clusterprofiles.ErrRemovalUnavailable):
			api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "Kubeconfig removal is unavailable.", nil, nil))
		default:
			api.WriteError(w, r, api.NewHTTPError(http.StatusInternalServerError, api.CodeInternal, "The kubeconfig could not be removed.", nil, err))
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func profileHTTPError(err error) error {
	if errors.Is(err, clusterprofiles.ErrNotFound) {
		return api.NewHTTPError(http.StatusNotFound, api.CodeNotFound, "No active cluster profile was found.", nil, err)
	}
	return api.NewHTTPError(http.StatusInternalServerError, api.CodeInternal, "Cluster profiles are temporarily unavailable.", nil, err)
}

func noStore(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}
