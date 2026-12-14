package store

import (
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"
)

func TestFreshInitV23SubscriptionsSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fresh_v23.sqlite")
	s, err := Open(path)
	check(t, err)
	defer s.Close()

	var version string
	check(t, s.reader.QueryRow("SELECT value FROM meta WHERE key='schema_version'").Scan(&version))
	if version != strconv.Itoa(CurrentSchemaVersion) {
		t.Fatalf("schema_version = %q, want %d", version, CurrentSchemaVersion)
	}

	for _, table := range []string{
		"dataset_subscriptions",
		"dataset_subscription_items",
		"dataset_subscription_runs",
	} {
		var name string
		if err := s.reader.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&name); err != nil {
			t.Fatalf("missing table %s: %v", table, err)
		}
	}

	for _, idx := range []string{
		"idx_dataset_subscriptions_dataset",
		"idx_sub_items_dataset_status",
		"idx_sub_items_sub_status",
		"idx_sub_items_work",
		"idx_sub_runs_sub",
	} {
		var name string
		if err := s.reader.QueryRow("SELECT name FROM sqlite_master WHERE type='index' AND name=?", idx).Scan(&name); err != nil {
			t.Fatalf("missing index %s: %v", idx, err)
		}
	}
}

func TestUpgradeV22ToV23SubscriptionsIdempotentAndCascades(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v22.sqlite")
	s, err := Open(path)
	check(t, err)
	check(t, s.Close())

	// Simulate an existing v22 database (no subscription tables yet) with a live dataset.
	db := rawDatabase(t, path)
	_, err = db.Exec(`
		DROP TABLE dataset_subscription_runs;
		DROP TABLE dataset_subscription_items;
		DROP TABLE dataset_subscriptions;
		UPDATE meta SET value='22' WHERE key='schema_version';
		INSERT INTO datasets(id,name,kind,created_at,updated_at)
			VALUES ('ds-1','Dataset 1','character',1,1),
			       ('ds-2','Dataset 2','style',2,2);
	`)
	check(t, err)
	check(t, db.Close())

	// Upgrade v22 -> v23.
	s, err = Open(path)
	check(t, err)

	var version string
	check(t, s.reader.QueryRow("SELECT value FROM meta WHERE key='schema_version'").Scan(&version))
	if version != strconv.Itoa(CurrentSchemaVersion) {
		t.Fatalf("schema_version = %q, want %d", version, CurrentSchemaVersion)
	}

	// Verify all five indexes exist.
	for _, idx := range []string{
		"idx_dataset_subscriptions_dataset",
		"idx_sub_items_dataset_status",
		"idx_sub_items_sub_status",
		"idx_sub_items_work",
		"idx_sub_runs_sub",
	} {
		var name string
		if err := s.reader.QueryRow("SELECT name FROM sqlite_master WHERE type='index' AND name=?", idx).Scan(&name); err != nil {
			t.Fatalf("missing index %s: %v", idx, err)
		}
	}

	// Insert subscription, item, and run rows across both datasets.
	check(t, s.WriteTransaction(testContext, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(testContext, `
			INSERT INTO dataset_subscriptions(
				id,dataset_id,canonical_key,site,kind,label,badge,source_spec_json,
				entity_tag,enabled,baseline_state,watermark_id,collection_updated_at,
				head_anchors_json,member_ids_json,last_check_status,last_checked_at,last_success_at,
				last_error_code,last_error_message,resume_cursor_json,check_limit,created_at,updated_at
			) VALUES
			('sub-1','ds-1','danbooru:search:artist_a','danbooru','search','artist_a','artist','{"id":"s1","site":"danbooru","kind":"search","label":"artist_a","unit_kind":"post","default_mode":"all"}',
			 'artist_a',1,'ready','1000','','["1000"]','[]','ok',10.0,10.0,'','','',200,1.0,10.0),
			('sub-2','ds-2','pixiv:timeline:12345','pixiv','timeline','Pixiv #12345','artist','{"id":"s2","site":"pixiv","kind":"timeline","label":"Pixiv #12345","unit_kind":"work","default_mode":"all"}',
			 '',1,'ready','999','','["999"]','[]','ok',12.0,12.0,'','','',200,2.0,12.0)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(testContext, `
			INSERT INTO dataset_subscription_items(
				id,dataset_id,subscription_id,site,work_id,canonical_url,title,author,
				preview_url,preview_crop_json,width,height,file_ext,file_size,rating,score,
				media_count,downloadable,unavailable_reason,source_url,tags_json,published_at,
				status,crawl_batch_id,reused_asset_id,first_seen_run_id,discovered_at,decided_at,updated_at
			) VALUES
			('item-1','ds-1','sub-1','danbooru','1001','https://danbooru.donmai.us/posts/1001','Post 1001','artist_a',
			 'https://cdn.example/1001.jpg','',1024,1024,'png',123456,'g',42,1,1,'','','{"artist":["artist_a"]}',1700000000,
			 'pending',NULL,NULL,'run-1',11.0,NULL,11.0),
			('item-2','ds-2','sub-2','pixiv','1000','https://www.pixiv.net/artworks/1000','Work 1000','author_b',
			 'https://cdn.example/1000.jpg','',800,1200,'jpg',65432,'s',10,2,1,'','','{}',1700000100,
			 'pending',NULL,NULL,'run-2',12.0,NULL,12.0)`); err != nil {
			return err
		}
		_, err := tx.ExecContext(testContext, `
			INSERT INTO dataset_subscription_runs(
				id,dataset_id,subscription_id,trigger,status,scanned_count,new_pending_count,
				already_in_dataset,already_known_count,error_code,error_message,started_at,finished_at
			) VALUES
			('run-1','ds-1','sub-1','manual','ok',5,1,0,4,'','',10.0,11.0),
			('run-2','ds-2','sub-2','manual','ok',3,1,1,1,'','',11.5,12.0),
			('run-ds1-null','ds-1',NULL,'manual','ok',5,1,0,4,'','',10.0,11.0)`)
		return err
	}))

	// Verify UNIQUE constraints enforce idempotency.
	err = s.WriteTransaction(testContext, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(testContext, `
			INSERT INTO dataset_subscriptions(id,dataset_id,canonical_key,site,kind,label,source_spec_json,created_at,updated_at)
			VALUES ('sub-dup','ds-1','danbooru:search:artist_a','danbooru','search','dup','{}',1,1)`)
		return err
	})
	if err == nil {
		t.Fatalf("expected UNIQUE(dataset_id, canonical_key) violation")
	}
	err = s.WriteTransaction(testContext, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(testContext, `
			INSERT INTO dataset_subscription_items(id,dataset_id,subscription_id,site,work_id,canonical_url,discovered_at,updated_at)
			VALUES ('item-dup','ds-1','sub-1','danbooru','1001','https://danbooru.donmai.us/posts/1001',1,1)`)
		return err
	})
	if err == nil {
		t.Fatalf("expected UNIQUE(subscription_id, work_id) violation")
	}
	check(t, s.Close())

	// Inject orphan rows with foreign_keys disabled and downgrade schema_version to 22
	// to prove migrateSubscriptionsV23 cleans orphans and preserves valid rows idempotently.
	db = rawDatabase(t, path)
	_, err = db.Exec(`
		PRAGMA foreign_keys = OFF;
		UPDATE meta SET value='22' WHERE key='schema_version';
		INSERT INTO dataset_subscriptions(id,dataset_id,canonical_key,site,kind,label,source_spec_json,created_at,updated_at)
			VALUES ('sub-orphan','ds-missing','danbooru:search:ghost','danbooru','search','ghost','{}',1,1);
		INSERT INTO dataset_subscription_items(id,dataset_id,subscription_id,site,work_id,canonical_url,discovered_at,updated_at)
			VALUES ('item-orphan','ds-1','sub-missing','danbooru','9999','https://danbooru.donmai.us/posts/9999',1,1);
		INSERT INTO dataset_subscription_runs(id,dataset_id,subscription_id,trigger,status,started_at)
			VALUES ('run-orphan-ds','ds-missing',NULL,'manual','ok',1),
			       ('run-orphan-sub','ds-1','sub-missing','manual','ok',1);
	`)
	check(t, err)
	check(t, db.Close())

	// Reopen (triggers migrateSubscriptionsV23) and also invoke migrateSubscriptionsV23 directly.
	s, err = Open(path)
	check(t, err)
	defer s.Close()
	check(t, s.WriteTransaction(testContext, func(tx *sql.Tx) error {
		return migrateSubscriptionsV23(testContext, tx)
	}))

	var subCount, itemCount, runCount int
	check(t, s.reader.QueryRow("SELECT COUNT(*) FROM dataset_subscriptions").Scan(&subCount))
	check(t, s.reader.QueryRow("SELECT COUNT(*) FROM dataset_subscription_items").Scan(&itemCount))
	check(t, s.reader.QueryRow("SELECT COUNT(*) FROM dataset_subscription_runs").Scan(&runCount))
	if subCount != 2 || itemCount != 2 || runCount != 3 {
		t.Fatalf("counts after orphan cleanup + idempotent rerun = (%d,%d,%d), want (2,2,3)", subCount, itemCount, runCount)
	}

	// Verify ON DELETE CASCADE from datasets.
	check(t, s.WriteTransaction(testContext, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(testContext, "DELETE FROM datasets WHERE id='ds-1'")
		return err
	}))
	check(t, s.reader.QueryRow("SELECT COUNT(*) FROM dataset_subscriptions").Scan(&subCount))
	check(t, s.reader.QueryRow("SELECT COUNT(*) FROM dataset_subscription_items").Scan(&itemCount))
	check(t, s.reader.QueryRow("SELECT COUNT(*) FROM dataset_subscription_runs").Scan(&runCount))
	if subCount != 1 || itemCount != 1 || runCount != 1 {
		t.Fatalf("counts after deleting ds-1 = (%d,%d,%d), want (1,1,1)", subCount, itemCount, runCount)
	}

	// Verify ON DELETE CASCADE from dataset_subscriptions.
	check(t, s.WriteTransaction(testContext, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(testContext, "DELETE FROM dataset_subscriptions WHERE id='sub-2'")
		return err
	}))
	check(t, s.reader.QueryRow("SELECT COUNT(*) FROM dataset_subscriptions").Scan(&subCount))
	check(t, s.reader.QueryRow("SELECT COUNT(*) FROM dataset_subscription_items").Scan(&itemCount))
	check(t, s.reader.QueryRow("SELECT COUNT(*) FROM dataset_subscription_runs").Scan(&runCount))
	if subCount != 0 || itemCount != 0 || runCount != 0 {
		t.Fatalf("counts after deleting sub-2 = (%d,%d,%d), want (0,0,0)", subCount, itemCount, runCount)
	}

	violations, err := s.QueryRows(testContext, "PRAGMA foreign_key_check")
	check(t, err)
	if len(violations) != 0 {
		t.Fatalf("foreign key violations: %v", violations)
	}
}
