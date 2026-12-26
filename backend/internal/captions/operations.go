package captions

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"ldos/backend/internal/store"
)

type OpsOptions struct {
	AssetIDs         []string          `json:"asset_ids"`
	Ops              []Op              `json:"ops"`
	DryRun           bool              `json:"dry_run"`
	ExpectedVersions map[string]string `json:"expected_versions"`
	SampleLimit      int               `json:"sample_limit"`
}
type TaggerOptions struct {
	PreviewToken, ScoreDigest string
	InputUpdatedAt            any
	Tags                      map[string][]string
	Unavailable               map[string]string
	AssetIDs                  []string
	Mode                      string
	Params                    Row
	DryRun                    bool
	ExpectedVersions          map[string]string
	SampleLimit               int
}
type SyncToGalleryOptions struct {
	Track             string   `json:"-"`
	AssetIDs          []string `json:"asset_ids"`
	DryRun            bool     `json:"dry_run"`
	SampleLimit       int      `json:"sample_limit"`
	PreviewToken      string   `json:"preview_token"`
	ReviewPage        int      `json:"review_page"`
	ApprovedReviewIDs []string `json:"approved_review_ids"`
}
type planned struct {
	id                    string
	entry                 Annotation
	before, after, tagger []string
	change                string
}
type plan struct {
	total              int
	items              []planned
	skipped, conflicts []Row
	reportAll          bool
	taggerUpdatedAt    any
}

// A per-item review UI must know exactly which checked rows were not saved.
// Other batch previews still use a bounded sample of issues.
func (p plan) report(rows []Row) []Row {
	if p.reportAll {
		return rows
	}
	return capReports(rows)
}

type taggerProvenance struct {
	Contributed []string `json:"contributed"`
}

func editable(state string) bool { return state == "normal" || state == "blank" || state == "missing" }
func (s *Service) makePlan(ctx context.Context, owner captionOwner, ids []string, compute func(string, []string) []string, expected map[string]string) (plan, error) {
	entries, e := s.readForOwner(ctx, owner, ids)
	if e != nil {
		return plan{}, e
	}
	return planEntries(owner, ids, entries, compute, expected)
}

