package actions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fvmoraes/kubepeep/internal/services/authorization"
	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	"github.com/fvmoraes/kubepeep/internal/services/resourcecatalog"
	"github.com/fvmoraes/kubepeep/internal/services/resources"
	kvalidation "k8s.io/apimachinery/pkg/util/validation"
)

// SetDeleteCatalog connects the discovered-resource catalog, which resolves
// custom resources and tells whether the API server offers delete for them.
func (s *Service) SetDeleteCatalog(catalog DeleteCatalog) {
	s.mu.Lock()
	s.deleteCatalog = catalog
	s.mu.Unlock()
}

type resolvedItem struct {
	request  BulkDeleteItemRequest
	resource DeleteResource
	// problem is set when the item cannot be deleted whatever the user confirms.
	problem string
}

type evaluatedItem struct {
	resolvedItem
	facts      ObjectFacts
	assessment RiskAssessment
	permission BulkDeletePermission
}

func (s *Service) catalog() DeleteCatalog {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deleteCatalog
}

// resolveDeleteResource turns a collection identifier into an API resource.
// Registered collections are exact. A discovered resource must be in the cached
// catalog and offer the delete verb.
func (s *Service) resolveDeleteResource(binding namespaces.SelectionBinding, collection string) (DeleteResource, string, error) {
	if len(collection) == 0 || len(collection) > 400 {
		return DeleteResource{}, "", validationError(FieldViolation{Field: "items.collection", Rule: "required"})
	}
	if registered, ok := resourcecatalog.Lookup(collection); ok {
		return DeleteResource{Collection: collection, Group: registered.Group, Version: registered.Version, Resource: registered.Resource, Kind: registered.Kind, Namespaced: registered.Namespaced}, "", nil
	}
	dynamic, ok := resources.ParseDynamicCollection(resources.Collection(collection))
	if !ok {
		return DeleteResource{}, "", validationError(FieldViolation{Field: "items.collection", Rule: "registered_or_discovered_resource"})
	}
	resource := DeleteResource{Collection: collection, Group: dynamic.Group, Version: dynamic.Version, Resource: dynamic.Resource, Kind: dynamic.Resource, Namespaced: dynamic.Namespaced}
	catalog := s.catalog()
	if catalog == nil {
		return resource, "NOT_IN_CATALOG", nil
	}
	kind, canDelete, found := catalog.LookupDeletable(binding, dynamic.Group, dynamic.Version, dynamic.Resource, dynamic.Namespaced)
	if !found {
		return resource, "NOT_IN_CATALOG", nil
	}
	resource.Kind = kind
	if !canDelete {
		return resource, "NOT_DELETABLE", nil
	}
	return resource, "", nil
}

func (s *Service) resolveItems(binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, items []BulkDeleteItemRequest, requireUID bool) ([]resolvedItem, error) {
	if len(items) == 0 || len(items) > MaximumBulkDeleteItems {
		return nil, validationError(FieldViolation{Field: "items", Rule: fmt.Sprintf("between_1_and_%d", MaximumBulkDeleteItems)})
	}
	resolved := make([]resolvedItem, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		resource, problem, err := s.resolveDeleteResource(binding, item.Collection)
		if err != nil {
			return nil, err
		}
		if !resourcecatalog.ValidName(item.Name) {
			return nil, validationError(FieldViolation{Field: "items.name", Rule: "valid_object_name"})
		}
		if resource.Namespaced {
			if len(kvalidation.IsDNS1123Label(item.Namespace)) != 0 {
				return nil, validationError(FieldViolation{Field: "items.namespace", Rule: "kubernetes_dns_label"})
			}
			if !slices.Contains(resolution.Namespaces, item.Namespace) {
				return nil, publicError(CodeForbidden, http.StatusForbidden, false, nil)
			}
		} else if item.Namespace != "" {
			return nil, validationError(FieldViolation{Field: "items.namespace", Rule: "empty_for_cluster_scoped_resources"})
		}
		if requireUID && (item.UID == "" || validateOpaquePrecondition("items.uid", item.UID) != nil) {
			return nil, validationError(FieldViolation{Field: "items.uid", Rule: "required_precondition"})
		}
		identity := item.Collection + "\x00" + item.Namespace + "\x00" + item.Name
		if seen[identity] {
			return nil, validationError(FieldViolation{Field: "items", Rule: "unique"})
		}
		seen[identity] = true
		resolved = append(resolved, resolvedItem{request: item, resource: resource, problem: problem})
	}
	return resolved, nil
}

