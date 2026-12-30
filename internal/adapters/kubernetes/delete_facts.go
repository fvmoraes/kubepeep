package kubernetes

import (
	"context"
	"errors"
	"sort"
	"sync"

	"github.com/fvmoraes/kubepeep/internal/services/actions"
	"github.com/fvmoraes/kubepeep/internal/services/resourcecatalog"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

const (
	// factsListThreshold is how many objects of one type and namespace make one
	// paged metadata LIST cheaper than one GET per object.
	factsListThreshold = 6
	factsListPageSize  = 500
	factsListMaxPages  = 6
	// factsGetFallbackLimit bounds the GETs issued for names a truncated LIST
	// did not return.
	factsGetFallbackLimit = 50
	factsGetWorkers       = 4
)

type factsGroup struct {
	gvr        schema.GroupVersionResource
	namespaced bool
	namespace  string
	refs       []actions.FactsRef
}

// ReadFacts returns metadata-only facts for each object: identity, whether it is
// being deleted, its finalizers and its owner references. It reads through the
// metadata client, so Secret data and object specs are never fetched. Many
// objects of one type and namespace are read with one paged LIST instead of one
// GET each.
func (client *ActionClient) ReadFacts(ctx context.Context, _ actions.MutationTarget, refs []actions.FactsRef) (map[actions.FactsKey]actions.ObjectFacts, error) {
	if client == nil || client.metadata == nil {
		return nil, errActionsClientUnavailable
	}
	result := make(map[actions.FactsKey]actions.ObjectFacts, len(refs))
	groups := map[string]*factsGroup{}
	var selectorRefs []actions.FactsRef
	for _, ref := range refs {
		if ref.Resource == "" || ref.Version == "" || !resourcecatalog.ValidName(ref.Name) || ref.Namespaced != (ref.Namespace != "") {
			return nil, apierrors.NewBadRequest("invalid object reference")
		}
		if ref.WantSelector {
			selectorRefs = append(selectorRefs, ref)
			continue
		}
		identity := ref.Group + "\x00" + ref.Version + "\x00" + ref.Resource + "\x00" + ref.Namespace
		group := groups[identity]
		if group == nil {
			group = &factsGroup{gvr: schema.GroupVersionResource{Group: ref.Group, Version: ref.Version, Resource: ref.Resource}, namespaced: ref.Namespaced, namespace: ref.Namespace}
			groups[identity] = group
		}
		group.refs = append(group.refs, ref)
	}
	ordered := make([]*factsGroup, 0, len(groups))
	for _, group := range groups {
		ordered = append(ordered, group)
	}
	sort.Slice(ordered, func(i, j int) bool {
		return ordered[i].gvr.String()+ordered[i].namespace < ordered[j].gvr.String()+ordered[j].namespace
	})
	for _, group := range ordered {
		if err := client.readGroup(ctx, group, result); err != nil {
			return nil, err
		}
	}
	for _, ref := range selectorRefs {
		facts, err := client.readServiceFacts(ctx, ref)
		if err != nil {
			return nil, err
		}
		result[ref.Key()] = facts
	}
	return result, nil
}

func (client *ActionClient) metadataEndpoint(group *factsGroup) interface {
	Get(ctx context.Context, name string, options metav1.GetOptions, subresources ...string) (*metav1.PartialObjectMetadata, error)
	List(ctx context.Context, options metav1.ListOptions) (*metav1.PartialObjectMetadataList, error)
} {
	resource := client.metadata.Resource(group.gvr)
	if group.namespaced {
		return resource.Namespace(group.namespace)
	}
	return resource
}

func factsOf(object *metav1.PartialObjectMetadata) actions.ObjectFacts {
	facts := actions.ObjectFacts{Known: true, Exists: true, UID: string(object.UID), Terminating: object.DeletionTimestamp != nil}
	facts.Finalizers = append(facts.Finalizers, object.Finalizers...)
	for _, owner := range object.OwnerReferences {
		facts.Owners = append(facts.Owners, actions.OwnerRef{
			APIVersion: owner.APIVersion, Kind: owner.Kind, Name: owner.Name, UID: string(owner.UID),
			Controller: owner.Controller != nil && *owner.Controller,
		})
	}
	return facts
}

func (client *ActionClient) readGroup(ctx context.Context, group *factsGroup, result map[actions.FactsKey]actions.ObjectFacts) error {
	endpoint := client.metadataEndpoint(group)
	wanted := make(map[string]actions.FactsRef, len(group.refs))
	for _, ref := range group.refs {
		wanted[ref.Name] = ref
	}
	listed := false
	complete := false
	if len(group.refs) >= factsListThreshold {
		continueToken := ""
		complete = true
		for page := 0; ; page++ {
			list, err := endpoint.List(ctx, metav1.ListOptions{Limit: factsListPageSize, Continue: continueToken})
			if err != nil {
				if apierrors.IsForbidden(err) {
					complete = false
					break // Fall back to per-object reads, which report per-object access.
				}
				return err
			}
			listed = true
			for index := range list.Items {
				if ref, ok := wanted[list.Items[index].Name]; ok {
					result[ref.Key()] = factsOf(&list.Items[index])
				}
			}
			continueToken = list.Continue
			if continueToken == "" {
				break
			}
			if page+1 >= factsListMaxPages {
				complete = false
				break
			}
		}
	}
	missing := make([]actions.FactsRef, 0, len(group.refs))
	for _, ref := range group.refs {
		if _, found := result[ref.Key()]; found {
			continue
		}
		if listed && complete {
			// The whole collection was read and the object is not in it.
			result[ref.Key()] = actions.ObjectFacts{Known: true, Exists: false}
			continue
		}
		missing = append(missing, ref)
	}
	return client.getEach(ctx, endpoint, missing, result)
}

func (client *ActionClient) getEach(ctx context.Context, endpoint interface {
	Get(ctx context.Context, name string, options metav1.GetOptions, subresources ...string) (*metav1.PartialObjectMetadata, error)
}, refs []actions.FactsRef, result map[actions.FactsKey]actions.ObjectFacts) error {
	if len(refs) == 0 {
		return nil
	}
	// Past the bound, the remaining objects are reported as not inspectable
	// instead of issuing an unbounded number of requests; the policy then
	// requires the reinforced confirmation for them.
	if len(refs) > factsGetFallbackLimit {
		for _, ref := range refs[factsGetFallbackLimit:] {
			result[ref.Key()] = actions.ObjectFacts{Known: false}
		}
		refs = refs[:factsGetFallbackLimit]
	}
	type outcome struct {
		ref   actions.FactsRef
		facts actions.ObjectFacts
		err   error
	}
	outcomes := make([]outcome, len(refs))
	jobs := make(chan int)
	var workers sync.WaitGroup
	for range min(factsGetWorkers, len(refs)) {
		workers.Go(func() {
			for index := range jobs {
				ref := refs[index]
				object, err := endpoint.Get(ctx, ref.Name, metav1.GetOptions{})
				switch {
				case err == nil:
					outcomes[index] = outcome{ref: ref, facts: factsOf(object)}
				case apierrors.IsNotFound(err):
					outcomes[index] = outcome{ref: ref, facts: actions.ObjectFacts{Known: true, Exists: false}}
				case apierrors.IsForbidden(err):
					outcomes[index] = outcome{ref: ref, facts: actions.ObjectFacts{Known: false}}
				default:
					outcomes[index] = outcome{ref: ref, err: err}
				}
			}
		})
	}
dispatch:
	for index := range refs {
		select {
		case jobs <- index:
		case <-ctx.Done():
			break dispatch
		}
	}
	close(jobs)
	workers.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, item := range outcomes {
		if item.err != nil {
			return item.err
		}
		result[item.ref.Key()] = item.facts
	}
	return nil
}

// readServiceFacts reads a Service, which holds no secret material, to learn
// whether it has a selector. That decides whether its Endpoints are rebuilt.
func (client *ActionClient) readServiceFacts(ctx context.Context, ref actions.FactsRef) (actions.ObjectFacts, error) {
	if client.dynamic == nil {
		return actions.ObjectFacts{Known: false}, nil
	}
	object, err := client.dynamic.Resource(schema.GroupVersionResource{Group: ref.Group, Version: ref.Version, Resource: ref.Resource}).Namespace(ref.Namespace).Get(ctx, ref.Name, metav1.GetOptions{})
	switch {
	case err == nil:
	case apierrors.IsNotFound(err):
		return actions.ObjectFacts{Known: true, Exists: false}, nil
	case apierrors.IsForbidden(err):
		return actions.ObjectFacts{Known: false}, nil
	default:
		return actions.ObjectFacts{}, err
	}
	selector, _, _ := unstructured.NestedStringMap(object.Object, "spec", "selector")
	facts := actions.ObjectFacts{Known: true, Exists: true, UID: string(object.GetUID()), Terminating: object.GetDeletionTimestamp() != nil, ServiceHasSelector: len(selector) > 0}
	facts.Finalizers = append(facts.Finalizers, object.GetFinalizers()...)
	return facts, nil
}

// DeleteObject deletes exactly one object. The UID precondition makes the API
// server refuse to delete an object recreated under the same name. Cascading
// uses the background policy, which is what kubectl does; no grace period is
// set (so no forced deletion), no finalizer is touched and DeleteCollection is
// never used.
func (client *ActionClient) DeleteObject(ctx context.Context, command actions.DeleteObjectCommand) error {
	if client == nil || client.dynamic == nil {
		return errActionsClientUnavailable
	}
	resource := command.Resource
	if resource.Version == "" || resource.Resource == "" || command.ExpectedUID == "" || !resourcecatalog.ValidName(command.Target.Name) || resource.Namespaced != (command.Target.Namespace != "") {
		return apierrors.NewBadRequest("invalid delete target")
	}
	endpoint := client.dynamic.Resource(schema.GroupVersionResource{Group: resource.Group, Version: resource.Version, Resource: resource.Resource})
	uid := types.UID(command.ExpectedUID)
	propagation := metav1.DeletePropagationBackground
	options := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}, PropagationPolicy: &propagation}
	var err error
	if resource.Namespaced {
		err = endpoint.Namespace(command.Target.Namespace).Delete(ctx, command.Target.Name, options)
	} else {
		err = endpoint.Delete(ctx, command.Target.Name, options)
	}
	if err == nil {
		return nil
	}
	if apierrors.IsConflict(err) {
		return apierrors.NewConflict(schema.GroupResource{Group: resource.Group, Resource: resource.Resource}, command.Target.Name, errors.New("precondition failed"))
	}
	return err
}
