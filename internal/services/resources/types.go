package resources

import "time"

const (
	DefaultListLimit          = 100
	MaximumListLimit          = 500
	MaximumNamespaces         = 100
	MaximumSearchBytes        = 256
	MaximumCursorBytes        = 16 << 10
	MaximumFanout             = 4 // compatibility name for the safe default
	DefaultFanout             = 4
	MaximumConfigurableFanout = 8
)

type Collection string

const (
	CollectionServiceAccounts        Collection = "service-accounts"
	CollectionRoles                  Collection = "roles"
	CollectionRoleBindings           Collection = "role-bindings"
	CollectionClusterRoles           Collection = "cluster-roles"
	CollectionClusterRoleBindings    Collection = "cluster-role-bindings"
	CollectionCRDs                   Collection = "customresourcedefinitions"
	CollectionPriorityClasses        Collection = "priority-classes"
	CollectionRuntimeClasses         Collection = "runtime-classes"
	CollectionMutatingWebhooks       Collection = "mutating-webhook-configurations"
	CollectionValidatingWebhooks     Collection = "validating-webhook-configurations"
	CollectionIngressClasses         Collection = "ingress-classes"
	CollectionNetworkPolicies        Collection = "network-policies"
	CollectionEndpoints              Collection = "endpoints"
	CollectionResourceQuotas         Collection = "resource-quotas"
	CollectionLimitRanges            Collection = "limit-ranges"
	CollectionHPAs                   Collection = "horizontalpodautoscalers"
	CollectionPDBs                   Collection = "poddisruptionbudgets"
	CollectionWorkloads              Collection = "workloads"
	CollectionPods                   Collection = "pods"
	CollectionEvents                 Collection = "events"
	CollectionServices               Collection = "services"
	CollectionIngresses              Collection = "ingresses"
	CollectionEndpointSlices         Collection = "endpoint-slices"
	CollectionConfigMaps             Collection = "configmaps"
	CollectionSecrets                Collection = "secrets"
	CollectionNodes                  Collection = "nodes"
	CollectionLeases                 Collection = "leases"
	CollectionPersistentVolumes      Collection = "persistent-volumes"
	CollectionPersistentVolumeClaims Collection = "persistent-volume-claims"
	CollectionVolumeAttachments      Collection = "volume-attachments"
	CollectionStorageClasses         Collection = "storage-classes"
	CollectionCSINodes               Collection = "csi-nodes"
	CollectionCSIDrivers             Collection = "csi-drivers"
)

type WorkloadKind string

const (
	WorkloadDeployments  WorkloadKind = "deployments"
	WorkloadStatefulSets WorkloadKind = "statefulsets"
	WorkloadDaemonSets   WorkloadKind = "daemonsets"
	WorkloadJobs         WorkloadKind = "jobs"
	WorkloadCronJobs     WorkloadKind = "cronjobs"
	WorkloadReplicaSets  WorkloadKind = "replicasets"
)

var canonicalWorkloadKinds = []WorkloadKind{
	WorkloadDeployments,
	WorkloadStatefulSets,
	WorkloadDaemonSets,
	WorkloadJobs,
	WorkloadCronJobs,
	WorkloadReplicaSets,
}

type SortOrder string

const (
	OrderAscending  SortOrder = "asc"
	OrderDescending SortOrder = "desc"
)

type FilterScope string

const (
	FilterScopePage       FilterScope = "page"
	FilterScopeCollection FilterScope = "collection"
)

// Selection is an immutable request binding. Callers should obtain it from the
// active selection coordinator and fence publication against Generation.
type Selection struct {
	Generation string
	Context    string
	Scope      string
	Namespaces []string
}

type PartialErrorDTO struct {
	Namespace string    `json:"namespace,omitempty"`
	Code      ErrorCode `json:"code"`
	Message   string    `json:"message"`
}

type CoverageDTO struct {
	RequestedNamespaces int               `json:"requestedNamespaces"`
	CompletedNamespaces int               `json:"completedNamespaces"`
	DeniedNamespaces    []string          `json:"deniedNamespaces"`
	Failed              []PartialErrorDTO `json:"failed"`
}