// evaluate reads metadata for every selected object, verifies the controller
// owners that would recreate them, and classifies each one. It issues reads
// only; nothing is changed.
func (s *Service) evaluate(ctx context.Context, binding namespaces.SelectionBinding, adapter DeleteFactsAdapter, items []resolvedItem, hints bool) ([]evaluatedItem, error) {
	target := MutationTarget{ClusterProfileID: binding.ClusterProfileID, Context: binding.Context, Generation: binding.Generation}
	refs := make([]FactsRef, 0, len(items))
	for _, item := range items {
		if item.problem != "" {
			continue
		}
		refs = append(refs, factsRef(item))
		if item.resource.Group == "" && item.resource.Resource == "endpoints" {
			refs = append(refs, FactsRef{Version: "v1", Resource: "services", Namespaced: true, Namespace: item.request.Namespace, Name: item.request.Name, WantSelector: true})
		}
	}
	facts := map[FactsKey]ObjectFacts{}
	if len(refs) > 0 {
		read, err := adapter.ReadFacts(ctx, target, refs)
		if err != nil {
			return nil, translateError(err)
		}
		facts = read
	}
	// Verify each distinct controller owner once.
	ownerRefs := map[FactsKey]FactsRef{}
	for _, item := range items {
		if item.problem != "" {
			continue
		}
		owner, lookup, ok := RecreatingOwnerResource(item.resource.Group, item.resource.Resource, facts[factsRef(item).Key()].Owners)
		if !ok {
			continue
		}
		ref := FactsRef{Group: lookup.Group, Version: lookup.Version, Resource: lookup.Resource, Namespaced: true, Namespace: item.request.Namespace, Name: owner.Name}
		ownerRefs[ref.Key()] = ref
	}
	owners := map[FactsKey]ObjectFacts{}
	if len(ownerRefs) > 0 {
		list := make([]FactsRef, 0, len(ownerRefs))
		for _, ref := range ownerRefs {
			list = append(list, ref)
		}
		read, err := adapter.ReadFacts(ctx, target, list)
		if err != nil {
			// An unreadable owner is unverified, which raises the level; it must
			// not fail the whole preview.
			read = map[FactsKey]ObjectFacts{}
		}
		owners = read
	}
	evaluated := make([]evaluatedItem, 0, len(items))
	permissions := map[string]BulkDeletePermission{}
	for _, item := range items {
		entry := evaluatedItem{resolvedItem: item}
		entry.facts = facts[factsRef(item).Key()]
		subject := DeleteSubject{Group: item.resource.Group, Resource: item.resource.Resource, Facts: entry.facts}
		if owner, lookup, ok := RecreatingOwnerResource(item.resource.Group, item.resource.Resource, entry.facts.Owners); ok {
			found := owners[FactsKey{Group: lookup.Group, Resource: lookup.Resource, Namespace: item.request.Namespace, Name: owner.Name}]
			subject.Owner = &OwnerState{Exists: found.Known && found.Exists, SameUID: found.UID != "" && found.UID == owner.UID, Terminating: found.Terminating}
		}
		if item.resource.Group == "" && item.resource.Resource == "endpoints" {
			service := facts[FactsKey{Resource: "services", Namespace: item.request.Namespace, Name: item.request.Name}]
			subject.Service = &service
		}
		entry.assessment = ClassifyDelete(subject)
		if hints {
			entry.permission = s.permissionHint(ctx, binding, item, permissions)
		}
		evaluated = append(evaluated, entry)
	}
	return evaluated, nil
}

func factsRef(item resolvedItem) FactsRef {
	return FactsRef{Group: item.resource.Group, Version: item.resource.Version, Resource: item.resource.Resource, Namespaced: item.resource.Namespaced, Namespace: item.request.Namespace, Name: item.request.Name}
}

// permissionHint is a cached, namespace-level authorization hint for the
// preview. It never grants anything: every delete is reviewed again, fresh and
// per object, when it runs.
func (s *Service) permissionHint(ctx context.Context, binding namespaces.SelectionBinding, item resolvedItem, cache map[string]BulkDeletePermission) BulkDeletePermission {
	key := authorization.Key{Generation: binding.Generation, Namespace: item.request.Namespace, APIGroup: item.resource.Group, Resource: item.resource.Resource, Verb: "delete"}
	cacheKey := key.Namespace + "\x00" + key.APIGroup + "\x00" + key.Resource
	if hint, ok := cache[cacheKey]; ok {
		return hint
	}
	hint := PermissionUnknown
	if capability, err := s.authorizer.Revalidate(ctx, key, authorization.OperationRead); err == nil || capability.Decision != "" {
		switch capability.Decision {
		case authorization.DecisionAllowed:
			hint = PermissionAllowed
		case authorization.DecisionDenied:
			hint = PermissionDenied
		}
	}
	cache[cacheKey] = hint
	return hint
}

