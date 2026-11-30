package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	"github.com/fvmoraes/kubepeep/internal/services/resources"
)

const maxPodHistoryResults = 100

type PodHistoryRepository struct {
	db          *sql.DB
	store       *Store
	recycleMu   sync.Mutex
	backupReady bool
}

func NewPodHistoryRepository(store *Store) *PodHistoryRepository {
	return &PodHistoryRepository{db: store.SQLDB(), store: store}
}

func (repository *PodHistoryRepository) RecordPodHistory(ctx context.Context, binding namespaces.SelectionBinding, subject resources.PodHistorySubject, entries []resources.PodHistoryEntry, now time.Time) error {
	if len(entries) == 0 && subject.Lifecycle == "" && subject.Revision == 0 {
		return nil
	}
	return repository.RecordPodHistoryBatch(ctx, binding, []resources.PodHistoryObservation{{Subject: subject, Entries: entries}}, now)
}

func (repository *PodHistoryRepository) RecordPodHistoryBatch(ctx context.Context, binding namespaces.SelectionBinding, observations []resources.PodHistoryObservation, now time.Time) error {
	if len(observations) == 0 {
		return nil
	}
	tx, err := repository.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin pod history transaction: %w", err)
	}
	defer tx.Rollback()
	type ownerKey struct{ namespace, uid string }
	owners := make(map[ownerKey]time.Time)
	for _, observation := range observations {
		observedAt := observation.ObservedAt
		if observedAt.IsZero() {
			observedAt = now
		}
		if subject := observation.Subject; subject.DeploymentUID != "" {
			key := ownerKey{subject.Namespace, subject.DeploymentUID}
			if observedAt.After(owners[key]) {
				owners[key] = observedAt
			}
		}
		if err := recordPodHistorySubject(ctx, tx, binding, observation.Subject, observation.Entries, observedAt); err != nil {
			return err
		}
		if observation.Subject.Kind == "ReplicaSet" {
			if err := linkHistoryReplicaSet(ctx, tx, binding, observation.Subject.Namespace, observation.Subject.UID, observation.Subject.DeploymentUID, observation.Subject.Revision); err != nil {
				return err
			}
		}
	}
	for owner, observedAt := range owners {
		if err := trackHistoryDeployment(ctx, tx, binding, owner.namespace, owner.uid, observedAt); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit pod history: %w", err)
	}
	return nil
}