type PageDTO struct {
	JobRunsPartial bool        `json:"jobRunsPartial,omitempty"`
	Limit          int         `json:"limit"`
	Next           string      `json:"next"`
	Complete       bool        `json:"complete"`
	Truncated      bool        `json:"truncated"`
	FilterScope    FilterScope `json:"filterScope"`
}

// ListItem and DetailItem are sealed so adapters can only return DTOs owned by
// this package. In particular, corev1.Secret cannot instantiate a generic
// LIST/GET port.
type ListItem interface{ resourceListItem() }
type DetailItem interface{ resourceDetailItem() }

// NamespacedListItem exposes the row's own namespace so a cluster-wide LIST
// can be filtered back to an explicit scope without the caller knowing the
// concrete DTO. Only namespaced collections implement it; cluster-scoped DTOs
// deliberately do not, which keeps the global-in-scope strategy unavailable to
// them. The accessor is exported because adapters outside this package apply
// the filter, while ListItem itself stays sealed.
type NamespacedListItem interface {
	ListItem
	ListNamespace() string
}

type ListResult[T ListItem] struct {
	Items       []T
	Cursor      *CompositeCursor[T]
	Page        PageDTO
	Coverage    CoverageDTO
	CollectedAt time.Time
}

type ResourceRef struct {
	APIGroup  string `json:"apiGroup"`
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	UID       string `json:"uid"`
}

type ResourceMetadataDTO struct {
	Namespace         string            `json:"namespace"`
	Name              string            `json:"name"`
	UID               string            `json:"uid"`
	ResourceVersion   string            `json:"resourceVersion"`
	CreationTimestamp string            `json:"creationTimestamp"`
	Labels            map[string]string `json:"labels"`
}

type ConditionDTO struct {
	Type               string  `json:"type"`
	Status             string  `json:"status"`
	Reason             *string `json:"reason"`
	Message            *string `json:"message"`
	LastTransitionTime *string `json:"lastTransitionTime"`
}

type ContainerPortDTO struct {
	Name          *string `json:"name"`
	ContainerPort int32   `json:"containerPort"`
	Protocol      string  `json:"protocol"`
}

// ContainerProbeDTO reports only the presence of each probe kind for a container.
// Probe commands, HTTP paths/headers, ports and payloads never cross here (W4).
type ContainerProbeDTO struct {
	Liveness  bool `json:"liveness"`
	Readiness bool `json:"readiness"`
	Startup   bool `json:"startup"`
}

type ContainerSpecDTO struct {
	Resources   ResourceBudgetDTO        `json:"resources"`
	Environment []EnvironmentVariableDTO `json:"environment"`
	EnvFrom     []EnvironmentSourceDTO   `json:"envFrom"`
	Name        string                   `json:"name"`
	Image       string                   `json:"image"`
	Ports       []ContainerPortDTO       `json:"ports"`
}

type ReadyDTO struct {
	Current int64 `json:"current"`
	Desired int64 `json:"desired"`
}

type OwnerDTO struct {
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	APIVersion string `json:"apiVersion,omitempty"`
	UID        string `json:"uid,omitempty"`
}

// ConfigRefDTO is a structural ConfigMap/Secret reference carrying the optional
// flag and the reference kind, so the diagnostic engine can distinguish a
// required reference from an optional one (G1). It never carries data, keys or
// values. Kind is a bounded enum: Env, EnvFrom, Volume, Projected,
// ImagePullSecret.
type ConfigRefDTO struct {
	Name     string `json:"name"`
	Optional bool   `json:"optional"`
	Kind     string `json:"kind"`
}

type PodContainerDTO struct {
	Spec         ContainerSpecDTO `json:"spec"`
	Type         string           `json:"type"`
	Ready        *bool            `json:"ready"`
	RestartCount int64            `json:"restartCount"`
	State        string           `json:"state"`
	Reason       *string          `json:"reason"`
}