func problemOf(entry evaluatedItem, requested string) string {
	switch {
	case entry.problem != "":
		return entry.problem
	case entry.facts.Known && !entry.facts.Exists:
		return "NOT_FOUND"
	case entry.facts.Known && entry.facts.Terminating:
		return "ALREADY_TERMINATING"
	case requested != "" && entry.facts.UID != "" && requested != entry.facts.UID:
		return "REPLACED"
	}
	return ""
}

func actionable(entries []evaluatedItem) []DeleteRiskLevel {
	levels := make([]DeleteRiskLevel, 0, len(entries))
	for _, entry := range entries {
		if problemOf(entry, "") == "" {
			levels = append(levels, entry.assessment.Level)
		}
	}
	return levels
}

func (s *Service) validateBulkSelection(binding namespaces.SelectionBinding, generation string, target BulkDeleteTarget) error {
	if err := validateBinding(binding); err != nil {
		return err
	}
	violations := make([]FieldViolation, 0, 3)
	if generation != binding.Generation {
		violations = append(violations, FieldViolation{Field: "expectedGeneration", Rule: "matches_active_generation"})
	}
	if target.ClusterProfileID != binding.ClusterProfileID {
		violations = append(violations, FieldViolation{Field: "target.clusterProfileId", Rule: "matches_active_selection"})
	}
	if target.Context != binding.Context {
		violations = append(violations, FieldViolation{Field: "target.context", Rule: "matches_active_selection"})
	}
	if len(violations) > 0 {
		return validationError(violations...)
	}
	return s.requireCurrent(binding.Generation)
}

