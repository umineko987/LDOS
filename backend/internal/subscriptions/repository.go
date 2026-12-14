package subscriptions

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"ldos/backend/internal/collect"
	"ldos/backend/internal/store"
)

func nowTS() float64 { return float64(time.Now().UnixNano()) / 1e9 }

type workKey struct {
	Site   string
	WorkID string
}

type discoveredItem struct {
	DatasetID         string
	SubscriptionID    string
	Site              string
	WorkID            string
	CanonicalURL      string
	Title             string
	Author            string
	PreviewURL        string // sanitized remote URL (never signed token, never auth query)
	PreviewCrop       *[4]int
	Width             int
	Height            int
	FileExt           string
	FileSize          int64
	Rating            string
	Score             int
	MediaCount        int
	ImagePages        []int
	Downloadable      bool
	UnavailableReason string
	SourceURL         string
	Tags              map[string][]string
	PublishedAt       *int64
	RunID             string
	DiscoveredAt      float64
}

type baselineUpdate struct {
	BaselineState       string
	WatermarkID         string
	CollectionUpdatedAt string
	HeadAnchors         []string
	MemberIDs           []string
	CheckedAt           float64
	SuccessAt           float64
}

type inboxCursor struct {
	TS float64 `json:"ts"`
	ID string  `json:"id"`
}

func encodeInboxCursor(ts float64, id string) string {
	b, _ := json.Marshal(inboxCursor{TS: ts, ID: id})
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeInboxCursor(raw string) (*inboxCursor, error) {
	if raw == "" {
		return nil, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, problem(422, "validation_error", "待审箱分页游标无效")
	}
	var c inboxCursor
	if err := json.Unmarshal(b, &c); err != nil || c.ID == "" {
		return nil, problem(422, "validation_error", "待审箱分页游标无效")
	}
	return &c, nil
}

func isUniqueConstraintErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") || strings.Contains(msg, "constraint failed: UNIQUE")
}

func rowStr(row map[string]any, key string) string {
	if row == nil {
		return ""
	}
	switch v := row[key].(type) {
	case string:
		return v
	case []byte:
		return string(v)
	}
	return ""
}

func rowOptStr(row map[string]any, key string) *string {
	if row == nil || row[key] == nil {
		return nil
	}
	s := rowStr(row, key)
	if s == "" {
		return nil
	}
	return &s
}

func rowInt(row map[string]any, key string) int {
	return int(rowInt64(row, key))
}

func rowInt64(row map[string]any, key string) int64 {
	if row == nil {
		return 0
	}
	switch v := row[key].(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	case json.Number:
		n, _ := v.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(v, 10, 64)
		return n
	}
	return 0
}

func rowOptInt64(row map[string]any, key string) *int64 {
	if row == nil || row[key] == nil {
		return nil
	}
	v := rowInt64(row, key)
	return &v
}

func rowFloat(row map[string]any, key string) float64 {
	if row == nil {
		return 0
	}
	switch v := row[key].(type) {
	case float64:
		return v
	case int64:
		return float64(v)
	case int:
		return float64(v)
	case json.Number:
		n, _ := v.Float64()
		return n
	}
	return 0
}

func rowOptFloat(row map[string]any, key string) *float64 {
	if row == nil || row[key] == nil {
		return nil
	}
	v := rowFloat(row, key)
	return &v
}

func itemKindForSite(site string) string {
	switch site {
	case "danbooru":
		return "post"
	case "exhentai":
		return "eh_gallery"
	default:
		return "work"
	}
}

