package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	"github.com/fvmoraes/kubepeep/internal/services/resources"
)

const (
	maxPodHistoryEventsPerContext = 4096
	podHistoryRecycleBatch        = 128
	deletedPodHistoryGrace        = 24 * time.Hour
)

// Revision ranking is based on observed ReplicaSet revisions and the owning
// Deployment UID. Missing revision data never makes a Pod eligible for removal.
const rankedHistoryRevisions = `
	SELECT *, DENSE_RANK() OVER (
		PARTITION BY cluster_profile_id, context_name, cluster_name, namespace, deployment_uid
		ORDER BY deployment_revision DESC
	) AS revision_rank
	FROM (
		SELECT cluster_profile_id, context_name, cluster_name, namespace, deployment_uid, deployment_revision
		FROM pod_history_subjects WHERE deployment_uid <> '' AND deployment_revision > 0
		UNION SELECT cluster_profile_id, context_name, cluster_name, namespace, deployment_uid, deployment_revision
		FROM pod_history_deployment_revisions
	)`

const retiredHistoryDeployments = `SELECT cluster_profile_id, context_name, cluster_name, namespace, pod_uid
	FROM pod_history_subjects WHERE object_kind = 'Deployment' AND lifecycle = 'deleted' AND deleted_at > 0 AND deleted_at <= ?`

const hasRetiredDeployment = `EXISTS (SELECT 1 FROM retired_deployments d
	WHERE d.cluster_profile_id = s.cluster_profile_id AND d.context_name = s.context_name AND d.cluster_name = s.cluster_name
		AND d.namespace = s.namespace AND d.pod_uid = s.deployment_uid)`

const expiredHistorySubject = `s.object_kind = 'Pod' AND s.lifecycle = 'deleted' AND s.deleted_at > 0 AND
	((r.revision_rank > 3 AND s.deleted_at <= ?) OR (s.deleted_at <= ? AND (
	 (s.deployment_uid = '' AND s.replica_set_uid = '' AND s.last_seen_at > 0) OR ` + hasRetiredDeployment + `)))`

const recyclableHistoryRevisions = `WITH retired_deployments AS (` + retiredHistoryDeployments + `), revisions AS (` + rankedHistoryRevisions + `)
	SELECT s.cluster_profile_id, s.context_name, s.cluster_name, s.namespace, s.deployment_uid, s.deployment_revision
	FROM pod_history_deployment_revisions AS s
	JOIN revisions AS r USING (cluster_profile_id, context_name, cluster_name, namespace, deployment_uid, deployment_revision)
	WHERE r.revision_rank > 3 OR ` + hasRetiredDeployment + `
	ORDER BY s.cluster_profile_id, s.context_name, s.cluster_name, s.namespace, s.deployment_uid, s.deployment_revision LIMIT ?`

const recyclableHistoryEntries = `WITH retired_deployments AS (` + retiredHistoryDeployments + `), revisions AS (` + rankedHistoryRevisions + `),
	episodes AS (
		SELECT *, ROW_NUMBER() OVER (
			PARTITION BY cluster_profile_id, context_name, cluster_name, namespace, pod_uid, container_name
			ORDER BY last_occurrence DESC, episode_key DESC
		) AS episode_rank
		FROM (
			SELECT cluster_profile_id, context_name, cluster_name, namespace, pod_uid, container_name, episode_key,
				MAX(first_occurred_at) AS last_occurrence
			FROM pod_history WHERE episode_key <> ''
			GROUP BY cluster_profile_id, context_name, cluster_name, namespace, pod_uid, container_name, episode_key
		)
	), raw_events AS (
		SELECT cluster_profile_id, context_name, cluster_name, namespace, pod_uid, entry_id,
			ROW_NUMBER() OVER (
				PARTITION BY cluster_profile_id, context_name, cluster_name
				ORDER BY occurred_at DESC, namespace, pod_uid, entry_id
			) AS event_rank
		FROM pod_history WHERE sources & 6 <> 0
	)
	SELECT h.cluster_profile_id, h.context_name, h.cluster_name, h.namespace, h.pod_uid, h.entry_id
	FROM pod_history h
	JOIN pod_history_subjects s USING (cluster_profile_id, context_name, cluster_name, namespace, pod_uid)
	LEFT JOIN revisions r USING (cluster_profile_id, context_name, cluster_name, namespace, deployment_uid, deployment_revision)
	LEFT JOIN episodes e USING (cluster_profile_id, context_name, cluster_name, namespace, pod_uid, container_name, episode_key)
	LEFT JOIN raw_events ev USING (cluster_profile_id, context_name, cluster_name, namespace, pod_uid, entry_id)
	WHERE (` + expiredHistorySubject + `)
		OR e.episode_rank > 2
		OR (ev.event_rank IS NOT NULL AND (h.occurred_at < ? OR ev.event_rank > ?))
	ORDER BY h.first_occurred_at, h.cluster_profile_id, h.context_name, h.cluster_name, h.namespace, h.pod_uid, h.entry_id
	LIMIT ?`

