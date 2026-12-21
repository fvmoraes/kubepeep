package resources

import (
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/fvmoraes/kubepeep/internal/services/podhealth"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type PodDTO struct {
	ContainerCount     int                          `json:"containerCount"`
	Containers         []PodContainerSummaryDTO     `json:"containers"`
	ContainerResources map[string]ResourceBudgetDTO `json:"containerResources,omitempty"`
	Resources          ResourceBudgetDTO            `json:"resources"`
	Secrets            []string                     `json:"secrets,omitempty"`
	Namespace          string                       `json:"namespace"`
	Name               string                       `json:"name"`
	UID                string                       `json:"uid,omitempty"`
	Labels             map[string]string            `json:"labels,omitempty"`
	Status             string                       `json:"status"`
	Ready              ReadyDTO                     `json:"ready"`
	Restarts           int64                        `json:"restarts"`
	Node               *string                      `json:"node"`
	IP                 *string                      `json:"ip"`
	Owner              *OwnerDTO                    `json:"owner"`
	AgeSeconds         int64                        `json:"ageSeconds"`
	Problematic        bool                         `json:"problematic"`
	// Inventory-only reason for attention (for example CrashLoopBackOff or
	// Pending). Never container environment or Secret content.
	Reason        string         `json:"reason,omitempty"`
	Starting      bool           `json:"starting"`
	Terminating   bool           `json:"terminating,omitempty"`
	ConfigMaps    []string       `json:"configMaps,omitempty"`
	PVCs          []string       `json:"pvcs,omitempty"`
	ConfigMapRefs []ConfigRefDTO `json:"configMapRefs,omitempty"`
	SecretRefs    []ConfigRefDTO `json:"secretRefs,omitempty"`
	// PortNames is the sorted, deduplicated set of named container ports across
	// regular/init containers, used to resolve named Service targetPorts (W4).
	// Names only — never port numbers, addresses or probe payloads.
	PortNames []string `json:"portNames,omitempty"`
	// ContainerProbes reports probe presence per regular container (W4 probe/
	// restart correlation). Presence flags only — never probe commands/paths.
	ContainerProbes map[string]ContainerProbeDTO `json:"containerProbes,omitempty"`
}

// Inventory status only: never include container environment or Secret values.
type PodContainerSummaryDTO struct {
	Name   string  `json:"name"`
	Type   string  `json:"type"`
	State  string  `json:"state"`
	Status string  `json:"status"`
	Reason *string `json:"reason"`
}

func (PodDTO) resourceListItem() {}

func (dto PodDTO) ListNamespace() string { return dto.Namespace }

type PodDetailDTO struct {
	Metadata            ResourceMetadataDTO `json:"metadata"`
	Summary             PodDTO              `json:"summary"`
	Conditions          []ConditionDTO      `json:"conditions"`
	Containers          []PodContainerDTO   `json:"containers"`
	InitContainers      []PodContainerDTO   `json:"initContainers"`
	EphemeralContainers []PodContainerDTO   `json:"ephemeralContainers"`
	RelatedEvents       []ResourceRef       `json:"relatedEvents"`
	PodHistory          []PodHistoryEntry   `json:"podHistory,omitempty"`
}

func (PodDetailDTO) resourceDetailItem() {}

