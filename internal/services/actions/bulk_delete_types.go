package actions

import (
	"context"
	"time"

	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
)

const (
	// MaximumBulkDeleteItems bounds one request. Larger selections are split by
	// the caller; the bound keeps one operation's memory and API cost finite.
	MaximumBulkDeleteItems = 500
	// DefaultBulkDeleteConcurrency is how many deletes run at once. It is
	// deliberately small: each delete also costs a fresh authorization review.
	DefaultBulkDeleteConcurrency = 4

	maximumBulkOperations        = 16
	maximumRunningBulkOperations = 2
	bulkOperationRetention       = 30 * time.Minute
	bulkVerifyDelay              = 400 * time.Millisecond
)

// Action and consequence codes of the generic bulk delete.
const (
	ActionBulkDelete      Action          = "bulkDelete"
	ConsequenceBulkDelete ConsequenceCode = "DELETE_RESOURCES"
)

// BulkDeleteTarget must match the active selection.
type BulkDeleteTarget struct {
	ClusterProfileID int64  `json:"clusterProfileId"`
	Context          string `json:"context"`
}

// BulkDeleteItemRequest names one object. Collection is either a registered
// collection ("pods", "deployments") or a discovered resource
// ("dynamic:group:version:resource:n|c"), the same identifiers the list API uses.
type BulkDeleteItemRequest struct {
	Collection string `json:"collection"`
	Namespace  string `json:"namespace,omitempty"`
	Name       string `json:"name"`
	// UID is the identity the user selected. Required to delete; it is sent as
	// a precondition so an object recreated under the same name is never deleted.
	UID string `json:"uid,omitempty"`
}

type BulkDeletePreviewRequest struct {
	ExpectedGeneration string                  `json:"expectedGeneration"`
	Target             BulkDeleteTarget        `json:"target"`
	Items              []BulkDeleteItemRequest `json:"items"`
}

// BulkDeleteRequest starts a bulk delete. The server recomputes the risk level
// and refuses the request unless the confirmation matches it, so the
// protection does not depend on the interface.
type BulkDeleteRequest struct {
	ExpectedGeneration string `json:"expectedGeneration"`
	Action             Action `json:"action"`
	// Confirmed is the explicit confirmation for every delete.
	Confirmed bool `json:"confirmed"`
	// Acknowledged is the "I understand the consequences" checkbox (reinforced).
	Acknowledged bool `json:"acknowledged"`
	// TypedConfirmation must equal DELETE exactly for a reinforced delete.
	TypedConfirmation string                  `json:"typedConfirmation"`
	Target            BulkDeleteTarget        `json:"target"`
	Items             []BulkDeleteItemRequest `json:"items"`
}

// DeleteConfirmation is the confirmation of a single-object delete. The two
// extra fields are required only when the server classifies the object as
// reinforced; they are optional on the wire so a standard delete is unchanged.
type DeleteConfirmation struct {
	Acknowledged      bool   `json:"acknowledged,omitempty"`
	TypedConfirmation string `json:"typedConfirmation,omitempty"`
}

// BulkDeletePermission is the cached authorization hint of a preview row.
type BulkDeletePermission string

const (
	PermissionAllowed BulkDeletePermission = "allowed"
	PermissionDenied  BulkDeletePermission = "denied"
	PermissionUnknown BulkDeletePermission = "unknown"
)

// BulkDeletePreviewItem is what the policy found for one selected object.
type BulkDeletePreviewItem struct {
	Collection string          `json:"collection"`
	Kind       string          `json:"kind"`
	Namespace  string          `json:"namespace,omitempty"`
	Name       string          `json:"name"`
	UID        string          `json:"uid,omitempty"`
	Risk       DeleteRiskLevel `json:"risk"`
	RiskReason RiskReason      `json:"riskReason"`
	// Problem is set when the object cannot be deleted now: NOT_FOUND,
	// NOT_DELETABLE, ALREADY_TERMINATING or NOT_IN_CATALOG.
	Problem     string               `json:"problem,omitempty"`
	Terminating bool                 `json:"terminating"`
	Finalizers  []string             `json:"finalizers"`
	Permission  BulkDeletePermission `json:"permission"`
}

// BulkDeleteWarning is a deduplicated cascade or dependency warning.
type BulkDeleteWarning struct {
	Code    string   `json:"code"`
	Message string   `json:"message"`
	Kinds   []string `json:"kinds"`
}

// BulkDeletePreviewDTO is the dry run: nothing has been changed.
type BulkDeletePreviewDTO struct {
	Generation string `json:"generation"`
	Context    string `json:"context"`
	Cluster    string `json:"cluster"`
	// Level is the confirmation the delete will require; the highest level of
	// any selected object.
	Level       DeleteRiskLevel         `json:"level"`
	ConfirmWord string                  `json:"confirmWord,omitempty"`
	Namespaces  []string                `json:"namespaces"`
	Kinds       []string                `json:"kinds"`
	Items       []BulkDeletePreviewItem `json:"items"`
	Warnings    []BulkDeleteWarning     `json:"warnings"`
}

type BulkDeleteState string

const (
	BulkRunning   BulkDeleteState = "running"
	BulkCompleted BulkDeleteState = "completed"
	BulkCanceled  BulkDeleteState = "canceled"
)

