package diagnostic

import (
	"context"
	"fmt"
	"time"

	"github.com/fvmoraes/kubepeep/internal/services/resources"
)

// processCollectionSlots bounds active async collections across the whole
// process (plan: at most two). A coordinator additionally allows only one active
// collection per session. Navigation always has priority; collection never
// expands beyond these ceilings.
var processCollectionSlots = make(chan struct{}, 2)

// VerifyOutcome is the result of one authorized GET for a pending config ref.
// A served 404 from the correct namespace/endpoint is the only conclusive
// absence; a real 403 prevails over any positive cache; anything else is Unknown.
type VerifyOutcome string

const (
	VerifyAbsent  VerifyOutcome = "Absent"  // served 404 -> Confirmed absence
	VerifyPresent VerifyOutcome = "Present" // exists -> resolved, no pending finding
	VerifyDenied  VerifyOutcome = "Denied"  // real 403 -> PermissionDenied
	VerifyUnknown VerifyOutcome = "Unknown" // error / SSAR unavailable -> Unknown
)

// PendingRef is one required (non-optional) config reference whose target is not
// visible in the cached index and may be verified by an authorized GET.
type PendingRef struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// RefVerification pairs a pending reference with its authorized GET outcome.
type RefVerification struct {
	Ref     PendingRef    `json:"ref"`
	Outcome VerifyOutcome `json:"outcome"`
}

// CollectProgress reports bounded collection progress. The coordinator stamps it
// onto the run and increments the revision so a poller can detect delta.
type CollectProgress struct {
	Collected  int    `json:"collected"`
	Pending    int    `json:"pending"`
	Denied     int    `json:"denied"`
	Operations int    `json:"operations"`
	Domain     Domain `json:"domain"`
}

// CollectRequest bounds one async collection. MaxOperations counts every
// Kubernetes operation (pages, discovery, revisions, reconfirmations); the
// collector must stop at the first ceiling and report partial.
type CollectRequest struct {
	Generation       string
	Context          string
	ClusterProfileID int64
	Namespaces       []string
	MaxOperations    int
	PendingRefs      []PendingRef
	// CollectPersistentVolumes requests supplemental cluster-scoped PV collection
	// for the S1 storage inventory, within the same operation budget.
	CollectPersistentVolumes bool
	// CollectPDBs requests supplemental PodDisruptionBudget collection for the E2
	// resilience rules, within the same operation budget.
	CollectPDBs bool
	// CollectHPAs requests supplemental HorizontalPodAutoscaler collection for the
	// W5 scaling rules, within the same operation budget.
	CollectHPAs bool
	// CollectGateways requests supplemental Gateway API collection for the N3
	// route/gateway rules, within the same operation budget.
	CollectGateways bool
	// CollectResourceQuotas requests supplemental ResourceQuota collection for the
	// E2 resilience rules, within the same operation budget.
	CollectResourceQuotas bool
	// CollectNamespaces requests supplemental namespace collection for the E2
	// lifecycle rules, within the same operation budget.
	CollectNamespaces bool
	// CollectHTTPRoutes requests supplemental HTTPRoute collection for the N3
	// route rules, within the same operation budget.
	CollectHTTPRoutes bool
	// CollectIngressTLS requests internal-only Ingress TLS secret reference
	// projection for the C1/C2 secret inventory, within the same operation budget.
	CollectIngressTLS bool
	// CollectGatewayTLS requests internal-only Gateway listener TLS certificateRef
	// projection for the C1/C2 secret inventory, within the same operation budget.
	CollectGatewayTLS bool
	// CollectNodes requests internal-only Node pressure projection for E2. Set
	// only when expressly authorized (Budget.AuthorizeNodeCollection).
	CollectNodes bool
}

