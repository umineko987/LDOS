package datasets

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"

	"ldos/backend/internal/store"
)

// Head revisions increase on every change, including a restore to the original.
// Even an edit outside the selection can invalidate the whole dedup run.
const exportRevisionSQL = `SELECT updated_at, caption_revision,
	(SELECT coalesce(sum(revision),0) FROM dataset_image_heads WHERE dataset_id=d.id) AS revision
	FROM datasets d WHERE id=?`

// Only the last successful run used to have authority. A failed attempt advances
// latest_run_id without replacing it; a successful empty run supersedes it.
func (s *Service) invalidatedExclusions(ctx context.Context, id string, revision int64) (map[string][]string, error) {
	if revision == 0 {
		return nil, nil
	}
	rows, err := s.deps.Store.QueryRows(ctx, `SELECT DISTINCT f.asset_id,s.stage
		FROM dataset_stage_state s JOIN dataset_run_findings f ON f.run_id=(
			SELECT r.id FROM dataset_stage_runs r WHERE r.dataset_id=s.dataset_id AND r.stage=s.stage AND r.status='succeeded'
			ORDER BY r.created_at DESC,r.rowid DESC LIMIT 1)
		WHERE s.dataset_id=? AND s.stage IN ('clean','dedup') AND s.active_run_id='' AND f.recommended=0
		AND NOT EXISTS(SELECT 1 FROM dataset_decisions d WHERE d.dataset_id=s.dataset_id AND d.stage=s.stage AND d.asset_id=f.asset_id)
		ORDER BY f.asset_id,s.stage`, id)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	stages := make(map[string][]string, len(rows))
	for _, r := range rows {
		aid := str(r["asset_id"])
		stages[aid] = append(stages[aid], str(r["stage"]))
	}
	return stages, nil
}

// The filesystem plan is built outside the writer. Bind all rows, not just the
// first page, including the omitted tracks and the actual destination identity.
func (p *exportPlan) sign() error {
	h := sha256.New()
	enc := json.NewEncoder(h)
	if err := enc.Encode([]any{p.target, p.key, p.identity, p.createTarget, p.targetExists, p.datasetID, p.digest, p.entityTag, p.options, p.imageRevision, p.blockers}); err != nil {
		return err
	}
	// Encoder buffers each value: stream potentially unbounded lists by row.
	for _, rows := range [][]Record{p.reintroduced, p.collisions} {
		if err := enc.Encode(len(rows)); err != nil {
			return err
		}
		for _, row := range rows {
			if err := enc.Encode(row); err != nil {
				return err
			}
		}
	}
	for _, item := range p.items {
		if err := enc.Encode(item); err != nil {
			return err
		}
		if snapshot, ok := p.captions[str(item["asset_id"])]; ok {
			if err := enc.Encode(snapshot); err != nil {
				return err
			}
		}
	}
	p.previewToken = hex.EncodeToString(h.Sum(nil))
	return nil
}

func approvalExpired() error {
	return failure(409, "approval_expired", "导出清单或目标目录已变化，请再次核对")
}

// Rescans and reattachments can change the selection independently of dataset
// edits. Reuse exactly the planning predicate and order, without reopening files
// or taking source locks while holding the database writer.
const exportSelectionStamp = `json_array(a.id,a.source_id,a.relative_path,a.name,a.content_version,a.content_sha256,a.size_bytes,a.modified_ns,
	a.txt_version,a.prose_version,src.root_path,src.availability,src.canonical_root_key,
	(SELECT updated_at FROM gallery_asset_provenance WHERE asset_id=a.id))`

func (p *exportPlan) checkSelection(ctx context.Context, tx *sql.Tx) error {
	state, err := store.QueryRowTx(ctx, tx, exportRevisionSQL, p.datasetID)
	if err != nil {
		return err
	}
	if num(state["revision"]) != p.imageRevision || (p.imageRevision != 0 || p.approval != "") && (state["updated_at"] != p.updatedAt || num(state["caption_revision"]) != p.captionRevision) {
		return approvalExpired()
	}
	if p.approval == "" && len(p.reintroduced) == 0 {
		return nil
	}
	if p.approval == "" || p.approval != p.previewToken {
		return approvalExpired()
	}
	args := append(memberArgs(p.datasetID), p.datasetID, p.datasetID)
	rows, err := tx.QueryContext(ctx, "SELECT "+exportSelectionStamp+exportSelection(), args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	h := sha256.New()
	for rows.Next() {
		var stamp sql.RawBytes
		if err := rows.Scan(&stamp); err != nil {
			return err
		}
		h.Write(stamp)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != p.selectionHash {
		return approvalExpired()
	}
	return nil
}