// BulkDeleteStatus is the outcome of one object.
type BulkDeleteStatus string

const (
	StatusPending            BulkDeleteStatus = "pending"
	StatusDeleting           BulkDeleteStatus = "deleting"
	StatusAccepted           BulkDeleteStatus = "accepted"
	StatusDeleted            BulkDeleteStatus = "deleted"
	StatusTerminating        BulkDeleteStatus = "terminating"
	StatusRecreated          BulkDeleteStatus = "recreated"
	StatusAlreadyTerminating BulkDeleteStatus = "already_terminating"
	StatusNotFound           BulkDeleteStatus = "not_found"
	StatusConflict           BulkDeleteStatus = "conflict"
	StatusForbidden          BulkDeleteStatus = "forbidden"
	StatusNotDeletable       BulkDeleteStatus = "not_deletable"
	StatusFailed             BulkDeleteStatus = "failed"
	StatusCanceled           BulkDeleteStatus = "canceled"
)

// BulkDeleteResult is the per-object feedback.
type BulkDeleteResult struct {
	Collection string           `json:"collection"`
	Kind       string           `json:"kind"`
	Namespace  string           `json:"namespace,omitempty"`
	Name       string           `json:"name"`
	Status     BulkDeleteStatus `json:"status"`
	Code       ErrorCode        `json:"code,omitempty"`
	Message    string           `json:"message,omitempty"`
	// Finalizers that still hold a terminating object. KubePeep never removes
	// them: they belong to the controller that owns the cleanup.
	Finalizers []string `json:"finalizers,omitempty"`
}

// BulkDeleteOperationDTO is a running or finished bulk delete.
type BulkDeleteOperationDTO struct {
	ID         string          `json:"id"`
	State      BulkDeleteState `json:"state"`
	Generation string          `json:"generation"`
	Level      DeleteRiskLevel `json:"level"`
	Total      int             `json:"total"`
	// Done counts objects that reached a final status.
	Done int `json:"done"`
	// Succeeded, Failed and Skipped partition Done.
	Succeeded  int                `json:"succeeded"`
	Failed     int                `json:"failed"`
	Skipped    int                `json:"skipped"`
	Results    []BulkDeleteResult `json:"results"`
	StartedAt  string             `json:"startedAt"`
	FinishedAt *string            `json:"finishedAt"`
	// Replayed is true when an identical operation was already running and is
	// returned instead of starting a second one.
	Replayed bool `json:"replayed,omitempty"`
}

// BulkDeleteService is the generic, policy-enforcing delete.
type BulkDeleteService interface {
	PreviewBulkDelete(context.Context, namespaces.SelectionBinding, namespaces.ScopeResolution, BulkDeletePreviewRequest) (BulkDeletePreviewDTO, error)
	StartBulkDelete(context.Context, namespaces.SelectionBinding, namespaces.ScopeResolution, BulkDeleteRequest) (BulkDeleteOperationDTO, error)
	GetBulkDelete(namespaces.SelectionBinding, string) (BulkDeleteOperationDTO, error)
	CancelBulkDelete(namespaces.SelectionBinding, string) (BulkDeleteOperationDTO, error)
}

// DeleteResource identifies the API resource of a delete target.
type DeleteResource struct {
	Collection string
	Group      string
	Version    string
	Resource   string
	Kind       string
	Namespaced bool
}

// FactsRef names one object whose metadata is read.
type FactsRef struct {
	Group      string
	Version    string
	Resource   string
	Namespaced bool
	Namespace  string
	Name       string
	// WantSelector asks for spec.selector presence (Services only).
	WantSelector bool
}

// FactsKey identifies an object independent of version.
type FactsKey struct {
	Group     string
	Resource  string
	Namespace string
	Name      string
}

func (ref FactsRef) Key() FactsKey {
	return FactsKey{Group: ref.Group, Resource: ref.Resource, Namespace: ref.Namespace, Name: ref.Name}
}

// DeleteObjectCommand deletes exactly one object, guarded by its UID.
type DeleteObjectCommand struct {
	Target      MutationTarget
	Resource    DeleteResource
	ExpectedUID string
}

// DeleteFactsAdapter reads object metadata and deletes one object. Reads are
// metadata-only: Secret data and object specs are never fetched.
type DeleteFactsAdapter interface {
	// ReadFacts returns facts for every ref. An object that does not exist has
	// Known=true, Exists=false; one the caller may not read has Known=false.
	ReadFacts(context.Context, MutationTarget, []FactsRef) (map[FactsKey]ObjectFacts, error)
	// DeleteObject sends one delete with a UID precondition and background
	// propagation. It never sets a grace period, never patches finalizers and
	// never uses DeleteCollection.
	DeleteObject(context.Context, DeleteObjectCommand) error
}

// DeleteCatalog answers questions about discovered resources from the cache.
type DeleteCatalog interface {
	// LookupDeletable resolves a discovered resource without a network call.
	LookupDeletable(binding namespaces.SelectionBinding, group, version, resource string, namespaced bool) (kind string, canDelete bool, found bool)
	// InvalidateAfterDelete tells the catalog that the served APIs may have
	// changed, for example after a CustomResourceDefinition was deleted.
	InvalidateAfterDelete(binding namespaces.SelectionBinding)
}
