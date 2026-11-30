package handlers

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/fvmoraes/kubepeep/internal/api"
	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	"github.com/fvmoraes/kubepeep/internal/services/resources"
)

type resourceHistoryService interface {
	ReadResourceHistory(context.Context, namespaces.SelectionBinding, namespaces.ScopeResolution, string, string, string, string, string) (resources.PodHistoryPage, error)
}

func (handler *Resources) PodHistory(w http.ResponseWriter, r *http.Request) {
	handler.resourceHistory(w, r, "pods")
}

func (handler *Resources) DeploymentHistory(w http.ResponseWriter, r *http.Request) {
	handler.resourceHistory(w, r, "deployments")
}

func (handler *Resources) resourceHistory(w http.ResponseWriter, r *http.Request, collection string) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		api.WriteError(w, r, validationHTTPError("The history query is invalid.", nil))
		return
	}
	for key, items := range values {
		if (key != "uid" && key != "cursor") || len(items) != 1 || items[0] == "" {
			api.WriteError(w, r, validationHTTPError("The history query is invalid.", nil))
			return
		}
	}
	uid, cursor := values.Get("uid"), values.Get("cursor")
	if uid == "" || len(uid) > resources.MaximumSearchBytes || !utf8.ValidString(uid) || strings.ContainsAny(uid, "\x00\r\n") || len(cursor) > resources.MaximumCursorBytes {
		api.WriteError(w, r, validationHTTPError("A valid resource UID and history cursor are required.", nil))
		return
	}
	service, ok := handler.service.(resourceHistoryService)
	if !ok {
		api.WriteError(w, r, api.NewHTTPError(http.StatusNotImplemented, api.CodeInternal, "Resource history is unavailable.", nil, nil))
		return
	}
	handler.detailResponse(w, r, func(ctx context.Context, binding namespaces.SelectionBinding, scope namespaces.ScopeResolution) (any, error) {
		return service.ReadResourceHistory(ctx, binding, scope, collection, r.PathValue("namespace"), r.PathValue("name"), uid, cursor)
	})
}
