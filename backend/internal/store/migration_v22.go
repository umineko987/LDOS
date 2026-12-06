package store

import (
	"context"
	"database/sql"
)

const galleryAssetProvenanceDDL = `
CREATE TABLE IF NOT EXISTS gallery_asset_provenance (
 asset_id TEXT PRIMARY KEY REFERENCES gallery_assets(id) ON DELETE CASCADE,
 source_id TEXT NOT NULL REFERENCES gallery_sources(id) ON DELETE CASCADE,
 site TEXT NOT NULL DEFAULT '',
 work_id TEXT NOT NULL DEFAULT '',
 page INTEGER NOT NULL DEFAULT 0,
 source_url TEXT NOT NULL DEFAULT '',
 upstream_source_url TEXT NOT NULL DEFAULT '',
 author TEXT NOT NULL DEFAULT '',
 title TEXT NOT NULL DEFAULT '',
 quality TEXT NOT NULL DEFAULT '',
 rating TEXT NOT NULL DEFAULT '',
 score INTEGER,
 published_raw TEXT NOT NULL DEFAULT '',
 published_at INTEGER,
 published_source TEXT NOT NULL DEFAULT '',
 published_confidence TEXT NOT NULL DEFAULT '',
 artists_json TEXT NOT NULL DEFAULT '[]',
 characters_json TEXT NOT NULL DEFAULT '[]',
 copyrights_json TEXT NOT NULL DEFAULT '[]',
 tags_json TEXT NOT NULL DEFAULT '[]',
 meta_tags_json TEXT NOT NULL DEFAULT '[]',
 sidecar_version TEXT NOT NULL DEFAULT '',
 updated_at REAL NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_gallery_asset_provenance_source_site ON gallery_asset_provenance(source_id, site);
CREATE INDEX IF NOT EXISTS idx_gallery_asset_provenance_published_at ON gallery_asset_provenance(published_at);
CREATE INDEX IF NOT EXISTS idx_gallery_asset_provenance_author ON gallery_asset_provenance(author);
`

// migrateProvenanceV22 performs the additive, idempotent schema v22 migration
// introducing gallery_asset_provenance for indexed multi-site provenance
// projections (strictly separated from dataset_captions and .txt annotations).
func migrateProvenanceV22(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, galleryAssetProvenanceDDL); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
		DELETE FROM gallery_asset_provenance
		WHERE asset_id NOT IN (SELECT id FROM gallery_assets)
		   OR source_id NOT IN (SELECT id FROM gallery_sources)`)
	return err
}
