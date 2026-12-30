package actions

import "testing"

func controller(apiVersion, kind string) []OwnerRef {
	return []OwnerRef{{APIVersion: apiVersion, Kind: kind, Name: "owner", UID: "owner-uid", Controller: true}}
}

var liveOwner = &OwnerState{Exists: true, SameUID: true}

func known(owners ...OwnerRef) ObjectFacts {
	return ObjectFacts{Known: true, Exists: true, UID: "u", Owners: owners}
}

func TestEveryMandatoryReinforcedKindRequiresReinforcedConfirmation(t *testing.T) {
	t.Parallel()
	mandatory := []struct{ group, resource string }{
		{"apps", "deployments"}, {"apps", "statefulsets"}, {"apps", "daemonsets"}, {"batch", "cronjobs"},
		{"", "namespaces"}, {"", "persistentvolumes"}, {"", "persistentvolumeclaims"}, {"", "services"},
		{"networking.k8s.io", "ingresses"}, {"", "secrets"}, {"", "configmaps"},
		{"apiextensions.k8s.io", "customresourcedefinitions"},
		{"rbac.authorization.k8s.io", "roles"}, {"rbac.authorization.k8s.io", "clusterroles"},
		{"rbac.authorization.k8s.io", "rolebindings"}, {"rbac.authorization.k8s.io", "clusterrolebindings"},
		{"networking.k8s.io", "networkpolicies"},
	}
	for _, kind := range mandatory {
		// Even a verified, live controller owner must not lower the level of a
		// critical kind: GitOps or an operator is not a recovery guarantee.
		subject := DeleteSubject{Group: kind.group, Resource: kind.resource, Facts: known(controller("argoproj.io/v1alpha1", "Application")...), Owner: liveOwner}
		if got := ClassifyDelete(subject); got.Level != RiskReinforced || got.Reason != ReasonCriticalResource {
			t.Errorf("%s/%s = %+v, want reinforced critical_resource", kind.group, kind.resource, got)
		}
	}
}

func TestPodWithVerifiedControllerIsStandard(t *testing.T) {
	t.Parallel()
	for _, kind := range []struct{ apiVersion, kind string }{{"apps/v1", "ReplicaSet"}, {"apps/v1", "StatefulSet"}, {"apps/v1", "DaemonSet"}, {"v1", "ReplicationController"}} {
		got := ClassifyDelete(DeleteSubject{Resource: "pods", Facts: known(controller(kind.apiVersion, kind.kind)...), Owner: liveOwner})
		if got.Level != RiskStandard || got.Reason != ReasonControllerRecreates {
			t.Errorf("pod owned by %s = %+v", kind.kind, got)
		}
	}
}

func TestReplicaSetOfADeploymentAndEndpointSliceOfAServiceAreStandardOnlyWhenVerified(t *testing.T) {
	t.Parallel()
	rs := ClassifyDelete(DeleteSubject{Group: "apps", Resource: "replicasets", Facts: known(controller("apps/v1", "Deployment")...), Owner: liveOwner})
	slice := ClassifyDelete(DeleteSubject{Group: "discovery.k8s.io", Resource: "endpointslices", Facts: known(controller("v1", "Service")...), Owner: liveOwner})
	if rs.Level != RiskStandard || slice.Level != RiskStandard {
		t.Fatalf("rs=%+v slice=%+v", rs, slice)
	}
}

func TestOwnerThatCannotBeVerifiedNeverLowersTheLevel(t *testing.T) {
	t.Parallel()
	cases := map[string]*OwnerState{
		"owner not looked up": nil,
		"owner missing":       {Exists: false},
		"owner replaced":      {Exists: true, SameUID: false},
		"owner terminating":   {Exists: true, SameUID: true, Terminating: true},
	}
	for name, owner := range cases {
		got := ClassifyDelete(DeleteSubject{Resource: "pods", Facts: known(controller("apps/v1", "ReplicaSet")...), Owner: owner})
		if got.Level != RiskReinforced || got.Reason != ReasonOwnerUnverified {
			t.Errorf("%s = %+v, want reinforced owner_unverified", name, got)
		}
	}
}

func TestPodsWithoutAVerifiedRecreatingControllerAreReinforced(t *testing.T) {
	t.Parallel()
	standalone := ClassifyDelete(DeleteSubject{Resource: "pods", Facts: known()})
	if standalone.Level != RiskReinforced || standalone.Reason != ReasonNoController {
		t.Fatalf("standalone pod = %+v", standalone)
	}
	// A Job does not recreate a finished Pod, so its Pods are not assumed safe.
	job := ClassifyDelete(DeleteSubject{Resource: "pods", Facts: known(controller("batch/v1", "Job")...), Owner: liveOwner})
	if job.Level != RiskReinforced {
		t.Fatalf("job pod = %+v", job)
	}
	// A controller kind that does not recreate pods is not evidence either.
	wrong := ClassifyDelete(DeleteSubject{Resource: "pods", Facts: known(controller("apps/v1", "Deployment")...), Owner: liveOwner})
	if wrong.Level != RiskReinforced {
		t.Fatalf("pod owned directly by a Deployment ref = %+v", wrong)
	}
}

