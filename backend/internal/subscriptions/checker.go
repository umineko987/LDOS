package subscriptions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"ldos/backend/internal/collect"
	"ldos/backend/internal/crawls"
	"ldos/backend/internal/danboorurate"
	"ldos/backend/internal/discovery"
	"ldos/backend/internal/gallerycatalog"
	"ldos/backend/internal/nativesites"
	"ldos/backend/internal/proxytransport"
	"ldos/backend/internal/redaction"
)

var errStopWalk = errors.New("subscriptions: stop walk")

// DanbooruCollectionMeta captures the lightweight metadata for a Danbooru pool
// or favorite group without fetching any individual post details.
type DanbooruCollectionMeta struct {
	ID        string
	Name      string
	UpdatedAt string
	PostIDs   []string
}

type checkOutcome struct {
	Run            SubscriptionRun
	Status         string // ok | partial | auth_required | rate_limited | error
	NewPending     int
	SkippedDataset int
	SkippedKnown   int
	Scanned        int
}

func (s *Service) runSubscriptionCheck(ctx context.Context, sub Subscription, mode string) checkOutcome {
	started := nowTS()
	subID := sub.ID
	trigger := "manual"
	baselineOnly := false

	switch mode {
	case "rebaseline":
		trigger = "rebaseline"
		baselineOnly = true
	case "baseline":
		trigger = "baseline"
		baselineOnly = true
	case "resume":
		trigger = "resume"
		if sub.BaselineState != "ready" {
			baselineOnly = true
		}
	default: // incremental
		if sub.BaselineState != "ready" {
			trigger = "baseline"
			baselineOnly = true
		}
	}

	run := SubscriptionRun{
		ID:             uuid.NewString(),
		DatasetID:      sub.DatasetID,
		SubscriptionID: &subID,
		Trigger:        trigger,
		Status:         "running",
		StartedAt:      started,
	}
	_ = s.createRun(ctx, run)

	var out checkOutcome
	switch sub.Site {
	case "danbooru":
		switch sub.Kind {
		case "pool", "favorite_group":
			out = s.checkDanbooruCollection(ctx, sub, run, baselineOnly, mode == "resume")
		case "favorites":
			out = s.checkDanbooruFavorites(ctx, sub, run, baselineOnly, mode == "resume")
		default:
			out = s.checkDanbooruSearch(ctx, sub, run, baselineOnly, mode == "resume")
		}
	case "pixiv":
		out = s.checkPixiv(ctx, sub, run, baselineOnly)
	case "twitter":
		out = s.checkTwitter(ctx, sub, run, baselineOnly)
	case "pawchive":
		out = s.checkPawchive(ctx, sub, run, baselineOnly, mode == "resume")
	case "exhentai":
		out = s.checkExhentaiSearch(ctx, sub, run, baselineOnly)
	default:
		finished := nowTS()
		run.Status = "error"
		run.ErrorCode = "subscription_unsupported_source"
		run.ErrorMessage = "不支持的订阅站点"
		run.FinishedAt = &finished
		_ = s.commitCheckIncomplete(ctx, sub.ID, "error", run.ErrorCode, run.ErrorMessage, nil, finished)
		_ = s.finishRun(ctx, run)
		return checkOutcome{Run: run, Status: "error"}
	}

	finished := nowTS()
	out.Run.FinishedAt = &finished
	_ = s.finishRun(ctx, out.Run)
	return out
}

// --- Danbooru: search ---

func (s *Service) checkDanbooruSearch(ctx context.Context, sub Subscription, run SubscriptionRun, baselineOnly, resume bool) checkOutcome {
	req, err := s.requestFor(ctx, "danbooru")
	if err != nil {
		return s.failCheck(ctx, sub, run, err, nil, false)
	}
	checkQuery := DanbooruCheckQuery(sub.Source.Query)
	if checkQuery == "" {
		return s.failCheck(ctx, sub, run, problem(422, "subscription_unsupported_source", "Danbooru 查询无效"), nil, false)
	}
	if baselineOnly {
		page, err := s.danbooruBrowse(ctx, req, discovery.DanbooruBrowseOptions{
			Kind:  "search",
			Query: checkQuery,
			Limit: min(30, max(1, sub.CheckLimit)),
			Count: false,
		})
		if err != nil {
			return s.failCheck(ctx, sub, run, err, nil, false)
		}
		var maxID string
		heads := make([]string, 0, min(MaxHeadAnchors, len(page.Items)))
		for _, post := range page.Items {
			maxID = maxUint64Str(maxID, post.ID)
			if len(heads) < MaxHeadAnchors {
				heads = append(heads, post.ID)
			}
		}
		now := nowTS()
		if err := s.commitCheckSuccess(ctx, sub.ID, baselineUpdate{
			BaselineState: "ready",
			WatermarkID:   maxID,
			HeadAnchors:   heads,
			CheckedAt:     now,
			SuccessAt:     now,
		}); err != nil {
			return s.failCheck(ctx, sub, run, err, nil, false)
		}
		run.Status = "ok"
		run.ScannedCount = len(page.Items)
		return checkOutcome{Run: run, Status: "ok", Scanned: len(page.Items)}
	}

	known, err := s.loadKnownWorkIDs(ctx, sub.ID)
	if err != nil {
		return s.failCheck(ctx, sub, run, err, nil, false)
	}
	sourceKeys, err := s.datasetSourceKeys(ctx, sub.DatasetID)
	if err != nil {
		return s.failCheck(ctx, sub, run, err, nil, false)
	}
	oldWM, _ := parseUint64ID(sub.watermarkID)
	limit := max(1, sub.CheckLimit)

	cursor := ""
	runHeadID := ""
	runHeads := []string{}
	priorScanned := 0
	if resume && sub.resumeCursor != nil && sub.resumeCursor.NextCursor != "" {
		cursor = sub.resumeCursor.NextCursor
		runHeadID = sub.resumeCursor.RunHeadID
		runHeads = append(runHeads, sub.resumeCursor.RunHeads...)
		priorScanned = sub.resumeCursor.ScannedCount
	}

	usedResumeCursor := cursor != ""
	closed := false
	runScanned := 0
	for runScanned < limit {
		totalScanned := priorScanned + runScanned
		if err := ctx.Err(); err != nil {
			return s.failCheck(ctx, sub, run, err, makeResumeCursor(runHeadID, runHeads, cursor, 0, totalScanned), totalScanned > 0 || cursor != "")
		}
		pageLimit := min(100, limit-runScanned)
		page, err := s.danbooruBrowse(ctx, req, discovery.DanbooruBrowseOptions{
			Kind:   "search",
			Query:  checkQuery,
			Cursor: cursor,
			Limit:  pageLimit,
			Count:  false,
		})
		if err != nil {
			// If a saved Danbooru browse cursor expired or mismatched, cleanly fall back
			// to scanning from head down to the old watermark (idempotent via UNIQUE).
			if usedResumeCursor && isInvalidDanbooruCursorErr(err) {
				usedResumeCursor = false
				cursor = ""
				runHeadID = ""
				runHeads = nil
				priorScanned = 0
				runScanned = 0
				continue
			}
			return s.failCheck(ctx, sub, run, err, makeResumeCursor(runHeadID, runHeads, cursor, 0, totalScanned), totalScanned > 0 || cursor != "")
		}
		usedResumeCursor = false

		if len(page.Items) == 0 {
			closed = true
			break
		}

		// Filter items above old watermark before local lookup.
		candidates := make([]discovery.DanbooruPost, 0, len(page.Items))
		hitOldBoundary := false
		for _, post := range page.Items {
			runScanned++
			runHeadID = maxUint64Str(runHeadID, post.ID)
			if len(runHeads) < MaxHeadAnchors {
				runHeads = append(runHeads, post.ID)
			}
			if idNum, ok := parseUint64ID(post.ID); ok && oldWM > 0 && idNum <= oldWM {
				hitOldBoundary = true
				break
			}
			candidates = append(candidates, post)
		}

		totalScanned = priorScanned + runScanned
		if err := s.persistDanbooruPosts(ctx, sub, &run, candidates, known, sourceKeys); err != nil {
			return s.failCheck(ctx, sub, run, err, makeResumeCursor(runHeadID, runHeads, cursor, 0, totalScanned), totalScanned > 0 || cursor != "")
		}

		if hitOldBoundary || page.NextCursor == "" || runScanned >= limit {
			closed = true
			break
		}
		cursor = page.NextCursor
	}

	run.ScannedCount = runScanned
	if !closed {
		return s.failCheck(ctx, sub, run, errors.New("检查未到达水位边界"), makeResumeCursor(runHeadID, runHeads, cursor, 0, priorScanned+runScanned), true)
	}

	newWM := maxUint64Str(sub.watermarkID, runHeadID)
	mergedHeads := mergeHeadAnchors(runHeads, sub.headAnchors)
	now := nowTS()
	if err := s.commitCheckSuccess(ctx, sub.ID, baselineUpdate{
		BaselineState: "ready",
		WatermarkID:   newWM,
		HeadAnchors:   mergedHeads,
		CheckedAt:     now,
		SuccessAt:     now,
	}); err != nil {
		return s.failCheck(ctx, sub, run, err, makeResumeCursor(runHeadID, runHeads, cursor, 0, priorScanned+runScanned), true)
	}
	run.Status = "ok"
	return checkOutcome{
		Run:            run,
		Status:         "ok",
		NewPending:     run.NewPendingCount,
		SkippedDataset: run.AlreadyInDataset,
		SkippedKnown:   run.AlreadyKnownCount,
		Scanned:        runScanned,
	}
}

