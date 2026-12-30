package actions

import (
	"context"
	cryptorand "crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/fvmoraes/kubepeep/internal/services/authorization"
	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
)

type Service struct {
	authorizer  AuthorizationService
	generations GenerationReader
	adapter     KubernetesActions
	audit       AuditSink
	clock       Clock
	restarts    *idempotencyRegistry[ActionAcceptedDTO]
	rootCtx     context.Context

	mu             sync.Mutex
	nextOperation  uint64
	operations     map[uint64]generationOperation
	shutdown       bool
	operationLimit time.Duration

	// Generic bulk delete: the discovered-resource catalog, the registry of
	// running and recent operations, and the goroutines that run them.
	deleteCatalog DeleteCatalog
	bulkOnce      sync.Once
	bulkOps       *bulkRegistry
	bulkWG        sync.WaitGroup
	// verifyDelay is the pause before the accepted deletes are read back.
	verifyDelay time.Duration
}

type generationOperation struct {
	generation string
	cancel     context.CancelFunc
}

func NewActionService(rootCtx context.Context, authorizer AuthorizationService, generations GenerationReader, adapter KubernetesActions, audit AuditSink) (*Service, error) {
	return newActionService(rootCtx, authorizer, generations, adapter, audit, systemClock{}, DefaultActionTimeout, DefaultIdempotencyTTL)
}

func newActionService(rootCtx context.Context, authorizer AuthorizationService, generations GenerationReader, adapter KubernetesActions, audit AuditSink, clock Clock, operationLimit, idempotencyTTL time.Duration) (*Service, error) {
	if rootCtx == nil {
		return nil, errors.New("actions: root context is required")
	}
	if authorizer == nil || generations == nil || adapter == nil || audit == nil || clock == nil {
		return nil, errors.New("actions: authorizer, generation reader, adapter, audit sink, and clock are required")
	}
	if operationLimit <= 0 || idempotencyTTL <= 0 {
		return nil, errors.New("actions: operation and idempotency durations must be positive")
	}
	return &Service{
		authorizer:     authorizer,
		generations:    generations,
		adapter:        adapter,
		audit:          audit,
		clock:          clock,
		restarts:       newIdempotencyRegistry[ActionAcceptedDTO](clock, idempotencyTTL),
		rootCtx:        rootCtx,
		operations:     make(map[uint64]generationOperation),
		operationLimit: operationLimit,
		verifyDelay:    bulkVerifyDelay,
	}, nil
}

func validateContext(ctx context.Context) error {
	if ctx == nil {
		return validationError(FieldViolation{Field: "context", Rule: "required"})
	}
	if err := ctx.Err(); err != nil {
		return translateError(err)
	}
	return nil
}

func (s *Service) Restart(ctx context.Context, binding namespaces.SelectionBinding, route RouteTarget, idempotencyKey string, request RestartRequest) (ActionAcceptedDTO, bool, error) {
	if err := validateContext(ctx); err != nil {
		return ActionAcceptedDTO{}, false, err
	}
	if err := validateRestart(binding, route, request); err != nil {
		return ActionAcceptedDTO{}, false, err
	}
	if err := validateIdempotencyKey(idempotencyKey); err != nil {
		return ActionAcceptedDTO{}, false, err
	}
	if err := s.requireCurrent(binding.Generation); err != nil {
		return ActionAcceptedDTO{}, false, err
	}
	bodyHash, err := canonicalBodyHash(request)
	if err != nil {
		return ActionAcceptedDTO{}, false, err
	}
	identity := idempotencyIdentity{
		Method:           http.MethodPost,
		Path:             canonicalWorkloadPath(route, "restart"),
		ClusterProfileID: binding.ClusterProfileID,
		Generation:       binding.Generation,
		BodyHash:         bodyHash,
	}
	return s.restarts.Do(ctx, idempotencyKey, identity, func() (ActionAcceptedDTO, error) {
		return s.restartOnce(ctx, binding, route, request)
	})
}

