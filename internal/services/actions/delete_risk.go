package actions

import "strings"

// DeleteRiskLevel is how much confirmation a delete needs.
//
//	RiskStandard   (1): the usual dialog with one acknowledgement checkbox.
//	RiskReinforced (2): the acknowledgement checkbox plus typing DELETE.
type DeleteRiskLevel int

const (
	RiskStandard   DeleteRiskLevel = 1
	RiskReinforced DeleteRiskLevel = 2

	// ReinforcedPhrase is the exact text a reinforced delete requires.
	ReinforcedPhrase = "DELETE"
)

// RiskReason says why a level was chosen. Reasons are stable codes the
// interface can show; they never contain object content.
type RiskReason string

const (
	// ReasonControllerRecreates: a live controller owner will recreate the object.
	ReasonControllerRecreates RiskReason = "controller_recreates"
	// ReasonEphemeralObject: the object is informational and expires on its own.
	ReasonEphemeralObject RiskReason = "ephemeral_object"
	// ReasonCriticalResource: a persistent, structural or access-controlling kind.
	ReasonCriticalResource RiskReason = "critical_resource"
	// ReasonCustomResource: an API outside the core Kubernetes groups; its
	// controllers and cascade behavior are unknown.
	ReasonCustomResource RiskReason = "custom_resource"
	// ReasonNoController: nothing is known to recreate the object.
	ReasonNoController RiskReason = "no_verified_controller"
	// ReasonOwnerUnverified: an owner is recorded, but it is missing, replaced,
	// terminating or of a kind not known to recreate this object.
	ReasonOwnerUnverified RiskReason = "owner_unverified"
	// ReasonFactsUnavailable: the object could not be inspected.
	ReasonFactsUnavailable RiskReason = "facts_unavailable"
)

// OwnerRef is one metadata.ownerReferences entry.
type OwnerRef struct {
	APIVersion string
	Kind       string
	Name       string
	UID        string
	Controller bool
}

// ObjectFacts is the metadata-only view the policy needs. It never carries
// spec, status, data or any Secret content.
type ObjectFacts struct {
	// Known is false when the object could not be inspected (for example the
	// caller may delete but not read it).
	Known       bool
	Exists      bool
	UID         string
	Terminating bool
	Finalizers  []string
	Owners      []OwnerRef
	// ServiceHasSelector is set only for Services, for the Endpoints rule.
	ServiceHasSelector bool
}

// OwnerState is what verifying a controller owner found.
type OwnerState struct {
	Exists      bool
	SameUID     bool
	Terminating bool
}

// DeleteSubject is everything the policy looks at for one object.
type DeleteSubject struct {
	Group    string
	Resource string
	Facts    ObjectFacts
	// Owner describes the controlling owner, when one is recorded and could be
	// looked up. Nil means it was not verified.
	Owner *OwnerState
	// Service describes the Service with the same name, for Endpoints.
	Service *ObjectFacts
}

// RiskAssessment is the policy decision for one object.
type RiskAssessment struct {
	Level  DeleteRiskLevel
	Reason RiskReason
}

func resourceKey(group, resource string) string { return group + "/" + resource }

// reinforcedResources never get the standard confirmation, whatever owns them.
// A GitOps tool or operator that owns one of these is not a guarantee of
// recovery, so ownership does not lower the level.
var reinforcedResources = map[string]bool{
	// Mandatory: workloads, persistence, networking, configuration, access.
	"apps/deployments":            true,
	"apps/statefulsets":           true,
	"apps/daemonsets":             true,
	"batch/cronjobs":              true,
	"/namespaces":                 true,
	"/persistentvolumes":          true,
	"/persistentvolumeclaims":     true,
	"/services":                   true,
	"networking.k8s.io/ingresses": true,
	"/secrets":                    true,
	"/configmaps":                 true,
	"apiextensions.k8s.io/customresourcedefinitions": true,
	"rbac.authorization.k8s.io/roles":                true,
	"rbac.authorization.k8s.io/clusterroles":         true,
	"rbac.authorization.k8s.io/rolebindings":         true,
	"rbac.authorization.k8s.io/clusterrolebindings":  true,
	"networking.k8s.io/networkpolicies":              true,
	// Identified as critical during analysis.
	"/nodes":                           true,
	"/serviceaccounts":                 true,
	"/resourcequotas":                  true,
	"/limitranges":                     true,
	"storage.k8s.io/storageclasses":    true,
	"storage.k8s.io/csidrivers":        true,
	"storage.k8s.io/volumeattachments": true,
	"networking.k8s.io/ingressclasses": true,
	"admissionregistration.k8s.io/mutatingwebhookconfigurations":   true,
	"admissionregistration.k8s.io/validatingwebhookconfigurations": true,
	"apiregistration.k8s.io/apiservices":                           true,
	"scheduling.k8s.io/priorityclasses":                            true,
	"policy/poddisruptionbudgets":                                  true,
	"autoscaling/horizontalpodautoscalers":                         true,
	"coordination.k8s.io/leases":                                   true,
}