// --- Danbooru: pool & favorite_group ---

func (s *Service) checkDanbooruCollection(ctx context.Context, sub Subscription, run SubscriptionRun, baselineOnly, resume bool) checkOutcome {
	req, err := s.requestFor(ctx, "danbooru")
	if err != nil {
		return s.failCheck(ctx, sub, run, err, nil, false)
	}
	meta, err := s.danbooruCollection(ctx, req, sub.Kind, sub.Source.Reference)
	if err != nil {
		return s.failCheck(ctx, sub, run, err, nil, false)
	}

	// Zero-post-request shortcut when updated_at is unchanged and no partial resume is pending.
	if !baselineOnly && sub.BaselineState == "ready" && sub.resumeCursor == nil &&
		meta.UpdatedAt != "" && meta.UpdatedAt == sub.collectionUpdatedAt {
		now := nowTS()
		if err := s.commitCheckSuccess(ctx, sub.ID, baselineUpdate{
			BaselineState:       "ready",
			WatermarkID:         sub.watermarkID,
			CollectionUpdatedAt: meta.UpdatedAt,
			HeadAnchors:         sub.headAnchors,
			MemberIDs:           sub.memberIDs,
			CheckedAt:           now,
			SuccessAt:           now,
		}); err != nil {
			return s.failCheck(ctx, sub, run, err, nil, false)
		}
		run.Status = "ok"
		return checkOutcome{Run: run, Status: "ok"}
	}

	if baselineOnly {
		now := nowTS()
		if err := s.commitCheckSuccess(ctx, sub.ID, baselineUpdate{
			BaselineState:       "ready",
			CollectionUpdatedAt: meta.UpdatedAt,
			MemberIDs:           meta.PostIDs,
			CheckedAt:           now,
			SuccessAt:           now,
		}); err != nil {
			return s.failCheck(ctx, sub, run, err, nil, false)
		}
		run.Status = "ok"
		run.ScannedCount = len(meta.PostIDs)
		return checkOutcome{Run: run, Status: "ok", Scanned: len(meta.PostIDs)}
	}

	knownMembers := make(map[string]bool, len(sub.memberIDs))
	for _, id := range sub.memberIDs {
		knownMembers[id] = true
	}
	newIDs := make([]string, 0)
	for _, id := range meta.PostIDs {
		if !knownMembers[id] {
			newIDs = append(newIDs, id)
		}
	}

	knownItems, err := s.loadKnownWorkIDs(ctx, sub.ID)
	if err != nil {
		return s.failCheck(ctx, sub, run, err, nil, false)
	}
	sourceKeys, err := s.datasetSourceKeys(ctx, sub.DatasetID)
	if err != nil {
		return s.failCheck(ctx, sub, run, err, nil, false)
	}

	startNewIdx := 0
	if resume && sub.resumeCursor != nil && sub.resumeCursor.RunHeadID == meta.UpdatedAt && sub.resumeCursor.Offset > 0 && sub.resumeCursor.Offset < len(newIDs) {
		startNewIdx = sub.resumeCursor.Offset
	}

	scanned := 0
	for offset := startNewIdx; offset < len(newIDs); offset += 50 {
		if err := ctx.Err(); err != nil {
			return s.failCheck(ctx, sub, run, err, makeResumeCursor(meta.UpdatedAt, nil, "", offset, scanned), scanned > 0 || offset > 0)
		}
		rawBatch := newIDs[offset:min(offset+50, len(newIDs))]
		batch := make([]string, 0, len(rawBatch))
		for _, id := range rawBatch {
			if knownItems[id] {
				run.AlreadyKnownCount++
				continue
			}
			batch = append(batch, id)
		}
		if len(batch) == 0 {
			continue
		}
		page, err := s.danbooruBrowse(ctx, req, discovery.DanbooruBrowseOptions{
			Kind:  "search",
			Query: "id:" + strings.Join(batch, ","),
			Limit: len(batch),
			Count: false,
		})
		if err != nil {
			return s.failCheck(ctx, sub, run, err, makeResumeCursor(meta.UpdatedAt, nil, "", offset, scanned), scanned > 0 || offset > 0)
		}
		byID := make(map[string]discovery.DanbooruPost, len(page.Items))
		for _, p := range page.Items {
			byID[p.ID] = p
		}
		ordered := make([]discovery.DanbooruPost, 0, len(batch))
		for _, id := range batch {
			if p, ok := byID[id]; ok {
				ordered = append(ordered, p)
			}
		}
		scanned += len(batch)
		if err := s.persistDanbooruPosts(ctx, sub, &run, ordered, knownItems, sourceKeys); err != nil {
			return s.failCheck(ctx, sub, run, err, makeResumeCursor(meta.UpdatedAt, nil, "", offset, scanned), true)
		}
	}

	run.ScannedCount = scanned
	now := nowTS()
	if err := s.commitCheckSuccess(ctx, sub.ID, baselineUpdate{
		BaselineState:       "ready",
		CollectionUpdatedAt: meta.UpdatedAt,
		MemberIDs:           meta.PostIDs,
		CheckedAt:           now,
		SuccessAt:           now,
	}); err != nil {
		return s.failCheck(ctx, sub, run, err, makeResumeCursor(meta.UpdatedAt, nil, "", len(newIDs), scanned), true)
	}
	run.Status = "ok"
	return checkOutcome{
		Run:            run,
		Status:         "ok",
		NewPending:     run.NewPendingCount,
		SkippedDataset: run.AlreadyInDataset,
		SkippedKnown:   run.AlreadyKnownCount,
		Scanned:        scanned,
	}
}

// --- Danbooru: favorites (ordfav:<user>) ---

