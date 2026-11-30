CREATE TABLE pod_history_subjects (
    cluster_profile_id INTEGER NOT NULL REFERENCES cluster_profiles(id) ON DELETE CASCADE,
    context_name TEXT NOT NULL,
    cluster_name TEXT NOT NULL,
    namespace TEXT NOT NULL,
    pod_uid TEXT NOT NULL,
    pod_name TEXT NOT NULL,
    replica_set_uid TEXT NOT NULL DEFAULT '',
    deployment_uid TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (cluster_profile_id, context_name, cluster_name, namespace, pod_uid)
) WITHOUT ROWID;

CREATE INDEX pod_history_subjects_deployment ON pod_history_subjects (
    cluster_profile_id, context_name, cluster_name, namespace, deployment_uid
);
CREATE INDEX pod_history_subjects_replica_set ON pod_history_subjects (
    cluster_profile_id, context_name, cluster_name, namespace, replica_set_uid
);

CREATE TABLE pod_history (
    cluster_profile_id INTEGER NOT NULL,
    context_name TEXT NOT NULL,
    cluster_name TEXT NOT NULL,
    namespace TEXT NOT NULL,
    pod_uid TEXT NOT NULL,
    entry_id TEXT NOT NULL,
    sources INTEGER NOT NULL CHECK (sources BETWEEN 1 AND 7),
    occurred_at INTEGER NOT NULL,
    observed_at INTEGER NOT NULL,
    container_name TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL DEFAULT '',
    message TEXT NOT NULL DEFAULT '',
    event_type TEXT NOT NULL DEFAULT '',
    count INTEGER NOT NULL CHECK (count >= 0),
    exit_code INTEGER,
    PRIMARY KEY (cluster_profile_id, context_name, cluster_name, namespace, pod_uid, entry_id),
    FOREIGN KEY (cluster_profile_id, context_name, cluster_name, namespace, pod_uid)
        REFERENCES pod_history_subjects(cluster_profile_id, context_name, cluster_name, namespace, pod_uid)
        ON DELETE CASCADE
) WITHOUT ROWID;

CREATE INDEX pod_history_retention ON pod_history (
    cluster_profile_id, context_name, cluster_name, occurred_at DESC
);
