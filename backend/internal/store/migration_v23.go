package store

import (
	"context"
	"database/sql"
)

const subscriptionsV23DDL = `
CREATE TABLE IF NOT EXISTS dataset_subscriptions (
 id TEXT PRIMARY KEY,
 dataset_id TEXT NOT NULL REFERENCES datasets(id) ON DELETE CASCADE,
 canonical_key TEXT NOT NULL,
 site TEXT NOT NULL,
 kind TEXT NOT NULL,
 label TEXT NOT NULL,
 badge TEXT NOT NULL DEFAULT '',
 source_spec_json TEXT NOT NULL,
 entity_tag TEXT NOT NULL DEFAULT '',
 enabled INTEGER NOT NULL DEFAULT 1,
 baseline_state TEXT NOT NULL DEFAULT 'uninitialized',
 watermark_id TEXT NOT NULL DEFAULT '',
 collection_updated_at TEXT NOT NULL DEFAULT '',
 head_anchors_json TEXT NOT NULL DEFAULT '[]',
 member_ids_json TEXT NOT NULL DEFAULT '[]',
 last_check_status TEXT NOT NULL DEFAULT 'never',
 last_checked_at REAL,
 last_success_at REAL,
 last_error_code TEXT NOT NULL DEFAULT '',
 last_error_message TEXT NOT NULL DEFAULT '',
 resume_cursor_json TEXT NOT NULL DEFAULT '',
 check_limit INTEGER NOT NULL DEFAULT 200,
 created_at REAL NOT NULL,
 updated_at REAL NOT NULL,
 UNIQUE(dataset_id, canonical_key)
);
CREATE INDEX IF NOT EXISTS idx_dataset_subscriptions_dataset ON dataset_subscriptions(dataset_id, created_at);

CREATE TABLE IF NOT EXISTS dataset_subscription_items (
 id TEXT PRIMARY KEY,
 dataset_id TEXT NOT NULL REFERENCES datasets(id) ON DELETE CASCADE,
 subscription_id TEXT NOT NULL REFERENCES dataset_subscriptions(id) ON DELETE CASCADE,
 site TEXT NOT NULL,
 work_id TEXT NOT NULL,
 canonical_url TEXT NOT NULL,
 title TEXT NOT NULL DEFAULT '',
 author TEXT NOT NULL DEFAULT '',
 preview_url TEXT NOT NULL DEFAULT '',
 preview_crop_json TEXT NOT NULL DEFAULT '',
 width INTEGER NOT NULL DEFAULT 0,
 height INTEGER NOT NULL DEFAULT 0,
 file_ext TEXT NOT NULL DEFAULT '',
 file_size INTEGER NOT NULL DEFAULT 0,
 rating TEXT NOT NULL DEFAULT '',
 score INTEGER NOT NULL DEFAULT 0,
 media_count INTEGER NOT NULL DEFAULT 1,
 downloadable INTEGER NOT NULL DEFAULT 1,
 unavailable_reason TEXT NOT NULL DEFAULT '',
 source_url TEXT NOT NULL DEFAULT '',
 tags_json TEXT NOT NULL DEFAULT '{}',
 published_at INTEGER,
 status TEXT NOT NULL DEFAULT 'pending',
 crawl_batch_id TEXT,
 reused_asset_id TEXT,
 first_seen_run_id TEXT NOT NULL DEFAULT '',
 discovered_at REAL NOT NULL,
 decided_at REAL,
 updated_at REAL NOT NULL,
 UNIQUE(subscription_id, work_id)
);
CREATE INDEX IF NOT EXISTS idx_sub_items_dataset_status ON dataset_subscription_items(dataset_id, status, discovered_at DESC);
CREATE INDEX IF NOT EXISTS idx_sub_items_sub_status ON dataset_subscription_items(subscription_id, status, discovered_at DESC);
CREATE INDEX IF NOT EXISTS idx_sub_items_work ON dataset_subscription_items(dataset_id, site, work_id);

CREATE TABLE IF NOT EXISTS dataset_subscription_runs (
 id TEXT PRIMARY KEY,
 dataset_id TEXT NOT NULL REFERENCES datasets(id) ON DELETE CASCADE,
 subscription_id TEXT REFERENCES dataset_subscriptions(id) ON DELETE CASCADE,
 trigger TEXT NOT NULL DEFAULT 'manual',
 status TEXT NOT NULL,
 scanned_count INTEGER NOT NULL DEFAULT 0,
 new_pending_count INTEGER NOT NULL DEFAULT 0,
 already_in_dataset INTEGER NOT NULL DEFAULT 0,
 already_known_count INTEGER NOT NULL DEFAULT 0,
 error_code TEXT NOT NULL DEFAULT '',
 error_message TEXT NOT NULL DEFAULT '',
 started_at REAL NOT NULL,
 finished_at REAL
);
CREATE INDEX IF NOT EXISTS idx_sub_runs_sub ON dataset_subscription_runs(subscription_id, started_at DESC);
`

// migrateSubscriptionsV23 performs the additive, idempotent schema v23 migration
// introducing dataset_subscriptions, dataset_subscription_items, and
// dataset_subscription_runs, and cleans up any orphaned rows.
func migrateSubscriptionsV23(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, subscriptionsV23DDL); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM dataset_subscriptions
		WHERE dataset_id NOT IN (SELECT id FROM datasets)`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM dataset_subscription_items
		WHERE dataset_id NOT IN (SELECT id FROM datasets)
		   OR subscription_id NOT IN (SELECT id FROM dataset_subscriptions)`); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
		DELETE FROM dataset_subscription_runs
		WHERE dataset_id NOT IN (SELECT id FROM datasets)
		   OR (subscription_id IS NOT NULL AND subscription_id NOT IN (SELECT id FROM dataset_subscriptions))`)
	return err
}
