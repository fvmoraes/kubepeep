// Package diagnostic projects deterministic local findings from the typed
// resource index. It performs no Kubernetes I/O, emits only known condition
// codes and structural facts, and never serializes free text, container names
// or messages. Certainty of a condition is kept separate from source coverage
// and from impact: a directly observed condition can be Confirmed while the
// surrounding inventory is Incomplete, and an absence claim is never stronger
// than the completeness of the sources that could have observed it.
package diagnostic

import (
	"sort"
	"strings"
	"time"

	"github.com/fvmoraes/kubepeep/internal/services/resources"
)

// Certainty is the confidence that a condition holds, independent of how much
// of the environment was observed. It is not a probability.
type Certainty string

const (
	// Confirmed: the condition was observed directly (for example a current
	// Failed=True, or available replicas below desired). Never root cause.
	Confirmed Certainty = "Confirmed"
	// Potential: an indication with a legitimate alternative (for example no
	// consumer observed while every relevant source is complete). Never proof
	// that a resource is useless or that a change is required.
	Potential Certainty = "Potential"
	// Unknown: data not observed, identity ambiguous, age unknown or projection
	// unsupported. Never zero or healthy.
	Unknown Certainty = "Unknown"
	// Incomplete: pages, origins, fields or a time window are missing, or the
	// run was cancelled/timed out. Never a global total or full coverage.
	Incomplete Certainty = "Incomplete"
	// NotApplicable: the rule does not apply to this type/configuration, or the
	// API is provenly not installed. Never an access failure.
	NotApplicable Certainty = "NotApplicable"
	// PermissionDenied: a specific server denial or a valid authorization
	// decision. Never proof that an object is absent or that another type is
	// forbidden.
	PermissionDenied Certainty = "PermissionDenied"
)

// Impact mirrors the Problems Engine severity vocabulary. Critical requires an
// observable unavailability/failure per rule; waste indications are Info.
type Impact string

const (
	Critical Impact = "Critical"
	Warning  Impact = "Warning"
	Info     Impact = "Info"
)

// Subject is a local object reference. It never leaves the local view; the
// export gateway replaces it with an ephemeral alias.
type Subject struct {
	APIGroup  string `json:"apiGroup,omitempty"`
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	UID       string `json:"uid,omitempty"`
}

// Finding is one versioned rule applied to one subject/cause/window. Evidence,
// Gaps and NextCheck carry bounded local codes, never free text.
type Finding struct {
	Rule      string    `json:"rule"`
	Domain    Domain    `json:"domain"`
	Subject   Subject   `json:"subject"`
	Code      string    `json:"code"`
	Certainty Certainty `json:"certainty"`
	Impact    Impact    `json:"impact"`
	Evidence  []string  `json:"evidence,omitempty"`
	Gaps      []string  `json:"gaps,omitempty"`
	NextCheck string    `json:"nextCheck,omitempty"`
}

// Domain groups findings for the Environment view. It is derived from the rule
// family, never from free text.
type Domain string

const (
	DomainWorkload Domain = "Workload"
	DomainStorage  Domain = "Storage"
	DomainNetwork  Domain = "Network"
	DomainConfig   Domain = "Config"
	DomainEvent    Domain = "Event"
)

// ruleDomain maps a rule family prefix to its Environment domain.
func ruleDomain(rule string) Domain {
	if rule == "" {
		return ""
	}
	switch rule[0] {
	case 'W':
		return DomainWorkload
	case 'S':
		return DomainStorage
	case 'N':
		return DomainNetwork
	case 'C':
		return DomainConfig
	case 'E':
		return DomainEvent
	default:
		return ""
	}
}

// SourceState is the coverage of one source cell the engine relies on.
type SourceState string

const (
	SourceComplete      SourceState = "Complete"
	SourceIncomplete    SourceState = "Incomplete"
	SourceDenied        SourceState = "Denied"
	SourceUnknown       SourceState = "Unknown"
	SourceNotApplicable SourceState = "NotApplicable"
)

// SourceRef identifies a coverage cell by topic and namespace ("" = global).
type SourceRef struct {
	Topic     resources.Topic
	Namespace string
}

// Input carries the typed local index, the explicitly denied source cells and
// the evaluation clock. The engine is a pure function of this input.
type Input struct {
	Index  resources.LocalIndexSnapshot
	Denied []SourceRef
	Now    time.Time
}