func planEntries(owner captionOwner, ids []string, entries map[string]Annotation, compute func(string, []string) []string, expected map[string]string) (plan, error) {
	p := plan{total: len(ids), items: []planned{}, skipped: []Row{}, conflicts: []Row{}}
	for _, id := range ids {
		a := entries[id]
		if !editable(a.State) {
			reason := a.Error
			if reason == "" {
				reason = a.State
			}
			p.skipped = append(p.skipped, Row{"asset_id": id, "reason": reason})
			continue
		}
		if v, ok := expected[id]; ok && v != a.DiskVersion {
			p.conflicts = append(p.conflicts, Row{"asset_id": id, "reason": "caption_version_conflict"})
			continue
		}
		before := owner.parts(TextValue(a.Content))
		after := compute(id, before)
		if owner.prose && len(after) > 0 && !validProse(after[0]) {
			return p, Fail(422, "invalid_prose", "描述必须为有效的 UTF-8 文本，单条不超过 1 MiB")
		}
		change := "unchanged"
		if !slices.Equal(before, after) {
			change = "changed"
			if len(before) == 0 {
				change = "new"
			}
		}
		p.items = append(p.items, planned{id: id, entry: a, before: before, after: after, change: change})
	}
	return p, nil
}
func TextValue(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
func diff(a, b []string) []string {
	out := []string{}
	for _, t := range a {
		if !slices.Contains(b, t) {
			out = append(out, t)
		}
	}
	return out
}
func capReports(rows []Row) []Row { return rows[:min(200, len(rows))] }
func (s *Service) execute(ctx context.Context, owner captionOwner, p plan, kind string, params Row, dry bool, sampleLimit int) (Row, error) {
	stats := map[string]int{"total": p.total, "changed": 0, "new": 0, "unchanged": 0, "skipped": len(p.skipped), "conflicts": len(p.conflicts), "written": 0, "failed": 0}
	samples := []Row{}
	writes := 0
	for _, v := range p.items {
		stats[v.change]++
		if v.change != "unchanged" {
			writes++
			if len(samples) < sampleLimit {
				samples = append(samples, Row{"asset_id": v.id, "change": v.change, "before": v.before, "after": v.after, "added": diff(v.after, v.before), "removed": diff(v.before, v.after)})
			}
		}
	}
	result := owner.project(Row{"dry_run": dry, "batch_id": nil, "stats": stats, "samples": samples, "skipped": p.report(p.skipped), "conflicts": p.report(p.conflicts), "failed": []Row{}})
	if dry || writes == 0 {
		return result, nil
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if !owner.source {
		return s.executeDatasetOverlay(ctx, owner, p, kind, params, stats, samples, writes)
	}
	batch := uuid.NewString()
	e := s.deps.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
		dataset, source := owner.batchIDs()
		_, e := tx.ExecContext(ctx, "INSERT INTO caption_batches(id,dataset_id,source_id,track,kind,params_json,stats_json,created_at,state) VALUES(?,?,?,?,?,?,?,?,'writing')", batch, dataset, source, owner.track(), kind, encode(params), encode(stats), now())
		if e != nil {
			return e
		}
		for _, v := range p.items {
			if v.change == "unchanged" && v.tagger == nil {
				continue
			}
			state, afterVersion, after := "planned", "", any(Format(v.after))
			if v.change == "unchanged" {
				state = "written"
				afterVersion = v.entry.DiskVersion
				after = v.entry.Content
			}
			var tags any
			if v.tagger != nil {
				tags = encode(taggerProvenance{Contributed: v.tagger})
			}
			_, e = tx.ExecContext(ctx, `INSERT INTO caption_batch_items(batch_id,asset_id,before_text,before_version,after_text,after_version,tagger_tags_json,write_state,before_bom) VALUES(?,?,?,?,?,?,?,?,?)`, batch, v.id, v.entry.Content, v.entry.DiskVersion, after, afterVersion, tags, state, v.entry.BOM)
			if e != nil {
				return e
			}
		}
		return ctx.Err()
	})
	if e != nil {
		return nil, e
	}
	job := "captions:" + batch
	s.job("captions.write", job, owner, writes)
	failed := []Row{}
	conflicts := slices.Clone(p.conflicts)
	done := 0
	for _, v := range p.items {
		if v.change == "unchanged" {
			continue
		}
		if e = ctx.Err(); e != nil {
			s.finishJob(job, true)
			return nil, e
		}
		e = s.withJournalItem(ctx, owner, batch, v.id, "planned", func() error {
			text := Format(v.after)
			saved, err := s.deps.WriteAnnotation(ctx, v.id, &text, AnnotationWrite{Track: owner.track(), TXTVersion: v.entry.TXTVersion, DiskVersion: v.entry.DiskVersion})
			if err == nil {
				if err = s.markWritten(ctx, batch, v.id, saved.DiskVersion); err != nil {
					return err
				}
				stats["written"]++
				return nil
			}
			category, reason := failureReason(err)
			r := Row{"asset_id": v.id, "reason": reason}
			if category == "conflicts" {
				// A definitive CAS rejection is not an interrupted write. Clear the
				// intent even if the request was cancelled after receiving the rejection.
				if err = s.discardPlanned(context.WithoutCancel(ctx), batch, v.id); err != nil {
					return err
				}
				conflicts = append(conflicts, r)
			} else {
				failed = append(failed, r)
			}
			return nil
		})
		if e != nil {
			s.finishJob(job, true)
			return nil, e
		}
		done++
		s.progress(job, done, writes)
	}
	claimed, e := s.settle(ctx, owner, batch)
	if e != nil {
		s.finishJob(job, true)
		return nil, e
	}
	stats["written"] += claimed
	stats["conflicts"] = len(conflicts)
	stats["failed"] = len(failed)
	pending, e := s.deps.Store.QueryRows(ctx, "SELECT asset_id FROM caption_batch_items WHERE batch_id=? AND write_state='planned'", batch)
	if e != nil {
		s.finishJob(job, true)
		return nil, e
	}
	if stats["written"] > 0 || len(pending) > 0 {
		state := "complete"
		if len(pending) > 0 {
			state = "writing"
		}
		e = s.write(ctx, "UPDATE caption_batches SET stats_json=?,state=? WHERE id=?", encode(stats), state, batch)
	} else {
		e = s.write(ctx, "DELETE FROM caption_batches WHERE id=?", batch)
	}
	if e == nil && stats["written"] > 0 {
		result["batch_id"] = batch
		s.publish(owner, batch, kind, stats["written"])
	}
	s.finishJob(job, len(failed) > 0 || e != nil)
	if e != nil {
		return nil, e
	}
	result["conflicts"] = capReports(conflicts)
	result["failed"] = capReports(failed)
	return result, nil
}
func (s *Service) executeDatasetOverlay(ctx context.Context, owner captionOwner, p plan, kind string, params Row, stats map[string]int, samples []Row, writes int) (Row, error) {
	datasetID := owner.id
	batch := uuid.NewString()
	job := "captions:" + batch
	s.job("captions.write", job, owner, writes)
	conflicts := slices.Clone(p.conflicts)
	type recordedItem struct {
		assetID, beforeVersion, afterVersion string
		beforeText, afterText, tags          any
		beforeBOM                            bool
	}
	var recorded []recordedItem
	e := s.deps.Store.WithDatasetDeletionLock(ctx, datasetID, func() error {
		return s.deps.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
			if e := ctx.Err(); e != nil {
				return e
			}
			dsRow, e := store.QueryRowTx(ctx, tx, "SELECT id,caption_revision,updated_at FROM datasets WHERE id=? AND lifecycle_state='active'", datasetID)
			if e != nil {
				return e
			}
			if dsRow == nil {
				return Fail(404, "dataset_not_found", "数据集不存在")
			}
			if kind == "from_tagger" && dsRow["updated_at"] != p.taggerUpdatedAt {
				return TaggerPreviewChanged()
			}
			t := now()
			// Allocate per transaction so undoing a first edit and recreating the
			// overlay can never reissue a stale editor's version.
			nextVer := Number(dsRow["caption_revision"]) + 1
			for _, v := range p.items {
				if v.change == "unchanged" && v.tagger == nil {
					continue
				}
				cur, e := store.QueryRowTx(ctx, tx, "SELECT caption_text,row_version,last_tagger_contrib_json FROM dataset_captions WHERE dataset_id=? AND asset_id=? AND track=?", datasetID, v.id, owner.track())
				if e != nil {
					return e
				}
				hasRow := cur != nil
				curRowVer := int64(0)
				if hasRow {
					curRowVer = Number(cur["row_version"])
				}
				if hasRow != v.entry.Overlay || (hasRow && owner.overlayVersion(curRowVer) != v.entry.DiskVersion) {
					if kind == "from_tagger" {
						return TaggerPreviewChanged()
					}
					conflicts = append(conflicts, Row{"asset_id": v.id, "reason": "caption_version_conflict"})
					continue
				}
				var tagsJSON any
				if v.tagger != nil {
					tagsJSON = encode(taggerProvenance{Contributed: v.tagger})
				}
				if v.change == "unchanged" {
					if hasRow && v.tagger != nil {
						if _, e := tx.ExecContext(ctx, "UPDATE dataset_captions SET last_tagger_contrib_json=?,updated_at=? WHERE dataset_id=? AND asset_id=? AND track='tags'", encode(v.tagger), t, datasetID, v.id); e != nil {
							return e
						}
					}
					recorded = append(recorded, recordedItem{
						assetID: v.id, beforeText: v.entry.Content, beforeVersion: v.entry.DiskVersion,
						afterText: v.entry.Content, afterVersion: v.entry.DiskVersion, tags: tagsJSON, beforeBOM: v.entry.BOM,
					})
					continue
				}
				afterVersion := owner.overlayVersion(nextVer)
				afterText := Format(v.after)
				contrib := "[]"
				if hasRow && Text(cur["last_tagger_contrib_json"]) != "" {
					contrib = Text(cur["last_tagger_contrib_json"])
				}
				if v.tagger != nil {
					contrib = encode(v.tagger)
				}
				// Only the first private edit captures the original. Later edits must not
				// silently accept an intervening change on disk.
				_, e = tx.ExecContext(ctx, `INSERT INTO dataset_captions(dataset_id,asset_id,track,caption_text,row_version,last_tagger_contrib_json,updated_at,base_disk_version,base_target_path)
					VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(dataset_id,asset_id,track) DO UPDATE SET
					caption_text=excluded.caption_text,row_version=excluded.row_version,last_tagger_contrib_json=excluded.last_tagger_contrib_json,updated_at=excluded.updated_at`,
					datasetID, v.id, owner.track(), afterText, nextVer, contrib, t, strings.TrimPrefix(v.entry.DiskVersion, "base:"), v.entry.TargetPath)
				if e != nil {
					return e
				}
				recorded = append(recorded, recordedItem{
					assetID: v.id, beforeText: v.entry.Content, beforeVersion: v.entry.DiskVersion,
					afterText: afterText, afterVersion: afterVersion, tags: tagsJSON, beforeBOM: v.entry.BOM,
				})
				stats["written"]++
			}
			stats["conflicts"] = len(conflicts)
			if stats["written"] == 0 {
				return nil
			}
			if _, e := tx.ExecContext(ctx, "INSERT INTO caption_batches(id,dataset_id,track,kind,params_json,stats_json,created_at,state) VALUES(?,?,?,?,?,?,?,'complete')", batch, datasetID, owner.track(), kind, encode(params), encode(stats), t); e != nil {
				return e
			}
			for _, item := range recorded {
				if _, e := tx.ExecContext(ctx, `INSERT INTO caption_batch_items(batch_id,asset_id,before_text,before_version,after_text,after_version,tagger_tags_json,write_state,before_bom) VALUES(?,?,?,?,?,?,?,'written',?)`, batch, item.assetID, item.beforeText, item.beforeVersion, item.afterText, item.afterVersion, item.tags, item.beforeBOM); e != nil {
					return e
				}
			}
			_, e = tx.ExecContext(ctx, "UPDATE datasets SET updated_at=?,caption_revision=? WHERE id=?", t, nextVer, datasetID)
			return e
		})
	})
	if e != nil {
		s.finishJob(job, true)
		return nil, e
	}
	s.progress(job, stats["written"], writes)
	var batchOut any
	if stats["written"] > 0 {
		batchOut = batch
		s.publish(owner, batch, kind, stats["written"])
	}
	s.finishJob(job, false)
	return owner.project(Row{"dry_run": false, "batch_id": batchOut, "stats": stats, "samples": samples, "skipped": p.report(p.skipped), "conflicts": p.report(conflicts), "failed": []Row{}}), nil
}
func (s *Service) RunOps(ctx context.Context, id string, o OpsOptions) (Row, error) {
	return s.runOps(ctx, captionOwner{id: id}, o)
}
func (s *Service) runOps(ctx context.Context, owner captionOwner, o OpsOptions) (Row, error) {
	if e := ValidateIDs(o.AssetIDs, 1, 50000); e != nil {
		return nil, e
	}
	if e := ValidateOps(o.Ops); e != nil {
		return nil, e
	}
	if o.SampleLimit < 0 || o.SampleLimit > 200 {
		return nil, Fail(422, "validation_error", "sample_limit 无效")
	}
	for _, v := range o.ExpectedVersions {
		if v == "" || len(v) > 128 {
			return nil, Fail(422, "validation_error", "版本无效")
		}
	}
	ctx, done, e := s.begin(ctx)
	if e != nil {
		return nil, e
	}
	defer done()
	return withCaptionOwner(ctx, s, owner, func(ctx context.Context) (Row, error) {
		trigger, ids, e := s.selectForOwner(ctx, owner, o.AssetIDs)
		if e != nil {
			return nil, e
		}
		p, e := s.makePlan(ctx, owner, ids, func(_ string, b []string) []string { return ApplyOps(b, o.Ops, trigger) }, o.ExpectedVersions)
		if e != nil {
			return nil, e
		}
		return s.execute(ctx, owner, p, "ops", Row{"ops": o.Ops, "asset_count": len(ids)}, o.DryRun, o.SampleLimit)
	})
}
func (s *Service) Edit(ctx context.Context, id, asset, text, expected string) (Row, error) {
	return s.edit(ctx, captionOwner{id: id}, asset, text, expected)
}
func (s *Service) edit(ctx context.Context, owner captionOwner, asset, text, expected string) (Row, error) {
	if expected == "" || len(expected) > 128 || (owner.prose && !validProse(text)) || (!owner.prose && (utf8.RuneCountInString(text) > 1000000 || !utf8.ValidString(text))) {
		return nil, Fail(422, "validation_error", "caption 或版本无效")
	}
	ctx, done, e := s.begin(ctx)
	if e != nil {
		return nil, e
	}
	defer done()
	return withCaptionOwner(ctx, s, owner, func(ctx context.Context) (Row, error) {
		return s.editLocked(ctx, owner, asset, text, expected)
	})
}
func (s *Service) editLocked(ctx context.Context, owner captionOwner, asset, text, expected string) (Row, error) {
	_, ids, e := s.selectForOwner(ctx, owner, []string{asset})
	if e != nil {
		return nil, e
	}
	p, e := s.makePlan(ctx, owner, ids, func(_ string, _ []string) []string { return owner.parts(text) }, map[string]string{asset: expected})
	if e != nil {
		return nil, e
	}
	if len(p.skipped) > 0 {
		return nil, &Error{422, "caption_not_editable", "caption 当前不能编辑", p.skipped[0]}
	}
	result, e := s.execute(ctx, owner, p, "edit", Row{"asset_id": asset}, false, 1)
	if e != nil {
		return nil, e
	}
	if len(result["conflicts"].([]Row)) > 0 {
		return nil, Fail(409, "caption_version_conflict", "caption 已被其他操作修改")
	}
	if failed := result["failed"].([]Row); len(failed) > 0 {
		return nil, Fail(409, Text(failed[0]["reason"]), "caption 写入失败")
	}
	entries, e := s.readForOwner(ctx, owner, ids)
	if e != nil {
		return nil, e
	}
	return Row{"batch_id": result["batch_id"], "caption": owner.entryProjection(entries[asset])}, nil
}
func (owner captionOwner) entryProjection(a Annotation) Row {
	tags := []string{}
	if !owner.prose {
		tags = Parse(TextValue(a.Content))
	}
	return Row{"asset_id": a.AssetID, "state": a.State, "text": TextValue(a.Content), "tags": tags, "version": a.DiskVersion, "overlay": a.Overlay}
}
func TaggerPreviewChanged() error {
	return Fail(409, "tagger_preview_changed", "打标结果或标注已变化，请重新预览后再写入")
}

