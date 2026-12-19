-- kubepeep:destructive
DROP TRIGGER namespace_scope_items_reject_all;
DROP TRIGGER namespace_scope_items_limit_single;
DROP TRIGGER namespace_scopes_guard_mode_update;
ALTER TABLE namespace_scope_items RENAME TO old_namespace_scope_items;
ALTER TABLE namespace_scopes RENAME TO old_namespace_scopes;

CREATE TABLE namespace_scopes (
    id INTEGER PRIMARY KEY,
    cluster_profile_id INTEGER NOT NULL REFERENCES cluster_profiles(id) ON DELETE CASCADE,
    context_name TEXT NOT NULL CHECK (length(CAST(context_name AS BLOB)) BETWEEN 1 AND 1024),
    name TEXT NOT NULL CHECK (name = trim(name) AND length(name) BETWEEN 1 AND 120),
    mode TEXT NOT NULL CHECK (mode IN ('single', 'list', 'all')),
    default_namespace TEXT,
    version INTEGER NOT NULL CHECK (version >= 1),
    created_at INTEGER NOT NULL CHECK (created_at >= 0),
    updated_at INTEGER NOT NULL CHECK (updated_at >= created_at),
    is_default INTEGER NOT NULL DEFAULT 0 CHECK (is_default IN (0, 1)),
    UNIQUE (cluster_profile_id, context_name, name)
);
CREATE TABLE namespace_scope_items (
    id INTEGER PRIMARY KEY,
    namespace_scope_id INTEGER NOT NULL REFERENCES namespace_scopes(id) ON DELETE CASCADE,
    namespace TEXT NOT NULL CHECK (length(namespace) > 0 AND namespace <> '*'),
    position INTEGER NOT NULL CHECK (position >= 0),
    created_at INTEGER NOT NULL CHECK (created_at >= 0),
    UNIQUE (namespace_scope_id, namespace),
    UNIQUE (namespace_scope_id, position)
);
INSERT INTO namespace_scopes SELECT * FROM old_namespace_scopes;
INSERT INTO namespace_scope_items SELECT * FROM old_namespace_scope_items;
DROP TABLE old_namespace_scope_items;
DROP TABLE old_namespace_scopes;

CREATE INDEX namespace_scopes_by_profile_context ON namespace_scopes(cluster_profile_id, context_name, id);
CREATE UNIQUE INDEX one_default_namespace_scope_per_context
    ON namespace_scopes(cluster_profile_id, context_name) WHERE is_default = 1;
CREATE INDEX namespace_scope_items_by_scope ON namespace_scope_items(namespace_scope_id, position);

CREATE TRIGGER namespace_scope_items_reject_all
BEFORE INSERT ON namespace_scope_items
WHEN (SELECT mode FROM namespace_scopes WHERE id = NEW.namespace_scope_id) = 'all'
BEGIN
    SELECT RAISE(ABORT, 'all scope cannot contain namespace items');
END;

CREATE TRIGGER namespace_scope_items_limit_single
BEFORE INSERT ON namespace_scope_items
WHEN (SELECT mode FROM namespace_scopes WHERE id = NEW.namespace_scope_id) = 'single'
 AND EXISTS (SELECT 1 FROM namespace_scope_items WHERE namespace_scope_id = NEW.namespace_scope_id)
BEGIN
    SELECT RAISE(ABORT, 'single scope cannot contain multiple namespace items');
END;

CREATE TRIGGER namespace_scopes_guard_mode_update
BEFORE UPDATE OF mode ON namespace_scopes
WHEN (NEW.mode = 'all' AND EXISTS (SELECT 1 FROM namespace_scope_items WHERE namespace_scope_id = NEW.id))
 OR (NEW.mode = 'single' AND (SELECT count(*) FROM namespace_scope_items WHERE namespace_scope_id = NEW.id) > 1)
BEGIN
    SELECT RAISE(ABORT, 'scope mode conflicts with namespace items');
END;