func (s *Service) restartOnce(ctx context.Context, binding namespaces.SelectionBinding, route RouteTarget, request RestartRequest) (result ActionAcceptedDTO, returnedErr error) {
	target := mutationTarget(binding, request.Target)
	started := s.clock.Now().UTC()
	defer func() { recordAudit(ctx, s.audit, s.clock, started, "restart", target, returnedErr) }()
	capabilityID, ok := restartCapabilityID(route.Kind)
	if !ok {
		return result, validationError(FieldViolation{Field: "target.kind", Rule: "deployments_statefulsets_or_daemonsets"})
	}
	key, err := authorization.KeyForCapability(binding.Generation, target.Namespace, capabilityID, target.Name)
	if err != nil {
		return result, translateError(err)
	}
	var mutation MutationResult
	err = s.guarded(ctx, binding.Generation, key, authorization.OperationMutation, func(operationContext context.Context) error {
		var operationErr error
		command := RestartDeploymentCommand{
			Target:                  target,
			ExpectedResourceVersion: request.ExpectedResourceVersion,
			RestartedAt:             s.clock.Now().UTC(),
		}
		switch route.Kind {
		case "deployments":
			mutation, operationErr = s.adapter.RestartDeployment(operationContext, command)
		case "statefulsets":
			mutation, operationErr = s.adapter.RestartStatefulSet(operationContext, command)
		case "daemonsets":
			mutation, operationErr = s.adapter.RestartDaemonSet(operationContext, command)
		default:
			operationErr = validationError(FieldViolation{Field: "target.kind", Rule: "deployments_statefulsets_or_daemonsets"})
		}
		return operationErr
	})
	if err != nil {
		return result, err
	}
	if mutation.ResourceVersion == "" {
		return result, publicError(CodeInternal, http.StatusInternalServerError, false, nil)
	}
	resourceVersion := mutation.ResourceVersion
	return ActionAcceptedDTO{
		Accepted:        true,
		Action:          ActionRestart,
		Target:          request.Target,
		Generation:      binding.Generation,
		ResourceVersion: &resourceVersion,
	}, nil
}

func (s *Service) Scale(ctx context.Context, binding namespaces.SelectionBinding, route RouteTarget, request ScaleRequest) (result ScaleResultDTO, returnedErr error) {
	if err := validateContext(ctx); err != nil {
		return result, err
	}
	if err := validateScale(binding, route, request); err != nil {
		return result, err
	}
	if err := s.requireCurrent(binding.Generation); err != nil {
		return result, err
	}
	target := mutationTarget(binding, request.Target)
	started := s.clock.Now().UTC()
	defer func() { recordAudit(ctx, s.audit, s.clock, started, "scale", target, returnedErr) }()
	capabilityID := "deployments.scale"
	if route.Kind == "statefulsets" {
		capabilityID = "statefulsets.scale"
	}
	key, err := authorization.KeyForCapability(binding.Generation, target.Namespace, capabilityID, target.Name)
	if err != nil {
		return result, translateError(err)
	}
	var mutation MutationResult
	err = s.guarded(ctx, binding.Generation, key, authorization.OperationMutation, func(operationContext context.Context) error {
		var operationErr error
		commandTarget := target
		commandTarget.Kind = route.Kind
		mutation, operationErr = s.adapter.UpdateScale(operationContext, ScaleCommand{
			Target:                  commandTarget,
			Replicas:                int32(request.Replicas),
			ExpectedResourceVersion: request.ExpectedResourceVersion,
		})
		return operationErr
	})
	if err != nil {
		return result, err
	}
	if mutation.ResourceVersion == "" {
		return result, publicError(CodeInternal, http.StatusInternalServerError, false, nil)
	}
	resourceVersion := mutation.ResourceVersion
	return ScaleResultDTO{
		Accepted:        true,
		Action:          ActionScale,
		Target:          request.Target,
		Generation:      binding.Generation,
		ResourceVersion: &resourceVersion,
		Replicas:        int32(request.Replicas),
	}, nil
}