func (s *Service) ApplyTagger(ctx context.Context, id string, o TaggerOptions) (Row, error) {
	if o.Mode != "merge" && o.Mode != "overwrite" && o.Mode != "fill_empty" {
		return nil, Fail(422, "invalid_caption_mode", "未知 caption 模式")
	}
	if o.SampleLimit < 0 || o.SampleLimit > 200 {
		return nil, Fail(422, "validation_error", "sample_limit 无效")
	}
	for _, v := range o.ExpectedVersions {
		if v == "" || len(v) > 128 {
			return nil, Fail(422, "validation_error", "版本无效")
		}
	}
	ctx, done, e := s.begin(ctx)
	if e != nil {
		return nil, e
	}
	defer done()
	unlock := s.lock(id)
	defer unlock()
	d, e := s.dataset(ctx, id)
	if e != nil {
		return nil, e
	}
	if !o.DryRun && (o.PreviewToken == "" || o.InputUpdatedAt != nil && o.InputUpdatedAt != d["updated_at"]) {
		return nil, TaggerPreviewChanged()
	}
	ids, e := s.selectDatasetIDs(ctx, id, o.AssetIDs)
	if e != nil {
		if api, ok := e.(*Error); !o.DryRun && ok && api.Code == "caption_asset_not_in_stage" {
			return nil, TaggerPreviewChanged()
		}
		return nil, e
	}
	previous := map[string][]string{}
	if o.Mode == "merge" {
		rows, e := s.deps.Store.QueryRows(ctx, `SELECT i.asset_id,i.tagger_tags_json FROM caption_batch_items i JOIN caption_batches b ON b.id=i.batch_id WHERE b.dataset_id=? AND b.kind='from_tagger' AND b.undone_at IS NULL AND i.tagger_tags_json IS NOT NULL AND i.write_state='written' AND i.undo_state IS NULL ORDER BY b.created_at,b.rowid`, id)
		if e != nil {
			return nil, e
		}
		for _, r := range rows {
			var provenance taggerProvenance
			aid := Text(r["asset_id"])
			if json.Unmarshal([]byte(Text(r["tagger_tags_json"])), &provenance) == nil {
				previous[aid] = provenance.Contributed
			} else {
				// Legacy arrays recorded model hits, not proven contributions.
				delete(previous, aid)
			}
		}
	}
	available := []string{}
	missing := []Row{}
	for _, aid := range ids {
		if _, ok := o.Tags[aid]; ok {
			available = append(available, aid)
		} else {
			reason := o.Unavailable[aid]
			if reason == "" {
				reason = "no_tagger_result"
			}
			missing = append(missing, Row{"asset_id": aid, "reason": reason})
		}
	}
	owner := captionOwner{id: id}
	entries, e := s.readForOwner(ctx, owner, ids)
	if e != nil {
		return nil, e
	}
	p, e := planEntries(owner, available, entries, func(aid string, b []string) []string {
		return MergeTagger(b, o.Tags[aid], previous[aid], o.Mode, Text(d["trigger_word"]))
	}, o.ExpectedVersions)
	if e != nil {
		return nil, e
	}
	p.total = len(ids)
	p.skipped = append(missing, p.skipped...)
	for i := range p.items {
		v := &p.items[i]
		if o.Mode != "merge" && v.change == "unchanged" {
			continue
		}
		v.tagger = taggerContributions(v.before, o.Tags[v.id], previous[v.id], o.Mode, Text(d["trigger_word"]))
	}
	params := Row{}
	for k, v := range o.Params {
		params[k] = v
	}
	params["mode"] = o.Mode
	params["asset_count"] = len(ids)
	// Sign the same plan that will execute under the dataset lock. Include
	// missing scores, skipped rows and conflicts, never just the diff sample.
	h := sha256.New()
	enc := json.NewEncoder(h)
	if e := enc.Encode([]any{id, d["trigger_word"], d["caption_revision"], o.ScoreDigest, params, o.ExpectedVersions, p.skipped, p.conflicts}); e != nil {
		return nil, e
	}
	for _, aid := range ids {
		a := entries[aid]
		if e := enc.Encode([]any{aid, a.State, a.DiskVersion, a.TXTVersion, a.TargetPath, o.Tags[aid], previous[aid]}); e != nil {
			return nil, e
		}
	}
	for _, v := range p.items {
		if e := enc.Encode([]any{v.id, v.before, v.after, v.tagger}); e != nil {
			return nil, e
		}
	}
	token := hex.EncodeToString(h.Sum(nil))
	if !o.DryRun && o.PreviewToken != token {
		return nil, TaggerPreviewChanged()
	}
	p.taggerUpdatedAt = d["updated_at"]
	result, e := s.execute(ctx, owner, p, "from_tagger", params, o.DryRun, o.SampleLimit)
	if e == nil && o.DryRun {
		result["preview_token"] = token
	}
	return result, e
}