// CollectResult carries verification outcomes and accounting. Denied lists
// source cells whose authorization was conclusively refused. Partial reports
// that collection stopped early (operation ceiling or a server 429 respecting
// Retry-After) so the run is marked partial even below the finding budget.
type CollectResult struct {
	Verifications []RefVerification
	Operations    int
	Denied        []SourceRef
	Partial       bool
	// PVs holds supplemental PersistentVolumes collected for S1 (cluster-scoped).
	PVs []resources.PersistentVolumeDTO
	// PDBs holds supplemental PodDisruptionBudgets collected for E2.
	PDBs []resources.PodDisruptionBudgetDTO
	// HPAs holds supplemental HorizontalPodAutoscalers collected for W5.
	HPAs []resources.HorizontalPodAutoscalerDTO
	// Gateways holds supplemental Gateway API resources collected for N3.
	Gateways []resources.GatewayDTO
	// ResourceQuotas holds supplemental ResourceQuotas collected for E2.
	ResourceQuotas []resources.ResourceQuotaDTO
	// Namespaces holds supplemental namespaces collected for E2.
	Namespaces []resources.NamespaceDTO
	// HTTPRoutes holds supplemental HTTPRoutes collected for N3.
	HTTPRoutes []resources.GatewayDTO
	// IngressTLSSecrets holds internal-only Ingress TLS secret references (C1/C2).
	IngressTLSSecrets []resources.TLSSecretRef
	// GatewayTLSSecrets holds internal-only Gateway listener TLS certificateRefs (C1/C2).
	GatewayTLSSecrets []resources.TLSSecretRef
	// NodePressures holds internal-only Node pressure conditions (E2), collected
	// only when expressly authorized.
	NodePressures []resources.NodePressure
}

// Collector performs bounded, authorized collection beyond the cached index. It
// is injected so the coordinator stays free of Kubernetes I/O and tests can use
// a fake. Implementations must enforce metadata-only reads for Secret/ConfigMap,
// respect known denials, and never mutate Kubernetes.
type Collector interface {
	Collect(ctx context.Context, request CollectRequest, progress func(CollectProgress)) (CollectResult, error)
}

// StartEnvironmentAsync creates an Environment run that collects beyond the cache
// asynchronously. It returns the queued run immediately (opaque ID); a goroutine
// drives collecting -> evaluating -> complete/partial, bounded by the operation
// budget and deadline, cancellable, and fenced by the selection generation. Only
// one collection runs per coordinator (session) and two per process. The cached
// index is still the base; collection only verifies pending config references.
func (c *Coordinator) StartEnvironmentAsync(ctx context.Context, contextName string, clusterProfileID int64, index resources.LocalIndexSnapshot, collector Collector, budget Budget) (*Run, error) {
	if c == nil {
		return nil, fmt.Errorf("diagnostic: coordinator is unavailable")
	}
	if collector == nil {
		return nil, fmt.Errorf("diagnostic: collector is unavailable")
	}
	if budget.MaxFindings <= 0 {
		budget.MaxFindings = 20
	}
	if budget.MaxOperations <= 0 {
		budget.MaxOperations = 120
	}
	if budget.Timeout <= 0 {
		budget.Timeout = 45 * time.Second
	}
	id, err := c.newID()
	if err != nil {
		return nil, err
	}
	created := c.now().UTC()
	run := &Run{
		ID: id, Mode: ModeEnvironment,
		Generation: c.generation, Context: contextName, ClusterProfileID: clusterProfileID,
		RulesVersion: c.rulesVersion, State: RunQueued, Revision: 1,
		CreatedAt: created, Deadline: created.Add(budget.Timeout),
	}

	c.mu.Lock()
	if c.activeCollection != "" {
		c.mu.Unlock()
		return nil, ErrCollectionBusy
	}
	// Reserve the process slot before registering; release on any early exit.
	select {
	case processCollectionSlots <- struct{}{}:
	default:
		c.mu.Unlock()
		return nil, ErrCollectionBusy
	}
	runCtx, cancel := context.WithDeadline(ctx, run.Deadline)
	run.cancel = cancel
	c.runs[id] = run
	c.activeCollection = id
	c.mu.Unlock()

	// Return a stable snapshot of the queued run: the goroutine mutates the live
	// run stored in the coordinator, so the caller must never marshal the pointer.
	snapshot := *run
	go c.driveCollection(runCtx, run, index, collector, budget)
	return &snapshot, nil
}

