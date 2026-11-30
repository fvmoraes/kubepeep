INSERT INTO pod_history_subjects (
    cluster_profile_id, context_name, cluster_name, namespace, pod_uid, pod_name, object_kind, last_seen_at
)
SELECT cluster_profile_id, context_name, cluster_name, namespace, deployment_uid, '', 'Deployment', MAX(last_seen_at)
FROM pod_history_subjects
WHERE deployment_uid <> ''
GROUP BY cluster_profile_id, context_name, cluster_name, namespace, deployment_uid
ON CONFLICT DO NOTHING;
