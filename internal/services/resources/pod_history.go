package resources

import (
	"context"
	"time"

	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
)

const (
	PodHistoryRestart = 1 << iota
	PodHistoryCoreEvent
	PodHistoryEventsV1
)

const PodHistoryRetention = 30 * 24 * time.Hour

// PodHistoryEntry holds allowlisted facts about a restart or a retained Event.
// Event messages are redacted. Termination messages and container specs are excluded.
type PodHistoryEntry struct {
	ID         string    `json:"id"`
	PodUID     string    `json:"podUid"`
	PodName    string    `json:"podName"`
	Kind       string    `json:"kind"`
	OccurredAt time.Time `json:"occurredAt"`
	ObservedAt time.Time `json:"observedAt"`
	Container  string    `json:"container,omitempty"`
	Reason     string    `json:"reason,omitempty"`
	Message    string    `json:"message,omitempty"`
	EventType  string    `json:"eventType,omitempty"`
	Count      int64     `json:"count"`
	ExitCode   *int32    `json:"exitCode,omitempty"`
	Sources    int       `json:"-"`
	ObjectKind string    `json:"objectKind,omitempty"`
	EpisodeKey string    `json:"-"`
}

type PodHistorySubject struct {
	Namespace      string
	UID            string
	Name           string
	Kind           string
	ReplicaSetName string
	ReplicaSetUID  string
	DeploymentUID  string
	Revision       int64
	Lifecycle      PodHistoryLifecycle
}

type PodHistoryLifecycle string

const (
	PodHistoryLive        PodHistoryLifecycle = "live"
	PodHistoryTerminating PodHistoryLifecycle = "terminating"
	PodHistoryDeleted     PodHistoryLifecycle = "deleted"
)

type PodHistoryObservation struct {
	Subject    PodHistorySubject
	Entries    []PodHistoryEntry
	ObservedAt time.Time
}

type PodHistoryPage struct {
	Items []PodHistoryEntry `json:"items"`
	Next  string            `json:"next,omitempty"`
}

type PodHistoryQuery struct {
	Namespace      string
	UID            string
	Deployment     bool
	IncludeRelated bool
	Sources        int
	Cursor         string
}

// PodHistorySnapshot comes from a complete scoped watch snapshot or LIST.
// The start time protects objects observed while the snapshot was streaming.
type PodHistorySnapshot struct {
	Kind        string
	Namespaces  []string
	ClusterWide bool
	UIDs        []string
	StartedAt   time.Time
	ObservedAt  time.Time
}

type PodHistoryRepository interface {
	RecordPodHistory(context.Context, namespaces.SelectionBinding, PodHistorySubject, []PodHistoryEntry, time.Time) error
	RecordPodHistoryBatch(context.Context, namespaces.SelectionBinding, []PodHistoryObservation, time.Time) error
	LinkPodHistoryReplicaSet(context.Context, namespaces.SelectionBinding, string, string, string, ...int64) error
	ListPodHistory(context.Context, namespaces.SelectionBinding, string, string, bool, int, time.Time) ([]PodHistoryEntry, error)
	ReadPodHistoryPage(context.Context, namespaces.SelectionBinding, PodHistoryQuery, time.Time) (PodHistoryPage, error)
	ReconcilePodHistory(context.Context, namespaces.SelectionBinding, PodHistorySnapshot) error
	RecyclePodHistory(context.Context, time.Time) error
}
