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
	"k8s.io/apimachinery/pkg/api/resource"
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
	// Counts carries bounded inventory aggregates (C1); never free text.
	Counts map[string]int64 `json:"counts,omitempty"`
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
	// E2 resilience (PDB margin, quota, node pressure) bears on workload
	// availability, not on the Event domain used by E1 correlation.
	if rule == "E2" {
		return DomainWorkload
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
	findings = append(findings, engine.podAttention()...)
	findings = append(findings, engine.warningEvents()...)
	findings = append(findings, engine.pvcProvisioning()...)
	findings = append(findings, engine.configInventory()...)
	findings = append(findings, engine.secretInventory()...)
	findings = append(findings, engine.configPending()...)
	findings = append(findings, engine.batchWorkloads()...)
	findings = append(findings, engine.endpointReadiness()...)
	findings = append(findings, engine.claimConsumers()...)
	findings = append(findings, engine.storageInventory()...)
	findings = append(findings, engine.resilience()...)
	findings = append(findings, engine.hpaScaling()...)
	findings = append(findings, engine.podResources()...)
	findings = append(findings, engine.ingressBackends()...)
	findings = append(findings, engine.replicaDistribution()...)
	findings = append(findings, engine.gatewayConditions()...)
	findings = append(findings, engine.quotaNearLimit()...)
	findings = append(findings, engine.namedPorts()...)
	findings = append(findings, engine.namespaceLifecycle()...)
	findings = append(findings, engine.probeRestarts()...)
	findings = append(findings, engine.nodePressure()...)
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

// podAttention projects W1 from the inventory-only attention reason and restart
// count. A directly observed failure code is Confirmed even when the surrounding
// inventory is incomplete; transitional Pods are NotApplicable. Container names,
// environment and messages are never projected. An absolute restart counter is
// not a frequency, so HighRestarts stays Potential.
func (e engine) podAttention() []Finding {
	var findings []Finding
	for _, pod := range e.input.Index.Pods {
		subject := Subject{Kind: "Pod", Namespace: pod.Namespace, Name: pod.Name, UID: pod.UID}
		if pod.Starting || pod.Terminating {
			findings = append(findings, Finding{Rule: "W1", Subject: subject, Code: "Transitional", Certainty: NotApplicable, Impact: Info})
			continue
		}
		certainty, impact, ok := podReasonProjection(pod.Reason)
		if !ok {
			continue
		}
		findings = append(findings, Finding{Rule: "W1", Subject: subject, Code: pod.Reason, Certainty: certainty, Impact: impact, Evidence: []string{"InventoryReason"}, NextCheck: "GetPod"})
	}
	return findings
}

// podReasonProjection maps a known inventory reason to certainty/impact. The
// second result is false for healthy or unrecognized reasons (never export
// arbitrary text as a code).
func podReasonProjection(reason string) (Certainty, Impact, bool) {
	switch reason {
	case "":
		return "", "", false
	case "OOMKilled", "Failed":
		return Confirmed, Critical, true
	case "CrashLoopBackOff", "ImagePullBackOff", "ErrImagePull", "InvalidImageName", "CreateContainerConfigError", "CreateContainerError", "RunContainerError", "Unschedulable", "NotReady":
		return Confirmed, Warning, true
	case "HighRestarts":
		return Potential, Warning, true
	case "Pending":
		return Potential, Warning, true
	case "Unknown":
		return Unknown, Warning, true
	default:
		return Unknown, Warning, true
	}
}

// warningEvents projects E1: Warning events with a recognized reason, grouped by
// involved-object UID and normalized code so replicas do not multiply findings.
// The free-text message is never projected; causation is never inferred.
func (e engine) warningEvents() []Finding {
	type group struct {
		subject Subject
		code    string
		count   int64
	}
	grouped := make(map[string]*group)
	var order []string
	for _, event := range e.input.Index.Events {
		if !strings.EqualFold(event.Type, "Warning") {
			continue
		}
		code, ok := eventReasonCode(event.Reason)
		if !ok {
			continue
		}
		subject := Subject{APIGroup: event.ObjectAPIVersion, Kind: event.ObjectKind, Namespace: event.ObjectNamespace, Name: event.ObjectName, UID: event.ObjectUID}
		key := subject.UID + "\x00" + subject.Kind + "\x00" + subject.Namespace + "\x00" + subject.Name + "\x00" + code
		if existing, ok := grouped[key]; ok {
			existing.count += max(event.Count, 1)
			continue
		}
		grouped[key] = &group{subject: subject, code: code, count: max(event.Count, 1)}
		order = append(order, key)
	}
	var findings []Finding
	for _, key := range order {
		entry := grouped[key]
		findings = append(findings, Finding{Rule: "E1", Subject: entry.subject, Code: entry.code, Certainty: Confirmed, Impact: Warning, Evidence: []string{"WarningEvent"}, NextCheck: "GetResource"})
	}
	return findings
}

// eventReasonCode normalizes a recognized Warning reason to a bounded code.
// Unrecognized reasons are not exported (no free text). Probe-related reasons
// collapse to ProbeFailed.
func eventReasonCode(reason string) (string, bool) {
	switch reason {
	case "Unhealthy":
		return "ProbeFailed", true
	case "Failed", "BackOff", "FailedScheduling", "FailedMount", "FailedAttachVolume", "ErrImagePull", "ImagePullBackOff", "Evicted", "NodeNotReady", "OOMKilling", "FailedCreate", "FailedSync":
		return reason, true
	default:
		if strings.Contains(strings.ToLower(reason), "probe") {
			return "ProbeFailed", true
		}
		return "", false
	}
}

// pvcProvisioning projects S2 from the observed claim phase. Pending is a
// directly observed condition (Confirmed/Warning); a failed claim is Critical.
// Storage-class absence and provisioning causes need the Storage domain (5C
// collection) and are not inferred here.
func (e engine) pvcProvisioning() []Finding {
	var findings []Finding
	for _, pvc := range e.input.Index.PVCs {
		subject := Subject{Kind: "PersistentVolumeClaim", Namespace: pvc.Namespace, Name: pvc.Name, UID: pvc.UID}
		switch pvc.Status {
		case "Pending":
			findings = append(findings, Finding{Rule: "S2", Subject: subject, Code: "PVCPending", Certainty: Confirmed, Impact: Warning, Evidence: []string{"ClaimPhase"}, NextCheck: "GetPVC"})
		case "Lost":
			findings = append(findings, Finding{Rule: "S2", Subject: subject, Code: "PVCLost", Certainty: Confirmed, Impact: Critical, Evidence: []string{"ClaimPhase"}, NextCheck: "GetPVC"})
		}
	}
	return findings
}

// configInventory projects C1: per-namespace ConfigMap inventory counts from the
// cached index and the structural references. Indirect references
// (ServiceAccount, Ingress/Gateway TLS) are not projected yet, so the inventory
// is Incomplete with an explicit gap (G1 partial). Counts are bounded aggregates,
// never free text.
func (e engine) configInventory() []Finding {
	visible := make(map[string]map[string]struct{})
	for _, config := range e.input.Index.ConfigMaps {
		if visible[config.Namespace] == nil {
			visible[config.Namespace] = make(map[string]struct{})
		}
		visible[config.Namespace][config.Name] = struct{}{}
	}
	type refStats struct {
		referenced map[string]struct{}
		optional   map[string]struct{}
		required   map[string]struct{}
	}
	refs := make(map[string]*refStats)
	collect := func(namespace string, list []resources.ConfigRefDTO) {
		if len(list) == 0 {
			return
		}
		if refs[namespace] == nil {
			refs[namespace] = &refStats{referenced: make(map[string]struct{}), optional: make(map[string]struct{}), required: make(map[string]struct{})}
		}
		for _, ref := range list {
			refs[namespace].referenced[ref.Name] = struct{}{}
			if ref.Optional {
				refs[namespace].optional[ref.Name] = struct{}{}
			} else {
				refs[namespace].required[ref.Name] = struct{}{}
			}
		}
	}
	for _, pod := range e.input.Index.Pods {
		collect(pod.Namespace, pod.ConfigMapRefs)
	}
	for _, workload := range e.input.Index.Workloads {
		collect(workload.Namespace, workload.ConfigMapRefs)
	}
	namespaces := make(map[string]struct{})
	for namespace := range visible {
		namespaces[namespace] = struct{}{}
	}
	for namespace := range refs {
		namespaces[namespace] = struct{}{}
	}
	var findings []Finding
	for namespace := range namespaces {
		vis := visible[namespace]
		stat := refs[namespace]
		if stat == nil {
			stat = &refStats{referenced: make(map[string]struct{}), optional: make(map[string]struct{}), required: make(map[string]struct{})}
		}
		resolved := 0
		for name := range stat.referenced {
			if _, ok := vis[name]; ok {
				resolved++
			}
		}
		unused := 0
		for name := range vis {
			if _, ok := stat.referenced[name]; !ok {
				unused++
			}
		}
		findings = append(findings, Finding{
			Rule: "C1", Subject: Subject{Kind: "ConfigMap", Namespace: namespace},
			Code: "ConfigMapInventory", Certainty: Incomplete, Impact: Info,
			Counts: map[string]int64{
				"visible": int64(len(vis)), "referenced": int64(len(stat.referenced)),
				"resolved": int64(resolved), "optional": int64(len(stat.optional)),
				"required": int64(len(stat.required)), "unused": int64(unused),
			},
			Gaps: []string{"IndirectRefsUnprojected"},
		})
	}
	return findings
}

// secretInventory projects the C1 Secret-side aggregate: distinct referenced
// Secret names from the Pod/Workload structural refs already projected (G1).
// Secrets are never retained in the cache index, so visibility/resolution cannot
// be computed; the inventory is Incomplete/Info with explicit gaps. Indirect
// sources are declared unprojected rather than inferred: ServiceAccount
// imagePullSecrets are never projected (V3-07), Ingress TLS secret names must not
// enter the public DTO (DoNotExposeTLSSecret) and the cache JSON-clones objects,
// and Gateway TLS is not collected. Projecting those refs needs a dedicated
// internal projection layer (async collection), not a public DTO field.
func (e engine) secretInventory() []Finding {
	type refStats struct {
		referenced map[string]struct{}
		optional   map[string]struct{}
		required   map[string]struct{}
	}
	refs := make(map[string]*refStats)
	add := func(namespace, name string, optional bool) {
		if name == "" {
			return
		}
		if refs[namespace] == nil {
			refs[namespace] = &refStats{referenced: make(map[string]struct{}), optional: make(map[string]struct{}), required: make(map[string]struct{})}
		}
		refs[namespace].referenced[name] = struct{}{}
		if optional {
			refs[namespace].optional[name] = struct{}{}
		} else {
			refs[namespace].required[name] = struct{}{}
		}
	}
	for _, pod := range e.input.Index.Pods {
		for _, ref := range pod.SecretRefs {
			add(pod.Namespace, ref.Name, ref.Optional)
		}
	}
	for _, workload := range e.input.Index.Workloads {
		for _, ref := range workload.SecretRefs {
			add(workload.Namespace, ref.Name, ref.Optional)
		}
	}
	// Internal-only Ingress TLS secret references (collected in memory, never via
	// the public DTO). A TLS secretName is a required reference.
	for _, ref := range e.input.Index.IngressTLSSecrets {
		add(ref.Namespace, ref.Name, false)
	}
	// Internal-only Gateway listener TLS certificateRefs (Secret kind only).
	for _, ref := range e.input.Index.GatewayTLSSecrets {
		add(ref.Namespace, ref.Name, false)
	}
	var findings []Finding
	for namespace, stat := range refs {
		findings = append(findings, Finding{
			Rule: "C1", Subject: Subject{Kind: "Secret", Namespace: namespace},
			Code: "SecretInventory", Certainty: Incomplete, Impact: Info,
			Counts: map[string]int64{
				"referenced": int64(len(stat.referenced)),
				"required":   int64(len(stat.required)),
				"optional":   int64(len(stat.optional)),
			},
			Gaps: []string{"SecretsNotLoaded", "ServiceAccountRefsUnprojected"},
		})
	}
	return findings
}

// configPending projects C2: a required (non-optional) ConfigMap reference whose
// target is not visible is a pending reference. With a complete cached snapshot
// it is Potential (a conclusive absence still needs an authorized GET); degraded
// coverage caps certainty. Optional references are not required absence. Secret
// references are Unknown because the cache index does not retain Secrets.
func (e engine) configPending() []Finding {
	visible := make(map[string]map[string]struct{})
	for _, config := range e.input.Index.ConfigMaps {
		if visible[config.Namespace] == nil {
			visible[config.Namespace] = make(map[string]struct{})
		}
		visible[config.Namespace][config.Name] = struct{}{}
	}
	requiredConfig := make(map[string]map[string]struct{})
	requiredSecret := make(map[string]map[string]struct{})
	collect := func(namespace string, configs, secrets []resources.ConfigRefDTO) {
		for _, ref := range configs {
			if ref.Optional {
				continue
			}
			if requiredConfig[namespace] == nil {
				requiredConfig[namespace] = make(map[string]struct{})
			}
			requiredConfig[namespace][ref.Name] = struct{}{}
		}
		for _, ref := range secrets {
			if ref.Optional {
				continue
			}
			if requiredSecret[namespace] == nil {
				requiredSecret[namespace] = make(map[string]struct{})
			}
			requiredSecret[namespace][ref.Name] = struct{}{}
		}
	}
	for _, pod := range e.input.Index.Pods {
		collect(pod.Namespace, pod.ConfigMapRefs, pod.SecretRefs)
	}
	for _, workload := range e.input.Index.Workloads {
		collect(workload.Namespace, workload.ConfigMapRefs, workload.SecretRefs)
	}
	// Internal-only Ingress TLS secret references are required references; Secrets
	// are not retained in the index, so they surface as Unknown SecretPending.
	for _, ref := range e.input.Index.IngressTLSSecrets {
		if requiredSecret[ref.Namespace] == nil {
			requiredSecret[ref.Namespace] = make(map[string]struct{})
		}
		requiredSecret[ref.Namespace][ref.Name] = struct{}{}
	}
	for _, ref := range e.input.Index.GatewayTLSSecrets {
		if requiredSecret[ref.Namespace] == nil {
			requiredSecret[ref.Namespace] = make(map[string]struct{})
		}
		requiredSecret[ref.Namespace][ref.Name] = struct{}{}
	}
	var findings []Finding
	for namespace, names := range requiredConfig {
		state := e.sourceState(resources.TopicConfigMaps, namespace)
		for name := range names {
			if _, ok := visible[namespace][name]; ok {
				continue
			}
			certainty, gaps := pendingCertainty(state)
			findings = append(findings, Finding{Rule: "C2", Subject: Subject{Kind: "ConfigMap", Namespace: namespace, Name: name}, Code: "ConfigMapPending", Certainty: certainty, Impact: Warning, Evidence: []string{"RequiredReference"}, Gaps: gaps, NextCheck: "GetConfigMap"})
		}
	}
	for namespace, names := range requiredSecret {
		for name := range names {
			findings = append(findings, Finding{Rule: "C2", Subject: Subject{Kind: "Secret", Namespace: namespace, Name: name}, Code: "SecretPending", Certainty: Unknown, Impact: Warning, Evidence: []string{"RequiredReference"}, Gaps: []string{"SecretsNotLoaded"}, NextCheck: "GetSecretMetadata"})
		}
	}
	return findings
}

// pendingCertainty maps source coverage to the certainty of a pending required
// reference. A complete snapshot supports Potential, never Confirmed absence.
func pendingCertainty(state SourceState) (Certainty, []string) {
	switch state {
	case SourceDenied:
		return PermissionDenied, []string{"ConfigMapsDenied"}
	case SourceIncomplete:
		return Incomplete, []string{"ConfigMapsIncomplete"}
	case SourceUnknown:
		return Unknown, []string{"ConfigMapsUnknown"}
	default:
		return Potential, nil
	}
}

// batchWorkloads projects W3 from the observed Job/CronJob status. A terminal
// failure is a directly observed condition (Confirmed/Warning); suspend is
// intentional (NotApplicable); an Unknown status (for example a CronJob whose
// Job history is incomplete) stays Unknown. Completed/healthy batches produce no
// finding. Recurrence is never inferred without history.
func (e engine) batchWorkloads() []Finding {
	var findings []Finding
	for _, workload := range e.input.Index.Workloads {
		if workload.Kind != "Job" && workload.Kind != "CronJob" {
			continue
		}
		subject := Subject{APIGroup: workloadAPIGroup(workload.Kind), Kind: workload.Kind, Namespace: workload.Namespace, Name: workload.Name, UID: workload.UID}
		switch workload.Status {
		case resources.WorkloadFailed:
			findings = append(findings, Finding{Rule: "W3", Subject: subject, Code: "BatchFailed", Certainty: Confirmed, Impact: Warning, Evidence: []string{"TerminalFailure"}, NextCheck: "GetWorkload"})
		case resources.WorkloadSuspended:
			findings = append(findings, Finding{Rule: "W3", Subject: subject, Code: "Suspended", Certainty: NotApplicable, Impact: Info})
		case resources.WorkloadUnknown:
			findings = append(findings, Finding{Rule: "W3", Subject: subject, Code: "BatchStateUnknown", Certainty: Unknown, Impact: Warning, Gaps: []string{"HistoryIncomplete"}, NextCheck: "GetWorkload"})
		}
	}
	return findings
}

// endpointReadiness projects N2: a selector-backed Service whose joined
// EndpointSlices expose no ready endpoint is only Potential (propagation delay,
// scale-to-zero and publishNotReadyAddresses are legitimate). ready=nil is not
// false, so an all-nil readiness is Unknown. Degraded slice coverage caps
// certainty. Addresses and ports are never exported.
func (e engine) endpointReadiness() []Finding {
	slicesByService := make(map[string][]resources.EndpointSliceDTO)
	for _, slice := range e.input.Index.EndpointSlices {
		if slice.ServiceName == "" {
			continue
		}
		key := slice.Namespace + "\x00" + slice.ServiceName
		slicesByService[key] = append(slicesByService[key], slice)
	}
	var findings []Finding
	for _, service := range e.input.Index.Services {
		if len(service.Selector) == 0 || service.Type == "ExternalName" {
			continue
		}
		subject := Subject{Kind: "Service", Namespace: service.Namespace, Name: service.Name, UID: service.UID}
		state := e.sourceState(resources.TopicEndpointSlices, service.Namespace)
		switch state {
		case SourceDenied:
			findings = append(findings, Finding{Rule: "N2", Subject: subject, Code: "EndpointsUnknown", Certainty: PermissionDenied, Impact: Warning, Gaps: []string{"EndpointSlicesDenied"}, NextCheck: "ListEndpointSlices"})
			continue
		case SourceUnknown:
			findings = append(findings, Finding{Rule: "N2", Subject: subject, Code: "EndpointsUnknown", Certainty: Unknown, Impact: Warning, Gaps: []string{"EndpointSlicesUnknown"}, NextCheck: "ListEndpointSlices"})
			continue
		}
		total, ready, unknownReady := 0, 0, 0
		for _, slice := range slicesByService[service.Namespace+"\x00"+service.Name] {
			for _, endpoint := range slice.Endpoints {
				total++
				switch {
				case endpoint.Conditions.Ready == nil:
					unknownReady++
				case *endpoint.Conditions.Ready:
					ready++
				}
			}
		}
		if ready > 0 {
			continue
		}
		if total > 0 && unknownReady == total {
			findings = append(findings, Finding{Rule: "N2", Subject: subject, Code: "ReadinessUnknown", Certainty: Unknown, Impact: Warning, Gaps: []string{"EndpointReadinessNil"}, NextCheck: "ListEndpointSlices"})
			continue
		}
		certainty, gaps := Potential, []string(nil)
		if state == SourceIncomplete {
			certainty, gaps = Incomplete, []string{"EndpointSlicesIncomplete"}
		}
		findings = append(findings, Finding{Rule: "N2", Subject: subject, Code: "NoReadyEndpoints", Certainty: certainty, Impact: Warning, Evidence: []string{"EndpointSliceConditions"}, Gaps: gaps, NextCheck: "ListEndpointSlices"})
	}
	return findings
}

// claimConsumers projects S3: a Bound PVC with no observable consumer is only
// Potential, and only while every consumer source is complete. StatefulSet
// ordinals, post-scale retention, clones, snapshots and historical Jobs are
// legitimate alternatives, so abandonment is never Confirmed and no deletion is
// ever recommended. Pending/Lost claims are handled by S2.
func (e engine) claimConsumers() []Finding {
	consumers := make(map[string]map[string]struct{})
	for _, pod := range e.input.Index.Pods {
		for _, name := range pod.PVCs {
			addConsumer(consumers, pod.Namespace, name)
		}
	}
	for _, workload := range e.input.Index.Workloads {
		for _, name := range workload.PVCs {
			addConsumer(consumers, workload.Namespace, name)
		}
	}
	var findings []Finding
	for _, claim := range e.input.Index.PVCs {
		if claim.Status != "Bound" {
			continue
		}
		if _, used := consumers[claim.Namespace][claim.Name]; used {
			continue
		}
		subject := Subject{Kind: "PersistentVolumeClaim", Namespace: claim.Namespace, Name: claim.Name, UID: claim.UID}
		pods := e.sourceState(resources.TopicPods, claim.Namespace)
		workloads := e.sourceState(resources.TopicWorkloads, claim.Namespace)
		certainty, gaps := absenceCertainty(pods, workloads)
		findings = append(findings, Finding{Rule: "S3", Subject: subject, Code: "ClaimWithoutConsumer", Certainty: certainty, Impact: Info, Gaps: gaps, NextCheck: "ListConsumers"})
	}
	return findings
}

// storageInventory projects S1: PV/PVC counts by phase plus reciprocal-binding
// observations. A Released PV is only Potential (Retain, pre-binding and
// deletion/provisioning in progress are legitimate, never abandonment, and no
// deletion is ever recommended). A Bound PVC whose volumeName matches no
// collected PV is a divergence to re-read, never Confirmed; it is only asserted
// when PVs were actually collected. PVs come from the bounded async collection,
// so the inventory is Incomplete with an explicit partial-collection gap.
func (e engine) storageInventory() []Finding {
	if len(e.input.Index.PVs) == 0 && len(e.input.Index.PVCs) == 0 {
		return nil
	}
	var findings []Finding
	pvCounts := make(map[string]int64)
	pvByName := make(map[string]resources.PersistentVolumeDTO)
	for _, pv := range e.input.Index.PVs {
		pvCounts[pv.Status]++
		pvByName[pv.Name] = pv
		if pv.Status == "Released" {
			findings = append(findings, Finding{Rule: "S1", Subject: Subject{Kind: "PersistentVolume", Name: pv.Name, UID: pv.UID}, Code: "VolumeReleased", Certainty: Potential, Impact: Info, Evidence: []string{"PhaseReleased"}, NextCheck: "GetPersistentVolume"})
		}
	}
	pvcCounts := make(map[string]int64)
	for _, pvc := range e.input.Index.PVCs {
		pvcCounts[pvc.Status]++
		if pvc.Status == "Bound" && pvc.VolumeName != "" && len(e.input.Index.PVs) > 0 {
			pv, ok := pvByName[pvc.VolumeName]
			subject := Subject{Kind: "PersistentVolumeClaim", Namespace: pvc.Namespace, Name: pvc.Name, UID: pvc.UID}
			switch {
			case !ok:
				findings = append(findings, Finding{Rule: "S1", Subject: subject, Code: "ClaimBindingDivergence", Certainty: Potential, Impact: Warning, Evidence: []string{"VolumeNameUnmatched"}, Gaps: []string{"StorageCollectionPartial"}, NextCheck: "GetPersistentVolume"})
			case pv.Claim != nil && pv.Claim.UID != "" && pvc.UID != "" && pv.Claim.UID != pvc.UID:
				// The PV names this claim but points at a different UID: a recycled
				// claim name, not a reciprocal binding. Never Confirmed from cache.
				findings = append(findings, Finding{Rule: "S1", Subject: subject, Code: "ClaimBindingDivergence", Certainty: Potential, Impact: Warning, Evidence: []string{"ClaimUIDMismatch"}, Gaps: []string{"StorageCollectionPartial"}, NextCheck: "GetPersistentVolume"})
			}
		}
	}
	findings = append(findings, Finding{
		Rule: "S1", Subject: Subject{Kind: "PersistentVolume"}, Code: "StorageInventory", Certainty: Incomplete, Impact: Info,
		Counts: map[string]int64{
			"pvAvailable": pvCounts["Available"], "pvReleased": pvCounts["Released"], "pvPending": pvCounts["Pending"], "pvBound": pvCounts["Bound"], "pvFailed": pvCounts["Failed"],
			"pvcBound": pvcCounts["Bound"], "pvcPending": pvcCounts["Pending"], "pvcLost": pvcCounts["Lost"],
		},
		Gaps: []string{"StorageCollectionPartial"},
	})
	return findings
}

// resilience projects E2 from supplemental collection. A PodDisruptionBudget
// with no disruptions allowed while it expects pods is a Potential resilience
// risk: a restrictive PDB may be intentional, so it is never Confirmed, and no
// finalizer removal is ever suggested. PDBs come from the bounded async
// collection; without collected PDBs nothing is inferred.
func (e engine) resilience() []Finding {
	var findings []Finding
	for _, pdb := range e.input.Index.PDBs {
		if pdb.DisruptionsAllowed == 0 && pdb.ExpectedPods > 0 {
			findings = append(findings, Finding{Rule: "E2", Subject: Subject{Kind: "PodDisruptionBudget", Namespace: pdb.Namespace, Name: pdb.Name}, Code: "NoDisruptionMargin", Certainty: Potential, Impact: Warning, Evidence: []string{"DisruptionsAllowedZero"}, NextCheck: "GetPDB"})
		}
	}
	return findings
}

// hpaScaling projects W5 from supplemental HPA collection. A ScalingActive=False
// condition is a Potential scaling risk (the metrics source may be unavailable;
// absence of Metrics Server or a 503 is never treated as zero, so it is never
// Confirmed). A ScalingLimited=True condition means the HPA is at its cap, which
// may be intentional, so it is also Potential. At most one finding per HPA
// (inactive takes priority); without collected HPAs nothing is inferred.
func (e engine) hpaScaling() []Finding {
	var findings []Finding
	for _, hpa := range e.input.Index.HPAs {
		inactive, limited := false, false
		for _, condition := range hpa.Conditions {
			if condition.Type == "ScalingActive" && condition.Status == "False" {
				inactive = true
			}
			if condition.Type == "ScalingLimited" && condition.Status == "True" {
				limited = true
			}
		}
		subject := Subject{Kind: "HorizontalPodAutoscaler", Namespace: hpa.Namespace, Name: hpa.Name}
		switch {
		case inactive:
			findings = append(findings, Finding{Rule: "W5", Subject: subject, Code: "ScalingInactive", Certainty: Potential, Impact: Warning, Evidence: []string{"ScalingActiveFalse"}, Gaps: []string{"MetricsSourceUnverified"}, NextCheck: "GetHPA"})
		case limited:
			findings = append(findings, Finding{Rule: "W5", Subject: subject, Code: "ScalingLimited", Certainty: Potential, Impact: Warning, Evidence: []string{"ScalingLimitedTrue"}, NextCheck: "GetHPA"})
		}
	}
	return findings
}

// podResources projects W4 from the cached Pod inventory: a regular container
// with neither requests nor limits is a Potential configuration observation. A
// LimitRange default may apply and unset resources may be intentional, so it is
// never Confirmed; without a valid utilization series no waste is estimated.
// Init/ephemeral containers are excluded. No commands, paths or headers are read.
func (e engine) podResources() []Finding {
	var findings []Finding
	for _, pod := range e.input.Index.Pods {
		unset := false
		for _, container := range pod.Containers {
			if container.Type != "regular" {
				continue
			}
			budget := pod.ContainerResources[container.Name]
			if budget.CPURequest == nil && budget.CPULimit == nil && budget.MemoryRequest == nil && budget.MemoryLimit == nil {
				unset = true
				break
			}
		}
		if unset {
			findings = append(findings, Finding{Rule: "W4", Subject: Subject{Kind: "Pod", Namespace: pod.Namespace, Name: pod.Name, UID: pod.UID}, Code: "ResourcesUnset", Certainty: Potential, Impact: Info, Evidence: []string{"NoRequestsNoLimits"}, Gaps: []string{"LimitRangeDefaultUnverified"}, NextCheck: "GetPod"})
		}
	}
	return findings
}

// ingressBackends projects N3 from the cached Ingress/Service inventory: an
// Ingress path whose Service backend is not visible in the same namespace is a
// Potential unresolved reference. The Service may be outside the loaded scope, so
// it is never Confirmed; static objects never prove connectivity, and scope is
// never crossed to prove absence. Denied/unknown Service coverage skips the rule.
func (e engine) ingressBackends() []Finding {
	var findings []Finding
	for _, ingress := range e.input.Index.Ingresses {
		state := e.sourceState(resources.TopicServices, ingress.Namespace)
		if state == SourceDenied || state == SourceUnknown {
			continue
		}
		visible := make(map[string]struct{})
		for _, service := range e.input.Index.Services {
			if service.Namespace == ingress.Namespace {
				visible[service.Name] = struct{}{}
			}
		}
		unresolved := false
		for _, path := range ingress.Paths {
			if path.Backend.ServiceName == "" {
				continue
			}
			if _, ok := visible[path.Backend.ServiceName]; !ok {
				unresolved = true
				break
			}
		}
		if unresolved {
			findings = append(findings, Finding{Rule: "N3", Subject: Subject{Kind: "Ingress", Namespace: ingress.Namespace, Name: ingress.Name}, Code: "BackendServiceUnresolved", Certainty: Potential, Impact: Warning, Evidence: []string{"BackendServiceNotVisible"}, Gaps: []string{"ServicesCoveragePartial"}, NextCheck: "GetService"})
		}
	}
	return findings
}

// replicaDistribution projects E2 from the cached Pod inventory: two or more
// replicas of the same ReplicaSet/StatefulSet scheduled on a single node are a
// Potential concentration risk. Concentration may be intentional (affinity,
// topology, small clusters), so it is never Confirmed and no rebalance is forced.
// Pods without an owner or node are skipped.
func (e engine) replicaDistribution() []Finding {
	type group struct {
		count   int
		nodes   map[string]struct{}
		subject Subject
	}
	groups := make(map[string]*group)
	var order []string
	for _, pod := range e.input.Index.Pods {
		if pod.Owner == nil || pod.Node == nil || *pod.Node == "" {
			continue
		}
		if pod.Owner.Kind != "ReplicaSet" && pod.Owner.Kind != "StatefulSet" {
			continue
		}
		key := pod.Namespace + "\x00" + pod.Owner.Kind + "\x00" + pod.Owner.Name
		entry := groups[key]
		if entry == nil {
			entry = &group{nodes: make(map[string]struct{}), subject: Subject{APIGroup: workloadAPIGroup(pod.Owner.Kind), Kind: pod.Owner.Kind, Namespace: pod.Namespace, Name: pod.Owner.Name, UID: pod.Owner.UID}}
			groups[key] = entry
			order = append(order, key)
		}
		entry.count++
		entry.nodes[*pod.Node] = struct{}{}
	}
	var findings []Finding
	for _, key := range order {
		entry := groups[key]
		if entry.count >= 2 && len(entry.nodes) == 1 {
			findings = append(findings, Finding{Rule: "E2", Subject: entry.subject, Code: "ReplicaConcentration", Certainty: Potential, Impact: Info, Evidence: []string{"SingleNode"}, NextCheck: "ListPods"})
		}
	}
	return findings
}

// gatewayConditions projects N3 from supplemental Gateway API collection. An
// Accepted=False condition means the controller has not accepted the Gateway/
// route, and ResolvedRefs=False means backend references are unresolved (possibly
// a missing ReferenceGrant). Both are Potential: the controller may still be
// reconciling (observedGeneration lag) and static objects never prove
// connectivity, so neither is ever Confirmed. At most one finding per object
// (not-accepted takes priority); without collected Gateways nothing is inferred.
func (e engine) gatewayConditions() []Finding {
	var findings []Finding
	objects := append(append([]resources.GatewayDTO{}, e.input.Index.Gateways...), e.input.Index.HTTPRoutes...)
	for _, gateway := range objects {
		notAccepted, refsUnresolved := false, false
		for _, condition := range gateway.Conditions {
			if condition.Type == "Accepted" && condition.Status == "False" {
				notAccepted = true
			}
			if condition.Type == "ResolvedRefs" && condition.Status == "False" {
				refsUnresolved = true
			}
		}
		apiGroup := gateway.APIVersion
		if slash := strings.Index(apiGroup, "/"); slash >= 0 {
			apiGroup = apiGroup[:slash]
		}
		subject := Subject{APIGroup: apiGroup, Kind: gateway.Kind, Namespace: gateway.Namespace, Name: gateway.Name, UID: gateway.UID}
		switch {
		case notAccepted:
			findings = append(findings, Finding{Rule: "N3", Subject: subject, Code: "GatewayNotAccepted", Certainty: Potential, Impact: Warning, Evidence: []string{"AcceptedFalse"}, Gaps: []string{"ControllerReconcileUnverified"}, NextCheck: "GetGatewayResource"})
		case refsUnresolved:
			findings = append(findings, Finding{Rule: "N3", Subject: subject, Code: "RefsNotResolved", Certainty: Potential, Impact: Warning, Evidence: []string{"ResolvedRefsFalse"}, Gaps: []string{"ReferenceGrantUnverified"}, NextCheck: "GetGatewayResource"})
		}
	}
	return findings
}

// quotaNearLimit projects E2 from supplemental ResourceQuota collection: a quota
// whose used quantity reaches at least 90% of its hard limit for any resource is
// a Potential resilience risk. Usage fluctuates and a tight quota may be
// intentional, so it is never Confirmed, and no monetary cost is estimated.
// Quantities are parsed with Kubernetes types; unparseable or zero-hard entries
// are skipped. Without collected quotas nothing is inferred.
func (e engine) quotaNearLimit() []Finding {
	var findings []Finding
	for _, quota := range e.input.Index.ResourceQuotas {
		near := false
		for name, hardStr := range quota.Hard {
			usedStr, ok := quota.Used[name]
			if !ok {
				continue
			}
			hard, err := resource.ParseQuantity(hardStr)
			if err != nil {
				continue
			}
			used, err := resource.ParseQuantity(usedStr)
			if err != nil {
				continue
			}
			hardFloat := hard.AsApproximateFloat64()
			if hardFloat > 0 && used.AsApproximateFloat64()/hardFloat >= 0.9 {
				near = true
				break
			}
		}
		if near {
			findings = append(findings, Finding{Rule: "E2", Subject: Subject{Kind: "ResourceQuota", Namespace: quota.Namespace, Name: quota.Name}, Code: "QuotaNearLimit", Certainty: Potential, Impact: Warning, Evidence: []string{"UsedNearHard"}, NextCheck: "GetResourceQuota"})
		}
	}
	return findings
}

// namedPorts projects W4 from the cached Service/Pod inventory: a Service with a
// named targetPort that no backing Pod (matched by selector in the same
// namespace) resolves through a named container port is a Potential unresolved
// reference. The resolving Pod may be outside the loaded scope, so it is never
// Confirmed; a Service with no backing Pods is left to N1 (zero matches), not
// flagged here. Only port names are compared — never numbers or addresses.
func (e engine) namedPorts() []Finding {
	var findings []Finding
	for _, service := range e.input.Index.Services {
		if len(service.Selector) == 0 {
			continue
		}
		var named []string
		for _, port := range service.Ports {
			if port.TargetPort.Type != "name" {
				continue
			}
			if name, ok := port.TargetPort.Value.(string); ok && name != "" {
				named = append(named, name)
			}
		}
		if len(named) == 0 {
			continue
		}
		resolved := make(map[string]struct{})
		backing := 0
		for _, pod := range e.input.Index.Pods {
			if pod.Namespace != service.Namespace || !selectorMatches(service.Selector, pod.Labels) {
				continue
			}
			backing++
			for _, name := range pod.PortNames {
				resolved[name] = struct{}{}
			}
		}
		if backing == 0 {
			continue
		}
		unresolved := false
		for _, name := range named {
			if _, ok := resolved[name]; !ok {
				unresolved = true
				break
			}
		}
		if unresolved {
			findings = append(findings, Finding{Rule: "W4", Subject: Subject{Kind: "Service", Namespace: service.Namespace, Name: service.Name, UID: service.UID}, Code: "NamedPortUnresolved", Certainty: Potential, Impact: Warning, Evidence: []string{"NamedTargetPortUnmatched"}, Gaps: []string{"PodPortCoveragePartial"}, NextCheck: "GetPod"})
		}
	}
	return findings
}

// namespaceLifecycle projects E2 from supplemental namespace collection. A
// namespace stuck in Terminating is a Potential lifecycle risk (deletion may be
// blocked by finalizers); a prolonged termination adds evidence. It is never
// Confirmed, and no finalizer removal is ever suggested. Without collected
// namespaces nothing is inferred.
func (e engine) namespaceLifecycle() []Finding {
	var findings []Finding
	for _, namespace := range e.input.Index.Namespaces {
		if namespace.Phase != "Terminating" {
			continue
		}
		evidence := []string{"PhaseTerminating"}
		if namespace.AgeSeconds > 300 {
			evidence = append(evidence, "ProlongedTermination")
		}
		findings = append(findings, Finding{Rule: "E2", Subject: Subject{Kind: "Namespace", Name: namespace.Name, UID: namespace.UID}, Code: "NamespaceTerminating", Certainty: Potential, Impact: Warning, Evidence: evidence, Gaps: []string{"FinalizerStateUnverified"}, NextCheck: "GetNamespace"})
	}
	return findings
}

// probeRestarts projects W4 from the cached Pod inventory: a Pod with restarts
// whose regular container declares a liveness probe is a Potential probe/restart
// correlation (the probe may be restarting the container). Correlation is not
// causation, so it is never Confirmed; probe commands/paths/headers are never
// read. Pods without restarts or without a liveness probe are not flagged.
func (e engine) probeRestarts() []Finding {
	var findings []Finding
	for _, pod := range e.input.Index.Pods {
		if pod.Restarts <= 0 {
			continue
		}
		liveness := false
		for _, container := range pod.Containers {
			if container.Type != "regular" {
				continue
			}
			if pod.ContainerProbes[container.Name].Liveness {
				liveness = true
				break
			}
		}
		if liveness {
			findings = append(findings, Finding{Rule: "W4", Subject: Subject{Kind: "Pod", Namespace: pod.Namespace, Name: pod.Name, UID: pod.UID}, Code: "ProbeRestartCorrelation", Certainty: Potential, Impact: Warning, Evidence: []string{"LivenessProbeWithRestarts"}, Gaps: []string{"ProbeCausationUnverified"}, NextCheck: "GetPod"})
		}
	}
	return findings
}

// nodePressure projects E2 from supplemental Node collection, gathered only when
// expressly authorized. A Node reporting MemoryPressure/DiskPressure/PIDPressure
// =True is a Potential resilience risk (pressure may be transient or workload
// driven), never Confirmed. Without collected Node pressures nothing is inferred.
func (e engine) nodePressure() []Finding {
	var findings []Finding
	for _, pressure := range e.input.Index.NodePressures {
		findings = append(findings, Finding{Rule: "E2", Subject: Subject{Kind: "Node", Name: pressure.Name}, Code: "NodePressure", Certainty: Potential, Impact: Warning, Evidence: []string{pressure.Condition}, NextCheck: "GetNode"})
	}
	return findings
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