func projectSubscription(row map[string]any) Subscription {
	var spec collect.SourceSpec
	_ = json.Unmarshal([]byte(rowStr(row, "source_spec_json")), &spec)
	var anchors []string
	_ = json.Unmarshal([]byte(rowStr(row, "head_anchors_json")), &anchors)
	var members []string
	_ = json.Unmarshal([]byte(rowStr(row, "member_ids_json")), &members)
	var resume *ResumeCursor
	if raw := strings.TrimSpace(rowStr(row, "resume_cursor_json")); raw != "" {
		var c ResumeCursor
		if json.Unmarshal([]byte(raw), &c) == nil && c.Version > 0 {
			resume = &c
		}
	}
	return Subscription{
		ID:                  rowStr(row, "id"),
		DatasetID:           rowStr(row, "dataset_id"),
		CanonicalKey:        rowStr(row, "canonical_key"),
		Site:                rowStr(row, "site"),
		Kind:                rowStr(row, "kind"),
		Label:               rowStr(row, "label"),
		Badge:               rowStr(row, "badge"),
		Source:              spec,
		EntityTag:           rowStr(row, "entity_tag"),
		Enabled:             rowInt64(row, "enabled") != 0,
		BaselineState:       rowStr(row, "baseline_state"),
		LastCheckStatus:     rowStr(row, "last_check_status"),
		LastCheckedAt:       rowOptFloat(row, "last_checked_at"),
		LastSuccessAt:       rowOptFloat(row, "last_success_at"),
		LastErrorCode:       rowStr(row, "last_error_code"),
		LastErrorMessage:    rowStr(row, "last_error_message"),
		HasResumeCursor:     resume != nil,
		CheckLimit:          rowInt(row, "check_limit"),
		PendingCount:        rowInt(row, "pending_count"),
		QueuedCount:         rowInt(row, "queued_count"),
		CollectedCount:      rowInt(row, "collected_count"),
		IgnoredCount:        rowInt(row, "ignored_count"),
		CreatedAt:           rowFloat(row, "created_at"),
		UpdatedAt:           rowFloat(row, "updated_at"),
		checkRevision:       rowInt64(row, "check_revision"),
		watermarkID:         rowStr(row, "watermark_id"),
		collectionUpdatedAt: rowStr(row, "collection_updated_at"),
		headAnchors:         anchors,
		memberIDs:           members,
		resumeCursor:        resume,
	}
}

func projectInboxItem(row map[string]any) InboxItem {
	tags := map[string][]string{}
	if raw := strings.TrimSpace(rowStr(row, "tags_json")); raw != "" {
		_ = json.Unmarshal([]byte(raw), &tags)
	}
	if tags == nil {
		tags = map[string][]string{}
	}
	var crop *[4]int
	if raw := strings.TrimSpace(rowStr(row, "preview_crop_json")); raw != "" {
		var c [4]int
		if json.Unmarshal([]byte(raw), &c) == nil {
			crop = &c
		}
	}
	var imagePages []int
	if raw := rowStr(row, "image_pages_json"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &imagePages); err != nil {
			// Invalid page metadata must never count as evidence of a complete work.
			imagePages = []int{}
		}
	}
	site := rowStr(row, "site")
	return InboxItem{
		ID:                rowStr(row, "id"),
		DatasetID:         rowStr(row, "dataset_id"),
		SubscriptionID:    rowStr(row, "subscription_id"),
		SubscriptionLabel: rowStr(row, "subscription_label"),
		Site:              site,
		Kind:              itemKindForSite(site),
		WorkID:            rowStr(row, "work_id"),
		CanonicalURL:      rowStr(row, "canonical_url"),
		Title:             rowStr(row, "title"),
		Author:            rowStr(row, "author"),
		Width:             rowInt(row, "width"),
		Height:            rowInt(row, "height"),
		FileExt:           rowStr(row, "file_ext"),
		FileSize:          rowInt64(row, "file_size"),
		Rating:            rowStr(row, "rating"),
		Score:             rowInt(row, "score"),
		MediaCount:        rowInt(row, "media_count"),
		imagePages:        imagePages,
		Downloadable:      rowInt64(row, "downloadable") != 0,
		UnavailableReason: rowStr(row, "unavailable_reason"),
		SourceURL:         rowStr(row, "source_url"),
		Tags:              tags,
		PublishedAt:       rowOptInt64(row, "published_at"),
		Status:            rowStr(row, "status"),
		LocalState:        "none",
		CrawlBatchID:      rowOptStr(row, "crawl_batch_id"),
		ReusedAssetID:     rowOptStr(row, "reused_asset_id"),
		DiscoveredAt:      rowFloat(row, "discovered_at"),
		DecidedAt:         rowOptFloat(row, "decided_at"),
		UpdatedAt:         rowFloat(row, "updated_at"),
		rawPreviewURL:     rowStr(row, "preview_url"),
		previewCrop:       crop,
	}
}