// ErrCollectionBusy reports that the session or process collection ceiling was
// reached; the caller should surface 429 and propose a narrower manual run.
var ErrCollectionBusy = fmt.Errorf("diagnostic: an investigation collection is already active")

// driveCollection runs the async lifecycle. It never panics out: a recovery
// marks the run failed. Cancellation retains the local partial summary.
func (c *Coordinator) driveCollection(ctx context.Context, run *Run, index resources.LocalIndexSnapshot, collector Collector, budget Budget) {
	defer func() {
		if recovered := recover(); recovered != nil {
			c.fail(run)
		}
		c.mu.Lock()
		if c.activeCollection == run.ID {
			c.activeCollection = ""
		}
		if run.cancel != nil {
			run.cancel()
		}
		c.mu.Unlock()
		<-processCollectionSlots
	}()

	c.transition(run, RunCollecting)
	request := CollectRequest{
		Generation: run.Generation, Context: run.Context, ClusterProfileID: run.ClusterProfileID,
		MaxOperations: budget.MaxOperations, PendingRefs: pendingConfigRefs(index),
		CollectPersistentVolumes: true,
		CollectPDBs:              true,
		CollectHPAs:              true,
		CollectGateways:          true,
		CollectResourceQuotas:    true,
		CollectNamespaces:        true,
		CollectHTTPRoutes:        true,
		CollectIngressTLS:        true,
		CollectGatewayTLS:        true,
		CollectNodes:             budget.AuthorizeNodeCollection,
	}
	progress := func(p CollectProgress) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if run.State.Terminal() {
			return
		}
		run.Progress = p
		run.Revision++
	}
	result, err := collector.Collect(ctx, request, progress)
	if ctx.Err() != nil || c.cancelled(run) {
		c.finishCancelled(run, index, budget)
		return
	}
	if err != nil {
		c.fail(run)
		return
	}

	c.transition(run, RunEvaluating)
	if len(result.PVs) > 0 {
		index.PVs = append(index.PVs, result.PVs...)
	}
	if len(result.PDBs) > 0 {
		index.PDBs = append(index.PDBs, result.PDBs...)
	}
	if len(result.HPAs) > 0 {
		index.HPAs = append(index.HPAs, result.HPAs...)
	}
	if len(result.Gateways) > 0 {
		index.Gateways = append(index.Gateways, result.Gateways...)
	}
	if len(result.ResourceQuotas) > 0 {
		index.ResourceQuotas = append(index.ResourceQuotas, result.ResourceQuotas...)
	}
	if len(result.Namespaces) > 0 {
		index.Namespaces = append(index.Namespaces, result.Namespaces...)
	}
	if len(result.HTTPRoutes) > 0 {
		index.HTTPRoutes = append(index.HTTPRoutes, result.HTTPRoutes...)
	}
	if len(result.IngressTLSSecrets) > 0 {
		index.IngressTLSSecrets = append(index.IngressTLSSecrets, result.IngressTLSSecrets...)
	}
	if len(result.GatewayTLSSecrets) > 0 {
		index.GatewayTLSSecrets = append(index.GatewayTLSSecrets, result.GatewayTLSSecrets...)
	}
	if len(result.NodePressures) > 0 {
		index.NodePressures = append(index.NodePressures, result.NodePressures...)
	}
	findings := Evaluate(Input{Index: index, Now: c.now().UTC(), Denied: result.Denied})
	findings = applyVerifications(findings, result.Verifications)
	partial := false
	if len(findings) > budget.MaxFindings {
		findings = findings[:budget.MaxFindings]
		partial = true
	}
	if result.Partial || result.Operations >= budget.MaxOperations || c.now().UTC().After(run.Deadline) {
		partial = true
	}
	c.mu.Lock()
	if !run.State.Terminal() {
		run.Findings = findings
		run.Partial = partial
		run.Progress.Operations = result.Operations
		if partial {
			run.State = RunPartial
		} else {
			run.State = RunComplete
		}
		run.Revision++
	}
	c.mu.Unlock()
}

