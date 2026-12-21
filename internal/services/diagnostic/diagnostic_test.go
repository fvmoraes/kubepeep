package diagnostic

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fvmoraes/kubepeep/internal/services/resources"
)

func completeCoverage(topic resources.Topic) resources.IndexCoverage {
	return resources.IndexCoverage{Topic: topic, State: resources.CacheStateFresh, Complete: true}
}

func workload(name string, desired, available *int64) resources.WorkloadDTO {
	return resources.WorkloadDTO{Namespace: "portal", Kind: "Deployment", Name: name, UID: "uid-" + name, Desired: desired, Available: available}
}

func int64Ptr(value int64) *int64 { return &value }

func find(findings []Finding, rule, name string) *Finding {
	for i := range findings {
		if findings[i].Rule == rule && findings[i].Subject.Name == name {
			return &findings[i]
		}
	}
	return nil
}

func TestWorkloadAvailabilityExercisesCertaintyStates(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		workload   resources.WorkloadDTO
		coverage   []resources.IndexCoverage
		denied     []SourceRef
		want       Certainty
		wantImpact Impact
		wantCode   string
	}{
		{
			name:     "observed shortfall is confirmed critical",
			workload: workload("api", int64Ptr(3), int64Ptr(0)),
			coverage: []resources.IndexCoverage{completeCoverage(resources.TopicWorkloads)},
			want:     Confirmed, wantImpact: Critical, wantCode: "ReplicasUnavailable",
		},
		{
			name:     "scale to zero is not applicable",
			workload: workload("api", int64Ptr(0), int64Ptr(0)),
			coverage: []resources.IndexCoverage{completeCoverage(resources.TopicWorkloads)},
			want:     NotApplicable, wantImpact: Info, wantCode: "ScaledToZero",
		},
		{
			name:     "missing counts are unknown",
			workload: workload("api", nil, int64Ptr(0)),
			coverage: []resources.IndexCoverage{completeCoverage(resources.TopicWorkloads)},
			want:     Unknown, wantImpact: Warning, wantCode: "ReplicasUnavailable",
		},
		{
			name:     "incomplete source caps certainty",
			workload: workload("api", int64Ptr(3), int64Ptr(0)),
			coverage: []resources.IndexCoverage{{Topic: resources.TopicWorkloads, State: resources.CacheStatePartial, Complete: false}},
			want:     Incomplete, wantImpact: Critical, wantCode: "ReplicasUnavailable",
		},
		{
			name:     "denied source is permission denied",
			workload: workload("api", int64Ptr(3), int64Ptr(0)),
			coverage: []resources.IndexCoverage{completeCoverage(resources.TopicWorkloads)},
			denied:   []SourceRef{{Topic: resources.TopicWorkloads, Namespace: "portal"}},
			want:     PermissionDenied, wantImpact: Warning, wantCode: "ReplicasUnavailable",
		},
		{
			name:     "absent coverage is unknown not absence",
			workload: workload("api", int64Ptr(3), int64Ptr(0)),
			coverage: nil,
			want:     Unknown, wantImpact: Warning, wantCode: "ReplicasUnavailable",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			index := resources.LocalIndexSnapshot{Generation: "gen", Coverage: tc.coverage, Workloads: []resources.WorkloadDTO{tc.workload}}
			got := Evaluate(Input{Index: index, Denied: tc.denied, Now: time.Unix(1_800_000_000, 0)})
			finding := find(got, "W2", "api")
			if finding == nil {
				t.Fatalf("expected a W2 finding, got %#v", got)
			}
			if finding.Certainty != tc.want || finding.Impact != tc.wantImpact || finding.Code != tc.wantCode {
				t.Fatalf("finding = %#v, want certainty=%s impact=%s code=%s", finding, tc.want, tc.wantImpact, tc.wantCode)
			}
			if finding.Subject.UID != "uid-api" {
				t.Fatalf("finding must carry the subject UID: %#v", finding.Subject)
			}
		})
	}
}

func TestWorkloadHealthyProducesNoFinding(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		Coverage:   []resources.IndexCoverage{completeCoverage(resources.TopicWorkloads)},
		Workloads:  []resources.WorkloadDTO{workload("api", int64Ptr(3), int64Ptr(3))},
	}
	if got := Evaluate(Input{Index: index}); find(got, "W2", "api") != nil {
		t.Fatalf("healthy workload must not produce a finding: %#v", got)
	}
}

func configMapIndex(consumersWorkloads, consumersPods []string, coverage []resources.IndexCoverage) resources.LocalIndexSnapshot {
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		Coverage:   coverage,
		ConfigMaps: []resources.ConfigMapListDTO{{Namespace: "portal", Name: "portal-config", UID: "uid-cm"}},
	}
	if len(consumersWorkloads) > 0 {
		index.Workloads = []resources.WorkloadDTO{{Namespace: "portal", Kind: "Deployment", Name: "api", ConfigMaps: consumersWorkloads}}
	}
	if len(consumersPods) > 0 {
		index.Pods = []resources.PodDTO{{Namespace: "portal", Name: "api-abc", ConfigMaps: consumersPods}}
	}
	return index
}

func TestConfigMapOrphanExercisesAbsenceCertainty(t *testing.T) {
	t.Parallel()
	bothComplete := []resources.IndexCoverage{completeCoverage(resources.TopicWorkloads), completeCoverage(resources.TopicPods)}
	cases := []struct {
		name     string
		index    resources.LocalIndexSnapshot
		denied   []SourceRef
		want     Certainty
		wantFind bool
	}{
		{
			name:  "no consumer with complete sources is potential info",
			index: configMapIndex(nil, nil, bothComplete),
			want:  Potential, wantFind: true,
		},
		{
			name:     "a workload consumer is a legitimate negative",
			index:    configMapIndex([]string{"portal-config"}, nil, bothComplete),
			wantFind: false,
		},
		{
			name:     "a pod consumer is a legitimate negative",
			index:    configMapIndex(nil, []string{"portal-config"}, bothComplete),
			wantFind: false,
		},
		{
			name:   "denied consumer source is permission denied",
			index:  configMapIndex(nil, nil, bothComplete),
			denied: []SourceRef{{Topic: resources.TopicPods, Namespace: "portal"}},
			want:   PermissionDenied, wantFind: true,
		},
		{
			name:  "incomplete consumer source is incomplete",
			index: configMapIndex(nil, nil, []resources.IndexCoverage{completeCoverage(resources.TopicWorkloads), {Topic: resources.TopicPods, State: resources.CacheStatePartial, Complete: false}}),
			want:  Incomplete, wantFind: true,
		},
		{
			name:  "unknown consumer source is unknown",
			index: configMapIndex(nil, nil, []resources.IndexCoverage{completeCoverage(resources.TopicWorkloads)}),
			want:  Unknown, wantFind: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := Evaluate(Input{Index: tc.index, Denied: tc.denied})
			finding := find(got, "C3", "portal-config")
			if !tc.wantFind {
				if finding != nil {
					t.Fatalf("expected no orphan finding, got %#v", finding)
				}
				return
			}
			if finding == nil {
				t.Fatalf("expected an orphan finding, got %#v", got)
			}
			if finding.Certainty != tc.want {
				t.Fatalf("certainty = %s, want %s", finding.Certainty, tc.want)
			}
			if finding.Impact != Info {
				t.Fatalf("orphan impact must be Info (waste indication), got %s", finding.Impact)
			}
			if finding.Certainty == Confirmed {
				t.Fatal("abandonment must never be Confirmed")
			}
		})
	}
}

