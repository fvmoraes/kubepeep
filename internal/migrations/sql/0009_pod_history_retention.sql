ALTER TABLE pod_history_subjects ADD COLUMN object_kind TEXT NOT NULL DEFAULT 'Pod'
    CHECK (object_kind IN ('Pod', 'Deployment', 'ReplicaSet'));
ALTER TABLE pod_history_subjects ADD COLUMN deployment_revision INTEGER NOT NULL DEFAULT 0
    CHECK (deployment_revision >= 0);
ALTER TABLE pod_history_subjects ADD COLUMN lifecycle TEXT NOT NULL DEFAULT ''
    CHECK (lifecycle IN ('', 'live', 'terminating', 'deleted'));
ALTER TABLE pod_history_subjects ADD COLUMN last_seen_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE pod_history_subjects ADD COLUMN deleted_at INTEGER NOT NULL DEFAULT 0;

ALTER TABLE pod_history ADD COLUMN first_occurred_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE pod_history ADD COLUMN episode_key TEXT NOT NULL DEFAULT '';
UPDATE pod_history SET first_occurred_at = occurred_at;
-- Existing restart entries do not always have a termination timestamp.
-- This key keeps the information available without inferring a Pod lifecycle.
UPDATE pod_history SET episode_key = CAST(occurred_at AS TEXT)
WHERE sources = 1 AND container_name <> ''
    AND (entry_id LIKE 'restart/%' OR entry_id LIKE 'status/terminated/%');

CREATE TABLE pod_history_deployment_revisions (
    cluster_profile_id INTEGER NOT NULL REFERENCES cluster_profiles(id) ON DELETE CASCADE,
    context_name TEXT NOT NULL,
    cluster_name TEXT NOT NULL,
    namespace TEXT NOT NULL,
    deployment_uid TEXT NOT NULL,
    deployment_revision INTEGER NOT NULL CHECK (deployment_revision > 0),
    PRIMARY KEY (cluster_profile_id, context_name, cluster_name, namespace, deployment_uid, deployment_revision)
) WITHOUT ROWID;

CREATE INDEX pod_history_page ON pod_history (
    cluster_profile_id, context_name, cluster_name, namespace, first_occurred_at DESC, pod_uid, entry_id
);
CREATE INDEX pod_history_subjects_revision ON pod_history_subjects (
    cluster_profile_id, context_name, cluster_name, namespace, deployment_uid, deployment_revision DESC
) WHERE deployment_revision > 0;
CREATE INDEX pod_history_episode ON pod_history (
    cluster_profile_id, context_name, cluster_name, namespace, pod_uid, container_name, first_occurred_at DESC
) WHERE episode_key <> '';
