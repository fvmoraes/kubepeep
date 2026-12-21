package diagnostic

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/fvmoraes/kubepeep/internal/services/resources"
)

// RulesVersion stamps every finding set so a stale result can be rejected.
const RulesVersion = "2026-12-20.1"

// RunState is the lifecycle of one investigation run. External send (5D) has an
// independent state; a remote failure never invalidates the local analysis.
type RunState string

const (
	RunQueued     RunState = "queued"
	RunCollecting RunState = "collecting"
	RunEvaluating RunState = "evaluating"
	RunComplete   RunState = "complete"
	RunPartial    RunState = "partial"
	RunCancelled  RunState = "cancelled"
	RunFailed     RunState = "failed"
)

// Terminal reports whether a run can no longer change state.
func (state RunState) Terminal() bool {
	switch state {
	case RunComplete, RunPartial, RunCancelled, RunFailed:
		return true
	default:
		return false
	}
}

// RunMode distinguishes the target-scoped Resource investigation from the
// domain-aggregated Environment investigation (5C).
type RunMode string

const (
	ModeResource    RunMode = "Resource"
	ModeEnvironment RunMode = "Environment"
)

// RunTarget is the validated local subject of a Resource run.
type RunTarget struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// Budget bounds one run. The local Resource run reads only the cached index,
// so MaxOperations counts index projections, never extra Kubernetes reads. An
// async Environment collection spends MaxOperations on authorized Kubernetes
// operations (pages, discovery, revisions, reconfirmations) and stops at the
// first ceiling, reporting partial.
type Budget struct {
	MaxFindings   int
	MaxOperations int
	Timeout       time.Duration
	// AuthorizeNodeCollection gates supplemental Node pressure collection (E2).
	// Node data is collected only when expressly authorized; the default false
	// keeps Node pressure out of the collection unless the operator consents.
	AuthorizeNodeCollection bool
}

// Run is one investigation. Its ID is opaque high entropy and never authorizes
// by itself; the immutable selection binding and the session do. Revision
// increments on every state change so a poller can detect progress.
type Run struct {
	ID               string    `json:"id"`
	Mode             RunMode   `json:"mode"`
	Target           RunTarget `json:"target"`
	Generation       string    `json:"generation"`
	Context          string    `json:"context"`
	ClusterProfileID int64     `json:"clusterProfileId"`
	RulesVersion     string    `json:"rulesVersion"`
	State            RunState  `json:"state"`
	Revision         int64     `json:"revision"`
	CreatedAt        time.Time `json:"createdAt"`
	Deadline         time.Time `json:"deadline"`
	Findings         []Finding `json:"findings,omitempty"`
	Partial          bool      `json:"partial"`
	// Progress reports bounded async collection progress (collected/pending/
	// denied/operations/domain). It is zero for synchronous local runs.
	Progress CollectProgress `json:"progress"`
	// cancel stops the async collection goroutine; never serialized.
	cancel context.CancelFunc
}

// Coordinator owns local runs in memory. It performs no Kubernetes I/O: a
// Resource run evaluates the cached index supplied by the caller. Runs expire
// with the selection generation; a generation change discards them.
type Coordinator struct {
	mu           sync.Mutex
	runs         map[string]*Run
	generation   string
	now          func() time.Time
	random       io.Reader
	rulesVersion string
	// activeCollection is the ID of the one async collection allowed per session.
	activeCollection string
}

// NewCoordinator creates a coordinator bound to a selection generation.
func NewCoordinator(generation string, now func() time.Time, random io.Reader) *Coordinator {
	if now == nil {
		now = time.Now
	}
	if random == nil {
		random = rand.Reader
	}
	return &Coordinator{runs: make(map[string]*Run), generation: generation, now: now, random: random, rulesVersion: RulesVersion}
}

// Start creates a Resource run and evaluates it synchronously over the cached
// index, scoped to the target's two-hop neighborhood. It returns the terminal
// run (complete or partial). The caller supplies the index and the already
// resolved investigation; no cluster read happens here.
func (c *Coordinator) Start(target RunTarget, context string, clusterProfileID int64, index resources.LocalIndexSnapshot, investigation resources.Investigation, budget Budget) (*Run, error) {
	if c == nil {
		return nil, fmt.Errorf("diagnostic: coordinator is unavailable")
	}
	if target.Kind == "" || target.Namespace == "" || target.Name == "" {
		return nil, fmt.Errorf("diagnostic: run target is incomplete")
	}
	id, err := c.newID()
	if err != nil {
		return nil, err
	}
	if budget.MaxFindings <= 0 {
		budget.MaxFindings = 20
	}
	if budget.Timeout <= 0 {
		budget.Timeout = 10 * time.Second
	}
	created := c.now().UTC()
	run := &Run{
		ID: id, Mode: ModeResource, Target: target,
		Generation: c.generation, Context: context, ClusterProfileID: clusterProfileID,
		RulesVersion: c.rulesVersion, State: RunQueued, Revision: 1,
		CreatedAt: created, Deadline: created.Add(budget.Timeout),
	}
	c.mu.Lock()
	c.runs[id] = run
	c.mu.Unlock()

	c.transition(run, RunCollecting)
	c.transition(run, RunEvaluating)
	findings := Evaluate(Input{Index: index, Now: created})
	scoped := scopeToNeighborhood(findings, investigation)
	partial := false
	if len(scoped) > budget.MaxFindings {
		scoped = scoped[:budget.MaxFindings]
		partial = true
	}
	if c.now().UTC().After(run.Deadline) {
		partial = true
	}
	run.Findings = scoped
	run.Partial = partial
	if partial {
		c.transition(run, RunPartial)
	} else {
		c.transition(run, RunComplete)
	}
	return run, nil
}