// PreviewBulkDelete is a dry run. It reports, per object, the risk level the
// server will enforce, existing finalizers or termination, a cached permission
// hint, and cascade warnings. It changes nothing.
func (s *Service) PreviewBulkDelete(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, request BulkDeletePreviewRequest) (BulkDeletePreviewDTO, error) {
	if err := validateContext(ctx); err != nil {
		return BulkDeletePreviewDTO{}, err
	}
	if err := s.validateBulkSelection(binding, request.ExpectedGeneration, request.Target); err != nil {
		return BulkDeletePreviewDTO{}, err
	}
	adapter, ok := s.adapter.(DeleteFactsAdapter)
	if !ok {
		return BulkDeletePreviewDTO{}, publicError(CodeInternal, http.StatusNotImplemented, false, nil)
	}
	items, err := s.resolveItems(binding, resolution, request.Items, false)
	if err != nil {
		return BulkDeletePreviewDTO{}, err
	}
	var entries []evaluatedItem
	if err := s.guardedRead(ctx, binding, func(operationContext context.Context) (evalErr error) {
		entries, evalErr = s.evaluate(operationContext, binding, adapter, items, true)
		return evalErr
	}); err != nil {
		return BulkDeletePreviewDTO{}, err
	}
	preview := BulkDeletePreviewDTO{
		Generation: binding.Generation, Context: binding.Context, Cluster: binding.Cluster,
		Level: MaxRisk(actionable(entries)...), ConfirmWord: ReinforcedPhrase,
		Namespaces: []string{}, Kinds: []string{}, Items: make([]BulkDeletePreviewItem, 0, len(entries)), Warnings: []BulkDeleteWarning{},
	}
	if preview.Level != RiskReinforced {
		preview.ConfirmWord = ""
	}
	namespaceSet, kindSet := map[string]bool{}, map[string]bool{}
	warnings := map[string]*BulkDeleteWarning{}
	for _, entry := range entries {
		problem := problemOf(entry, entry.request.UID)
		finalizers := copyStrings(entry.facts.Finalizers)
		if finalizers == nil {
			finalizers = []string{}
		}
		preview.Items = append(preview.Items, BulkDeletePreviewItem{
			Collection: entry.resource.Collection, Kind: entry.resource.Kind, Namespace: entry.request.Namespace, Name: entry.request.Name, UID: entry.facts.UID,
			Risk: entry.assessment.Level, RiskReason: entry.assessment.Reason, Problem: problem, Terminating: entry.facts.Terminating, Finalizers: finalizers, Permission: entry.permission,
		})
		if entry.request.Namespace != "" {
			namespaceSet[entry.request.Namespace] = true
		}
		kindSet[entry.resource.Kind] = true
		if problem != "" {
			continue
		}
		for _, warning := range WarningsFor(entry.resource.Group, entry.resource.Resource) {
			existing := warnings[warning.Code]
			if existing == nil {
				existing = &BulkDeleteWarning{Code: warning.Code, Message: warning.Message}
				warnings[warning.Code] = existing
			}
			if !slices.Contains(existing.Kinds, entry.resource.Kind) {
				existing.Kinds = append(existing.Kinds, entry.resource.Kind)
			}
		}
	}
	preview.Namespaces = sortedKeys(namespaceSet)
	preview.Kinds = sortedKeys(kindSet)
	codes := make([]string, 0, len(warnings))
	for code := range warnings {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	for _, code := range codes {
		sort.Strings(warnings[code].Kinds)
		preview.Warnings = append(preview.Warnings, *warnings[code])
	}
	return preview, nil
}

// guardedRead runs a metadata read under the generation fence, so a read that
// outlives a context switch is canceled and its result discarded.
func (s *Service) guardedRead(ctx context.Context, binding namespaces.SelectionBinding, read func(context.Context) error) error {
	operationContext, release, err := s.beginOperation(ctx, binding.Generation)
	if err != nil {
		return err
	}
	defer release()
	if err := s.requireCurrent(binding.Generation); err != nil {
		return err
	}
	readErr := read(operationContext)
	if currentErr := s.requireCurrent(binding.Generation); currentErr != nil {
		return currentErr
	}
	if readErr != nil {
		return translateError(readErr)
	}
	return nil
}

func sortedKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// requireDeleteConfirmation enforces the confirmation of a risk level. It is
// the only place the rule lives, so every delete path applies the same one.
func requireDeleteConfirmation(level DeleteRiskLevel, confirmed, acknowledged bool, typed string) error {
	violations := make([]FieldViolation, 0, 3)
	if !confirmed {
		violations = append(violations, FieldViolation{Field: "confirmed", Rule: "must_be_true"})
	}
	if level >= RiskReinforced {
		if !acknowledged {
			violations = append(violations, FieldViolation{Field: "acknowledged", Rule: "must_be_true"})
		}
		if typed != ReinforcedPhrase {
			violations = append(violations, FieldViolation{Field: "typedConfirmation", Rule: "must_equal_" + ReinforcedPhrase})
		}
	}
	if len(violations) == 0 {
		return nil
	}
	err := publicError(CodeConfirmationRequired, http.StatusPreconditionRequired, false, nil)
	err.Details = violations
	return err
}

// operationIdentity makes two requests for the same objects, in the same
// selection, the same operation.
func operationIdentity(binding namespaces.SelectionBinding, items []evaluatedItem) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, item.resource.Collection+"|"+item.request.Namespace+"|"+item.request.Name+"|"+item.request.UID)
	}
	sort.Strings(parts)
	digest := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s\x00%s\x00%s", binding.ClusterProfileID, binding.Context, binding.Generation, strings.Join(parts, "\n"))))
	return hex.EncodeToString(digest[:])
}

// StartBulkDelete validates, enforces the confirmation of the level the server
// computed, and starts the delete as a background operation.
func (s *Service) StartBulkDelete(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, request BulkDeleteRequest) (BulkDeleteOperationDTO, error) {
	if err := validateContext(ctx); err != nil {
		return BulkDeleteOperationDTO{}, err
	}
	if err := s.validateBulkSelection(binding, request.ExpectedGeneration, request.Target); err != nil {
		return BulkDeleteOperationDTO{}, err
	}
	if request.Action != ActionBulkDelete {
		return BulkDeleteOperationDTO{}, validationError(FieldViolation{Field: "action", Rule: string(ActionBulkDelete)})
	}
	adapter, ok := s.adapter.(DeleteFactsAdapter)
	if !ok {
		return BulkDeleteOperationDTO{}, publicError(CodeInternal, http.StatusNotImplemented, false, nil)
	}
	items, err := s.resolveItems(binding, resolution, request.Items, true)
	if err != nil {
		return BulkDeleteOperationDTO{}, err
	}
	var entries []evaluatedItem
	if err := s.guardedRead(ctx, binding, func(operationContext context.Context) (evalErr error) {
		entries, evalErr = s.evaluate(operationContext, binding, adapter, items, false)
		return evalErr
	}); err != nil {
		return BulkDeleteOperationDTO{}, err
	}
	level := MaxRisk(actionable(entries)...)
	if err := requireDeleteConfirmation(level, request.Confirmed, request.Acknowledged, request.TypedConfirmation); err != nil {
		return BulkDeleteOperationDTO{}, err
	}
	registry := s.bulkRegistry()
	identity := operationIdentity(binding, entries)
	operation, replayed, err := registry.begin(s, binding, identity, level, entries)
	if err != nil {
		return BulkDeleteOperationDTO{}, err
	}
	if replayed {
		dto := operation.snapshot()
		dto.Replayed = true
		return dto, nil
	}
	go func() {
		defer s.bulkWG.Done()
		s.runBulkDelete(operation, adapter, binding)
	}()
	return operation.snapshot(), nil
}

