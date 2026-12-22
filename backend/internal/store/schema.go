package store

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"strconv"
	"strings"
)

const CurrentSchemaVersion = 27
const captionOwnerSchemaVersion = 19
const redesignV21SchemaVersion = 21
const provenanceV22SchemaVersion = 22
const subscriptionsV23SchemaVersion = 23
const subscriptionIdentitySchemaVersion = 24

//go:embed schema.sql
var schemaSQL string

//go:embed schema_ai.sql
var aiTablesSQL string

//go:embed schema_captions.sql
var captionTablesSQL string

// additiveColumns includes both versioned migrations and the legacy same-version
// additions (task backoff, caption write/undo journaling, address planning).
var additiveColumns = []struct{ table, name, definition string }{
	{"dataset_export_items", "image_version_id", "TEXT NOT NULL DEFAULT ''"},
	{"tasks", "backoff_anchor_attempt", "INTEGER NOT NULL DEFAULT 0"},
	{"crawl_addresses", "download_options_json", "TEXT NOT NULL DEFAULT '{}'"},
	{"crawl_addresses", "pre_dedup_skipped_count", "INTEGER NOT NULL DEFAULT 0"},
	{"crawl_addresses", "planning_error", "TEXT NOT NULL DEFAULT ''"},
	{"crawl_reviews", "automatic_group_count", "INTEGER NOT NULL DEFAULT 0"},
	{"crawl_reviews", "automatic_rejected_image_count", "INTEGER NOT NULL DEFAULT 0"},
	{"gallery_sources", "dedup_applied_version", "INTEGER NOT NULL DEFAULT 0"},
	{"gallery_directories", "lifecycle_state", "TEXT NOT NULL DEFAULT 'active'"},
	{"gallery_file_operation_items", "item_type", "TEXT NOT NULL DEFAULT 'asset'"},
	{"gallery_file_operation_items", "directory_id", "TEXT NOT NULL DEFAULT ''"},
	{"gallery_file_operation_items", "review_snapshot_json", "TEXT NOT NULL DEFAULT '{}'"},
	{"gallery_reviews", "filter_config_json", "TEXT"},
	{"gallery_reviews", "reference_snapshot_json", "TEXT NOT NULL DEFAULT '[]'"},
	{"gallery_reviews", "non_destructive", "INTEGER NOT NULL DEFAULT 0"},
	{"caption_batches", "state", "TEXT NOT NULL DEFAULT 'complete'"},
	{"caption_batch_items", "write_state", "TEXT NOT NULL DEFAULT 'written'"},
	{"caption_batch_items", "undo_state", "TEXT"},
	{"caption_batch_items", "before_bom", "INTEGER NOT NULL DEFAULT 0"},
	{"dataset_export_jobs", "dataset_id", "TEXT NOT NULL DEFAULT ''"},
	{"dataset_export_jobs", "options_json", "TEXT NOT NULL DEFAULT '{}'"},
	{"dataset_decisions", "previous_decision", "TEXT"},
	{"dataset_decisions", "previous_reason", "TEXT NOT NULL DEFAULT ''"},
	{"datasets", "lifecycle_state", "TEXT NOT NULL DEFAULT 'active'"},
	{"datasets", "caption_revision", "INTEGER NOT NULL DEFAULT 0"},
	// Empty on existing overlays: never assume the current file was their starting point.
	{"dataset_captions", "base_disk_version", "TEXT NOT NULL DEFAULT ''"},
	{"dataset_captions", "base_target_path", "TEXT NOT NULL DEFAULT ''"},
	{"gallery_assets", "prose_relative_path", "TEXT NOT NULL DEFAULT ''"},
	{"gallery_assets", "prose_size_bytes", "INTEGER NOT NULL DEFAULT 0"},
	{"gallery_assets", "prose_modified_ns", "INTEGER NOT NULL DEFAULT 0"},
	{"gallery_assets", "prose_sha256", "TEXT NOT NULL DEFAULT ''"},
	{"gallery_assets", "prose_version", "INTEGER NOT NULL DEFAULT 1"},
	{"gallery_assets", "prose_state", "TEXT NOT NULL DEFAULT 'missing'"},
	{"gallery_file_operation_items", "has_prose", "INTEGER NOT NULL DEFAULT 0"},
	{"gallery_file_operation_items", "expected_prose_version", "INTEGER NOT NULL DEFAULT 1"},
	{"caption_batches", "track", "TEXT NOT NULL DEFAULT 'tags' CHECK(track IN ('tags','prose'))"},
	{"dataset_subscriptions", "check_revision", "INTEGER NOT NULL DEFAULT 0"},
}