// Removing or degrading a necessary consumer source must never raise the
// certainty of an absence claim above Potential, and never to Confirmed.
func TestRemovingSourceNeverIncreasesAbsenceCertainty(t *testing.T) {
	t.Parallel()
	base := configMapIndex(nil, nil, []resources.IndexCoverage{completeCoverage(resources.TopicWorkloads), completeCoverage(resources.TopicPods)})
	baseFinding := find(Evaluate(Input{Index: base}), "C3", "portal-config")
	if baseFinding == nil || baseFinding.Certainty != Potential {
		t.Fatalf("baseline must be Potential: %#v", baseFinding)
	}
	degradations := []struct {
		name   string
		mutate func(*resources.LocalIndexSnapshot)
		denied []SourceRef
	}{
		{"drop pods coverage", func(s *resources.LocalIndexSnapshot) {
			s.Coverage = []resources.IndexCoverage{completeCoverage(resources.TopicWorkloads)}
		}, nil},
		{"partial pods", func(s *resources.LocalIndexSnapshot) {
			s.Coverage[1] = resources.IndexCoverage{Topic: resources.TopicPods, State: resources.CacheStatePartial, Complete: false}
		}, nil},
		{"deny pods", func(s *resources.LocalIndexSnapshot) {}, []SourceRef{{Topic: resources.TopicPods, Namespace: "portal"}}},
		{"drop workloads coverage", func(s *resources.LocalIndexSnapshot) {
			s.Coverage = []resources.IndexCoverage{completeCoverage(resources.TopicPods)}
		}, nil},
	}
	for _, d := range degradations {
		t.Run(d.name, func(t *testing.T) {
			t.Parallel()
			index := configMapIndex(nil, nil, []resources.IndexCoverage{completeCoverage(resources.TopicWorkloads), completeCoverage(resources.TopicPods)})
			d.mutate(&index)
			finding := find(Evaluate(Input{Index: index, Denied: d.denied}), "C3", "portal-config")
			if finding == nil {
				t.Fatalf("expected a finding with a gap, got none")
			}
			if finding.Certainty == Confirmed || finding.Certainty == Potential {
				t.Fatalf("degrading a source must weaken absence certainty, got %s", finding.Certainty)
			}
			if len(finding.Gaps) == 0 {
				t.Fatalf("degraded finding must declare a gap: %#v", finding)
			}
		})
	}
}

func TestEvaluateIsDeterministic(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		Coverage:   []resources.IndexCoverage{completeCoverage(resources.TopicWorkloads), completeCoverage(resources.TopicPods)},
		Workloads:  []resources.WorkloadDTO{workload("zeta", int64Ptr(2), int64Ptr(1)), workload("alpha", int64Ptr(1), int64Ptr(0))},
		ConfigMaps: []resources.ConfigMapListDTO{{Namespace: "portal", Name: "unused", UID: "uid-cm"}},
	}
	input := Input{Index: index, Now: time.Unix(1_800_000_000, 0)}
	first := Evaluate(input)
	second := Evaluate(input)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("evaluation is not deterministic:\n%#v\n%#v", first, second)
	}
	if len(first) < 4 || first[0].Rule != "C1" || first[0].Subject.Namespace != "portal" {
		t.Fatalf("findings must be stably ordered by rule then subject: %#v", first)
	}
	if first[1].Rule != "C3" || first[1].Subject.Name != "unused" {
		t.Fatalf("C3 must follow the C1 inventory: %#v", first)
	}
	if first[2].Subject.Name != "alpha" || first[3].Subject.Name != "zeta" {
		t.Fatalf("W2 findings must be ordered by subject name: %#v", first)
	}
}

func TestServiceSelectorExercisesCertaintyStates(t *testing.T) {
	t.Parallel()
	selector := map[string]string{"app": "portal"}
	cases := []struct {
		name     string
		service  resources.ServiceDTO
		pods     []resources.PodDTO
		coverage []resources.IndexCoverage
		denied   []SourceRef
		want     Certainty
		wantFind bool
	}{
		{
			name:     "no matching pod with complete source is potential",
			service:  resources.ServiceDTO{Namespace: "portal", Name: "portal", UID: "uid-svc", Type: "ClusterIP", Selector: selector},
			coverage: []resources.IndexCoverage{completeCoverage(resources.TopicPods)},
			want:     Potential, wantFind: true,
		},
		{
			name:     "a matching pod is a legitimate negative",
			service:  resources.ServiceDTO{Namespace: "portal", Name: "portal", UID: "uid-svc", Type: "ClusterIP", Selector: selector},
			pods:     []resources.PodDTO{{Namespace: "portal", Name: "api-abc", Labels: map[string]string{"app": "portal"}}},
			coverage: []resources.IndexCoverage{completeCoverage(resources.TopicPods)},
			wantFind: false,
		},
		{
			name:     "external name is not applicable",
			service:  resources.ServiceDTO{Namespace: "portal", Name: "portal", UID: "uid-svc", Type: "ExternalName", Selector: selector},
			coverage: []resources.IndexCoverage{completeCoverage(resources.TopicPods)},
			want:     NotApplicable, wantFind: true,
		},
		{
			name:     "selector-less service is not applicable",
			service:  resources.ServiceDTO{Namespace: "portal", Name: "portal", UID: "uid-svc", Type: "ClusterIP"},
			coverage: []resources.IndexCoverage{completeCoverage(resources.TopicPods)},
			want:     NotApplicable, wantFind: true,
		},
		{
			name:     "denied pod source is permission denied",
			service:  resources.ServiceDTO{Namespace: "portal", Name: "portal", UID: "uid-svc", Type: "ClusterIP", Selector: selector},
			coverage: []resources.IndexCoverage{completeCoverage(resources.TopicPods)},
			denied:   []SourceRef{{Topic: resources.TopicPods, Namespace: "portal"}},
			want:     PermissionDenied, wantFind: true,
		},
		{
			name:     "incomplete pod source is incomplete",
			service:  resources.ServiceDTO{Namespace: "portal", Name: "portal", UID: "uid-svc", Type: "ClusterIP", Selector: selector},
			coverage: []resources.IndexCoverage{{Topic: resources.TopicPods, State: resources.CacheStatePartial, Complete: false}},
			want:     Incomplete, wantFind: true,
		},
		{
			name:     "unknown pod source is unknown",
			service:  resources.ServiceDTO{Namespace: "portal", Name: "portal", UID: "uid-svc", Type: "ClusterIP", Selector: selector},
			coverage: nil,
			want:     Unknown, wantFind: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			index := resources.LocalIndexSnapshot{Generation: "gen", Coverage: tc.coverage, Services: []resources.ServiceDTO{tc.service}, Pods: tc.pods}
			got := Evaluate(Input{Index: index, Denied: tc.denied})
			finding := find(got, "N1", "portal")
			if !tc.wantFind {
				if finding != nil {
					t.Fatalf("expected no N1 finding, got %#v", finding)
				}
				return
			}
			if finding == nil {
				t.Fatalf("expected an N1 finding, got %#v", got)
			}
			if finding.Certainty != tc.want {
				t.Fatalf("certainty = %s, want %s", finding.Certainty, tc.want)
			}
			if finding.Domain != DomainNetwork {
				t.Fatalf("N1 must belong to the Network domain: %#v", finding)
			}
			if finding.Certainty == Confirmed {
				t.Fatal("zero matching pods must never be Confirmed (scale-to-zero/rollout)")
			}
		})
	}
}

func TestFindingsCarryDomainFromRuleFamily(t *testing.T) {
	t.Parallel()
	desired, available := int64(3), int64(0)
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		Coverage:   []resources.IndexCoverage{completeCoverage(resources.TopicWorkloads), completeCoverage(resources.TopicPods)},
		Workloads:  []resources.WorkloadDTO{{Namespace: "portal", Kind: "Deployment", Name: "api", Desired: &desired, Available: &available}},
		ConfigMaps: []resources.ConfigMapListDTO{{Namespace: "portal", Name: "unused", UID: "uid-cm"}},
		Services:   []resources.ServiceDTO{{Namespace: "portal", Name: "portal", Type: "ClusterIP", Selector: map[string]string{"app": "portal"}}},
	}
	got := Evaluate(Input{Index: index})
	domains := map[string]Domain{}
	for _, finding := range got {
		domains[finding.Rule] = finding.Domain
	}
	if domains["W2"] != DomainWorkload || domains["C3"] != DomainConfig || domains["N1"] != DomainNetwork {
		t.Fatalf("rule families must map to domains: %#v", domains)
	}
}