func projectRun(row map[string]any) SubscriptionRun {
	return SubscriptionRun{
		ID:                rowStr(row, "id"),
		DatasetID:         rowStr(row, "dataset_id"),
		SubscriptionID:    rowOptStr(row, "subscription_id"),
		Trigger:           rowStr(row, "trigger"),
		Status:            rowStr(row, "status"),
		ScannedCount:      rowInt(row, "scanned_count"),
		NewPendingCount:   rowInt(row, "new_pending_count"),
		AlreadyInDataset:  rowInt(row, "already_in_dataset"),
		AlreadyKnownCount: rowInt(row, "already_known_count"),
		ErrorCode:         rowStr(row, "error_code"),
		ErrorMessage:      rowStr(row, "error_message"),
		StartedAt:         rowFloat(row, "started_at"),
		FinishedAt:        rowOptFloat(row, "finished_at"),
	}
}

const subscriptionSelect = `SELECT s.*,
	COALESCE((SELECT COUNT(*) FROM dataset_subscription_items i WHERE i.subscription_id=s.id AND i.status='pending'),0) AS pending_count,
	COALESCE((SELECT COUNT(*) FROM dataset_subscription_items i WHERE i.subscription_id=s.id AND i.status='queued'),0) AS queued_count,
	COALESCE((SELECT COUNT(*) FROM dataset_subscription_items i WHERE i.subscription_id=s.id AND i.status='collected'),0) AS collected_count,
	COALESCE((SELECT COUNT(*) FROM dataset_subscription_items i WHERE i.subscription_id=s.id AND i.status='ignored'),0) AS ignored_count
FROM dataset_subscriptions s`

func (s *Service) listSubscriptions(ctx context.Context, datasetID string) ([]Subscription, error) {
	rows, err := s.deps.Store.QueryRows(ctx, subscriptionSelect+` WHERE s.dataset_id=? ORDER BY s.created_at ASC, s.id ASC`, datasetID)
	if err != nil {
		return nil, err
	}
	out := make([]Subscription, 0, len(rows))
	for _, row := range rows {
		out = append(out, projectSubscription(row))
	}
	return out, nil
}

func (s *Service) getSubscription(ctx context.Context, datasetID, subID string) (*Subscription, error) {
	row, err := s.deps.Store.QueryRow(ctx, subscriptionSelect+` WHERE s.dataset_id=? AND s.id=?`, datasetID, subID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, problem(404, "subscription_not_found", "订阅源不存在")
	}
	sub := projectSubscription(row)
	return &sub, nil
}

func (s *Service) getSubscriptionByKey(ctx context.Context, datasetID, canonicalKey string) (*Subscription, error) {
	row, err := s.deps.Store.QueryRow(ctx, subscriptionSelect+` WHERE s.dataset_id=? AND s.canonical_key=?`, datasetID, canonicalKey)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, nil
	}
	sub := projectSubscription(row)
	return &sub, nil
}

func (s *Service) insertSubscription(ctx context.Context, sub Subscription) error {
	specJSON := encodeJSONText(sub.Source)
	anchors := sub.headAnchors
	if anchors == nil {
		anchors = []string{}
	}
	members := sub.memberIDs
	if members == nil {
		members = []string{}
	}
	enabled := 0
	if sub.Enabled {
		enabled = 1
	}
	err := s.deps.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO dataset_subscriptions(
			id,dataset_id,canonical_key,site,kind,label,badge,source_spec_json,entity_tag,
			enabled,baseline_state,watermark_id,collection_updated_at,head_anchors_json,member_ids_json,
			last_check_status,last_checked_at,last_success_at,last_error_code,last_error_message,
			resume_cursor_json,check_limit,created_at,updated_at
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			sub.ID, sub.DatasetID, sub.CanonicalKey, sub.Site, sub.Kind, sub.Label, sub.Badge,
			specJSON, sub.EntityTag, enabled, sub.BaselineState, sub.watermarkID, sub.collectionUpdatedAt,
			encodeJSONText(anchors), encodeJSONText(members), sub.LastCheckStatus,
			sub.LastCheckedAt, sub.LastSuccessAt, sub.LastErrorCode, sub.LastErrorMessage,
			"", sub.CheckLimit, sub.CreatedAt, sub.UpdatedAt,
		)
		return e
	})
	if isUniqueConstraintErr(err) {
		return problem(409, "subscription_conflict", "该数据集已订阅相同图源")
	}
	return err
}

