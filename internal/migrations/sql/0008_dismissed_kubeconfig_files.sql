CREATE TABLE dismissed_kubeconfig_files (
    path TEXT PRIMARY KEY,
    removed_at INTEGER NOT NULL
) WITHOUT ROWID;

-- Preserve older profile removals per file when the path was not also
-- in use by a profile the user deliberately left visible.
INSERT INTO dismissed_kubeconfig_files(path, removed_at)
SELECT f.path, MAX(p.removed_at)
FROM cluster_profile_kubeconfig_files AS f
JOIN cluster_profiles AS p ON p.id = f.cluster_profile_id
WHERE p.removed_at IS NOT NULL
  AND NOT EXISTS (
      SELECT 1 FROM cluster_profile_kubeconfig_files AS live_file
      JOIN cluster_profiles AS live_profile ON live_profile.id = live_file.cluster_profile_id
      WHERE live_file.path = f.path AND live_profile.removed_at IS NULL
  )
GROUP BY f.path;