func (s *Service) checkDanbooruFavorites(ctx context.Context, sub Subscription, run SubscriptionRun, baselineOnly, resume bool) checkOutcome {
	req, err := s.requestFor(ctx, "danbooru")
	if err != nil {
		return s.failCheck(ctx, sub, run, err, nil, false)
	}
	if baselineOnly {
		page, err := s.danbooruBrowse(ctx, req, discovery.DanbooruBrowseOptions{
			Kind:      "favorites",
			Reference: sub.Source.Reference,
			Limit:     min(MaxHeadAnchors, max(1, sub.CheckLimit)),
			Count:     false,
		})
		if err != nil {
			return s.failCheck(ctx, sub, run, err, nil, false)
		}
		heads := make([]string, 0, min(MaxHeadAnchors, len(page.Items)))
		for _, post := range page.Items {
			if len(heads) < MaxHeadAnchors {
				heads = append(heads, post.ID)
			}
		}
		now := nowTS()
		if err := s.commitCheckSuccess(ctx, sub.ID, baselineUpdate{
			BaselineState: "ready",
			HeadAnchors:   heads,
			CheckedAt:     now,
			SuccessAt:     now,
		}); err != nil {
			return s.failCheck(ctx, sub, run, err, nil, false)
		}
		run.Status = "ok"
		run.ScannedCount = len(page.Items)
		return checkOutcome{Run: run, Status: "ok", Scanned: len(page.Items)}
	}

	known, err := s.loadKnownWorkIDs(ctx, sub.ID)
	if err != nil {
		return s.failCheck(ctx, sub, run, err, nil, false)
	}
	sourceKeys, err := s.datasetSourceKeys(ctx, sub.DatasetID)
	if err != nil {
		return s.failCheck(ctx, sub, run, err, nil, false)
	}
	oldAnchors := make(map[string]bool, len(sub.headAnchors))
	for _, id := range sub.headAnchors {
		oldAnchors[id] = true
	}

	limit := max(1, sub.CheckLimit)
	cursor := ""
	runHeads := []string{}
	priorScanned := 0
	if resume && sub.resumeCursor != nil && sub.resumeCursor.NextCursor != "" {
		cursor = sub.resumeCursor.NextCursor
		runHeads = append(runHeads, sub.resumeCursor.RunHeads...)
		priorScanned = sub.resumeCursor.ScannedCount
	}
	usedResumeCursor := cursor != ""
	consecutiveKnown := 0
	closed := false
	runScanned := 0

	for runScanned < limit {
		totalScanned := priorScanned + runScanned
		if err := ctx.Err(); err != nil {
			return s.failCheck(ctx, sub, run, err, makeResumeCursor("", runHeads, cursor, 0, totalScanned), totalScanned > 0 || cursor != "")
		}
		pageLimit := min(100, limit-runScanned)
		page, err := s.danbooruBrowse(ctx, req, discovery.DanbooruBrowseOptions{
			Kind:      "favorites",
			Reference: sub.Source.Reference,
			Cursor:    cursor,
			Limit:     pageLimit,
			Count:     false,
		})
		if err != nil {
			if usedResumeCursor && isInvalidDanbooruCursorErr(err) {
				usedResumeCursor = false
				cursor = ""
				runHeads = nil
				priorScanned = 0
				runScanned = 0
				consecutiveKnown = 0
				continue
			}
			return s.failCheck(ctx, sub, run, err, makeResumeCursor("", runHeads, cursor, 0, totalScanned), totalScanned > 0 || cursor != "")
		}
		usedResumeCursor = false

		if len(page.Items) == 0 {
			closed = true
			break
		}

		candidates := make([]discovery.DanbooruPost, 0, len(page.Items))
		hitAnchorStop := false
		for _, post := range page.Items {
			runScanned++
			if len(runHeads) < MaxHeadAnchors {
				runHeads = append(runHeads, post.ID)
			}
			if oldAnchors[post.ID] {
				consecutiveKnown++
				run.AlreadyKnownCount++
				if consecutiveKnown >= danbooruFavoritesStopK {
					hitAnchorStop = true
					break
				}
				continue
			}
			consecutiveKnown = 0
			candidates = append(candidates, post)
		}

		totalScanned = priorScanned + runScanned
		if err := s.persistDanbooruPosts(ctx, sub, &run, candidates, known, sourceKeys); err != nil {
			return s.failCheck(ctx, sub, run, err, makeResumeCursor("", runHeads, cursor, 0, totalScanned), true)
		}

		if hitAnchorStop || page.NextCursor == "" || runScanned >= limit {
			closed = true
			break
		}
		cursor = page.NextCursor
	}

	run.ScannedCount = runScanned
	if !closed {
		return s.failCheck(ctx, sub, run, errors.New("检查未到达收藏锚点边界"), makeResumeCursor("", runHeads, cursor, 0, priorScanned+runScanned), true)
	}
	mergedHeads := mergeHeadAnchors(runHeads, sub.headAnchors)
	now := nowTS()
	if err := s.commitCheckSuccess(ctx, sub.ID, baselineUpdate{
		BaselineState: "ready",
		HeadAnchors:   mergedHeads,
		CheckedAt:     now,
		SuccessAt:     now,
	}); err != nil {
		return s.failCheck(ctx, sub, run, err, makeResumeCursor("", runHeads, cursor, 0, priorScanned+runScanned), true)
	}
	run.Status = "ok"
	return checkOutcome{
		Run:            run,
		Status:         "ok",
		NewPending:     run.NewPendingCount,
		SkippedDataset: run.AlreadyInDataset,
		SkippedKnown:   run.AlreadyKnownCount,
		Scanned:        runScanned,
	}
}

func (s *Service) persistDanbooruPosts(
	ctx context.Context,
	sub Subscription,
	run *SubscriptionRun,
	posts []discovery.DanbooruPost,
	known map[string]bool,
	sourceKeys map[string]bool,
) error {
	if len(posts) == 0 {
		return nil
	}
	unseen := make([]discovery.DanbooruPost, 0, len(posts))
	unseenIDs := make([]string, 0, len(posts))
	for _, p := range posts {
		if known[p.ID] {
			run.AlreadyKnownCount++
			continue
		}
		unseen = append(unseen, p)
		unseenIDs = append(unseenIDs, p.ID)
	}
	if len(unseen) == 0 {
		return nil
	}

	local, members, err := s.danbooruLocalAssets(ctx, sub.DatasetID, unseenIDs)
	if err != nil {
		return err
	}

	toInsert := make([]discoveredItem, 0, len(unseen))
	now := nowTS()
	for i, post := range unseen {
		if asset := local[post.ID]; asset != "" && members[asset] {
			run.AlreadyInDataset++
			continue
		}
		if key := crawls.SourceKeyFromURL(post.SourceURL); key != nil && sourceKeys[*key] {
			run.AlreadyInDataset++
			continue
		}
		dl := post.Downloadable
		unavail := post.UnavailableReason
		if post.FileExt != "" && !gallerycatalog.SupportedImage("image."+post.FileExt) {
			dl = false
			unavail = "no_collectible_images"
		}
		author := strings.Join(post.Tags["artist"], " · ")
		toInsert = append(toInsert, discoveredItem{
			DatasetID:         sub.DatasetID,
			SubscriptionID:    sub.ID,
			Site:              "danbooru",
			WorkID:            post.ID,
			CanonicalURL:      post.URL,
			Title:             post.Title,
			Author:            author,
			PreviewURL:        post.PreviewURL,
			Width:             post.Width,
			Height:            post.Height,
			FileExt:           post.FileExt,
			FileSize:          post.FileSize,
			Rating:            post.Rating,
			Score:             post.Score,
			MediaCount:        1,
			Downloadable:      dl,
			UnavailableReason: unavail,
			SourceURL:         post.SourceURL,
			Tags:              post.Tags,
			RunID:             run.ID,
			// Preserve upstream newest-first order within a page.
			DiscoveredAt: now - float64(i)*1e-6,
		})
	}
	inserted, err := s.insertDiscoveredItems(ctx, toInsert)
	if err != nil {
		return err
	}
	for _, it := range toInsert {
		known[it.WorkID] = true
	}
	run.NewPendingCount += inserted
	return nil
}

// --- Pixiv: timeline & search ---

