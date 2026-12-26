-- Private AI state. Secrets and pixels live outside SQLite. A single profile
-- binds an endpoint and a model, so aliases don't determine wire protocols.
CREATE TABLE IF NOT EXISTS ai_providers (
 id TEXT PRIMARY KEY, revision INTEGER NOT NULL, profile_json TEXT NOT NULL,
 secret_id TEXT NOT NULL DEFAULT '', updated_at REAL NOT NULL
);
CREATE TABLE IF NOT EXISTS ai_roles (
 role TEXT PRIMARY KEY CHECK(role IN ('agent','vision','edit')),
 provider_id TEXT NOT NULL REFERENCES ai_providers(id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS ai_capabilities (
 provider_id TEXT NOT NULL REFERENCES ai_providers(id) ON DELETE CASCADE,
 revision INTEGER NOT NULL, parameter TEXT NOT NULL, state TEXT NOT NULL, updated_at REAL NOT NULL,
 PRIMARY KEY(provider_id,revision,parameter)
);
-- Pre-workbench conversation tables, when present, are intentionally left inert.
CREATE TABLE IF NOT EXISTS dataset_image_versions (
 id TEXT PRIMARY KEY, dataset_id TEXT NOT NULL REFERENCES datasets(id) ON DELETE CASCADE,
 asset_id TEXT NOT NULL, run_id TEXT NOT NULL, attempt_id TEXT NOT NULL, parent_id TEXT NOT NULL,
 base_content_version INTEGER NOT NULL, base_sha256 TEXT NOT NULL, base_revision INTEGER NOT NULL,
 sha256 TEXT NOT NULL, size_bytes INTEGER NOT NULL, width INTEGER NOT NULL, height INTEGER NOT NULL,
 state TEXT NOT NULL, detail_json TEXT NOT NULL, created_at REAL NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_image_versions_asset ON dataset_image_versions(dataset_id,asset_id,created_at);
CREATE INDEX IF NOT EXISTS idx_image_versions_run ON dataset_image_versions(run_id);
CREATE TABLE IF NOT EXISTS dataset_image_heads (
 dataset_id TEXT NOT NULL REFERENCES datasets(id) ON DELETE CASCADE, asset_id TEXT NOT NULL,
 version_id TEXT NOT NULL, revision INTEGER NOT NULL, updated_at REAL NOT NULL,
 PRIMARY KEY(dataset_id,asset_id)
);
CREATE TABLE IF NOT EXISTS dataset_image_history (
 dataset_id TEXT NOT NULL REFERENCES datasets(id) ON DELETE CASCADE, asset_id TEXT NOT NULL,
 revision INTEGER NOT NULL, previous_id TEXT NOT NULL, version_id TEXT NOT NULL, created_at REAL NOT NULL,
 PRIMARY KEY(dataset_id,asset_id,revision)
);

-- One issued public client per account and workspace. Credentials are held by
-- the system keyring or the current backend process, never by this table.
CREATE TABLE IF NOT EXISTS ai_chatgpt_accounts (
 provider_id TEXT PRIMARY KEY REFERENCES ai_providers(id) ON DELETE CASCADE,
 client_id TEXT NOT NULL UNIQUE, subject TEXT NOT NULL, enabled INTEGER NOT NULL,
 models_json TEXT NOT NULL DEFAULT '[]'
);
CREATE TABLE IF NOT EXISTS agent_preferences (
 id TEXT PRIMARY KEY, instruction TEXT NOT NULL, updated_at REAL NOT NULL
);

-- Idempotency receipts for explicit darkroom requests. They are not a queue.
CREATE TABLE IF NOT EXISTS dataset_image_requests (
 dataset_id TEXT NOT NULL REFERENCES datasets(id) ON DELETE CASCADE,
 id TEXT NOT NULL, asset_id TEXT NOT NULL, remote_id TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL,
 PRIMARY KEY(dataset_id,id)
);
