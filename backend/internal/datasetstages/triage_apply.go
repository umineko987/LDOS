package datasetstages

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"

	"github.com/google/uuid"
	"ldos/backend/internal/captions"
)

type GroupDecision struct {
	GroupID string   `json:"group_id"`
	Keep    []string `json:"keep"`
}
type undoDecision struct {
	Decision         string  `json:"decision"`
	Reason           string  `json:"reason"`
	PreviousDecision *string `json:"previous_decision"`
	PreviousReason   string  `json:"previous_reason"`
	CreatedAt        float64 `json:"created_at"`
	UpdatedAt        float64 `json:"updated_at"`
}
type undoImage struct {
	Disposition       string `json:"disposition"`
	FinalRelativePath string `json:"final_relative_path"`
	Error             string `json:"error"`
}
type undoGroup struct {
	ID        string                   `json:"id"`
	Automatic bool                     `json:"automatic"`
	Decided   bool                     `json:"decided"`
	Selected  []string                 `json:"selected"`
	Images    map[string]undoImage     `json:"images"`
	Decisions map[string]*undoDecision `json:"decisions"`
}
type undoBatch struct {
	ID, RunID string
	Groups    []undoGroup
}
type groupPlan struct {
	group  Row
	images []Row
	keep   []string
}

func floatValue(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int64:
		return float64(n)
	case int:
		return float64(n)
	case json.Number:
		f, _ := n.Float64()
		return f
	}
	return 0
}
func toUndoDecision(r Row) *undoDecision {
	if r == nil {
		return nil
	}
	var prev *string
	if r["previous_decision"] != nil {
		v := text(r["previous_decision"])
		prev = &v
	}
	return &undoDecision{
		Decision:         text(r["decision"]),
		Reason:           text(r["reason"]),
		PreviousDecision: prev,
		PreviousReason:   text(r["previous_reason"]),
		CreatedAt:        floatValue(r["created_at"]),
		UpdatedAt:        floatValue(r["updated_at"]),
	}
}
func (s *Service) clearUndoBatches(ctx context.Context, id, stage string) error {
	return s.exec(ctx, "DELETE FROM dataset_triage_undo_batches WHERE dataset_id=? AND stage=?", id, stage)
}
func (s *Service) pushUndoBatch(ctx context.Context, id, stage string, b *undoBatch) error {
	raw, e := json.Marshal(b.Groups)
	if e != nil {
		return e
	}
	t := now()
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, e := tx.ExecContext(ctx, "INSERT INTO dataset_triage_undo_batches(id,dataset_id,stage,run_id,groups_json,created_at) VALUES(?,?,?,?,?,?)", b.ID, id, stage, b.RunID, string(raw), t); e != nil {
			return e
		}
		_, e := tx.ExecContext(ctx, "DELETE FROM dataset_triage_undo_batches WHERE dataset_id=? AND stage=? AND id NOT IN (SELECT id FROM dataset_triage_undo_batches WHERE dataset_id=? AND stage=? ORDER BY created_at DESC,rowid DESC LIMIT 50)", id, stage, id, stage)
		return e
	})
}
func (s *Service) latestUndoBatch(ctx context.Context, id, stage string) (*undoBatch, error) {
	r, e := s.deps.Store.QueryRow(ctx, "SELECT id,run_id,groups_json FROM dataset_triage_undo_batches WHERE dataset_id=? AND stage=? ORDER BY created_at DESC,rowid DESC LIMIT 1", id, stage)
	if e != nil || r == nil {
		return nil, e
	}
	var groups []undoGroup
	if e := json.Unmarshal([]byte(text(r["groups_json"])), &groups); e != nil {
		return nil, e
	}
	return &undoBatch{ID: text(r["id"]), RunID: text(r["run_id"]), Groups: groups}, nil
}
func (s *Service) undoBatchIDs(ctx context.Context, id, stage, runID string) ([]string, error) {
	rows, e := s.deps.Store.QueryRows(ctx, "SELECT id FROM dataset_triage_undo_batches WHERE dataset_id=? AND stage=? AND run_id=? ORDER BY created_at ASC,rowid ASC", id, stage, runID)
	if e != nil {
		return nil, e
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, text(r["id"]))
	}
	return out, nil
}