func (s *Service) GetBulkDelete(binding namespaces.SelectionBinding, id string) (BulkDeleteOperationDTO, error) {
	operation := s.bulkRegistry().get(binding, id)
	if operation == nil {
		return BulkDeleteOperationDTO{}, publicError(CodeNotFound, http.StatusNotFound, false, nil)
	}
	return operation.snapshot(), nil
}

// CancelBulkDelete stops starting new deletes. Deletes already sent are not
// undone, and the objects not yet reached are reported as canceled.
func (s *Service) CancelBulkDelete(binding namespaces.SelectionBinding, id string) (BulkDeleteOperationDTO, error) {
	operation := s.bulkRegistry().get(binding, id)
	if operation == nil {
		return BulkDeleteOperationDTO{}, publicError(CodeNotFound, http.StatusNotFound, false, nil)
	}
	operation.requestCancel()
	return operation.snapshot(), nil
}

// ---- operation registry ---------------------------------------------------

type bulkRegistry struct {
	mu         sync.Mutex
	operations map[string]*bulkOperation
	byIdentity map[string]*bulkOperation
}

func (s *Service) bulkRegistry() *bulkRegistry {
	s.bulkOnce.Do(func() {
		s.bulkOps = &bulkRegistry{operations: map[string]*bulkOperation{}, byIdentity: map[string]*bulkOperation{}}
	})
	return s.bulkOps
}

type bulkOperation struct {
	mu       sync.Mutex
	id       string
	binding  namespaces.SelectionBinding
	identity string
	level    DeleteRiskLevel
	state    BulkDeleteState
	results  []BulkDeleteResult
	entries  []evaluatedItem
	started  time.Time
	finished time.Time
	canceled bool
	ctx      context.Context
	cancel   context.CancelFunc
	clock    Clock
}

func (r *bulkRegistry) begin(s *Service, binding namespaces.SelectionBinding, identity string, level DeleteRiskLevel, entries []evaluatedItem) (*bulkOperation, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.purgeLocked(s.clock.Now())
	if existing := r.byIdentity[identity]; existing != nil && existing.running() {
		return existing, true, nil
	}
	running := 0
	for _, operation := range r.operations {
		if operation.running() {
			running++
		}
	}
	if running >= maximumRunningBulkOperations {
		return nil, false, publicError(CodeBusy, http.StatusTooManyRequests, true, nil)
	}
	if s.isShutdown() {
		return nil, false, publicError(CodeServerShutdown, http.StatusServiceUnavailable, true, nil)
	}
	id, err := cryptoIdentifiers{}.NewID("bulk_")
	if err != nil {
		return nil, false, publicError(CodeInternal, http.StatusInternalServerError, false, err)
	}
	ctx, cancel := context.WithCancel(s.rootCtx)
	operation := &bulkOperation{
		id: id, binding: binding, identity: identity, level: level, state: BulkRunning, entries: entries,
		started: s.clock.Now().UTC(), ctx: ctx, cancel: cancel, clock: s.clock, results: make([]BulkDeleteResult, len(entries)),
	}
	for index, entry := range entries {
		operation.results[index] = BulkDeleteResult{Collection: entry.resource.Collection, Kind: entry.resource.Kind, Namespace: entry.request.Namespace, Name: entry.request.Name, Status: StatusPending}
		operation.settleUpFront(index, entry)
	}
	r.operations[id] = operation
	r.byIdentity[identity] = operation
	// Registered under the registry lock, which Shutdown also takes before it
	// waits, so the wait can never miss a runner that is about to start.
	s.bulkWG.Add(1)
	return operation, false, nil
}