// Evaluate projects findings deterministically. The same normalized input and
// clock always produce the same ordered result.
func Evaluate(input Input) []Finding {
	engine := engine{input: input, denied: make(map[SourceRef]struct{})}
	for _, ref := range input.Denied {
		engine.denied[ref] = struct{}{}
	}
	var findings []Finding
	findings = append(findings, engine.workloadAvailability()...)
	findings = append(findings, engine.configMapOrphans()...)
	findings = append(findings, engine.serviceSelectors()...)
	for i := range findings {
		findings[i].Domain = ruleDomain(findings[i].Rule)
	}
	sort.SliceStable(findings, func(i, j int) bool {
		left, right := findings[i], findings[j]
		if left.Rule != right.Rule {
			return left.Rule < right.Rule
		}
		if left.Subject.Namespace != right.Subject.Namespace {
			return left.Subject.Namespace < right.Subject.Namespace
		}
		if left.Subject.Kind != right.Subject.Kind {
			return left.Subject.Kind < right.Subject.Kind
		}
		if left.Subject.Name != right.Subject.Name {
			return left.Subject.Name < right.Subject.Name
		}
		return left.Subject.UID < right.Subject.UID
	})
	return findings
}

type engine struct {
	input  Input
	denied map[SourceRef]struct{}
}

// sourceState resolves the coverage of one cell. Denial is explicit; otherwise
// the index coverage decides. A missing or expired topic is Unknown, never an
// authoritative absence.
func (e engine) sourceState(topic resources.Topic, namespace string) SourceState {
	ref := SourceRef{Topic: topic, Namespace: namespace}
	if _, ok := e.denied[ref]; ok {
		return SourceDenied
	}
	var coverage *resources.IndexCoverage
	for i := range e.input.Index.Coverage {
		if e.input.Index.Coverage[i].Topic == topic {
			coverage = &e.input.Index.Coverage[i]
			break
		}
	}
	if coverage == nil || coverage.State == resources.CacheStateExpired {
		return SourceUnknown
	}
	if len(coverage.LoadedNamespaces) > 0 && !containsString(coverage.LoadedNamespaces, namespace) {
		return SourceUnknown
	}
	if !coverage.Complete || coverage.State == resources.CacheStatePartial || coverage.State == resources.CacheStateRefreshing {
		return SourceIncomplete
	}
	return SourceComplete
}

// workloadAvailability projects W2: desired versus available replicas. A
// directly observed shortfall is Confirmed/Critical; scale-to-zero is
// NotApplicable; missing counts are Unknown; degraded coverage caps certainty.
func (e engine) workloadAvailability() []Finding {
	var findings []Finding
	for _, workload := range e.input.Index.Workloads {
		if workload.Kind == "Job" || workload.Kind == "CronJob" {
			continue
		}
		subject := Subject{APIGroup: workloadAPIGroup(workload.Kind), Kind: workload.Kind, Namespace: workload.Namespace, Name: workload.Name, UID: workload.UID}
		state := e.sourceState(resources.TopicWorkloads, workload.Namespace)
		switch state {
		case SourceDenied:
			findings = append(findings, Finding{Rule: "W2", Subject: subject, Code: "ReplicasUnavailable", Certainty: PermissionDenied, Impact: Warning, Gaps: []string{"WorkloadsDenied"}, NextCheck: "GetWorkload"})
			continue
		case SourceUnknown:
			findings = append(findings, Finding{Rule: "W2", Subject: subject, Code: "ReplicasUnavailable", Certainty: Unknown, Impact: Warning, Gaps: []string{"WorkloadsUnknown"}, NextCheck: "GetWorkload"})
			continue
		}
		if workload.Desired == nil || workload.Available == nil {
			findings = append(findings, Finding{Rule: "W2", Subject: subject, Code: "ReplicasUnavailable", Certainty: Unknown, Impact: Warning, Gaps: []string{"ReplicaCountsUnknown"}, NextCheck: "GetWorkload"})
			continue
		}
		desired, available := *workload.Desired, *workload.Available
		if desired == 0 {
			// Scaled to zero: the availability rule does not apply.
			findings = append(findings, Finding{Rule: "W2", Subject: subject, Code: "ScaledToZero", Certainty: NotApplicable, Impact: Info})
			continue
		}
		if available >= desired {
			continue
		}
		certainty := Confirmed
		gaps := []string(nil)
		if state == SourceIncomplete {
			certainty = Incomplete
			gaps = []string{"WorkloadsIncomplete"}
		}
		findings = append(findings, Finding{Rule: "W2", Subject: subject, Code: "ReplicasUnavailable", Certainty: certainty, Impact: Critical, Evidence: []string{"AvailableBelowDesired"}, Gaps: gaps, NextCheck: "GetWorkload"})
	}
	return findings
}