func TestPodAttentionProjectsKnownReasonsWithoutFreeText(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		pod        resources.PodDTO
		want       Certainty
		wantImpact Impact
		wantCode   string
		wantFind   bool
	}{
		{"crashloop is confirmed warning", resources.PodDTO{Namespace: "portal", Name: "api", UID: "uid", Reason: "CrashLoopBackOff"}, Confirmed, Warning, "CrashLoopBackOff", true},
		{"oom is confirmed critical", resources.PodDTO{Namespace: "portal", Name: "api", UID: "uid", Reason: "OOMKilled"}, Confirmed, Critical, "OOMKilled", true},
		{"starting is not applicable", resources.PodDTO{Namespace: "portal", Name: "api", UID: "uid", Starting: true, Reason: "Pending"}, NotApplicable, Info, "Transitional", true},
		{"terminating is not applicable", resources.PodDTO{Namespace: "portal", Name: "api", UID: "uid", Terminating: true}, NotApplicable, Info, "Transitional", true},
		{"high restarts stays potential", resources.PodDTO{Namespace: "portal", Name: "api", UID: "uid", Reason: "HighRestarts", Restarts: 9}, Potential, Warning, "HighRestarts", true},
		{"healthy pod has no finding", resources.PodDTO{Namespace: "portal", Name: "api", UID: "uid", Status: "Running"}, "", "", "", false},
		{"unrecognized reason is unknown", resources.PodDTO{Namespace: "portal", Name: "api", UID: "uid", Reason: "SomethingOdd"}, Unknown, Warning, "SomethingOdd", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			index := resources.LocalIndexSnapshot{Generation: "gen", Pods: []resources.PodDTO{tc.pod}}
			got := Evaluate(Input{Index: index})
			finding := find(got, "W1", "api")
			if !tc.wantFind {
				if finding != nil {
					t.Fatalf("expected no W1 finding: %#v", finding)
				}
				return
			}
			if finding == nil || finding.Certainty != tc.want || finding.Impact != tc.wantImpact || finding.Code != tc.wantCode {
				t.Fatalf("finding=%#v want certainty=%s impact=%s code=%s", finding, tc.want, tc.wantImpact, tc.wantCode)
			}
			if finding.Domain != DomainWorkload {
				t.Fatalf("W1 must be Workload domain: %#v", finding)
			}
		})
	}
}

func TestWarningEventsGroupByObjectUIDAndNormalizeReason(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{Generation: "gen", Events: []resources.EventDTO{
		{Namespace: "portal", Name: "e1", UID: "ev1", ObjectKind: "Pod", ObjectNamespace: "portal", ObjectName: "api", ObjectUID: "uid-pod", Reason: "Unhealthy", Type: "Warning", Count: 2, Message: "secret-leak-canary"},
		{Namespace: "portal", Name: "e2", UID: "ev2", ObjectKind: "Pod", ObjectNamespace: "portal", ObjectName: "api", ObjectUID: "uid-pod", Reason: "Unhealthy", Type: "Warning", Count: 3},
		{Namespace: "portal", Name: "e3", UID: "ev3", ObjectKind: "Pod", ObjectNamespace: "portal", ObjectName: "api", ObjectUID: "uid-pod", Reason: "Pulled", Type: "Normal"},
		{Namespace: "portal", Name: "e4", UID: "ev4", ObjectKind: "Pod", ObjectNamespace: "portal", ObjectName: "api", ObjectUID: "uid-pod", Reason: "SomeArbitraryText", Type: "Warning"},
	}}
	got := Evaluate(Input{Index: index})
	var events []Finding
	for _, finding := range got {
		if finding.Rule == "E1" {
			events = append(events, finding)
		}
	}
	if len(events) != 1 {
		t.Fatalf("warning events must group by object UID and skip Normal/unrecognized: %#v", events)
	}
	if events[0].Code != "ProbeFailed" || events[0].Certainty != Confirmed || events[0].Subject.UID != "uid-pod" || events[0].Domain != DomainEvent {
		t.Fatalf("event finding wrong: %#v", events[0])
	}
	encoded, _ := json.Marshal(events[0])
	if strings.Contains(string(encoded), "secret-leak-canary") || strings.Contains(string(encoded), "Message") {
		t.Fatalf("event message must never be projected: %s", encoded)
	}
}

func TestPVCPendingAndLostAreConfirmed(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{Generation: "gen", PVCs: []resources.PersistentVolumeClaimDTO{
		{Namespace: "portal", Name: "data", UID: "uid-pvc", Status: "Pending"},
		{Namespace: "portal", Name: "lost", UID: "uid-lost", Status: "Lost"},
		{Namespace: "portal", Name: "bound", UID: "uid-bound", Status: "Bound"},
	}}
	got := Evaluate(Input{Index: index})
	pending := find(got, "S2", "data")
	lost := find(got, "S2", "lost")
	if pending == nil || pending.Certainty != Confirmed || pending.Impact != Warning || pending.Code != "PVCPending" || pending.Domain != DomainStorage {
		t.Fatalf("pending PVC finding wrong: %#v", pending)
	}
	if lost == nil || lost.Certainty != Confirmed || lost.Impact != Critical || lost.Code != "PVCLost" {
		t.Fatalf("lost PVC finding wrong: %#v", lost)
	}
	if find(got, "S2", "bound") != nil {
		t.Fatal("bound PVC must not produce a finding")
	}
}

func TestConfigInventoryCountsAreBoundedAggregates(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		ConfigMaps: []resources.ConfigMapListDTO{
			{Namespace: "portal", Name: "present", UID: "uid-present"},
			{Namespace: "portal", Name: "unused", UID: "uid-unused"},
		},
		Pods: []resources.PodDTO{{Namespace: "portal", Name: "api", UID: "uid-pod", ConfigMapRefs: []resources.ConfigRefDTO{
			{Name: "present", Kind: "Env"},
			{Name: "missing", Kind: "Volume"},
			{Name: "opt", Kind: "EnvFrom", Optional: true},
		}}},
		Workloads: []resources.WorkloadDTO{{Namespace: "portal", Kind: "Deployment", Name: "api", UID: "uid-wl", ConfigMapRefs: []resources.ConfigRefDTO{
			{Name: "present", Kind: "EnvFrom"},
		}}},
		Coverage: []resources.IndexCoverage{completeCoverage(resources.TopicConfigMaps)},
	}
	got := Evaluate(Input{Index: index})
	var inventory *Finding
	for i := range got {
		if got[i].Rule == "C1" && got[i].Code == "ConfigMapInventory" && got[i].Subject.Namespace == "portal" {
			inventory = &got[i]
		}
	}
	if inventory == nil {
		t.Fatalf("expected C1 inventory finding: %#v", got)
	}
	want := map[string]int64{"visible": 2, "referenced": 3, "resolved": 1, "optional": 1, "required": 2, "unused": 1}
	if !reflect.DeepEqual(inventory.Counts, want) {
		t.Fatalf("counts = %#v want %#v", inventory.Counts, want)
	}
	if inventory.Certainty != Incomplete || inventory.Impact != Info || inventory.Domain != DomainConfig {
		t.Fatalf("C1 must be Incomplete/Info/Config: %#v", inventory)
	}
	if !reflect.DeepEqual(inventory.Gaps, []string{"IndirectRefsUnprojected"}) {
		t.Fatalf("C1 must declare the indirect-ref gap: %#v", inventory.Gaps)
	}
}

func TestConfigPendingRequiredReferenceExercisesCoverageStates(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		coverage []resources.IndexCoverage
		denied   []SourceRef
		want     Certainty
		wantGap  string
	}{
		{"complete snapshot stays potential", []resources.IndexCoverage{completeCoverage(resources.TopicConfigMaps)}, nil, Potential, ""},
		{"partial snapshot is incomplete", []resources.IndexCoverage{{Topic: resources.TopicConfigMaps, State: resources.CacheStatePartial, Complete: false}}, nil, Incomplete, "ConfigMapsIncomplete"},
		{"denied source is permission denied", []resources.IndexCoverage{completeCoverage(resources.TopicConfigMaps)}, []SourceRef{{Topic: resources.TopicConfigMaps, Namespace: "portal"}}, PermissionDenied, "ConfigMapsDenied"},
		{"absent coverage is unknown not absence", nil, nil, Unknown, "ConfigMapsUnknown"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			index := resources.LocalIndexSnapshot{
				Generation: "gen",
				Pods: []resources.PodDTO{{Namespace: "portal", Name: "api", UID: "uid-pod", ConfigMapRefs: []resources.ConfigRefDTO{
					{Name: "missing", Kind: "Env"},
					{Name: "opt", Kind: "EnvFrom", Optional: true},
				}}},
				Coverage: tc.coverage,
			}
			got := Evaluate(Input{Index: index, Denied: tc.denied})
			finding := find(got, "C2", "missing")
			if finding == nil || finding.Certainty != tc.want || finding.Impact != Warning || finding.Code != "ConfigMapPending" || finding.Domain != DomainConfig {
				t.Fatalf("finding=%#v want certainty=%s", finding, tc.want)
			}
			if tc.wantGap == "" {
				if len(finding.Gaps) != 0 {
					t.Fatalf("complete snapshot must not declare gaps: %#v", finding.Gaps)
				}
			} else if !reflect.DeepEqual(finding.Gaps, []string{tc.wantGap}) {
				t.Fatalf("gaps = %#v want [%s]", finding.Gaps, tc.wantGap)
			}
			if find(got, "C2", "opt") != nil {
				t.Fatal("optional reference must not produce a pending finding")
			}
		})
	}
}

