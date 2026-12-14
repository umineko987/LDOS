package store

import (
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"
)

func TestUpgradeSubscriptionProgressFromV23(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v23.sqlite")
	db := rawDatabase(t, path)
	_, err := db.Exec(`CREATE TABLE meta(key TEXT PRIMARY KEY, value TEXT NOT NULL);
		INSERT INTO meta VALUES ('schema_version', '23');` + subscriptionsV23DDL + schemaSQL + `
		INSERT INTO datasets(id,name,kind,created_at,updated_at) VALUES ('d','test','character',1,1);
		INSERT INTO dataset_subscriptions(id,dataset_id,canonical_key,site,kind,label,source_spec_json,watermark_id,created_at,updated_at)
		VALUES ('s','d','pixiv:timeline:42','pixiv','timeline','test','{}','123',1,1);
		INSERT INTO dataset_subscription_items(id,dataset_id,subscription_id,site,work_id,canonical_url,media_count,status,crawl_batch_id,discovered_at,updated_at)
		VALUES ('i','d','s','pixiv','124','https://www.pixiv.net/artworks/124',10,'queued','batch',1,1);`)
	check(t, err)
	check(t, db.Close())

	for i := 0; i < 2; i++ {
		s, err := Open(path)
		check(t, err)
		var version, watermark, status, batch string
		var revision, count int
		var pages *string
		check(t, s.reader.QueryRow(`SELECT value FROM meta WHERE key='schema_version'`).Scan(&version))
		check(t, s.reader.QueryRow(`SELECT s.check_revision,s.watermark_id,i.status,i.crawl_batch_id,i.media_count,i.image_pages_json
			FROM dataset_subscriptions s JOIN dataset_subscription_items i ON i.subscription_id=s.id WHERE i.id='i'`).Scan(&revision, &watermark, &status, &batch, &count, &pages))
		check(t, s.WriteTransaction(t.Context(), func(tx *sql.Tx) error {
			// Same number, different site. Retrying the same site is a no-op.
			_, err := tx.Exec(`INSERT INTO dataset_subscription_items(id,dataset_id,subscription_id,site,work_id,canonical_url,discovered_at,updated_at)
				VALUES('other','d','s','danbooru','124','https://danbooru.donmai.us/posts/124',1,1)
				ON CONFLICT(subscription_id,site,work_id) DO NOTHING`)
			return err
		}))
		var rows int
		check(t, s.reader.QueryRow(`SELECT count(*) FROM dataset_subscription_items INDEXED BY idx_sub_items_work WHERE dataset_id='d'`).Scan(&rows))
		check(t, s.Close())
		if version != strconv.Itoa(CurrentSchemaVersion) || revision != 0 || watermark != "123" || status != "queued" || batch != "batch" || rows != 2 || count != 10 || pages != nil {
			t.Fatalf("open %d: version=%s rev=%d watermark=%s status=%s batch=%s rows=%d count=%d pages=%v", i, version, revision, watermark, status, batch, rows, count, pages)
		}
	}
}