// settleUpFront resolves what is already known before any delete is sent.
func (o *bulkOperation) settleUpFront(index int, entry evaluatedItem) {
	set := func(status BulkDeleteStatus, code ErrorCode, message string) {
		o.results[index].Status, o.results[index].Code, o.results[index].Message = status, code, message
		if len(entry.facts.Finalizers) > 0 && status == StatusAlreadyTerminating {
			o.results[index].Finalizers = copyStrings(entry.facts.Finalizers)
		}
	}
	switch problemOf(entry, entry.request.UID) {
	case "NOT_FOUND":
		set(StatusNotFound, CodeNotFound, "The object no longer exists.")
	case "ALREADY_TERMINATING":
		set(StatusAlreadyTerminating, "", "The object is already being deleted. KubePeep does not remove its finalizers.")
	case "REPLACED":
		set(StatusConflict, CodeConflict, "The object was replaced after it was selected, so nothing was deleted.")
	case "NOT_DELETABLE":
		set(StatusNotDeletable, CodeNotDeletable, messages[CodeNotDeletable])
	case "NOT_IN_CATALOG":
		set(StatusNotDeletable, CodeNotDeletable, "This resource is not in the cached API catalog. Sync the catalog and try again.")
	}
}

func (o *bulkOperation) running() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.state == BulkRunning
}

func (o *bulkOperation) requestCancel() {
	o.mu.Lock()
	if o.state == BulkRunning {
		o.canceled = true
	}
	o.mu.Unlock()
	o.cancel()
}

func (o *bulkOperation) set(index int, update func(*BulkDeleteResult)) {
	o.mu.Lock()
	update(&o.results[index])
	o.mu.Unlock()
}

func (o *bulkOperation) pendingIndexes() []int {
	o.mu.Lock()
	defer o.mu.Unlock()
	indexes := make([]int, 0, len(o.results))
	for index, result := range o.results {
		if result.Status == StatusPending {
			indexes = append(indexes, index)
		}
	}
	return indexes
}

func (o *bulkOperation) snapshot() BulkDeleteOperationDTO {
	o.mu.Lock()
	defer o.mu.Unlock()
	dto := BulkDeleteOperationDTO{
		ID: o.id, State: o.state, Generation: o.binding.Generation, Level: o.level, Total: len(o.results),
		Results: make([]BulkDeleteResult, len(o.results)), StartedAt: o.started.Format(time.RFC3339),
	}
	copy(dto.Results, o.results)
	for index := range dto.Results {
		dto.Results[index].Finalizers = copyStrings(dto.Results[index].Finalizers)
		switch dto.Results[index].Status {
		case StatusAccepted, StatusDeleted, StatusTerminating, StatusRecreated:
			dto.Succeeded++
			dto.Done++
		case StatusAlreadyTerminating, StatusNotFound, StatusCanceled:
			dto.Skipped++
			dto.Done++
		case StatusConflict, StatusForbidden, StatusNotDeletable, StatusFailed:
			dto.Failed++
			dto.Done++
		}
	}
	if !o.finished.IsZero() {
		finished := o.finished.Format(time.RFC3339)
		dto.FinishedAt = &finished
	}
	return dto
}

func (r *bulkRegistry) get(binding namespaces.SelectionBinding, id string) *bulkOperation {
	r.mu.Lock()
	defer r.mu.Unlock()
	operation := r.operations[id]
	// An operation belongs to the selection it ran in. Another context or
	// generation never sees it.
	if operation == nil || operation.binding.ClusterProfileID != binding.ClusterProfileID || operation.binding.Context != binding.Context || operation.binding.Generation != binding.Generation {
		return nil
	}
	return operation
}

// purgeLocked drops finished operations past retention and keeps the registry bounded.
func (r *bulkRegistry) purgeLocked(now time.Time) {
	finished := make([]*bulkOperation, 0, len(r.operations))
	for id, operation := range r.operations {
		operation.mu.Lock()
		done := operation.state != BulkRunning
		old := done && now.Sub(operation.finished) > bulkOperationRetention
		operation.mu.Unlock()
		if old {
			delete(r.operations, id)
			if r.byIdentity[operation.identity] == operation {
				delete(r.byIdentity, operation.identity)
			}
			continue
		}
		if done {
			finished = append(finished, operation)
		}
	}
	if len(r.operations) < maximumBulkOperations {
		return
	}
	sort.Slice(finished, func(i, j int) bool { return finished[i].finished.Before(finished[j].finished) })
	for _, operation := range finished {
		if len(r.operations) < maximumBulkOperations {
			return
		}
		delete(r.operations, operation.id)
		if r.byIdentity[operation.identity] == operation {
			delete(r.byIdentity, operation.identity)
		}
	}
}

