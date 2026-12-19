package store

import (
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"
)

func TestUpgradeV21ToV22ProvenanceIdempotentAndCascades(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v21.sqlite")
	s, err := Open(path)
	check(t, err)
	check(t, s.Close())

	// Simulate an existing v21 database (no gallery_asset_provenance table yet)
	// with live gallery assets and editable dataset captions.
	db := rawDatabase(t, path)
	_, err = db.Exec(`
		DROP TABLE gallery_asset_provenance;
		UPDATE meta SET value='21' WHERE key='schema_version';
		INSERT INTO gallery_sources(id,kind,display_name,root_path,canonical_root_key,created_at,updated_at)
			VALUES ('src-1','imported','Source 1','/unused/1','/unused/1',1,1),
			       ('src-2','imported','Source 2','/unused/2','/unused/2',1,1);
		INSERT INTO gallery_directories(id,source_id,relative_path,name,sort_key,created_at,updated_at)
			VALUES ('dir-1','src-1','','Source 1','',1,1),
			       ('dir-2','src-2','','Source 2','',1,1);
		INSERT INTO gallery_assets(id,source_id,directory_id,relative_path,name,extension,sort_key,size_bytes,modified_ns,created_at,updated_at)
			VALUES ('asset-1','src-1','dir-1','a.png','a.png','.png','a',10,1,1,1),
			       ('asset-2','src-2','dir-2','b.png','b.png','.png','b',20,2,1,1);
		INSERT INTO datasets(id,name,kind,created_at,updated_at)
			VALUES ('ds-1','Dataset 1','character',1,1);
		INSERT INTO dataset_captions(dataset_id,asset_id,caption_text,row_version,updated_at)
			VALUES ('ds-1','asset-1','user curated caption',3,100);
	`)
	check(t, err)
	check(t, db.Close())

	// Upgrade v21 -> v22.
	s, err = Open(path)
	check(t, err)

	var version string
	check(t, s.reader.QueryRow("SELECT value FROM meta WHERE key='schema_version'").Scan(&version))
	if version != strconv.Itoa(CurrentSchemaVersion) {
		t.Fatalf("schema_version = %q, want %d", version, CurrentSchemaVersion)
	}

	// Verify all three indexes exist on gallery_asset_provenance.
	for _, idx := range []string{
		"idx_gallery_asset_provenance_source_site",
		"idx_gallery_asset_provenance_published_at",
		"idx_gallery_asset_provenance_author",
	} {
		var name string
		if err := s.reader.QueryRow("SELECT name FROM sqlite_master WHERE type='index' AND name=?", idx).Scan(&name); err != nil {
			t.Fatalf("missing index %s: %v", idx, err)
		}
	}

	// Verify existing dataset_captions were untouched.
	var caption string
	check(t, s.reader.QueryRow("SELECT caption_text FROM dataset_captions WHERE dataset_id='ds-1' AND asset_id='asset-1'").Scan(&caption))
	if caption != "user curated caption" {
		t.Fatalf("dataset caption modified during migration: %q", caption)
	}

	// Insert provenance rows and reopen to confirm idempotency preserves them.
	check(t, s.WriteTransaction(testContext, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(testContext, `
			INSERT INTO gallery_asset_provenance(
				asset_id,source_id,site,work_id,page,source_url,upstream_source_url,
				author,title,quality,rating,score,published_raw,published_at,
				published_source,published_confidence,artists_json,characters_json,
				copyrights_json,tags_json,meta_tags_json,sidecar_version,updated_at
			) VALUES
			('asset-1','src-1','danbooru','423',1,'https://danbooru.donmai.us/posts/423','https://www.pixiv.net/artworks/50000000',
			 'artist a','title','original','g',42,'2024-11-17T15:28:01Z',1429833600,
			 'pixiv_id_estimated','estimated','["artist_a"]','["char_a"]','["orig"]','["1girl"]','["highres"]','v1',10),
			('asset-2','src-2','pixiv','101',1,'https://www.pixiv.net/artworks/101','',
			 'artist b','title 2','original','',NULL,'2025-01-01',1735689600,
			 'site_date','exact','[]','[]','[]','["tag"]','[]','v1',10)`)
		return err
	}))
	check(t, s.Close())

	// Reopen and also run migrateProvenanceV22 directly inside a write tx to prove idempotency.
	s, err = Open(path)
	check(t, err)
	defer s.Close()
	check(t, s.WriteTransaction(testContext, func(tx *sql.Tx) error {
		return migrateProvenanceV22(testContext, tx)
	}))

	var count int
	check(t, s.reader.QueryRow("SELECT COUNT(*) FROM gallery_asset_provenance").Scan(&count))
	if count != 2 {
		t.Fatalf("provenance row count after idempotent re-run = %d, want 2", count)
	}

	// Verify ON DELETE CASCADE from gallery_assets and gallery_sources.
	check(t, s.WriteTransaction(testContext, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(testContext, "DELETE FROM gallery_assets WHERE id='asset-1'"); err != nil {
			return err
		}
		return nil
	}))
	check(t, s.reader.QueryRow("SELECT COUNT(*) FROM gallery_asset_provenance").Scan(&count))
	if count != 1 {
		t.Fatalf("after deleting asset-1, count = %d, want 1", count)
	}

	check(t, s.WriteTransaction(testContext, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(testContext, "DELETE FROM gallery_sources WHERE id='src-2'")
		return err
	}))
	check(t, s.reader.QueryRow("SELECT COUNT(*) FROM gallery_asset_provenance").Scan(&count))
	if count != 0 {
		t.Fatalf("after deleting src-2, count = %d, want 0", count)
	}

	violations, err := s.QueryRows(testContext, "PRAGMA foreign_key_check")
	check(t, err)
	if len(violations) != 0 {
		t.Fatalf("foreign key violations: %v", violations)
	}
}