func (s *Service) DeletePod(ctx context.Context, binding namespaces.SelectionBinding, route RouteTarget, request PodDeleteRequest) (result ActionAcceptedDTO, returnedErr error) {
	if err := validateContext(ctx); err != nil {
		return result, err
	}
	if err := validateDeletePod(binding, route, request); err != nil {
		return result, err
	}
	if err := s.requireCurrent(binding.Generation); err != nil {
		return result, err
	}
	if err := s.requireSingleDeleteConfirmation(ctx, binding, RouteTarget{Kind: "pods", Namespace: route.Namespace, Name: route.Name}, request.Confirmed, request.DeleteConfirmation); err != nil {
		return result, err
	}
	target := mutationTarget(binding, request.Target)
	started := s.clock.Now().UTC()
	defer func() { recordAudit(ctx, s.audit, s.clock, started, "delete_pod", target, returnedErr) }()
	key, err := authorization.KeyForCapability(binding.Generation, target.Namespace, "pods.delete", target.Name)
	if err != nil {
		return result, translateError(err)
	}
	var mutation MutationResult
	err = s.guarded(ctx, binding.Generation, key, authorization.OperationMutation, func(operationContext context.Context) error {
		var operationErr error
		mutation, operationErr = s.adapter.DeletePod(operationContext, DeletePodCommand{
			Target:                  target,
			ExpectedUID:             request.ExpectedUID,
			ExpectedResourceVersion: request.ExpectedResourceVersion,
		})
		return operationErr
	})
	if err != nil {
		return result, err
	}
	var resourceVersion *string
	if mutation.ResourceVersion != "" {
		value := mutation.ResourceVersion
		resourceVersion = &value
	}
	return ActionAcceptedDTO{
		Accepted:        true,
		Action:          ActionDeletePod,
		Target:          request.Target,
		Generation:      binding.Generation,
		ResourceVersion: resourceVersion,
	}, nil
}

// restartCapabilityID resolves the allowlisted mutation capability for a
// canonical workload route kind.
func restartCapabilityID(routeKind string) (string, bool) {
	switch routeKind {
	case "deployments":
		return "deployments.restart", true
	case "statefulsets":
		return "statefulsets.restart", true
	case "daemonsets":
		return "daemonsets.restart", true
	default:
		return "", false
	}
}

func deleteCapabilityID(routeKind string) (string, bool) {
	specification, ok := deletableWorkloadKinds[routeKind]
	if !ok {
		return "", false
	}
	capabilityID := ""
	switch specification {
	case "Deployment":
		capabilityID = "deployments.delete"
	case "StatefulSet":
		capabilityID = "statefulsets.delete"
	case "DaemonSet":
		capabilityID = "daemonsets.delete"
	case "Job":
		capabilityID = "jobs.delete"
	case "CronJob":
		capabilityID = "cronjobs.delete"
	case "ReplicaSet":
		capabilityID = "replicasets.delete"
	}
	if capabilityID == "" {
		return "", false
	}
	return capabilityID, true
}

func (s *Service) DeleteWorkload(ctx context.Context, binding namespaces.SelectionBinding, route RouteTarget, request WorkloadDeleteRequest) (result ActionAcceptedDTO, returnedErr error) {
	if err := validateContext(ctx); err != nil {
		return result, err
	}
	if err := validateDeleteWorkload(binding, route, request); err != nil {
		return result, err
	}
	if err := s.requireCurrent(binding.Generation); err != nil {
		return result, err
	}
	if err := s.requireSingleDeleteConfirmation(ctx, binding, route, request.Confirmed, request.DeleteConfirmation); err != nil {
		return result, err
	}
	target := mutationTarget(binding, request.Target)
	started := s.clock.Now().UTC()
	defer func() { recordAudit(ctx, s.audit, s.clock, started, "delete_workload", target, returnedErr) }()
	capabilityID, ok := deleteCapabilityID(route.Kind)
	if !ok {
		return result, validationError(FieldViolation{Field: "path.kind", Rule: "deletable_workload"})
	}
	key, err := authorization.KeyForCapability(binding.Generation, target.Namespace, capabilityID, target.Name)
	if err != nil {
		return result, translateError(err)
	}
	var mutation MutationResult
	err = s.guarded(ctx, binding.Generation, key, authorization.OperationMutation, func(operationContext context.Context) error {
		var operationErr error
		mutation, operationErr = s.adapter.DeleteWorkload(operationContext, DeleteWorkloadCommand{
			Target:                  target,
			ExpectedUID:             request.ExpectedUID,
			ExpectedResourceVersion: request.ExpectedResourceVersion,
		})
		return operationErr
	})
	if err != nil {
		return result, err
	}
	var resourceVersion *string
	if mutation.ResourceVersion != "" {
		value := mutation.ResourceVersion
		resourceVersion = &value
	}
	return ActionAcceptedDTO{
		Accepted:        true,
		Action:          ActionDeleteWorkload,
		Target:          request.Target,
		Generation:      binding.Generation,
		ResourceVersion: resourceVersion,
	}, nil
}

