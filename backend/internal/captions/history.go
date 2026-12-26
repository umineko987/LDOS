package captions

import (
	"context"
	"database/sql"
	"strings"

	"ldos/backend/internal/store"
)

const batchColumns = `b.*, (SELECT count(*) FROM caption_batch_items i WHERE i.batch_id=b.id AND i.write_state='written' AND i.before_version!=i.after_version) AS changed_count, (SELECT count(*) FROM caption_batch_items i WHERE i.batch_id=b.id AND i.write_state='written' AND i.before_version!=i.after_version AND i.undo_state IS NULL) AS undoable_count`

func projectBatch(r Row) Row {
	if r == nil {
		return nil
	}
	if r["source_id"] == nil {
		delete(r, "source_id")
	}
	r["batch_id"] = r["id"]
	delete(r, "id")
	r["params"] = object(r["params_json"])
	r["stats"] = object(r["stats_json"])
	r["undo_stats"] = object(r["undo_stats_json"])
	delete(r, "params_json")
	delete(r, "stats_json")
	delete(r, "undo_stats_json")
	return r
}
func (s *Service) batch(ctx context.Context, id string) (Row, error) {
	r, e := s.deps.Store.QueryRow(ctx, "SELECT "+batchColumns+" FROM caption_batches b WHERE b.id=?", id)
	return projectBatch(r), e
}
func batchNotFound() error {
	return Fail(404, "caption_batch_not_found", "caption 批次不存在")
}

// Keep the check, the sidecar write and its journal update together without
// holding a SQLite write transaction across the filesystem operation.
func (s *Service) withJournalItem(ctx context.Context, owner captionOwner, batch, asset, state string, fn func() error) error {
	write := func() error {
		item, e := s.deps.Store.QueryRow(ctx, `SELECT 1 FROM caption_batch_items i JOIN caption_batches b ON b.id=i.batch_id
			WHERE b.`+owner.field()+`=? AND i.batch_id=? AND i.asset_id=? AND i.write_state=? AND i.undo_state IS NULL`, owner.id, batch, asset, state)
		if e != nil {
			return e
		}
		if item == nil {
			return batchNotFound()
		}
		return fn()
	}
	if owner.source { // The caller already holds the catalog source lock.
		return write()
	}
	return s.deps.Store.WithDatasetDeletionLock(ctx, owner.id, write)
}
func (s *Service) markWritten(ctx context.Context, batch, asset, version string) error {
	return s.write(ctx, "UPDATE caption_batch_items SET write_state='written',after_version=? WHERE batch_id=? AND asset_id=? AND write_state='planned'", version, batch, asset)
}
func (s *Service) discardPlanned(ctx context.Context, batch, asset string) error {
	return s.write(ctx, "DELETE FROM caption_batch_items WHERE batch_id=? AND asset_id=? AND write_state='planned'", batch, asset)
}
func (s *Service) settle(ctx context.Context, owner captionOwner, batch string) (int, error) {
	rows, e := s.deps.Store.QueryRows(ctx, "SELECT * FROM caption_batch_items WHERE batch_id=? AND write_state='planned' ORDER BY rowid", batch)
	if e != nil {
		return 0, e
	}
	ids := []string{}
	for _, r := range rows {
		ids = append(ids, Text(r["asset_id"]))
	}
	ids, e = s.eligibleIDs(ctx, owner, ids)
	if e != nil {
		return 0, e
	}
	entries, e := s.read(ctx, ids, owner.track())
	if e != nil {
		return 0, e
	}
	claimed := 0
	for _, r := range rows {
		id := Text(r["asset_id"])
		a, ok := entries[id]
		if !ok || a.Error != "" || !editable(a.State) {
			continue
		}
		if a.Content != nil && *a.Content == Text(r["after_text"]) && (r["before_text"] == nil || *a.Content != Text(r["before_text"])) {
			e = s.markWritten(ctx, batch, id, a.DiskVersion)
			claimed++
		} else {
			e = s.discardPlanned(ctx, batch, id)
		}
		if e != nil {
			return claimed, e
		}
	}
	return claimed, nil
}
func (s *Service) Recover(ctx context.Context) (int, error) {
	rows, e := s.deps.Store.QueryRows(ctx, "SELECT id,dataset_id,source_id,track FROM caption_batches WHERE state='writing' ORDER BY created_at,rowid")
	if e != nil {
		return 0, e
	}
	count := 0
	for _, r := range rows {
		owner := ownerOfBatch(r)
		complete, err := withCaptionOwner(ctx, s, owner, func(ctx context.Context) (bool, error) {
			return s.recoverBatch(ctx, owner, Text(r["id"]))
		})
		if err != nil {
			return count, err
		}
		if complete {
			count++
		}
	}
	return count, nil
}