// ephemeralResources are informational objects that expire on their own.
var ephemeralResources = map[string]bool{
	"/events":              true,
	"events.k8s.io/events": true,
}

// recreatingOwners maps a controller owner (group/Kind) to the resources it
// recreates when one is deleted. These are the built-in Kubernetes controllers;
// nothing here names a vendor or an operator.
var recreatingOwners = map[string][]string{
	"apps/ReplicaSet":        {"/pods"},
	"apps/StatefulSet":       {"/pods"},
	"apps/DaemonSet":         {"/pods"},
	"/ReplicationController": {"/pods"},
	"apps/Deployment":        {"apps/replicasets"},
	"/Service":               {"discovery.k8s.io/endpointslices"},
}

// OwnerResource is how to look up a recreating owner kind.
type OwnerResource struct {
	Group, Version, Resource string
}

// ownerResources resolves the owner kinds above to API resources. They are
// core Kubernetes types, so a static mapping is exact and needs no discovery.
var ownerResources = map[string]OwnerResource{
	"apps/ReplicaSet":        {Group: "apps", Version: "v1", Resource: "replicasets"},
	"apps/StatefulSet":       {Group: "apps", Version: "v1", Resource: "statefulsets"},
	"apps/DaemonSet":         {Group: "apps", Version: "v1", Resource: "daemonsets"},
	"/ReplicationController": {Group: "", Version: "v1", Resource: "replicationcontrollers"},
	"apps/Deployment":        {Group: "apps", Version: "v1", Resource: "deployments"},
	"/Service":               {Group: "", Version: "v1", Resource: "services"},
}

func ownerGroup(apiVersion string) string {
	if group, _, found := strings.Cut(apiVersion, "/"); found {
		return group
	}
	return ""
}

// OwnerKey is the policy key of an owner reference (group/Kind).
func OwnerKey(owner OwnerRef) string { return ownerGroup(owner.APIVersion) + "/" + owner.Kind }

// ControllingOwner returns the owner reference marked controller=true.
func ControllingOwner(owners []OwnerRef) (OwnerRef, bool) {
	for _, owner := range owners {
		if owner.Controller {
			return owner, true
		}
	}
	return OwnerRef{}, false
}

// RecreatingOwnerResource returns how to look up the controlling owner of an
// object, when the owner is a built-in kind known to recreate this resource.
func RecreatingOwnerResource(group, resource string, owners []OwnerRef) (OwnerRef, OwnerResource, bool) {
	owner, found := ControllingOwner(owners)
	if !found {
		return OwnerRef{}, OwnerResource{}, false
	}
	for _, child := range recreatingOwners[OwnerKey(owner)] {
		if child == resourceKey(group, resource) {
			return owner, ownerResources[OwnerKey(owner)], true
		}
	}
	return OwnerRef{}, OwnerResource{}, false
}

// ClassifyDelete decides how much confirmation deleting one object needs.
//
// The standard level is granted only on positive evidence that the object will
// come back: a controller owner that exists, has the recorded UID, is not being
// deleted, and is a built-in kind that recreates this resource. Everything else
// is reinforced, including every kind whose recreation cannot be verified, every
// custom resource, and every object that could not be inspected. Kind alone is
// never evidence.
func ClassifyDelete(subject DeleteSubject) RiskAssessment {
	key := resourceKey(subject.Group, subject.Resource)
	if reinforcedResources[key] {
		return RiskAssessment{Level: RiskReinforced, Reason: ReasonCriticalResource}
	}
	if !subject.Facts.Known {
		return RiskAssessment{Level: RiskReinforced, Reason: ReasonFactsUnavailable}
	}
	if ephemeralResources[key] {
		return RiskAssessment{Level: RiskStandard, Reason: ReasonEphemeralObject}
	}
	if key == "/endpoints" {
		// The endpoints controller rebuilds Endpoints only for a Service that
		// has a selector. A selector-less Service's Endpoints are hand-made.
		if subject.Service != nil && subject.Service.Known && subject.Service.Exists && !subject.Service.Terminating && subject.Service.ServiceHasSelector {
			return RiskAssessment{Level: RiskStandard, Reason: ReasonControllerRecreates}
		}
		return RiskAssessment{Level: RiskReinforced, Reason: ReasonNoController}
	}
	if _, _, ok := RecreatingOwnerResource(subject.Group, subject.Resource, subject.Facts.Owners); ok {
		if subject.Owner != nil && subject.Owner.Exists && subject.Owner.SameUID && !subject.Owner.Terminating {
			return RiskAssessment{Level: RiskStandard, Reason: ReasonControllerRecreates}
		}
		return RiskAssessment{Level: RiskReinforced, Reason: ReasonOwnerUnverified}
	}
	if _, hasController := ControllingOwner(subject.Facts.Owners); hasController {
		return RiskAssessment{Level: RiskReinforced, Reason: ReasonOwnerUnverified}
	}
	if !isCoreGroup(subject.Group) {
		return RiskAssessment{Level: RiskReinforced, Reason: ReasonCustomResource}
	}
	return RiskAssessment{Level: RiskReinforced, Reason: ReasonNoController}
}