// configMapOrphans projects C3: a ConfigMap with no observed consumer is only
// Potential, and only while every relevant consumer source is complete. A
// denied, unknown or incomplete consumer source reduces certainty; abandonment
// is never Confirmed.
func (e engine) configMapOrphans() []Finding {
	consumers := make(map[string]map[string]struct{})
	for _, workload := range e.input.Index.Workloads {
		for _, name := range workload.ConfigMaps {
			addConsumer(consumers, workload.Namespace, name)
		}
	}
	for _, pod := range e.input.Index.Pods {
		for _, name := range pod.ConfigMaps {
			addConsumer(consumers, pod.Namespace, name)
		}
	}
	var findings []Finding
	for _, config := range e.input.Index.ConfigMaps {
		subject := Subject{Kind: "ConfigMap", Namespace: config.Namespace, Name: config.Name, UID: config.UID}
		if _, used := consumers[config.Namespace][config.Name]; used {
			continue
		}
		workloads := e.sourceState(resources.TopicWorkloads, config.Namespace)
		pods := e.sourceState(resources.TopicPods, config.Namespace)
		certainty, gaps := absenceCertainty(workloads, pods)
		findings = append(findings, Finding{Rule: "C3", Subject: subject, Code: "ConfigMapOrphan", Certainty: certainty, Impact: Info, Gaps: gaps, NextCheck: "ListConsumers"})
	}
	return findings
}

// serviceSelectors projects N1: a Service with a selector but no matching Pod
// is only Potential, because scale-to-zero and rollout are legitimate
// alternatives. ExternalName and selector-less Services are NotApplicable;
// degraded pod coverage caps certainty. Zero matches is never Confirmed.
func (e engine) serviceSelectors() []Finding {
	var findings []Finding
	for _, service := range e.input.Index.Services {
		subject := Subject{Kind: "Service", Namespace: service.Namespace, Name: service.Name, UID: service.UID}
		if strings.EqualFold(service.Type, "ExternalName") || len(service.Selector) == 0 {
			findings = append(findings, Finding{Rule: "N1", Subject: subject, Code: "SelectorNotApplicable", Certainty: NotApplicable, Impact: Info})
			continue
		}
		state := e.sourceState(resources.TopicPods, service.Namespace)
		switch state {
		case SourceDenied:
			findings = append(findings, Finding{Rule: "N1", Subject: subject, Code: "NoMatchingPods", Certainty: PermissionDenied, Impact: Warning, Gaps: []string{"PodsDenied"}, NextCheck: "ListPods"})
			continue
		case SourceUnknown:
			findings = append(findings, Finding{Rule: "N1", Subject: subject, Code: "NoMatchingPods", Certainty: Unknown, Impact: Warning, Gaps: []string{"PodsUnknown"}, NextCheck: "ListPods"})
			continue
		}
		matched := 0
		for _, pod := range e.input.Index.Pods {
			if pod.Namespace == service.Namespace && selectorMatches(service.Selector, pod.Labels) {
				matched++
			}
		}
		if matched > 0 {
			continue
		}
		certainty := Potential
		var gaps []string
		if state == SourceIncomplete {
			certainty = Incomplete
			gaps = []string{"PodsIncomplete"}
		}
		findings = append(findings, Finding{Rule: "N1", Subject: subject, Code: "NoMatchingPods", Certainty: certainty, Impact: Warning, Gaps: gaps, NextCheck: "ListPods"})
	}
	return findings
}

func selectorMatches(selector, labels map[string]string) bool {
	if len(selector) == 0 {
		return false
	}
	for key, value := range selector {
		if actual, ok := labels[key]; !ok || actual != value {
			return false
		}
	}
	return true
}

// absenceCertainty combines consumer-source coverage into the certainty of an
// absence claim. Removing or degrading a necessary source never raises
// certainty: Potential requires every source Complete; any denial yields
// PermissionDenied; any incomplete source yields Incomplete; otherwise Unknown.
func absenceCertainty(states ...SourceState) (Certainty, []string) {
	var gaps []string
	complete := true
	for _, state := range states {
		switch state {
		case SourceDenied:
			return PermissionDenied, []string{"ConsumerSourceDenied"}
		case SourceIncomplete:
			complete = false
			gaps = append(gaps, "ConsumerSourceIncomplete")
		case SourceUnknown:
			complete = false
			gaps = append(gaps, "ConsumerSourceUnknown")
		case SourceNotApplicable:
			// A source that does not apply cannot observe a consumer; it does
			// not by itself prove absence.
			complete = false
			gaps = append(gaps, "ConsumerSourceNotApplicable")
		}
	}
	if complete {
		return Potential, nil
	}
	for _, state := range states {
		if state == SourceIncomplete {
			return Incomplete, gaps
		}
	}
	return Unknown, gaps
}

func addConsumer(consumers map[string]map[string]struct{}, namespace, name string) {
	if name == "" {
		return
	}
	if consumers[namespace] == nil {
		consumers[namespace] = make(map[string]struct{})
	}
	consumers[namespace][name] = struct{}{}
}

func containsString(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

func workloadAPIGroup(kind string) string {
	if strings.EqualFold(kind, "Job") || strings.EqualFold(kind, "CronJob") {
		return "batch"
	}
	return "apps"
}