func recordPodHistorySubject(ctx context.Context, tx *sql.Tx, binding namespaces.SelectionBinding, subject resources.PodHistorySubject, entries []resources.PodHistoryEntry, now time.Time) error {
	key := []any{binding.ClusterProfileID, binding.Context, binding.Cluster, subject.Namespace, subject.UID}
	kind := subject.Kind
	if kind == "" {
		kind = "Pod"
	}
	var lastSeen, deletedAt int64
	if subject.Lifecycle != "" || kind == "Deployment" {
		lastSeen = now.UnixMilli()
	}
	if subject.Lifecycle == resources.PodHistoryDeleted {
		deletedAt = lastSeen
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO pod_history_subjects
		(cluster_profile_id, context_name, cluster_name, namespace, pod_uid, pod_name, replica_set_uid, deployment_uid,
		 object_kind, deployment_revision, lifecycle, last_seen_at, deleted_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (cluster_profile_id, context_name, cluster_name, namespace, pod_uid) DO UPDATE SET
			pod_name = COALESCE(NULLIF(pod_history_subjects.pod_name, ''), excluded.pod_name),
			replica_set_uid = COALESCE(NULLIF(pod_history_subjects.replica_set_uid, ''), excluded.replica_set_uid),
			deployment_uid = COALESCE(NULLIF(pod_history_subjects.deployment_uid, ''), excluded.deployment_uid),
			deployment_revision = CASE WHEN pod_history_subjects.object_kind = 'Pod' AND pod_history_subjects.deployment_revision > 0
				THEN pod_history_subjects.deployment_revision ELSE MAX(pod_history_subjects.deployment_revision, excluded.deployment_revision) END,
			lifecycle = CASE WHEN pod_history_subjects.lifecycle = 'deleted' THEN 'deleted'
				WHEN excluded.lifecycle = 'deleted' THEN 'deleted'
				WHEN pod_history_subjects.lifecycle = 'terminating' THEN 'terminating'
				WHEN excluded.lifecycle <> '' AND excluded.last_seen_at >= pod_history_subjects.last_seen_at THEN excluded.lifecycle
				ELSE pod_history_subjects.lifecycle END,
			last_seen_at = MAX(pod_history_subjects.last_seen_at, excluded.last_seen_at),
			deleted_at = COALESCE(NULLIF(pod_history_subjects.deleted_at, 0), excluded.deleted_at)
		WHERE (pod_history_subjects.pod_name = '' AND excluded.pod_name <> '')
			OR (pod_history_subjects.replica_set_uid = '' AND excluded.replica_set_uid <> '')
			OR (pod_history_subjects.deployment_uid = '' AND excluded.deployment_uid <> '')
			OR (excluded.deployment_revision > pod_history_subjects.deployment_revision
				AND (pod_history_subjects.object_kind <> 'Pod' OR pod_history_subjects.deployment_revision = 0))
			OR (pod_history_subjects.lifecycle <> 'deleted' AND (
				excluded.lifecycle = 'deleted' OR excluded.last_seen_at > pod_history_subjects.last_seen_at
				OR (excluded.lifecycle = 'terminating' AND pod_history_subjects.lifecycle = 'live'
					AND excluded.last_seen_at = pod_history_subjects.last_seen_at)))`,
		append(key, subject.Name, subject.ReplicaSetUID, subject.DeploymentUID, kind, subject.Revision, subject.Lifecycle, lastSeen, deletedAt)...); err != nil {
		return fmt.Errorf("record pod history subject: %w", err)
	}
	for _, entry := range entries {
		if _, err := tx.ExecContext(ctx, `INSERT INTO pod_history (
			cluster_profile_id, context_name, cluster_name, namespace, pod_uid, entry_id, sources,
			occurred_at, observed_at, container_name, reason, message, event_type, count, exit_code, first_occurred_at, episode_key
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (cluster_profile_id, context_name, cluster_name, namespace, pod_uid, entry_id) DO UPDATE SET
			sources = pod_history.sources | excluded.sources,
			count = MAX(pod_history.count, excluded.count),
			message = CASE WHEN excluded.message <> '' AND (pod_history.message = '' OR excluded.occurred_at >= pod_history.occurred_at) THEN excluded.message ELSE pod_history.message END,
			episode_key = COALESCE(NULLIF(pod_history.episode_key, ''), excluded.episode_key),
			occurred_at = CASE WHEN pod_history.sources = 1 THEN pod_history.occurred_at ELSE MAX(pod_history.occurred_at, excluded.occurred_at) END
		WHERE pod_history.sources | excluded.sources <> pod_history.sources
			OR excluded.count > pod_history.count OR pod_history.message = '' AND excluded.message <> ''
			OR (pod_history.sources <> 1 AND excluded.occurred_at > pod_history.occurred_at)
			OR (pod_history.episode_key = '' AND excluded.episode_key <> '')`,
			append(key, entry.ID, entry.Sources, entry.OccurredAt.UnixMilli(), entry.ObservedAt.UnixMilli(), entry.Container, entry.Reason,
				entry.Message, entry.EventType, entry.Count, entry.ExitCode, entry.OccurredAt.UnixMilli(), entry.EpisodeKey)...); err != nil {
			return fmt.Errorf("record pod history entry: %w", err)
		}
	}
	return nil
}

func (repository *PodHistoryRepository) LinkPodHistoryReplicaSet(ctx context.Context, binding namespaces.SelectionBinding, namespace, replicaSetUID, deploymentUID string, revision ...int64) error {
	tx, err := repository.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin pod owner link transaction: %w", err)
	}
	defer tx.Rollback()
	var number int64
	if len(revision) > 0 {
		number = revision[0]
	}
	if number > 0 {
		subject := resources.PodHistorySubject{Namespace: namespace, UID: replicaSetUID, Name: replicaSetUID,
			Kind: "ReplicaSet", DeploymentUID: deploymentUID, Revision: number}
		if err := recordPodHistorySubject(ctx, tx, binding, subject, nil, time.Time{}); err != nil {
			return err
		}
	}
	if err := linkHistoryReplicaSet(ctx, tx, binding, namespace, replicaSetUID, deploymentUID, number); err != nil {
		return err
	}
	if err := trackHistoryDeployment(ctx, tx, binding, namespace, deploymentUID, time.Now().UTC()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit pod owner link: %w", err)
	}
	return nil
}

func trackHistoryDeployment(ctx context.Context, tx *sql.Tx, binding namespaces.SelectionBinding, namespace, uid string, observedAt time.Time) error {
	if uid == "" {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO pod_history_subjects (
		cluster_profile_id, context_name, cluster_name, namespace, pod_uid, pod_name, object_kind, last_seen_at
	) VALUES (?, ?, ?, ?, ?, '', 'Deployment', ?) ON CONFLICT DO NOTHING`, binding.ClusterProfileID, binding.Context,
		binding.Cluster, namespace, uid, observedAt.UnixMilli()); err != nil {
		return fmt.Errorf("track deployment identity: %w", err)
	}
	return nil
}

func linkHistoryReplicaSet(ctx context.Context, tx *sql.Tx, binding namespaces.SelectionBinding, namespace, replicaSetUID, deploymentUID string, revision int64) error {
	if revision > 0 {
		// Kubernetes can reuse a ReplicaSet and assign a new number after a rollback.
		if _, err := tx.ExecContext(ctx, `INSERT INTO pod_history_deployment_revisions
			(cluster_profile_id, context_name, cluster_name, namespace, deployment_uid, deployment_revision)
			VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			binding.ClusterProfileID, binding.Context, binding.Cluster, namespace, deploymentUID, revision); err != nil {
			return fmt.Errorf("retain observed deployment revision: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE pod_history_subjects SET deployment_uid = ?,
		deployment_revision = CASE WHEN deployment_revision = 0 THEN ? ELSE deployment_revision END
		WHERE cluster_profile_id = ? AND context_name = ? AND cluster_name = ? AND namespace = ?
		AND replica_set_uid = ? AND (deployment_uid = '' OR (deployment_uid = ? AND deployment_revision = 0 AND ? > 0))`,
		deploymentUID, revision, binding.ClusterProfileID, binding.Context, binding.Cluster, namespace, replicaSetUID, deploymentUID, revision); err != nil {
		return fmt.Errorf("link pod history to deployment: %w", err)
	}
	return nil
}

func (repository *PodHistoryRepository) ListPodHistory(ctx context.Context, binding namespaces.SelectionBinding, namespace, uid string, deployment bool, sources int, now time.Time) ([]resources.PodHistoryEntry, error) {
	page, err := repository.ReadPodHistoryPage(ctx, binding, resources.PodHistoryQuery{
		Namespace: namespace, UID: uid, Deployment: deployment, IncludeRelated: deployment, Sources: sources,
	}, now)
	return page.Items, err
}

type podHistoryCursor struct {
	Scope   string `json:"scope"`
	Time    int64  `json:"time"`
	UID     string `json:"uid"`
	EntryID string `json:"entry"`
}

func (repository *PodHistoryRepository) ReadPodHistoryPage(ctx context.Context, binding namespaces.SelectionBinding, query resources.PodHistoryQuery, now time.Time) (resources.PodHistoryPage, error) {
	page := resources.PodHistoryPage{Items: []resources.PodHistoryEntry{}}
	// Bind the cursor to the selected object, capabilities and current app selection.
	key := fmt.Sprintf("%d\x00%s\x00%s\x00%s\x00%s\x00%s\x00%t\x00%t\x00%d", binding.ClusterProfileID, binding.Context,
		binding.Cluster, binding.Generation, query.Namespace, query.UID, query.Deployment, query.IncludeRelated, query.Sources)
	scope := fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
	var cursor podHistoryCursor
	if query.Cursor != "" {
		if len(query.Cursor) > 2048 {
			return page, &resources.DomainError{Code: resources.CodeValidationFailed, Message: "The history cursor is invalid."}
		}
		raw, err := base64.RawURLEncoding.DecodeString(query.Cursor)
		if err != nil || json.Unmarshal(raw, &cursor) != nil || cursor.Scope != scope || cursor.UID == "" || cursor.EntryID == "" {
			return page, &resources.DomainError{Code: resources.CodeValidationFailed, Message: "The history cursor is invalid."}
		}
	}
	rows, err := repository.db.QueryContext(ctx, `SELECT h.entry_id, s.pod_uid, s.pod_name, h.sources, h.occurred_at, h.observed_at,
		h.container_name, h.reason, h.message, h.event_type, h.count, h.exit_code, s.object_kind, h.first_occurred_at
		FROM pod_history_subjects AS s JOIN pod_history AS h
		USING (cluster_profile_id, context_name, cluster_name, namespace, pod_uid)
		WHERE s.cluster_profile_id = ? AND s.context_name = ? AND s.cluster_name = ? AND s.namespace = ?
			AND ((NOT ? AND s.object_kind = 'Pod' AND s.pod_uid = ?)
				OR (? AND s.object_kind = 'Deployment' AND s.pod_uid = ?)
				OR (? AND s.object_kind = 'Pod' AND s.deployment_uid = ?))
			AND h.sources & ? <> 0 AND (h.occurred_at >= ? OR h.episode_key <> '' OR (h.sources = 1 AND s.lifecycle <> ''))
			AND (NOT ? OR h.first_occurred_at < ? OR (h.first_occurred_at = ? AND (s.pod_uid, h.entry_id) > (?, ?)))
		ORDER BY h.first_occurred_at DESC, s.pod_uid, h.entry_id LIMIT ?`,
		binding.ClusterProfileID, binding.Context, binding.Cluster, query.Namespace, query.Deployment, query.UID, query.Deployment, query.UID,
		query.Deployment && query.IncludeRelated, query.UID, query.Sources, now.Add(-resources.PodHistoryRetention).UnixMilli(),
		query.Cursor != "", cursor.Time, cursor.Time, cursor.UID, cursor.EntryID, maxPodHistoryResults+1)
	if err != nil {
		return page, fmt.Errorf("query pod history: %w", err)
	}
	defer rows.Close()
	var last podHistoryCursor
	for rows.Next() {
		if len(page.Items) == maxPodHistoryResults {
			raw, err := json.Marshal(last)
			if err != nil {
				return resources.PodHistoryPage{}, fmt.Errorf("encode pod history cursor: %w", err)
			}
			page.Next = base64.RawURLEncoding.EncodeToString(raw)
			break
		}
		var entry resources.PodHistoryEntry
		var occurred, observed, first int64
		if err := rows.Scan(&entry.ID, &entry.PodUID, &entry.PodName, &entry.Sources, &occurred, &observed, &entry.Container,
			&entry.Reason, &entry.Message, &entry.EventType, &entry.Count, &entry.ExitCode, &entry.ObjectKind, &first); err != nil {
			return page, fmt.Errorf("read pod history entry: %w", err)
		}
		entry.OccurredAt = time.UnixMilli(occurred).UTC()
		entry.ObservedAt = time.UnixMilli(observed).UTC()
		entry.Kind = "event"
		if entry.Sources == resources.PodHistoryRestart {
			entry.Kind = "restart"
			if strings.HasPrefix(entry.ID, "status/") {
				entry.Kind = "status"
			}
		}
		page.Items = append(page.Items, entry)
		last = podHistoryCursor{Scope: scope, Time: first, UID: entry.PodUID, EntryID: entry.ID}
	}
	if err := rows.Err(); err != nil {
		return page, fmt.Errorf("read pod history: %w", err)
	}
	return page, nil
}