func ConvertPod(value *corev1.Pod, now time.Time) PodDTO {
	ready := int64(0)
	restarts := int64(0)
	for _, statuses := range [][]corev1.ContainerStatus{value.Status.ContainerStatuses, value.Status.InitContainerStatuses, value.Status.EphemeralContainerStatuses} {
		for _, status := range statuses {
			restarts += int64(max(status.RestartCount, 0))
		}
	}
	for _, status := range value.Status.ContainerStatuses {
		if status.Ready {
			ready++
		}
	}
	owner := directOwner(value.OwnerReferences)
	status := normalizePodPhase(value.Status.Phase)
	health := podhealth.Assess(value, now)
	return PodDTO{
		ContainerCount:     len(value.Spec.Containers) + len(value.Spec.InitContainers) + len(value.Spec.EphemeralContainers),
		Containers:         podContainerSummaries(value, health),
		Namespace:          value.Namespace,
		Resources:          podBudget(value.Spec),
		ContainerResources: podContainerBudgets(value.Spec),
		Secrets:            podSecretRefs(value.Spec),
		Name:               value.Name,
		UID:                string(value.UID),
		Labels:             limitedStringMap(value.Labels),
		Status:             status,
		Ready:              ReadyDTO{Current: ready, Desired: int64(len(value.Spec.Containers))},
		Restarts:           restarts,
		Node:               nullableString(value.Spec.NodeName),
		IP:                 nullableString(value.Status.PodIP),
		Owner:              owner,
		AgeSeconds:         ageSeconds(value.CreationTimestamp.Time, now),
		Problematic:        health.ProblemReason != "",
		Reason:             health.ProblemReason,
		Starting:           health.Starting,
		Terminating:        health.Terminating,
		ConfigMaps:         podConfigMapRefs(value.Spec),
		PVCs:               podPVCRefs(value.Spec),
		ConfigMapRefs:      podConfigMapRefsDetailed(value.Spec),
		SecretRefs:         podSecretRefsDetailed(value.Spec),
		PortNames:          podPortNames(value.Spec),
		ContainerProbes:    podContainerProbes(value.Spec),
	}
}

// podContainerProbes reports probe presence per regular container. Only the
// presence of each probe kind is projected; probe commands, HTTP paths/headers,
// ports and payloads never cross here (W4).
func podContainerProbes(spec corev1.PodSpec) map[string]ContainerProbeDTO {
	result := make(map[string]ContainerProbeDTO, len(spec.Containers))
	for _, container := range spec.Containers {
		flags := ContainerProbeDTO{
			Liveness:  container.LivenessProbe != nil,
			Readiness: container.ReadinessProbe != nil,
			Startup:   container.StartupProbe != nil,
		}
		if flags.Liveness || flags.Readiness || flags.Startup {
			result[container.Name] = flags
		}
	}
	return result
}

// podPortNames collects the sorted, deduplicated named container ports across
// regular and init containers. Only names are projected (W4 named-targetPort
// resolution); port numbers, addresses and probe payloads never cross here.
func podPortNames(spec corev1.PodSpec) []string {
	seen := make(map[string]struct{})
	var names []string
	for _, container := range append(append([]corev1.Container{}, spec.Containers...), spec.InitContainers...) {
		for _, port := range container.Ports {
			if port.Name == "" {
				continue
			}
			if _, ok := seen[port.Name]; ok {
				continue
			}
			seen[port.Name] = struct{}{}
			names = append(names, port.Name)
		}
	}
	sort.Strings(names)
	return names
}