// pendingConfigRefs derives the required config references not visible in the
// cached index: the candidates an authorized GET may verify. Optional references
// are never pending absence.
func pendingConfigRefs(index resources.LocalIndexSnapshot) []PendingRef {
	visibleConfig := make(map[string]map[string]struct{})
	for _, config := range index.ConfigMaps {
		if visibleConfig[config.Namespace] == nil {
			visibleConfig[config.Namespace] = make(map[string]struct{})
		}
		visibleConfig[config.Namespace][config.Name] = struct{}{}
	}
	seen := make(map[string]struct{})
	var refs []PendingRef
	add := func(kind, namespace, name string) {
		key := kind + "\x00" + namespace + "\x00" + name
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		refs = append(refs, PendingRef{Kind: kind, Namespace: namespace, Name: name})
	}
	collect := func(namespace string, configs, secrets []resources.ConfigRefDTO) {
		for _, ref := range configs {
			if ref.Optional {
				continue
			}
			if _, ok := visibleConfig[namespace][ref.Name]; ok {
				continue
			}
			add("ConfigMap", namespace, ref.Name)
		}
		for _, ref := range secrets {
			if ref.Optional {
				continue
			}
			add("Secret", namespace, ref.Name)
		}
	}
	for _, pod := range index.Pods {
		collect(pod.Namespace, pod.ConfigMapRefs, pod.SecretRefs)
	}
	for _, workload := range index.Workloads {
		collect(workload.Namespace, workload.ConfigMapRefs, workload.SecretRefs)
	}
	return refs
}

// applyVerifications upgrades C2 pending findings using authorized GET outcomes.
// A served 404 (Absent) is the only conclusive absence -> Confirmed; a real 403
// (Denied) -> PermissionDenied; Present resolves the reference (finding removed);
// Unknown leaves the cached certainty unchanged. No other rule is affected.
func applyVerifications(findings []Finding, verifications []RefVerification) []Finding {
	byRef := make(map[string]VerifyOutcome)
	for _, verification := range verifications {
		byRef[verification.Ref.Kind+"\x00"+verification.Ref.Namespace+"\x00"+verification.Ref.Name] = verification.Outcome
	}
	result := make([]Finding, 0, len(findings))
	for _, finding := range findings {
		if finding.Rule != "C2" {
			result = append(result, finding)
			continue
		}
		outcome, ok := byRef[finding.Subject.Kind+"\x00"+finding.Subject.Namespace+"\x00"+finding.Subject.Name]
		if !ok {
			result = append(result, finding)
			continue
		}
		switch outcome {
		case VerifyPresent:
			// Resolved: the reference target exists; drop the pending finding.
			continue
		case VerifyAbsent:
			finding.Certainty = Confirmed
			finding.Gaps = nil
			finding.Evidence = append(finding.Evidence, "AuthorizedGet404")
		case VerifyDenied:
			finding.Certainty = PermissionDenied
			finding.Gaps = []string{"GetDenied"}
		case VerifyUnknown:
			// Leave the cached certainty; absence is not conclusive.
		}
		result = append(result, finding)
	}
	return result
}

func (c *Coordinator) cancelled(run *Run) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return run.State == RunCancelled
}

func (c *Coordinator) fail(run *Run) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if run.State.Terminal() {
		return
	}
	run.State = RunFailed
	run.Revision++
}

// finishCancelled retains the local cached summary as a non-exportable partial,
// per the plan: cancellation keeps only the already-validated local analysis.
func (c *Coordinator) finishCancelled(run *Run, index resources.LocalIndexSnapshot, budget Budget) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if run.State.Terminal() && run.State != RunCancelled {
		return
	}
	findings := Evaluate(Input{Index: index, Now: c.now().UTC()})
	if len(findings) > budget.MaxFindings {
		findings = findings[:budget.MaxFindings]
	}
	run.Findings = findings
	run.Partial = true
	run.State = RunCancelled
	run.Revision++
}