const recyclableHistorySubjects = `WITH retired_deployments AS (` + retiredHistoryDeployments + `), revisions AS (` + rankedHistoryRevisions + `)
	SELECT s.cluster_profile_id, s.context_name, s.cluster_name, s.namespace, s.pod_uid
	FROM pod_history_subjects s
	LEFT JOIN revisions r USING (cluster_profile_id, context_name, cluster_name, namespace, deployment_uid, deployment_revision)
	WHERE ((` + expiredHistorySubject + `) OR
		(s.object_kind = 'Pod' AND s.lifecycle = '' AND s.replica_set_uid = '' AND s.deployment_uid = '') OR
		(s.object_kind = 'Deployment' AND (s.lifecycle = '' OR EXISTS (
			SELECT 1 FROM retired_deployments d WHERE d.cluster_profile_id = s.cluster_profile_id AND d.context_name = s.context_name
				AND d.cluster_name = s.cluster_name AND d.namespace = s.namespace AND d.pod_uid = s.pod_uid
		)) AND NOT EXISTS (
			SELECT 1 FROM pod_history_subjects child
			WHERE child.cluster_profile_id = s.cluster_profile_id AND child.context_name = s.context_name AND child.cluster_name = s.cluster_name
				AND child.namespace = s.namespace AND child.deployment_uid = s.pod_uid
		) AND NOT EXISTS (
			SELECT 1 FROM pod_history_deployment_revisions rev
			WHERE rev.cluster_profile_id = s.cluster_profile_id AND rev.context_name = s.context_name AND rev.cluster_name = s.cluster_name
				AND rev.namespace = s.namespace AND rev.deployment_uid = s.pod_uid
		)) OR
		(s.object_kind = 'ReplicaSet' AND (r.revision_rank > 3 OR ` + hasRetiredDeployment + `) AND NOT EXISTS (
			SELECT 1 FROM pod_history_subjects pod
			WHERE pod.cluster_profile_id = s.cluster_profile_id AND pod.context_name = s.context_name
				AND pod.cluster_name = s.cluster_name AND pod.namespace = s.namespace AND pod.replica_set_uid = s.pod_uid
		))) AND NOT EXISTS (
		SELECT 1 FROM pod_history h WHERE h.cluster_profile_id = s.cluster_profile_id AND h.context_name = s.context_name
			AND h.cluster_name = s.cluster_name AND h.namespace = s.namespace AND h.pod_uid = s.pod_uid
	)
	ORDER BY s.deleted_at, s.cluster_profile_id, s.context_name, s.cluster_name, s.namespace, s.pod_uid LIMIT ?`

type PodHistoryRecyclePlan struct {
	Entries   int
	Subjects  int
	Revisions int
}