func podContainerSummaries(value *corev1.Pod, health podhealth.Assessment) []PodContainerSummaryDTO {
	result := make([]PodContainerSummaryDTO, 0)
	appendGroup := func(names []string, statuses []corev1.ContainerStatus, kind string) {
		byName := make(map[string]corev1.ContainerStatus, len(statuses))
		for _, status := range statuses {
			byName[status.Name] = status
		}
		for _, name := range names {
			if len(result) >= maximumContainers {
				return
			}
			status := byName[name]
			detail := podContainer(ContainerSpecDTO{Name: name}, status, kind)
			tone := "inactive"
			switch {
			case health.Terminating || kind == "ephemeral" && status.State.Running == nil:
				// A Pod being removed and its optional debug containers do not affect readiness.
			case health.Starting && !status.Ready && (status.State.Terminated == nil || status.State.Terminated.ExitCode != 0):
				tone = "starting"
			case status.State.Running != nil:
				tone = "running"
				if !status.Ready && (kind == "regular" || kind == "init") && health.ProblemReason != "" {
					tone = "problem"
				}
			case status.State.Terminated != nil && status.State.Terminated.ExitCode != 0:
				tone = "problem"
			case status.State.Waiting != nil && health.ProblemReason != "":
				tone = "problem"
			}
			result = append(result, PodContainerSummaryDTO{Name: name, Type: kind, State: detail.State, Status: tone, Reason: detail.Reason})
		}
	}
	regular := make([]string, 0, len(value.Spec.Containers))
	for _, container := range value.Spec.Containers {
		regular = append(regular, container.Name)
	}
	init := make([]string, 0, len(value.Spec.InitContainers))
	for _, container := range value.Spec.InitContainers {
		init = append(init, container.Name)
	}
	ephemeral := make([]string, 0, len(value.Spec.EphemeralContainers))
	for _, container := range value.Spec.EphemeralContainers {
		ephemeral = append(ephemeral, container.Name)
	}
	appendGroup(regular, value.Status.ContainerStatuses, "regular")
	appendGroup(init, value.Status.InitContainerStatuses, "init")
	appendGroup(ephemeral, value.Status.EphemeralContainerStatuses, "ephemeral")
	return result
}

func podConfigMapRefs(spec corev1.PodSpec) []string {
	values := make([]string, 0)
	add := func(value string) {
		if value == "" {
			return
		}
		for _, existing := range values {
			if existing == value {
				return
			}
		}
		values = append(values, value)
	}
	for _, volume := range spec.Volumes {
		if volume.ConfigMap != nil {
			add(volume.ConfigMap.Name)
		}
		if volume.Projected != nil {
			for _, source := range volume.Projected.Sources {
				if source.ConfigMap != nil {
					add(source.ConfigMap.Name)
				}
			}
		}
	}
	containers := make([]corev1.Container, 0, len(spec.InitContainers)+len(spec.Containers))
	containers = append(containers, spec.InitContainers...)
	containers = append(containers, spec.Containers...)
	for _, ephemeral := range spec.EphemeralContainers {
		containers = append(containers, corev1.Container{Env: ephemeral.Env, EnvFrom: ephemeral.EnvFrom})
	}
	for _, container := range containers {
		for _, source := range container.EnvFrom {
			if source.ConfigMapRef != nil {
				add(source.ConfigMapRef.Name)
			}
		}
		for _, variable := range container.Env {
			if variable.ValueFrom != nil && variable.ValueFrom.ConfigMapKeyRef != nil {
				add(variable.ValueFrom.ConfigMapKeyRef.Name)
			}
		}
	}
	sort.Strings(values)
	return values
}

func podPVCRefs(spec corev1.PodSpec) []string {
	values := make([]string, 0)
	for _, volume := range spec.Volumes {
		if volume.PersistentVolumeClaim == nil || volume.PersistentVolumeClaim.ClaimName == "" {
			continue
		}
		if len(values) == 64 {
			break
		}
		values = append(values, volume.PersistentVolumeClaim.ClaimName)
	}
	sort.Strings(values)
	return slices.Compact(values)
}

// configRefCollector deduplicates structural references by name/kind/optional
// and keeps a deterministic order. It never stores data, keys or values.
type configRefCollector struct {
	seen   map[string]struct{}
	values []ConfigRefDTO
}

func (collector *configRefCollector) add(name, kind string, optional *bool) {
	if name == "" {
		return
	}
	isOptional := optional != nil && *optional
	key := name + "\x00" + kind + "\x00" + strconv.FormatBool(isOptional)
	if collector.seen == nil {
		collector.seen = make(map[string]struct{})
	}
	if _, ok := collector.seen[key]; ok {
		return
	}
	collector.seen[key] = struct{}{}
	collector.values = append(collector.values, ConfigRefDTO{Name: name, Optional: isOptional, Kind: kind})
}