func (s *Service) checkPixiv(ctx context.Context, sub Subscription, run SubscriptionRun, baselineOnly bool) checkOutcome {
	req, err := s.requestFor(ctx, "pixiv")
	if err != nil {
		return s.failCheck(ctx, sub, run, err, nil, false)
	}
	if baselineOnly {
		var maxID string
		heads := []string{}
		scanned := 0
		err := s.walkNative(ctx, req, sub.Source.URL, min(MaxHeadAnchors, max(1, sub.CheckLimit)), func(item nativesites.Item) error {
			if item.ID == "" {
				return nil
			}
			scanned++
			maxID = maxUint64Str(maxID, item.ID)
			if len(heads) < MaxHeadAnchors {
				heads = append(heads, item.ID)
			}
			if len(heads) >= MaxHeadAnchors {
				return errStopWalk
			}
			return nil
		})
		if err != nil && !errors.Is(err, errStopWalk) {
			return s.failCheck(ctx, sub, run, err, nil, false)
		}
		now := nowTS()
		if err := s.commitCheckSuccess(ctx, sub.ID, baselineUpdate{
			BaselineState: "ready",
			WatermarkID:   maxID,
			HeadAnchors:   heads,
			CheckedAt:     now,
			SuccessAt:     now,
		}); err != nil {
			return s.failCheck(ctx, sub, run, err, nil, false)
		}
		run.Status = "ok"
		run.ScannedCount = scanned
		return checkOutcome{Run: run, Status: "ok", Scanned: scanned}
	}

	known, err := s.loadKnownWorkIDs(ctx, sub.ID)
	if err != nil {
		return s.failCheck(ctx, sub, run, err, nil, false)
	}
	sourceKeys, err := s.datasetSourceKeys(ctx, sub.DatasetID)
	if err != nil {
		return s.failCheck(ctx, sub, run, err, nil, false)
	}
	oldWM, _ := parseUint64ID(sub.watermarkID)
	stopK := 1 // strict descending uint64 for artist timeline
	if sub.Kind == "search" {
		stopK = pixivSearchStopK
	}
	limit := max(1, sub.CheckLimit)
	runHeadID := ""
	runHeads := []string{}
	scanned := 0
	consecutiveKnown := 0
	buf := make([]nativesites.Item, 0, 20)

	flush := func() error {
		if len(buf) == 0 {
			return nil
		}
		err := s.persistNativeItems(ctx, sub, &run, buf, known, sourceKeys)
		buf = buf[:0]
		return err
	}

	walkErr := s.walkNative(ctx, req, sub.Source.URL, limit, func(item nativesites.Item) error {
		if item.ID == "" {
			return nil
		}
		scanned++
		runHeadID = maxUint64Str(runHeadID, item.ID)
		if len(runHeads) < MaxHeadAnchors {
			runHeads = append(runHeads, item.ID)
		}
		if idNum, ok := parseUint64ID(item.ID); ok && oldWM > 0 && idNum <= oldWM {
			consecutiveKnown++
			if consecutiveKnown >= stopK {
				return errStopWalk
			}
			return nil
		}
		consecutiveKnown = 0
		buf = append(buf, item)
		if len(buf) >= 20 {
			if err := flush(); err != nil {
				return err
			}
		}
		if scanned >= limit {
			return errStopWalk
		}
		return nil
	})
	flushErr := flush()
	run.ScannedCount = scanned

	if walkErr != nil && !errors.Is(walkErr, errStopWalk) {
		return s.failCheck(ctx, sub, run, walkErr, makeResumeCursor(runHeadID, runHeads, "", scanned, scanned), scanned > 0)
	}
	if flushErr != nil {
		return s.failCheck(ctx, sub, run, flushErr, makeResumeCursor(runHeadID, runHeads, "", scanned, scanned), scanned > 0)
	}

	newWM := maxUint64Str(sub.watermarkID, runHeadID)
	mergedHeads := mergeHeadAnchors(runHeads, sub.headAnchors)
	now := nowTS()
	if err := s.commitCheckSuccess(ctx, sub.ID, baselineUpdate{
		BaselineState: "ready",
		WatermarkID:   newWM,
		HeadAnchors:   mergedHeads,
		CheckedAt:     now,
		SuccessAt:     now,
	}); err != nil {
		return s.failCheck(ctx, sub, run, err, makeResumeCursor(runHeadID, runHeads, "", scanned, scanned), true)
	}
	run.Status = "ok"
	return checkOutcome{
		Run:            run,
		Status:         "ok",
		NewPending:     run.NewPendingCount,
		SkippedDataset: run.AlreadyInDataset,
		SkippedKnown:   run.AlreadyKnownCount,
		Scanned:        scanned,
	}
}

// --- Twitter / X: photo timeline ---

// TwitterPhotoCheckURL appends ?filter=photo so nativesites/twitter.go walks
// only UserPhotoTimeline and skips UserVideoTimeline.
func TwitterPhotoCheckURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return raw
	}
	q := u.Query()
	q.Set("filter", "photo")
	u.RawQuery = q.Encode()
	return u.String()
}

func (s *Service) checkTwitter(ctx context.Context, sub Subscription, run SubscriptionRun, baselineOnly bool) checkOutcome {
	req, err := s.requestFor(ctx, "twitter")
	if err != nil {
		return s.failCheck(ctx, sub, run, err, nil, false)
	}
	// Never retry auth failures on X.
	req.Policy.RetryLimit = 0
	targetURL := TwitterPhotoCheckURL(sub.Source.URL)

	if baselineOnly {
		var maxID string
		heads := []string{}
		scanned := 0
		err := s.walkNative(ctx, req, targetURL, min(MaxHeadAnchors, max(1, sub.CheckLimit)), func(item nativesites.Item) error {
			if item.ID == "" {
				return nil
			}
			scanned++
			maxID = maxUint64Str(maxID, item.ID)
			if len(heads) < MaxHeadAnchors {
				heads = append(heads, item.ID)
			}
			if len(heads) >= MaxHeadAnchors {
				return errStopWalk
			}
			return nil
		})
		if err != nil && !errors.Is(err, errStopWalk) {
			return s.failCheck(ctx, sub, run, err, nil, false)
		}
		now := nowTS()
		if err := s.commitCheckSuccess(ctx, sub.ID, baselineUpdate{
			BaselineState: "ready",
			WatermarkID:   maxID,
			HeadAnchors:   heads,
			CheckedAt:     now,
			SuccessAt:     now,
		}); err != nil {
			return s.failCheck(ctx, sub, run, err, nil, false)
		}
		run.Status = "ok"
		run.ScannedCount = scanned
		return checkOutcome{Run: run, Status: "ok", Scanned: scanned}
	}

	known, err := s.loadKnownWorkIDs(ctx, sub.ID)
	if err != nil {
		return s.failCheck(ctx, sub, run, err, nil, false)
	}
	sourceKeys, err := s.datasetSourceKeys(ctx, sub.DatasetID)
	if err != nil {
		return s.failCheck(ctx, sub, run, err, nil, false)
	}
	oldWM, _ := parseUint64ID(sub.watermarkID)
	limit := max(1, sub.CheckLimit)
	runHeadID := ""
	runHeads := []string{}
	scanned := 0
	consecutiveKnown := 0
	buf := make([]nativesites.Item, 0, 20)

	flush := func() error {
		if len(buf) == 0 {
			return nil
		}
		err := s.persistNativeItems(ctx, sub, &run, buf, known, sourceKeys)
		buf = buf[:0]
		return err
	}

	walkErr := s.walkNative(ctx, req, targetURL, limit, func(item nativesites.Item) error {
		if item.ID == "" {
			return nil
		}
		scanned++
		runHeadID = maxUint64Str(runHeadID, item.ID)
		if len(runHeads) < MaxHeadAnchors {
			runHeads = append(runHeads, item.ID)
		}
		if idNum, ok := parseUint64ID(item.ID); ok && oldWM > 0 && idNum <= oldWM {
			consecutiveKnown++
			if consecutiveKnown >= twitterTimelineStopK {
				return errStopWalk
			}
			return nil
		}
		consecutiveKnown = 0
		buf = append(buf, item)
		if len(buf) >= 20 {
			if err := flush(); err != nil {
				return err
			}
		}
		if scanned >= limit {
			return errStopWalk
		}
		return nil
	})
	flushErr := flush()
	run.ScannedCount = scanned

	if walkErr != nil && !errors.Is(walkErr, errStopWalk) {
		return s.failCheck(ctx, sub, run, walkErr, makeResumeCursor(runHeadID, runHeads, "", scanned, scanned), scanned > 0)
	}
	if flushErr != nil {
		return s.failCheck(ctx, sub, run, flushErr, makeResumeCursor(runHeadID, runHeads, "", scanned, scanned), scanned > 0)
	}

	newWM := maxUint64Str(sub.watermarkID, runHeadID)
	mergedHeads := mergeHeadAnchors(runHeads, sub.headAnchors)
	now := nowTS()
	if err := s.commitCheckSuccess(ctx, sub.ID, baselineUpdate{
		BaselineState: "ready",
		WatermarkID:   newWM,
		HeadAnchors:   mergedHeads,
		CheckedAt:     now,
		SuccessAt:     now,
	}); err != nil {
		return s.failCheck(ctx, sub, run, err, makeResumeCursor(runHeadID, runHeads, "", scanned, scanned), true)
	}
	run.Status = "ok"
	return checkOutcome{
		Run:            run,
		Status:         "ok",
		NewPending:     run.NewPendingCount,
		SkippedDataset: run.AlreadyInDataset,
		SkippedKnown:   run.AlreadyKnownCount,
		Scanned:        scanned,
	}
}