func TestConfigPendingResolvedAndSecretReferences(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		ConfigMaps: []resources.ConfigMapListDTO{{Namespace: "portal", Name: "present", UID: "uid-present"}},
		Pods: []resources.PodDTO{{Namespace: "portal", Name: "api", UID: "uid-pod",
			ConfigMapRefs: []resources.ConfigRefDTO{{Name: "present", Kind: "Env"}},
			SecretRefs: []resources.ConfigRefDTO{
				{Name: "creds", Kind: "Volume"},
				{Name: "opt-secret", Kind: "Env", Optional: true},
			},
		}},
		Coverage: []resources.IndexCoverage{completeCoverage(resources.TopicConfigMaps)},
	}
	got := Evaluate(Input{Index: index})
	if find(got, "C2", "present") != nil {
		t.Fatal("resolved required reference must not produce a pending finding")
	}
	secret := find(got, "C2", "creds")
	if secret == nil || secret.Subject.Kind != "Secret" || secret.Code != "SecretPending" || secret.Certainty != Unknown || secret.Impact != Warning {
		t.Fatalf("secret pending must be Unknown (cache does not retain Secrets): %#v", secret)
	}
	if !reflect.DeepEqual(secret.Gaps, []string{"SecretsNotLoaded"}) || secret.NextCheck != "GetSecretMetadata" {
		t.Fatalf("secret pending gaps/nextCheck wrong: %#v", secret)
	}
	if find(got, "C2", "opt-secret") != nil {
		t.Fatal("optional secret reference must not produce a pending finding")
	}
	encoded, _ := json.Marshal(got)
	if strings.Contains(string(encoded), `"data"`) || strings.Contains(string(encoded), `"value"`) {
		t.Fatalf("findings must never carry config data/values: %s", encoded)
	}
}

func boolPtr(value bool) *bool { return &value }

func int32Ptr(value int32) *int32 { return &value }

func TestBatchWorkloadsProjectsTerminalStates(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		kind       string
		status     resources.WorkloadStatus
		want       Certainty
		wantImpact Impact
		wantCode   string
		wantFind   bool
	}{
		{"failed job is confirmed warning", "Job", resources.WorkloadFailed, Confirmed, Warning, "BatchFailed", true},
		{"failed cronjob is confirmed warning", "CronJob", resources.WorkloadFailed, Confirmed, Warning, "BatchFailed", true},
		{"suspended is not applicable", "CronJob", resources.WorkloadSuspended, NotApplicable, Info, "Suspended", true},
		{"unknown history stays unknown", "CronJob", resources.WorkloadUnknown, Unknown, Warning, "BatchStateUnknown", true},
		{"completed job has no finding", "Job", resources.WorkloadCompleted, "", "", "", false},
		{"healthy job has no finding", "Job", resources.WorkloadHealthy, "", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			index := resources.LocalIndexSnapshot{Generation: "gen", Workloads: []resources.WorkloadDTO{
				{Namespace: "portal", Kind: tc.kind, Name: "batch", UID: "uid-batch", Status: tc.status},
			}}
			got := Evaluate(Input{Index: index})
			finding := find(got, "W3", "batch")
			if !tc.wantFind {
				if finding != nil {
					t.Fatalf("expected no W3 finding: %#v", finding)
				}
				return
			}
			if finding == nil || finding.Certainty != tc.want || finding.Impact != tc.wantImpact || finding.Code != tc.wantCode || finding.Domain != DomainWorkload {
				t.Fatalf("finding=%#v want certainty=%s impact=%s code=%s", finding, tc.want, tc.wantImpact, tc.wantCode)
			}
		})
	}
}

func TestEndpointReadinessExercisesCoverageAndReadiness(t *testing.T) {
	t.Parallel()
	selector := map[string]string{"app": "portal"}
	readySlice := resources.EndpointSliceDTO{Namespace: "portal", Name: "s1", ServiceName: "api", Endpoints: []resources.EndpointDTO{{Conditions: resources.EndpointConditionsDTO{Ready: boolPtr(true)}}}}
	notReadySlice := resources.EndpointSliceDTO{Namespace: "portal", Name: "s1", ServiceName: "api", Endpoints: []resources.EndpointDTO{{Conditions: resources.EndpointConditionsDTO{Ready: boolPtr(false)}}}}
	nilReadySlice := resources.EndpointSliceDTO{Namespace: "portal", Name: "s1", ServiceName: "api", Endpoints: []resources.EndpointDTO{{Conditions: resources.EndpointConditionsDTO{Ready: nil}}}}
	cases := []struct {
		name     string
		service  resources.ServiceDTO
		slices   []resources.EndpointSliceDTO
		coverage []resources.IndexCoverage
		denied   []SourceRef
		want     Certainty
		wantCode string
		wantFind bool
	}{
		{"ready endpoint is healthy", resources.ServiceDTO{Namespace: "portal", Name: "api", Selector: selector}, []resources.EndpointSliceDTO{readySlice}, []resources.IndexCoverage{completeCoverage(resources.TopicEndpointSlices)}, nil, "", "", false},
		{"not ready stays potential", resources.ServiceDTO{Namespace: "portal", Name: "api", Selector: selector}, []resources.EndpointSliceDTO{notReadySlice}, []resources.IndexCoverage{completeCoverage(resources.TopicEndpointSlices)}, nil, Potential, "NoReadyEndpoints", true},
		{"no slices stays potential", resources.ServiceDTO{Namespace: "portal", Name: "api", Selector: selector}, nil, []resources.IndexCoverage{completeCoverage(resources.TopicEndpointSlices)}, nil, Potential, "NoReadyEndpoints", true},
		{"nil readiness is unknown not false", resources.ServiceDTO{Namespace: "portal", Name: "api", Selector: selector}, []resources.EndpointSliceDTO{nilReadySlice}, []resources.IndexCoverage{completeCoverage(resources.TopicEndpointSlices)}, nil, Unknown, "ReadinessUnknown", true},
		{"partial coverage caps certainty", resources.ServiceDTO{Namespace: "portal", Name: "api", Selector: selector}, []resources.EndpointSliceDTO{notReadySlice}, []resources.IndexCoverage{{Topic: resources.TopicEndpointSlices, State: resources.CacheStatePartial, Complete: false}}, nil, Incomplete, "NoReadyEndpoints", true},
		{"denied source is permission denied", resources.ServiceDTO{Namespace: "portal", Name: "api", Selector: selector}, nil, []resources.IndexCoverage{completeCoverage(resources.TopicEndpointSlices)}, []SourceRef{{Topic: resources.TopicEndpointSlices, Namespace: "portal"}}, PermissionDenied, "EndpointsUnknown", true},
		{"absent coverage is unknown", resources.ServiceDTO{Namespace: "portal", Name: "api", Selector: selector}, nil, nil, nil, Unknown, "EndpointsUnknown", true},
		{"external name is not applicable", resources.ServiceDTO{Namespace: "portal", Name: "api", Type: "ExternalName", Selector: selector}, nil, []resources.IndexCoverage{completeCoverage(resources.TopicEndpointSlices)}, nil, "", "", false},
		{"selectorless service is skipped", resources.ServiceDTO{Namespace: "portal", Name: "api"}, nil, []resources.IndexCoverage{completeCoverage(resources.TopicEndpointSlices)}, nil, "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			index := resources.LocalIndexSnapshot{Generation: "gen", Services: []resources.ServiceDTO{tc.service}, EndpointSlices: tc.slices, Coverage: tc.coverage}
			got := Evaluate(Input{Index: index, Denied: tc.denied})
			finding := find(got, "N2", "api")
			if !tc.wantFind {
				if finding != nil {
					t.Fatalf("expected no N2 finding: %#v", finding)
				}
				return
			}
			if finding == nil || finding.Certainty != tc.want || finding.Code != tc.wantCode || finding.Domain != DomainNetwork {
				t.Fatalf("finding=%#v want certainty=%s code=%s", finding, tc.want, tc.wantCode)
			}
		})
	}
}