func (s *Store) initialize(ctx context.Context) error {
	return s.withWrite(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)"); err != nil {
			return err
		}
		var raw string
		err := tx.QueryRowContext(ctx, "SELECT value FROM meta WHERE key='schema_version'").Scan(&raw)
		if err == sql.ErrNoRows {
			raw = "1"
		} else if err != nil {
			return err
		}
		version, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || version < 1 || version > CurrentSchemaVersion {
			return fmt.Errorf("unsupported SQLite schema_version %q", raw)
		}
		// DDL and the final marker share one transaction. Missing FTS5 is fatal,
		// never a reason to produce a task-only database marked as current.
		// SQLite cannot alter the v23 UNIQUE constraint in place. Rename first
		// so schemaSQL creates the replacement table and its indexes once.
		var rebuildInbox bool
		if version < subscriptionIdentitySchemaVersion {
			rebuildInbox, err = prepareSubscriptionItemsV24(ctx, tx)
			if err != nil {
				return err
			}
		}
		// The private overlay key now includes the track. Reuse the schema DDL
		// and copy the original tag rows in the same startup transaction.
		var oldCaptions bool
		if version < 25 {
			if err := tx.QueryRowContext(ctx, `SELECT count(*)>0 AND count(*) FILTER (WHERE name='track')=0 FROM pragma_table_info('dataset_captions')`).Scan(&oldCaptions); err != nil {
				return err
			}
			if oldCaptions {
				if _, err := tx.ExecContext(ctx, "DROP INDEX IF EXISTS idx_dataset_captions_asset; ALTER TABLE dataset_captions RENAME TO dataset_captions_v24"); err != nil {
					return err
				}
			}
		}
		if _, err := tx.ExecContext(ctx, schemaSQL); err != nil {
			return fmt.Errorf("create complete SQLite schema (FTS5 required): %w", err)
		}
		if oldCaptions {
			if _, err := tx.ExecContext(ctx, `INSERT INTO dataset_captions(dataset_id,asset_id,caption_text,row_version,last_tagger_contrib_json,updated_at)
				SELECT dataset_id,asset_id,caption_text,row_version,last_tagger_contrib_json,updated_at FROM dataset_captions_v24;
				DROP TABLE dataset_captions_v24;`); err != nil {
				return err
			}
		}
		if rebuildInbox {
			if err := migrateSubscriptionItemsV24(ctx, tx); err != nil {
				return err
			}
		}
		if err := migrateLegacyRecords(ctx, tx, version); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, captionTablesSQL); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, aiTablesSQL); err != nil {
			return err
		}
		for _, col := range additiveColumns {
			columns, err := queryMaps(ctx, tx, "PRAGMA table_info("+col.table+")")
			if err != nil {
				return err
			}
			exists := false
			for _, existing := range columns {
				if existing["name"] == col.name {
					exists = true
					break
				}
			}
			if !exists {
				// All SQL identifiers here are static migration declarations.
				if _, err = tx.ExecContext(ctx, "ALTER TABLE "+col.table+" ADD COLUMN "+col.name+" "+col.definition); err != nil {
					return err
				}
			}
		}
		if oldCaptions {
			if _, err := tx.ExecContext(ctx, "UPDATE datasets SET caption_revision=coalesce((SELECT max(row_version) FROM dataset_captions WHERE dataset_id=datasets.id),0)"); err != nil {
				return err
			}
		}
		if version < captionOwnerSchemaVersion {
			if err := migrateGalleryReview(ctx, tx); err != nil {
				return err
			}
		}
		if version < redesignV21SchemaVersion {
			if err := migrateRedesignV21(ctx, tx); err != nil {
				return err
			}
		}
		if version < provenanceV22SchemaVersion {
			if err := migrateProvenanceV22(ctx, tx); err != nil {
				return err
			}
		}
		if version < subscriptionsV23SchemaVersion {
			if err := migrateSubscriptionsV23(ctx, tx); err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, `
CREATE INDEX IF NOT EXISTS idx_caption_batches_dataset ON caption_batches(dataset_id, created_at);
CREATE INDEX IF NOT EXISTS idx_caption_batches_source ON caption_batches(source_id, created_at);
CREATE INDEX IF NOT EXISTS idx_caption_batch_items_asset ON caption_batch_items(asset_id);`); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS idx_dataset_export_jobs_dataset ON dataset_export_jobs(dataset_id, created_at)"); err != nil {
			return err
		}
		// Also require FTS when IF NOT EXISTS found an existing index.
		if _, err = queryMaps(ctx, tx, "SELECT rowid FROM gallery_search_index WHERE gallery_search_index MATCH ? LIMIT 0", "ldos"); err != nil {
			return fmt.Errorf("SQLite FTS5 unavailable: %w", err)
		}
		if err = validateSchemaColumns(ctx, tx); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO meta(key,value) VALUES ('schema_version',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", strconv.Itoa(CurrentSchemaVersion))
		return err
	})
}