func TestOnlyAControllerReferenceCountsAsEvidence(t *testing.T) {
	t.Parallel()
	owners := []OwnerRef{{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: "rs", UID: "u", Controller: false}}
	if got := ClassifyDelete(DeleteSubject{Resource: "pods", Facts: known(owners...), Owner: liveOwner}); got.Level != RiskReinforced {
		t.Fatalf("a non-controller owner reference must not lower the level: %+v", got)
	}
}

func TestEndpointsAreStandardOnlyForAServiceWithASelector(t *testing.T) {
	t.Parallel()
	withSelector := &ObjectFacts{Known: true, Exists: true, ServiceHasSelector: true}
	if got := ClassifyDelete(DeleteSubject{Resource: "endpoints", Facts: known(), Service: withSelector}); got.Level != RiskStandard {
		t.Fatalf("selector service endpoints = %+v", got)
	}
	for name, service := range map[string]*ObjectFacts{
		"no selector": {Known: true, Exists: true},
		"no service":  {Known: true, Exists: false},
		"terminating": {Known: true, Exists: true, ServiceHasSelector: true, Terminating: true},
		"unknown":     nil,
	} {
		if got := ClassifyDelete(DeleteSubject{Resource: "endpoints", Facts: known(), Service: service}); got.Level != RiskReinforced {
			t.Errorf("%s = %+v, want reinforced", name, got)
		}
	}
}

func TestEventsAreStandardAndCustomResourcesAreAlwaysReinforced(t *testing.T) {
	t.Parallel()
	if got := ClassifyDelete(DeleteSubject{Resource: "events", Facts: known()}); got.Level != RiskStandard || got.Reason != ReasonEphemeralObject {
		t.Fatalf("event = %+v", got)
	}
	for _, group := range []string{"sql.cnrm.cloud.google.com", "crossplane.io", "networking.istio.io", "argoproj.io", "cert-manager.io", "monitoring.coreos.com"} {
		got := ClassifyDelete(DeleteSubject{Group: group, Resource: "things", Facts: known(controller("v1", "Service")...), Owner: liveOwner})
		if got.Level != RiskReinforced {
			t.Errorf("custom resource of %s = %+v", group, got)
		}
	}
	if got := ClassifyDelete(DeleteSubject{Group: "example.com", Resource: "things", Facts: known()}); got.Reason != ReasonCustomResource {
		t.Fatalf("reason = %s", got.Reason)
	}
}

func TestAnObjectThatCannotBeInspectedIsReinforcedUnlessItIsCritical(t *testing.T) {
	t.Parallel()
	got := ClassifyDelete(DeleteSubject{Resource: "pods", Facts: ObjectFacts{Known: false}})
	if got.Level != RiskReinforced || got.Reason != ReasonFactsUnavailable {
		t.Fatalf("%+v", got)
	}
}

func TestBatchLevelIsTheHighestLevel(t *testing.T) {
	t.Parallel()
	if MaxRisk(RiskStandard, RiskStandard) != RiskStandard || MaxRisk(RiskStandard, RiskReinforced, RiskStandard) != RiskReinforced || MaxRisk() != RiskStandard {
		t.Fatal("batch level must be the maximum")
	}
}

func TestKindsWithCascadeOrDependencyImpactWarnAboutIt(t *testing.T) {
	t.Parallel()
	for _, kind := range []struct{ group, resource, code string }{
		{"", "namespaces", "namespace_cascade"},
		{"apiextensions.k8s.io", "customresourcedefinitions", "crd_cascade"},
		{"", "persistentvolumeclaims", "storage_data"},
		{"", "persistentvolumes", "storage_data"},
		{"apps", "deployments", "workload_cascade"},
		{"apps", "statefulsets", "workload_cascade"},
		{"apps", "daemonsets", "workload_cascade"},
		{"apps", "replicasets", "workload_cascade"},
		{"batch", "jobs", "workload_cascade"},
		{"batch", "cronjobs", "workload_cascade"},
		{"", "services", "traffic_loss"},
		{"networking.k8s.io", "ingresses", "traffic_loss"},
		{"networking.k8s.io", "networkpolicies", "network_exposure"},
		{"", "secrets", "config_dependency"},
		{"", "configmaps", "config_dependency"},
		{"", "serviceaccounts", "identity_dependency"},
		{"rbac.authorization.k8s.io", "roles", "access_loss"},
		{"rbac.authorization.k8s.io", "clusterrolebindings", "access_loss"},
		{"", "nodes", "node_removal"},
	} {
		warnings := WarningsFor(kind.group, kind.resource)
		if len(warnings) != 1 || warnings[0].Code != kind.code || warnings[0].Message == "" {
			t.Errorf("%s/%s warnings = %+v, want %s", kind.group, kind.resource, warnings, kind.code)
		}
	}
	if warnings := WarningsFor("sql.cnrm.cloud.google.com", "sqldatabases"); len(warnings) != 1 || warnings[0].Code != "custom_resource_cascade" {
		t.Fatalf("custom resources must warn about unknown cascades: %v", warnings)
	}
	if warnings := WarningsFor("", "pods"); len(warnings) != 0 {
		t.Fatalf("a Pod has no cascade to warn about: %v", warnings)
	}
}