// Review is independent of the ordinary diff sample, including when sample_limit=0.
const syncReviewPageSize = 6

func syncReviewReason(overlay Row, disk Annotation) string {
	switch {
	case Text(overlay["base_disk_version"]) == "":
		return "unknown_base"
	case Text(overlay["base_target_path"]) != disk.TargetPath:
		return "target_changed"
	case Text(overlay["base_disk_version"]) != disk.DiskVersion:
		return "disk_changed"
	}
	return ""
}

func (s *Service) SyncToGallery(ctx context.Context, id string, o SyncToGalleryOptions) (Row, error) {
	if o.Track != "" && o.Track != "tags" && o.Track != "prose" {
		return nil, Fail(422, "validation_error", "无效的标注类型")
	}
	if o.AssetIDs != nil {
		if e := ValidateIDs(o.AssetIDs, 1, 50000); e != nil {
			return nil, e
		}
	}
	if o.SampleLimit < 0 || o.SampleLimit > 200 {
		return nil, Fail(422, "validation_error", "sample_limit 无效")
	}
	if o.ReviewPage < 0 || (o.ReviewPage != 0 && (!o.DryRun || o.PreviewToken == "")) || (o.DryRun && len(o.ApprovedReviewIDs) != 0) {
		return nil, Fail(422, "validation_error", "复核分页或确认参数无效")
	}
	if e := ValidateIDs(o.ApprovedReviewIDs, 0, 50000); e != nil {
		return nil, e
	}
	approved := make(map[string]bool, len(o.ApprovedReviewIDs))
	for _, aid := range o.ApprovedReviewIDs {
		approved[aid] = true
	}
	ctx, done, e := s.begin(ctx)
	if e != nil {
		return nil, e
	}
	defer done()
	unlock := s.lock(id)
	defer unlock()
	if _, e := s.dataset(ctx, id); e != nil {
		return nil, e
	}
	ids, e := s.selectDatasetIDs(ctx, id, o.AssetIDs)
	if e != nil {
		return nil, e
	}
	owner := captionOwner{id: id, prose: o.Track == "prose"}
	overlays, e := s.readOverlayRows(ctx, owner, ids)
	if e != nil {
		return nil, e
	}
	overlayIDs := []string{}
	for _, aid := range ids {
		if _, ok := overlays[aid]; ok {
			overlayIDs = append(overlayIDs, aid)
		}
	}
	diskEntries, e := s.read(ctx, overlayIDs, owner.track())
	if e != nil {
		return nil, e
	}
	stats := map[string]int{"total": len(ids), "overlay": len(overlayIDs), "changed": 0, "new": 0, "unchanged": len(ids) - len(overlayIDs), "skipped": 0, "conflicts": 0, "written": 0, "failed": 0}
	samples := []Row{}
	skipped := []Row{}
	type writeTask struct {
		aid  string
		disk Annotation
		text string
	}
	tasks := []writeTask{}
	review := []Row{}
	reviewTotal := 0
	// Bind confirmation to both sides of the preview, including files outside the sample.
	h := sha256.New()
	enc := json.NewEncoder(h)
	enc.Encode([]string{id, owner.track()})
	for _, aid := range overlayIDs {
		ov := overlays[aid]
		ovText := Text(ov["caption_text"])
		disk := diskEntries[aid]
		reason := syncReviewReason(ov, disk)
		enc.Encode([]any{aid, Number(ov["row_version"]), disk.State, disk.TXTVersion, disk.DiskVersion, disk.TargetPath, reason})
		if !editable(disk.State) {
			reason := disk.Error
			if reason == "" {
				reason = disk.State
			}
			skipped = append(skipped, Row{"asset_id": aid, "reason": reason})
			stats["skipped"]++
			continue
		}
		if disk.Content != nil && *disk.Content == ovText {
			stats["unchanged"]++
			continue
		}
		if reason != "" {
			if o.DryRun && reviewTotal/syncReviewPageSize == o.ReviewPage {
				review = append(review, Row{"asset_id": aid, "reason": reason, "target_path": disk.TargetPath, "before": disk.Content, "after": ovText})
			}
			reviewTotal++
			if !approved[aid] {
				skipped = append(skipped, Row{"asset_id": aid, "reason": reason})
				stats["skipped"]++
				continue
			}
			delete(approved, aid)
		}
		change := "changed"
		if disk.Content == nil {
			change = "new"
		}
		stats[change]++
		if len(samples) < o.SampleLimit {
			before := owner.parts(TextValue(disk.Content))
			after := owner.parts(ovText)
			samples = append(samples, Row{"asset_id": aid, "change": change, "before": before, "after": after, "added": diff(after, before), "removed": diff(before, after)})
		}
		tasks = append(tasks, writeTask{aid: aid, disk: disk, text: ovText})
	}
	token := hex.EncodeToString(h.Sum(nil))
	if (!o.DryRun || o.PreviewToken != "") && token != o.PreviewToken {
		return nil, Fail(409, "sync_preview_changed", "数据集或图库标注已变化，请重新预览后再写回")
	}
	if len(approved) != 0 || (o.ReviewPage != 0 && len(review) == 0) {
		return nil, Fail(422, "validation_error", "复核项不在本次预览中")
	}
	if o.DryRun || len(tasks) == 0 {
		result := owner.project(Row{"dry_run": o.DryRun, "preview_token": token, "stats": stats, "samples": samples, "skipped": capReports(skipped), "conflicts": []Row{}, "failed": []Row{}})
		if o.DryRun {
			if reviewTotal != 0 {
				result["review"] = Row{"items": review, "total": reviewTotal, "page": o.ReviewPage, "pages": (reviewTotal + syncReviewPageSize - 1) / syncReviewPageSize}
			}
			dirs := make([]string, 0, len(tasks))
			for _, task := range tasks {
				dirs = append(dirs, filepath.Dir(task.disk.TargetPath))
			}
			slices.Sort(dirs)
			result["target_directories"] = slices.Compact(dirs)
		}
		return result, nil
	}
	conflicts := []Row{}
	failed := []Row{}
	for _, task := range tasks {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		e = s.deps.Store.WithDatasetDeletionLock(ctx, id, func() error {
			dsRow, err := s.deps.Store.QueryRow(ctx, "SELECT id FROM datasets WHERE id=? AND lifecycle_state='active'", id)
			if err != nil {
				return err
			}
			if dsRow == nil {
				return Fail(404, "dataset_not_found", "数据集不存在")
			}
			textCopy := task.text
			saved, err := s.deps.WriteAnnotation(ctx, task.aid, &textCopy, AnnotationWrite{Track: owner.track(), TargetPath: task.disk.TargetPath, TXTVersion: task.disk.TXTVersion, DiskVersion: task.disk.DiskVersion, BOM: task.disk.BOM})
			if err == nil {
				// Never adopt a third-party edit observed during the post-write read.
				if saved.Content == nil || *saved.Content != task.text {
					conflicts = append(conflicts, Row{"asset_id": task.aid, "reason": "txt_disk_conflict"})
					return nil
				}
				stats["written"]++
				return s.write(ctx, "UPDATE dataset_captions SET base_disk_version=?,base_target_path=? WHERE dataset_id=? AND asset_id=? AND track=?",
					saved.DiskVersion, task.disk.TargetPath, id, task.aid, owner.track())
			}
			category, reason := failureReason(err)
			rep := Row{"asset_id": task.aid, "reason": reason}
			if category == "conflicts" {
				conflicts = append(conflicts, rep)
			} else {
				failed = append(failed, rep)
			}
			return nil
		})
		if e != nil {
			return nil, e
		}
	}
	stats["conflicts"] = len(conflicts)
	stats["failed"] = len(failed)
	if stats["written"] > 0 {
		s.publish(owner, "", "sync_to_gallery", stats["written"])
	}
	return owner.project(Row{"dry_run": false, "preview_token": token, "stats": stats, "samples": samples, "skipped": capReports(skipped), "conflicts": capReports(conflicts), "failed": capReports(failed)}), nil
}
func (s *Service) Listing(ctx context.Context, id string) (string, []byte, error) {
	return s.datasetListing(ctx, captionOwner{id: id})
}