// --- Pawchive: timeline & search (non-monotonic composite work_id) ---

var pawPostPathExtractRe = regexp.MustCompile(`^/([^/]+)/user/([^/]+)/post/([^/]+)/?$`)

func normalizePawchiveWorkID(item nativesites.Item) string {
	id := strings.TrimSpace(item.ID)
	if strings.Count(id, ":") >= 2 {
		return id
	}
	if u, err := url.Parse(strings.TrimSpace(item.URL)); err == nil {
		if m := pawPostPathExtractRe.FindStringSubmatch(u.Path); m != nil {
			return strings.ToLower(m[1]) + ":" + m[2] + ":" + m[3]
		}
	}
	return id
}

func pawchiveOffsetURL(raw string, offset int) string {
	if offset <= 0 {
		return raw
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return raw
	}
	q := u.Query()
	q.Set("o", strconv.Itoa(offset))
	u.RawQuery = q.Encode()
	return u.String()
}

func (s *Service) checkPawchive(ctx context.Context, sub Subscription, run SubscriptionRun, baselineOnly, resume bool) checkOutcome {
	req, err := s.requestFor(ctx, "pawchive")
	if err != nil {
		return s.failCheck(ctx, sub, run, err, nil, false)
	}
	if baselineOnly {
		heads := []string{}
		scanned := 0
		err := s.walkNative(ctx, req, sub.Source.URL, min(MaxHeadAnchors, max(1, sub.CheckLimit)), func(item nativesites.Item) error {
			wid := normalizePawchiveWorkID(item)
			if wid == "" {
				return nil
			}
			scanned++
			if len(heads) < MaxHeadAnchors {
				heads = append(heads, wid)
			}
			if len(heads) >= MaxHeadAnchors {
				return errStopWalk
			}
			return nil
		})
		if err != nil && !errors.Is(err, errStopWalk) {
			return s.failCheck(ctx, sub, run, err, nil, false)
		}
		now := nowTS()
		if err := s.commitCheckSuccess(ctx, sub.ID, baselineUpdate{
			BaselineState: "ready",
			HeadAnchors:   heads,
			CheckedAt:     now,
			SuccessAt:     now,
		}); err != nil {
			return s.failCheck(ctx, sub, run, err, nil, false)
		}
		run.Status = "ok"
		run.ScannedCount = scanned
		return checkOutcome{Run: run, Status: "ok", Scanned: scanned}
	}

	known, err := s.loadKnownWorkIDs(ctx, sub.ID)
	if err != nil {
		return s.failCheck(ctx, sub, run, err, nil, false)
	}
	sourceKeys, err := s.datasetSourceKeys(ctx, sub.DatasetID)
	if err != nil {
		return s.failCheck(ctx, sub, run, err, nil, false)
	}
	oldAnchors := make(map[string]bool, len(sub.headAnchors))
	for _, id := range sub.headAnchors {
		oldAnchors[id] = true
	}

	limit := max(1, sub.CheckLimit)
	startOffset := 0
	runHeads := []string{}
	if resume && sub.resumeCursor != nil && sub.resumeCursor.Offset > 0 {
		startOffset = sub.resumeCursor.Offset
		runHeads = append(runHeads, sub.resumeCursor.RunHeads...)
	}
	targetURL := pawchiveOffsetURL(sub.Source.URL, startOffset)

	scanned := 0
	consecutiveKnown := 0
	buf := make([]nativesites.Item, 0, 25)

	flush := func() error {
		if len(buf) == 0 {
			return nil
		}
		err := s.persistNativeItems(ctx, sub, &run, buf, known, sourceKeys)
		buf = buf[:0]
		return err
	}

	walkErr := s.walkNative(ctx, req, targetURL, limit, func(item nativesites.Item) error {
		wid := normalizePawchiveWorkID(item)
		if wid == "" {
			return nil
		}
		item.ID = wid
		scanned++
		if startOffset == 0 && len(runHeads) < MaxHeadAnchors {
			runHeads = append(runHeads, wid)
		}
		if oldAnchors[wid] {
			consecutiveKnown++
			run.AlreadyKnownCount++
			if consecutiveKnown >= pawchiveStopK {
				return errStopWalk
			}
			return nil
		}
		consecutiveKnown = 0
		buf = append(buf, item)
		if len(buf) >= 25 {
			if err := flush(); err != nil {
				return err
			}
		}
		if scanned >= limit {
			return errStopWalk
		}
		return nil
	})
	flushErr := flush()
	run.ScannedCount = scanned

	nextOffset := startOffset + scanned
	if walkErr != nil && !errors.Is(walkErr, errStopWalk) {
		return s.failCheck(ctx, sub, run, walkErr, makeResumeCursor("", runHeads, "", nextOffset, nextOffset), scanned > 0 || startOffset > 0)
	}
	if flushErr != nil {
		return s.failCheck(ctx, sub, run, flushErr, makeResumeCursor("", runHeads, "", nextOffset, nextOffset), scanned > 0 || startOffset > 0)
	}

	mergedHeads := mergeHeadAnchors(runHeads, sub.headAnchors)
	now := nowTS()
	if err := s.commitCheckSuccess(ctx, sub.ID, baselineUpdate{
		BaselineState: "ready",
		HeadAnchors:   mergedHeads,
		CheckedAt:     now,
		SuccessAt:     now,
	}); err != nil {
		return s.failCheck(ctx, sub, run, err, makeResumeCursor("", runHeads, "", nextOffset, nextOffset), true)
	}
	run.Status = "ok"
	return checkOutcome{
		Run:            run,
		Status:         "ok",
		NewPending:     run.NewPendingCount,
		SkippedDataset: run.AlreadyInDataset,
		SkippedKnown:   run.AlreadyKnownCount,
		Scanned:        scanned,
	}
}

// --- ExHentai / E-Hentai: eh_search ---

