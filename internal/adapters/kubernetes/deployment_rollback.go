package kubernetes

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/fvmoraes/kubepeep/internal/services/actions"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const deploymentRevisionAnnotation = "deployment.kubernetes.io/revision"

func (client *ActionClient) PreviewDeploymentRollback(ctx context.Context, target actions.MutationTarget) (actions.DeploymentRollbackPlan, error) {
	var plan actions.DeploymentRollbackPlan
	if client == nil || client.unary == nil {
		return plan, errActionsClientUnavailable
	}
	apps := client.unary.AppsV1()
	deployment, err := apps.Deployments(target.Namespace).Get(ctx, target.Name, metav1.GetOptions{})
	if err != nil {
		return plan, fmt.Errorf("read deployment for rollback: %w", err)
	}
	plan.UID, plan.ResourceVersion = string(deployment.UID), deployment.ResourceVersion
	plan.CurrentRevision = deploymentRevision(deployment.Annotations)
	plan.Images = []actions.DeploymentImageChange{}
	plan.CurrentConfigMaps = podConfigMapNames(&deployment.Spec.Template.Spec)
	plan.PreviousConfigMaps = []string{}
	plan.OtherDifferences = []string{}
	if deployment.Spec.Paused {
		plan.Blocked = "paused"
		return plan, nil
	}
	if deployment.Status.ObservedGeneration < deployment.Generation {
		plan.Blocked = "pendingRevision"
		return plan, nil
	}
	if plan.CurrentRevision < 2 || deployment.UID == "" || deployment.ResourceVersion == "" {
		return plan, nil
	}
	selector, err := metav1.LabelSelectorAsSelector(deployment.Spec.Selector)
	if err != nil || deployment.Spec.Selector == nil || selector.Empty() {
		return plan, nil
	}
	options := metav1.ListOptions{LabelSelector: selector.String(), Limit: 100}
	for {
		page, err := apps.ReplicaSets(target.Namespace).List(ctx, options)
		if err != nil {
			return plan, fmt.Errorf("list deployment revisions for rollback: %w", err)
		}
		for i := range page.Items {
			considerRollbackRevision(deployment, &page.Items[i], &plan)
		}
		if page.Continue == "" {
			return plan, nil
		}
		options.Continue = page.Continue
	}
}

func considerRollbackRevision(deployment *appsv1.Deployment, replicaSet *appsv1.ReplicaSet, plan *actions.DeploymentRollbackPlan) {
	owner := metav1.GetControllerOf(replicaSet)
	revision := deploymentRevision(replicaSet.Annotations)
	if owner == nil || owner.Kind != "Deployment" || owner.UID != deployment.UID || revision <= plan.PreviousRevision || revision >= plan.CurrentRevision {
		return
	}
	current, previous := &deployment.Spec.Template.Spec, &replicaSet.Spec.Template.Spec
	images := changedContainerImages(current.Containers, previous.Containers, false)
	images = append(images, changedContainerImages(current.InitContainers, previous.InitContainers, true)...)
	if len(images) == 0 {
		return
	}
	plan.PreviousRevision = revision
	plan.Images = images
	plan.PreviousConfigMaps = podConfigMapNames(previous)
	plan.Settings = deploymentSettingChanges(current, previous)
	plan.OtherDifferences = plan.OtherDifferences[:0]
	if !slices.Equal(plan.CurrentConfigMaps, plan.PreviousConfigMaps) {
		plan.OtherDifferences = append(plan.OtherDifferences, "ConfigMap references")
	}
	currentLabels, previousLabels := maps.Clone(deployment.Spec.Template.Labels), maps.Clone(replicaSet.Spec.Template.Labels)
	delete(currentLabels, appsv1.DefaultDeploymentUniqueLabelKey)
	delete(previousLabels, appsv1.DefaultDeploymentUniqueLabelKey)
	if !maps.Equal(currentLabels, previousLabels) {
		plan.OtherDifferences = append(plan.OtherDifferences, "Pod template labels")
	}
	if !maps.Equal(deployment.Spec.Template.Annotations, replicaSet.Spec.Template.Annotations) {
		plan.OtherDifferences = append(plan.OtherDifferences, "Pod template annotations")
	}
	currentSettings, previousSettings := current.DeepCopy(), previous.DeepCopy()
	for _, spec := range []*corev1.PodSpec{currentSettings, previousSettings} {
		for i := range spec.Containers {
			spec.Containers[i].Image = ""
		}
		for i := range spec.InitContainers {
			spec.InitContainers[i].Image = ""
		}
	}
	if !equality.Semantic.DeepEqual(currentSettings, previousSettings) {
		plan.OtherDifferences = append(plan.OtherDifferences, "Pod spec settings")
	}
}

func deploymentRevision(annotations map[string]string) int64 {
	revision, err := strconv.ParseInt(annotations[deploymentRevisionAnnotation], 10, 64)
	if err != nil {
		return 0
	}
	return revision
}

func changedContainerImages(current, previous []corev1.Container, init bool) []actions.DeploymentImageChange {
	previousImages := make(map[string]string, len(previous))
	for _, container := range previous {
		previousImages[container.Name] = container.Image
	}
	var changes []actions.DeploymentImageChange
	for _, container := range current {
		if image := previousImages[container.Name]; image != "" && image != container.Image {
			changes = append(changes, actions.DeploymentImageChange{Container: container.Name, Init: init, Current: container.Image, Previous: image})
		}
	}
	return changes
}