func (s *Service) updateSubscriptionRow(ctx context.Context, datasetID, subID string, req UpdateSubscriptionRequest, renormalized *NormalizedSource) (*Subscription, error) {
	now := nowTS()
	err := s.deps.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
		existing, err := store.QueryRowTx(ctx, tx, `SELECT * FROM dataset_subscriptions WHERE dataset_id=? AND id=?`, datasetID, subID)
		if err != nil {
			return err
		}
		if existing == nil {
			return problem(404, "subscription_not_found", "订阅源不存在")
		}
		cur := projectSubscription(existing)
		sets := []string{"updated_at=?"}
		args := []any{now}

		if req.Enabled != nil {
			v := 0
			if *req.Enabled {
				v = 1
			}
			sets = append(sets, "enabled=?")
			args = append(args, v)
		}
		if req.CheckLimit != nil {
			sets = append(sets, "check_limit=?")
			args = append(args, *req.CheckLimit)
		}
		if renormalized != nil {
			sourceChanged := renormalized.CanonicalKey != cur.CanonicalKey ||
				renormalized.Spec.Query != cur.Source.Query ||
				renormalized.Spec.URL != cur.Source.URL ||
				renormalized.Spec.Reference != cur.Source.Reference
			label := renormalized.Label
			if req.Label != nil && strings.TrimSpace(*req.Label) != "" {
				label = strings.TrimSpace(*req.Label)
				renormalized.Spec.Label = label
			} else if req.Label == nil && cur.Label != "" {
				// Preserve custom label unless the source changed and caller passed a new label in source.
				if strings.TrimSpace(req.Source.Label) == "" {
					label = cur.Label
					renormalized.Spec.Label = label
				}
			}
			sets = append(sets, "canonical_key=?", "site=?", "kind=?", "label=?", "badge=?", "source_spec_json=?")
			args = append(args, renormalized.CanonicalKey, renormalized.Site, renormalized.Kind, label, renormalized.Spec.Badge, encodeJSONText(renormalized.Spec))
			if sourceChanged {
				sets = append(sets,
					"check_revision=check_revision+1",
					"last_check_status='never'",
					"last_checked_at=NULL",
					"last_success_at=NULL",
					"baseline_state='needs_rebaseline'",
					"watermark_id=''",
					"collection_updated_at=''",
					"head_anchors_json='[]'",
					"member_ids_json='[]'",
					"resume_cursor_json=''",
					"last_error_code=''",
					"last_error_message=''",
				)
			}
		} else if req.Label != nil {
			label := strings.TrimSpace(*req.Label)
			cur.Source.Label = label
			sets = append(sets, "label=?", "source_spec_json=?")
			args = append(args, label, encodeJSONText(cur.Source))
		}

		args = append(args, datasetID, subID)
		_, err = tx.ExecContext(ctx, `UPDATE dataset_subscriptions SET `+strings.Join(sets, ",")+` WHERE dataset_id=? AND id=?`, args...)
		return err
	})
	if isUniqueConstraintErr(err) {
		return nil, problem(409, "subscription_conflict", "修改后的图源与现有订阅重复")
	}
	if err != nil {
		return nil, err
	}
	return s.getSubscription(ctx, datasetID, subID)
}

func (s *Service) deleteSubscriptionRow(ctx context.Context, datasetID, subID string) error {
	var affected int64
	err := s.deps.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, `DELETE FROM dataset_subscriptions WHERE dataset_id=? AND id=?`, datasetID, subID)
		if e != nil {
			return e
		}
		affected, _ = res.RowsAffected()
		return nil
	})
	if err != nil {
		return err
	}
	if affected == 0 {
		return problem(404, "subscription_not_found", "订阅源不存在")
	}
	return nil
}

func (s *Service) loadKnownWorkIDs(ctx context.Context, subID, site string) (map[string]bool, error) {
	rows, err := s.deps.Store.QueryRows(ctx, `SELECT work_id FROM dataset_subscription_items WHERE subscription_id=? AND site=?`, subID, site)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(rows))
	for _, r := range rows {
		if id := rowStr(r, "work_id"); id != "" {
			out[id] = true
		}
	}
	return out, nil
}

// Write checks against their original revision while holding the SQLite writer.
// Source edits (including A → B → A) and completed checks invalidate the snapshot.
// Metadata edits do not interrupt a scan.
func (s *Service) writeCheck(ctx context.Context, sub Subscription, write func(*sql.Tx) error) error {
	return s.deps.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
		var revision int64
		err := tx.QueryRowContext(ctx, `SELECT check_revision FROM dataset_subscriptions WHERE id=? AND dataset_id=?`, sub.ID, sub.DatasetID).Scan(&revision)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && revision != sub.checkRevision) {
			return context.Canceled
		}
		if err != nil {
			return err
		}
		return write(tx)
	})
}