func (s *Service) checkExhentaiSearch(ctx context.Context, sub Subscription, run SubscriptionRun, baselineOnly bool) checkOutcome {
	req, err := s.requestFor(ctx, "exhentai")
	if err != nil {
		return s.failCheck(ctx, sub, run, err, nil, false)
	}
	// Bound EH search checks to avoid hammering upstream pagination (<= 75 galleries / 3 pages).
	limit := min(max(1, sub.CheckLimit), 75)
	if baselineOnly {
		var maxID string
		heads := []string{}
		scanned := 0
		err := s.walkNative(ctx, req, sub.Source.URL, min(25, limit), func(item nativesites.Item) error {
			if item.ID == "" {
				return nil
			}
			scanned++
			maxID = maxUint64Str(maxID, item.ID)
			if len(heads) < MaxHeadAnchors {
				heads = append(heads, item.ID)
			}
			if scanned >= 25 {
				return errStopWalk
			}
			return nil
		})
		if err != nil && !errors.Is(err, errStopWalk) {
			return s.failCheck(ctx, sub, run, err, nil, false)
		}
		now := nowTS()
		if err := s.commitCheckSuccess(ctx, sub.ID, baselineUpdate{
			BaselineState: "ready",
			WatermarkID:   maxID,
			HeadAnchors:   heads,
			CheckedAt:     now,
			SuccessAt:     now,
		}); err != nil {
			return s.failCheck(ctx, sub, run, err, nil, false)
		}
		run.Status = "ok"
		run.ScannedCount = scanned
		return checkOutcome{Run: run, Status: "ok", Scanned: scanned}
	}

	known, err := s.loadKnownWorkIDs(ctx, sub.ID)
	if err != nil {
		return s.failCheck(ctx, sub, run, err, nil, false)
	}
	oldWM, _ := parseUint64ID(sub.watermarkID)
	runHeadID := ""
	runHeads := []string{}
	scanned := 0
	consecutiveKnown := 0
	collected := make([]nativesites.Item, 0, 25)

	walkErr := s.walkNative(ctx, req, sub.Source.URL, limit, func(item nativesites.Item) error {
		if item.ID == "" {
			return nil
		}
		scanned++
		runHeadID = maxUint64Str(runHeadID, item.ID)
		if len(runHeads) < MaxHeadAnchors {
			runHeads = append(runHeads, item.ID)
		}
		if idNum, ok := parseUint64ID(item.ID); ok && oldWM > 0 && idNum <= oldWM {
			consecutiveKnown++
			if consecutiveKnown >= ehSearchStopK {
				return errStopWalk
			}
			return nil
		}
		consecutiveKnown = 0
		collected = append(collected, item)
		if scanned >= limit {
			return errStopWalk
		}
		return nil
	})

	// Enrich newly discovered galleries via gdata (best-effort, 5s timeout) before persisting.
	if len(collected) > 0 && s.deps.EnrichEH != nil && ctx.Err() == nil {
		collected = s.enrichEHGalleries(ctx, req, sub.Source.URL, collected)
	}
	persistErr := s.persistNativeItems(ctx, sub, &run, collected, known, nil)
	run.ScannedCount = scanned

	if walkErr != nil && !errors.Is(walkErr, errStopWalk) {
		return s.failCheck(ctx, sub, run, walkErr, makeResumeCursor(runHeadID, runHeads, "", scanned, scanned), scanned > 0)
	}
	if persistErr != nil {
		return s.failCheck(ctx, sub, run, persistErr, makeResumeCursor(runHeadID, runHeads, "", scanned, scanned), scanned > 0)
	}

	newWM := maxUint64Str(sub.watermarkID, runHeadID)
	mergedHeads := mergeHeadAnchors(runHeads, sub.headAnchors)
	now := nowTS()
	if err := s.commitCheckSuccess(ctx, sub.ID, baselineUpdate{
		BaselineState: "ready",
		WatermarkID:   newWM,
		HeadAnchors:   mergedHeads,
		CheckedAt:     now,
		SuccessAt:     now,
	}); err != nil {
		return s.failCheck(ctx, sub, run, err, makeResumeCursor(runHeadID, runHeads, "", scanned, scanned), true)
	}
	run.Status = "ok"
	return checkOutcome{
		Run:            run,
		Status:         "ok",
		NewPending:     run.NewPendingCount,
		SkippedDataset: run.AlreadyInDataset,
		SkippedKnown:   run.AlreadyKnownCount,
		Scanned:        scanned,
	}
}

func (s *Service) enrichEHGalleries(ctx context.Context, req discovery.Request, searchURL string, items []nativesites.Item) []nativesites.Item {
	candidates := make([]map[string]any, 0, len(items))
	for _, item := range items {
		token := ""
		if item.Meta != nil {
			token, _ = item.Meta["gallery_token"].(string)
		}
		candidates = append(candidates, map[string]any{
			"id":            item.ID,
			"site":          "exhentai",
			"kind":          "gallery",
			"title":         item.Title,
			"url":           item.URL,
			"thumbnail_url": item.PreviewURL,
			"media_count":   item.MediaCount,
			"metadata":      map[string]any{"gallery_token": token},
		})
	}
	enrichCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	enriched, err := s.deps.EnrichEH(enrichCtx, map[string]any{
		"site":       "exhentai",
		"search_url": searchURL,
		"candidates": candidates,
		"authors":    []map[string]any{},
	}, req.Policy, req.ProxyMode, 5)
	if err != nil || enriched == nil {
		return items
	}
	rawCands, _ := enriched["candidates"].([]map[string]any)
	if len(rawCands) == 0 {
		return items
	}
	byID := make(map[string]map[string]any, len(rawCands))
	for _, c := range rawCands {
		if id, _ := c["id"].(string); id != "" {
			byID[id] = c
		}
	}
	out := make([]nativesites.Item, len(items))
	for i, item := range items {
		out[i] = item
		row := byID[item.ID]
		if row == nil {
			continue
		}
		if t, _ := row["title"].(string); t != "" {
			out[i].Title = t
		}
		if thumb, _ := row["thumbnail_url"].(string); thumb != "" {
			out[i].PreviewURL = thumb
		}
		if mc := rowInt(row, "media_count"); mc > 0 {
			out[i].MediaCount = mc
		}
		if a, ok := row["author"].(map[string]any); ok {
			if name, _ := a["name"].(string); name != "" {
				out[i].Author = name
			}
		}
		if meta, ok := row["metadata"].(map[string]any); ok {
			if rawTags, ok := meta["tags"].([]string); ok && len(rawTags) > 0 {
				out[i].Tags = rawTags
			} else if anyTags, ok := meta["tags"].([]any); ok && len(anyTags) > 0 {
				tags := make([]string, 0, len(anyTags))
				for _, t := range anyTags {
					if s, ok := t.(string); ok && s != "" {
						tags = append(tags, s)
					}
				}
				if len(tags) > 0 {
					out[i].Tags = tags
				}
			}
		}
	}
	return out
}

func (s *Service) persistNativeItems(
	ctx context.Context,
	sub Subscription,
	run *SubscriptionRun,
	items []nativesites.Item,
	known map[string]bool,
	sourceKeys map[string]bool,
) error {
	if len(items) == 0 {
		return nil
	}
	unseen := make([]nativesites.Item, 0, len(items))
	unseenIDs := make([]string, 0, len(items))
	for _, item := range items {
		if item.ID == "" {
			continue
		}
		if known[item.ID] {
			run.AlreadyKnownCount++
			continue
		}
		unseen = append(unseen, item)
		unseenIDs = append(unseenIDs, item.ID)
	}
	if len(unseen) == 0 {
		return nil
	}

	nativeAssets, err := s.nativeImageAssets(ctx, sub.DatasetID, sub.Site, unseenIDs)
	if err != nil {
		return err
	}
	pagesByWork := map[string]map[int]bool{}
	for k := range nativeAssets {
		if k.Site == sub.Site {
			if pagesByWork[k.WorkID] == nil {
				pagesByWork[k.WorkID] = map[int]bool{}
			}
			pagesByWork[k.WorkID][k.Page] = true
		}
	}

	now := nowTS()
	toInsert := make([]discoveredItem, 0, len(unseen))
	for i, item := range unseen {
		canonicalURL := item.URL
		if sub.Site == "exhentai" {
			if norm := collect.NormalizeEHGalleryURL(item.URL); norm != "" {
				canonicalURL = norm
			}
		}
		wantedPages := max(1, item.MediaCount)
		downloadable := true
		unavailableReason := ""
		if sub.Site != "exhentai" {
			imagePages := nativeCollectiblePages(sub.Site, item)
			if imagePages != nil {
				wantedPages = len(imagePages)
				if len(imagePages) == 0 {
					downloadable = false
					unavailableReason = "no_collectible_images"
				}
			}
		}

		// Skip works that are already completely present in this dataset.
		if wantedPages > 0 && len(pagesByWork[item.ID]) >= wantedPages {
			run.AlreadyInDataset++
			continue
		}
		if len(sourceKeys) > 0 {
			if key := crawls.CandidateSourceKey(sub.Site, item.ID, canonicalURL); key != nil && sourceKeys[*key] {
				run.AlreadyInDataset++
				continue
			}
		}

		title := strings.TrimSpace(item.Title)
		if title == "" {
			if sub.Site == "exhentai" {
				title = "Gallery " + item.ID
			} else {
				title = item.ID
			}
		}
		tags := map[string][]string{}
		if len(item.Tags) > 0 {
			tags["general"] = append([]string{}, item.Tags...)
		}
		pub := parsePublishedTimestamp(item.Date)

		toInsert = append(toInsert, discoveredItem{
			DatasetID:         sub.DatasetID,
			SubscriptionID:    sub.ID,
			Site:              sub.Site,
			WorkID:            item.ID,
			CanonicalURL:      canonicalURL,
			Title:             title,
			Author:            strings.TrimSpace(item.Author),
			PreviewURL:        item.PreviewURL,
			MediaCount:        max(1, item.MediaCount),
			Downloadable:      downloadable,
			UnavailableReason: unavailableReason,
			Tags:              tags,
			PublishedAt:       pub,
			RunID:             run.ID,
			DiscoveredAt:      now - float64(i)*1e-6,
		})
	}
	inserted, err := s.insertDiscoveredItems(ctx, toInsert)
	if err != nil {
		return err
	}
	for _, it := range toInsert {
		known[it.WorkID] = true
	}
	run.NewPendingCount += inserted
	return nil
}