// cancelOtherGenerations stops operations that belong to an older selection.
func (r *bulkRegistry) cancelOtherGenerations(current string) {
	r.mu.Lock()
	operations := make([]*bulkOperation, 0, len(r.operations))
	for _, operation := range r.operations {
		if operation.binding.Generation != current {
			operations = append(operations, operation)
		}
	}
	r.mu.Unlock()
	for _, operation := range operations {
		operation.requestCancel()
	}
}

func (r *bulkRegistry) cancelAll() {
	r.mu.Lock()
	operations := make([]*bulkOperation, 0, len(r.operations))
	for _, operation := range r.operations {
		operations = append(operations, operation)
	}
	r.mu.Unlock()
	for _, operation := range operations {
		operation.requestCancel()
	}
}

// ---- execution -------------------------------------------------------------

func (s *Service) runBulkDelete(operation *bulkOperation, adapter DeleteFactsAdapter, binding namespaces.SelectionBinding) {
	defer operation.cancel()
	started := s.clock.Now().UTC()
	jobs := make(chan int)
	var workers sync.WaitGroup
	for range DefaultBulkDeleteConcurrency {
		workers.Go(func() {
			for index := range jobs {
				s.deleteOne(operation, adapter, binding, index)
			}
		})
	}
dispatch:
	for _, index := range operation.pendingIndexes() {
		select {
		case jobs <- index:
		case <-operation.ctx.Done():
			break dispatch
		}
	}
	close(jobs)
	workers.Wait()
	s.cancelRemaining(operation)
	s.verifyAccepted(operation, adapter, binding)
	s.invalidateCatalogAfterDelete(operation, binding)
	operation.mu.Lock()
	operation.finished = s.clock.Now().UTC()
	operation.state = BulkCompleted
	if operation.canceled {
		operation.state = BulkCanceled
	}
	operation.mu.Unlock()
	recordAudit(context.Background(), s.audit, s.clock, started, "bulk_delete", MutationTarget{Kind: "Bulk"}, nil)
}

func (s *Service) cancelRemaining(operation *bulkOperation) {
	code := ErrorCode("")
	message := "The operation was canceled before this object was reached."
	if s.generations.CurrentGeneration() != operation.binding.Generation {
		code, message = CodeGenerationChanged, "The selection changed before this object was reached."
	}
	for _, index := range operation.pendingIndexes() {
		operation.set(index, func(result *BulkDeleteResult) {
			result.Status, result.Code, result.Message = StatusCanceled, code, message
		})
	}
}

func (s *Service) deleteOne(operation *bulkOperation, adapter DeleteFactsAdapter, binding namespaces.SelectionBinding, index int) {
	entry := operation.entries[index]
	if operation.ctx.Err() != nil || s.requireCurrent(binding.Generation) != nil {
		return // left pending; cancelRemaining reports why.
	}
	operation.set(index, func(result *BulkDeleteResult) { result.Status = StatusDeleting })
	target := MutationTarget{ClusterProfileID: binding.ClusterProfileID, Context: binding.Context, Generation: binding.Generation, Namespace: entry.request.Namespace, Kind: entry.resource.Kind, Name: entry.request.Name}
	key := authorization.Key{Generation: binding.Generation, Namespace: entry.request.Namespace, APIGroup: entry.resource.Group, Resource: entry.resource.Resource, Verb: "delete", ResourceName: entry.request.Name}
	started := s.clock.Now().UTC()
	err := s.guarded(operation.ctx, binding.Generation, key, authorization.OperationMutation, func(operationContext context.Context) error {
		return adapter.DeleteObject(operationContext, DeleteObjectCommand{Target: target, Resource: entry.resource, ExpectedUID: entry.request.UID})
	})
	recordAudit(operation.ctx, s.audit, s.clock, started, "bulk_delete_item", target, err)
	operation.set(index, func(result *BulkDeleteResult) {
		if err == nil {
			result.Status = StatusAccepted
			result.Message = "The API server accepted the delete."
			return
		}
		code := ErrorCodeOf(err)
		result.Code, result.Message = code, publicMessage(err)
		switch code {
		case CodeNotFound:
			result.Status, result.Message = StatusNotFound, "The object no longer exists."
		case CodeConflict:
			result.Status, result.Message = StatusConflict, "The object changed or was replaced before it was deleted, so nothing was deleted."
		case CodeForbidden:
			result.Status = StatusForbidden
		case CodeGenerationChanged, CodeClientCanceled, CodeServerShutdown:
			result.Status, result.Message = StatusCanceled, "The selection changed or the operation was canceled."
		default:
			result.Status = StatusFailed
		}
	})
}

