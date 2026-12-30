package kubernetes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	apidiscoveryv2 "k8s.io/api/apidiscovery/v2"
	apidiscoveryv2beta1 "k8s.io/api/apidiscovery/v2beta1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
)

const maximumDiscoveryDocumentBytes = 32 << 20

// ServedGroupVersion is one group version the API server serves.
type ServedGroupVersion struct {
	GroupVersion schema.GroupVersion
	// Preferred marks the version the server prefers for its group.
	Preferred bool
}

// DiscoveryResult is the outcome of reading /api and /apis.
type DiscoveryResult struct {
	// Aggregated is true when the server answered with Aggregated Discovery, in
	// which case Resources already holds every served resource and no
	// per-group-version request is needed.
	Aggregated bool
	// Served lists every group version, in server order, core group first.
	Served []ServedGroupVersion
	// Resources is non-nil only for Aggregated results.
	Resources map[schema.GroupVersion]*metav1.APIResourceList
	// Failed holds group versions the server itself reported as stale.
	Failed map[schema.GroupVersion]error
}

// ReadDiscovery reads /api and /apis once each. It asks for Aggregated
// Discovery (v2, then v2beta1) and falls back to the conventional documents
// the server returns when it does not support it, exactly like client-go's
// DiscoveryClient, but with a real context so a stale request can be canceled.
func (client *ResourceViewClient) ReadDiscovery(ctx context.Context) (DiscoveryResult, error) {
	accept := discovery.AcceptV2 + "," + discovery.AcceptV2Beta1 + "," + discovery.AcceptV1
	type document struct {
		body        []byte
		contentType string
		err         error
	}
	var core, apis document
	var wg sync.WaitGroup
	wg.Go(func() {
		core.body, core.contentType, core.err = client.DiscoveryDocument(ctx, "/api", accept, maximumDiscoveryDocumentBytes)
	})
	wg.Go(func() {
		apis.body, apis.contentType, apis.err = client.DiscoveryDocument(ctx, "/apis", accept, maximumDiscoveryDocumentBytes)
	})
	wg.Wait()
	// Aggregated API servers may answer 404 for /api; client-go tolerates it.
	coreMissing := core.err != nil && apierrors.IsNotFound(core.err)
	if core.err != nil && !coreMissing {
		return DiscoveryResult{}, core.err
	}
	if apis.err != nil {
		return DiscoveryResult{}, apis.err
	}
	coreGroups, coreResources, coreFailed, err := parseDiscoveryDocument(core.body, core.contentType, true)
	if coreMissing {
		coreGroups, coreResources, coreFailed, err = &metav1.APIGroupList{}, map[schema.GroupVersion]*metav1.APIResourceList{}, nil, nil
	}
	if err != nil {
		return DiscoveryResult{}, err
	}
	apiGroups, apiResources, apiFailed, err := parseDiscoveryDocument(apis.body, apis.contentType, false)
	if err != nil {
		return DiscoveryResult{}, err
	}
	result := DiscoveryResult{Failed: map[schema.GroupVersion]error{}}
	for _, groups := range []*metav1.APIGroupList{coreGroups, apiGroups} {
		for _, group := range groups.Groups {
			for _, version := range group.Versions {
				gv, parseErr := schema.ParseGroupVersion(version.GroupVersion)
				if parseErr != nil {
					continue
				}
				result.Served = append(result.Served, ServedGroupVersion{GroupVersion: gv, Preferred: version.GroupVersion == group.PreferredVersion.GroupVersion})
			}
		}
	}
	for gv, failure := range coreFailed {
		result.Failed[gv] = failure
	}
	for gv, failure := range apiFailed {
		result.Failed[gv] = failure
	}
	// Like client-go, trust per-resource data only when both documents carry it.
	if coreResources != nil && apiResources != nil {
		result.Aggregated = true
		result.Resources = make(map[schema.GroupVersion]*metav1.APIResourceList, len(coreResources)+len(apiResources))
		for gv, list := range coreResources {
			result.Resources[gv] = list
		}
		for gv, list := range apiResources {
			result.Resources[gv] = list
		}
	}
	return result, nil
}

// parseDiscoveryDocument decodes one /api or /apis body in whichever format the
// server chose. The resources map is nil for conventional (non-aggregated)
// documents.
func parseDiscoveryDocument(body []byte, contentType string, core bool) (*metav1.APIGroupList, map[schema.GroupVersion]*metav1.APIResourceList, map[schema.GroupVersion]error, error) {
	if isV2, _ := discovery.ContentTypeIsGVK(contentType, schema.GroupVersionKind{Group: "apidiscovery.k8s.io", Version: "v2", Kind: "APIGroupDiscoveryList"}); isV2 {
		var list apidiscoveryv2.APIGroupDiscoveryList
		if err := json.Unmarshal(body, &list); err != nil {
			return nil, nil, nil, errors.New("aggregated discovery returned an invalid document")
		}
		groups, resources, failed := discovery.SplitGroupsAndResources(list)
		return groups, resources, failed, nil
	}
	if isBeta, _ := discovery.ContentTypeIsGVK(contentType, schema.GroupVersionKind{Group: "apidiscovery.k8s.io", Version: "v2beta1", Kind: "APIGroupDiscoveryList"}); isBeta {
		var list apidiscoveryv2beta1.APIGroupDiscoveryList
		if err := json.Unmarshal(body, &list); err != nil {
			return nil, nil, nil, errors.New("aggregated discovery returned an invalid document")
		}
		groups, resources, failed := discovery.SplitGroupsAndResourcesV2Beta1(list)
		return groups, resources, failed, nil
	}
	if core {
		var versions metav1.APIVersions
		if err := json.Unmarshal(body, &versions); err != nil {
			return nil, nil, nil, errors.New("discovery returned an invalid document")
		}
		list := &metav1.APIGroupList{}
		if len(versions.Versions) > 0 {
			group := metav1.APIGroup{}
			for _, version := range versions.Versions {
				group.Versions = append(group.Versions, metav1.GroupVersionForDiscovery{GroupVersion: version, Version: version})
			}
			group.PreferredVersion = group.Versions[0]
			list.Groups = []metav1.APIGroup{group}
		}
		return list, nil, nil, nil
	}
	var list metav1.APIGroupList
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, nil, nil, errors.New("discovery returned an invalid document")
	}
	return &list, nil, nil, nil
}

// DiscoveryDocument performs one bounded GET of a discovery path and returns
// the body with its content type, so the caller can pick the right decoder.
func (client *ResourceViewClient) DiscoveryDocument(ctx context.Context, path, accept string, limit int64) ([]byte, string, error) {
	if client == nil || client.client == nil {
		return nil, "", errors.New("resource discovery client unavailable")
	}
	var contentType string
	body, err := client.client.Get().AbsPath(path).SetHeader("Accept", accept).Do(ctx).ContentType(&contentType).Raw()
	if err != nil {
		return nil, "", fmt.Errorf("read discovery document: %w", err)
	}
	if int64(len(body)) > limit {
		return nil, "", ErrViewResponseTooLarge
	}
	return body, contentType, nil
}
