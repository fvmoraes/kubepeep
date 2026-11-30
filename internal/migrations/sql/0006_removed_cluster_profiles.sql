ALTER TABLE cluster_profiles ADD COLUMN removed_at INTEGER CHECK (removed_at >= 0);