func (s *Service) adopt(ctx context.Context, reviewID, groupID string, keep []string, automatic bool) error {
	if s.deps.Reviews.Adopt == nil {
		return fail(503, "reviews_unavailable", "审核服务未接入")
	}
	r, e := s.review(ctx, reviewID)
	if e != nil {
		return e
	}
	if r == nil {
		return fail(409, "stage_triage_expired", "分组已失效")
	}
	_, e = s.deps.Reviews.Adopt(ctx, reviewID, groupID, keep, number(r["version"]), automatic)
	return e
}
func (s *Service) Apply(ctx context.Context, id, stage, runID string, groups []GroupDecision) (Row, error) {
	if runID == "" || len(runID) > 128 || len(groups) < 1 || len(groups) > 200 {
		return nil, fail(422, "validation_error", "run_id 或分组数量无效")
	}
	seen := map[string]bool{}
	for _, g := range groups {
		if g.GroupID == "" || len(g.GroupID) > 200 {
			return nil, fail(422, "validation_error", "group_id 无效")
		}
		if seen[g.GroupID] {
			return nil, &Error{Status: 422, Code: "triage_group_duplicate", Message: "同一组重复出现", Details: Row{"group_id": g.GroupID}}
		}
		seen[g.GroupID] = true
		if e := captions.ValidateIDs(g.Keep, 0, 500); e != nil {
			return nil, e
		}
	}
	ctx, done, e := s.begin(ctx)
	if e != nil {
		return nil, e
	}
	defer done()
	s.triage.Lock()
	defer s.triage.Unlock()
	run, _, e := s.contextLocked(ctx, id, stage, runID)
	if e != nil {
		return nil, e
	}
	rid := text(run["ref_id"])
	findingRows, e := s.deps.Store.QueryRows(ctx, "SELECT asset_id FROM dataset_run_findings WHERE run_id=? AND recommended=0", runID)
	if e != nil {
		return nil, e
	}
	autoFindings := map[string]bool{}
	for _, r := range findingRows {
		autoFindings[text(r["asset_id"])] = true
	}
	plans := []groupPlan{}
	for _, g := range groups {
		r, e := s.deps.Store.QueryRow(ctx, "SELECT * FROM gallery_review_groups WHERE review_id=? AND id=?", rid, g.GroupID)
		if e != nil {
			return nil, e
		}
		if r == nil {
			return nil, &Error{Status: 404, Code: "triage_group_not_found", Message: "分组不存在", Details: Row{"group_id": g.GroupID}}
		}
		images, e := s.groupImages(ctx, rid, g.GroupID)
		if e != nil {
			return nil, e
		}
		known := map[string]bool{}
		for _, image := range images {
			known[text(image["id"])] = true
		}
		keep := captions.Dedupe(g.Keep)
		for _, aid := range keep {
			if !known[aid] {
				return nil, &Error{Status: 422, Code: "triage_asset_not_in_group", Message: "保留的图不在这一组里", Details: Row{"group_id": g.GroupID, "asset_ids": []string{aid}}}
			}
		}
		plans = append(plans, groupPlan{r, images, keep})
	}
	kept, rejected := []string{}, []string{}
	failed := []Row{}
	entries := []undoGroup{}
	var batchError any
	for _, p := range plans {
		if e = ctx.Err(); e != nil {
			batchError = Row{"group_id": p.group["id"], "code": "triage_group_rejected", "message": "操作已取消"}
			break
		}
		gid := text(p.group["id"])
		auto := strings.HasPrefix(text(p.group["kind"]), "auto_")
		all, e := s.decisions(ctx, id, stage)
		if e != nil {
			return nil, e
		}
		old := map[string]*undoDecision{}
		images := make(map[string]undoImage, len(p.images))
		selected := []string{}
		for _, i := range p.images {
			aid := text(i["id"])
			old[aid] = toUndoDecision(all[aid])
			images[aid] = undoImage{text(i["disposition"]), text(i["final_relative_path"]), text(i["error"])}
			if truth(i["selected"]) {
				selected = append(selected, aid)
			}
		}
		if e = s.adopt(ctx, rid, gid, p.keep, auto); e != nil {
			batchError = Row{"group_id": gid, "code": "triage_group_rejected", "message": e.Error()}
			break
		}
		entry := undoGroup{ID: gid, Automatic: auto, Decided: truth(p.group["decided"]), Selected: selected, Images: images, Decisions: old}
		entries = append(entries, entry)
		// Project actual settled dispositions, including per-file failures.
		settled, e := s.groupImages(ctx, rid, gid)
		if e != nil {
			return nil, e
		}
		e = s.write(ctx, func(tx *sql.Tx) error {
			for _, i := range settled {
				aid := text(i["id"])
				switch text(i["disposition"]) {
				case "kept":
					if e := setDecision(ctx, tx, id, stage, aid, "approve", "triage"); e != nil {
						return e
					}
					kept = append(kept, aid)
				case "rejected":
					if auto && autoFindings[aid] {
						// Asset is already auto-excluded by the active run's findings;
						// only remove a prior user override instead of writing a sticky user row.
						if old[aid] != nil {
							if _, e := tx.ExecContext(ctx, "DELETE FROM dataset_decisions WHERE dataset_id=? AND stage=? AND asset_id=?", id, stage, aid); e != nil {
								return e
							}
							if _, e := tx.ExecContext(ctx, "UPDATE datasets SET updated_at=? WHERE id=?", now(), id); e != nil {
								return e
							}
						}
					} else {
						reason := "triage"
						if prev := old[aid]; auto && prev != nil && prev.Decision == "exclude" {
							reason = prev.Reason
						}
						if e := setDecision(ctx, tx, id, stage, aid, "exclude", reason); e != nil {
							return e
						}
					}
					rejected = append(rejected, aid)
				case "failed":
					failed = append(failed, Row{"asset_id": aid, "error": text(i["error"])})
				}
			}
			return nil
		})
		if e != nil {
			batchError = Row{"group_id": gid, "code": "triage_group_rejected", "message": e.Error()}
			break
		}
	}
	var batchID any
	if len(entries) > 0 {
		b := &undoBatch{ID: uuid.NewString(), RunID: runID, Groups: entries}
		batchID = b.ID
		if e = s.pushUndoBatch(context.WithoutCancel(ctx), id, stage, b); e != nil {
			return nil, e
		}
		s.publishStage(run)
		s.publishDataset(id)
	}
	summary, e := s.summaryLocked(context.WithoutCancel(ctx), id, stage)
	return Row{"batch_id": batchID, "applied_groups": len(entries), "kept": kept, "rejected": rejected, "failed": failed, "error": batchError, "summary": summary}, e
}
func (s *Service) Undo(ctx context.Context, id, stage, batchID string) (Row, error) {
	ctx, done, e := s.begin(ctx)
	if e != nil {
		return nil, e
	}
	defer done()
	s.triage.Lock()
	defer s.triage.Unlock()
	run, review, e := s.contextLocked(ctx, id, stage, "")
	if e != nil {
		return nil, e
	}
	b, e := s.latestUndoBatch(ctx, id, stage)
	if e != nil {
		return nil, e
	}
	if b == nil || b.RunID != text(run["run_id"]) {
		return nil, fail(409, "triage_nothing_to_undo", "没有可撤销的定夺")
	}
	if batchID != "" && batchID != b.ID {
		return nil, &Error{Status: 409, Code: "triage_undo_not_latest", Message: "只能撤销最近一批定夺", Details: Row{"latest_batch_id": b.ID}}
	}
	rid := text(run["ref_id"])
	nonDestructive := truth(review["non_destructive"])
	version := number(review["version"])
	undone := 0
	var batchError any
	for len(b.Groups) > 0 {
		entry := b.Groups[len(b.Groups)-1]
		if !nonDestructive {
			if e = s.undoDestructiveGroup(ctx, rid, entry); e != nil {
				batchError = Row{"group_id": entry.ID, "code": "triage_undo_failed", "message": e.Error()}
				break
			}
		}
		remaining := b.Groups[:len(b.Groups)-1]
		e = s.write(ctx, func(tx *sql.Tx) error {
			if nonDestructive {
				if e := restoreReviewGroup(ctx, tx, rid, version, entry); e != nil {
					return e
				}
			} else if !entry.Decided {
				if _, e := tx.ExecContext(ctx, "UPDATE gallery_review_groups SET decided=0,updated_at=? WHERE review_id=? AND id=?", now(), rid, entry.ID); e != nil {
					return e
				}
			}
			for aid, old := range entry.Decisions {
				if e := restoreDecision(ctx, tx, id, stage, aid, old); e != nil {
					return e
				}
			}
			if len(remaining) == 0 {
				if _, e := tx.ExecContext(ctx, "DELETE FROM dataset_triage_undo_batches WHERE id=?", b.ID); e != nil {
					return e
				}
			} else {
				raw, err := json.Marshal(remaining)
				if err != nil {
					return err
				}
				if _, e := tx.ExecContext(ctx, "UPDATE dataset_triage_undo_batches SET groups_json=? WHERE id=?", string(raw), b.ID); e != nil {
					return e
				}
			}
			_, e := tx.ExecContext(ctx, "UPDATE datasets SET updated_at=? WHERE id=?", now(), id)
			return e
		})
		if e != nil {
			batchError = Row{"group_id": entry.ID, "code": "triage_undo_failed", "message": e.Error()}
			break
		}
		b.Groups = remaining
		version++
		undone++
	}
	if undone > 0 {
		s.publishStage(run)
		s.publishDataset(id)
	}
	if batchError != nil && undone == 0 {
		return nil, &Error{Status: 409, Code: "triage_undo_failed", Message: "撤销失败", Details: batchError}
	}
	summary, e := s.summaryLocked(ctx, id, stage)
	return Row{"batch_id": b.ID, "undone_groups": undone, "error": batchError, "summary": summary}, e
}