func (s *Service) insertCheckedItems(ctx context.Context, sub Subscription, items []discoveredItem) (int, error) {
	if len(items) == 0 {
		return 0, nil
	}
	inserted := 0
	err := s.writeCheck(ctx, sub, func(tx *sql.Tx) error {
		for _, item := range items {
			preview := ""
			if clean, ok := collect.AllowedMediaURL(item.Site, item.PreviewURL); ok {
				preview = clean
			}
			cropJSON := ""
			if item.PreviewCrop != nil {
				cropJSON = encodeJSONText(*item.PreviewCrop)
			}
			tags := item.Tags
			if tags == nil {
				tags = map[string][]string{}
			}
			dl := 0
			if item.Downloadable {
				dl = 1
			}
			ts := item.DiscoveredAt
			if ts == 0 {
				ts = nowTS()
			}
			var imagePages any
			if item.ImagePages != nil {
				imagePages = encodeJSONText(item.ImagePages)
			}
			// A gallery summary can omit its size. Keep it unknown until the
			// gallery index is read, or a single image could complete the work.
			if item.Site != "exhentai" {
				item.MediaCount = max(1, item.MediaCount)
			}
			res, err := tx.ExecContext(ctx, `INSERT INTO dataset_subscription_items(
				id,dataset_id,subscription_id,site,work_id,canonical_url,title,author,
				preview_url,preview_crop_json,width,height,file_ext,file_size,rating,score,
				media_count,image_pages_json,downloadable,unavailable_reason,source_url,tags_json,published_at,
				status,crawl_batch_id,reused_asset_id,first_seen_run_id,discovered_at,decided_at,updated_at
			) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,'pending',NULL,NULL,?,?,NULL,?)
			ON CONFLICT(subscription_id, site, work_id) DO NOTHING`,
				uuid.NewString(), item.DatasetID, item.SubscriptionID, item.Site, item.WorkID,
				item.CanonicalURL, item.Title, item.Author, preview, cropJSON,
				item.Width, item.Height, item.FileExt, item.FileSize, item.Rating, item.Score,
				item.MediaCount, imagePages, dl, item.UnavailableReason, item.SourceURL,
				encodeJSONText(tags), item.PublishedAt, item.RunID, ts, ts,
			)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				inserted++
			}
		}
		return nil
	})
	return inserted, err
}

func (s *Service) commitCheckSuccess(ctx context.Context, sub Subscription, up baselineUpdate) error {
	anchors := up.HeadAnchors
	if anchors == nil {
		anchors = []string{}
	}
	members := up.MemberIDs
	if members == nil {
		members = []string{}
	}
	state := up.BaselineState
	if state == "" {
		state = "ready"
	}
	now := nowTS()
	return s.writeCheck(ctx, sub, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE dataset_subscriptions SET
			check_revision=check_revision+1,
			baseline_state=?,
			watermark_id=?,
			collection_updated_at=?,
			head_anchors_json=?,
			member_ids_json=?,
			resume_cursor_json='',
			last_check_status='ok',
			last_checked_at=?,
			last_success_at=?,
			last_error_code='',
			last_error_message='',
			updated_at=?
		WHERE id=?`,
			state, up.WatermarkID, up.CollectionUpdatedAt, encodeJSONText(anchors), encodeJSONText(members),
			up.CheckedAt, up.SuccessAt, now, sub.ID,
		)
		return err
	})
}

func (s *Service) commitCheckIncomplete(ctx context.Context, sub Subscription, status, errCode, errMsg string, cursor *ResumeCursor, checkedAt float64) error {
	var saved any
	if cursor != nil {
		saved = encodeJSONText(cursor)
	}
	return s.writeCheck(ctx, sub, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE dataset_subscriptions SET
			check_revision=check_revision+1,
			resume_cursor_json=COALESCE(?,resume_cursor_json),
			last_check_status=?, last_checked_at=?, last_error_code=?, last_error_message=?, updated_at=?
		WHERE id=?`, saved, status, checkedAt, errCode, errMsg, nowTS(), sub.ID)
		return err
	})
}