func nativeCollectiblePages(site string, item nativesites.Item) []int {
	isUgoira := item.Meta != nil && item.Meta["type"] == "ugoira"
	if !item.Restricted && len(item.Media) == 0 && site == "pixiv" && !isUgoira {
		return nil // Pixiv summary without page list; assume item.MediaCount image pages.
	}
	if !item.Restricted && len(item.Media) == 0 && !isUgoira {
		return nil
	}
	pages := []int{}
	for _, m := range item.Media {
		switch strings.ToLower(strings.TrimPrefix(m.Extension, ".")) {
		case "jpg", "jpeg", "png", "webp":
			if m.URL != "" {
				pages = append(pages, m.Page)
			}
		}
	}
	return pages
}

func parsePublishedTimestamp(raw string) *int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if t, err := time.Parse(layout, raw); err == nil {
			sec := t.Unix()
			return &sec
		}
	}
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
		return &n
	}
	return nil
}

// --- Production defaults for native walking and Danbooru collection metadata ---

func (s *Service) defaultWalkNative(ctx context.Context, req discovery.Request, targetURL string, limit int, yield func(nativesites.Item) error) error {
	if s.deps.Transport == nil || s.deps.Transport.Native == nil {
		return problem(503, "native_transport_unavailable", "原生采集传输层尚未就绪")
	}
	n := s.deps.Transport.Native
	in := nativesites.Input{
		Site:           req.Site,
		URL:            targetURL,
		Limit:          limit,
		Mode:           "browse",
		CacheFile:      n.CacheFile,
		ConfigFile:     req.ConfigFile,
		CookiesFile:    req.CookiesFile,
		CredentialsRef: req.CredentialsRef,
	}
	mode := req.ProxyMode
	if mode == "" {
		mode = req.Policy.ProxyMode
	}
	if req.TimeoutSeconds > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(req.TimeoutSeconds*float64(time.Second)))
		defer cancel()
	}
	_, err := s.deps.Transport.Execute(ctx, discovery.ExecuteOptions{
		URL:               targetURL,
		Mode:              mode,
		Prefix:            "sub-check-" + req.Site,
		Policy:            req.Policy,
		Secure:            true,
		AcquireErrorFatal: mode == "required",
		NodeTags:          req.Policy.NodeTags,
		Operation: func(ctx context.Context, attempt discovery.Attempt) (any, error) {
			validate := func(ctx context.Context, raw string) error {
				if attempt.Lease != nil {
					_, err := s.deps.Transport.Validator.ValidateProxy(ctx, raw, attempt.Endpoint())
					return err
				}
				_, err := s.deps.Transport.Validator.ValidateDirect(ctx, raw)
				return err
			}
			c, closeClient, err := nativesites.NewClient(ctx, in, attempt.Endpoint(), time.Duration(max(5.0, req.Policy.HTTPTimeout)*float64(time.Second)), validate)
			if err != nil {
				return nil, err
			}
			defer closeClient()
			walkErr := n.Walk(ctx, c, in, yield)
			if errors.Is(walkErr, errStopWalk) {
				return nil, nil
			}
			return nil, walkErr
		},
		Classify: func(err error, attempt discovery.Attempt) *discovery.Failure {
			return classifyNativeWalkFailure(err, attempt)
		},
	})
	if err != nil {
		var ex *discovery.Exhausted
		if errors.As(err, &ex) {
			f := ex.Failure
			if f.ErrorClass == "authentication" {
				s.deps.Transport.NotifyAuthFailure(ctx, req.Site, req.CookiesFile, f.Message)
			}
			return &discovery.Error{Code: f.ErrorClass, Message: f.Message, Details: f.Details}
		}
		return err
	}
	return nil
}

func classifyNativeWalkFailure(err error, attempt discovery.Attempt) *discovery.Failure {
	message := redaction.Text(err.Error(), 300)
	var status *nativesites.StatusError
	if errors.As(err, &status) {
		switch status.Status {
		case http.StatusUnauthorized, http.StatusForbidden:
			return &discovery.Failure{
				Message:    message,
				ErrorClass: "authentication",
				Retryable:  false,
				Details:    map[string]any{"status_code": status.Status},
			}
		case http.StatusTooManyRequests:
			return &discovery.Failure{
				Message:    message,
				ErrorClass: "rate_limited",
				Retryable:  false,
				Details:    map[string]any{"status_code": status.Status},
			}
		}
	}
	lower := strings.ToLower(message)
	if strings.Contains(lower, "authorizationerror") || strings.Contains(lower, "login required") {
		return &discovery.Failure{Message: message, ErrorClass: "authentication", Retryable: false}
	}
	var ne net.Error
	if errors.Is(err, proxytransport.ErrProxyConnect) {
		return &discovery.Failure{Message: message, ErrorClass: "proxy_failure", Retryable: true, ProxyFault: attempt.Lease != nil}
	}
	if errors.As(err, &ne) && ne.Timeout() {
		return &discovery.Failure{Message: message, ErrorClass: "network_timeout", Retryable: true}
	}
	return &discovery.Failure{Message: message, ErrorClass: "discovery_failed", Retryable: false}
}