func TestEndpointReadinessNeverExportsAddressesOrPorts(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		Services:   []resources.ServiceDTO{{Namespace: "portal", Name: "api", Selector: map[string]string{"app": "portal"}}},
		EndpointSlices: []resources.EndpointSliceDTO{{Namespace: "portal", Name: "s1", ServiceName: "api",
			Ports:     []resources.EndpointSlicePortDTO{{Port: int32Ptr(8080)}},
			Endpoints: []resources.EndpointDTO{{Addresses: []string{"10-0-0-1.canary"}, Conditions: resources.EndpointConditionsDTO{Ready: boolPtr(false)}}},
		}},
		Coverage: []resources.IndexCoverage{completeCoverage(resources.TopicEndpointSlices)},
	}
	got := Evaluate(Input{Index: index})
	encoded, _ := json.Marshal(got)
	if strings.Contains(string(encoded), "10-0-0-1.canary") || strings.Contains(string(encoded), "8080") || strings.Contains(string(encoded), "addresses") {
		t.Fatalf("N2 must never export addresses/ports: %s", encoded)
	}
}

func TestClaimConsumersExercisesAbsenceCoverage(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		pods     []resources.PodDTO
		coverage []resources.IndexCoverage
		denied   []SourceRef
		want     Certainty
		wantFind bool
	}{
		{"pod consumer resolves claim", []resources.PodDTO{{Namespace: "portal", Name: "api", PVCs: []string{"data"}}}, []resources.IndexCoverage{completeCoverage(resources.TopicPods), completeCoverage(resources.TopicWorkloads)}, nil, "", false},
		{"no consumer with complete sources is potential", nil, []resources.IndexCoverage{completeCoverage(resources.TopicPods), completeCoverage(resources.TopicWorkloads)}, nil, Potential, true},
		{"denied pod source is permission denied", nil, []resources.IndexCoverage{completeCoverage(resources.TopicPods), completeCoverage(resources.TopicWorkloads)}, []SourceRef{{Topic: resources.TopicPods, Namespace: "portal"}}, PermissionDenied, true},
		{"partial pod source is incomplete", nil, []resources.IndexCoverage{{Topic: resources.TopicPods, State: resources.CacheStatePartial, Complete: false}, completeCoverage(resources.TopicWorkloads)}, nil, Incomplete, true},
		{"absent coverage is unknown not absence", nil, nil, nil, Unknown, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			index := resources.LocalIndexSnapshot{Generation: "gen", PVCs: []resources.PersistentVolumeClaimDTO{{Namespace: "portal", Name: "data", UID: "uid-pvc", Status: "Bound"}}, Pods: tc.pods, Coverage: tc.coverage}
			got := Evaluate(Input{Index: index, Denied: tc.denied})
			finding := find(got, "S3", "data")
			if !tc.wantFind {
				if finding != nil {
					t.Fatalf("expected no S3 finding: %#v", finding)
				}
				return
			}
			if finding == nil || finding.Certainty != tc.want || finding.Impact != Info || finding.Code != "ClaimWithoutConsumer" || finding.Domain != DomainStorage {
				t.Fatalf("finding=%#v want certainty=%s", finding, tc.want)
			}
			if finding.Certainty == Confirmed {
				t.Fatal("abandonment must never be Confirmed")
			}
		})
	}
}

func TestClaimConsumersSkipsNonBoundAndCountsWorkloadConsumer(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		PVCs: []resources.PersistentVolumeClaimDTO{
			{Namespace: "portal", Name: "pending", Status: "Pending"},
			{Namespace: "portal", Name: "used", Status: "Bound"},
		},
		Workloads: []resources.WorkloadDTO{{Namespace: "portal", Kind: "StatefulSet", Name: "db", PVCs: []string{"used"}}},
		Coverage:  []resources.IndexCoverage{completeCoverage(resources.TopicPods), completeCoverage(resources.TopicWorkloads)},
	}
	got := Evaluate(Input{Index: index})
	if find(got, "S3", "pending") != nil {
		t.Fatal("pending claim must not produce an S3 finding (S2 handles it)")
	}
	if find(got, "S3", "used") != nil {
		t.Fatal("workload consumer must resolve the claim")
	}
}

func TestSecretInventoryAggregatesProjectedRefsAndDeclaresIndirectGaps(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		Pods: []resources.PodDTO{{Namespace: "portal", Name: "api", UID: "uid-pod", SecretRefs: []resources.ConfigRefDTO{
			{Name: "creds", Kind: "Volume"},
			{Name: "opt", Kind: "Env", Optional: true},
		}}},
		Workloads: []resources.WorkloadDTO{{Namespace: "portal", Kind: "Deployment", Name: "api", UID: "uid-wl", SecretRefs: []resources.ConfigRefDTO{
			{Name: "creds", Kind: "EnvFrom"},
			{Name: "tls", Kind: "Volume"},
		}}},
		Coverage: []resources.IndexCoverage{completeCoverage(resources.TopicConfigMaps)},
	}
	got := Evaluate(Input{Index: index})
	var inventory *Finding
	for i := range got {
		if got[i].Rule == "C1" && got[i].Code == "SecretInventory" && got[i].Subject.Namespace == "portal" {
			inventory = &got[i]
		}
	}
	if inventory == nil {
		t.Fatalf("expected C1 SecretInventory finding: %#v", got)
	}
	want := map[string]int64{"referenced": 3, "required": 2, "optional": 1}
	if !reflect.DeepEqual(inventory.Counts, want) {
		t.Fatalf("counts = %#v want %#v", inventory.Counts, want)
	}
	if inventory.Certainty != Incomplete || inventory.Impact != Info || inventory.Domain != DomainConfig || inventory.Subject.Kind != "Secret" {
		t.Fatalf("SecretInventory must be Incomplete/Info/Config/Secret: %#v", inventory)
	}
	wantGaps := []string{"SecretsNotLoaded", "ServiceAccountRefsUnprojected"}
	if !reflect.DeepEqual(inventory.Gaps, wantGaps) {
		t.Fatalf("gaps = %#v want %#v", inventory.Gaps, wantGaps)
	}
	encoded, _ := json.Marshal(inventory)
	if strings.Contains(string(encoded), "creds") || strings.Contains(string(encoded), `"data"`) || strings.Contains(string(encoded), `"value"`) {
		t.Fatalf("SecretInventory must carry only aggregates, never names/data: %s", encoded)
	}
}

func TestSecretInventorySkipsNamespacesWithoutSecretRefs(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		Pods:       []resources.PodDTO{{Namespace: "portal", Name: "api", UID: "uid-pod", ConfigMapRefs: []resources.ConfigRefDTO{{Name: "settings", Kind: "Env"}}}},
		Coverage:   []resources.IndexCoverage{completeCoverage(resources.TopicConfigMaps)},
	}
	got := Evaluate(Input{Index: index})
	for _, finding := range got {
		if finding.Rule == "C1" && finding.Code == "SecretInventory" {
			t.Fatalf("namespace without secret refs must not produce SecretInventory: %#v", finding)
		}
	}
}

func TestStorageInventoryCountsPhasesAndReciprocalBindings(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		PVs: []resources.PersistentVolumeDTO{
			{Name: "pv-bound", Status: "Bound"},
			{Name: "pv-released", Status: "Released"},
			{Name: "pv-available", Status: "Available"},
		},
		PVCs: []resources.PersistentVolumeClaimDTO{
			{Namespace: "portal", Name: "data", UID: "uid-data", Status: "Bound", VolumeName: "pv-bound"},
			{Namespace: "portal", Name: "orphan", UID: "uid-orphan", Status: "Bound", VolumeName: "pv-missing"},
			{Namespace: "portal", Name: "pending", Status: "Pending"},
		},
	}
	got := Evaluate(Input{Index: index})
	var inventory *Finding
	for i := range got {
		if got[i].Rule == "S1" && got[i].Code == "StorageInventory" {
			inventory = &got[i]
		}
	}
	if inventory == nil || inventory.Certainty != Incomplete || inventory.Impact != Info || inventory.Domain != DomainStorage {
		t.Fatalf("storage inventory must be Incomplete/Info/Storage: %#v", inventory)
	}
	want := map[string]int64{"pvAvailable": 1, "pvReleased": 1, "pvPending": 0, "pvBound": 1, "pvFailed": 0, "pvcBound": 2, "pvcPending": 1, "pvcLost": 0}
	if !reflect.DeepEqual(inventory.Counts, want) {
		t.Fatalf("counts = %#v want %#v", inventory.Counts, want)
	}
	released := find(got, "S1", "pv-released")
	if released == nil || released.Certainty != Potential || released.Impact != Info || released.Code != "VolumeReleased" {
		t.Fatalf("released PV must be Potential/Info (never abandonment): %#v", released)
	}
	orphan := find(got, "S1", "orphan")
	if orphan == nil || orphan.Certainty != Potential || orphan.Code != "ClaimBindingDivergence" || orphan.Domain != DomainStorage {
		t.Fatalf("unmatched bound PVC must be a Potential divergence: %#v", orphan)
	}
	if find(got, "S1", "data") != nil {
		t.Fatal("reciprocally bound PVC must not produce a divergence")
	}
}