// isCoreGroup reports whether a group is served by Kubernetes itself rather
// than by an extension.
func isCoreGroup(group string) bool {
	if group == "" || !strings.Contains(group, ".") {
		return true
	}
	return strings.HasSuffix(group, ".k8s.io") || group == "apps" || group == "batch"
}

// MaxRisk is the highest level of a batch: one reinforced object makes the
// whole batch reinforced.
func MaxRisk(levels ...DeleteRiskLevel) DeleteRiskLevel {
	highest := RiskStandard
	for _, level := range levels {
		if level > highest {
			highest = level
		}
	}
	return highest
}

// DeleteWarning is a cascade or dependency warning with a stable code.
type DeleteWarning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

var resourceWarnings = map[string]DeleteWarning{
	"/namespaces": {"namespace_cascade", "Deleting a Namespace deletes every object inside it: workloads, Services, Secrets, ConfigMaps, PersistentVolumeClaims and custom resources. It stays Terminating until every finalizer inside it completes."},
	"apiextensions.k8s.io/customresourcedefinitions": {"crd_cascade", "Deleting a CustomResourceDefinition removes the API and deletes every custom resource of that type in all namespaces, along with anything their controllers manage."},
	"/persistentvolumeclaims":                        {"storage_data", "Deleting a PersistentVolumeClaim can delete the bound volume and its data, depending on the volume's reclaim policy. Pods using it lose their storage."},
	"/persistentvolumes":                             {"storage_data", "Deleting a PersistentVolume can orphan or delete the underlying storage, depending on its reclaim policy. A bound claim loses its volume."},
	"apps/deployments":                               {"workload_cascade", "Deleting a workload also deletes the ReplicaSets and Pods it owns (background cascade), which interrupts the service it provides."},
	"apps/statefulsets":                              {"workload_cascade", "Deleting a StatefulSet deletes its Pods. PersistentVolumeClaims created from its templates are kept unless they are deleted separately."},
	"apps/daemonsets":                                {"workload_cascade", "Deleting a workload also deletes the Pods it owns (background cascade), which interrupts the service it provides."},
	"apps/replicasets":                               {"workload_cascade", "Deleting a ReplicaSet deletes its Pods. A Deployment that owns it creates a new one."},
	"batch/jobs":                                     {"workload_cascade", "Deleting a Job deletes its Pods, including running ones."},
	"batch/cronjobs":                                 {"workload_cascade", "Deleting a CronJob stops all future runs and deletes the Jobs and Pods it created."},
	"/services":                                      {"traffic_loss", "Deleting a Service stops traffic that uses it and releases its cluster IP and any load balancer."},
	"networking.k8s.io/ingresses":                    {"traffic_loss", "Deleting an Ingress stops external routing for its hosts and may release its load balancer."},
	"networking.k8s.io/networkpolicies":              {"network_exposure", "Deleting a NetworkPolicy can open traffic that it was restricting."},
	"/secrets":                                       {"config_dependency", "Workloads that mount or reference a Secret can fail to start or to authenticate once it is gone. Its content cannot be recovered from KubePeep."},
	"/configmaps":                                    {"config_dependency", "Workloads that mount or reference a ConfigMap can fail to start once it is gone."},
	"/serviceaccounts":                               {"identity_dependency", "Pods that run as this ServiceAccount cannot be created or lose their credentials."},
	"rbac.authorization.k8s.io/roles":                {"access_loss", "Deleting an access rule can remove permissions from people and controllers, possibly including your own."},
	"rbac.authorization.k8s.io/clusterroles":         {"access_loss", "Deleting an access rule can remove permissions from people and controllers, possibly including your own."},
	"rbac.authorization.k8s.io/rolebindings":         {"access_loss", "Deleting an access rule can remove permissions from people and controllers, possibly including your own."},
	"rbac.authorization.k8s.io/clusterrolebindings":  {"access_loss", "Deleting an access rule can remove permissions from people and controllers, possibly including your own."},
	"/nodes": {"node_removal", "Deleting a Node object removes it from the cluster's view. Its Pods are evicted and the node must re-register to return."},
}

const customResourceWarning = "Custom resources can own or manage other objects, including workloads and resources outside the cluster. Deleting one can cascade to them, and no recovery is guaranteed even when a GitOps tool or operator manages it."

// WarningsFor returns the cascade warnings for a resource type.
func WarningsFor(group, resource string) []DeleteWarning {
	if warning, ok := resourceWarnings[resourceKey(group, resource)]; ok {
		return []DeleteWarning{warning}
	}
	if !isCoreGroup(group) {
		return []DeleteWarning{{Code: "custom_resource_cascade", Message: customResourceWarning}}
	}
	return nil
}