func (s *Service) recoverBatch(ctx context.Context, owner captionOwner, id string) (bool, error) {
	if _, e := s.settle(ctx, owner, id); e != nil {
		return false, e
	}
	pending, e := s.deps.Store.QueryRows(ctx, "SELECT asset_id FROM caption_batch_items WHERE batch_id=? AND write_state='planned'", id)
	if e != nil || len(pending) > 0 {
		return false, e
	}
	b, e := s.batch(ctx, id)
	if e != nil || b == nil {
		return false, e
	}
	if Number(b["changed_count"]) == 0 {
		e = s.write(ctx, "DELETE FROM caption_batches WHERE id=?", id)
	} else {
		stats := b["stats"].(Row)
		stats["written"] = b["changed_count"]
		stats["interrupted"] = true
		e = s.write(ctx, "UPDATE caption_batches SET state='complete',stats_json=? WHERE id=?", encode(stats), id)
	}
	return e == nil, e
}
func (s *Service) History(ctx context.Context, id string, limit int) ([]Row, error) {
	return s.ownerHistory(ctx, captionOwner{id: id}, limit)
}

func (s *Service) sourceHistory(ctx context.Context, id string, limit int) ([]Row, error) {
	return s.ownerHistory(ctx, captionOwner{id: id, source: true}, limit)
}
func (s *Service) ownerHistory(ctx context.Context, owner captionOwner, limit int) ([]Row, error) {
	if owner.source {
		if e := s.ensureSource(ctx, owner.id); e != nil {
			return nil, e
		}
	} else if _, e := s.dataset(ctx, owner.id); e != nil {
		return nil, e
	}
	return s.history(ctx, owner, limit)
}

func (s *Service) history(ctx context.Context, owner captionOwner, limit int) ([]Row, error) {
	rows, e := s.deps.Store.QueryRows(ctx, "SELECT "+batchColumns+" FROM caption_batches b WHERE b."+owner.field()+"=? AND b.track=? ORDER BY b.created_at DESC,b.rowid DESC LIMIT ?", owner.id, owner.track(), max(1, min(500, limit)))
	if e != nil {
		return nil, e
	}
	out := []Row{}
	blacklistPending := false
	for _, r := range rows {
		r = projectBatch(r)
		r["can_undo"] = r["undone_at"] == nil && Number(r["undoable_count"]) > 0
		if r["kind"] == "blacklist" {
			r["changed_count"] = Number(r["stats"].(Row)["written"])
			r["params"] = Row{}
			r["can_undo"] = !blacklistPending && r["undone_at"] == nil
			blacklistPending = blacklistPending || r["undone_at"] == nil
		}
		delete(r, "undoable_count")
		delete(r, "state")
		out = append(out, r)
	}
	return out, nil
}
func (s *Service) Undo(ctx context.Context, id string) (Row, error) {
	ctx, done, e := s.begin(ctx)
	if e != nil {
		return nil, e
	}
	defer done()
	b, e := s.batch(ctx, id)
	if e != nil {
		return nil, e
	}
	if b == nil {
		return nil, batchNotFound()
	}
	owner := ownerOfBatch(b)
	return withCaptionOwner(ctx, s, owner, func(ctx context.Context) (Row, error) {
		return s.undoLocked(ctx, owner, id)
	})
}

