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
CREATE TABLE IF NOT EXISTS agent_sessions (
 id TEXT PRIMARY KEY, title TEXT NOT NULL, created_at REAL NOT NULL, updated_at REAL NOT NULL
);
CREATE TABLE IF NOT EXISTS agent_runs (
 id TEXT PRIMARY KEY, session_id TEXT NOT NULL REFERENCES agent_sessions(id) ON DELETE CASCADE,
 dataset_id TEXT NOT NULL, kind TEXT NOT NULL, status TEXT NOT NULL, revision INTEGER NOT NULL,
 state_json TEXT NOT NULL, created_at REAL NOT NULL, updated_at REAL NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_agent_runs_session ON agent_runs(session_id,created_at);
CREATE INDEX IF NOT EXISTS idx_agent_runs_dataset ON agent_runs(dataset_id,updated_at);
CREATE TABLE IF NOT EXISTS agent_approvals (
 run_id TEXT NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE, revision INTEGER NOT NULL,
 fingerprint TEXT NOT NULL, scope_json TEXT NOT NULL, created_at REAL NOT NULL,
 PRIMARY KEY(run_id,revision)
);
CREATE TABLE IF NOT EXISTS ai_attempts (
 id TEXT PRIMARY KEY, run_id TEXT NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE,
 step_index INTEGER NOT NULL, asset_id TEXT NOT NULL, provider_id TEXT NOT NULL, revision INTEGER NOT NULL,
 status TEXT NOT NULL, requested_json TEXT NOT NULL, sent_json TEXT NOT NULL, received_json TEXT NOT NULL DEFAULT '{}',
 remote_id TEXT NOT NULL DEFAULT '', error_code TEXT NOT NULL DEFAULT '', created_at REAL NOT NULL, updated_at REAL NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_ai_attempts_run ON ai_attempts(run_id,created_at);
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