func publicMessage(err error) string {
	var actionError *Error
	if errors.As(err, &actionError) && actionError != nil {
		return actionError.Message
	}
	return messages[CodeInternal]
}

// verifyAccepted reads the accepted objects once more and reports what really
// happened: gone, still terminating (with the finalizers holding it), or
// already recreated by a controller.
func (s *Service) verifyAccepted(operation *bulkOperation, adapter DeleteFactsAdapter, binding namespaces.SelectionBinding) {
	accepted := []int{}
	operation.mu.Lock()
	for index, result := range operation.results {
		if result.Status == StatusAccepted {
			accepted = append(accepted, index)
		}
	}
	operation.mu.Unlock()
	if len(accepted) == 0 || operation.ctx.Err() != nil {
		return
	}
	select {
	case <-time.After(s.verifyDelay):
	case <-operation.ctx.Done():
		return
	}
	refs := make([]FactsRef, 0, len(accepted))
	for _, index := range accepted {
		refs = append(refs, factsRef(operation.entries[index].resolvedItem))
	}
	target := MutationTarget{ClusterProfileID: binding.ClusterProfileID, Context: binding.Context, Generation: binding.Generation}
	verifyContext, cancel := context.WithTimeout(operation.ctx, s.operationLimit)
	defer cancel()
	facts, err := adapter.ReadFacts(verifyContext, target, refs)
	if err != nil {
		return // Keep "accepted": the delete was accepted, only the follow-up read failed.
	}
	for _, index := range accepted {
		entry := operation.entries[index]
		found, known := facts[factsRef(entry.resolvedItem).Key()], false
		known = found.Known
		operation.set(index, func(result *BulkDeleteResult) {
			switch {
			case !known:
			case !found.Exists:
				result.Status, result.Message = StatusDeleted, "The object was deleted."
			case found.UID != entry.request.UID:
				result.Status, result.Message = StatusRecreated, "The object was deleted and a controller already created a replacement."
			case found.Terminating:
				result.Status, result.Message = StatusTerminating, "The object is being deleted."
				if len(found.Finalizers) > 0 {
					result.Finalizers = copyStrings(found.Finalizers)
					result.Message = "The object is waiting for finalizers to finish. KubePeep does not remove finalizers."
				}
			}
		})
	}
}

// invalidateCatalogAfterDelete refreshes the API catalog when the served APIs
// may have changed.
func (s *Service) invalidateCatalogAfterDelete(operation *bulkOperation, binding namespaces.SelectionBinding) {
	catalog := s.catalog()
	if catalog == nil {
		return
	}
	operation.mu.Lock()
	changed := false
	for index, result := range operation.results {
		resource := operation.entries[index].resource
		if resource.Group == "apiextensions.k8s.io" && resource.Resource == "customresourcedefinitions" && (result.Status == StatusAccepted || result.Status == StatusDeleted || result.Status == StatusTerminating) {
			changed = true
		}
	}
	operation.mu.Unlock()
	if changed {
		catalog.InvalidateAfterDelete(binding)
	}
}

// requireSingleDeleteConfirmation applies the same policy to the delete of one
// object as to a bulk delete, so reinforced kinds cannot be deleted one by one
// with a weaker confirmation. When the object cannot be classified, which
// includes an adapter that cannot read it, the reinforced level is required.
func (s *Service) requireSingleDeleteConfirmation(ctx context.Context, binding namespaces.SelectionBinding, route RouteTarget, confirmed bool, confirmation DeleteConfirmation) error {
	level := RiskReinforced
	if adapter, ok := s.adapter.(DeleteFactsAdapter); ok {
		resource, problem, err := s.resolveDeleteResource(binding, route.Kind)
		if err != nil {
			return err
		}
		if problem == "" {
			var entries []evaluatedItem
			readErr := s.guardedRead(ctx, binding, func(operationContext context.Context) (evalErr error) {
				entries, evalErr = s.evaluate(operationContext, binding, adapter, []resolvedItem{{request: BulkDeleteItemRequest{Collection: route.Kind, Namespace: route.Namespace, Name: route.Name}, resource: resource}}, false)
				return evalErr
			})
			if readErr == nil && len(entries) == 1 {
				level = entries[0].assessment.Level
			} else if ErrorCodeOf(readErr) == CodeGenerationChanged {
				return readErr
			}
		}
	}
	return requireDeleteConfirmation(level, confirmed, confirmation.Acknowledged, confirmation.TypedConfirmation)
}
