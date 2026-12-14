package subscriptions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"ldos/backend/internal/collect"
	"ldos/backend/internal/nativesites"
	"ldos/backend/internal/store"
)

const inboxKeyPrefix = "sub_inbox:"

// An unfinished request doubles as a reservation. Persist only the exact row
// IDs and work-level decisions, not the mutable preview or signed media URLs.
type inboxPlanItem struct {
	ID       string `json:"id"`
	Site     string `json:"site"`
	WorkID   string `json:"work_id"`
	Download bool   `json:"download,omitempty"`
	Reused   string `json:"reused,omitempty"`
}

type inboxCollectPlan struct {
	Items     []inboxPlanItem         `json:"items"`
	Assets    []string                `json:"assets,omitempty"`
	Submit    collect.SubmitRequest   `json:"submit"`
	Skipped   int                     `json:"skipped"`
	Submitted *collect.SubmitResponse `json:"submitted,omitempty"`
	Attached  bool                    `json:"attached,omitempty"`

	// Used only while claiming rows. Recovery reads the committed page counts.
	galleryTotals map[string]int
}

// EH search cards may omit the page count, even after preview enrichment.
// Fetch just the first index entry for these galleries when selected.
func (s *Service) resolveGalleryTotals(ctx context.Context, items []InboxItem) (map[string]int, error) {
	totals := map[string]int{}
	for i, item := range items {
		if item.Site != "exhentai" || item.MediaCount > 0 {
			continue
		}
		if totals[item.WorkID] == 0 {
			req, err := s.requestFor(ctx, item.Site)
			if err != nil {
				return nil, err
			}
			err = s.walkNative(ctx, req, item.CanonicalURL, 1, func(page nativesites.Item) error {
				totals[item.WorkID] = rowInt(page.Meta, "gallery_total")
				return nil
			})
			if err != nil {
				return nil, err
			}
			if totals[item.WorkID] < 1 {
				return nil, problem(502, "gallery_size_unknown", "无法确定 EH 画廊总页数，请稍后重试")
			}
		}
		items[i].MediaCount = totals[item.WorkID]
	}
	return totals, nil
}

func (s *Service) prepareInboxPlan(ctx context.Context, datasetID string, ids []string) (*inboxCollectPlan, error) {
	items, err := s.pendingInboxItems(ctx, datasetID, ids)
	if err != nil {
		return nil, err
	}
	totals, err := s.resolveGalleryTotals(ctx, items)
	if err != nil {
		return nil, err
	}
	resolved, err := s.resolveLocalStates(ctx, datasetID, items, true)
	if err != nil {
		return nil, err
	}
	selected := make(map[string]bool, len(ids))
	for _, id := range ids {
		selected[id] = true
	}
	plan := &inboxCollectPlan{galleryTotals: totals}
	var downloads []InboxItem
	seen := map[workKey]bool{}
	for _, it := range items {
		item := inboxPlanItem{ID: it.ID, Site: it.Site, WorkID: it.WorkID}
		res := resolved[it.ID]
		switch {
		case res.state == "in_dataset":
			// Already present; archive without queueing or pinning.
		case res.state == "in_library" && s.deps.AttachAssets != nil:
			item.Reused = res.primaryAsset
			plan.Assets = append(plan.Assets, res.libraryAssets...)
		case it.Downloadable && (it.imagePages == nil || len(it.imagePages) != 0):
			item.Download = true
			wk := workKey{Site: it.Site, WorkID: it.WorkID}
			if !seen[wk] {
				seen[wk] = true
				downloads = append(downloads, it)
			}
		default:
			continue
		}
		delete(selected, it.ID)
		plan.Items = append(plan.Items, item)
	}
	plan.Skipped = len(selected)
	slices.Sort(plan.Assets)
	plan.Assets = slices.Compact(plan.Assets)
	plan.Submit = buildCollectSubmitRequest(downloads)
	return plan, nil
}

func checkInboxClaims(ctx context.Context, tx *sql.Tx, datasetID, subID string, itemIDs []string) error {
	// A decision targeting a different subscription can still propagate to a
	// claimed work. Match work identity for decisions, and exact rows for delete.
	row, err := store.QueryRowTx(ctx, tx, `SELECT 1 FROM danbooru_collect_requests r
		JOIN json_each(r.plan_json,'$.items') p
		JOIN dataset_subscription_items i ON i.dataset_id=r.dataset_id
		 AND i.site=json_extract(p.value,'$.site') AND i.work_id=json_extract(p.value,'$.work_id')
		WHERE r.dataset_id=? AND r.request_key GLOB 'sub_inbox:*' AND r.result_json=''
		 AND ((i.subscription_id=? AND i.id=json_extract(p.value,'$.id'))
		      OR i.id IN (SELECT value FROM json_each(?))) LIMIT 1`, datasetID, subID, encodeJSONText(itemIDs))
	if err != nil {
		return err
	}
	if row != nil {
		return problem(409, "inbox_collect_in_progress", "所选作品正在采入，请稍后重试")
	}
	return nil
}