func (collector *configRefCollector) result() []ConfigRefDTO {
	sort.Slice(collector.values, func(i, j int) bool {
		if collector.values[i].Name != collector.values[j].Name {
			return collector.values[i].Name < collector.values[j].Name
		}
		if collector.values[i].Kind != collector.values[j].Kind {
			return collector.values[i].Kind < collector.values[j].Kind
		}
		return collector.values[i].Optional != collector.values[j].Optional && !collector.values[i].Optional
	})
	return collector.values
}

func configMapContainers(spec corev1.PodSpec) []corev1.Container {
	containers := make([]corev1.Container, 0, len(spec.InitContainers)+len(spec.Containers)+len(spec.EphemeralContainers))
	containers = append(containers, spec.InitContainers...)
	containers = append(containers, spec.Containers...)
	for _, ephemeral := range spec.EphemeralContainers {
		containers = append(containers, corev1.Container{Env: ephemeral.Env, EnvFrom: ephemeral.EnvFrom})
	}
	return containers
}

// podConfigMapRefsDetailed projects structural ConfigMap references with the
// optional flag and kind (G1), mirroring podConfigMapRefs without changing it.
func podConfigMapRefsDetailed(spec corev1.PodSpec) []ConfigRefDTO {
	collector := configRefCollector{}
	for _, volume := range spec.Volumes {
		if volume.ConfigMap != nil {
			collector.add(volume.ConfigMap.Name, "Volume", volume.ConfigMap.Optional)
		}
		if volume.Projected != nil {
			for _, source := range volume.Projected.Sources {
				if source.ConfigMap != nil {
					collector.add(source.ConfigMap.Name, "Projected", source.ConfigMap.Optional)
				}
			}
		}
	}
	for _, container := range configMapContainers(spec) {
		for _, source := range container.EnvFrom {
			if source.ConfigMapRef != nil {
				collector.add(source.ConfigMapRef.Name, "EnvFrom", source.ConfigMapRef.Optional)
			}
		}
		for _, variable := range container.Env {
			if variable.ValueFrom != nil && variable.ValueFrom.ConfigMapKeyRef != nil {
				collector.add(variable.ValueFrom.ConfigMapKeyRef.Name, "Env", variable.ValueFrom.ConfigMapKeyRef.Optional)
			}
		}
	}
	return collector.result()
}

// podSecretRefsDetailed projects structural Secret references with the optional
// flag and kind (G1), mirroring podSecretRefs without changing it.
func podSecretRefsDetailed(spec corev1.PodSpec) []ConfigRefDTO {
	collector := configRefCollector{}
	for _, volume := range spec.Volumes {
		if volume.Secret != nil {
			collector.add(volume.Secret.SecretName, "Volume", volume.Secret.Optional)
		}
		if volume.Projected != nil {
			for _, source := range volume.Projected.Sources {
				if source.Secret != nil {
					collector.add(source.Secret.Name, "Projected", source.Secret.Optional)
				}
			}
		}
	}
	for _, ref := range spec.ImagePullSecrets {
		collector.add(ref.Name, "ImagePullSecret", nil)
	}
	for _, container := range configMapContainers(spec) {
		for _, source := range container.EnvFrom {
			if source.SecretRef != nil {
				collector.add(source.SecretRef.Name, "EnvFrom", source.SecretRef.Optional)
			}
		}
		for _, variable := range container.Env {
			if variable.ValueFrom != nil && variable.ValueFrom.SecretKeyRef != nil {
				collector.add(variable.ValueFrom.SecretKeyRef.Name, "Env", variable.ValueFrom.SecretKeyRef.Optional)
			}
		}
	}
	return collector.result()
}

