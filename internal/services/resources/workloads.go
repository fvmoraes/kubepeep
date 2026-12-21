package resources

import (
	"time"

	"github.com/fvmoraes/kubepeep/internal/services/dashboard"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type WorkloadStatus string

const (
	WorkloadHealthy     WorkloadStatus = "Healthy"
	WorkloadProgressing WorkloadStatus = "Progressing"
	WorkloadDegraded    WorkloadStatus = "Degraded"
	WorkloadSuspended   WorkloadStatus = "Suspended"
	WorkloadCompleted   WorkloadStatus = "Completed"
	WorkloadFailed      WorkloadStatus = "Failed"
	WorkloadUnknown     WorkloadStatus = "Unknown"
)

type WorkloadDTO struct {
	Secrets       []string          `json:"secrets,omitempty"`
	Resources     ResourceBudgetDTO `json:"resources"`
	Namespace     string            `json:"namespace"`
	Kind          string            `json:"kind"`
	Name          string            `json:"name"`
	UID           string            `json:"uid,omitempty"`
	Labels        map[string]string `json:"labels,omitempty"`
	Owner         *OwnerDTO         `json:"owner,omitempty"`
	ConfigMaps    []string          `json:"configMaps,omitempty"`
	PVCs          []string          `json:"pvcs,omitempty"`
	ConfigMapRefs []ConfigRefDTO    `json:"configMapRefs,omitempty"`
	SecretRefs    []ConfigRefDTO    `json:"secretRefs,omitempty"`
	Ready         *int64            `json:"ready"`
	Desired       *int64            `json:"desired"`
	Available     *int64            `json:"available"`
	Updated       *int64            `json:"updated"`
	Status        WorkloadStatus    `json:"status"`
	AgeSeconds    int64             `json:"ageSeconds"`
}

func (WorkloadDTO) resourceListItem() {}

func (dto WorkloadDTO) ListNamespace() string { return dto.Namespace }

type WorkloadDetailDTO struct {
	ConfigMaps []string            `json:"configMaps"`
	Secrets    []string            `json:"secrets"`
	Resources  ResourceBudgetDTO   `json:"resources"`
	Metadata   ResourceMetadataDTO `json:"metadata"`
	Kind       string              `json:"kind"`
	Ready      *int64              `json:"ready"`
	Desired    *int64              `json:"desired"`
	Available  *int64              `json:"available"`
	Updated    *int64              `json:"updated"`
	Status     WorkloadStatus      `json:"status"`
	Selector   map[string]string   `json:"selector"`
	RestartAt  *string             `json:"restartAt"`
	Conditions []ConditionDTO      `json:"conditions"`
	Containers []ContainerSpecDTO  `json:"containers"`
	Related    []ResourceRef       `json:"related"`
	PodHistory []PodHistoryEntry   `json:"podHistory,omitempty"`
}

func (WorkloadDetailDTO) resourceDetailItem() {}

func ConvertDeployment(value *appsv1.Deployment, now time.Time) WorkloadDTO {
	return withWorkloadIndex(workloadFromDashboard(dashboard.ClassifyDeployment(value, now)), string(value.UID), value.Labels, value.OwnerReferences, value.Spec.Template.Spec)
}

func ConvertStatefulSet(value *appsv1.StatefulSet, now time.Time) WorkloadDTO {
	return withWorkloadIndex(workloadFromDashboard(dashboard.ClassifyStatefulSetWithAvailability(value, true, now)), string(value.UID), value.Labels, value.OwnerReferences, value.Spec.Template.Spec)
}

func ConvertDaemonSet(value *appsv1.DaemonSet, now time.Time) WorkloadDTO {
	return withWorkloadIndex(workloadFromDashboard(dashboard.ClassifyDaemonSet(value, now)), string(value.UID), value.Labels, value.OwnerReferences, value.Spec.Template.Spec)
}

func ConvertJob(value *batchv1.Job, now time.Time) WorkloadDTO {
	return withWorkloadIndex(workloadFromDashboard(dashboard.ClassifyJob(value, now)), string(value.UID), value.Labels, value.OwnerReferences, value.Spec.Template.Spec)
}

// ConvertReplicaSet classifies an apps/v1 ReplicaSet without inventing health:
// ready==desired reads Healthy, anything else reads Progressing.
func ConvertReplicaSet(value *appsv1.ReplicaSet, now time.Time) WorkloadDTO {
	var desired, ready, available int64
	if value.Spec.Replicas != nil {
		desired = int64(*value.Spec.Replicas)
	}
	ready, available = int64(value.Status.ReadyReplicas), int64(value.Status.AvailableReplicas)
	status := WorkloadProgressing
	if ready == desired {
		status = WorkloadHealthy
	}
	return withWorkloadIndex(WorkloadDTO{Namespace: value.Namespace, Kind: "ReplicaSet", Name: value.Name, Ready: &ready, Desired: &desired, Available: &available, Updated: nil, Status: status, AgeSeconds: int64(now.Sub(value.CreationTimestamp.Time) / time.Second)}, string(value.UID), value.Labels, value.OwnerReferences, value.Spec.Template.Spec)
}

func ReplicaSetDetail(value *appsv1.ReplicaSet, related []ResourceRef, now time.Time) WorkloadDetailDTO {
	summary := ConvertReplicaSet(value, now)
	conditions := make([]ConditionDTO, 0, min(len(value.Status.Conditions), maximumConditions))
	for _, condition := range value.Status.Conditions {
		if len(conditions) == maximumConditions {
			break
		}
		conditions = append(conditions, conditionDTO(string(condition.Type), string(condition.Status), condition.Reason, condition.Message, condition.LastTransitionTime))
	}
	return workloadDetail(value, summary, selectorMap(value.Spec.Selector), value.Spec.Template.Annotations, conditions, value.Spec.Template.Spec.Containers, related)
}

func ConvertCronJob(value *batchv1.CronJob, jobs []batchv1.Job, now time.Time) WorkloadDTO {
	return ConvertCronJobWithHistory(value, jobs, jobs != nil, now)
}

// ConvertCronJobWithHistory refuses to infer a prioritized CronJob state from
// incomplete Job evidence. In particular, a truncated or unauthorized Job
// scan must not turn absence of a recent failure into Healthy.
func ConvertCronJobWithHistory(value *batchv1.CronJob, jobs []batchv1.Job, historyComplete bool, now time.Time) WorkloadDTO {
	result := workloadFromDashboard(dashboard.ClassifyCronJob(value, jobs, now))
	if !historyComplete {
		result.Status = WorkloadUnknown
	}
	return withWorkloadIndex(result, string(value.UID), value.Labels, value.OwnerReferences, value.Spec.JobTemplate.Spec.Template.Spec)
}

func withWorkloadIndex(value WorkloadDTO, uid string, labels map[string]string, owners []metav1.OwnerReference, spec corev1.PodSpec) WorkloadDTO {
	value.UID = uid
	value.Labels = limitedStringMap(labels)
	value.Owner = directOwner(owners)
	value.ConfigMaps = podConfigMapRefs(spec)
	value.Secrets = podSecretRefs(spec)
	value.ConfigMapRefs = podConfigMapRefsDetailed(spec)
	value.SecretRefs = podSecretRefsDetailed(spec)
	value.Resources = podBudget(spec)
	value.PVCs = podPVCRefs(spec)
	return value
}

func workloadFromDashboard(value dashboard.WorkloadDTO) WorkloadDTO {
	return WorkloadDTO{
		Namespace:  value.Namespace,
		Kind:       value.Kind,
		Name:       value.Name,
		Ready:      value.Ready,
		Desired:    value.Desired,
		Available:  value.Available,
		Updated:    value.Updated,
		Status:     WorkloadStatus(value.Status),
		AgeSeconds: value.AgeSeconds,
	}
}

func DeploymentDetail(value *appsv1.Deployment, related []ResourceRef, now time.Time) WorkloadDetailDTO {
	summary := ConvertDeployment(value, now)
	conditions := make([]ConditionDTO, 0, min(len(value.Status.Conditions), maximumConditions))
	for _, condition := range value.Status.Conditions {
		if len(conditions) == maximumConditions {
			break
		}
		conditions = append(conditions, conditionDTO(string(condition.Type), string(condition.Status), condition.Reason, condition.Message, condition.LastTransitionTime))
	}
	return workloadDetail(value, summary, selectorMap(value.Spec.Selector), value.Spec.Template.Annotations, conditions, value.Spec.Template.Spec.Containers, related)
}

func StatefulSetDetail(value *appsv1.StatefulSet, related []ResourceRef, now time.Time) WorkloadDetailDTO {
	summary := ConvertStatefulSet(value, now)
	conditions := make([]ConditionDTO, 0, min(len(value.Status.Conditions), maximumConditions))
	for _, condition := range value.Status.Conditions {
		if len(conditions) == maximumConditions {
			break
		}
		conditions = append(conditions, conditionDTO(string(condition.Type), string(condition.Status), condition.Reason, condition.Message, condition.LastTransitionTime))
	}
	return workloadDetail(value, summary, selectorMap(value.Spec.Selector), value.Spec.Template.Annotations, conditions, value.Spec.Template.Spec.Containers, related)
}

func DaemonSetDetail(value *appsv1.DaemonSet, related []ResourceRef, now time.Time) WorkloadDetailDTO {
	summary := ConvertDaemonSet(value, now)
	conditions := make([]ConditionDTO, 0, min(len(value.Status.Conditions), maximumConditions))
	for _, condition := range value.Status.Conditions {
		if len(conditions) == maximumConditions {
			break
		}
		conditions = append(conditions, conditionDTO(string(condition.Type), string(condition.Status), condition.Reason, condition.Message, condition.LastTransitionTime))
	}
	return workloadDetail(value, summary, selectorMap(value.Spec.Selector), value.Spec.Template.Annotations, conditions, value.Spec.Template.Spec.Containers, related)
}

func JobDetail(value *batchv1.Job, related []ResourceRef, now time.Time) WorkloadDetailDTO {
	summary := ConvertJob(value, now)
	conditions := make([]ConditionDTO, 0, min(len(value.Status.Conditions), maximumConditions))
	for _, condition := range value.Status.Conditions {
		if len(conditions) == maximumConditions {
			break
		}
		conditions = append(conditions, conditionDTO(string(condition.Type), string(condition.Status), condition.Reason, condition.Message, condition.LastTransitionTime))
	}
	return workloadDetail(value, summary, selectorMap(value.Spec.Selector), value.Spec.Template.Annotations, conditions, value.Spec.Template.Spec.Containers, related)
}

func CronJobDetail(value *batchv1.CronJob, jobs []batchv1.Job, related []ResourceRef, now time.Time) WorkloadDetailDTO {
	summary := ConvertCronJob(value, jobs, now)
	return workloadDetail(value, summary, nil, value.Spec.JobTemplate.Spec.Template.Annotations, []ConditionDTO{}, value.Spec.JobTemplate.Spec.Template.Spec.Containers, related)
}

func CronJobDetailWithHistory(value *batchv1.CronJob, jobs []batchv1.Job, historyComplete bool, related []ResourceRef, now time.Time) WorkloadDetailDTO {
	summary := ConvertCronJobWithHistory(value, jobs, historyComplete, now)
	return workloadDetail(value, summary, nil, value.Spec.JobTemplate.Spec.Template.Annotations, []ConditionDTO{}, value.Spec.JobTemplate.Spec.Template.Spec.Containers, related)
}

func workloadDetail(value metav1.Object, summary WorkloadDTO, selector map[string]string, annotations map[string]string, conditions []ConditionDTO, containers []corev1.Container, related []ResourceRef) WorkloadDetailDTO {
	if len(related) > maximumRelated {
		related = related[:maximumRelated]
	}
	return WorkloadDetailDTO{
		Metadata: ConvertMetadata(value), Kind: summary.Kind,
		ConfigMaps: summary.ConfigMaps, Secrets: summary.Secrets, Resources: summary.Resources,
		Ready: summary.Ready, Desired: summary.Desired, Available: summary.Available, Updated: summary.Updated,
		Status: summary.Status, Selector: selector, RestartAt: restartAnnotation(annotations),
		Conditions: conditions, Containers: ContainerSpecs(containers), Related: append([]ResourceRef(nil), related...),
	}
}

func restartAnnotation(annotations map[string]string) *string {
	value := annotations["kubectl.kubernetes.io/restartedAt"]
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return nil
	}
	canonical := parsed.UTC().Format(time.RFC3339)
	return &canonical
}