func claimInboxPlan(ctx context.Context, tx *sql.Tx, datasetID, dbKey, tokens string, plan *inboxCollectPlan) error {
	ids := make([]string, len(plan.Items))
	for i, item := range plan.Items {
		ids[i] = item.ID
	}
	if err := checkInboxClaims(ctx, tx, datasetID, "", ids); err != nil {
		return err
	}
	var pending int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM dataset_subscription_items
		WHERE dataset_id=? AND status='pending' AND id IN (SELECT value FROM json_each(?))`, datasetID, encodeJSONText(ids)).Scan(&pending); err != nil {
		return err
	}
	if pending != len(ids) {
		return problem(409, "inbox_changed", "待审项已变更，请刷新后重试")
	}
	for workID, total := range plan.galleryTotals {
		if _, err := tx.ExecContext(ctx, `UPDATE dataset_subscription_items SET media_count=?
			WHERE dataset_id=? AND site='exhentai' AND work_id=? AND media_count=0`, total, datasetID, workID); err != nil {
			return err
		}
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	// Older releases stored only an empty object as their intent.
	res, err := tx.ExecContext(ctx, `INSERT INTO danbooru_collect_requests(dataset_id,request_key,tokens_json,plan_json)
		VALUES(?,?,?,?) ON CONFLICT(dataset_id,request_key) DO UPDATE SET plan_json=excluded.plan_json
		WHERE tokens_json=excluded.tokens_json AND plan_json='{}' AND result_json=''`, datasetID, dbKey, tokens, string(raw))
	return expectInboxWrite(res, err)
}

func expectInboxWrite(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return problem(409, "inbox_changed", "待审项已变更，请刷新后重试")
	}
	return nil
}

func (s *Service) resumeInboxPlan(ctx context.Context, datasetID, dbKey, raw string) (CollectInboxResponse, error) {
	var plan inboxCollectPlan
	if err := json.Unmarshal([]byte(raw), &plan); err != nil {
		return CollectInboxResponse{}, err
	}
	if err := s.loadInboxSubmission(ctx, datasetID, dbKey, &plan); err != nil {
		return CollectInboxResponse{}, err
	}
	return s.executeInboxPlan(ctx, datasetID, dbKey, &plan)
}

func (s *Service) saveInboxProgress(ctx context.Context, datasetID, dbKey string, plan *inboxCollectPlan) error {
	raw, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	return s.deps.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
		return expectInboxWrite(tx.ExecContext(ctx, `UPDATE danbooru_collect_requests SET plan_json=?
			WHERE dataset_id=? AND request_key=? AND result_json=''`, string(raw), datasetID, dbKey))
	})
}

func (s *Service) executeInboxPlan(ctx context.Context, datasetID, dbKey string, plan *inboxCollectPlan) (CollectInboxResponse, error) {
	var empty CollectInboxResponse
	// Compile and validate the complete download request before pinning anything.
	// Collect persists its own plan and uses a stable crawl key across crashes.
	if len(plan.Submit.Sources) != 0 && plan.Submitted == nil {
		result, err := s.submitCollect(ctx, datasetID, plan.Submit, strings.TrimPrefix(dbKey, inboxKeyPrefix))
		if err != nil {
			return empty, s.recoverInboxFailure(ctx, datasetID, dbKey, plan, err)
		}
		if result == nil || result.BatchID != nil && *result.BatchID == "" {
			return empty, s.recoverInboxFailure(ctx, datasetID, dbKey, plan, errors.New("subscriptions: invalid collect receipt"))
		}
		plan.Submitted = result
		if err := s.saveInboxProgress(ctx, datasetID, dbKey, plan); err != nil {
			return empty, err
		}
	}
	if len(plan.Assets) != 0 && !plan.Attached {
		if s.deps.AttachAssets == nil {
			return empty, s.recoverInboxFailure(ctx, datasetID, dbKey, plan, problem(503, "collect_unavailable", "图库服务尚未就绪"))
		}
		for chunk := range slices.Chunk(plan.Assets, 1000) {
			if _, err := s.deps.AttachAssets(ctx, datasetID, chunk); err != nil {
				return empty, s.recoverInboxFailure(ctx, datasetID, dbKey, plan, err)
			}
		}
		plan.Attached = true
		if err := s.saveInboxProgress(ctx, datasetID, dbKey, plan); err != nil {
			return empty, err
		}
	}
	return s.finishInboxPlan(ctx, datasetID, dbKey, plan)
}

// Failure after creating a batch must preserve its association, even if the
// request was cancelled or an unrelated library attachment failed.
func (s *Service) recoverInboxFailure(ctx context.Context, datasetID, dbKey string, plan *inboxCollectPlan, cause error) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return errors.Join(cause, s.recoverInboxPlan(cleanup, datasetID, dbKey, plan))
}

// The caller holds collectMu. No remote operations are retried here: only
// submitted crawls and completed attachments are recovered automatically.
func (s *Service) recoverInboxPlans(ctx context.Context, datasetID string) error {
	rows, err := s.deps.Store.QueryRows(ctx, `SELECT dataset_id,request_key,plan_json FROM danbooru_collect_requests
		WHERE request_key GLOB 'sub_inbox:*' AND result_json='' AND plan_json!='{}' AND (?='' OR dataset_id=?)`, datasetID, datasetID)
	if err != nil {
		return err
	}
	for _, row := range rows {
		var plan inboxCollectPlan
		if err := json.Unmarshal([]byte(rowStr(row, "plan_json")), &plan); err != nil {
			return err
		}
		if err := s.recoverInboxPlan(ctx, rowStr(row, "dataset_id"), rowStr(row, "request_key"), &plan); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) loadInboxSubmission(ctx context.Context, datasetID, dbKey string, plan *inboxCollectPlan) error {
	if plan.Submitted == nil && len(plan.Submit.Sources) != 0 && s.deps.Collect != nil {
		receipt, err := s.deps.Collect.RecoverInboxSubmission(ctx, datasetID, strings.TrimPrefix(dbKey, inboxKeyPrefix))
		if err != nil {
			return err
		}
		plan.Submitted = receipt
	}
	return nil
}

func (s *Service) recoverInboxPlan(ctx context.Context, datasetID, dbKey string, plan *inboxCollectPlan) error {
	if err := s.loadInboxSubmission(ctx, datasetID, dbKey, plan); err != nil {
		return err
	}
	if plan.Submitted == nil && !plan.Attached {
		return s.deps.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `DELETE FROM danbooru_collect_requests WHERE dataset_id=? AND request_key=? AND result_json=''`, datasetID, dbKey)
			return err
		})
	}
	_, err := s.finishInboxPlan(ctx, datasetID, dbKey, plan)
	return err
}

func (s *Service) finishInboxPlan(ctx context.Context, datasetID, dbKey string, plan *inboxCollectPlan) (CollectInboxResponse, error) {
	resp := CollectInboxResponse{ItemIDs: []string{}, SkippedCount: plan.Skipped}
	var post map[string]localResolution
	// A single submission can reuse some works while queueing others. Only
	// live membership identifies which rows really landed without a download.
	var verifySubmit bool
	if result := plan.Submitted; result != nil {
		resp.BatchID = result.BatchID
		verifySubmit = result.BatchID == nil || result.ReusedCount > 0 || result.SkippedCount > 0
	}
	var ids []string
	for _, item := range plan.Items {
		if item.Download && verifySubmit || item.Reused != "" {
			ids = append(ids, item.ID)
		}
	}
	if len(ids) > 0 {
		items, err := s.pendingInboxItems(ctx, datasetID, ids)
		if err != nil {
			return CollectInboxResponse{}, err
		}
		post, err = s.resolveLocalStates(ctx, datasetID, items, false)
		if err != nil {
			return CollectInboxResponse{}, err
		}
	}
	err := s.deps.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
		now := nowTS()
		works := map[workKey]string{}
		for _, item := range plan.Items {
			wk := workKey{Site: item.Site, WorkID: item.WorkID}
			status := "collected"
			var batchID *string
			if item.Download && resp.BatchID != nil && post[item.ID].state != "in_dataset" {
				status, batchID = "queued", resp.BatchID
				works[wk] = "queued"
			} else if item.Download || item.Reused != "" {
				if post[item.ID].state != "in_dataset" {
					if works[wk] == "" {
						works[wk] = "skipped"
					}
					continue
				}
				if item.Download && plan.Submitted.ReusedCount > 0 {
					item.Reused = post[item.ID].primaryAsset
				}
			}
			if item.Reused != "" && works[wk] != "queued" {
				works[wk] = "reused"
			} else if works[wk] == "" {
				works[wk] = "skipped"
			}
			if err := expectInboxWrite(tx.ExecContext(ctx, `UPDATE dataset_subscription_items
				SET status=?, crawl_batch_id=?, reused_asset_id=NULLIF(?,''), decided_at=?, updated_at=?
				WHERE dataset_id=? AND id=? AND status='pending'`, status, batchID, item.Reused, now, now, datasetID, item.ID)); err != nil {
				return err
			}
			resp.ItemIDs = append(resp.ItemIDs, item.ID)
		}
		for _, outcome := range works {
			switch outcome {
			case "queued":
				resp.QueuedCount++
			case "reused":
				resp.ReusedCount++
			default:
				resp.SkippedCount++
			}
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		return expectInboxWrite(tx.ExecContext(ctx, `UPDATE danbooru_collect_requests SET result_json=?, plan_json='{}'
			WHERE dataset_id=? AND request_key=? AND result_json=''`, string(raw), datasetID, dbKey))
	})
	if err != nil {
		return CollectInboxResponse{}, err
	}
	s.publishSubscriptionsUpdated(datasetID, "", "inbox_changed")
	if resp.ReusedCount > 0 && s.deps.PublishDataset != nil {
		s.deps.PublishDataset(datasetID, "roots")
	}
	return resp, s.reconcileSubmittedBatch(ctx, resp.BatchID)
}