func TestStorageInventoryNoDivergenceWithoutCollectedPVs(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		PVCs:       []resources.PersistentVolumeClaimDTO{{Namespace: "portal", Name: "data", UID: "uid", Status: "Bound", VolumeName: "pv-x"}},
	}
	got := Evaluate(Input{Index: index})
	if find(got, "S1", "data") != nil {
		t.Fatal("divergence must not be asserted without collected PV data")
	}
	var inventory *Finding
	for i := range got {
		if got[i].Rule == "S1" && got[i].Code == "StorageInventory" {
			inventory = &got[i]
		}
	}
	if inventory == nil || inventory.Counts["pvcBound"] != 1 {
		t.Fatalf("PVC-only inventory must still count phases: %#v", inventory)
	}
}

func TestResiliencePDBNoMarginIsPotentialNeverConfirmed(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		PDBs: []resources.PodDisruptionBudgetDTO{
			{Namespace: "portal", Name: "tight", DisruptionsAllowed: 0, ExpectedPods: 3},
			{Namespace: "portal", Name: "ok", DisruptionsAllowed: 1, ExpectedPods: 3},
			{Namespace: "portal", Name: "empty", DisruptionsAllowed: 0, ExpectedPods: 0},
		},
	}
	got := Evaluate(Input{Index: index})
	tight := find(got, "E2", "tight")
	if tight == nil || tight.Certainty != Potential || tight.Impact != Warning || tight.Code != "NoDisruptionMargin" || tight.Domain != DomainWorkload {
		t.Fatalf("restrictive PDB must be Potential/Warning/Workload (never Confirmed): %#v", tight)
	}
	if find(got, "E2", "ok") != nil {
		t.Fatal("PDB with disruptions allowed must not produce a finding")
	}
	if find(got, "E2", "empty") != nil {
		t.Fatal("PDB expecting no pods must not produce a finding")
	}
}

func TestHPAScalingInactiveAndLimitedArePotential(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		HPAs: []resources.HorizontalPodAutoscalerDTO{
			{Namespace: "portal", Name: "inactive", Conditions: []resources.ConditionDTO{{Type: "ScalingActive", Status: "False"}}},
			{Namespace: "portal", Name: "limited", Conditions: []resources.ConditionDTO{{Type: "ScalingLimited", Status: "True"}}},
			{Namespace: "portal", Name: "healthy", Conditions: []resources.ConditionDTO{{Type: "ScalingActive", Status: "True"}}},
			{Namespace: "portal", Name: "both", Conditions: []resources.ConditionDTO{{Type: "ScalingLimited", Status: "True"}, {Type: "ScalingActive", Status: "False"}}},
		},
	}
	got := Evaluate(Input{Index: index})
	inactive := find(got, "W5", "inactive")
	if inactive == nil || inactive.Certainty != Potential || inactive.Impact != Warning || inactive.Code != "ScalingInactive" || inactive.Domain != DomainWorkload {
		t.Fatalf("ScalingActive=False must be Potential/Warning/Workload (metrics absence is never zero): %#v", inactive)
	}
	limited := find(got, "W5", "limited")
	if limited == nil || limited.Certainty != Potential || limited.Code != "ScalingLimited" {
		t.Fatalf("ScalingLimited=True must be Potential (cap may be intentional): %#v", limited)
	}
	if find(got, "W5", "healthy") != nil {
		t.Fatal("healthy HPA must not produce a finding")
	}
	both := find(got, "W5", "both")
	if both == nil || both.Code != "ScalingInactive" {
		t.Fatalf("inactive must take priority over limited (one finding per HPA): %#v", both)
	}
}

func TestPodResourcesUnsetIsPotentialNeverWaste(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		Pods: []resources.PodDTO{
			{Namespace: "portal", Name: "unset", UID: "u1", Containers: []resources.PodContainerSummaryDTO{{Name: "api", Type: "regular"}}, ContainerResources: map[string]resources.ResourceBudgetDTO{"api": {}}},
			{Namespace: "portal", Name: "set", UID: "u2", Containers: []resources.PodContainerSummaryDTO{{Name: "api", Type: "regular"}}, ContainerResources: map[string]resources.ResourceBudgetDTO{"api": {CPURequest: int64Ptr(100)}}},
			{Namespace: "portal", Name: "initonly", UID: "u3", Containers: []resources.PodContainerSummaryDTO{{Name: "init", Type: "init"}}, ContainerResources: map[string]resources.ResourceBudgetDTO{"init": {}}},
			{Namespace: "portal", Name: "partial", UID: "u4", Containers: []resources.PodContainerSummaryDTO{{Name: "api", Type: "regular"}}, ContainerResources: map[string]resources.ResourceBudgetDTO{"api": {CPULimit: int64Ptr(500)}}},
		},
	}
	got := Evaluate(Input{Index: index})
	unset := find(got, "W4", "unset")
	if unset == nil || unset.Certainty != Potential || unset.Impact != Info || unset.Code != "ResourcesUnset" || unset.Domain != DomainWorkload {
		t.Fatalf("fully unset regular container must be Potential/Info/Workload (LimitRange may default, never waste): %#v", unset)
	}
	if find(got, "W4", "set") != nil {
		t.Fatal("container with a request must not be flagged")
	}
	if find(got, "W4", "initonly") != nil {
		t.Fatal("init containers must be excluded")
	}
	if find(got, "W4", "partial") != nil {
		t.Fatal("container with a limit must not be flagged (only fully unset)")
	}
}

func TestIngressBackendUnresolvedIsPotential(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		Coverage:   []resources.IndexCoverage{completeCoverage(resources.TopicServices)},
		Services:   []resources.ServiceDTO{{Namespace: "portal", Name: "api"}},
		Ingresses: []resources.IngressDTO{
			{Namespace: "portal", Name: "resolved", Paths: []resources.IngressPathDTO{{Backend: resources.IngressBackendDTO{ServiceName: "api"}}}},
			{Namespace: "portal", Name: "unresolved", Paths: []resources.IngressPathDTO{{Backend: resources.IngressBackendDTO{ServiceName: "missing"}}}},
		},
	}
	got := Evaluate(Input{Index: index})
	unresolved := find(got, "N3", "unresolved")
	if unresolved == nil || unresolved.Certainty != Potential || unresolved.Impact != Warning || unresolved.Code != "BackendServiceUnresolved" || unresolved.Domain != DomainNetwork {
		t.Fatalf("unresolved backend must be Potential/Warning/Network (Service may be out of scope, never Confirmed): %#v", unresolved)
	}
	if find(got, "N3", "resolved") != nil {
		t.Fatal("resolved backend must not produce a finding")
	}
}

func TestIngressBackendSkipsDeniedOrUnknownServiceCoverage(t *testing.T) {
	t.Parallel()
	ingresses := []resources.IngressDTO{{Namespace: "portal", Name: "unresolved", Paths: []resources.IngressPathDTO{{Backend: resources.IngressBackendDTO{ServiceName: "missing"}}}}}
	// Unknown coverage (no Services coverage entry) must skip the rule.
	unknown := Evaluate(Input{Index: resources.LocalIndexSnapshot{Generation: "gen", Ingresses: ingresses, Services: []resources.ServiceDTO{{Namespace: "portal", Name: "api"}}}})
	if find(unknown, "N3", "unresolved") != nil {
		t.Fatal("unknown Service coverage must skip N3 (never cross scope to prove absence)")
	}
	// Denied coverage must skip the rule.
	denied := Evaluate(Input{Index: resources.LocalIndexSnapshot{Generation: "gen", Ingresses: ingresses, Coverage: []resources.IndexCoverage{completeCoverage(resources.TopicServices)}}, Denied: []SourceRef{{Topic: resources.TopicServices, Namespace: "portal"}}})
	if find(denied, "N3", "unresolved") != nil {
		t.Fatal("denied Service coverage must skip N3")
	}
}