func (s *Service) UpdateCronJobSuspend(ctx context.Context, binding namespaces.SelectionBinding, route RouteTarget, request CronJobSuspendRequest) (result ActionAcceptedDTO, returnedErr error) {
	if err := validateContext(ctx); err != nil {
		return result, err
	}
	if err := validateCronJobSuspend(binding, route, request); err != nil {
		return result, err
	}
	if err := s.requireCurrent(binding.Generation); err != nil {
		return result, err
	}
	target := mutationTarget(binding, request.Target)
	operation := "suspend_cronjob"
	if !request.Suspend {
		operation = "resume_cronjob"
	}
	started := s.clock.Now().UTC()
	defer func() { recordAudit(ctx, s.audit, s.clock, started, operation, target, returnedErr) }()
	key, err := authorization.KeyForCapability(binding.Generation, target.Namespace, "cronjobs.suspend", target.Name)
	if err != nil {
		return result, translateError(err)
	}
	var mutation MutationResult
	err = s.guarded(ctx, binding.Generation, key, authorization.OperationMutation, func(operationContext context.Context) error {
		var operationErr error
		mutation, operationErr = s.adapter.UpdateCronJobSuspend(operationContext, UpdateCronJobSuspendCommand{
			Target:                  target,
			Suspend:                 request.Suspend,
			ExpectedResourceVersion: request.ExpectedResourceVersion,
		})
		return operationErr
	})
	if err != nil {
		return result, err
	}
	if mutation.ResourceVersion == "" {
		return result, publicError(CodeInternal, http.StatusInternalServerError, false, nil)
	}
	resourceVersion := mutation.ResourceVersion
	return ActionAcceptedDTO{
		Accepted:        true,
		Action:          ActionUpdateCronJobSuspend,
		Target:          request.Target,
		Generation:      binding.Generation,
		ResourceVersion: &resourceVersion,
	}, nil
}

func (s *Service) TriggerCronJob(ctx context.Context, binding namespaces.SelectionBinding, route RouteTarget, request CronJobTriggerRequest) (result ActionAcceptedDTO, returnedErr error) {
	if err := validateContext(ctx); err != nil {
		return result, err
	}
	if err := validateCronJobTrigger(binding, route, request); err != nil {
		return result, err
	}
	if err := s.requireCurrent(binding.Generation); err != nil {
		return result, err
	}
	target := mutationTarget(binding, request.Target)
	started := s.clock.Now().UTC()
	defer func() { recordAudit(ctx, s.audit, s.clock, started, "trigger_cronjob", target, returnedErr) }()
	// cronjobs.runnow authorizes creating Jobs in the namespace; the resource
	// name stays empty because the created Job receives a generated name.
	key, err := authorization.KeyForCapability(binding.Generation, target.Namespace, "cronjobs.runnow", "")
	if err != nil {
		return result, translateError(err)
	}
	jobName := target.Name + "-manual-" + randomSuffix()
	var trigger TriggerCronJobResult
	err = s.guarded(ctx, binding.Generation, key, authorization.OperationMutation, func(operationContext context.Context) error {
		var operationErr error
		trigger, operationErr = s.adapter.TriggerCronJob(operationContext, TriggerCronJobCommand{
			Target:  target,
			JobName: jobName,
		})
		return operationErr
	})
	if err != nil {
		return result, err
	}
	if trigger.JobName == "" || trigger.ResourceVersion == "" {
		return result, publicError(CodeInternal, http.StatusInternalServerError, false, nil)
	}
	return ActionAcceptedDTO{
		Accepted:        true,
		Action:          ActionTriggerCronJob,
		Target:          request.Target,
		Generation:      binding.Generation,
		ResourceVersion: &trigger.ResourceVersion,
	}, nil
}