func (s *Service) createRun(ctx context.Context, sub Subscription, run SubscriptionRun) error {
	return s.writeCheck(ctx, sub, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO dataset_subscription_runs(
			id,dataset_id,subscription_id,trigger,status,scanned_count,new_pending_count,
			already_in_dataset,already_known_count,error_code,error_message,started_at,finished_at
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			run.ID, run.DatasetID, run.SubscriptionID, run.Trigger, run.Status,
			run.ScannedCount, run.NewPendingCount, run.AlreadyInDataset, run.AlreadyKnownCount,
			run.ErrorCode, run.ErrorMessage, run.StartedAt, run.FinishedAt,
		)
		return err
	})
}

func (s *Service) finishRun(ctx context.Context, run SubscriptionRun) error {
	return s.deps.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE dataset_subscription_runs SET
			status=?,scanned_count=?,new_pending_count=?,already_in_dataset=?,
			already_known_count=?,error_code=?,error_message=?,finished_at=?
		WHERE id=?`,
			run.Status, run.ScannedCount, run.NewPendingCount, run.AlreadyInDataset,
			run.AlreadyKnownCount, run.ErrorCode, run.ErrorMessage, run.FinishedAt, run.ID,
		)
		return err
	})
}

func (s *Service) listRuns(ctx context.Context, datasetID, subID string, limit int) ([]SubscriptionRun, error) {
	rows, err := s.deps.Store.QueryRows(ctx, `SELECT * FROM dataset_subscription_runs
		WHERE dataset_id=? AND subscription_id=?
		ORDER BY started_at DESC, id DESC LIMIT ?`, datasetID, subID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]SubscriptionRun, 0, len(rows))
	for _, r := range rows {
		out = append(out, projectRun(r))
	}
	return out, nil
}

func (s *Service) listInboxRows(ctx context.Context, datasetID string, q InboxQuery) ([]InboxItem, string, int, InboxCounts, error) {
	cursor, err := decodeInboxCursor(q.Cursor)
	if err != nil {
		return nil, "", 0, InboxCounts{}, err
	}
	limit := q.Limit
	if limit == 0 {
		limit = DefaultInboxLimit
	}
	if limit < 1 || limit > MaxInboxLimit {
		return nil, "", 0, InboxCounts{}, problem(422, "validation_error", fmt.Sprintf("limit 必须在 1 到 %d 之间", MaxInboxLimit))
	}

	// Counts across statuses, respecting optional subscription_id and site filters.
	countConds := []string{"dataset_id=?"}
	countArgs := []any{datasetID}
	if q.SubscriptionID != "" {
		countConds = append(countConds, "subscription_id=?")
		countArgs = append(countArgs, q.SubscriptionID)
	}
	if q.Site != "" {
		countConds = append(countConds, "site=?")
		countArgs = append(countArgs, q.Site)
	}
	countRows, err := s.deps.Store.QueryRows(ctx, `SELECT status, COUNT(*) AS cnt FROM dataset_subscription_items WHERE `+strings.Join(countConds, " AND ")+` GROUP BY status`, countArgs...)
	if err != nil {
		return nil, "", 0, InboxCounts{}, err
	}
	var counts InboxCounts
	for _, r := range countRows {
		c := rowInt(r, "cnt")
		switch rowStr(r, "status") {
		case "pending":
			counts.Pending = c
		case "queued":
			counts.Queued = c
		case "collected":
			counts.Collected = c
		case "ignored":
			counts.Ignored = c
		}
	}

	conds := []string{"i.dataset_id=?"}
	args := []any{datasetID}
	if q.Status != "" {
		conds = append(conds, "i.status=?")
		args = append(args, q.Status)
	}
	if q.SubscriptionID != "" {
		conds = append(conds, "i.subscription_id=?")
		args = append(args, q.SubscriptionID)
	}
	if q.Site != "" {
		conds = append(conds, "i.site=?")
		args = append(args, q.Site)
	}

	totalRow, err := s.deps.Store.QueryRow(ctx, `SELECT COUNT(*) AS cnt FROM dataset_subscription_items i WHERE `+strings.Join(conds, " AND "), args...)
	if err != nil {
		return nil, "", 0, InboxCounts{}, err
	}
	total := rowInt(totalRow, "cnt")

	if cursor != nil {
		conds = append(conds, "(i.discovered_at < ? OR (i.discovered_at = ? AND i.id < ?))")
		args = append(args, cursor.TS, cursor.TS, cursor.ID)
	}
	args = append(args, limit+1)
	rows, err := s.deps.Store.QueryRows(ctx, `SELECT i.*, COALESCE(s.label,'') AS subscription_label
		FROM dataset_subscription_items i
		LEFT JOIN dataset_subscriptions s ON s.id=i.subscription_id
		WHERE `+strings.Join(conds, " AND ")+`
		ORDER BY i.discovered_at DESC, i.id DESC
		LIMIT ?`, args...)
	if err != nil {
		return nil, "", 0, InboxCounts{}, err
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	items := make([]InboxItem, 0, len(rows))
	for _, r := range rows {
		items = append(items, projectInboxItem(r))
	}
	nextCursor := ""
	if hasMore && len(items) > 0 {
		last := items[len(items)-1]
		nextCursor = encodeInboxCursor(last.DiscoveredAt, last.ID)
	}
	return items, nextCursor, total, counts, nil
}

func (s *Service) getInboxItemsByIDs(ctx context.Context, datasetID string, itemIDs []string) ([]InboxItem, error) {
	if len(itemIDs) == 0 {
		return nil, nil
	}
	args := make([]any, 0, len(itemIDs)+1)
	args = append(args, datasetID)
	for _, id := range itemIDs {
		args = append(args, id)
	}
	placeholders := strings.TrimRight(strings.Repeat("?,", len(itemIDs)), ",")
	rows, err := s.deps.Store.QueryRows(ctx, `SELECT i.*, COALESCE(s.label,'') AS subscription_label
		FROM dataset_subscription_items i
		LEFT JOIN dataset_subscriptions s ON s.id=i.subscription_id
		WHERE i.dataset_id=? AND i.id IN (`+placeholders+`)
		ORDER BY i.discovered_at DESC, i.id DESC`, args...)
	if err != nil {
		return nil, err
	}
	out := make([]InboxItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, projectInboxItem(r))
	}
	return out, nil
}

func (s *Service) applyInboxDecision(ctx context.Context, datasetID string, itemIDs []string, action string) (int, []string, error) {
	targetStatus := "ignored"
	fromStatus := "pending"
	if action == "restore" {
		targetStatus = "pending"
		fromStatus = "ignored"
	}
	now := nowTS()
	var changedIDs []string
	err := s.deps.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
		args := make([]any, 0, len(itemIDs)+2)
		args = append(args, datasetID, fromStatus)
		for _, id := range itemIDs {
			args = append(args, id)
		}
		placeholders := strings.TrimRight(strings.Repeat("?,", len(itemIDs)), ",")
		rows, err := store.QueryRowsTx(ctx, tx, `SELECT id,site,work_id FROM dataset_subscription_items WHERE dataset_id=? AND status=? AND id IN (`+placeholders+`)`, args...)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		works := map[workKey]bool{}
		idSet := map[string]bool{}
		for _, r := range rows {
			id := rowStr(r, "id")
			idSet[id] = true
			works[workKey{Site: rowStr(r, "site"), WorkID: rowStr(r, "work_id")}] = true
		}
		// Propagate ignore across duplicate pending items for the same (site, work_id) in this dataset.
		if action == "ignore" {
			for wk := range works {
				dups, err := store.QueryRowsTx(ctx, tx, `SELECT id FROM dataset_subscription_items WHERE dataset_id=? AND status='pending' AND site=? AND work_id=?`, datasetID, wk.Site, wk.WorkID)
				if err != nil {
					return err
				}
				for _, d := range dups {
					idSet[rowStr(d, "id")] = true
				}
			}
		}
		changedIDs = make([]string, 0, len(idSet))
		for id := range idSet {
			changedIDs = append(changedIDs, id)
			var decided any = now
			if action == "restore" {
				decided = nil
			}
			if _, err := tx.ExecContext(ctx, `UPDATE dataset_subscription_items SET status=?, decided_at=?, updated_at=? WHERE id=? AND dataset_id=? AND status=?`,
				targetStatus, decided, now, id, datasetID, fromStatus); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	if changedIDs == nil {
		changedIDs = []string{}
	}
	return len(changedIDs), changedIDs, nil
}

func (s *Service) markInboxItemsAfterCollect(
	ctx context.Context,
	datasetID string,
	reusedWorks map[workKey]string,
	alreadyInDatasetWorks map[workKey]bool,
	queuedWorks map[workKey]bool,
	batchID *string,
) ([]string, error) {
	now := nowTS()
	affectedSet := map[string]bool{}
	err := s.deps.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
		for wk, assetID := range reusedWorks {
			rows, err := store.QueryRowsTx(ctx, tx, `SELECT id FROM dataset_subscription_items WHERE dataset_id=? AND status='pending' AND site=? AND work_id=?`, datasetID, wk.Site, wk.WorkID)
			if err != nil {
				return err
			}
			for _, r := range rows {
				id := rowStr(r, "id")
				affectedSet[id] = true
				if _, err := tx.ExecContext(ctx, `UPDATE dataset_subscription_items SET status='collected', reused_asset_id=?, decided_at=?, updated_at=? WHERE id=?`,
					assetID, now, now, id); err != nil {
					return err
				}
			}
		}
		for wk := range alreadyInDatasetWorks {
			rows, err := store.QueryRowsTx(ctx, tx, `SELECT id FROM dataset_subscription_items WHERE dataset_id=? AND status='pending' AND site=? AND work_id=?`, datasetID, wk.Site, wk.WorkID)
			if err != nil {
				return err
			}
			for _, r := range rows {
				id := rowStr(r, "id")
				affectedSet[id] = true
				if _, err := tx.ExecContext(ctx, `UPDATE dataset_subscription_items SET status='collected', decided_at=?, updated_at=? WHERE id=?`,
					now, now, id); err != nil {
					return err
				}
			}
		}
		if batchID != nil && *batchID != "" {
			for wk := range queuedWorks {
				rows, err := store.QueryRowsTx(ctx, tx, `SELECT id FROM dataset_subscription_items WHERE dataset_id=? AND status='pending' AND site=? AND work_id=?`, datasetID, wk.Site, wk.WorkID)
				if err != nil {
					return err
				}
				for _, r := range rows {
					id := rowStr(r, "id")
					affectedSet[id] = true
					if _, err := tx.ExecContext(ctx, `UPDATE dataset_subscription_items SET status='queued', crawl_batch_id=?, decided_at=?, updated_at=? WHERE id=?`,
						*batchID, now, now, id); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(affectedSet))
	for id := range affectedSet {
		out = append(out, id)
	}
	return out, nil
}

func (s *Service) listQueuedItemsForBatch(ctx context.Context, batchID string) ([]InboxItem, error) {
	rows, err := s.deps.Store.QueryRows(ctx, `SELECT i.*, COALESCE(s.label,'') AS subscription_label
		FROM dataset_subscription_items i
		LEFT JOIN dataset_subscriptions s ON s.id=i.subscription_id
		WHERE i.status='queued' AND i.crawl_batch_id=?`, batchID)
	if err != nil {
		return nil, err
	}
	out := make([]InboxItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, projectInboxItem(r))
	}
	return out, nil
}

func (s *Service) listAllQueuedBatches(ctx context.Context) ([]string, error) {
	rows, err := s.deps.Store.QueryRows(ctx, `SELECT DISTINCT crawl_batch_id FROM dataset_subscription_items WHERE status='queued' AND crawl_batch_id IS NOT NULL AND crawl_batch_id != ''`)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		if id := rowStr(r, "crawl_batch_id"); id != "" {
			out = append(out, id)
		}
	}
	return out, nil
}

func (s *Service) reconcileQueuedItems(ctx context.Context, collectedIDs, revertedIDs []string) error {
	if len(collectedIDs) == 0 && len(revertedIDs) == 0 {
		return nil
	}
	now := nowTS()
	return s.deps.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
		for _, id := range collectedIDs {
			if _, err := tx.ExecContext(ctx, `UPDATE dataset_subscription_items SET status='collected', updated_at=? WHERE id=? AND status='queued'`, now, id); err != nil {
				return err
			}
		}
		for _, id := range revertedIDs {
			if _, err := tx.ExecContext(ctx, `UPDATE dataset_subscription_items SET status='pending', crawl_batch_id=NULL, decided_at=NULL, updated_at=? WHERE id=? AND status='queued'`, now, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Service) failRunningRunsOnStartup(ctx context.Context) error {
	now := nowTS()
	return s.deps.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE dataset_subscription_runs SET status='cancelled', error_code='interrupted', error_message='上次服务重启中断了检查任务', finished_at=? WHERE status='running'`, now)
		return err
	})
}

var _ = errors.Is