func (s *Service) datasetListing(ctx context.Context, owner captionOwner) (string, []byte, error) {
	id := owner.id
	d, e := s.dataset(ctx, id)
	if e != nil {
		return "", nil, e
	}
	members, e := s.deps.StageInput(ctx, id, "export")
	if e != nil {
		return "", nil, e
	}
	return s.listingSnapshot(ctx, owner, Text(d["trigger_word"]), members)
}

func (s *Service) sourceListing(ctx context.Context, owner captionOwner, directory string) (etag string, body []byte, err error) {
	source := owner.id
	ctx, done, e := s.begin(ctx)
	if e != nil {
		return "", nil, e
	}
	defer done()
	err = s.deps.WithSources(ctx, []string{source}, func(ctx context.Context) error {
		members, e := s.sourceMembers(ctx, source, directory)
		if e != nil {
			return e
		}
		etag, body, e = s.listingSnapshot(ctx, owner, "", members)
		return e
	})
	return
}

func (s *Service) listingSnapshot(ctx context.Context, owner captionOwner, trigger string, members []Row) (string, []byte, error) {
	ids := []string{}
	for _, r := range members {
		ids = append(ids, Text(r["asset_id"]))
	}
	entries, e := s.readForOwner(ctx, owner, ids)
	if e != nil {
		return "", nil, e
	}
	items := []Row{}
	for _, r := range members {
		p := owner.entryProjection(entries[Text(r["asset_id"])])
		p["name"] = r["name"]
		if !owner.source && Text(r["image_version_id"]) != "" {
			p["image_version_id"] = r["image_version_id"]
		}
		items = append(items, p)
	}
	payload := owner.project(Row{"trigger_word": trigger, "items": items})
	body, e := json.Marshal(payload)
	if e != nil {
		return "", nil, e
	}
	hash := sha256.Sum256(body)
	etag := "\"" + hex.EncodeToString(hash[:20]) + "\""
	payload["etag"] = etag
	body, e = json.Marshal(payload)
	return etag, body, e
}