func TestReplicaConcentrationIsPotentialNeverConfirmed(t *testing.T) {
	t.Parallel()
	node1, node2 := "worker-1", "worker-2"
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		Pods: []resources.PodDTO{
			{Namespace: "portal", Name: "api-a", Owner: &resources.OwnerDTO{Kind: "ReplicaSet", Name: "api-rs", UID: "rs-uid"}, Node: &node1},
			{Namespace: "portal", Name: "api-b", Owner: &resources.OwnerDTO{Kind: "ReplicaSet", Name: "api-rs", UID: "rs-uid"}, Node: &node1},
			{Namespace: "portal", Name: "web-a", Owner: &resources.OwnerDTO{Kind: "ReplicaSet", Name: "web-rs"}, Node: &node1},
			{Namespace: "portal", Name: "web-b", Owner: &resources.OwnerDTO{Kind: "ReplicaSet", Name: "web-rs"}, Node: &node2},
			{Namespace: "portal", Name: "single", Owner: &resources.OwnerDTO{Kind: "ReplicaSet", Name: "single-rs"}, Node: &node1},
		},
	}
	got := Evaluate(Input{Index: index})
	concentrated := find(got, "E2", "api-rs")
	if concentrated == nil || concentrated.Certainty != Potential || concentrated.Impact != Info || concentrated.Code != "ReplicaConcentration" || concentrated.Domain != DomainWorkload {
		t.Fatalf("single-node replicas must be Potential/Info/Workload (may be intentional, never Confirmed): %#v", concentrated)
	}
	if find(got, "E2", "web-rs") != nil {
		t.Fatal("replicas spread across nodes must not be flagged")
	}
	if find(got, "E2", "single-rs") != nil {
		t.Fatal("a single replica must not be flagged")
	}
}

func TestGatewayConditionsArePotentialNeverConfirmed(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		Gateways: []resources.GatewayDTO{
			{Namespace: "portal", Name: "gw", Kind: "Gateway", APIVersion: "gateway.networking.k8s.io/v1", UID: "gw-uid", Conditions: []resources.ConditionDTO{{Type: "Accepted", Status: "False"}}},
			{Namespace: "portal", Name: "route", Kind: "HTTPRoute", APIVersion: "gateway.networking.k8s.io/v1", Conditions: []resources.ConditionDTO{{Type: "ResolvedRefs", Status: "False"}}},
			{Namespace: "portal", Name: "ok", Kind: "Gateway", APIVersion: "gateway.networking.k8s.io/v1", Conditions: []resources.ConditionDTO{{Type: "Accepted", Status: "True"}}},
		},
	}
	got := Evaluate(Input{Index: index})
	gw := find(got, "N3", "gw")
	if gw == nil || gw.Certainty != Potential || gw.Impact != Warning || gw.Code != "GatewayNotAccepted" || gw.Domain != DomainNetwork || gw.Subject.APIGroup != "gateway.networking.k8s.io" {
		t.Fatalf("Accepted=False must be Potential/Warning/Network (controller may reconcile, never Confirmed): %#v", gw)
	}
	route := find(got, "N3", "route")
	if route == nil || route.Certainty != Potential || route.Code != "RefsNotResolved" {
		t.Fatalf("ResolvedRefs=False must be Potential RefsNotResolved: %#v", route)
	}
	if find(got, "N3", "ok") != nil {
		t.Fatal("accepted Gateway must not produce a finding")
	}
}

func TestQuotaNearLimitIsPotentialNeverConfirmed(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		ResourceQuotas: []resources.ResourceQuotaDTO{
			{Namespace: "portal", Name: "tight", Hard: map[string]string{"pods": "10"}, Used: map[string]string{"pods": "9"}},
			{Namespace: "portal", Name: "ok", Hard: map[string]string{"pods": "10"}, Used: map[string]string{"pods": "5"}},
			{Namespace: "portal", Name: "mem", Hard: map[string]string{"memory": "1Gi"}, Used: map[string]string{"memory": "950Mi"}},
			{Namespace: "portal", Name: "zero", Hard: map[string]string{"pods": "0"}, Used: map[string]string{"pods": "0"}},
		},
	}
	got := Evaluate(Input{Index: index})
	tight := find(got, "E2", "tight")
	if tight == nil || tight.Certainty != Potential || tight.Impact != Warning || tight.Code != "QuotaNearLimit" || tight.Domain != DomainWorkload {
		t.Fatalf("quota at 90%% must be Potential/Warning/Workload (usage fluctuates, never Confirmed): %#v", tight)
	}
	mem := find(got, "E2", "mem")
	if mem == nil || mem.Certainty != Potential {
		t.Fatalf("memory quota near limit must be Potential (Kubernetes quantity parsing): %#v", mem)
	}
	if find(got, "E2", "ok") != nil {
		t.Fatal("quota well below the limit must not be flagged")
	}
	if find(got, "E2", "zero") != nil {
		t.Fatal("zero-hard quota must be skipped")
	}
}

func TestNamedPortUnresolvedIsPotential(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		Services: []resources.ServiceDTO{
			{Namespace: "portal", Name: "resolved", Selector: map[string]string{"app": "api"}, Ports: []resources.ServicePortDTO{{TargetPort: resources.TypedValueDTO{Type: "name", Value: "http"}}}},
			{Namespace: "portal", Name: "unresolved", Selector: map[string]string{"app": "api"}, Ports: []resources.ServicePortDTO{{TargetPort: resources.TypedValueDTO{Type: "name", Value: "missing"}}}},
			{Namespace: "portal", Name: "numeric", Selector: map[string]string{"app": "api"}, Ports: []resources.ServicePortDTO{{TargetPort: resources.TypedValueDTO{Type: "int", Value: 8080}}}},
			{Namespace: "portal", Name: "nobacking", Selector: map[string]string{"app": "ghost"}, Ports: []resources.ServicePortDTO{{TargetPort: resources.TypedValueDTO{Type: "name", Value: "http"}}}},
		},
		Pods: []resources.PodDTO{
			{Namespace: "portal", Name: "api-a", Labels: map[string]string{"app": "api"}, PortNames: []string{"http"}},
		},
	}
	got := Evaluate(Input{Index: index})
	unresolved := find(got, "W4", "unresolved")
	if unresolved == nil || unresolved.Certainty != Potential || unresolved.Impact != Warning || unresolved.Code != "NamedPortUnresolved" || unresolved.Domain != DomainWorkload {
		t.Fatalf("unresolved named targetPort must be Potential/Warning/Workload (resolving pod may be out of scope): %#v", unresolved)
	}
	if find(got, "W4", "resolved") != nil {
		t.Fatal("resolved named targetPort must not be flagged")
	}
	if find(got, "W4", "numeric") != nil {
		t.Fatal("numeric targetPort must not be flagged")
	}
	if find(got, "W4", "nobacking") != nil {
		t.Fatal("service without backing pods is N1 territory, not W4")
	}
}

func TestNamespaceTerminatingIsPotentialNeverConfirmed(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		Namespaces: []resources.NamespaceDTO{
			{Name: "stuck", UID: "u1", Phase: "Terminating", AgeSeconds: 600},
			{Name: "fresh", UID: "u2", Phase: "Terminating", AgeSeconds: 10},
			{Name: "active", UID: "u3", Phase: "Active", AgeSeconds: 1000},
		},
	}
	got := Evaluate(Input{Index: index})
	stuck := find(got, "E2", "stuck")
	if stuck == nil || stuck.Certainty != Potential || stuck.Impact != Warning || stuck.Code != "NamespaceTerminating" || stuck.Domain != DomainWorkload {
		t.Fatalf("terminating namespace must be Potential/Warning/Workload (never Confirmed, no finalizer removal): %#v", stuck)
	}
	if !reflect.DeepEqual(stuck.Evidence, []string{"PhaseTerminating", "ProlongedTermination"}) {
		t.Fatalf("prolonged termination must add evidence: %#v", stuck.Evidence)
	}
	fresh := find(got, "E2", "fresh")
	if fresh == nil || !reflect.DeepEqual(fresh.Evidence, []string{"PhaseTerminating"}) {
		t.Fatalf("fresh termination must not be marked prolonged: %#v", fresh)
	}
	if find(got, "E2", "active") != nil {
		t.Fatal("active namespace must not be flagged")
	}
}