func (repository *PodHistoryRepository) ReconcilePodHistory(ctx context.Context, binding namespaces.SelectionBinding, snapshot resources.PodHistorySnapshot) error {
	if snapshot.StartedAt.IsZero() || snapshot.ObservedAt.Before(snapshot.StartedAt) || (!snapshot.ClusterWide && len(snapshot.Namespaces) == 0) {
		return nil
	}
	kind := snapshot.Kind
	if kind == "" {
		kind = "Pod"
	}
	if kind != "Pod" && kind != "Deployment" {
		return nil
	}
	namespacesJSON, err := json.Marshal(snapshot.Namespaces)
	if err != nil {
		return fmt.Errorf("encode pod snapshot namespaces: %w", err)
	}
	uidsJSON, err := json.Marshal(snapshot.UIDs)
	if err != nil {
		return fmt.Errorf("encode pod snapshot identities: %w", err)
	}
	const absent = `cluster_profile_id = ? AND context_name = ? AND cluster_name = ? AND object_kind = ?
		AND lifecycle <> 'deleted' AND last_seen_at < ?
		AND (? OR namespace IN (SELECT value FROM json_each(?)))
		AND NOT EXISTS (SELECT 1 FROM json_each(?) AS visible WHERE visible.value = pod_history_subjects.pod_uid)`
	arguments := []any{binding.ClusterProfileID, binding.Context, binding.Cluster, kind, snapshot.StartedAt.UnixMilli(), snapshot.ClusterWide,
		string(namespacesJSON), string(uidsJSON)}
	observed := snapshot.ObservedAt.UnixMilli()
	tx, err := repository.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin pod history reconciliation: %w", err)
	}
	defer tx.Rollback()
	if kind == "Pod" {
		// The snapshot establishes when absence was observed.
		if _, err := tx.ExecContext(ctx, `INSERT INTO pod_history (
		cluster_profile_id, context_name, cluster_name, namespace, pod_uid, entry_id, sources,
		occurred_at, observed_at, first_occurred_at, reason, count
	) SELECT cluster_profile_id, context_name, cluster_name, namespace, pod_uid, 'status/PodNoLongerPresent', 1,
		?, ?, ?, 'PodNoLongerPresent', 0 FROM pod_history_subjects WHERE `+absent+`
	ON CONFLICT DO NOTHING`, append([]any{observed, observed, observed}, arguments...)...); err != nil {
			return fmt.Errorf("record observations of absent pods: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE pod_history_subjects SET lifecycle = 'deleted', deleted_at = ? WHERE `+absent,
		append([]any{observed}, arguments...)...); err != nil {
		return fmt.Errorf("reconcile absent pod history subjects: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit pod history reconciliation: %w", err)
	}
	return nil
}

// PlanPodHistoryRecycling reports the next bounded batch without modifying its data.
func (repository *PodHistoryRepository) PlanPodHistoryRecycling(ctx context.Context, now time.Time) (PodHistoryRecyclePlan, error) {
	var plan PodHistoryRecyclePlan
	grace, since := now.Add(-deletedPodHistoryGrace).UnixMilli(), now.Add(-resources.PodHistoryRetention).UnixMilli()
	if err := repository.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+recyclableHistoryEntries+`)`,
		since, grace, since, since, maxPodHistoryEventsPerContext, podHistoryRecycleBatch).Scan(&plan.Entries); err != nil {
		return plan, fmt.Errorf("plan history entries for recycling: %w", err)
	}
	if err := repository.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+recyclableHistorySubjects+`)`,
		since, grace, since, podHistoryRecycleBatch).Scan(&plan.Subjects); err != nil {
		return plan, fmt.Errorf("plan history subjects for recycling: %w", err)
	}
	if err := repository.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+recyclableHistoryRevisions+`)`, since, podHistoryRecycleBatch).Scan(&plan.Revisions); err != nil {
		return plan, fmt.Errorf("plan history revisions for recycling: %w", err)
	}
	return plan, nil
}

// RecyclePodHistory runs off the observation path. The first eligible pass
// creates and verifies a recovery copy before later passes can delete any rows.
func (repository *PodHistoryRepository) RecyclePodHistory(ctx context.Context, now time.Time) error {
	repository.recycleMu.Lock()
	defer repository.recycleMu.Unlock()
	if !repository.backupReady {
		plan, err := repository.PlanPodHistoryRecycling(ctx, now)
		if err != nil || (plan.Entries == 0 && plan.Subjects == 0 && plan.Revisions == 0) {
			return err
		}
		backup := repository.store.Path() + ".pre-history-recycling.bak"
		_, err = os.Lstat(backup)
		if errors.Is(err, os.ErrNotExist) {
			err = repository.store.Backup(ctx, backup)
		} else if err == nil {
			err = Verify(ctx, backup)
		}
		if err != nil {
			return fmt.Errorf("verify backup before history recycling: %w", err)
		}
		repository.backupReady = true
		slog.Info("pod history recycling planned", "entries", plan.Entries, "subjects", plan.Subjects, "revisions", plan.Revisions)
		return nil
	}
	grace, since := now.Add(-deletedPodHistoryGrace).UnixMilli(), now.Add(-resources.PodHistoryRetention).UnixMilli()
	tx, err := repository.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin history recycling transaction: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM pod_history
		WHERE (cluster_profile_id, context_name, cluster_name, namespace, pod_uid, entry_id) IN (`+recyclableHistoryEntries+`)`,
		since, grace, since, since, maxPodHistoryEventsPerContext, podHistoryRecycleBatch); err != nil {
		return fmt.Errorf("recycle history entries: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM pod_history_deployment_revisions
		WHERE (cluster_profile_id, context_name, cluster_name, namespace, deployment_uid, deployment_revision) IN (`+recyclableHistoryRevisions+`)`,
		since, podHistoryRecycleBatch); err != nil {
		return fmt.Errorf("recycle history revisions: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM pod_history_subjects
		WHERE (cluster_profile_id, context_name, cluster_name, namespace, pod_uid) IN (`+recyclableHistorySubjects+`)`,
		since, grace, since, podHistoryRecycleBatch); err != nil {
		return fmt.Errorf("recycle history subjects: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit history recycling: %w", err)
	}
	return nil
}