// Old destructive reviews still need file operations to reverse a decision.
func (s *Service) undoDestructiveGroup(ctx context.Context, reviewID string, entry undoGroup) error {
	if e := s.adopt(ctx, reviewID, entry.ID, entry.Selected, entry.Automatic); e != nil {
		return e
	}
	settled, e := s.groupImages(ctx, reviewID, entry.ID)
	if e != nil {
		return e
	}
	for _, i := range settled {
		if text(i["disposition"]) == "failed" || slices.Contains(entry.Selected, text(i["id"])) != (text(i["disposition"]) == "kept") {
			return fail(409, "triage_undo_failed", "部分图片恢复失败")
		}
	}
	return nil
}

func restoreReviewGroup(ctx context.Context, tx *sql.Tx, reviewID string, version int64, entry undoGroup) error {
	if entry.Images == nil {
		return fail(409, "triage_undo_failed", "旧撤销记录未保存逐图处置，无法准确恢复")
	}
	t := now()
	result, e := tx.ExecContext(ctx, "UPDATE gallery_reviews SET version=version+1,updated_at=? WHERE review_id=? AND status='ready' AND non_destructive=1 AND version=?", t, reviewID, version)
	if e != nil {
		return e
	}
	if n, e := result.RowsAffected(); e != nil || n != 1 {
		if e != nil {
			return e
		}
		return fail(409, "triage_undo_failed", "审核版本或状态已变化")
	}
	if _, e := tx.ExecContext(ctx, "UPDATE gallery_review_groups SET decided=?,updated_at=? WHERE review_id=? AND id=?", entry.Decided, t, reviewID, entry.ID); e != nil {
		return e
	}
	for aid, image := range entry.Images {
		if _, e := tx.ExecContext(ctx, "UPDATE gallery_review_images SET selected=?,disposition=?,final_relative_path=?,error=?,updated_at=? WHERE review_id=? AND group_id=? AND id=?", slices.Contains(entry.Selected, aid), image.Disposition, image.FinalRelativePath, image.Error, t, reviewID, entry.ID, aid); e != nil {
			return e
		}
	}
	_, e = tx.ExecContext(ctx, `UPDATE gallery_reviews SET (kept_image_count,rejected_image_count,failed_image_count) = (
		SELECT COALESCE(SUM(disposition='kept'),0),COALESCE(SUM(disposition='rejected'),0),COALESCE(SUM(disposition='failed'),0)
		FROM gallery_review_images WHERE review_id=?) WHERE review_id=?`, reviewID, reviewID)
	return e
}