func (s *Service) defaultDanbooruCollection(ctx context.Context, req discovery.Request, kind, ref string) (DanbooruCollectionMeta, error) {
	if s.deps.Transport == nil {
		return DanbooruCollectionMeta{}, problem(503, "danbooru_unavailable", "Danbooru 传输层尚未就绪")
	}
	id, err := parseDanbooruCollectionID(kind, ref, "")
	if err != nil {
		return DanbooruCollectionMeta{}, err
	}
	endpoint := "https://danbooru.donmai.us/pools/" + id + ".json"
	if kind == "favorite_group" {
		endpoint = "https://danbooru.donmai.us/favorite_groups/" + id + ".json"
	}
	headers, err := nativesites.DanbooruHeaders(nativesites.Input{
		Site:           "danbooru",
		URL:            endpoint,
		ConfigFile:     req.ConfigFile,
		CookiesFile:    req.CookiesFile,
		CredentialsRef: req.CredentialsRef,
	})
	if err != nil {
		return DanbooruCollectionMeta{}, &discovery.Error{Code: "danbooru_auth_required", Message: "无法解析 Danbooru 凭据"}
	}
	mode := req.ProxyMode
	if mode == "" {
		mode = req.Policy.ProxyMode
	}
	timeout := time.Duration(max(10.0, req.Policy.HTTPTimeout) * float64(time.Second))
	outcome, err := s.deps.Transport.Execute(ctx, discovery.ExecuteOptions{
		URL:               endpoint,
		Mode:              mode,
		Prefix:            "dan-sub-col",
		Policy:            req.Policy,
		Secure:            true,
		AcquireErrorFatal: true,
		NodeTags:          req.Policy.NodeTags,
		Operation: func(ctx context.Context, attempt discovery.Attempt) (any, error) {
			if ratePath := s.deps.Transport.DanbooruRatePath; ratePath != "" {
				if err := danboorurate.Wait(ctx, ratePath); err != nil {
					return nil, err
				}
			}
			if attempt.Mode == "prefer" && attempt.Lease == nil {
				if err := s.deps.Transport.ValidateDirect(ctx, endpoint); err != nil {
					return nil, err
				}
			}
			client, closeClient, err := proxytransport.NewHTTPClient(ctx, attempt.Endpoint(), timeout)
			if err != nil {
				return nil, err
			}
			defer closeClient()
			client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
			if err != nil {
				return nil, err
			}
			httpReq.Header.Set("Accept", "application/json")
			httpReq.Header.Set("User-Agent", "LDOS/0.1")
			for k, vals := range headers {
				for _, v := range vals {
					httpReq.Header.Add(k, v)
				}
			}
			resp, err := client.Do(httpReq)
			if err != nil {
				return nil, err
			}
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusTooManyRequests {
				if ratePath := s.deps.Transport.DanbooruRatePath; ratePath != "" {
					_ = danboorurate.Cooldown(ctx, ratePath, resp.Header.Get("Retry-After"))
				}
				return nil, nativesites.NewStatusError(http.StatusTooManyRequests)
			}
			if resp.StatusCode >= 400 {
				return nil, nativesites.NewStatusError(resp.StatusCode)
			}
			body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			if err != nil {
				return nil, err
			}
			var raw map[string]any
			if err := json.Unmarshal(body, &raw); err != nil {
				return nil, fmt.Errorf("Danbooru 集合 JSON 无效: %w", err)
			}
			return raw, nil
		},
		Classify: classifyNativeWalkFailure,
	})
	if err != nil {
		var ex *discovery.Exhausted
		if errors.As(err, &ex) {
			return DanbooruCollectionMeta{}, &discovery.Error{Code: ex.Failure.ErrorClass, Message: ex.Failure.Message, Details: ex.Failure.Details}
		}
		return DanbooruCollectionMeta{}, err
	}
	raw, _ := outcome.Value.(map[string]any)
	meta := DanbooruCollectionMeta{
		ID:        id,
		Name:      rowStr(raw, "name"),
		UpdatedAt: rowStr(raw, "updated_at"),
		PostIDs:   extractDanbooruPostIDs(raw["post_ids"]),
	}
	return meta, nil
}

func extractDanbooruPostIDs(v any) []string {
	out := []string{}
	seen := map[string]bool{}
	appendID := func(raw string) {
		raw = strings.TrimSpace(raw)
		if positiveIDRe.MatchString(raw) && !seen[raw] {
			seen[raw] = true
			out = append(out, raw)
		}
	}
	switch list := v.(type) {
	case []any:
		for _, item := range list {
			switch x := item.(type) {
			case float64:
				appendID(strconv.FormatInt(int64(x), 10))
			case int64:
				appendID(strconv.FormatInt(x, 10))
			case int:
				appendID(strconv.Itoa(x))
			case json.Number:
				appendID(x.String())
			case string:
				appendID(x)
			}
		}
	case []int:
		for _, item := range list {
			appendID(strconv.Itoa(item))
		}
	case []string:
		for _, item := range list {
			appendID(item)
		}
	}
	return out
}

// --- Error classification & watermark helpers ---

func (s *Service) failCheck(ctx context.Context, sub Subscription, run SubscriptionRun, err error, cursor *ResumeCursor, madeProgress bool) checkOutcome {
	subStatus, runStatus, errCode, errMsg := classifyCheckError(err, madeProgress)
	now := nowTS()
	var persistCursor *ResumeCursor
	if madeProgress && cursor != nil {
		persistCursor = cursor
	}
	// Use a detached short context so DB persistence completes even if check ctx was cancelled.
	saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.commitCheckIncomplete(saveCtx, sub.ID, subStatus, errCode, errMsg, persistCursor, now)
	run.Status = runStatus
	run.ErrorCode = errCode
	run.ErrorMessage = errMsg
	return checkOutcome{
		Run:            run,
		Status:         subStatus,
		NewPending:     run.NewPendingCount,
		SkippedDataset: run.AlreadyInDataset,
		SkippedKnown:   run.AlreadyKnownCount,
		Scanned:        run.ScannedCount,
	}
}

func classifyCheckError(err error, madeProgress bool) (subStatus, runStatus, errCode, errMsg string) {
	if err == nil {
		return "ok", "ok", "", ""
	}
	if errors.Is(err, context.Canceled) {
		if madeProgress {
			return "partial", "cancelled", "cancelled", "检查已取消，已扫描进度已保留"
		}
		return "error", "cancelled", "cancelled", "检查已取消"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		if madeProgress {
			return "partial", "partial", "timeout", "检查超时，已扫描进度已保留，可继续检查"
		}
		return "error", "error", "timeout", "检查超时，请稍后重试"
	}
	var statusErr *nativesites.StatusError
	if errors.As(err, &statusErr) {
		switch statusErr.Status {
		case http.StatusUnauthorized, http.StatusForbidden:
			return "auth_required", "auth_required", "auth_required", "站点授权已失效或需要重新登录"
		case http.StatusTooManyRequests:
			return "rate_limited", "rate_limited", "rate_limited", "站点触发频率限制，请稍后继续检查"
		}
	}
	var discErr *discovery.Error
	if errors.As(err, &discErr) {
		if discErr.Code == "authentication" || discErr.Code == "danbooru_auth_required" {
			return "auth_required", "auth_required", "auth_required", redaction.Text(discErr.Message, 300)
		}
		if discErr.Code == "rate_limited" || discErr.Code == "danbooru_rate_limit_failed" {
			return "rate_limited", "rate_limited", "rate_limited", redaction.Text(discErr.Message, 300)
		}
		if info, ok := discErr.Details.(map[string]any); ok {
			if code, ok := info["status_code"].(int); ok {
				if code == http.StatusUnauthorized || code == http.StatusForbidden {
					return "auth_required", "auth_required", "auth_required", redaction.Text(discErr.Message, 300)
				}
				if code == http.StatusTooManyRequests {
					return "rate_limited", "rate_limited", "rate_limited", redaction.Text(discErr.Message, 300)
				}
			}
		}
	}
	msg := redaction.Text(err.Error(), 300)
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "authorizationerror") || strings.Contains(lower, "login required") || strings.Contains(lower, "unauthorized") {
		return "auth_required", "auth_required", "auth_required", "站点授权已失效或需要重新登录"
	}
	if strings.Contains(lower, "429") || strings.Contains(lower, "rate limit") || strings.Contains(lower, "too many requests") {
		return "rate_limited", "rate_limited", "rate_limited", "站点触发频率限制，请稍后继续检查"
	}
	if madeProgress {
		return "partial", "partial", "check_partial", msg
	}
	return "error", "error", "check_failed", msg
}

func isInvalidDanbooruCursorErr(err error) bool {
	var discErr *discovery.Error
	return errors.As(err, &discErr) && discErr.Code == "invalid_danbooru_browse"
}

func makeResumeCursor(runHeadID string, runHeads []string, nextCursor string, offset, scanned int) *ResumeCursor {
	return &ResumeCursor{
		Version:      1,
		RunHeadID:    runHeadID,
		RunHeads:     cleanIDList(runHeads, MaxHeadAnchors),
		NextCursor:   nextCursor,
		Offset:       offset,
		ScannedCount: scanned,
		CreatedAt:    nowTS(),
	}
}

func maxUint64Str(a, b string) string {
	an, aok := parseUint64ID(a)
	bn, bok := parseUint64ID(b)
	switch {
	case aok && bok:
		if bn > an {
			return strconv.FormatUint(bn, 10)
		}
		return strconv.FormatUint(an, 10)
	case bok:
		return strconv.FormatUint(bn, 10)
	case aok:
		return strconv.FormatUint(an, 10)
	case b != "":
		return b
	default:
		return a
	}
}

func mergeHeadAnchors(fresh, old []string) []string {
	out := make([]string, 0, MaxHeadAnchors)
	seen := make(map[string]bool, MaxHeadAnchors)
	for _, list := range [][]string{fresh, old} {
		for _, id := range list {
			id = strings.TrimSpace(id)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, id)
			if len(out) >= MaxHeadAnchors {
				return out
			}
		}
	}
	return out
}