// randomSuffix produces five lowercase base-32 characters for generated Job
// names; Job names must remain valid DNS subdomains.
func randomSuffix() string {
	buffer := make([]byte, 5)
	if _, err := cryptorand.Read(buffer); err != nil {
		return "00000"
	}
	const alphabet = "abcdefghijklmnopqrstuvwxyz012345"
	for index, value := range buffer {
		buffer[index] = alphabet[int(value)%len(alphabet)]
	}
	return string(buffer)
}

func (s *Service) guarded(ctx context.Context, generation string, key authorization.Key, kind authorization.OperationKind, operation func(context.Context) error) error {
	var operationErr error
	guardResult, guardErr := s.authorizer.Guard(ctx, key, kind, func(context.Context) error {
		if err := ctx.Err(); err != nil {
			operationErr = err
			return err
		}
		operationContext, release, err := s.beginOperation(ctx, generation)
		if err != nil {
			operationErr = err
			return err
		}
		defer release()
		if err := s.requireCurrent(generation); err != nil {
			operationErr = err
			return err
		}
		operationErr = operation(operationContext)
		if currentErr := s.requireCurrent(generation); currentErr != nil {
			operationErr = currentErr
		}
		return operationErr
	})
	if guardErr != nil {
		if guardResult.Executed && operationErr != nil {
			return translateError(operationErr)
		}
		return translateError(guardErr)
	}
	if !guardResult.Executed {
		return publicError(CodeAuthorizationUnavailable, http.StatusServiceUnavailable, true, nil)
	}
	return nil
}

func (s *Service) beginOperation(ctx context.Context, generation string) (context.Context, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.shutdown {
		return nil, nil, publicError(CodeServerShutdown, http.StatusServiceUnavailable, true, nil)
	}
	s.nextOperation++
	id := s.nextOperation
	operationContext, cancel := context.WithTimeout(ctx, s.operationLimit)
	s.operations[id] = generationOperation{generation: generation, cancel: cancel}
	return operationContext, func() {
		cancel()
		s.mu.Lock()
		delete(s.operations, id)
		s.mu.Unlock()
	}, nil
}

func (s *Service) requireCurrent(generation string) error {
	if generation == "" || s.generations.CurrentGeneration() != generation {
		return publicError(CodeGenerationChanged, http.StatusConflict, false, nil)
	}
	return nil
}

// OnGeneration is called by the selection coordinator hook. It cancels all
// in-flight operations owned by an older generation.
func (s *Service) OnGeneration(current string) {
	s.mu.Lock()
	cancels := make([]context.CancelFunc, 0)
	for _, operation := range s.operations {
		if operation.generation != current {
			cancels = append(cancels, operation.cancel)
		}
	}
	s.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	// A bulk delete started in another selection must not keep deleting here.
	s.bulkRegistry().cancelOtherGenerations(current)
}

func (s *Service) Shutdown() {
	s.mu.Lock()
	if s.shutdown {
		s.mu.Unlock()
		return
	}
	s.shutdown = true
	cancels := make([]context.CancelFunc, 0, len(s.operations))
	for _, operation := range s.operations {
		cancels = append(cancels, operation.cancel)
	}
	s.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	s.bulkRegistry().cancelAll()
	// Runners stop promptly: every Kubernetes call they make is canceled.
	s.bulkWG.Wait()
}

func (s *Service) isShutdown() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shutdown
}

func (s *Service) String() string {
	return fmt.Sprintf("actions.Service(%d active)", s.activeOperations())
}

func (s *Service) activeOperations() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.operations)
}

var _ ActionService = (*Service)(nil)
var _ = errors.Is