func deploymentSettingChanges(current, previous *corev1.PodSpec) []actions.DeploymentSettingChange {
	liveSettings, oldSettings := rollbackPodSettings(current), rollbackPodSettings(previous)
	fields := map[string]struct{}{}
	for field := range liveSettings {
		fields[field] = struct{}{}
	}
	for field := range oldSettings {
		fields[field] = struct{}{}
	}
	var changes []actions.DeploymentSettingChange
	for _, field := range slices.Sorted(maps.Keys(fields)) {
		if liveSettings[field] != oldSettings[field] {
			changes = append(changes, actions.DeploymentSettingChange{Field: field, Current: liveSettings[field], Previous: oldSettings[field]})
		}
	}
	return changes
}

// Only known display fields are returned. In particular, inline environment
// values, command arguments and Secret data are not part of this preview.
func rollbackPodSettings(spec *corev1.PodSpec) map[string]string {
	fields := map[string]string{
		"serviceAccountName": spec.ServiceAccountName, "priorityClassName": spec.PriorityClassName,
		"schedulerName": spec.SchedulerName, "dnsPolicy": string(spec.DNSPolicy),
		"restartPolicy": string(spec.RestartPolicy), "hostNetwork": strconv.FormatBool(spec.HostNetwork),
	}
	if spec.TerminationGracePeriodSeconds != nil {
		fields["terminationGracePeriodSeconds"] = strconv.FormatInt(*spec.TerminationGracePeriodSeconds, 10)
	}
	for key, value := range spec.NodeSelector {
		fields["nodeSelector."+key] = value
	}
	addContainers := func(kind string, containers []corev1.Container) {
		for _, container := range containers {
			prefix := kind + "." + container.Name
			fields[prefix+".imagePullPolicy"] = string(container.ImagePullPolicy)
			for resource, quantity := range container.Resources.Requests {
				fields[prefix+".resources.requests."+string(resource)] = quantity.String()
			}
			for resource, quantity := range container.Resources.Limits {
				fields[prefix+".resources.limits."+string(resource)] = quantity.String()
			}
			for i, source := range container.EnvFrom {
				if ref := source.ConfigMapRef; ref != nil {
					fields[fmt.Sprintf("%s.envFrom[%d].configMap", prefix, i)] = ref.Name
				}
			}
			for _, env := range container.Env {
				if env.ValueFrom != nil && env.ValueFrom.ConfigMapKeyRef != nil {
					ref := env.ValueFrom.ConfigMapKeyRef
					fields[prefix+".env."+env.Name+".configMapKey"] = ref.Name + "/" + ref.Key
				}
			}
		}
	}
	addContainers("containers", spec.Containers)
	addContainers("initContainers", spec.InitContainers)
	for _, volume := range spec.Volumes {
		prefix := "volumes." + volume.Name
		if source := volume.ConfigMap; source != nil {
			fields[prefix+".configMap"] = source.Name
			for _, item := range source.Items {
				fields[prefix+".configMap.keys."+item.Key] = item.Path
			}
		}
		if projection := volume.Projected; projection != nil {
			for i, source := range projection.Sources {
				if ref := source.ConfigMap; ref != nil {
					field := fmt.Sprintf("%s.projected[%d].configMap", prefix, i)
					fields[field] = ref.Name
					for _, item := range ref.Items {
						fields[field+".keys."+item.Key] = item.Path
					}
				}
			}
		}
	}
	return fields
}

func podConfigMapNames(spec *corev1.PodSpec) []string {
	names := map[string]struct{}{}
	for _, volume := range spec.Volumes {
		if volume.ConfigMap != nil {
			names[volume.ConfigMap.Name] = struct{}{}
		}
		if volume.Projected != nil {
			for _, source := range volume.Projected.Sources {
				if source.ConfigMap != nil {
					names[source.ConfigMap.Name] = struct{}{}
				}
			}
		}
	}
	for _, containers := range [][]corev1.Container{spec.Containers, spec.InitContainers} {
		for _, container := range containers {
			for _, source := range container.EnvFrom {
				if source.ConfigMapRef != nil {
					names[source.ConfigMapRef.Name] = struct{}{}
				}
			}
			for _, env := range container.Env {
				if env.ValueFrom != nil && env.ValueFrom.ConfigMapKeyRef != nil {
					names[env.ValueFrom.ConfigMapKeyRef.Name] = struct{}{}
				}
			}
		}
	}
	delete(names, "")
	if len(names) == 0 {
		return []string{}
	}
	return slices.Sorted(maps.Keys(names))
}

func (client *ActionClient) ApplyDeploymentRollback(ctx context.Context, target actions.MutationTarget, plan actions.DeploymentRollbackPlan) (actions.MutationResult, error) {
	if client == nil || client.unary == nil {
		return actions.MutationResult{}, errActionsClientUnavailable
	}
	if plan.UID == "" || plan.ResourceVersion == "" || len(plan.Images) == 0 {
		return actions.MutationResult{}, fmt.Errorf("rollback plan requires deployment preconditions and image changes")
	}
	containers := make(map[string][]map[string]string, 2)
	for _, image := range plan.Images {
		field := "containers"
		if image.Init {
			field = "initContainers"
		}
		containers[field] = append(containers[field], map[string]string{"name": image.Container, "image": image.Previous})
	}
	patch, err := json.Marshal(map[string]any{
		"metadata": map[string]string{"uid": plan.UID, "resourceVersion": plan.ResourceVersion},
		"spec":     map[string]any{"template": map[string]any{"spec": containers}},
	})
	if err != nil {
		return actions.MutationResult{}, fmt.Errorf("encode deployment image rollback: %w", err)
	}
	updated, err := client.unary.AppsV1().Deployments(target.Namespace).Patch(ctx, target.Name, types.StrategicMergePatchType, patch, metav1.PatchOptions{})
	if err != nil {
		return actions.MutationResult{}, fmt.Errorf("patch deployment rollback images: %w", err)
	}
	return actions.MutationResult{ResourceVersion: updated.ResourceVersion}, nil
}
