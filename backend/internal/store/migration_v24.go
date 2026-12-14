package store

import (
	"context"
	"database/sql"
)

// Work IDs are local to a site. A subscription can change sites without
// discarding its earlier inbox rows, including rows still linked to a crawl.
func prepareSubscriptionItemsV24(ctx context.Context, tx *sql.Tx) (bool, error) {
	var old bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM pragma_index_list('dataset_subscription_items') idx
		WHERE idx.origin='u' AND (SELECT group_concat(name, ',' ORDER BY seqno)
			FROM pragma_index_info(idx.name))='subscription_id,work_id'
	)`).Scan(&old)
	if err != nil || !old {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `ALTER TABLE dataset_subscription_items RENAME TO dataset_subscription_items_v23;
		DROP INDEX IF EXISTS idx_sub_items_dataset_status;
		DROP INDEX IF EXISTS idx_sub_items_sub_status;
		DROP INDEX IF EXISTS idx_sub_items_work;`)
	return true, err
}

func migrateSubscriptionItemsV24(ctx context.Context, tx *sql.Tx) error {
	const columns = `id,dataset_id,subscription_id,site,work_id,canonical_url,title,author,
		preview_url,preview_crop_json,width,height,file_ext,file_size,rating,score,media_count,
		downloadable,unavailable_reason,source_url,tags_json,published_at,status,crawl_batch_id,
		reused_asset_id,first_seen_run_id,discovered_at,decided_at,updated_at`
	_, err := tx.ExecContext(ctx, `INSERT INTO dataset_subscription_items (`+columns+`)
		SELECT `+columns+` FROM dataset_subscription_items_v23;
		DROP TABLE dataset_subscription_items_v23;`)
	return err
}
