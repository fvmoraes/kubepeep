package kubernetes

import (
	"context"

	"github.com/fvmoraes/kubepeep/internal/services/actions"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

// DeleteResource removes one registered configuration object (ConfigMap or
// Secret) through the dynamic client with optimistic UID/resourceVersion
// preconditions. It reads no object data; a Secret is deleted by name only.
func (client *ActionClient) DeleteResource(ctx context.Context, command actions.ResourceDeleteCommand) (actions.MutationResult, error) {
	endpoint, resource, err := client.yamlClient(command.Target, command.Collection)
	if err != nil {
		return actions.MutationResult{}, err
	}
	uid := types.UID(command.ExpectedUID)
	resourceVersion := command.ExpectedResourceVersion
	options := metav1.DeleteOptions{
		Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &resourceVersion},
	}
	if err := endpoint.Delete(ctx, command.Target.Name, options); err != nil {
		if apierrors.IsConflict(err) {
			return actions.MutationResult{}, apierrors.NewConflict(schema.GroupResource{Group: resource.Group, Resource: resource.Resource}, command.Target.Name, err)
		}
		return actions.MutationResult{}, err
	}
	return actions.MutationResult{}, nil
}