func PodDetail(value *corev1.Pod, relatedEvents []ResourceRef, now time.Time) PodDetailDTO {
	conditions := make([]ConditionDTO, 0, min(len(value.Status.Conditions), maximumConditions))
	for _, condition := range value.Status.Conditions {
		if len(conditions) == maximumConditions {
			break
		}
		conditions = append(conditions, conditionDTO(string(condition.Type), string(condition.Status), condition.Reason, condition.Message, condition.LastTransitionTime))
	}
	if len(relatedEvents) > 100 {
		relatedEvents = relatedEvents[:100]
	}
	return PodDetailDTO{
		Metadata:            ConvertMetadata(value),
		Summary:             ConvertPod(value, now),
		Conditions:          conditions,
		Containers:          regularContainerDTOs(value.Spec.Containers, value.Status.ContainerStatuses, "regular"),
		InitContainers:      regularContainerDTOs(value.Spec.InitContainers, value.Status.InitContainerStatuses, "init"),
		EphemeralContainers: ephemeralContainerDTOs(value.Spec.EphemeralContainers, value.Status.EphemeralContainerStatuses),
		RelatedEvents:       append([]ResourceRef{}, relatedEvents...),
	}
}

func normalizePodPhase(phase corev1.PodPhase) string {
	switch phase {
	case corev1.PodRunning, corev1.PodPending, corev1.PodSucceeded, corev1.PodFailed:
		return string(phase)
	default:
		return "Unknown"
	}
}

func directOwner(references []metav1.OwnerReference) *OwnerDTO {
	if len(references) == 0 {
		return nil
	}
	selected := podhealth.ControllingOwner(references)
	if selected == nil {
		// Historical behavior: no controller means the first reference wins.
		selected = &references[0]
	}
	if selected.Kind == "" || selected.Name == "" {
		return nil
	}
	return &OwnerDTO{Kind: selected.Kind, Name: selected.Name, APIVersion: selected.APIVersion, UID: string(selected.UID)}
}

func regularContainerDTOs(specs []corev1.Container, statuses []corev1.ContainerStatus, containerType string) []PodContainerDTO {
	if len(specs) > maximumContainers {
		specs = specs[:maximumContainers]
	}
	byName := make(map[string]corev1.ContainerStatus, len(statuses))
	for _, status := range statuses {
		byName[status.Name] = status
	}
	result := make([]PodContainerDTO, 0, len(specs))
	for _, spec := range specs {
		converted := ContainerSpecs([]corev1.Container{spec})[0]
		result = append(result, podContainer(converted, byName[spec.Name], containerType))
	}
	return result
}

func ephemeralContainerDTOs(specs []corev1.EphemeralContainer, statuses []corev1.ContainerStatus) []PodContainerDTO {
	if len(specs) > maximumContainers {
		specs = specs[:maximumContainers]
	}
	byName := make(map[string]corev1.ContainerStatus, len(statuses))
	for _, status := range statuses {
		byName[status.Name] = status
	}
	result := make([]PodContainerDTO, 0, len(specs))
	for _, spec := range specs {
		converted := ContainerSpecDTO{Name: spec.Name, Image: spec.Image, Ports: []ContainerPortDTO{}, Resources: containerBudget(spec.Resources), Environment: containerEnvironment(spec.Env), EnvFrom: containerEnvFrom(spec.EnvFrom)}
		result = append(result, podContainer(converted, byName[spec.Name], "ephemeral"))
	}
	return result
}

func podContainer(spec ContainerSpecDTO, status corev1.ContainerStatus, containerType string) PodContainerDTO {
	result := PodContainerDTO{Spec: spec, Type: containerType, State: "unknown"}
	if status.Name == "" {
		return result
	}
	ready := status.Ready
	result.Ready = &ready
	if status.RestartCount > 0 {
		result.RestartCount = int64(status.RestartCount)
	}
	switch {
	case status.State.Waiting != nil:
		result.State = "waiting"
		result.Reason = nullableSanitized(status.State.Waiting.Reason, maximumMessageBytes)
	case status.State.Running != nil:
		result.State = "running"
	case status.State.Terminated != nil:
		result.State = "terminated"
		result.Reason = nullableSanitized(status.State.Terminated.Reason, maximumMessageBytes)
	}
	return result
}