// StartEnvironment creates an Environment run that aggregates findings across
// the whole cached index by domain, without target-neighborhood scoping. This
// local increment reads only the cache; async collection of domains beyond the
// cache (with progress and a Kubernetes operation budget) is a later 5C step.
func (c *Coordinator) StartEnvironment(context string, clusterProfileID int64, index resources.LocalIndexSnapshot, budget Budget) (*Run, error) {
	if c == nil {
		return nil, fmt.Errorf("diagnostic: coordinator is unavailable")
	}
	id, err := c.newID()
	if err != nil {
		return nil, err
	}
	if budget.MaxFindings <= 0 {
		budget.MaxFindings = 20
	}
	if budget.Timeout <= 0 {
		budget.Timeout = 45 * time.Second
	}
	created := c.now().UTC()
	run := &Run{
		ID: id, Mode: ModeEnvironment,
		Generation: c.generation, Context: context, ClusterProfileID: clusterProfileID,
		RulesVersion: c.rulesVersion, State: RunQueued, Revision: 1,
		CreatedAt: created, Deadline: created.Add(budget.Timeout),
	}
	c.mu.Lock()
	c.runs[id] = run
	c.mu.Unlock()

	c.transition(run, RunCollecting)
	c.transition(run, RunEvaluating)
	findings := Evaluate(Input{Index: index, Now: created})
	partial := false
	if len(findings) > budget.MaxFindings {
		findings = findings[:budget.MaxFindings]
		partial = true
	}
	if c.now().UTC().After(run.Deadline) {
		partial = true
	}
	run.Findings = findings
	run.Partial = partial
	if partial {
		c.transition(run, RunPartial)
	} else {
		c.transition(run, RunComplete)
	}
	return run, nil
}

// GroupByDomain buckets findings for the Environment view. The order of domains
// is stable; within a domain the engine's ordering is preserved.
func GroupByDomain(findings []Finding) map[Domain][]Finding {
	grouped := make(map[Domain][]Finding)
	for _, finding := range findings {
		grouped[finding.Domain] = append(grouped[finding.Domain], finding)
	}
	return grouped
}

// Get returns a snapshot of a run by ID. The ID alone never authorizes; the
// caller must already hold the session and matching generation.
func (c *Coordinator) Get(id string) (Run, bool) {
	if c == nil {
		return Run{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	run, ok := c.runs[id]
	if !ok {
		return Run{}, false
	}
	return *run, true
}

// Cancel idempotently cancels a non-terminal run. A terminal run is unchanged
// and Cancel reports false. Cancellation never recovers bytes already sent.
func (c *Coordinator) Cancel(id string) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	run, ok := c.runs[id]
	if !ok || run.State.Terminal() {
		return false
	}
	run.State = RunCancelled
	run.Revision++
	if run.cancel != nil {
		run.cancel()
	}
	return true
}

// DiscardGeneration drops every run when the selection generation changes, so
// no result replays into another window, profile or generation.
func (c *Coordinator) DiscardGeneration(generation string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if generation == c.generation {
		return
	}
	c.generation = generation
	for _, run := range c.runs {
		if run.cancel != nil {
			run.cancel()
		}
	}
	c.activeCollection = ""
	c.runs = make(map[string]*Run)
}

func (c *Coordinator) transition(run *Run, state RunState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if run.State.Terminal() {
		return
	}
	run.State = state
	run.Revision++
}

func (c *Coordinator) newID() (string, error) {
	bytes := make([]byte, 24)
	if _, err := io.ReadFull(c.random, bytes); err != nil {
		return "", fmt.Errorf("diagnostic: generate run id: %w", err)
	}
	return "run_" + base64.RawURLEncoding.EncodeToString(bytes), nil
}

// scopeToNeighborhood keeps only findings whose subject belongs to the target's
// two-hop neighborhood (the target plus the seven investigation groups). This
// is the Resource-mode boundary; Environment (5C) aggregates by domain instead.
func scopeToNeighborhood(findings []Finding, investigation resources.Investigation) []Finding {
	keys := make(map[string]struct{})
	add := func(resource resources.IndexedResource) {
		keys[neighborhoodKey(resource.Kind, resource.Namespace, resource.Name, resource.UID)] = struct{}{}
		if resource.UID != "" {
			keys[neighborhoodKey(resource.Kind, resource.Namespace, resource.Name, "")] = struct{}{}
		}
	}
	add(investigation.Target)
	for _, group := range [][]resources.IndexedResource{
		investigation.OwnerChain, investigation.Pods, investigation.Services,
		investigation.EndpointSlices, investigation.ConfigMaps, investigation.PVCs, investigation.Events,
	} {
		for _, resource := range group {
			add(resource)
		}
	}
	scoped := make([]Finding, 0, len(findings))
	for _, finding := range findings {
		key := neighborhoodKey(finding.Subject.Kind, finding.Subject.Namespace, finding.Subject.Name, finding.Subject.UID)
		if _, ok := keys[key]; ok {
			scoped = append(scoped, finding)
			continue
		}
		if finding.Subject.UID != "" {
			if _, ok := keys[neighborhoodKey(finding.Subject.Kind, finding.Subject.Namespace, finding.Subject.Name, "")]; ok {
				scoped = append(scoped, finding)
			}
		}
	}
	return scoped
}

func neighborhoodKey(kind, namespace, name, uid string) string {
	return kind + "\x00" + namespace + "\x00" + name + "\x00" + uid
}