func TestHTTPRouteResolvedRefsIsPotential(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		HTTPRoutes: []resources.GatewayDTO{
			{Namespace: "portal", Name: "route", Kind: "HTTPRoute", APIVersion: "gateway.networking.k8s.io/v1", Conditions: []resources.ConditionDTO{{Type: "ResolvedRefs", Status: "False"}}},
			{Namespace: "portal", Name: "ok", Kind: "HTTPRoute", APIVersion: "gateway.networking.k8s.io/v1", Conditions: []resources.ConditionDTO{{Type: "Accepted", Status: "True"}, {Type: "ResolvedRefs", Status: "True"}}},
		},
	}
	got := Evaluate(Input{Index: index})
	route := find(got, "N3", "route")
	if route == nil || route.Certainty != Potential || route.Code != "RefsNotResolved" || route.Domain != DomainNetwork || route.Subject.Kind != "HTTPRoute" {
		t.Fatalf("HTTPRoute ResolvedRefs=False must be Potential RefsNotResolved/Network: %#v", route)
	}
	if find(got, "N3", "ok") != nil {
		t.Fatal("accepted/resolved HTTPRoute must not produce a finding")
	}
}

func TestProbeRestartCorrelationIsPotential(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		Pods: []resources.PodDTO{
			{Namespace: "portal", Name: "restarting", UID: "u1", Restarts: 3, Containers: []resources.PodContainerSummaryDTO{{Name: "api", Type: "regular"}}, ContainerResources: map[string]resources.ResourceBudgetDTO{"api": {CPURequest: int64Ptr(100)}}, ContainerProbes: map[string]resources.ContainerProbeDTO{"api": {Liveness: true}}},
			{Namespace: "portal", Name: "norestarts", UID: "u2", Restarts: 0, Containers: []resources.PodContainerSummaryDTO{{Name: "api", Type: "regular"}}, ContainerResources: map[string]resources.ResourceBudgetDTO{"api": {CPURequest: int64Ptr(100)}}, ContainerProbes: map[string]resources.ContainerProbeDTO{"api": {Liveness: true}}},
			{Namespace: "portal", Name: "noprobe", UID: "u3", Restarts: 3, Containers: []resources.PodContainerSummaryDTO{{Name: "api", Type: "regular"}}, ContainerResources: map[string]resources.ResourceBudgetDTO{"api": {CPURequest: int64Ptr(100)}}, ContainerProbes: map[string]resources.ContainerProbeDTO{"api": {Readiness: true}}},
		},
	}
	got := Evaluate(Input{Index: index})
	restarting := find(got, "W4", "restarting")
	if restarting == nil || restarting.Certainty != Potential || restarting.Impact != Warning || restarting.Code != "ProbeRestartCorrelation" || restarting.Domain != DomainWorkload {
		t.Fatalf("restarts with a liveness probe must be Potential/Warning/Workload (correlation not causation): %#v", restarting)
	}
	if find(got, "W4", "norestarts") != nil {
		t.Fatal("pod without restarts must not be flagged")
	}
	if find(got, "W4", "noprobe") != nil {
		t.Fatal("readiness-only probe must not be flagged (liveness correlation)")
	}
}

func TestStorageReciprocalMatchRejectsRecycledClaimUID(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		PVs: []resources.PersistentVolumeDTO{
			{Name: "pv-recycled", UID: "pv-uid", Status: "Bound", Claim: &resources.VolumeClaimRefDTO{Namespace: "portal", Name: "data", UID: "pvc-old"}},
			{Name: "pv-good", UID: "pv-uid2", Status: "Bound", Claim: &resources.VolumeClaimRefDTO{Namespace: "portal", Name: "good", UID: "pvc-good"}},
		},
		PVCs: []resources.PersistentVolumeClaimDTO{
			{Namespace: "portal", Name: "data", UID: "pvc-new", Status: "Bound", VolumeName: "pv-recycled"},
			{Namespace: "portal", Name: "good", UID: "pvc-good", Status: "Bound", VolumeName: "pv-good"},
		},
	}
	got := Evaluate(Input{Index: index})
	recycled := find(got, "S1", "data")
	if recycled == nil || recycled.Certainty != Potential || recycled.Code != "ClaimBindingDivergence" {
		t.Fatalf("recycled claim UID must be a Potential divergence: %#v", recycled)
	}
	if !reflect.DeepEqual(recycled.Evidence, []string{"ClaimUIDMismatch"}) {
		t.Fatalf("recycled claim must carry ClaimUIDMismatch evidence: %#v", recycled.Evidence)
	}
	if find(got, "S1", "good") != nil {
		t.Fatal("reciprocal UID match must not produce a divergence")
	}
}

func TestIngressTLSSecretRefsFeedSecretInventoryAndPending(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation:        "gen",
		IngressTLSSecrets: []resources.TLSSecretRef{{Namespace: "portal", Name: "tls-cert", SourceKind: "Ingress", SourceName: "web"}},
	}
	got := Evaluate(Input{Index: index})
	var inventory *Finding
	for i := range got {
		if got[i].Rule == "C1" && got[i].Code == "SecretInventory" && got[i].Subject.Namespace == "portal" {
			inventory = &got[i]
		}
	}
	if inventory == nil || inventory.Counts["required"] != 1 || inventory.Counts["referenced"] != 1 {
		t.Fatalf("Ingress TLS ref must count as a required secret reference: %#v", inventory)
	}
	for _, gap := range inventory.Gaps {
		if gap == "IngressTLSRefsUnprojected" {
			t.Fatalf("Ingress TLS refs are now projected; gap must be removed: %#v", inventory.Gaps)
		}
	}
	pending := find(got, "C2", "tls-cert")
	if pending == nil || pending.Subject.Kind != "Secret" || pending.Certainty != Unknown || pending.Code != "SecretPending" {
		t.Fatalf("Ingress TLS secret must surface as Unknown SecretPending: %#v", pending)
	}
}

func TestGatewayTLSSecretRefsFeedSecretInventoryAndPending(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation:        "gen",
		GatewayTLSSecrets: []resources.TLSSecretRef{{Namespace: "portal", Name: "gw-cert", SourceKind: "Gateway", SourceName: "gw"}},
	}
	got := Evaluate(Input{Index: index})
	var inventory *Finding
	for i := range got {
		if got[i].Rule == "C1" && got[i].Code == "SecretInventory" && got[i].Subject.Namespace == "portal" {
			inventory = &got[i]
		}
	}
	if inventory == nil || inventory.Counts["required"] != 1 {
		t.Fatalf("Gateway TLS ref must count as a required secret reference: %#v", inventory)
	}
	for _, gap := range inventory.Gaps {
		if gap == "GatewayRefsUnprojected" {
			t.Fatalf("Gateway TLS refs are now projected; gap must be removed: %#v", inventory.Gaps)
		}
	}
	pending := find(got, "C2", "gw-cert")
	if pending == nil || pending.Subject.Kind != "Secret" || pending.Certainty != Unknown || pending.Code != "SecretPending" {
		t.Fatalf("Gateway TLS secret must surface as Unknown SecretPending: %#v", pending)
	}
}

func TestNodePressureIsPotential(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		Generation:    "gen",
		NodePressures: []resources.NodePressure{{Name: "worker-1", Condition: "MemoryPressure"}},
	}
	got := Evaluate(Input{Index: index})
	finding := find(got, "E2", "worker-1")
	if finding == nil || finding.Certainty != Potential || finding.Impact != Warning || finding.Code != "NodePressure" || finding.Domain != DomainWorkload {
		t.Fatalf("node pressure must be Potential/Warning/Workload (may be transient): %#v", finding)
	}
	if !reflect.DeepEqual(finding.Evidence, []string{"MemoryPressure"}) {
		t.Fatalf("node pressure evidence must be the condition: %#v", finding.Evidence)
	}
}
