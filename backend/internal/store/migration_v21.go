package store

import (
	"context"
	"database/sql"
	"time"
)

// migrateRedesignV21 performs additive, idempotent data migrations for the
// image-management architecture redesign (schema v21):
//  1. Moves file-level dataset_roots rows that resolve to a known gallery asset
//     (and not a directory) into dataset_pinned_assets so single-image pins follow
//     the asset by stable entity ID across renames.
//  2. Backfills first-class trash_batches rows from committed trash operations.
//  3. Populates dataset_stage_state (active_run_id / latest_run_id) and migrates
//     known machine auto-exclusions in dataset_decisions into dataset_run_findings
//     so machine outputs are cleanly separated from authoritative user overrides.
func migrateRedesignV21(ctx context.Context, tx *sql.Tx) error {
	// 1. Migrate file-level dataset_roots to dataset_pinned_assets.
	pinnedCandidates, err := queryMaps(ctx, tx, `
		SELECT r.id, r.dataset_id, r.source_id, r.relative_path, r.origin, r.created_at,
		       a.id AS asset_id, a.name AS asset_name
		FROM dataset_roots r
		JOIN gallery_assets a
		  ON a.source_id = r.source_id AND a.relative_path = r.relative_path
		LEFT JOIN gallery_directories d
		  ON d.source_id = r.source_id AND d.relative_path = r.relative_path
		WHERE r.relative_path != '' AND d.id IS NULL`)
	if err != nil {
		return err
	}
	for _, row := range pinnedCandidates {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO dataset_pinned_assets(id, dataset_id, asset_id, source_id, last_known_path, last_known_name, origin, created_at)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(dataset_id, asset_id) DO NOTHING`,
			row["id"], row["dataset_id"], row["asset_id"], row["source_id"],
			row["relative_path"], row["asset_name"], row["origin"], row["created_at"],
		); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM dataset_roots WHERE id = ?`, row["id"]); err != nil {
			return err
		}
	}

	// 2. Backfill active trash_batches from committed trash operations.
	trashRows, err := queryMaps(ctx, tx, `
		SELECT o.id AS operation_id,
		       i.source_id AS source_id,
		       COALESCE(s.display_name, i.source_id) AS source_name,
		       COALESCE(s.root_path, '') AS root_path,
		       COUNT(*) AS item_count,
		       o.created_at AS created_at
		FROM gallery_file_operations o
		JOIN gallery_file_operation_items i ON i.operation_id = o.id
		LEFT JOIN gallery_sources s ON s.id = i.source_id
		WHERE o.kind = 'trash' AND o.status = 'committed'
		GROUP BY o.id, i.source_id`)
	if err != nil {
		return err
	}
	for _, row := range trashRows {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO trash_batches(operation_id, source_id, source_name_snapshot, root_path_snapshot, reason, status, item_count, created_at)
			VALUES(?, ?, ?, ?, 'manual', 'active', ?, ?)
			ON CONFLICT(operation_id, source_id) DO NOTHING`,
			row["operation_id"], row["source_id"], row["source_name"], row["root_path"], row["item_count"], row["created_at"],
		); err != nil {
			return err
		}
	}

	// 3. Populate dataset_stage_state and move known automatic exclusions out of
	//    dataset_decisions into dataset_run_findings bound to the active run.
	stagePairs, err := queryMaps(ctx, tx, `SELECT DISTINCT dataset_id, stage FROM dataset_stage_runs WHERE stage IN ('clean', 'dedup')`)
	if err != nil {
		return err
	}
	now := float64(time.Now().UnixNano()) / 1e9
	for _, pair := range stagePairs {
		datasetID, _ := pair["dataset_id"].(string)
		stage, _ := pair["stage"].(string)
		latest, err := queryMap(ctx, tx, `
			SELECT id FROM dataset_stage_runs
			WHERE dataset_id = ? AND stage = ?
			ORDER BY created_at DESC, rowid DESC LIMIT 1`, datasetID, stage)
		if err != nil {
			return err
		}
		active, err := queryMap(ctx, tx, `
			SELECT id FROM dataset_stage_runs
			WHERE dataset_id = ? AND stage = ? AND status = 'succeeded'
			ORDER BY created_at DESC, rowid DESC LIMIT 1`, datasetID, stage)
		if err != nil {
			return err
		}
		latestID, _ := latest["id"].(string)
		activeID := ""
		if active != nil {
			activeID, _ = active["id"].(string)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO dataset_stage_state(dataset_id, stage, active_run_id, latest_run_id, updated_at)
			VALUES(?, ?, ?, ?, ?)
			ON CONFLICT(dataset_id, stage) DO NOTHING`,
			datasetID, stage, activeID, latestID, now,
		); err != nil {
			return err
		}
		if activeID == "" {
			continue
		}
		autoRows, err := queryMaps(ctx, tx, `
			SELECT asset_id, reason FROM dataset_decisions
			WHERE dataset_id = ? AND stage = ? AND decision = 'exclude'
			  AND reason IN ('auto_exact', 'auto_compression', 'filter_character')`, datasetID, stage)
		if err != nil {
			return err
		}
		for _, autoRow := range autoRows {
			assetID, _ := autoRow["asset_id"].(string)
			reason, _ := autoRow["reason"].(string)
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO dataset_run_findings(run_id, asset_id, finding_kind, recommended)
				VALUES(?, ?, ?, 0)
				ON CONFLICT(run_id, asset_id, finding_kind) DO NOTHING`,
				activeID, assetID, reason,
			); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `
				DELETE FROM dataset_decisions
				WHERE dataset_id = ? AND stage = ? AND asset_id = ?
				  AND decision = 'exclude' AND reason = ?`,
				datasetID, stage, assetID, reason,
			); err != nil {
				return err
			}
		}
	}
	return nil
}