func (s *Service) undoLocked(ctx context.Context, owner captionOwner, id string) (Row, error) {
	b, e := s.batch(ctx, id)
	if e != nil {
		return nil, e
	}
	if b == nil {
		return nil, batchNotFound()
	}
	if b["undone_at"] != nil {
		return nil, Fail(409, "caption_batch_already_undone", "这个批次已经撤销过了")
	}
	if !owner.source && !owner.prose && b["kind"] == "blacklist" {
		return s.undoBlacklist(ctx, owner, id, b)
	}
	if Text(b["state"]) == "writing" {
		if _, e = s.settle(ctx, owner, id); e != nil {
			return nil, e
		}
	}
	rows, e := s.deps.Store.QueryRows(ctx, "SELECT * FROM caption_batch_items WHERE batch_id=? AND undo_state IS NULL ORDER BY rowid", id)
	if e != nil {
		return nil, e
	}
	ids := []string{}
	items := []Row{}
	failed := []Row{}
	conflicts := []Row{}
	for _, r := range rows {
		aid := Text(r["asset_id"])
		if Text(r["write_state"]) == "planned" {
			failed = append(failed, Row{"asset_id": aid, "reason": "caption_write_pending"})
		} else if Text(r["before_version"]) != Text(r["after_version"]) {
			items = append(items, r)
			ids = append(ids, aid)
		}
	}
	if !owner.source && isOverlayBatch(items) {
		return s.undoDatasetOverlay(ctx, owner, id, items, failed, conflicts)
	}
	ids, e = s.eligibleIDs(ctx, owner, ids)
	if e != nil {
		return nil, e
	}
	entries, e := s.read(ctx, ids, owner.track())
	if e != nil {
		return nil, e
	}
	total := len(items) + len(failed)
	restored := 0
	job := "captions:undo:" + id
	s.job("captions.undo", job, owner, len(items))
	for pos, r := range items {
		if e = ctx.Err(); e != nil {
			s.finishJob(job, true)
			return nil, e
		}
		aid := Text(r["asset_id"])
		a, ok := entries[aid]
		if !ok {
			failed = append(failed, Row{"asset_id": aid, "reason": notInSource})
			continue
		}
		if a.Error != "" || !editable(a.State) {
			reason := a.Error
			if reason == "" {
				reason = a.State
			}
			failed = append(failed, Row{"asset_id": aid, "reason": reason})
			continue
		}
		if a.Content == nil || *a.Content != Text(r["after_text"]) {
			conflicts = append(conflicts, Row{"asset_id": aid, "reason": "caption_changed_since_batch"})
			continue
		}
		var before *string
		if r["before_text"] != nil {
			v := Text(r["before_text"])
			before = &v
		}
		e = s.withJournalItem(ctx, owner, id, aid, "written", func() error {
			_, err := s.deps.WriteAnnotation(ctx, aid, before, AnnotationWrite{Track: owner.track(), TXTVersion: a.TXTVersion, DiskVersion: a.DiskVersion, BOM: Number(r["before_bom"]) != 0})
			if err == nil {
				if err = s.write(ctx, "UPDATE caption_batch_items SET undo_state='restored' WHERE batch_id=? AND asset_id=? AND undo_state IS NULL", id, aid); err != nil {
					return err
				}
				restored++
				return nil
			}
			category, reason := failureReason(err)
			report := Row{"asset_id": aid, "reason": reason}
			if category == "conflicts" {
				conflicts = append(conflicts, report)
			} else {
				failed = append(failed, report)
			}
			return nil
		})
		if e != nil {
			s.finishJob(job, true)
			return nil, e
		}
		s.progress(job, pos+1, len(items))
	}
	stats := Row{"total": total, "restored": restored, "conflicts": len(conflicts), "failed": len(failed)}
	undone := len(failed) == 0
	if undone {
		e = s.write(ctx, "UPDATE caption_batches SET undone_at=?,undo_stats_json=? WHERE id=? AND undone_at IS NULL", now(), encode(stats), id)
	} else {
		e = s.write(ctx, "UPDATE caption_batches SET undo_stats_json=? WHERE id=? AND undone_at IS NULL", encode(stats), id)
	}
	s.finishJob(job, !undone || e != nil)
	if e != nil {
		return nil, e
	}
	if restored > 0 {
		s.publish(owner, id, "undo", restored)
	}
	return owner.project(Row{"batch_id": id, "undone": undone, "stats": stats, "conflicts": capReports(conflicts), "failed": capReports(failed)}), nil
}
func isOverlayBatch(items []Row) bool {
	if len(items) == 0 {
		return false
	}
	for _, r := range items {
		if !strings.HasPrefix(Text(r["after_version"]), "ov:") {
			return false
		}
	}
	return true
}
func (s *Service) undoDatasetOverlay(ctx context.Context, owner captionOwner, batchID string, items, failed, conflicts []Row) (Row, error) {
	datasetID := owner.id
	total := len(items) + len(failed)
	restored := 0
	var stats Row
	undone := false
	job := "captions:undo:" + batchID
	s.job("captions.undo", job, owner, len(items))
	e := s.deps.Store.WithDatasetDeletionLock(ctx, datasetID, func() error {
		return s.deps.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
			if e := ctx.Err(); e != nil {
				return e
			}
			dsRow, e := store.QueryRowTx(ctx, tx, "SELECT id,caption_revision FROM datasets WHERE id=? AND lifecycle_state='active'", datasetID)
			if e != nil {
				return e
			}
			if dsRow == nil {
				return Fail(404, "dataset_not_found", "数据集不存在")
			}
			bRow, e := store.QueryRowTx(ctx, tx, "SELECT undone_at FROM caption_batches WHERE id=? AND dataset_id=?", batchID, datasetID)
			if e != nil {
				return e
			}
			if bRow == nil {
				return batchNotFound()
			}
			if bRow["undone_at"] != nil {
				return Fail(409, "caption_batch_already_undone", "这个批次已经撤销过了")
			}
			t := now()
			nextVer := Number(dsRow["caption_revision"]) + 1
			for _, r := range items {
				aid := Text(r["asset_id"])
				cur, e := store.QueryRowTx(ctx, tx, "SELECT caption_text,row_version FROM dataset_captions WHERE dataset_id=? AND asset_id=? AND track=?", datasetID, aid, owner.track())
				if e != nil {
					return e
				}
				if cur == nil || Text(cur["caption_text"]) != Text(r["after_text"]) {
					conflicts = append(conflicts, Row{"asset_id": aid, "reason": "caption_changed_since_batch"})
					continue
				}
				if strings.HasPrefix(Text(r["before_version"]), "base:") {
					if _, e := tx.ExecContext(ctx, "DELETE FROM dataset_captions WHERE dataset_id=? AND asset_id=? AND track=?", datasetID, aid, owner.track()); e != nil {
						return e
					}
				} else {
					if _, e := tx.ExecContext(ctx, "UPDATE dataset_captions SET caption_text=?,row_version=?,updated_at=? WHERE dataset_id=? AND asset_id=? AND track=?", Text(r["before_text"]), nextVer, t, datasetID, aid, owner.track()); e != nil {
						return e
					}
				}
				if _, e := tx.ExecContext(ctx, "UPDATE caption_batch_items SET undo_state='restored' WHERE batch_id=? AND asset_id=? AND undo_state IS NULL", batchID, aid); e != nil {
					return e
				}
				restored++
			}
			stats = Row{"total": total, "restored": restored, "conflicts": len(conflicts), "failed": len(failed)}
			undone = len(failed) == 0
			if undone {
				if _, e := tx.ExecContext(ctx, "UPDATE caption_batches SET undone_at=?,undo_stats_json=? WHERE id=? AND undone_at IS NULL", t, encode(stats), batchID); e != nil {
					return e
				}
			} else {
				if _, e := tx.ExecContext(ctx, "UPDATE caption_batches SET undo_stats_json=? WHERE id=? AND undone_at IS NULL", encode(stats), batchID); e != nil {
					return e
				}
			}
			if restored > 0 {
				if _, e := tx.ExecContext(ctx, "UPDATE datasets SET updated_at=?,caption_revision=? WHERE id=?", t, nextVer, datasetID); e != nil {
					return e
				}
			}
			return nil
		})
	})
	if e != nil {
		s.finishJob(job, true)
		return nil, e
	}
	s.progress(job, restored, len(items))
	s.finishJob(job, !undone)
	if restored > 0 {
		s.publish(owner, batchID, "undo", restored)
	}
	return owner.project(Row{"batch_id": batchID, "undone": undone, "stats": stats, "conflicts": capReports(conflicts), "failed": capReports(failed)}), nil
}
